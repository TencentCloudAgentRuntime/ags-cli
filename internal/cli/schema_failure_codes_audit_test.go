package cli_test

// Failure-code invariants for the published schema.
//
// Invariant B checks three relationships so a failure code cannot silently
// escape the contract:
//
//  1. every shared helper package declares each code it can emit (in
//     failurecodes.go) and every declared code is explainable;
//  2. every code a command package or framework file emits is declared in the
//     schema of the command that can reach it, and explainable through
//     `agr explain`;
//  3. every code a command publishes is reachable from that command: it is
//     emitted by the command's own package (or a module builder the command
//     shares), it is emitted through a helper the command uses, or it crosses
//     a documented runtime boundary the command provably uses.
//
// The extraction is structural. Codes are read from failure-code positions only
// (failure constructors, helper calls whose parameter is a code, `Code:` fields
// and `code` assignments), local string `const`s are resolved to their literal,
// and every hit carries the `api.Spec.ID` guards that enclose it so a module
// builder serving several commands attributes each code to the commands that
// can reach it. Adding `output.NewUsageError("FAKE_UNDECLARED_CODE", ...)` to
// any command package therefore fails TestEmittedFailureCodesDeclaredAndExplained,
// and adding `PORT_IN_USE` to `config.path` fails
// TestDeclaredFailureCodesReachableWithinPackage, both deterministically.

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli/parsers"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/spf13/cobra"
)

// failureCodePattern is the published shape of an AGR failure code. Shared
// helper packages and command packages both read it so a code that is only
// "almost" snake case is reported instead of silently skipped.
var failureCodePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)

// frameworkCodePredicates describe the public inputs that can reach shared
// validation. Command-specific emitters are checked separately.
var frameworkCodePredicates = map[string]func(commandSchema) bool{
	"INVALID_USAGE": func(commandSchema) bool { return true },
	"MISSING_REQUIRED_ARG": func(s commandSchema) bool {
		return slices.ContainsFunc(s.Args, func(arg schemaArg) bool { return arg.Required && !arg.AfterDash })
	},
	"REQUEST_FLAG_CONFLICT": func(s commandSchema) bool {
		if !s.SupportsRequest {
			return false
		}
		if s.hasFlag("generate-skeleton") {
			return true
		}
		if s.RequestSchema == nil {
			return false
		}
		for _, property := range s.RequestSchema.Properties {
			if property.CliFlag != nil && s.hasFlag(*property.CliFlag) {
				return true
			}
		}
		return false
	},
	"REQUEST_ARG_CONFLICT": func(s commandSchema) bool {
		return s.SupportsRequest && s.RequestSchema != nil && slices.ContainsFunc(s.Args, func(arg schemaArg) bool {
			_, bound := s.RequestSchema.Properties[arg.Name]
			return bound && !arg.AfterDash
		})
	},
	"INVALID_REQUEST_JSON": func(s commandSchema) bool { return s.SupportsRequest },
	"MISSING_REQUIRED_FLAG": func(s commandSchema) bool {
		if !s.SupportsRequest || s.RequestSchema == nil {
			return false
		}
		needsFlag := func(required []string) bool {
			return slices.ContainsFunc(required, func(name string) bool {
				return !slices.ContainsFunc(s.Args, func(arg schemaArg) bool { return arg.Name == name && !arg.AfterDash })
			})
		}
		if needsFlag(s.RequestSchema.Required) {
			return true
		}
		return len(s.RequestSchema.AnyOf) > 0 && !slices.ContainsFunc(s.RequestSchema.AnyOf, func(branch cli.RequirementSchema) bool {
			return !needsFlag(branch.Required)
		})
	},
	"INVALID_JSON_FLAG": hasJSONFlag,
	"INVALID_REQUEST_INPUT": func(s commandSchema) bool {
		return s.SupportsRequest || hasJSONFlag(s)
	},
	"INVALID_JQ_EXPRESSION": func(commandSchema) bool { return true },
	"UNSUPPORTED_OUTPUT": func(s commandSchema) bool {
		return s.Kind == "command" && !s.SupportsJson
	},
	"NDJSON_REQUIRES_STREAM": func(s commandSchema) bool { return s.SupportsJson && !s.SupportsNdjson },
}

func hasJSONFlag(s commandSchema) bool {
	return slices.ContainsFunc(s.Flags, func(flag schemaFlag) bool { return flag.Type == "json" })
}

// These shared emitters depend on runtime metadata omitted from the schema.
var descriptorCodePredicates = map[string]func(command.Descriptor, commandSchema) bool{
	"CONFLICTING_FLAGS": func(desc command.Descriptor, _ commandSchema) bool {
		return slices.ContainsFunc(desc.Spec.Flags, func(flag command.FlagSpec) bool {
			return flag.RejectAliasConflicts && len(flag.Aliases) > 0
		})
	},
	"INVALID_POSITIONAL_ARG": func(desc command.Descriptor, _ commandSchema) bool {
		api, ok := desc.API.(apicli.APIDescriptor)
		return ok && slices.ContainsFunc(api.Fields, func(field apicli.FieldSpec) bool {
			return field.Parser == "common.default_int" && slices.ContainsFunc(field.Inputs, func(input apicli.InputSpec) bool {
				return input.Positional && slices.ContainsFunc(desc.Spec.Args, func(arg command.ArgSpec) bool {
					return arg.Name == input.Name && !arg.AfterDash
				})
			})
		})
	},
}

func undeclaredDescriptorFailureCodes(desc command.Descriptor, schema commandSchema) []string {
	var missing []string
	for code, applies := range descriptorCodePredicates {
		if applies(desc, schema) && !schema.declares(code) {
			missing = append(missing, code)
		}
	}
	return missing
}

// classifierFailureCodes are assigned by output.ClassifyError to whatever raw
// error a handler returns, so every command reaches them through the shared
// classifier without a literal of its own.
var classifierFailureCodes = []string{"INTERNAL_ERROR"}

type frameworkEmissionSite struct {
	file string
	fn   string
}

// Framework applicability and global codes are tied to their emitters. A new
// emission needs its own attribution even if another helper uses the same code.
var frameworkCodeEmitters = map[frameworkEmissionSite][]string{
	{"internal/cli/cmdutil.go", "Wrap"}:                         {"INVALID_JQ_EXPRESSION"},
	{"internal/cli/cmdutil.go", "WrapNoJSON"}:                   {"UNSUPPORTED_OUTPUT"},
	{"internal/cli/cmdutil.go", "requireOnePositional"}:         {"MISSING_REQUIRED_ARG"},
	{"internal/cli/diagnostics.go", "newConfigUsageError"}:      {"INVALID_CONFIG"},
	{"internal/cli/exports.go", "UnsupportedGeneratedCommand"}:  {"UNIMPLEMENTED_COMMAND"},
	{"internal/cli/registry.go", "buildCLIRegistryCommand"}:     {"REQUEST_FLAG_CONFLICT"},
	{"internal/cli/root.go", "persistentPreRun"}:                {"JQ_REQUIRES_JSON", "SKELETON_UNSUPPORTED"},
	{"internal/cli/root.go", "findHelpTopic"}:                   {"INVALID_USAGE"},
	{"internal/cli/root.go", "classifyCLIError"}:                {"INVALID_USAGE"},
	{"internal/cli/root.go", "renderCommandError"}:              {"INVALID_JQ_EXPRESSION"},
	{"internal/cli/root.go", "renderJSONSchemaEnvelope"}:        {"INVALID_JQ_EXPRESSION"},
	{"internal/cli/root.go", "invalidNDJSONOutputError"}:        {"UNSUPPORTED_OUTPUT", "NDJSON_REQUIRES_STREAM"},
	{"internal/cli/root.go", "initConfig"}:                      {"CONFIG_INIT_FAILED", "INVALID_CONFIG"},
	{"internal/cli/skeleton.go", "skeletonResult"}:              {"SKELETON_UNSUPPORTED"},
	{"internal/cmdtree/build.go", "exitError"}:                  {"COMMAND_FAILED"},
	{"internal/cmdtree/build.go", "missingRequiredArgsError"}:   {"MISSING_REQUIRED_ARG"},
	{"internal/apicli/request.go", "JSONRequestSource.Read"}:    {"INVALID_REQUEST_JSON"},
	{"internal/apicli/request.go", "RequestBuilder.Build"}:      {"REQUEST_FLAG_CONFLICT"},
	{"internal/apicli/request.go", "mergePositionals"}:          {"REQUEST_ARG_CONFLICT"},
	{"internal/apicli/request.go", "missingRequiredFieldError"}: {"MISSING_REQUIRED_ARG", "MISSING_REQUIRED_FLAG"},
	{"internal/apicli/parsers/parsers.go", "parseJSONValue"}:    {"INVALID_JSON_FLAG"},
	{"internal/apicli/parsers/parsers.go", "readJSONFlagValue"}: {"INVALID_REQUEST_INPUT"},
	{"internal/cli/request/request.go", "readFlagFrom"}:         {"INVALID_REQUEST_INPUT"},
	{"internal/cli/request/request.go", "ParseFlag"}:            {"INVALID_REQUEST_JSON"},
	{"internal/cli/request/request.go", "ParseJSONFlagValue"}:   {"INVALID_JSON_FLAG"},
	{"internal/cli/request/request.go", "MergePositional"}:      {"INVALID_REQUEST_JSON", "REQUEST_ARG_CONFLICT"},
	{"internal/cli/request/request.go", "ValidatePayload"}:      {"INVALID_REQUEST_JSON"},
	{"internal/cli/request/request.go", "ParseError"}:           {"INVALID_REQUEST_JSON"},

	{"internal/commands/credential/internal/credentialinput/objects.go", "ParseObjectArrayFlag"}: {"INVALID_JSON_FLAG"},

	// Applicability for these sites comes from descriptorCodePredicates.
	{"internal/config/config.go", "Validate"}:                    {"MISSING_CLOUD_CREDENTIALS"},
	{"internal/cmdtree/build.go", "readFlagValue"}:               {"CONFLICTING_FLAGS"},
	{"internal/apicli/parsers/parsers.go", "ParsePositionalInt"}: {"INVALID_POSITIONAL_ARG"},
}

// These emitters can run before command-specific validation. Every other
// framework emission needs to be traced to its callers.
var universalFrameworkCodes = []string{
	"INVALID_USAGE", "INVALID_JQ_EXPRESSION", "COMMAND_FAILED", "CONFIG_INIT_FAILED",
	"INVALID_CONFIG", "JQ_REQUIRES_JSON", "SKELETON_UNSUPPORTED", "UNIMPLEMENTED_COMMAND",
}

// Doctor reports DOCTOR_CHECKS_FAILED in the envelope. Its per-check
// classifications are private to DoctorCheck.Failure.
func isNestedFrameworkFailure(owner, code string, chain []ast.Node) bool {
	if owner == "doctorFn" && code == "MISSING_CLOUD_CREDENTIALS" {
		return inLiteralField(chain, "", "DoctorCheck", "Failure")
	}
	return owner == "classifyDoctorError" && code == "NETWORK_ERROR" &&
		inLiteralField(chain, "output", "Failure", "Code") &&
		inThenBranch(chain, func(ast.Expr) bool { return true })
}

// sharedHelperPackages are the non-command packages with a failurecodes.go
// contract. The nested internal/commands/internal subtree is discovered by
// convention instead (see internalHelperPackages).
var sharedHelperPackages = []string{
	"internal/cli/overlay",
	"internal/cli/request",
	"internal/apicli",
	"internal/apicli/parsers",
	"internal/cmdtree",
}

// frameworkSources supplement the exhaustive scan of the internal/cli package.
var frameworkSources = []string{
	"internal/cmdtree",
	"internal/apicli",
	"internal/apicli/parsers",
	"internal/cli/overlay",
	"internal/cli/request",
	"internal/config",
	"internal/commands/credential/internal/credentialinput",
}

// TestSharedHelperFailureCodesComplete asserts each shared helper package
// declares every failure code it emits and that every declared code is
// explainable. A helper package that emits a code without publishing the
// failurecodes.go contract fails here, so a new emission anywhere in the
// internal/commands/internal subtree cannot hide.
func TestSharedHelperFailureCodesComplete(t *testing.T) {
	root := auditModuleRoot(t)
	ctx := auditBuildContext()

	dirs := append(slices.Clone(sharedHelperPackages), internalHelperPackages(t, root)...)
	for _, dir := range dirs {
		dir := dir
		t.Run(strings.ReplaceAll(strings.TrimPrefix(dir, "internal/"), "/", "_"), func(t *testing.T) {
			absolute := filepath.Join(root, filepath.FromSlash(dir))
			files := activeGoFiles(t, ctx, absolute)
			if len(files) == 0 {
				t.Skipf("%s has no active Go files in the %s channel", dir, apimeta.BuildChannel)
			}

			emitted := emittedCodesIn(t, absolute, files)
			if !slices.Contains(files, "failurecodes.go") {
				if len(emitted) > 0 {
					t.Fatalf("%s emits %v but publishes no failurecodes.go contract; add one so the codes are declared and explainable", dir, emitted)
				}
				t.Skipf("%s emits no failure codes and publishes no contract", dir)
			}

			declared := map[string]bool{}
			_, declarations := parseGoFiles(t, absolute, []string{"failurecodes.go"})
			for _, hit := range rawStringLiterals(declarations) {
				if failureCodePattern.MatchString(hit) {
					declared[hit] = true
				}
			}
			if len(declared) == 0 {
				t.Fatalf("%s/failurecodes.go declares no failure codes", dir)
			}
			if len(emitted) == 0 {
				t.Fatalf("%s emits no failure codes; the audit would be vacuous", dir)
			}
			for _, code := range emitted {
				if !declared[code] {
					t.Errorf("%s emits %s but failurecodes.go does not declare it", dir, code)
				}
			}
			for _, code := range sortedKeys(declared) {
				assertCodeExplained(t, code, dir+"/failurecodes.go")
			}
		})
	}
}

// internalHelperPackages lists every package under internal/commands/internal,
// so a future helper package is audited without an edit here.
func internalHelperPackages(t *testing.T, root string) []string {
	t.Helper()
	base := filepath.Join(root, "internal", "commands", "internal")
	var out []string
	ctx := auditBuildContext()
	err := filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() || path == base {
			return nil
		}
		if len(activeGoFiles(t, ctx, path)) == 0 {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", base, err)
	}
	if len(out) < 3 {
		t.Fatalf("found only %d internal helper packages under %s", len(out), base)
	}
	sort.Strings(out)
	return out
}

