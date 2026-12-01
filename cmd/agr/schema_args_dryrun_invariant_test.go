package main

// Invariant C from issue #158: the published schema must describe the command
// surface the Cobra tree actually enforces.
//
// Two derived properties are checked for every public leaf command in the
// catalog, so a hand-written command that drifts from its descriptor fails
// here instead of in a user's terminal:
//
//  1. --dry-run: SupportsDryRun is exactly "the command has a --dry-run flag",
//     in both the capability bit and the published flag list;
//  2. positional arity: the Args metadata (Required, Variadic, AfterDash)
//     predicts the command's real Cobra argument validator, including the
//     MISSING_REQUIRED_ARG boundary that agents depend on.
//
// Generated API commands are additionally probed through the real request
// builder: a required positional that is absent from --request must surface as
// MISSING_REQUIRED_ARG rather than a generic usage error.
//
// The command list is discovered from `agr schema -o json` and
// commands.Registry(), never hand-written.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/spf13/cobra"
)

// argsInvariantHelperEnv marks the re-executed test binary as the agr CLI, so
// the catalog is read through the shipped command path (`agr schema -o json`)
// without mutating this process's global flag state.
const argsInvariantHelperEnv = "AGR_SCHEMA_ARGS_INVARIANT_HELPER"

// TestSchemaArgsInvariantHelper is the child process for schemaArgsCatalog.
func TestSchemaArgsInvariantHelper(t *testing.T) {
	if os.Getenv(argsInvariantHelperEnv) != "1" {
		return
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 {
		t.Fatal("missing CLI arguments after --")
	}
	os.Args = append([]string{"agr"}, os.Args[separator+1:]...)
	cli.SetIOStreams(&iostreams.IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr})
	if err := attachCommands(); err != nil {
		t.Fatalf("build command registry: %v", err)
	}
	cli.Execute()
	os.Exit(0)
}

// invariantArg mirrors the published positional entry.
type invariantArg struct {
	Name      string `json:"Name"`
	Required  bool   `json:"Required"`
	Variadic  bool   `json:"Variadic"`
	AfterDash bool   `json:"AfterDash"`
}

// invariantFlag mirrors the published flag entry.
type invariantFlag struct {
	Name string `json:"Name"`
}

// invariantSchema is the subset of the published catalog this test asserts on.
type invariantSchema struct {
	Name           string          `json:"Name"`
	Kind           string          `json:"Kind"`
	SupportsDryRun bool            `json:"SupportsDryRun"`
	Args           []invariantArg  `json:"Args"`
	Flags          []invariantFlag `json:"Flags"`
}

var schemaArgsCatalogOnce struct {
	sync.Once
	commands []invariantSchema
	err      error
}

// schemaArgsCatalog loads the published catalog once per test binary.
func schemaArgsCatalog(t *testing.T) []invariantSchema {
	t.Helper()
	schemaArgsCatalogOnce.Do(func() {
		schemaArgsCatalogOnce.commands, schemaArgsCatalogOnce.err = readSchemaArgsCatalog(t)
	})
	if schemaArgsCatalogOnce.err != nil {
		t.Fatalf("load schema catalog: %v", schemaArgsCatalogOnce.err)
	}
	return schemaArgsCatalogOnce.commands
}

// readSchemaArgsCatalog re-executes the CLI to print `schema -o json`.
func readSchemaArgsCatalog(t *testing.T) ([]invariantSchema, error) {
	t.Helper()
	home := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSchemaArgsInvariantHelper$", "--", "schema", "-o", "json")
	cmd.Env = append(isolatedSchemaArgsEnv(),
		argsInvariantHelperEnv+"=1",
		"HOME="+home,
		"USERPROFILE="+home,
		"GOCOVERDIR="+t.TempDir(),
		"GORACE=atexit_sleep_ms=0",
	)
	cmd.Stdin = strings.NewReader("")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("agr schema -o json: %w (stderr=%s)", err, stderr.String())
	}
	body := stdout.String()
	start := strings.Index(body, "{")
	if start < 0 {
		return nil, fmt.Errorf("schema output is not JSON: %s", body)
	}
	var envelope struct {
		Data struct {
			Commands []invariantSchema `json:"Commands"`
		} `json:"Data"`
	}
	if err := json.Unmarshal([]byte(body[start:]), &envelope); err != nil {
		return nil, fmt.Errorf("decode schema catalog: %w", err)
	}
	if len(envelope.Data.Commands) == 0 {
		return nil, errors.New("schema catalog is empty")
	}
	return envelope.Data.Commands, nil
}

