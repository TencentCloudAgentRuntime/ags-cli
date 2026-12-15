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
	"testing"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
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
		// No background update check on a cold cache, and a closed loopback
		// control-plane endpoint so no invocation can reach the real cloud.
		"AGR_NON_INTERACTIVE=1",
		"AGR_CLOUD_ENDPOINT="+closedLoopbackEndpoint,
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
	// Both the catalog and individual CLI probes must match the isolated tree.
	return append(out, testchannel.Env())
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
	testchannel.Isolated(t, testRegistryArgsAndDryRunMatchSchema)
}

func testRegistryArgsAndDryRunMatchSchema(t *testing.T) {
	catalog, err := readSchemaArgsCatalog(t)
	if err != nil {
		t.Fatal(err)
	}
	root := contractRoot()
	// buildSchemaCatalog initializes the help command; mirror it so every
	// published leaf can be resolved against the Cobra tree.
	root.InitDefaultHelpCmd()

	registry, err := commands.Registry()
	if err != nil {
		t.Fatalf("build command registry: %v", err)
	}
	modules := map[string]command.Def{}
	for _, mod := range registry.Defs() {
		modules[mod.Spec.ID] = mod
	}

	leaves := map[string]bool{}
	dryRunCommands := 0
	for _, schema := range catalog {
		if schema.Kind != "command" {
			continue
		}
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
			leaves[schema.Name] = hasFlag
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

	if len(leaves) < 100 {
		t.Fatalf("checked only %d leaf commands, want at least 100 (the sweep would be vacuous)", len(leaves))
	}
	t.Logf("checked %d leaf commands, %d of them with --dry-run", len(leaves), dryRunCommands)

	preview := apimeta.ActiveChannel() == apimeta.Preview
	for name, dryRun := range map[string]bool{"harness.create": true, "model-provider.update": true, "volume.list": false} {
		if got, checked := leaves[name]; checked != preview || (checked && got != dryRun) {
			t.Errorf("%s: checked=%t dry-run=%t, want checked=%t and dry-run=%t when present", name, checked, got, preview, dryRun)
		}
	}
	if preview {
		t.Run("compare stable coverage", func(t *testing.T) {
			// Read a fresh stable catalog without rebuilding the attached preview tree.
			apimeta.UseChannel(t, apimeta.Stable)
			stable, err := readSchemaArgsCatalog(t)
			if err != nil {
				t.Fatal(err)
			}
			stableLeaves, stableDryRuns := 0, 0
			for _, schema := range stable {
				if schema.Kind == "command" {
					stableLeaves++
					if schema.SupportsDryRun {
						stableDryRuns++
					}
				}
			}
			if len(leaves) <= stableLeaves || dryRunCommands <= stableDryRuns {
				t.Fatalf("preview coverage (%d leaves, %d dry runs) must exceed stable (%d leaves, %d dry runs)", len(leaves), dryRunCommands, stableLeaves, stableDryRuns)
			}
		})
	}

	t.Run("api request validation", func(t *testing.T) {
		checked := 0
		for _, mod := range registry.Defs() {
			spec := mod.Spec
			if spec.Hidden || mod.API == nil || mod.API.DisableRequestFlag {
				continue
			}
			api := *mod.API
			fields := requiredPositionalFields(api)
			if len(fields) == 0 {
				continue
			}
			checked++
			t.Run(spec.ID, func(t *testing.T) {
				cmd, err := cmdtree.BuildCommand(mod, command.Deps{})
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
func assertPositionalArity(t *testing.T, schema invariantSchema, attached *cobra.Command, mod command.Def) {
	t.Helper()
	hasAfterDash, requiredCount, variadic, maxPositional := analyzeArgs(schema.Args)

	target := attached
	// Registry modules get a freshly built command: the attached one carries
	// shared flag state that a probe must not observe or mutate.
	if mod.Build != nil {
		fresh, err := cmdtree.BuildCommand(mod, command.Deps{})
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
		assertAfterDashTail(t, schema, target, mod)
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
			assertArgsValidatorGapHolds(t, schema, gap)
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

// assertAfterDashTail proves the published metadata of the tail argument (the
// one flagged AfterDash) matches how Cobra really splits arguments at `--` and
// how the handler treats an empty or multi-word tail.
func assertAfterDashTail(t *testing.T, schema invariantSchema, target *cobra.Command, mod command.Def) {
	t.Helper()
	tail, ok := afterDashArg(schema.Args)
	if !ok {
		t.Fatalf("%s: analyzeArgs saw an -- tail but no single arg carries AfterDash", schema.Name)
	}
	if mod.Build == nil {
		return
	}

	prefix := 0
	for _, arg := range schema.Args {
		if !arg.AfterDash {
			prefix++
		}
	}
	probe := afterDashProbeArgs(schema.Name, prefix)
	cobraMulti := append(append(slices.Clone(probe.prefix), "--"), probe.multiTail...)
	split := parseDash(t, mod, cobraMulti)
	if split.err != nil {
		t.Fatalf("%s: multi-token tail %v must pass ParseFlags and Args, got: %v", schema.Name, cobraMulti, split.err)
	}
	if split.dash != prefix {
		t.Fatalf("%s: ArgsLenAtDash = %d for %v, want %d (the pre-dash positional count)", schema.Name, split.dash, cobraMulti, prefix)
	}
	if got := len(split.tail()); got != len(probe.multiTail) {
		t.Fatalf("%s: %v forwarded %d tail word(s), want %d", schema.Name, cobraMulti, got, len(probe.multiTail))
	}
	if len(probe.multiTail) > 1 && !tail.Variadic {
		t.Fatalf("%s: runtime accepts %d tail words after --, so the tail must publish Variadic=true", schema.Name, len(probe.multiTail))
	}
	cmdMulti, err := cmdtree.BuildCommand(mod, command.Deps{})
	if err != nil {
		t.Fatalf("build %s for BuildRequest probe: %v", schema.Name, err)
	}
	if err := cmdMulti.ParseFlags(cobraMulti); err != nil {
		t.Fatalf("%s: ParseFlags %v: %v", schema.Name, cobraMulti, err)
	}
	req, err := cmdtree.BuildRequest(cmdMulti, mod.Spec, cmdMulti.Flags().Args(), command.Deps{})
	if err != nil {
		t.Fatalf("%s: BuildRequest %v: %v", schema.Name, cobraMulti, err)
	}
	if got := req.Args[req.DashPos:]; !slices.Equal(got, probe.multiTail) {
		t.Fatalf("%s: BuildRequest tail = %v, want %v (DashPos=%d)", schema.Name, got, probe.multiTail, req.DashPos)
	}

	cobraEmpty := append(slices.Clone(probe.prefix), "--")
	emptyParse := parseDash(t, mod, cobraEmpty)
	if emptyParse.err != nil {
		t.Fatalf("%s: %v must parse through Cobra so the handler can validate the tail, got: %v", schema.Name, cobraEmpty, emptyParse.err)
	}
	cliEmpty := append(schemaInvariantArgv(schema.Name, probe.prefix...), "--")
	emptyRun := runArgsInvariantCLI(t, cliEmpty...)
	wantEmptyCode := afterDashEmptyTailFailureCode(schema.Name)
	if tail.Required {
		if emptyRun.code == "" {
			t.Fatalf("%s: empty -- tail must fail at runtime when the tail is Required", schema.Name)
		}
		if emptyRun.exit != 2 {
			t.Fatalf("%s: empty -- tail exit = %d, want 2", schema.Name, emptyRun.exit)
		}
		if emptyRun.code == "INVALID_USAGE" {
			t.Fatalf("%s: empty -- tail must reach handler separator validation, not INVALID_USAGE", schema.Name)
		}
		if wantEmptyCode != "" && emptyRun.code != wantEmptyCode {
			t.Fatalf("%s: empty -- tail reported %s, want %s", schema.Name, emptyRun.code, wantEmptyCode)
		}
	} else if emptyRun.code != "" {
		t.Fatalf("%s: empty -- tail rejected with %s but the tail is not Required", schema.Name, emptyRun.code)
	}

	if tail.Required && emptyRun.code == "" {
		t.Fatalf("%s: handler accepted an empty tail, so the schema must publish Required=true on %q", schema.Name, tail.Name)
	}

	cliMulti := append(append(schemaInvariantArgv(schema.Name, probe.prefix...), "--"), probe.multiTail...)
	multiRun := runArgsInvariantCLI(t, cliMulti...)
	if isArgsValidationFailure(multiRun.code) {
		t.Fatalf("%s: valid multi-token tail %v stopped at argument validation with %s (exit %d)", schema.Name, cliMulti, multiRun.code, multiRun.exit)
	}
}

func schemaInvariantArgv(command string, prefix ...string) []string {
	parts := strings.Split(command, ".")
	argv := append(slices.Clone(parts), "-o", "json")
	return append(argv, prefix...)
}

func afterDashEmptyTailFailureCode(command string) string {
	switch command {
	case "instance.exec":
		return "MISSING_COMMAND_SEPARATOR"
	case "instance.mobile.adb":
		return "MISSING_SEPARATOR"
	default:
		return ""
	}
}

var argsValidationFailureCodes = []string{
	"INVALID_USAGE", "MISSING_REQUIRED_ARG", "MISSING_SEPARATOR", "MISSING_COMMAND_SEPARATOR",
}

func isArgsValidationFailure(code string) bool {
	return code != "" && slices.Contains(argsValidationFailureCodes, code)
}

type afterDashProbe struct {
	prefix    []string
	multiTail []string
}

func afterDashProbeArgs(command string, prefix int) afterDashProbe {
	switch command {
	case "instance.exec":
		return afterDashProbe{prefix: append(dummyArgs(prefix-1), "ins-invariant"), multiTail: []string{"echo", "hi"}}
	case "instance.mobile.adb":
		return afterDashProbe{prefix: append(dummyArgs(prefix-1), "ins-invariant"), multiTail: []string{"devices", "-l"}}
	default:
		return afterDashProbe{prefix: dummyArgs(prefix), multiTail: []string{"one", "two"}}
	}
}

// afterDashArg returns the single argument flagged AfterDash.
func afterDashArg(args []invariantArg) (invariantArg, bool) {
	var found []invariantArg
	for _, arg := range args {
		if arg.AfterDash {
			found = append(found, arg)
		}
	}
	if len(found) != 1 {
		return invariantArg{}, false
	}
	return found[0], true
}

// dashParse is the observed outcome of parsing an argument vector through Cobra.
type dashParse struct {
	// positional is what Cobra reports as flags-free arguments, in order.
	positional []string
	// dash is ArgsLenAtDash: the positional index of `--`, or -1 when absent.
	dash int
	err  error
}

// tail returns the forwarded words after the separator.
func (p dashParse) tail() []string {
	if p.dash < 0 || p.dash > len(p.positional) {
		return nil
	}
	return p.positional[p.dash:]
}

// parseDash builds a fresh command and parses args through Cobra, mirroring the
// shipped path (flag parsing, `--` split, then the positional validator).
func parseDash(t *testing.T, mod command.Def, args []string) dashParse {
	t.Helper()
	cmd, err := cmdtree.BuildCommand(mod, command.Deps{})
	if err != nil {
		t.Fatalf("build %s: %v", mod.Spec.ID, err)
	}
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	// RunE is left in place; ParseFlags stops before execution, so the handler
	// never runs and only the flag/positional contract is observed.
	if parseErr := cmd.ParseFlags(args); parseErr != nil {
		return dashParse{dash: -1, err: parseErr}
	}
	positional := cmd.Flags().Args()
	var validateErr error
	if cmd.Args != nil {
		validateErr = cmd.Args(cmd, positional)
	}
	return dashParse{positional: positional, dash: cmd.ArgsLenAtDash(), err: validateErr}
}

// assertArgsValidatorGapHolds actively probes the documented exception, so the
// note in argsValidatorGaps cannot outlive the behaviour it excuses.
//
// config.set is the only minAccepted gap today: `cobra.RangeArgs(0, 2)` accepts
// zero positionals because the handler itself supports two extra spellings.
func assertArgsValidatorGapHolds(t *testing.T, schema invariantSchema, gap argsValidatorGap) {
	t.Helper()
	if gap.minAccepted != 0 {
		t.Fatalf("argsValidatorGaps[%q]: no probe is defined for minAccepted=%d", schema.Name, gap.minAccepted)
	}
	switch schema.Name {
	case "config.set":
		assertConfigSetZeroArgIsStillReal(t)
	default:
		t.Fatalf("argsValidatorGaps[%q] documents a minAccepted gap but no probe exists; add one (%s)", schema.Name, gap.source)
	}
}

// assertConfigSetZeroArgIsStillReal proves config.set's 0-arg exception is real
// today: zero positionals fail with MISSING_REQUIRED_ARG from the handler, and
// the --token spelling is still a valid 0-positional success.
func assertConfigSetZeroArgIsStillReal(t *testing.T) {
	t.Helper()
	zero := runArgsInvariantCLI(t, "config", "set", "-o", "json")
	if zero.code != "MISSING_REQUIRED_ARG" {
		t.Fatalf("config set with 0 args reported %q, want MISSING_REQUIRED_ARG (the documented exception)", zero.code)
	}
	token := runArgsInvariantCLI(t, "config", "set", "--token=invariant-token", "-o", "json")
	if token.code != "" {
		t.Fatalf("config set --token reported %q, want success; the 0-positional exception must stay real", token.code)
	}
}

// argsInvariantResult is one isolated CLI invocation's observed failure code.
type argsInvariantResult struct {
	code string
	exit int
}

// runArgsInvariantCLI runs the real command tree in a child process with a
// private HOME and the shared credential-isolated environment.
func runArgsInvariantCLI(t *testing.T, args ...string) argsInvariantResult {
	t.Helper()
	home := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestSchemaArgsInvariantHelper$", "--"}, args...)...)
	cmd.Env = append(isolatedSchemaArgsEnv(),
		argsInvariantHelperEnv+"=1",
		"HOME="+home,
		"USERPROFILE="+home,
		"GOCOVERDIR="+t.TempDir(),
		"GORACE=atexit_sleep_ms=0",
		"AGR_NON_INTERACTIVE=1",
		"AGR_CLOUD_ENDPOINT="+closedLoopbackEndpoint,
	)
	cmd.Stdin = strings.NewReader("")
	var stdout bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &bytes.Buffer{}
	exit := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exit = exitErr.ExitCode()
		}
	}
	body := stdout.String()
	start := strings.Index(body, "{")
	if start < 0 {
		t.Fatalf("agr %s produced no JSON envelope: %q", strings.Join(args, " "), body)
	}
	var envelope struct {
		Meta    struct{ Channel string }
		Failure *struct {
			Code string `json:"Code"`
		} `json:"Failure"`
	}
	if err := json.Unmarshal([]byte(body[start:]), &envelope); err != nil {
		t.Fatalf("decode agr %s envelope: %v", strings.Join(args, " "), err)
	}
	if (envelope.Meta.Channel == "preview") != (apimeta.ActiveChannel() == apimeta.Preview) {
		t.Fatalf("agr %s returned channel %q, want %s", strings.Join(args, " "), envelope.Meta.Channel, apimeta.ActiveChannel())
	}
	if envelope.Failure == nil {
		return argsInvariantResult{exit: exit}
	}
	return argsInvariantResult{code: envelope.Failure.Code, exit: exit}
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

func requiredPositionalFields(api command.APIBinding) []apicli.FieldSpec {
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