// TestEmittedFailureCodesDeclaredAndExplained walks every command package, the
// hand-built command files and the framework sources, and asserts the published
// schema declares (or, for framework globals, explains) every emitted code.
func TestEmittedFailureCodesDeclaredAndExplained(t *testing.T) {
	root := auditModuleRoot(t)
	ctx := auditBuildContext()
	catalog := schemaCatalog(t)
	index := buildAuditIndex(t, ctx, root, catalog)

	t.Run("live output capabilities", func(t *testing.T) {
		testLiveOutputCapabilities(t, catalog)
	})
	t.Run("field parser bindings", testFieldParserBindings)
	t.Run("registry skeleton conflict guard", func(t *testing.T) {
		testRegistrySkeletonConflictGuard(t, root)
	})
	t.Run("descriptor failures", func(t *testing.T) {
		for _, desc := range commandRegistryForAudit(t).Descriptors() {
			// Hidden commands have no published failure catalog entry.
			if desc.Spec.Hidden {
				continue
			}
			for _, code := range undeclaredDescriptorFailureCodes(desc, catalog[desc.Spec.ID]) {
				t.Errorf("%s can emit %s through its registered descriptor but does not declare it", desc.Spec.ID, code)
			}
		}
	})

	t.Run("command packages", func(t *testing.T) {
		minPackages, minEmissions := 110, 202
		if apimeta.BuildChannel == apimeta.Preview {
			minPackages, minEmissions = 144, 361
		}
		if len(index.packages) < minPackages {
			t.Fatalf("audited only %d command packages, want at least %d", len(index.packages), minPackages)
		}
		checked := 0
		for _, pkg := range index.packages {
			abs := filepath.Join(root, filepath.FromSlash(pkg.dir))
			hits := append(slices.Clone(pkg.emissions), helperCallEmissionsFor(t, ctx, abs, index.helpers, pkg.commands)...)
			for _, hit := range hits {
				checked++
				scope := pkg.scope(hit)
				if len(scope) == 0 {
					// A hidden command or shared module helper with no catalog
					// entry: only explainability can be enforced.
					assertCodeExplained(t, hit.Code, hit.pos())
					continue
				}
				for _, commandID := range scope {
					if !catalog[commandID].declares(hit.Code) {
						t.Errorf("%s emits %s but %s does not declare it", hit.pos(), hit.Code, commandID)
					}
				}
			}
		}
		t.Logf("audited %d command packages and %d emitted codes", len(index.packages), checked)
		if checked < minEmissions {
			t.Errorf("audited only %d emitted codes, want at least %d", checked, minEmissions)
		}
	})

	t.Run("framework sources", func(t *testing.T) {
		for name, schema := range catalog {
			for code, applies := range frameworkCodePredicates {
				if applies(schema) && !schema.declares(code) {
					t.Errorf("%s can emit %s through shared validation but does not declare it", name, code)
				}
			}
		}
		for _, hit := range index.cliEmissions {
			if hit.nested {
				continue
			}
			if owners := index.builtinOwners[hit.Start]; len(owners) > 0 {
				assertCodeExplained(t, hit.Code, hit.pos())
				for _, name := range owners {
					if !catalog[name].declares(hit.Code) {
						t.Errorf("%s emits %s but %s does not declare it", hit.pos(), hit.Code, name)
					}
				}
			} else {
				checkFrameworkEmission(t, root, hit)
			}
		}
		for _, source := range frameworkSources {
			absolute := filepath.Join(root, filepath.FromSlash(source))
			for _, hit := range emittedFailureCodesFor(t, ctx, absolute) {
				checkFrameworkEmission(t, root, hit)
			}
		}
		for _, hit := range index.unownedRuntimeUses {
			t.Errorf("%s: %s can emit %s through a runtime helper without a command owner", hit.pos(), hit.Owner, hit.Code)
		}
	})

	t.Run("runtime mappings", func(t *testing.T) {
		for _, mapping := range runtimeMappedCodes {
			schema, published := catalog[mapping.Command]
			if !published {
				continue
			}
			if !schema.declares(mapping.Code) {
				t.Errorf("runtimeMappedCodes[%s]: %s must declare %s", mapping.key(), mapping.Command, mapping.Code)
			}
			assertCodeExplained(t, mapping.Code, mapping.Command)
		}
	})

	// The audit is only as good as its extraction: prove that a brand new
	// emission, a const-held code, an api.Spec.ID guard and a package-local
	// helper resolved through its call site are all picked up.
	t.Run("new emissions are detected", func(t *testing.T) {
		const source = `package sample

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

const fakeCode = "FAKE_UNDECLARED_CODE"

func fail() error {
	return output.NewUsageError(fakeCode, "boom", "fix it")
}

func guard(api Spec) error {
	if api.Spec.ID == "sample.one" {
		return output.NewUsageError("FAKE_SCOPED_CODE", "boom", "fix it")
	}
	return nil
}

func either(api Spec) error {
	if api.Spec.ID == "sample.one" || api.Spec.ID == "sample.two" {
		return validateIdle()
	}
	return nil
}

func validateIdle() error {
	return output.NewUsageError("FAKE_HELPER_CODE", "boom", "fix it")
}

func sw(api Spec) error {
	switch api.Spec.ID {
	case "sample.one":
		return output.NewUsageError("FAKE_SWITCH_CODE", "boom", "fix it")
	}
	return nil
}
`
		fset, files := parseSource(t, "sample.go", source)
		byCode := map[string]failureCodeHit{}
		for _, hit := range emittedFailureCodes(fset, files, []string{"sample.one", "sample.two"}) {
			byCode[hit.Code] = hit
		}

		if _, ok := byCode["FAKE_UNDECLARED_CODE"]; !ok {
			t.Fatalf("extractor missed an emission held in a const: %v", byCode)
		}
		if got, want := len(byCode["FAKE_UNDECLARED_CODE"].Scope), 0; got != want {
			t.Fatalf("unguarded const-held code scope = %v, want no restriction", byCode["FAKE_UNDECLARED_CODE"].Scope)
		}
		if got, want := byCode["FAKE_SCOPED_CODE"].Scope, []string{"sample.one"}; !slices.Equal(got, want) {
			t.Fatalf("guarded code scope = %v, want %v", got, want)
		}
		if got, want := byCode["FAKE_HELPER_CODE"].Scope, []string{"sample.one", "sample.two"}; !slices.Equal(got, want) {
			t.Fatalf("helper code resolved through its call site scope = %v, want %v", got, want)
		}
		if got, want := byCode["FAKE_SWITCH_CODE"].Scope, []string{"sample.one"}; !slices.Equal(got, want) {
			t.Fatalf("switch-guarded code scope = %v, want %v", got, want)
		}
	})
}

func commandRegistryForAudit(t *testing.T) *command.Registry {
	t.Helper()
	registry, err := commands.Registry()
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func TestDescriptorFailureApplicability(t *testing.T) {
	module, ok := commandRegistryForAudit(t).Lookup("tool.list")
	if !ok {
		t.Fatal("tool.list is missing from the registry")
	}
	toolList := module.Descriptor
	toolList.Spec.Flags = slices.Clone(toolList.Spec.Flags)
	i := slices.IndexFunc(toolList.Spec.Flags, func(flag command.FlagSpec) bool { return flag.Name == "filters" })
	if i < 0 {
		t.Fatal("tool.list is missing --filters")
	}
	for _, tc := range []struct {
		name    string
		aliases []string
		reject  bool
		applies bool
	}{
		{name: "opted in with alias", aliases: []string{"filter"}, reject: true, applies: true},
		{name: "alias without opt-in", aliases: []string{"filter"}},
		{name: "opt-in without alias", reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toolList.Spec.Flags[i].Aliases = tc.aliases
			toolList.Spec.Flags[i].RejectAliasConflicts = tc.reject
			testDescriptorFailureCode(t, toolList, "CONFLICTING_FLAGS", tc.applies)
		})
	}

	for _, tc := range []struct {
		name    string
		parser  string
		input   apicli.InputSpec
		arg     command.ArgSpec
		applies bool
	}{
		{name: "bound integer positional", parser: "common.default_int", input: apicli.InputSpec{Name: "revision", Positional: true}, arg: command.ArgSpec{Name: "revision"}, applies: true},
		{name: "string positional", parser: "common.default_string", input: apicli.InputSpec{Name: "revision", Positional: true}, arg: command.ArgSpec{Name: "revision"}},
		{name: "integer flag", parser: "common.default_int", input: apicli.InputSpec{Name: "revision", Flag: "revision", Type: command.FlagInt}},
		{name: "unbound integer positional", parser: "common.default_int", input: apicli.InputSpec{Name: "revision", Positional: true}},
		{name: "forwarded argument", parser: "common.default_int", input: apicli.InputSpec{Name: "revision", Positional: true}, arg: command.ArgSpec{Name: "revision", AfterDash: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			desc := command.Descriptor{
				Spec: command.Spec{ID: "sample.get", Args: []command.ArgSpec{tc.arg}},
				API: apicli.APIDescriptor{Fields: []apicli.FieldSpec{
					{Name: "Revision", Parser: tc.parser, Inputs: []apicli.InputSpec{tc.input}},
				}},
			}
			testDescriptorFailureCode(t, desc, "INVALID_POSITIONAL_ARG", tc.applies)
		})
	}
}

func testDescriptorFailureCode(t *testing.T, desc command.Descriptor, code string, applies bool) {
	t.Helper()
	schema := commandSchema{Name: desc.Spec.ID, Failures: desc.Spec.Failures}
	missing := undeclaredDescriptorFailureCodes(desc, schema)
	if slices.Contains(missing, code) != applies {
		t.Errorf("%s missing failure codes = %v, want %s reported missing = %t", desc.Spec.ID, missing, code, applies)
	}
	schema.Failures = append(slices.Clone(schema.Failures), code)
	if missing := undeclaredDescriptorFailureCodes(desc, schema); len(missing) != 0 {
		t.Errorf("%s still missing failure codes after declaring %s: %v", desc.Spec.ID, code, missing)
	}
	audit := commandAudit{name: desc.Spec.ID}
	if got := audit.observes(code, desc, schema); got != applies {
		t.Errorf("%s declares %s, reachability = %t, want %t", desc.Spec.ID, code, got, applies)
	}
}

const missingCloudCredentials = "MISSING_CLOUD_CREDENTIALS"

// A partial delete result is evidence of aggregation in one path. Check the
// request form as well: tool.delete propagates credential errors in that form.
func observedCloudFailureAggregation(t *testing.T, audit commandAudit, schema commandSchema) bool {
	t.Helper()
	const partialDelete = "PARTIAL_DELETE_FAILED"
	if !audit.emitted[partialDelete] && !audit.helperCodes[partialDelete] {
		return false
	}
	if len(schema.Args) != 1 || schema.Args[0].AfterDash {
		t.Fatalf("%s emits %s but the credential probe needs a single resource ID argument", schema.Name, partialDelete)
	}
	args := strings.Split(schema.Name, ".")
	if schema.SupportsRequest {
		args = append(args, "--request", fmt.Sprintf(`{%q:"invariant-id"}`, schema.Args[0].Name))
	} else {
		args = append(args, "invariant-id")
	}
	code := decodeEnvelopeFailure(t, runSchemaCLI(t, jsonArgs(append(args, "--non-interactive")...)...))
	switch code {
	case partialDelete:
		return true
	case missingCloudCredentials:
		return false
	default:
		t.Fatalf("%s without credentials returned %s, want %s or %s", schema.Name, code, partialDelete, missingCloudCredentials)
		return false
	}
}

func checkCloudCredentialContract(schema commandSchema, descriptorAggregates, observedAggregates bool) error {
	wantCredentials := schema.RequiresAuth && !observedAggregates
	declaresCredentials := schema.declares(missingCloudCredentials)
	if descriptorAggregates != observedAggregates || (schema.RequiresAuth && declaresCredentials != wantCredentials) {
		return fmt.Errorf("%s: descriptor AggregatesCloudFailures = %t, observed aggregation = %t, schema declares %s = %t (want %t)",
			schema.Name, descriptorAggregates, observedAggregates, missingCloudCredentials, declaresCredentials, wantCredentials)
	}
	return nil
}

func TestCloudCredentialContractRejectsDescriptorDrift(t *testing.T) {
	for _, tc := range []struct {
		command            string
		observedAggregates bool
	}{
		{command: "instance.delete", observedAggregates: true},
		{command: "tool.list"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			schema := commandSchema{Name: tc.command, RequiresAuth: true}
			if !tc.observedAggregates {
				schema.Failures = []string{missingCloudCredentials}
			}
			if err := checkCloudCredentialContract(schema, tc.observedAggregates, tc.observedAggregates); err != nil {
				t.Fatal(err)
			}
			// Mutate the descriptor and its derived schema in the same direction.
			if tc.observedAggregates {
				schema.Failures = []string{missingCloudCredentials}
			} else {
				schema.Failures = nil
			}
			if err := checkCloudCredentialContract(schema, !tc.observedAggregates, tc.observedAggregates); err == nil {
				t.Fatal("accepted descriptor and schema that disagree with runtime aggregation")
			}
			if err := checkCloudCredentialContract(schema, tc.observedAggregates, tc.observedAggregates); err == nil {
				t.Fatal("accepted schema that disagrees with runtime aggregation")
			}
		})
	}
}

func testLiveOutputCapabilities(t *testing.T, catalog map[string]commandSchema) {
	t.Helper()
	registry := commandRegistryForAudit(t)
	root := cli.RootCmd()
	root.InitDefaultHelpCmd()
	builtins := slices.Clone(root.Commands())
	t.Cleanup(cli.RegisterRegistrySchemaDescriptorsForTest(nil))
	t.Cleanup(func() {
		for _, child := range slices.Clone(root.Commands()) {
			if !slices.Contains(builtins, child) {
				root.RemoveCommand(child)
			}
		}
	})
	if err := cli.AttachCommandRegistry(registry); err != nil {
		t.Fatal(err)
	}

	seen := make(map[string]bool, len(catalog))
	var walk func(*cobra.Command)
	walk = func(parent *cobra.Command) {
		for _, cmd := range parent.Commands() {
			id := cli.CanonicalCommandIDForTest(cmd)
			if schema, ok := catalog[id]; ok {
				seen[id] = true
				if got := cli.IsNDJSONAllowedCommandForTest(cmd); got != schema.SupportsNdjson {
					t.Errorf("%s runtime NDJSON support = %t, schema SupportsNdjson = %t", id, got, schema.SupportsNdjson)
				}
				if got := cli.CommandSupportsJSONForTest(id); got != schema.SupportsJson {
					t.Errorf("%s runtime JSON support = %t, schema SupportsJson = %t", id, got, schema.SupportsJson)
				}
			}
			walk(cmd)
		}
	}
	walk(root)
	for id := range catalog {
		if !seen[id] {
			t.Errorf("%s is published in schema but absent from the live Cobra tree", id)
		}
	}
}

func testFieldParserBindings(t *testing.T) {
	const jsonParser = "common.default_json"
	if _, exists := parsers.FieldParsers[jsonParser]; !exists {
		t.Fatalf("missing %s parser", jsonParser)
	}
	inputs := parsers.FieldInputs{ByFlag: map[string]parsers.FlagInput{
		"probe": {Changed: true, Values: []string{"probe"}},
	}}
	for name, parser := range parsers.FieldParsers {
		_, _, err := parser.Parse(parsers.FieldContext{Field: "Probe"}, inputs)
		cliErr := output.ClassifyError(err)
		invalidJSON := cliErr != nil && cliErr.Failure.Code == "INVALID_JSON_FLAG"
		if want := name == jsonParser; invalidJSON != want {
			t.Errorf("%s reports INVALID_JSON_FLAG for plain text = %t, want %t (err=%v)", name, invalidJSON, want, err)
		}
	}
}

func testRegistrySkeletonConflictGuard(t *testing.T, root string) {
	t.Helper()
	site := frameworkEmissionSite{"internal/cli/registry.go", "buildCLIRegistryCommand"}
	const code = "REQUEST_FLAG_CONFLICT"
	path := filepath.Join(root, filepath.FromSlash(site.file))
	fset, files := parseGoFiles(t, filepath.Dir(path), []string{filepath.Base(path)})
	hits := slices.DeleteFunc(emittedFailureCodes(fset, files, nil), func(hit failureCodeHit) bool {
		return hit.Owner != site.fn || hit.Code != code
	})
	if len(hits) != 1 {
		t.Fatalf("%s: %s emits %s %d times, want exactly one", site.file, site.fn, code, len(hits))
	}
	parents := parentIndex(files[0])
	hit := hits[0]
	for node := range ast.Preorder(files[0]) {
		if node.Pos() == hit.Start {
			if inThenBranch(chainToFile(node, parents), func(cond ast.Expr) bool { return isIdent(cond, "generateSkeleton") }) {
				return
			}
		}
	}
	t.Errorf("%s: %s must be emitted inside the if generateSkeleton guard", hit.pos(), code)
}

func checkFrameworkEmission(t *testing.T, root string, hit failureCodeHit) {
	t.Helper()
	assertCodeExplained(t, hit.Code, hit.pos())
	if !frameworkEmissionAllowed(hit.frameworkSite(root), hit.Code) {
		t.Errorf("%s emits %s without a framework applicability rule or a verified runtime mapping for its emitter", hit.pos(), hit.Code)
	}
}

func frameworkEmissionAllowed(site frameworkEmissionSite, code string) bool {
	return slices.Contains(frameworkCodeEmitters[site], code) ||
		slices.ContainsFunc(runtimeMappedCodes, func(mapping runtimeMapping) bool {
			emitter, ok := runtimeEmitterSites[runtimeEmitterKey{mapping.Via, mapping.Code}]
			return ok && mapping.Code == code && emitter == site
		})
}

func TestFrameworkEmissionRejectsUnrelatedEmitters(t *testing.T) {
	root := auditModuleRoot(t)
	const source = `package cli

func init() { rootCmd.PersistentPreRunE = persistentPreRun }

func persistentPreRun(cmd *cobra.Command, _ []string) error {
	if cmd.Name() == "status" && debugFlag {
		return output.NewUsageError("TTY_REQUIRED", "missing terminal", "use a terminal")
	}
	return nil
}
`
	fset, files := parseSource(t, filepath.Join(root, "internal/cli/root.go"), source)
	hits := emittedFailureCodes(fset, files, nil)
	if len(hits) != 1 {
		t.Fatalf("found %v, want one PersistentPreRunE emission", hits)
	}
	hit := hits[0]
	if site := hit.frameworkSite(root); frameworkEmissionAllowed(site, hit.Code) {
		t.Errorf("%v incorrectly accepted %s through another helper's runtime mapping", site, hit.Code)
	}

	// Check every currently known exception, including peer codes that have no
	// source emitter in the framework (SDK/child-process mappings and the classifier).
	unrelated := frameworkEmissionSite{"internal/cli/root.go", "unrelated"}
	codes := slices.Collect(maps.Keys(frameworkCodePredicates))
	codes = append(codes, classifierFailureCodes...)
	for _, emitted := range frameworkCodeEmitters {
		codes = append(codes, emitted...)
	}
	for _, mapping := range runtimeMappedCodes {
		codes = append(codes, mapping.Code)
	}
	for _, code := range dedupeSorted(codes) {
		if frameworkEmissionAllowed(unrelated, code) {
			t.Errorf("%v incorrectly accepted %s", unrelated, code)
		}
	}
}