// isolatedSchemaArgsEnv drops credential and debug overrides so the child
// cannot reach the real cloud API.
func isolatedSchemaArgsEnv() []string {
	parent := os.Environ()
	out := make([]string, 0, len(parent))
	for _, entry := range parent {
		name, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "AGR_") || strings.HasPrefix(upper, "TENCENTCLOUD_") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// argsValidatorGap records a command whose Cobra argument validator is looser
// than the published schema. Each entry is a production gap, not an approved
// contract: the test asserts the looseness still exists, so a fixed command
// makes the entry stale and forces its removal.
type argsValidatorGap struct {
	// minAccepted is the fewest positional arguments the validator accepts
	// when the schema requires Required positionals. -1 means the command has
	// no validator at all (Cobra's legacyArgs accepts any count).
	minAccepted int
	// source is where the divergent command is declared.
	source string
	reason string
}

// argsValidatorGaps are the known divergences from Invariant C.
var argsValidatorGaps = map[string]argsValidatorGap{
	"config.set": {
		minAccepted: 0,
		source:      "internal/cli/config_cmd.go:32",
		reason: "config set keeps backwards compatibility: 0 args with --token, or one " +
			"<key>=<value> arg, are both valid, and the handler in parseConfigSetArgs " +
			"(internal/cli/config_cmd.go:240) reports MISSING_REQUIRED_ARG itself. " +
			"cobra.RangeArgs(0, 2) therefore accepts fewer positionals than the " +
			"schema's two Required args imply.",
	},
	"status":      noArgsValidatorGap("internal/cli/status.go:29"),
	"update":      noArgsValidatorGap("internal/cli/update.go:14"),
	"version":     noArgsValidatorGap("internal/cli/version.go:27"),
	"doctor":      noArgsValidatorGap("internal/cli/doctor.go:43"),
	"config.path": noArgsValidatorGap("internal/cli/config_cmd.go:35"),
	"config.show": noArgsValidatorGap("internal/cli/config_cmd.go:27"),
}

// noArgsValidatorGap describes a parameterless command declared without an Args
// validator, so Cobra's legacyArgs silently accepts trailing positionals.
func noArgsValidatorGap(source string) argsValidatorGap {
	return argsValidatorGap{
		minAccepted: -1,
		source:      source,
		reason: "the command declares no Args validator, so cobra's legacyArgs " +
			"accepts any number of trailing positionals even though the schema " +
			"publishes none (agr <cmd> bogus succeeds). Add cobra.NoArgs.",
	}
}

// TestRegistryArgsAndDryRunMatchSchema asserts, for every public leaf command in
// the published catalog, that the schema's --dry-run capability and positional
// arg metadata match the real Cobra command, and that generated API commands
// report a missing required positional as MISSING_REQUIRED_ARG even in
// --request mode.
func TestRegistryArgsAndDryRunMatchSchema(t *testing.T) {
	catalog := schemaArgsCatalog(t)
	root := contractRoot()
	// buildSchemaCatalog initializes the help command; mirror it so every
	// published leaf can be resolved against the Cobra tree.
	root.InitDefaultHelpCmd()

	registry, err := commands.Registry()
	if err != nil {
		t.Fatalf("build command registry: %v", err)
	}
	modules := map[string]command.Module{}
	for _, mod := range registry.Modules() {
		modules[mod.Descriptor.Spec.ID] = mod
	}

	leaves := 0
	dryRunCommands := 0
	for _, schema := range catalog {
		if schema.Kind != "command" {
			continue
		}
		leaves++
		schema := schema
		t.Run(schema.Name, func(t *testing.T) {
			cmd, ok := findCobraCommand(root, schema.Name)
			if !ok {
				// The catalog resolves the help command directly, which Cobra
				// keeps outside root.Commands() until the tree is initialized.
				cmd, ok = resolveCobraCommand(root, schema.Name)
			}
			if !ok {
				t.Fatalf("%s is published in the catalog but missing from the Cobra tree", schema.Name)
			}

			hasFlag := cmd.Flags().Lookup("dry-run") != nil
			if hasFlag {
				dryRunCommands++
			}
			if schema.SupportsDryRun != hasFlag {
				t.Fatalf("SupportsDryRun = %t but the Cobra command %s a --dry-run flag", schema.SupportsDryRun, presence(hasFlag))
			}
			if schemaHasFlag(schema.Flags, "dry-run") != hasFlag {
				t.Fatalf("the published flag list %s --dry-run but the Cobra command %s it", presence(schemaHasFlag(schema.Flags, "dry-run")), presence(hasFlag))
			}

			assertPositionalArity(t, schema, cmd, modules[schema.Name])
		})
	}

	if leaves < 100 {
		t.Fatalf("checked only %d leaf commands, want at least 100 (the sweep would be vacuous)", leaves)
	}
	t.Logf("checked %d leaf commands, %d of them with --dry-run", leaves, dryRunCommands)

	t.Run("api request validation", func(t *testing.T) {
		checked := 0
		for _, mod := range registry.Modules() {
			spec := mod.Descriptor.Spec
			api, isAPI := mod.Descriptor.API.(apicli.APIDescriptor)
			if spec.Hidden || !isAPI || api.DisableRequestFlag {
				continue
			}
			fields := requiredPositionalFields(api)
			if len(fields) == 0 {
				continue
			}
			checked++
			t.Run(spec.ID, func(t *testing.T) {
				cmd, err := cmdtree.BuildModuleCommand(mod, command.Deps{})
				if err != nil {
					t.Fatalf("build command: %v", err)
				}
				if cmd.Flags().Lookup("request") == nil {
					t.Fatalf("%s declares --request support but has no --request flag", spec.ID)
				}
				request, err := cmdtree.BuildRequest(cmd, spec, nil, command.Deps{})
				if err != nil {
					t.Fatalf("build request: %v", err)
				}
				request.Flags["request"] = command.FlagValue{Name: "request", Type: command.FlagString, String: "{}", Raw: "{}", Changed: true}
				request.RawRequest = []byte("{}")
				_, err = apicli.NewRequestBuilder(api).Build(request)
				assertMissingRequiredArg(t, err, fmt.Sprintf("%s with --request {} and no positional (required %s)", spec.ID, fieldNames(fields)))
			})
		}
		if checked < 10 {
			t.Fatalf("checked only %d API commands with required positionals, want at least 10", checked)
		}
		t.Logf("checked %d API commands with a required positional field", checked)
	})
}

// assertPositionalArity predicts the command's Cobra arg validator from the
// published Args metadata and probes it at the boundaries.
func assertPositionalArity(t *testing.T, schema invariantSchema, attached *cobra.Command, mod command.Module) {
	t.Helper()
	hasAfterDash, requiredCount, variadic, maxPositional := analyzeArgs(schema.Args)

	target := attached
	// Registry modules get a freshly built command: the attached one carries
	// shared flag state that a probe must not observe or mutate.
	if mod.Build != nil {
		fresh, err := cmdtree.BuildModuleCommand(mod, command.Deps{})
		if err != nil {
			t.Fatalf("rebuild registry command: %v", err)
		}
		target = fresh
	}
	gap, known := argsValidatorGaps[schema.Name]
	if target.Args == nil {
		if !known {
			t.Fatalf("schema declares args %v but the command has no Cobra arg validator; add cobra.NoArgs or an arity validator", schema.Args)
		}
		if gap.minAccepted != -1 {
			t.Fatalf("argsValidatorGaps[%q] is stale: the command now has a validator, so the entry must be deleted (%s)", schema.Name, gap.source)
		}
		if len(schema.Args) != 0 {
			t.Fatalf("schema declares args %v but the command has no Cobra arg validator", schema.Args)
		}
		t.Logf("known gap at %s: %s", gap.source, gap.reason)
		return
	}
	if known && gap.minAccepted == -1 {
		t.Fatalf("argsValidatorGaps[%q] is stale: the command now has an Args validator; delete the entry (%s)", schema.Name, gap.source)
	}
	excepted := known

	if hasAfterDash {
		if requiredCount > 0 && !excepted {
			assertMissingRequiredArg(t, target.Args(target, dummyArgs(requiredCount-1)),
				fmt.Sprintf("%s with %d of %d required positionals before --", schema.Name, requiredCount-1, requiredCount))
		}
		if err := target.Args(target, dummyArgs(requiredCount+2)); err != nil {
			t.Fatalf("%s has an -- tail, so %d positionals must be accepted, got: %v", schema.Name, requiredCount+2, err)
		}
		return
	}

	if requiredCount > 0 {
		if excepted {
			if requiredCount <= gap.minAccepted {
				t.Fatalf("argsValidatorGaps[%q] is stale: the schema requires %d positionals and the validator accepts %d", schema.Name, requiredCount, gap.minAccepted)
			}
			if err := target.Args(target, dummyArgs(requiredCount-1)); err != nil {
				t.Fatalf("argsValidatorGaps[%q] is stale: the validator now rejects %d of %d required positionals (%v); remove the entry (%s)", schema.Name, requiredCount-1, requiredCount, err, gap.source)
			}
		} else {
			assertMissingRequiredArg(t, target.Args(target, dummyArgs(requiredCount-1)),
				fmt.Sprintf("%s with %d of %d required positionals", schema.Name, requiredCount-1, requiredCount))
		}
		if err := target.Args(target, dummyArgs(requiredCount)); err != nil {
			t.Fatalf("%s requires %d positionals, so exactly %d must be accepted, got: %v", schema.Name, requiredCount, requiredCount, err)
		}
	} else if err := target.Args(target, nil); err != nil {
		t.Fatalf("%s declares no required positionals, so zero args must be accepted, got: %v", schema.Name, err)
	}

	switch {
	case variadic:
		if err := target.Args(target, dummyArgs(requiredCount+2)); err != nil {
			t.Fatalf("%s declares a variadic positional, so %d args must be accepted, got: %v", schema.Name, requiredCount+2, err)
		}
	case maxPositional >= 0:
		if err := target.Args(target, dummyArgs(maxPositional)); err != nil {
			t.Fatalf("%s declares %d positionals, so %d args must be accepted, got: %v", schema.Name, maxPositional, maxPositional, err)
		}
		if err := target.Args(target, dummyArgs(maxPositional+1)); err == nil {
			t.Fatalf("%s declares %d positionals, so %d args must be rejected", schema.Name, maxPositional, maxPositional+1)
		}
	}
}

// analyzeArgs derives the validator contract from the published Args metadata.
func analyzeArgs(args []invariantArg) (hasAfterDash bool, requiredCount int, variadic bool, maxPositional int) {
	maxPositional = 0
	for _, arg := range args {
		if arg.AfterDash {
			hasAfterDash = true
			continue
		}
		maxPositional++
		if arg.Required {
			requiredCount++
		}
		if arg.Variadic {
			variadic = true
		}
	}
	if variadic || hasAfterDash {
		maxPositional = -1
	}
	return hasAfterDash, requiredCount, variadic, maxPositional
}

// assertMissingRequiredArg asserts err is a usage failure with the published
// MISSING_REQUIRED_ARG code, which is what agents key on to retry.
func assertMissingRequiredArg(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s must fail with MISSING_REQUIRED_ARG, got nil", what)
	}
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("%s must fail with a CLIError MISSING_REQUIRED_ARG, got %T: %v", what, err, err)
	}
	if cliErr.Failure.Code != "MISSING_REQUIRED_ARG" {
		t.Fatalf("%s must fail with MISSING_REQUIRED_ARG, got %s: %v", what, cliErr.Failure.Code, err)
	}
}