func TestFrameworkRuntimeHelperRejectsUnownedCallers(t *testing.T) {
	root := auditModuleRoot(t)
	for _, tc := range []struct {
		name, body, extra, code string
	}{
		{name: "direct TTY", body: "return requireTTY()", code: "TTY_REQUIRED"},
		{name: "indirect TTY", body: "return helper()", extra: "func helper() error { return requireTTY() }", code: "TTY_REQUIRED"},
		{name: "exported TTY bridge", body: "return RequireTTY()", code: "TTY_REQUIRED"},
		{name: "TTY callback", body: "fn := requireTTY; return func() error { return fn() }()", code: "TTY_REQUIRED"},
		{name: "direct positional", body: "return requireOnePositional(\"arg\", \"hint\")(nil, nil)", code: "MISSING_REQUIRED_ARG"},
		{name: "indirect positional", body: "return helper()", extra: "func helper() error { return requireOnePositional(\"arg\", \"hint\")(nil, nil) }", code: "MISSING_REQUIRED_ARG"},
		{name: "positional callback", body: "fn := requireOnePositional; return func() error { return fn(\"arg\", \"hint\")(nil, nil) }()", code: "MISSING_REQUIRED_ARG"},
		{name: "credentials", body: "return config.Validate()", code: "MISSING_CLOUD_CREDENTIALS"},
		{name: "text-only wrapper", body: "return WrapNoJSON(nil)(nil, nil)", code: "UNSUPPORTED_OUTPUT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `package cli

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/config"

func persistentPreRun() error { ` + tc.body + ` }
` + tc.extra
			fset, files := parseSource(t, filepath.Join(root, "internal/cli/root.go"), source)
			wrapperSet, wrapperFiles := parseSource(t, filepath.Join(root, "internal/cli/exports.go"),
				"package cli\nfunc RequireTTY() error { return requireTTY() }")
			refs := slices.Concat(runtimeReferences(root, fset, files, nil, nil), runtimeReferences(root, wrapperSet, wrapperFiles, nil, nil))
			var got []string
			for _, hit := range frameworkRuntimeUses(refs, runtimeCodesBySymbol(refs)) {
				if hit.Owner == "persistentPreRun" {
					got = append(got, hit.Code)
				}
			}
			if !slices.Equal(got, []string{tc.code}) {
				t.Fatalf("persistentPreRun violations = %v, want [%s]", got, tc.code)
			}
		})
	}
}

func TestRuntimeDispatcherExemptionsMatchGuardAndSite(t *testing.T) {
	root := auditModuleRoot(t)
	const allowedNDJSON = `if effectiveOutput() == "ndjson" && !isNDJSONAllowedCommand(cmd) {
		err := invalidNDJSONOutputError(cmd)
		return err
	}`
	const allowedWrapper = `if !spec.SupportsJSON && !spec.SupportsNDJSON {
		cmd.RunE = WrapNoJSON(func() error { return nil })
		return cmd, nil
	}`
	for _, tc := range []struct {
		name, file, fn, body string
		want                 []string
	}{
		{"registered NDJSON guard", "root.go", "persistentPreRun", allowedNDJSON, nil},
		{"renamed NDJSON dispatch", "root.go", "persistentPreRun",
			`if (effectiveOutput() == "ndjson") && !isNDJSONAllowedCommand(command) {
				return invalidNDJSONOutputError(command)
			}`, nil},
		{"widened NDJSON guard", "root.go", "persistentPreRun",
			strings.Replace(allowedNDJSON, "!isNDJSONAllowedCommand(cmd)", `(!isNDJSONAllowedCommand(cmd) || canonicalCommandID(cmd) == "harness.prompt")`, 1),
			[]string{"NDJSON_REQUIRES_STREAM", "UNSUPPORTED_OUTPUT"}},
		{"registered text-only wrapper", "registry.go", "buildCLIRegistryCommand", allowedWrapper, nil},
		{"renamed text-only wrapper", "registry.go", "buildCLIRegistryCommand",
			`if !capabilities.SupportsJSON && !capabilities.SupportsNDJSON {
				target.RunE = WrapNoJSON(func() error { return nil })
				return target, nil
			}`, nil},
		{"wrapper in JSON branch", "registry.go", "buildCLIRegistryCommand", allowedWrapper + `
			if spec.ID == "tool.create" {
				cmd.RunE = WrapNoJSON(func() error { return nil })
			}`, []string{"UNSUPPORTED_OUTPUT"}},
		{"duplicate registered wrapper", "registry.go", "buildCLIRegistryCommand", allowedWrapper + "\n" + allowedWrapper,
			[]string{"UNSUPPORTED_OUTPUT", "UNSUPPORTED_OUTPUT"}},
		{"wrapper in else branch", "registry.go", "buildCLIRegistryCommand",
			`if !spec.SupportsJSON && !spec.SupportsNDJSON {} else { cmd.RunE = WrapNoJSON(func() error { return nil }) }`,
			[]string{"UNSUPPORTED_OUTPUT"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "package cli\nfunc " + tc.fn + "() {\n" + tc.body + "\n}"
			fset, files := parseSource(t, filepath.Join(root, "internal", "cli", tc.file), source)
			refs := runtimeReferences(root, fset, files, nil, nil)
			hits := frameworkRuntimeUses(refs, runtimeCodesBySymbol(refs))
			var got []string
			for _, hit := range hits {
				got = append(got, hit.Code)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("unexpected runtime emissions %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNestedDoctorFailuresRequireCheckPlacement(t *testing.T) {
	const source = `package cli

func doctorFn() (*CmdResult, error) {
	checks := []DoctorCheck{DoctorCheck{
		Failure: output.NewAuthError("MISSING_CLOUD_CREDENTIALS", "missing", "fix").Failure,
	}}
	unrelated := Unrelated{Failure: output.NewAuthError("MISSING_CLOUD_CREDENTIALS", "missing", "fix").Failure}
	if condition {
		return nil, output.NewAuthError("MISSING_CLOUD_CREDENTIALS", "missing", "fix")
	}
	return doctorResult(checks)
}

func classifyDoctorError(err error) *output.CLIError {
	if probeWasUnreachable(message) {
		return output.NewCLIError(&output.Failure{Code: "NETWORK_ERROR"})
	}
	return output.NewCLIError(&output.Failure{Code: "NETWORK_ERROR"})
}
`
	root := auditModuleRoot(t)
	fset, files := parseSource(t, filepath.Join(root, "internal", "cli", "doctor.go"), source)
	nested, exposed := map[string]int{}, map[string]int{}
	for _, hit := range emittedFailureCodes(fset, files, nil) {
		if hit.nested {
			nested[hit.Code]++
		} else {
			exposed[hit.Code]++
			if frameworkEmissionAllowed(hit.frameworkSite(root), hit.Code) {
				t.Errorf("exposed failure %s was allowed at %s", hit.Code, hit.pos())
			}
		}
	}
	if !maps.Equal(nested, map[string]int{"MISSING_CLOUD_CREDENTIALS": 1, "NETWORK_ERROR": 1}) ||
		!maps.Equal(exposed, map[string]int{"MISSING_CLOUD_CREDENTIALS": 2, "NETWORK_ERROR": 1}) {
		t.Fatalf("nested %v, exposed %v", nested, exposed)
	}
}

func TestFrameworkRuntimeHelperEmitterFamily(t *testing.T) {
	root := auditModuleRoot(t)
	codes := runtimeCodesBySymbol(nil)
	for symbol, want := range codes {
		t.Run(symbol.pkg+"/"+symbol.name, func(t *testing.T) {
			const file = "probe.go"
			source := "package probe\nfunc undeclared() { _ = " + symbol.name + " }"
			receiver, method, isMethod := strings.Cut(symbol.name, ".")
			if isMethod {
				source = "package probe\ntype " + receiver + " struct{}\n" +
					"func (" + receiver + ") " + method + "() {}\n" +
					"func undeclared(receiver " + receiver + ") { _ = receiver." + method + " }"
			}
			fset, files := parseSource(t, filepath.Join(root, symbol.pkg, file), source)
			var methods map[ast.Node]runtimeSymbol
			if isMethod {
				methods = runtimeMethodReferences(t, &types.Config{}, modulePath(symbol.pkg), fset, files)
			}
			hits := frameworkRuntimeUses(runtimeReferences(root, fset, files, nil, methods), codes)
			var got []string
			for _, hit := range hits {
				got = append(got, hit.Code)
			}
			if !slices.Equal(dedupeSorted(got), dedupeSorted(want)) {
				t.Errorf("runtime helper violations = %v, want %v", got, want)
			}
		})
	}
}

func TestContradictoryCommandScopesAreUnreachable(t *testing.T) {
	const source = `package sample

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

func nested(api Spec) error {
	if api.Spec.ID == "a" {
		if api.Spec.ID == "b" {
			_ = output.NewUsageError("NEVER_EMITTED", "boom", "fix")
			return helper()
		}
		switch api.Spec.ID {
		case "b":
			return output.NewUsageError("NEVER_EMITTED_SWITCH", "boom", "fix")
		}
		return helper()
	}
	return output.NewUsageError("UNSCOPED", "boom", "fix")
}

func helper() error {
	return output.NewUsageError("SCOPED", "boom", "fix")
}
`
	fset, files := parseSource(t, "sample.go", source)
	want := map[string][]string{"SCOPED": {"a"}, "UNSCOPED": nil}
	for _, hit := range emittedFailureCodes(fset, files, []string{"a", "b"}) {
		scope, ok := want[hit.Code]
		if !ok || !slices.Equal(hit.Scope, scope) {
			t.Errorf("unexpected emission %s with scope %v", hit.Code, hit.Scope)
		}
		delete(want, hit.Code)
	}
	if len(want) > 0 {
		t.Errorf("missing reachable emissions: %v", want)
	}
}

// TestDeclaredFailureCodesReachableWithinPackage is the reverse direction of
// Invariant B: every code a command publishes must be reachable from that
// command. Without it a shared module builder could attribute a code to every
// sibling, or a copy-pasted declaration could survive on a command that has no
// such code path, and the forward check would stay green.
func TestDeclaredFailureCodesReachableWithinPackage(t *testing.T) {
	root := auditModuleRoot(t)
	ctx := auditBuildContext()
	catalog := schemaCatalog(t)
	index := buildAuditIndex(t, ctx, root, catalog)
	registry := commandRegistryForAudit(t)

	usedMappings := map[string]bool{}
	checked := 0
	for _, name := range sortedCommandNames(catalog) {
		schema := catalog[name]
		audit := index.command(t, name)
		module, _ := registry.Lookup(name)
		aggregates := observedCloudFailureAggregation(t, audit, schema)
		if err := checkCloudCredentialContract(schema, module.Descriptor.Spec.AggregatesCloudFailures, aggregates); err != nil {
			t.Error(err)
		}
		for _, code := range schema.Failures {
			if applies := frameworkCodePredicates[code]; applies != nil && applies(schema) {
				continue
			}
			if slices.Contains(classifierFailureCodes, code) {
				continue
			}
			checked++
			if code == missingCloudCredentials && schema.RequiresAuth {
				continue // Checked bidirectionally against credential aggregation above.
			}
			mapping, ok := lookupRuntimeMapping(code, audit)
			if ok {
				usedMappings[mapping.key()] = true
				continue
			}
			if audit.observes(code, module.Descriptor, schema) {
				continue
			}
			t.Errorf("%s declares %s but nothing in %s can emit it; remove the declaration or document the runtime boundary that reaches it", name, code, audit.where())
		}
	}
	minPairs := 135
	if apimeta.BuildChannel == apimeta.Preview {
		minPairs = 263
	}
	if checked < minPairs {
		t.Fatalf("checked only %d (command, code) pairs, want at least %d", checked, minPairs)
	}

	for _, mapping := range runtimeMappedCodes {
		if usedMappings[mapping.key()] {
			continue
		}
		// The forward audit checks for missing declarations. Here, only
		// report unused mappings for codes the channel actually declares.
		schema, published := catalog[mapping.Command]
		if !published || !schema.declares(mapping.Code) {
			continue
		}
		t.Errorf("runtimeMappedCodes[%s] is stale: %s declares %s but %s is not called from its package", mapping.key(), mapping.Command, mapping.Code, mapping.Via)
	}
	t.Logf("checked %d declared (command, code) pairs across %d catalog commands; %d documented runtime boundaries in use", checked, len(catalog), len(usedMappings))
}

// ── runtime-mapped codes ──────────────────────────────────────────────────

// runtimeMapping documents one failure code that a command reaches through a
// shared runtime, SDK or subprocess boundary whose own package does not carry
// the literal code. Each entry names the exact call site, so a command that
// stops calling that boundary turns the entry stale and fails the audit.
//
// The list is deliberately tight: a code is reachable only for the command that
// names the boundary, never for every command that happens to import a package.
type runtimeMapping struct {
	// Command is the published command ID the mapping applies to.
	Command string
	// Code is the failure code the boundary can surface.
	Code string
	// Via names the call site in that command's own package source.
	Via string
}

func (m runtimeMapping) key() string { return m.Command + "/" + m.Code }

// runtimeMappedCodes is grouped by the boundary that carries the code.
var runtimeMappedCodes = []runtimeMapping{
	// cli.ResolveOverlay validates the temporary-instance workflow before any
	// instance exists, so only the two commands that call it can report these.
	{Command: "instance.code.run", Code: "CONFLICTING_FLAGS", Via: "cli.ResolveOverlay"},
	{Command: "instance.code.run", Code: "INVALID_CLEANUP", Via: "cli.ResolveOverlay"},
	{Command: "instance.code.run", Code: "MISSING_INSTANCE", Via: "cli.ResolveOverlay"},
	{Command: "instance.code.run", Code: "MISSING_REQUIRED_FLAG", Via: "cli.ResolveOverlay"},
	{Command: "instance.exec", Code: "CONFLICTING_FLAGS", Via: "cli.ResolveOverlay"},
	{Command: "instance.exec", Code: "INVALID_CLEANUP", Via: "cli.ResolveOverlay"},
	{Command: "instance.exec", Code: "MISSING_INSTANCE", Via: "cli.ResolveOverlay"},
	{Command: "instance.exec", Code: "MISSING_REQUIRED_FLAG", Via: "cli.ResolveOverlay"},

	// The shared NDJSON/stream guards live in internal/cli and are reached by
	// the two streaming commands only.
	{Command: "instance.code.run", Code: "NDJSON_REQUIRES_STREAM", Via: "cli.ValidateNDJSONOnlyForStream"},
	{Command: "instance.code.run", Code: "STREAM_JSON_CONFLICT", Via: "cli.ValidateStreamNotJSON"},
	{Command: "instance.exec", Code: "NDJSON_REQUIRES_STREAM", Via: "cli.ValidateNDJSONOnlyForStream"},
	{Command: "instance.exec", Code: "STREAM_JSON_CONFLICT", Via: "cli.ValidateStreamNotJSON"},

	// Remote execution surfaces the sandbox data-plane exit status. code.run
	// uses exit 255 for remote code; exec and mobile adb forward process exits.
	{Command: "instance.code.run", Code: "REMOTE_CODE_FAILED", Via: "cli.RemoteCodeFailure"},
	{Command: "instance.exec", Code: "REMOTE_COMMAND_FAILED", Via: "cli.RemoteCommandFailure"},
	{Command: "instance.mobile.adb", Code: "REMOTE_COMMAND_FAILED", Via: "cli.RemoteCommandFailure"},
	{Command: "instance.login", Code: "TTY_REQUIRED", Via: "cli.RequireTTY"},

	// The control-plane SDK turns a duplicated ClientToken into a conflict, so
	// only a command whose request accepts ClientToken can report it.
	{Command: "instance.create", Code: "CLIENT_TOKEN_CONFLICT", Via: "request ClientToken"},
	{Command: "tool.create", Code: "CLIENT_TOKEN_CONFLICT", Via: "request ClientToken"},
	{Command: "tool.fork", Code: "CLIENT_TOKEN_CONFLICT", Via: "request ClientToken"},

	// Resource lookups report the SDK not-found code through GetTool/GetInstance.
	{Command: "tool.get", Code: "TOOL_NOT_FOUND", Via: "GetTool"},
	{Command: "tool.fork", Code: "TOOL_NOT_FOUND", Via: "GetTool"},
	{Command: "tool.update", Code: "TOOL_NOT_FOUND", Via: "GetTool"},
	{Command: "tool.create", Code: "TOOL_NOT_FOUND", Via: "GetTool"},
	{Command: "instance.get", Code: "INSTANCE_NOT_FOUND", Via: "GetInstance"},
	{Command: "instance.create", Code: "INSTANCE_NOT_FOUND", Via: "GetInstance"},
	{Command: "instance.login", Code: "INSTANCE_NOT_FOUND", Via: "GetInstance"},
	{Command: "instance.update", Code: "INSTANCE_NOT_FOUND", Via: "GetInstance"},
	{Command: "instance.pause", Code: "INSTANCE_NOT_FOUND", Via: "GetInstance"},
	{Command: "instance.resume", Code: "INSTANCE_NOT_FOUND", Via: "GetInstance"},
	{Command: "instance.debug", Code: "INSTANCE_NOT_FOUND", Via: "GetInstance"},
	{Command: "instance.debug", Code: "CLIENT_TOKEN_CONFLICT", Via: "request ClientToken"},

	// cli.ValidateListenAddress rejects a malformed --address for local listeners.
	{Command: "deployment.proxy", Code: "INVALID_ADDRESS", Via: "cli.ValidateListenAddress"},
	{Command: "instance.proxy", Code: "INVALID_ADDRESS", Via: "cli.ValidateListenAddress"},
	{Command: "harness.proxy", Code: "INVALID_ADDRESS", Via: "cli.ValidateListenAddress"},

	// connect re-surfaces the failure payload the hidden tunnel child writes
	// (see validChildFailure), so the tunnel's local codes reach it unchanged.
	{Command: "instance.mobile.connect", Code: "PORT_IN_USE", Via: "tunnel child failure payload"},
	{Command: "instance.mobile.connect", Code: "TUNNEL_AUTH_FAILED", Via: "tunnel child failure payload"},
	{Command: "instance.mobile.connect", Code: "TUNNEL_ERROR", Via: "tunnel child failure payload"},

	// harness.revision.create --publish --wait delegates publication polling to publish.Publish.
	{Command: "harness.revision.create", Code: "WAIT_FAILED", Via: "publish.Publish"},
	{Command: "harness.revision.create", Code: "WAIT_PREEMPTED", Via: "publish.Publish"},
	{Command: "harness.revision.create", Code: "WAIT_TIMEOUT", Via: "publish.Publish"},
}

type runtimeEmitterKey struct {
	via  string
	code string
}

// Only mappings with an emitter in the scanned framework have entries here.
// Mappings for cloud responses and child processes cannot exempt local emissions.
var runtimeEmitterSites = map[runtimeEmitterKey]frameworkEmissionSite{
	{"cli.ResolveOverlay", "CONFLICTING_FLAGS"}:                   {"internal/cli/overlay/overlay.go", "ResolveOverlay"},
	{"cli.ResolveOverlay", "INVALID_CLEANUP"}:                     {"internal/cli/overlay/overlay.go", "ResolveCleanupPolicy"},
	{"cli.ResolveOverlay", "MISSING_INSTANCE"}:                    {"internal/cli/overlay/overlay.go", "ResolveOverlay"},
	{"cli.ResolveOverlay", "MISSING_REQUIRED_FLAG"}:               {"internal/cli/overlay/overlay.go", "ResolveOverlay"},
	{"cli.ValidateNDJSONOnlyForStream", "NDJSON_REQUIRES_STREAM"}: {"internal/cli/cmdutil.go", "validateNDJSONOnlyForStream"},
	{"cli.ValidateStreamNotJSON", "STREAM_JSON_CONFLICT"}:         {"internal/cli/cmdutil.go", "validateStreamNotJSON"},
	{"cli.RemoteCodeFailure", "REMOTE_CODE_FAILED"}:               {"internal/cli/cmdutil.go", "remoteCodeFailure"},
	{"cli.RemoteCommandFailure", "REMOTE_COMMAND_FAILED"}:         {"internal/cli/cmdutil.go", "remoteCommandFailure"},
	{"cli.RequireTTY", "TTY_REQUIRED"}:                            {"internal/cli/cmdutil.go", "requireTTY"},
	{"cli.ValidateListenAddress", "INVALID_ADDRESS"}:              {"internal/cli/validate.go", "validateListenAddress"},
}

// A runtime bridge may forward the codes of its callee. References to the
// bridge itself still need a command owner.
var runtimeBridges = map[runtimeEdge]bool{
	{"internal/cli/exports.go", "ValidateNDJSONOnlyForStream", "internal/cli", "validateNDJSONOnlyForStream"}:                                        true,
	{"internal/cli/exports.go", "ValidateStreamNotJSON", "internal/cli", "validateStreamNotJSON"}:                                                    true,
	{"internal/cli/exports.go", "RemoteCodeFailure", "internal/cli", "remoteCodeFailure"}:                                                            true,
	{"internal/cli/exports.go", "RemoteCommandFailure", "internal/cli", "remoteCommandFailure"}:                                                      true,
	{"internal/cli/exports.go", "RequireTTY", "internal/cli", "requireTTY"}:                                                                          true,
	{"internal/cli/exports.go", "ValidateListenAddress", "internal/cli", "validateListenAddress"}:                                                    true,
	{"internal/cli/overlay.go", "ResolveOverlay", "internal/cli/overlay", "ResolveOverlay"}:                                                          true,
	{"internal/cli/overlay.go", "ResolveCleanupPolicy", "internal/cli/overlay", "ResolveCleanupPolicy"}:                                              true,
	{"internal/cli/overlay/overlay.go", "ResolveOverlay", "internal/cli/overlay", "ResolveCleanupPolicy"}:                                            true,
	{"internal/apicli/request.go", "validateRequiredFields", "internal/apicli", "missingRequiredFieldError"}:                                         true,
	{"internal/apicli/request.go", "JSONRequestSource.Read", "internal/cli/request", "ReadFlagFrom"}:                                                 true,
	{"internal/apicli/parsers/parsers.go", "parseJSONValue", "internal/apicli/parsers", "readJSONFlagValue"}:                                         true,
	{"internal/apicli/parsers/parsers.go", "defaultJSON", "internal/apicli/parsers", "parseJSONValue"}:                                               true,
	{"internal/cli/request/request.go", "ReadFlag", "internal/cli/request", "readFlagFrom"}:                                                          true,
	{"internal/cli/request/request.go", "ReadFlagFrom", "internal/cli/request", "readFlagFrom"}:                                                      true,
	{"internal/cli/request/request.go", "ParseFlag", "internal/cli/request", "ReadFlag"}:                                                             true,
	{"internal/cli/request/request.go", "ParseJSONFlagValue", "internal/cli/request", "readFlagFrom"}:                                                true,
	{"internal/commands/credential/internal/credentialinput/objects.go", "ParseObjectArrayFlag", "internal/cli/request", "ParseJSONFlagValue"}:       true,
	{"internal/cli/request/request.go", "MergePositional", "internal/cli/request", "ReadFlag"}:                                                       true,
	{"internal/cli/cmdutil.go", "readRequestFlag", "internal/cli/request", "ReadFlag"}:                                                               true,
	{"internal/cli/cmdutil.go", "parseRequestFlag", "internal/cli/request", "ParseFlag"}:                                                             true,
	{"internal/cli/cmdutil.go", "parseJSONFlagValue", "internal/cli/request", "ParseJSONFlagValue"}:                                                  true,
	{"internal/cli/exports.go", "ReadRequestFlag", "internal/cli", "readRequestFlag"}:                                                                true,
	{"internal/cli/exports.go", "ParseRequestFlag", "internal/cli", "parseRequestFlag"}:                                                              true,
	{"internal/cli/exports.go", "ParseJSONFlagValue", "internal/cli", "parseJSONFlagValue"}:                                                          true,
	{"internal/cli/exports.go", "ValidateRequestPayload", "internal/cli", "validateRequestPayload"}:                                                  true,
	{"internal/cli/exports.go", "RequestParseError", "internal/cli", "requestParseError"}:                                                            true,
	{"internal/cli/exports.go", "MergePositionalIntoRequest", "internal/cli", "mergePositionalIntoRequest"}:                                          true,
	{"internal/cli/request_validate.go", "mergePositionalIntoRequest", "internal/cli/request", "MergePositional"}:                                    true,
	{"internal/cli/request_validate.go", "validateRequestPayload", "internal/cli/request", "ValidatePayload"}:                                        true,
	{"internal/cli/request_validate.go", "requestParseError", "internal/cli/request", "ParseError"}:                                                  true,
	{"internal/commands/internal/harnesscli/dataplane.go", "resolveEndpoint", "internal/config", "Validate"}:                                         true,
	{"internal/commands/internal/harnesscli/dataplane.go", "ResolveEndpoint", "internal/commands/internal/harnesscli", "resolveEndpoint"}:            true,
	{"internal/commands/internal/harnesscli/dataplane.go", "PrepareEndpoint", "internal/commands/internal/harnesscli", "resolveEndpoint"}:            true,
	{"internal/commands/internal/harnesscli/input.go", "JSONFlag", "internal/cli/request", "ReadFlagFrom"}:                                           true,
	{"internal/commands/internal/harnesscli/provider.go", "ApplyProviderShortcuts", "internal/commands/internal/harnesscli", "JSONFlag"}:             true,
	{"internal/commands/internal/harnesscli/provider.go", "BuildProviderRequest", "internal/commands/internal/harnesscli", "ApplyProviderShortcuts"}: true,
	{"internal/commands/internal/harnesscli/provider.go", "BuildProviderRequest", "internal/apicli", "RequestBuilder.Build"}:                         true,
	{"internal/commands/internal/harnesscli/list.go", "List", "internal/apicli", "RequestBuilder.Build"}:                                             true,
	{"internal/commands/internal/harnesscli/spec.go", "BuildCreateRequest", "internal/apicli", "RequestBuilder.Build"}:                               true,
	{"internal/commands/internal/harnesscli/spec.go", "BuildUpdateRequest", "internal/apicli", "RequestBuilder.Build"}:                               true,
}

type dispatchSite struct {
	description string
	matches     func([]ast.Node) bool
}

type runtimeDispatcher struct {
	codes []string
	sites []dispatchSite
}

// Each dispatcher may transfer these codes to commands selected by its
// runtime inputs. A site is admitted once and must keep its guard or wiring.
var runtimeDispatchers = map[runtimeEdge]runtimeDispatcher{
	{"internal/cli/root.go", "persistentPreRun", "internal/cli", "invalidNDJSONOutputError"}: {
		codes: []string{"UNSUPPORTED_OUTPUT", "NDJSON_REQUIRES_STREAM"},
		sites: []dispatchSite{{"the unsupported NDJSON branch", func(chain []ast.Node) bool {
			return calledAt(chain) && inThenBranch(chain, ndjsonOutputGuard)
		}}},
	},
	{"internal/cmdtree/build.go", "argsValidator", "internal/cmdtree", "missingRequiredArgsError"}: {
		codes: []string{"MISSING_REQUIRED_ARG"},
		sites: []dispatchSite{{"the missing args branch when --request is absent", func(chain []ast.Node) bool {
			return calledAt(chain) && inThenBranch(chain, missingArgsGuard)
		}}},
	},
	{"internal/cmdtree/build.go", "BuildRequest", "internal/cmdtree", "readFlagValue"}: {
		codes: []string{"CONFLICTING_FLAGS"},
		sites: []dispatchSite{{"the descriptor flag loop", func(chain []ast.Node) bool {
			return calledAt(chain) && slices.ContainsFunc(chain, func(node ast.Node) bool {
				loop, ok := node.(*ast.RangeStmt)
				return ok && isSelectorNamed(loop.X, "Flags")
			})
		}}},
	},
	{"internal/cli/registry.go", "buildCLIRegistryCommand", "internal/cli", "WrapNoJSON"}: {
		codes: []string{"UNSUPPORTED_OUTPUT"},
		sites: []dispatchSite{{"the text-only RunE assignment", func(chain []ast.Node) bool {
			return calledAt(chain) && assignedToField(chain, "RunE") && inThenBranch(chain, textOnlyGuard)
		}}},
	},
	{"internal/cli/registry.go", "AttachCommandRegistry", "internal/cli", "buildCLIRegistryCommand"}: {
		codes: []string{"REQUEST_FLAG_CONFLICT"},
		sites: []dispatchSite{{"the ModuleCommandBuilder option", func(chain []ast.Node) bool {
			return inLiteralField(chain, "cmdtree", "Options", "ModuleCommandBuilder")
		}}},
	},
	{"internal/apicli/request.go", "RequestBuilder.Build", "internal/apicli", "mergePositionals"}: {
		codes: []string{"REQUEST_ARG_CONFLICT"},
		sites: []dispatchSite{{"the raw request path", inRawRequestBranch}},
	},
	{"internal/apicli/request.go", "RequestBuilder.Build", "internal/apicli", "validateRequiredFields"}: {
		codes: []string{"MISSING_REQUIRED_ARG", "MISSING_REQUIRED_FLAG"},
		sites: []dispatchSite{
			{"the raw request path", inRawRequestBranch},
			{"the flag-based request path", func(chain []ast.Node) bool {
				return calledAt(chain) && !inThenBranch(chain, rawRequestGuard)
			}},
		},
	},
	{"internal/apicli/request.go", "RequestBuilder.Build", "internal/apicli", "JSONRequestSource.Read"}: {
		codes: []string{"INVALID_REQUEST_JSON", "INVALID_REQUEST_INPUT"},
		sites: []dispatchSite{{"the raw request source guard", inRawRequestBranch}},
	},
	{"internal/apicli/executor.go", "NewModule", "internal/apicli", "RequestBuilder.Build"}: {
		codes: []string{"REQUEST_FLAG_CONFLICT"},
		sites: []dispatchSite{{"the module runtime handler", func(chain []ast.Node) bool {
			return calledAt(chain) && inLiteralField(chain, "command", "Runtime", "Handler") &&
				inLiteralField(chain, "command", "Module", "Build")
		}}},
	},
	{"internal/apicli/parsers/parsers.go", "", "internal/apicli/parsers", "defaultJSON"}: {
		codes: []string{"INVALID_JSON_FLAG", "INVALID_REQUEST_INPUT"},
		sites: []dispatchSite{{"the common.default_json parser binding", func(chain []ast.Node) bool {
			var jsonEntry bool
			for _, node := range chain {
				switch n := node.(type) {
				case *ast.KeyValueExpr:
					key, _ := stringLiteral(n.Key)
					jsonEntry = key == "common.default_json"
				case *ast.ValueSpec:
					return jsonEntry && slices.ContainsFunc(n.Names, func(name *ast.Ident) bool {
						return name.Name == "FieldParsers"
					})
				}
			}
			return false
		}}},
	},
	{"internal/apicli/parsers/parsers.go", "defaultInt", "internal/apicli/parsers", "ParsePositionalInt"}: {
		codes: []string{"INVALID_POSITIONAL_ARG"},
		sites: []dispatchSite{{"the positional input branch", func(chain []ast.Node) bool {
			return calledAt(chain) && inThenBranch(chain, func(cond ast.Expr) bool {
				return isSelectorNamed(cond, "Positional")
			})
		}}},
	},
	{"internal/apicli/request.go", "mergePositionals", "internal/apicli/parsers", "ParsePositionalInt"}: {
		codes: []string{"INVALID_POSITIONAL_ARG"},
		sites: []dispatchSite{{"the default integer parser branch", func(chain []ast.Node) bool {
			return calledAt(chain) && inThenBranch(chain, func(cond ast.Expr) bool {
				field, value := binaryOperands(cond, token.EQL)
				parserID, _ := stringLiteral(value)
				return isSelectorNamed(field, "Parser") && parserID == "common.default_int"
			})
		}}},
	},
	// The hidden tunnel's public caller checks credentials before launching it.
	{"internal/commands/instance/mobile/tunnel/command.go", "runtimeDeps", "internal/config", "Validate"}: {
		codes: []string{"MISSING_CLOUD_CREDENTIALS"},
		sites: []dispatchSite{{"the default ValidateConfig dependency", func(chain []ast.Node) bool {
			return assignedToField(chain, "ValidateConfig") && inThenBranch(chain, func(cond ast.Expr) bool {
				field, value := binaryOperands(cond, token.EQL)
				return isSelectorNamed(field, "ValidateConfig") && isIdent(value, "nil")
			})
		}}},
	},
	{"internal/cli/doctor.go", "doctorErrorCheck", "internal/cli", "classifyDoctorError"}: {
		codes: []string{"NETWORK_ERROR"},
		sites: []dispatchSite{{"the DoctorCheck builder", calledAt}},
	},
}

func calledAt(chain []ast.Node) bool {
	expr := chain[0]
	for _, node := range chain[1:] {
		switch n := node.(type) {
		case *ast.ParenExpr:
			expr = n
		case *ast.CallExpr:
			return n.Fun == expr
		default:
			return false
		}
	}
	return false
}

func inThenBranch(chain []ast.Node, matches func(ast.Expr) bool) bool {
	for i, node := range chain[1:] {
		if stmt, ok := node.(*ast.IfStmt); ok && chain[i] == stmt.Body && matches(ast.Unparen(stmt.Cond)) {
			return true
		}
	}
	return false
}

func inLiteralField(chain []ast.Node, pkg, typ, name string) bool {
	for i, node := range chain[1:] {
		literal, ok := node.(*ast.CompositeLit)
		if !ok {
			continue
		}
		field, ok := chain[i].(*ast.KeyValueExpr)
		if ok && isIdent(field.Key, name) && hasName(literal.Type, pkg, typ) {
			return true
		}
	}
	return false
}

func assignedToField(chain []ast.Node, field string) bool {
	for _, node := range chain {
		if stmt, ok := node.(*ast.AssignStmt); ok {
			return len(stmt.Lhs) == 1 && isSelectorNamed(stmt.Lhs[0], field)
		}
	}
	return false
}

func hasName(expr ast.Expr, pkg, name string) bool {
	ident, qualifier, ok := calleeInfo(ast.Unparen(expr))
	return ok && ident == name && qualifier == pkg
}

func isSelectorNamed(expr ast.Expr, name string) bool {
	sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
	return ok && sel.Sel.Name == name
}

func binaryOperands(expr ast.Expr, op token.Token) (ast.Expr, ast.Expr) {
	if n, ok := ast.Unparen(expr).(*ast.BinaryExpr); ok && n.Op == op {
		return ast.Unparen(n.X), ast.Unparen(n.Y)
	}
	return nil, nil
}

func negatedExpr(expr ast.Expr) ast.Expr {
	if n, ok := ast.Unparen(expr).(*ast.UnaryExpr); ok && n.Op == token.NOT {
		return ast.Unparen(n.X)
	}
	return nil
}

func ndjsonOutputGuard(cond ast.Expr) bool {
	format, disallowed := binaryOperands(cond, token.LAND)
	mode, value := binaryOperands(format, token.EQL)
	getOutput, readsOutput := mode.(*ast.CallExpr)
	notAllowed, checksCommand := negatedExpr(disallowed).(*ast.CallExpr)
	selected, _ := stringLiteral(value)
	return readsOutput && hasName(getOutput.Fun, "", "effectiveOutput") && selected == "ndjson" &&
		checksCommand && hasName(notAllowed.Fun, "", "isNDJSONAllowedCommand")
}

func missingArgsGuard(cond ast.Expr) bool {
	count, notRequest := binaryOperands(cond, token.LAND)
	actual, _ := binaryOperands(count, token.LSS)
	length, readsLength := actual.(*ast.CallExpr)
	changed, checksFlag := negatedExpr(notRequest).(*ast.CallExpr)
	if !readsLength || !hasName(length.Fun, "", "len") || !checksFlag ||
		!isSelectorNamed(changed.Fun, "Changed") || len(changed.Args) != 1 {
		return false
	}
	flag, _ := stringLiteral(changed.Args[0])
	return flag == "request"
}

func textOnlyGuard(cond ast.Expr) bool {
	jsonTerm, ndjsonTerm := binaryOperands(cond, token.LAND)
	json, checksJSON := negatedExpr(jsonTerm).(*ast.SelectorExpr)
	ndjson, checksNDJSON := negatedExpr(ndjsonTerm).(*ast.SelectorExpr)
	if !checksJSON || !checksNDJSON || json.Sel.Name != "SupportsJSON" || ndjson.Sel.Name != "SupportsNDJSON" {
		return false
	}
	spec, ok := ast.Unparen(json.X).(*ast.Ident)
	return ok && isIdent(ast.Unparen(ndjson.X), spec.Name)
}

func rawRequestGuard(cond ast.Expr) bool {
	field, value := binaryOperands(cond, token.NEQ)
	return isSelectorNamed(field, "rawRequest") && isIdent(value, "nil")
}

func inRawRequestBranch(chain []ast.Node) bool {
	return calledAt(chain) && inThenBranch(chain, rawRequestGuard)
}

type runtimeEdge struct {
	file, caller, pkg, target string
}

type runtimeSymbol struct {
	pkg  string
	name string
}

type runtimeReference struct {
	caller        frameworkEmissionSite
	target        runtimeSymbol
	start         token.Pos
	pos           token.Position
	scope         []string
	dispatchSite  int
	dispatchCodes []string
}

// runtimeReferences records function references as edges. This includes direct
// calls, closures, and functions assigned or passed around as values.
func runtimeReferences(root string, fset *token.FileSet, files []*ast.File, all []string, methods map[ast.Node]runtimeSymbol) []runtimeReference {
	var refs []runtimeReference
	type dispatcherSite struct {
		edge runtimeEdge
		site int
	}
	counts := map[dispatcherSite]int{}
	callScopes := functionCallScopes(files, nil)
	for _, file := range files {
		parents := parentIndex(file)
		imports := fileImportMap(file)
		path, _ := filepath.Rel(root, fset.PositionFor(file.Pos(), false).Filename)
		path = filepath.ToSlash(path)
		dir := filepath.ToSlash(filepath.Dir(path))
		ast.Inspect(file, func(node ast.Node) bool {
			target := methods[node]
			if target == (runtimeSymbol{}) {
				target = referencedRuntimeSymbol(node, parents[node], dir, imports)
			}
			if target == (runtimeSymbol{}) {
				return true
			}
			scope, unreachable := enclosingScope(node, parents)
			if unreachable {
				return true
			}
			chain := chainToFile(node, parents)
			owner := enclosingFunc(chain)
			ref := runtimeReference{
				caller: frameworkEmissionSite{path, owner}, target: target,
				start: node.Pos(), pos: fset.PositionFor(node.Pos(), false), scope: scope,
			}
			if dispatcher, ok := runtimeDispatchers[ref.edge()]; ok {
				if i := slices.IndexFunc(dispatcher.sites, func(site dispatchSite) bool { return site.matches(chain) }); i >= 0 {
					ref.dispatchSite = i
					counts[dispatcherSite{ref.edge(), i}]++
					ref.dispatchCodes = dispatcher.codes
				}
			}
			if len(scope) == 0 {
				scope = callScopes[owner]
			}
			if scoped, ok := scopedToCommands(scope, all); ok {
				ref.scope = scoped
				refs = append(refs, ref)
			}
			return true
		})
	}
	for i := range refs {
		ref := &refs[i]
		if len(ref.dispatchCodes) > 0 && counts[dispatcherSite{ref.edge(), ref.dispatchSite}] != 1 {
			ref.dispatchCodes = nil
		}
	}
	return refs
}

// Use the running toolchain's export data to resolve methods without
// confusing unrelated receivers that happen to use the same method name.
func runtimeTypeConfig(t *testing.T, ctx build.Context, root string) *types.Config {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-export", "-f", "{{.ImportPath}}\t{{.Export}}",
		"-tags="+strings.Join(ctx.BuildTags, ","), "./internal/...")
	cmd.Dir = root
	list, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("resolve audit imports: %v\n%s", err, list)
	}
	exports := map[string]string{}
	for line := range strings.SplitSeq(string(list), "\n") {
		if path, file, ok := strings.Cut(line, "\t"); ok && file != "" {
			exports[path] = file
		}
	}
	return &types.Config{
		Sizes: types.SizesFor("gc", ctx.GOARCH),
		Importer: importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) {
			return os.Open(exports[path])
		}),
	}
}

func runtimeMethodReferences(t *testing.T, cfg *types.Config, path string, fset *token.FileSet, files []*ast.File) map[ast.Node]runtimeSymbol {
	t.Helper()
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	if _, err := cfg.Check(path, fset, files, info); err != nil {
		t.Fatalf("resolve runtime methods: %v", err)
	}
	methods := map[ast.Node]runtimeSymbol{}
	for expr, selection := range info.Selections {
		fn, ok := selection.Obj().(*types.Func)
		if !ok || fn.Pkg() == nil {
			continue
		}
		dir, ok := strings.CutPrefix(fn.Pkg().Path(), modulePathPrefix)
		if !ok {
			continue
		}
		receiver := types.Unalias(fn.Signature().Recv().Type())
		if pointer, ok := receiver.(*types.Pointer); ok {
			receiver = types.Unalias(pointer.Elem())
		}
		if named, ok := receiver.(*types.Named); ok {
			name := named.Obj().Name()
			if dir == "internal/apicli" && name == "RequestSource" && fn.Name() == "Read" {
				// The request builder's default implementation is JSONRequestSource.
				name = "JSONRequestSource"
			}
			methods[expr] = runtimeSymbol{dir, name + "." + fn.Name()}
		}
	}
	return methods
}

func referencedRuntimeSymbol(node, parent ast.Node, dir string, imports map[string]string) runtimeSymbol {
	switch n := node.(type) {
	case *ast.SelectorExpr:
		if pkg, ok := n.X.(*ast.Ident); ok {
			if name, ok := strings.CutPrefix(imports[pkg.Name], modulePathPrefix); ok {
				return runtimeSymbol{name, n.Sel.Name}
			}
		}
	case *ast.Ident:
		switch p := parent.(type) {
		case *ast.SelectorExpr, *ast.Field, *ast.TypeSpec, *ast.File, *ast.ImportSpec:
			return runtimeSymbol{}
		case *ast.ValueSpec:
			if slices.Contains(p.Names, n) {
				return runtimeSymbol{}
			}
		case *ast.FuncDecl:
			if p.Name == n {
				return runtimeSymbol{}
			}
		case *ast.KeyValueExpr:
			if p.Key == n {
				return runtimeSymbol{}
			}
		}
		return runtimeSymbol{dir, n.Name}
	}
	return runtimeSymbol{}
}

func (r runtimeReference) edge() runtimeEdge {
	return runtimeEdge{r.caller.file, r.caller.fn, r.target.pkg, r.target.name}
}

func (r runtimeReference) hit(code string) failureCodeHit {
	return failureCodeHit{Code: code, Pos: r.pos, Start: r.start, Scope: r.scope, Owner: r.caller.fn}
}

func (r runtimeReference) hits(codes []string) []failureCodeHit {
	edge := r.edge()
	if runtimeBridges[edge] {
		return nil
	}
	var hits []failureCodeHit
	for _, code := range codes {
		if !slices.Contains(r.dispatchCodes, code) {
			hits = append(hits, r.hit(code))
		}
	}
	return hits
}

func frameworkRuntimeUses(refs []runtimeReference, codes map[runtimeSymbol][]string) []failureCodeHit {
	var hits []failureCodeHit
	for _, ref := range refs {
		hits = append(hits, ref.hits(codes[ref.target])...)
	}
	return hits
}

func checkRuntimeDispatcherSites(t *testing.T, refs []runtimeReference) {
	t.Helper()
	seen := map[runtimeEdge][]int{}
	for _, ref := range refs {
		if len(ref.dispatchCodes) > 0 {
			seen[ref.edge()] = append(seen[ref.edge()], ref.dispatchSite)
		}
	}
	for edge, dispatcher := range runtimeDispatchers {
		for i, site := range dispatcher.sites {
			if !slices.Contains(seen[edge], i) {
				t.Errorf("%s: %s must reference %s exactly once in %s", edge.file, edge.caller, edge.target, site.description)
			}
		}
	}
}

func commandRuntimeUses(refs []runtimeReference, codes map[runtimeSymbol][]string, owners []string, catalog map[string]commandSchema) []failureCodeHit {
	var hits []failureCodeHit
	for _, ref := range refs {
		for _, hit := range ref.hits(codes[ref.target]) {
			if ref.target == (runtimeSymbol{"internal/apicli", "RequestBuilder.Build"}) && hit.Code == "REQUEST_FLAG_CONFLICT" && len(owners) > 0 {
				// Build can report a flag conflict only if this command exposes --request.
				scope := hit.Scope
				if len(scope) == 0 {
					scope = owners
				}
				hit.Scope = slices.DeleteFunc(slices.Clone(scope), func(name string) bool {
					return !catalog[name].hasFlag("request")
				})
				if len(hit.Scope) == 0 {
					continue
				}
			}
			hits = append(hits, hit)
		}
	}
	return hits
}

// Follow edges back from the emitters. Keep traversing past a bridge or a
// built-in helper so its callers are checked even when the inner edge is legal.
func runtimeCodesBySymbol(refs []runtimeReference) map[runtimeSymbol][]string {
	codes := map[runtimeSymbol][]string{}
	var pending []runtimeSymbol
	add := func(symbol runtimeSymbol, code string) {
		if !slices.Contains(codes[symbol], code) {
			codes[symbol] = append(codes[symbol], code)
			pending = append(pending, symbol)
		}
	}
	for key, site := range runtimeEmitterSites {
		add(runtimeSymbol{filepath.ToSlash(filepath.Dir(site.file)), site.fn}, key.code)
	}
	for site, emitted := range frameworkCodeEmitters {
		for _, code := range emitted {
			if !slices.Contains(universalFrameworkCodes, code) {
				add(runtimeSymbol{filepath.ToSlash(filepath.Dir(site.file)), site.fn}, code)
			}
		}
	}
	// Only the reference that stores this classification in a DoctorCheck is exempt.
	add(runtimeSymbol{"internal/cli", "classifyDoctorError"}, "NETWORK_ERROR")

	callers := map[runtimeSymbol][]runtimeReference{}
	for _, ref := range refs {
		if ref.caller.fn == "" || ref.caller.fn == "init" {
			continue
		}
		callers[ref.target] = append(callers[ref.target], ref)
	}
	for len(pending) > 0 {
		target := pending[0]
		pending = pending[1:]
		for _, ref := range callers[target] {
			caller := runtimeSymbol{filepath.ToSlash(filepath.Dir(ref.caller.file)), ref.caller.fn}
			for _, code := range codes[target] {
				if !slices.Contains(ref.dispatchCodes, code) {
					add(caller, code)
				}
			}
		}
	}
	return codes
}

// runtimeBoundaryHints records source expressions for boundaries that cannot
// be followed directly to a CLI-owned emitter, such as SDK and child errors.
func runtimeBoundaryHints(files []*ast.File) map[string]bool {
	hints := map[string]bool{}
	for _, file := range files {
		imports := fileImportMap(file)
		for node := range ast.Preorder(file) {
			switch n := node.(type) {
			case *ast.KeyValueExpr:
				if isIdent(n.Key, "ClientToken") {
					hints["request ClientToken"] = true
				}
			case *ast.Ident:
				if n.Name == "clientTokenProperty" {
					hints["request ClientToken"] = true
				}
			case *ast.BasicLit:
				if value, ok := stringLiteral(n); ok && value == "ClientToken" {
					hints["request ClientToken"] = true
				}
			case *ast.SelectorExpr:
				switch n.Sel.Name {
				case "ClientToken":
					hints["request ClientToken"] = true
				case "GetTool", "GetInstance":
					hints[n.Sel.Name] = true
				case "StartTunnel":
					hints["tunnel child failure payload"] = true
				}
				if receiver, ok := n.X.(*ast.Ident); ok {
					switch imports[receiver.Name] {
					case modulePathPrefix + "internal/cli":
						hints["cli."+n.Sel.Name] = true
					case modulePathPrefix + "internal/commands/harness/revision/publish":
						hints["publish."+n.Sel.Name] = true
					}
				}
			}
		}
	}
	return hints
}

func lookupRuntimeMapping(code string, audit commandAudit) (runtimeMapping, bool) {
	for _, mapping := range runtimeMappedCodes {
		if mapping.Code == code && mapping.Command == audit.name && audit.runtimeHints[mapping.Via] {
			return mapping, true
		}
	}
	return runtimeMapping{}, false
}

func TestRuntimeMappingRequiresClientTokenSyntax(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"comment", `// clientTokenProperty, ClientToken:, .ClientToken, "ClientToken"`, false},
		{"unrelated name", `_ = replacedClientToken`, false},
		{"unrelated string", `_ = "Set a ClientToken on the request"`, false},
		{"field", `_ = Request{ClientToken: token}`, true},
		{"selector", `req.ClientToken = token`, true},
		{"property constant", `req[clientTokenProperty] = token`, true},
		{"property literal", `req["ClientToken"] = token`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, files := parseSource(t, "probe.go", "package probe\nfunc build() {\n"+tc.body+"\n}")
			audit := commandAudit{name: "tool.create", runtimeHints: runtimeBoundaryHints(files)}
			if _, got := lookupRuntimeMapping("CLIENT_TOKEN_CONFLICT", audit); got != tc.want {
				t.Errorf("ClientToken reachability = %t, want %t", got, tc.want)
			}
		})
	}
}

// ── audit index ───────────────────────────────────────────────────────────

// auditIndex ties the published catalog to the packages that build it.
type auditIndex struct {
	root               string
	packages           []auditedPackage
	byName             map[string][]int
	helpers            map[string]map[string][]string
	builtins           map[string]commandAudit
	builtinOwners      map[token.Pos][]string
	cliEmissions       []failureCodeHit
	unownedRuntimeUses []failureCodeHit
}

type auditedPackage struct {
	dir          string
	commands     []string
	emissions    []failureCodeHit
	runtimeHints map[string]bool
}

// scope returns the catalog command IDs an emission belongs to.
func (p auditedPackage) scope(hit failureCodeHit) []string {
	if len(hit.Scope) > 0 {
		return hit.Scope
	}
	return p.commands
}

// commandAudit is the reachability view of one published command.
type commandAudit struct {
	name         string
	dirs         []string
	runtimeHints map[string]bool
	emitted      map[string]bool
	helperCodes  map[string]bool
}

func (a commandAudit) where() string {
	if len(a.dirs) == 0 {
		return "any package"
	}
	return strings.Join(a.dirs, ", ")
}

// observes reports evidence from source emitters and registered runtime inputs.
func (a commandAudit) observes(code string, desc command.Descriptor, schema commandSchema) bool {
	if applies := descriptorCodePredicates[code]; applies != nil && applies(desc, schema) {
		return true
	}
	return a.emitted[code] || a.helperCodes[code]
}