func requiredPositionalFields(api apicli.APIDescriptor) []apicli.FieldSpec {
	var out []apicli.FieldSpec
	for _, field := range api.Fields {
		if !field.Required {
			continue
		}
		if slices.ContainsFunc(field.Inputs, func(input apicli.InputSpec) bool { return input.Positional }) {
			out = append(out, field)
		}
	}
	return out
}

func fieldNames(fields []apicli.FieldSpec) []string {
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		out = append(out, field.Name)
	}
	return out
}

// dummyArgs returns n plausible positional values; no validator under test
// parses their content.
func dummyArgs(n int) []string {
	if n <= 0 {
		return nil
	}
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("value-%d", i+1)
	}
	return out
}

// resolveCobraCommand finds a command the way the catalog does, including the
// help command that Cobra stores outside root.Commands().
func resolveCobraCommand(root *cobra.Command, commandID string) (*cobra.Command, bool) {
	cmd, rest, err := root.Find(strings.Split(commandID, "."))
	if err != nil || len(rest) > 0 || cmd == nil || cmd == root {
		return nil, false
	}
	return cmd, true
}

func schemaHasFlag(flags []invariantFlag, name string) bool {
	return slices.ContainsFunc(flags, func(flag invariantFlag) bool { return flag.Name == name })
}

func presence(ok bool) string {
	if ok {
		return "has"
	}
	return "lacks"
}