func buildAuditIndex(t *testing.T, ctx build.Context, root string, catalog map[string]commandSchema) *auditIndex {
	t.Helper()
	index := &auditIndex{
		root:    root,
		byName:  map[string][]int{},
		helpers: helperRuntimeFailureGroups(t, root, ctx),
	}
	dir := filepath.Join(root, "internal", "cli")
	cliSet, cliFiles := parseGoFiles(t, dir, activeGoFiles(t, ctx, dir))
	typesConfig := runtimeTypeConfig(t, ctx, root)
	cliRefs := runtimeReferences(root, cliSet, cliFiles, nil, runtimeMethodReferences(t, typesConfig, modulePath("internal/cli"), cliSet, cliFiles))
	otherSources := append(slices.Clone(frameworkSources), internalHelperPackages(t, root)...)
	var frameworkRefs []runtimeReference
	for _, source := range otherSources {
		abs := filepath.Join(root, filepath.FromSlash(source))
		fset, files := parseGoFiles(t, abs, activeGoFiles(t, ctx, abs))
		methods := runtimeMethodReferences(t, typesConfig, modulePath(source), fset, files)
		frameworkRefs = append(frameworkRefs, runtimeReferences(root, fset, files, nil, methods)...)
	}
	wrapped, wiring := builtinWrappedHandlers(cliFiles)
	builtinWiring := map[token.Pos]bool{}
	for name, handler := range wrapped {
		if _, ok := catalog[name]; ok {
			builtinWiring[handler.Pos()] = true
		}
	}
	cliRefs = slices.DeleteFunc(cliRefs, func(ref runtimeReference) bool { return builtinWiring[ref.start] })
	sharedRefs := slices.Concat(cliRefs, frameworkRefs)
	runtimeCodes := runtimeCodesBySymbol(sharedRefs)
	index.unownedRuntimeUses = frameworkRuntimeUses(frameworkRefs, runtimeCodes)
	for _, pkg := range commandPackages(t, ctx, filepath.Join(root, "internal", "commands"), catalog) {
		rel, err := filepath.Rel(root, pkg.dir)
		if err != nil {
			t.Fatalf("relativize %s: %v", pkg.dir, err)
		}
		fset, files := parseGoFiles(t, pkg.dir, pkg.files)
		emissions := emittedFailureCodes(fset, files, nil)
		methods := runtimeMethodReferences(t, typesConfig, modulePath(filepath.ToSlash(rel)), fset, files)
		refs := runtimeReferences(root, fset, files, pkg.commands, methods)
		for _, ref := range refs {
			if len(ref.dispatchCodes) > 0 {
				sharedRefs = append(sharedRefs, ref)
			}
		}
		hits := commandRuntimeUses(refs, runtimeCodes, pkg.commands, catalog)
		if len(pkg.commands) == 0 {
			index.unownedRuntimeUses = append(index.unownedRuntimeUses, hits...)
		} else {
			emissions = append(emissions, hits...)
		}
		index.packages = append(index.packages, auditedPackage{
			dir:          filepath.ToSlash(rel),
			commands:     pkg.commands,
			emissions:    emissions,
			runtimeHints: runtimeBoundaryHints(files),
		})
		for _, commandID := range pkg.commands {
			index.byName[commandID] = append(index.byName[commandID], len(index.packages)-1)
		}
	}
	checkRuntimeDispatcherSites(t, sharedRefs)
	index.cliEmissions = emittedFailureCodes(cliSet, cliFiles, nil)
	cliRuntimeUses := frameworkRuntimeUses(cliRefs, runtimeCodes)
	index.indexBuiltinCommands(t, catalog, cliSet, cliFiles, wrapped, wiring, cliRuntimeUses)
	for _, hit := range cliRuntimeUses {
		if len(index.builtinOwners[hit.Start]) == 0 {
			index.unownedRuntimeUses = append(index.unownedRuntimeUses, hit)
		} else {
			index.cliEmissions = append(index.cliEmissions, hit)
		}
	}
	return index
}

// indexBuiltinCommands scans the whole active package once. Published leaves
// with no registry owner must resolve to an actual built-in Cobra handler.
// Direct handlers are located via their function PC. For wrappers, read the
// handler expression at the RunE assignment because the PC may be the wrapper.
func (i *auditIndex) indexBuiltinCommands(t *testing.T, catalog map[string]commandSchema, fset *token.FileSet, files []*ast.File, wrapped map[string]ast.Expr, wiring map[string][]ast.Expr, runtimeUses []failureCodeHit) {
	t.Helper()
	i.builtins = map[string]commandAudit{}
	i.builtinOwners = map[token.Pos][]string{}
	emissions := slices.Concat(i.cliEmissions, runtimeUses)

	functions := map[string]*ast.BlockStmt{}
	for _, file := range files {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Body != nil {
				functions[fn.Name.Name] = fn.Body
			}
		}
	}
	root := cli.RootCmd()
	root.InitDefaultHelpCmd()
	for _, name := range sortedCommandNames(catalog) {
		if catalog[name].Kind != "command" || len(i.byName[name]) > 0 {
			continue
		}
		cmd, remaining, err := root.Find(strings.Split(name, "."))
		if err != nil || len(remaining) != 0 || strings.Join(strings.Fields(cmd.CommandPath())[1:], ".") != name || !cmd.Runnable() {
			t.Fatalf("%s has no registry owner and did not resolve to a live built-in command: %v", name, err)
		}
		var body *ast.BlockStmt
		switch handler := wrapped[name].(type) {
		case *ast.Ident:
			body = functions[handler.Name]
		case *ast.FuncLit:
			body = handler.Body
		default:
			entry := reflect.ValueOf(cmd.RunE)
			if cmd.RunE == nil {
				entry = reflect.ValueOf(cmd.Run)
			}
			fn := runtime.FuncForPC(entry.Pointer())
			file, line := fn.FileLine(entry.Pointer())
			for _, parsed := range files {
				ast.Inspect(parsed, func(node ast.Node) bool {
					switch node := node.(type) {
					case *ast.FuncDecl:
						if at := fset.Position(node.Pos()); filepath.Base(at.Filename) == filepath.Base(file) && at.Line == line {
							body = node.Body
						}
					case *ast.FuncLit:
						if at := fset.Position(node.Pos()); filepath.Base(at.Filename) == filepath.Base(file) && at.Line == line {
							body = node.Body
						}
					}
					return true
				})
			}
		}
		if body == nil {
			t.Fatalf("cannot locate the implementing function for built-in command %s", name)
		}
		audit := commandAudit{name: name, emitted: map[string]bool{}}
		for _, expr := range wiring[name] {
			for _, hit := range runtimeUses {
				if expr.Pos() <= hit.Start && hit.Start < expr.End() {
					audit.emitted[hit.Code] = true
					i.builtinOwners[hit.Start] = append(i.builtinOwners[hit.Start], name)
				}
			}
		}
		seen := map[*ast.BlockStmt]bool{}
		var visit func(*ast.BlockStmt)
		visit = func(body *ast.BlockStmt) {
			if seen[body] {
				return
			}
			seen[body] = true
			file := "internal/cli/" + filepath.Base(fset.Position(body.Pos()).Filename)
			if !slices.Contains(audit.dirs, file) {
				audit.dirs = append(audit.dirs, file)
			}
			for _, hit := range emissions {
				if body.Pos() <= hit.Start && hit.Start < body.End() &&
					!hit.nested {
					audit.emitted[hit.Code] = true
					i.builtinOwners[hit.Start] = append(i.builtinOwners[hit.Start], name)
				}
			}
			ast.Inspect(body, func(node ast.Node) bool {
				if callee, ok := node.(*ast.Ident); ok && functions[callee.Name] != nil {
					visit(functions[callee.Name])
				}
				return true
			})
		}
		visit(body)
		i.builtins[name] = audit
	}
}

func builtinWrappedHandlers(files []*ast.File) (map[string]ast.Expr, map[string][]ast.Expr) {
	handlers := map[string]ast.Expr{}
	wiring := map[string][]ast.Expr{}
	for _, file := range files {
		var descriptorIDs []string
		var textWrapper *ast.CallExpr
		ast.Inspect(file, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok && isIdent(call.Fun, "registerBuiltinSchemaDescriptor") {
				ast.Inspect(call, func(node ast.Node) bool {
					if field, ok := node.(*ast.KeyValueExpr); ok && isIdent(field.Key, "ID") {
						if id, ok := stringLiteral(field.Value); ok {
							descriptorIDs = append(descriptorIDs, id)
						}
					}
					return true
				})
			}
			if decl, ok := node.(*ast.CompositeLit); ok {
				indexBuiltinArgsWiring(decl, wiring)
			}
			var expr ast.Expr
			switch node := node.(type) {
			case *ast.AssignStmt:
				if len(node.Lhs) == 1 {
					if selector, ok := node.Lhs[0].(*ast.SelectorExpr); ok && selector.Sel.Name == "RunE" {
						expr = node.Rhs[0]
					}
				}
			case *ast.KeyValueExpr:
				if isIdent(node.Key, "RunE") {
					expr = node.Value
				}
			}
			if call, ok := expr.(*ast.CallExpr); ok {
				switch {
				case isIdent(call.Fun, "Wrap") && len(call.Args) == 2:
					if id, ok := stringLiteral(call.Args[0]); ok {
						handlers[id] = call.Args[1]
					}
				case isIdent(call.Fun, "WrapNoJSON") && len(call.Args) == 1:
					textWrapper = call
				}
			}
			return true
		})
		if textWrapper != nil && len(descriptorIDs) == 1 {
			id := descriptorIDs[0]
			handlers[id] = textWrapper.Args[0]
			wiring[id] = append(wiring[id], textWrapper.Fun)
		}
	}
	return handlers, wiring
}

// The Args slot is part of the built-in command's runtime contract.
func indexBuiltinArgsWiring(decl *ast.CompositeLit, wiring map[string][]ast.Expr) {
	selector, ok := decl.Type.(*ast.SelectorExpr)
	if !ok || !isIdent(selector.X, "cobra") || selector.Sel.Name != "Command" {
		return
	}
	var name string
	var args ast.Expr
	for _, expr := range decl.Elts {
		if field, ok := expr.(*ast.KeyValueExpr); ok {
			switch {
			case isIdent(field.Key, "Use"):
				if use, ok := stringLiteral(field.Value); ok {
					name, _, _ = strings.Cut(use, " ")
				}
			case isIdent(field.Key, "Args"):
				args = field.Value
			}
		}
	}
	if name != "" && args != nil {
		wiring[name] = append(wiring[name], args)
	}
}

// command returns the reachability view of one published command.
func (i *auditIndex) command(t *testing.T, name string) commandAudit {
	t.Helper()
	audit := commandAudit{name: name, emitted: map[string]bool{}, helperCodes: map[string]bool{}, runtimeHints: map[string]bool{}}
	if builtin, ok := i.builtins[name]; ok {
		return builtin
	}
	for _, position := range i.byName[name] {
		pkg := i.packages[position]
		audit.dirs = append(audit.dirs, pkg.dir)
		maps.Copy(audit.runtimeHints, pkg.runtimeHints)
		for _, hit := range pkg.emissions {
			if len(hit.Scope) == 0 || slices.Contains(hit.Scope, name) {
				audit.emitted[hit.Code] = true
			}
		}
		for _, hit := range helperCallEmissionsFor(t, auditBuildContext(), filepath.Join(i.root, filepath.FromSlash(pkg.dir)), i.helpers, []string{name}) {
			if len(hit.Scope) == 0 || slices.Contains(hit.Scope, name) {
				audit.helperCodes[hit.Code] = true
			}
		}
	}
	return audit
}

func sortedCommandNames(catalog map[string]commandSchema) []string {
	out := make([]string, 0, len(catalog))
	for name := range catalog {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

const modulePathPrefix = "github.com/TencentCloudAgentRuntime/ags-cli/"

func modulePath(rel string) string { return modulePathPrefix + rel }

func fileImportMap(file *ast.File) map[string]string {
	out := map[string]string{}
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		out[name] = path
	}
	return out
}

func isDescriptorFailureWiringCall(funcName string) bool {
	return funcName == "MergeFailureCodes" || strings.HasSuffix(funcName, "FailureCodes")
}

func codesFromHelperCall(call *ast.CallExpr, imports map[string]string, groups map[string]map[string][]string) []string {
	funcName, alias, ok := calleeInfo(call.Fun)
	if !ok || alias == "" || isDescriptorFailureWiringCall(funcName) {
		return nil
	}
	pkgPath := imports[alias]
	codes := groups[pkgPath][funcName]
	switch pkgPath {
	case modulePath("internal/commands/internal/resourcewait"):
		return resourceWaitHelperCodes(funcName, call, codes)
	case modulePath("internal/commands/internal/harnesscli"):
		return harnessCLIHelperCodes(funcName, call, codes)
	}
	return codes
}

func resourceWaitHelperCodes(funcName string, call *ast.CallExpr, codes []string) []string {
	var operation string
	switch funcName {
	case "WaitForDeploymentDeletion", "WaitForHarnessDeletion", "WaitForTool", "WaitForInstance":
		// These policies never return the Preempted decision.
		return withoutFailureCodes(codes, "WAIT_PREEMPTED")
	case "WaitForInstanceWithPolicy", "WaitForToolWithPolicy":
		operation = resourceWaitOperationFromCall(call)
	}
	switch operation {
	case "Delete":
		// Bulk instance/tool delete handlers aggregate per-item wait errors
		// into PARTIAL_DELETE_FAILED.
		return nil
	case "Get", "Update":
		return withoutFailureCodes(codes, "WAIT_PREEMPTED")
	}
	return codes
}

func harnessCLIHelperCodes(funcName string, call *ast.CallExpr, codes []string) []string {
	switch funcName {
	case "BuildUpdateRequest":
		// --session-space-id '' clears the session space on update; INVALID_SESSION_SPACE is create-only.
		return withoutFailureCodes(codes, "INVALID_SESSION_SPACE")
	case "BuildProviderRequest":
		// Dual stdin hits REQUEST_FLAG_CONFLICT first; create (update=false) never emits NOTHING_TO_UPDATE.
		drop := []string{"STDIN_CONFLICT"}
		if len(call.Args) >= 3 && isIdent(ast.Unparen(call.Args[2]), "false") {
			drop = append(drop, "NOTHING_TO_UPDATE")
		}
		return withoutFailureCodes(codes, drop...)
	default:
		return codes
	}
}

func withoutFailureCodes(codes []string, drop ...string) []string {
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		if !slices.Contains(drop, code) {
			out = append(out, code)
		}
	}
	return out
}

func resourceWaitOperationFromCall(call *ast.CallExpr) string {
	if len(call.Args) < 4 {
		return ""
	}
	policy := call.Args[3]
	policyCall, ok := policy.(*ast.CallExpr)
	if !ok {
		return ""
	}
	name, _, ok := calleeInfo(policyCall.Fun)
	if !ok || (name != "InstancePolicy" && name != "ToolPolicy") || len(policyCall.Args) == 0 {
		return ""
	}
	op, _, _ := calleeInfo(ast.Unparen(policyCall.Args[0]))
	if value, ok := strings.CutPrefix(op, "Operation"); ok {
		return value
	}
	return ""
}

// helperRuntimeFailureGroups maps each helper module and exported runtime
// function to the failure codes that function can emit. Descriptor wiring such
// as `FooFailureCodes()` is intentionally absent.
func helperRuntimeFailureGroups(t *testing.T, root string, ctx build.Context) map[string]map[string][]string {
	t.Helper()
	out := map[string]map[string][]string{}
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() != "failurecodes.go" {
			return err
		}
		dir := filepath.Dir(path)
		rel, relErr := filepath.Rel(root, dir)
		if relErr != nil {
			return relErr
		}
		mod := modulePath(filepath.ToSlash(rel))
		names := activeGoFiles(t, ctx, dir)
		if len(names) == 0 {
			return nil
		}
		fset, files := parseGoFiles(t, dir, names)
		allHits := emittedFailureCodes(fset, files, nil)
		direct := map[string][]string{}
		callGraph := map[string][]string{}
		for _, file := range files {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				name := fn.Name.Name
				if fn.Recv != nil {
					name = localTypeName(fn.Recv.List[0].Type) + "." + name
				}
				bodyStart := fn.Body.Pos()
				bodyEnd := fn.Body.End()
				var codes []string
				for _, hit := range allHits {
					if hit.Start < bodyStart || hit.Start > bodyEnd {
						continue
					}
					if !slices.Contains(codes, hit.Code) {
						codes = append(codes, hit.Code)
					}
				}
				direct[name] = codes
				receiverTypes := map[string]string{}
				if fn.Recv != nil {
					field := fn.Recv.List[0]
					for _, receiver := range field.Names {
						receiverTypes[receiver.Name] = localTypeName(field.Type)
					}
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if decl, ok := n.(*ast.ValueSpec); ok {
						for _, variable := range decl.Names {
							receiverTypes[variable.Name] = localTypeName(decl.Type)
						}
					}
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					callee := localHelperCallee(call.Fun, receiverTypes)
					if callee == "" {
						return true
					}
					if !slices.Contains(callGraph[name], callee) {
						callGraph[name] = append(callGraph[name], callee)
					}
					return true
				})
			}
		}
		funcs := expandHelperRuntimeCodes(direct, callGraph)
		if len(funcs) > 0 {
			out[mod] = funcs
		}
		_ = fset
		return nil
	})
	if err != nil {
		t.Fatalf("walk runtime helper failure groups: %v", err)
	}
	return out
}

func localHelperCallee(fun ast.Expr, receiverTypes map[string]string) string {
	name, pkg, ok := calleeInfo(fun)
	if !ok {
		return ""
	}
	if pkg == "" {
		return name
	}
	if receiver := receiverTypes[pkg]; receiver != "" {
		return receiver + "." + name
	}
	return ""
}

func localTypeName(expr ast.Expr) string {
	if pointer, ok := expr.(*ast.StarExpr); ok {
		expr = pointer.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

func helperCallEmissionsFor(t *testing.T, ctx build.Context, absDir string, groups map[string]map[string][]string, all []string) []failureCodeHit {
	t.Helper()
	files := activeGoFiles(t, ctx, absDir)
	if len(files) == 0 {
		return nil
	}
	fset, parsed := parseGoFiles(t, absDir, files)
	pkgConsts := packageLevelStringConsts(parsed)
	callScopes := functionCallScopes(parsed, pkgConsts)
	var hits []failureCodeHit
	for _, file := range parsed {
		parents := parentIndex(file)
		imports := fileImportMap(file)
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			if !helperCallIsRuntime(call, parents) {
				return true
			}
			codes := codesFromHelperCall(call, imports, groups)
			if len(codes) == 0 {
				return true
			}
			scope, unreachable := enclosingScope(call, parents)
			if unreachable {
				return true
			}
			if len(scope) == 0 {
				scope = callScopes[enclosingFunc(chainToFile(call, parents))]
			}
			for _, code := range codes {
				if !failureCodePattern.MatchString(code) {
					continue
				}
				if scoped, ok := scopedToCommands(scope, all); ok {
					hits = append(hits, failureCodeHit{
						Code:  code,
						Pos:   fset.Position(call.Pos()),
						Start: call.Pos(),
						Scope: scoped,
					})
				}
			}
			return true
		})
	}
	return hits
}

func expandHelperRuntimeCodes(direct map[string][]string, callGraph map[string][]string) map[string][]string {
	out := map[string][]string{}
	var walk func(name string, stack map[string]bool) []string
	walk = func(name string, stack map[string]bool) []string {
		if stack[name] {
			return nil
		}
		stack[name] = true
		codes := slices.Clone(direct[name])
		for _, callee := range callGraph[name] {
			for _, code := range walk(callee, stack) {
				if !slices.Contains(codes, code) {
					codes = append(codes, code)
				}
			}
		}
		delete(stack, name)
		return codes
	}
	for name := range direct {
		codes := walk(name, map[string]bool{})
		if len(codes) > 0 {
			out[name] = codes
		}
	}
	return out
}

// helperCallIsRuntime reports whether a helper call can surface a failure
// through the command handler rather than schema wiring alone.
func helperCallIsRuntime(call *ast.CallExpr, parents map[ast.Node]ast.Node) bool {
	chain := chainToFile(call, parents)
	for _, node := range chain {
		if lit, ok := node.(*ast.FuncLit); ok && (isCommandHandlerFuncLit(lit, parents) || isWorkflowHandlerFuncLit(lit, parents)) {
			return true
		}
	}
	fn := enclosingFunc(chain)
	if fn == "" {
		return false
	}
	if isDescriptorWiringFunc(fn) {
		return false
	}
	return true
}

func isCommandHandlerFuncLit(lit *ast.FuncLit, parents map[ast.Node]ast.Node) bool {
	call, ok := parents[lit].(*ast.CallExpr)
	if !ok {
		return false
	}
	name, _, ok := calleeInfo(call.Fun)
	return ok && name == "HandlerFunc"
}

func isWorkflowHandlerFuncLit(lit *ast.FuncLit, parents map[ast.Node]ast.Node) bool {
	call, ok := parents[lit].(*ast.CallExpr)
	if !ok {
		return false
	}
	name, pkg, ok := calleeInfo(call.Fun)
	if !ok {
		return false
	}
	return pkg != "" && (name == "Mixed" || name == "API")
}

func isDescriptorWiringFunc(name string) bool {
	switch name {
	case "Module", "GeneratedModule", "APIDescriptor":
		return true
	default:
		return false
	}
}

// ── command packages ──────────────────────────────────────────────────────

// commandPackage is one directory of registry command modules.
type commandPackage struct {
	dir      string
	files    []string
	commands []string
}

// commandPackages discovers every registry command package by walking
// internal/commands. The shared helper subtree is skipped: it is covered by
// TestSharedHelperFailureCodesComplete.
func commandPackages(t *testing.T, ctx build.Context, commandsRoot string, catalog map[string]commandSchema) []commandPackage {
	t.Helper()
	var out []commandPackage
	err := filepath.WalkDir(commandsRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(commandsRoot, path)
		if err != nil {
			return err
		}
		if rel == "internal" || strings.HasPrefix(rel, "internal"+string(filepath.Separator)) {
			return filepath.SkipDir
		}
		files := activeGoFiles(t, ctx, path)
		if len(files) == 0 {
			return nil
		}
		ids := commandIDsIn(t, path, files)
		commands := make([]string, 0, len(ids))
		for _, id := range ids {
			if _, ok := catalog[id]; ok {
				commands = append(commands, id)
			}
		}
		if len(commands) == 0 {
			// Module helper directories (for example
			// precacheimagecleanuppolicy) own no ID of their own; their codes
			// belong to the commands in the subdirectories they serve.
			commands = descendantCommandIDs(t, ctx, path, catalog)
		}
		out = append(out, commandPackage{dir: path, files: files, commands: commands})
		return nil
	})
	if err != nil {
		t.Fatalf("walk command packages: %v", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].dir < out[j].dir })
	return out
}

// descendantCommandIDs collects the catalog command IDs declared below dir.
func descendantCommandIDs(t *testing.T, ctx build.Context, dir string, catalog map[string]commandSchema) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.IsDir() || path == dir {
			return err
		}
		for _, id := range commandIDsIn(t, path, activeGoFiles(t, ctx, path)) {
			if _, ok := catalog[id]; ok && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	sort.Strings(out)
	return out
}

// commandIDsIn extracts the command IDs a package declares, either through
// `Spec{ID: "..."}` composite literals or `spec.ID = "..."` assignments.
func commandIDsIn(t *testing.T, dir string, names []string) []string {
	t.Helper()
	_, files := parseGoFiles(t, dir, names)
	var ids []string
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.KeyValueExpr:
				if !isIdent(n.Key, "ID") {
					return true
				}
				if lit, ok := stringLiteral(n.Value); ok && !slices.Contains(ids, lit) {
					ids = append(ids, lit)
				}
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "ID" || i >= len(n.Rhs) {
						continue
					}
					if lit, ok := stringLiteral(n.Rhs[i]); ok && !slices.Contains(ids, lit) {
						ids = append(ids, lit)
					}
				}
			}
			return true
		})
	}
	sort.Strings(ids)
	return ids
}

// ── emission extraction ───────────────────────────────────────────────────

// failureCodeHit is one emitted failure code, where it was found and the
// published command IDs that can reach it.
type failureCodeHit struct {
	Code   string
	Pos    token.Position
	Start  token.Pos
	Scope  []string
	Owner  string
	nested bool
}

func (h failureCodeHit) pos() string { return h.Pos.String() }

func (h failureCodeHit) frameworkSite(root string) frameworkEmissionSite {
	file, _ := filepath.Rel(root, h.Pos.Filename)
	return frameworkEmissionSite{filepath.ToSlash(file), h.Owner}
}

// emittedFailureCodes resolves every failure-code literal in the files and
// records which commands can reach it. An empty scope means the emission is not
// command-specific and applies to every command the package builds.
func emittedFailureCodes(fset *token.FileSet, files []*ast.File, all []string) []failureCodeHit {
	pkgConsts := packageLevelStringConsts(files)
	codeParams := codeParamIndexes(files)
	callScopes := functionCallScopes(files, pkgConsts)
	var hits []failureCodeHit
	for _, file := range files {
		parents := parentIndex(file)
		add := func(node ast.Node, code string) {
			if !failureCodePattern.MatchString(code) {
				return
			}
			scope, unreachable := enclosingScope(node, parents)
			if unreachable {
				return
			}
			chain := chainToFile(node, parents)
			owner := enclosingFunc(chain)
			if len(scope) == 0 {
				scope = callScopes[owner]
			}
			if scoped, ok := scopedToCommands(scope, all); !ok {
				return
			} else {
				hits = append(hits, failureCodeHit{Code: code, Pos: fset.PositionFor(node.Pos(), false), Start: node.Pos(), Scope: scoped, Owner: owner,
					nested: file.Name.Name == "cli" && filepath.Base(fset.Position(file.Pos()).Filename) == "doctor.go" && isNestedFrameworkFailure(owner, code, chain),
				})
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if node == nil {
				return true
			}
			consts := stringConstsAt(node, parents, pkgConsts, file)
			switch n := node.(type) {
			case *ast.CallExpr:
				name, pkg, ok := calleeInfo(n.Fun)
				if !ok {
					return true
				}
				if isFailureFactory(name, pkg) {
					for _, arg := range n.Args {
						if lit, ok := resolveCode(arg, consts); ok {
							add(arg, lit)
						}
					}
					return true
				}
				if pkg != "" {
					return true
				}
				// The explain catalog lookup reads failure codes as search keys.
				if file.Name.Name == "cli" && name == "affectedCommands" {
					return true
				}
				for _, index := range codeParams[name] {
					if index >= len(n.Args) {
						continue
					}
					if lit, ok := resolveCode(n.Args[index], consts); ok {
						add(n.Args[index], lit)
					}
				}
			case *ast.KeyValueExpr:
				if !isFailureCodeName(n.Key) {
					return true
				}
				if lit, ok := resolveCode(n.Value, consts); ok {
					add(n.Value, lit)
				}
			case *ast.AssignStmt:
				for i, rhs := range n.Rhs {
					if i >= len(n.Lhs) || !assignsFailureCode(n.Lhs[i]) {
						continue
					}
					if lit, ok := resolveCode(rhs, consts); ok {
						add(rhs, lit)
					}
				}
			}
			return true
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].pos() == hits[j].pos() {
			return hits[i].Code < hits[j].Code
		}
		return hits[i].pos() < hits[j].pos()
	})
	return hits
}

// functionCallScopes maps each package-level function to the union of the
// api.Spec.ID guards at its call sites, so a validation helper inherits the
// scope of the branch that calls it. A function with any unguarded call site, or
// with no call site at all, is not narrowed.
func functionCallScopes(files []*ast.File, consts map[string]string) map[string][]string {
	scopes := map[string][]string{}
	unguarded := map[string]bool{}
	for _, file := range files {
		parents := parentIndex(file)
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			name, pkg, ok := calleeInfo(call.Fun)
			if !ok || pkg != "" || name == "" {
				return true
			}
			caller := enclosingFunc(chainToFile(call, parents))
			if caller == "" {
				return true
			}
			scope, unreachable := enclosingScope(call, parents)
			if unreachable {
				return true
			}
			if len(scope) == 0 {
				unguarded[name] = true
				return true
			}
			_ = consts
			scopes[name] = append(scopes[name], scope...)
			return true
		})
	}
	for name := range unguarded {
		delete(scopes, name)
	}
	for name, scope := range scopes {
		scopes[name] = dedupeSorted(scope)
	}
	return scopes
}

// chainToFile returns the bottom-up ancestor chain of node, ending at the file.
func chainToFile(node ast.Node, parents map[ast.Node]ast.Node) []ast.Node {
	var chain []ast.Node
	for current := node; current != nil; current = parents[current] {
		chain = append(chain, current)
	}
	return chain
}

// enclosingFunc returns the nearest named function, qualified for methods.
func enclosingFunc(chain []ast.Node) string {
	for _, node := range chain {
		if fn, ok := node.(*ast.FuncDecl); ok {
			if fn.Recv == nil {
				return fn.Name.Name
			}
			return localTypeName(fn.Recv.List[0].Type) + "." + fn.Name.Name
		}
	}
	return ""
}

// dedupeSorted returns the distinct values in sorted order.
func dedupeSorted(values []string) []string {
	out := slices.Clone(values)
	sort.Strings(out)
	return slices.Compact(out)
}

// emittedCodesIn returns the distinct codes emitted by the package in dir.
func emittedCodesIn(t *testing.T, dir string, names []string) []string {
	t.Helper()
	fset, files := parseGoFiles(t, dir, names)
	var codes []string
	for _, hit := range emittedFailureCodes(fset, files, nil) {
		if !slices.Contains(codes, hit.Code) {
			codes = append(codes, hit.Code)
		}
	}
	sort.Strings(codes)
	return codes
}

// emittedFailureCodesFor accepts either a package directory or a single file.
func emittedFailureCodesFor(t *testing.T, ctx build.Context, path string) []failureCodeHit {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.IsDir() {
		fset, files := parseGoFiles(t, path, activeGoFiles(t, ctx, path))
		return emittedFailureCodes(fset, files, nil)
	}
	fset, files := parseGoFiles(t, filepath.Dir(path), []string{filepath.Base(path)})
	return emittedFailureCodes(fset, files, nil)
}

const maxConstResolutionIterations = 64

// packageLevelStringConsts resolves package-scope string consts to literals with
// a bounded fixed point, so sibling functions never overwrite each other.
func packageLevelStringConsts(files []*ast.File) map[string]string {
	out := map[string]string{}
	for iter := 0; iter < maxConstResolutionIterations; iter++ {
		changed := false
		for _, file := range files {
			for _, decl := range file.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				if mergeValueSpecs(out, gen.Specs) {
					changed = true
				}
			}
		}
		if !changed {
			return out
		}
	}
	return out
}

// stringConstsAt merges package-level consts with each enclosing block along
// the chain so a function-local alias shadows siblings without leaking.
func stringConstsAt(node ast.Node, parents map[ast.Node]ast.Node, packageConsts map[string]string, file *ast.File) map[string]string {
	if node == nil {
		return map[string]string{}
	}
	chain := chainToFile(node, parents)
	merged := map[string]string{}
	for key, value := range packageConsts {
		merged[key] = value
	}
	// chain[0] is node; walk outward so inner blocks win.
	before := node.Pos()
	for i := len(chain) - 1; i >= 0; i-- {
		if block, ok := chain[i].(*ast.BlockStmt); ok {
			mergeBlockConstsBefore(merged, block, before)
		}
	}
	return merged
}

func mergeBlockConstsBefore(into map[string]string, block *ast.BlockStmt, before token.Pos) {
	type constSpec struct {
		pos  token.Pos
		spec *ast.ValueSpec
	}
	var pending []constSpec
	for _, stmt := range block.List {
		declStmt, ok := stmt.(*ast.DeclStmt)
		if !ok {
			continue
		}
		gen, ok := declStmt.Decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok || valueSpec.End() >= before {
				continue
			}
			pending = append(pending, constSpec{pos: valueSpec.Pos(), spec: valueSpec})
		}
	}
	slices.SortFunc(pending, func(a, b constSpec) int {
		if a.pos < b.pos {
			return -1
		}
		if a.pos > b.pos {
			return 1
		}
		return 0
	})
	for _, item := range pending {
		valueSpec := item.spec
		if len(valueSpec.Names) != 1 || len(valueSpec.Values) != 1 {
			continue
		}
		name := valueSpec.Names[0].Name
		if literal, ok := stringLiteral(valueSpec.Values[0]); ok {
			into[name] = literal
			continue
		}
		if id, ok := valueSpec.Values[0].(*ast.Ident); ok {
			if value, found := into[id.Name]; found {
				into[name] = value
			}
		}
	}
}

func mergeValueSpecs(into map[string]string, specs []ast.Spec) bool {
	changed := false
	for _, spec := range specs {
		valueSpec, ok := spec.(*ast.ValueSpec)
		if !ok || len(valueSpec.Names) != 1 || len(valueSpec.Values) != 1 {
			continue
		}
		name := valueSpec.Names[0].Name
		if literal, ok := stringLiteral(valueSpec.Values[0]); ok {
			if into[name] != literal {
				into[name] = literal
				changed = true
			}
			continue
		}
		if id, ok := valueSpec.Values[0].(*ast.Ident); ok {
			if value, found := into[id.Name]; found && into[name] != value {
				into[name] = value
				changed = true
			}
		}
	}
	return changed
}

// TestPackageStringConstResolution proves scoped const resolution terminates
// and preserves independent function aliases.
func TestPackageStringConstResolution(t *testing.T) {
	const source = `package sample

func one() {
	const code = "CODE_A"
	_ = code
}

func two() {
	const code = "CODE_B"
	_ = code
}

func chain() {
	const c1 = "CODE_CHAIN"
	const c2 = c1
	const c3 = c2
	_ = c3
}
`
	fset, files := parseSource(t, "sample.go", source)
	pkgConsts := packageLevelStringConsts(files)
	if len(pkgConsts) != 0 {
		t.Fatalf("package consts = %v, want none", pkgConsts)
	}
	parents := parentIndex(files[0])
	var chainConsts map[string]string
	ast.Inspect(files[0], func(n ast.Node) bool {
		if call, ok := n.(*ast.Ident); ok && call.Name == "c3" {
			chainConsts = stringConstsAt(call, parents, pkgConsts, files[0])
			return false
		}
		return true
	})
	if got, ok := resolveCode(&ast.Ident{Name: "c3"}, chainConsts); !ok || got != "CODE_CHAIN" {
		t.Fatalf("c3 resolved to %q (ok=%t), want CODE_CHAIN", got, ok)
	}
	for _, hit := range emittedFailureCodes(fset, files, nil) {
		t.Fatalf("unexpected emission %s", hit.Code)
	}

	// Synthetic emissions through scoped aliases must resolve independently.
	const withEmissions = `package sample

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

func one() {
	const code = "CODE_A"
	_ = code
	return output.NewUsageError(code, "one", "")
}

func two() {
	const code = "CODE_B"
	return output.NewUsageError(code, "two", "")
}
`
	fset, files = parseSource(t, "sample_emit.go", withEmissions)
	byCode := map[string]string{}
	for _, hit := range emittedFailureCodes(fset, files, nil) {
		byCode[hit.Code] = hit.Code
	}
	if byCode["CODE_A"] == "" || byCode["CODE_B"] == "" {
		t.Fatalf("emissions = %v, want CODE_A and CODE_B", byCode)
	}

	const shadowSource = `package sample

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

const sharedCode = "PACKAGE_CODE"

func shadow() {
	_ = sharedCode
	const sharedCode = "LOCAL_CODE"
	_ = output.NewUsageError(sharedCode, "shadow", "")
}
`
	fset, files = parseSource(t, "shadow.go", shadowSource)
	pkgConsts = packageLevelStringConsts(files)
	parents = parentIndex(files[0])
	var localDeclPos token.Pos
	var beforeRef *ast.Ident
	ast.Inspect(files[0], func(n ast.Node) bool {
		if fn, ok := n.(*ast.FuncDecl); ok && fn.Name.Name == "shadow" && fn.Body != nil && localDeclPos == 0 {
			for _, stmt := range fn.Body.List {
				declStmt, ok := stmt.(*ast.DeclStmt)
				if !ok {
					continue
				}
				gen, ok := declStmt.Decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "sharedCode" {
						continue
					}
					localDeclPos = vs.Pos()
				}
			}
		}
		if id, ok := n.(*ast.Ident); ok {
			if id.Name != "sharedCode" || id.Obj != nil || localDeclPos == 0 {
				return true
			}
			if id.Pos() < localDeclPos && (beforeRef == nil || id.Pos() < beforeRef.Pos()) {
				beforeRef = id
			}
		}
		return true
	})
	if beforeRef == nil {
		t.Fatal("no reference before shadowing local const")
	}
	if got, ok := resolveCode(beforeRef, stringConstsAt(beforeRef, parents, pkgConsts, files[0])); !ok || got != "PACKAGE_CODE" {
		t.Fatalf("reference before local const resolved to %q (ok=%t), want PACKAGE_CODE", got, ok)
	}
	for _, hit := range emittedFailureCodes(fset, files, nil) {
		if hit.Code != "LOCAL_CODE" {
			t.Fatalf("emission = %s, want only LOCAL_CODE after shadowing", hit.Code)
		}
	}

	const aliasShadowSource = `package sample

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

const pkgConst = "PACKAGE_LEVEL"

func aliasShadow() {
	const alias = pkgConst
	const pkgConst = "SHADOWED"
	_ = output.NewUsageError(alias, "alias", "")
	_ = output.NewUsageError(pkgConst, "shadow", "")
}
`
	_, files = parseSource(t, "alias_shadow.go", aliasShadowSource)
	pkgConsts = packageLevelStringConsts(files)
	parents = parentIndex(files[0])
	var aliasRef, shadowRef *ast.Ident
	ast.Inspect(files[0], func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "NewUsageError" {
			return true
		}
		if id, ok := call.Args[0].(*ast.Ident); ok {
			switch id.Name {
			case "alias":
				aliasRef = id
			case "pkgConst":
				shadowRef = id
			}
		}
		return true
	})
	if aliasRef == nil || shadowRef == nil {
		t.Fatal("missing const alias references in aliasShadow")
	}
	if got, ok := resolveCode(aliasRef, stringConstsAt(aliasRef, parents, pkgConsts, files[0])); !ok || got != "PACKAGE_LEVEL" {
		t.Fatalf("alias resolved to %q (ok=%t), want PACKAGE_LEVEL", got, ok)
	}
	if got, ok := resolveCode(shadowRef, stringConstsAt(shadowRef, parents, pkgConsts, files[0])); !ok || got != "SHADOWED" {
		t.Fatalf("shadowed pkgConst reference resolved to %q (ok=%t), want SHADOWED", got, ok)
	}
}

func TestHelperCallScopeDisjointCommands(t *testing.T) {
	const source = `package sample

import (
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func build(api command.API) error {
	if api.Spec.ID == "sample.one" {
		return output.NewUsageError("FAKE_HELPER_SCOPE", "boom", "fix")
	}
	return nil
}
`
	fset, files := parseSource(t, "sample_helper_scope.go", source)
	hits := emittedFailureCodes(fset, files, []string{"sample.two"})
	for _, hit := range hits {
		if hit.Code == "FAKE_HELPER_SCOPE" {
			t.Fatalf("scoped helper emission credited to sample.two: %+v", hit)
		}
	}
}

// resolveCode resolves an expression in a failure-code position to its literal,
// following a package string const.
func resolveCode(expr ast.Expr, consts map[string]string) (string, bool) {
	if lit, ok := stringLiteral(expr); ok {
		return lit, true
	}
	if id, ok := expr.(*ast.Ident); ok {
		value, found := consts[id.Name]
		return value, found
	}
	return "", false
}

// parentIndex maps every node to its parent within the file.
func parentIndex(file *ast.File) map[ast.Node]ast.Node {
	parents := map[ast.Node]ast.Node{}
	var stack []ast.Node
	ast.Inspect(file, func(node ast.Node) bool {
		if node == nil {
			stack = stack[:len(stack)-1]
			return false
		}
		if len(stack) > 0 {
			parents[node] = stack[len(stack)-1]
		}
		stack = append(stack, node)
		return true
	})
	return parents
}

// enclosingScope collects the `api.Spec.ID` constraints that restrict node. The
// bool is true when nested guards contradict each other and the branch is dead.
func enclosingScope(node ast.Node, parents map[ast.Node]ast.Node) ([]string, bool) {
	chain := chainToFile(node, parents)
	var scope []string
	// Walk top-down so an inner guard can narrow an outer one; the descendants
	// of chain[i] are chain[:i].
	for i := len(chain) - 1; i >= 0; i-- {
		var allowed []string
		switch n := chain[i].(type) {
		case *ast.IfStmt:
			eq, neq, ok := idConstraints(n.Cond)
			if !ok {
				continue
			}
			if slices.Contains(chain[:i], ast.Node(n.Body)) {
				allowed = eq
			} else if n.Else != nil && slices.Contains(chain[:i], ast.Node(n.Else)) {
				allowed = neq
			}
		case *ast.CaseClause:
			if !isSpecIDSwitch(chain, i) {
				continue
			}
			for _, expr := range n.List {
				if lit, ok := stringLiteral(expr); ok {
					allowed = append(allowed, lit)
				}
			}
		}
		var unreachable bool
		scope, unreachable = intersectScope(scope, allowed)
		if unreachable {
			return nil, true
		}
	}
	return scope, false
}

// intersectScope narrows the running scope by allowed. An empty running scope
// with a non-empty allowed set starts from allowed. The bool is true when both
// sides were already restricted but share no command ids.
func intersectScope(scope, allowed []string) ([]string, bool) {
	if len(allowed) == 0 {
		return scope, false
	}
	if len(scope) == 0 {
		return dedupeSorted(allowed), false
	}
	var out []string
	for _, name := range scope {
		if slices.Contains(allowed, name) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, false
}

// narrowScope keeps the scope entries the package can actually publish.
func narrowScope(scope, all []string) []string {
	if len(scope) == 0 || len(all) == 0 {
		return dedupeSorted(scope)
	}
	var out []string
	for _, name := range scope {
		if slices.Contains(all, name) {
			out = append(out, name)
		}
	}
	return dedupeSorted(out)
}

// scopedToCommands maps a hit to the commands it can reach. An empty scope
// before narrowing means the emission is package-global; a non-empty scope that
// shares nothing with all is a true miss and must not be credited to every cmd.
func scopedToCommands(scope, all []string) ([]string, bool) {
	if len(scope) == 0 {
		return nil, true
	}
	if len(all) == 0 {
		return dedupeSorted(scope), true
	}
	narrowed := narrowScope(scope, all)
	if len(narrowed) == 0 {
		return nil, false
	}
	return narrowed, true
}

// idConstraints reads the `api.Spec.ID` constraints a condition imposes. The
// then-branch sees eq, the else-branch sees neq. A condition that mixes && or ||
// with anything unparseable is not narrowed.
func idConstraints(cond ast.Expr) (eq, neq []string, ok bool) {
	binary, isBinary := cond.(*ast.BinaryExpr)
	if !isBinary {
		return nil, nil, false
	}
	switch binary.Op {
	case token.LAND:
		leftEq, leftNeq, leftOK := idConstraints(binary.X)
		rightEq, rightNeq, rightOK := idConstraints(binary.Y)
		if !leftOK && !rightOK {
			return nil, nil, false
		}
		return append(leftEq, rightEq...), append(leftNeq, rightNeq...), true
	case token.LOR:
		// `a == "x" || a == "y"`: only a pure disjunction of equalities
		// restricts the then-branch.
		leftEq, leftNeq, leftOK := idConstraints(binary.X)
		rightEq, rightNeq, rightOK := idConstraints(binary.Y)
		if !leftOK || !rightOK || len(leftNeq) > 0 || len(rightNeq) > 0 {
			return nil, nil, false
		}
		return append(leftEq, rightEq...), nil, true
	case token.EQL, token.NEQ:
		literal, isID := specIDComparison(binary)
		if !isID {
			return nil, nil, false
		}
		if binary.Op == token.EQL {
			return []string{literal}, nil, true
		}
		// `api.Spec.ID != "x"`: only the else-branch is narrowed.
		return nil, []string{literal}, true
	}
	return nil, nil, false
}

// specIDComparison reports whether the expression compares `api.Spec.ID` with a
// string literal.
func specIDComparison(expr *ast.BinaryExpr) (string, bool) {
	selector, literal := expr.X, expr.Y
	if _, isLiteral := stringLiteral(expr.X); isLiteral {
		selector, literal = expr.Y, expr.X
	}
	if !isSpecIDSelector(selector) {
		return "", false
	}
	value, ok := stringLiteral(literal)
	if !ok {
		return "", false
	}
	return value, true
}

func isSpecIDSelector(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "ID" {
		return false
	}
	spec, ok := sel.X.(*ast.SelectorExpr)
	return ok && spec.Sel.Name == "Spec"
}

// isSpecIDSwitch reports whether chain[i] is a case clause of a switch on
// `api.Spec.ID`. The clause's parent is the switch body block.
func isSpecIDSwitch(chain []ast.Node, i int) bool {
	for j := i + 1; j < len(chain); j++ {
		if block, ok := chain[j].(*ast.BlockStmt); ok {
			if j+1 >= len(chain) {
				return false
			}
			switchStmt, isSwitch := chain[j+1].(*ast.SwitchStmt)
			if !isSwitch || switchStmt.Body != block || switchStmt.Tag == nil {
				return false
			}
			return isSpecIDSelector(switchStmt.Tag)
		}
		if _, ok := chain[j].(*ast.CaseClause); ok {
			return false
		}
	}
	return false
}

// codeParamIndexes maps local functions to the argument positions whose
// parameter is a failure code, so `daemonFailure(code, ...)` and
// `validateIDs(value, failureCode)` are followed without a hard-coded list.
func codeParamIndexes(files []*ast.File) map[string][]int {
	out := map[string][]int{}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Type.Params == nil {
				continue
			}
			var indexes []int
			position := 0
			for _, field := range fn.Type.Params.List {
				if len(field.Names) == 0 {
					position++
					continue
				}
				for _, name := range field.Names {
					if isFailureCodeName(name) {
						indexes = append(indexes, position)
					}
					position++
				}
			}
			if len(indexes) > 0 {
				out[fn.Name.Name] = indexes
			}
		}
	}
	return out
}

// isFailureFactory reports whether a call constructs a failure payload. The
// stdlib string constructors are excluded: their literal is a message, not a
// failure code.
func isFailureFactory(name, pkg string) bool {
	if (pkg == "fmt" && name == "Errorf") || (pkg == "errors" && name == "New") {
		return false
	}
	lower := strings.ToLower(name)
	return strings.Contains(lower, "error") || strings.Contains(lower, "failure")
}

// isFailureCodeName reports whether an identifier names a failure code.
func isFailureCodeName(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	if !ok {
		return false
	}
	lower := strings.ToLower(id.Name)
	return lower == "code" || strings.HasSuffix(lower, "code")
}

// assignsFailureCode reports whether an assignment target holds a failure code.
func assignsFailureCode(expr ast.Expr) bool {
	switch target := expr.(type) {
	case *ast.Ident:
		return isFailureCodeName(target)
	case *ast.SelectorExpr:
		return isFailureCodeName(target.Sel)
	}
	return false
}

func calleeInfo(fun ast.Expr) (name, pkg string, ok bool) {
	switch callee := fun.(type) {
	case *ast.IndexExpr:
		return calleeInfo(callee.X)
	case *ast.IndexListExpr:
		return calleeInfo(callee.X)
	case *ast.Ident:
		return callee.Name, "", true
	case *ast.SelectorExpr:
		receiver, isIdent := callee.X.(*ast.Ident)
		if !isIdent {
			return "", "", false
		}
		return callee.Sel.Name, receiver.Name, true
	}
	return "", "", false
}

func isIdent(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}

func stringLiteral(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	if strings.HasPrefix(lit.Value, "`") {
		return strings.Trim(lit.Value, "`"), true
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return value, true
}

// rawStringLiterals returns every string literal in the files, used to read the
// declared code lists in failurecodes.go.
func rawStringLiterals(files []*ast.File) []string {
	var out []string
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			expr, ok := node.(ast.Expr)
			if !ok {
				return true
			}
			if lit, ok := stringLiteral(expr); ok {
				out = append(out, lit)
			}
			return true
		})
	}
	return out
}

// ── file helpers ──────────────────────────────────────────────────────────

func parseGoFiles(t *testing.T, dir string, names []string) (*token.FileSet, []*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, filepath.FromSlash(name))
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files = append(files, file)
	}
	return fset, files
}

func parseSource(t *testing.T, name, source string) (*token.FileSet, []*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return fset, []*ast.File{file}
}

// activeGoFiles lists the non-test files this build channel compiles in dir.
func activeGoFiles(t *testing.T, ctx build.Context, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			continue
		}
		matches, err := ctx.MatchFile(dir, name)
		if err != nil {
			t.Fatalf("match %s: %v", filepath.Join(dir, name), err)
		}
		if matches {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// auditBuildContext mirrors the build tags of this test binary.
func auditBuildContext() build.Context {
	ctx := build.Default
	ctx.BuildTags = append([]string(nil), ctx.BuildTags...)
	if apimeta.BuildChannel == apimeta.Preview && !slices.Contains(ctx.BuildTags, "preview") {
		ctx.BuildTags = append(ctx.BuildTags, "preview")
	}
	return ctx
}

// auditModuleRoot resolves the repository root from internal/cli.
func auditModuleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("%s is not the module root: %v", root, err)
	}
	return root
}

// assertCodeExplained fails when `agr explain` has no metadata for code.
func assertCodeExplained(t *testing.T, code, where string) {
	t.Helper()
	meaning, kind, exitCode := cli.ExplainCodeForTest(code)
	if strings.Contains(meaning, "not registered") || kind == "" || exitCode == 0 {
		t.Errorf("%s: %s is not explainable (meaning=%q kind=%q exit=%d)", where, code, meaning, kind, exitCode)
	}
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
