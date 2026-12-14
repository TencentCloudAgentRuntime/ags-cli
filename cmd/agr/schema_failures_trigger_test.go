package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"connectrpc.com/connect"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	providerget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential/provider/get"
	deploymentproxy "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/deployment/proxy"
	identityget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/identity/get"
	coderun "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/code/run"
	instancecreate "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/create"
	instancedebug "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/debug"
	instancedelete "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/delete"
	instanceget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/get"
	instancelogin "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/login"
	mobileconnect "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/mobile/connect"
	mobiletunnel "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/mobile/tunnel"
	instancepause "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/pause"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/adbtunnel"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

// Invariant A from issue #158: every failure code a command declares must be
// reachable. The test is driven by the published schema catalog, never by a
// hand-written command list, so adding a declared code without a trigger fails
// deterministically.
//
//   - Rule-driven lanes (declaredFailuresRuleLanes) cover the generic codes that
//     follow mechanically from the command surface: unknown flags, absent
//     positionals, malformed --request/JSON flags, unreadable @file input,
//     invalid --jq expressions, missing cloud credentials and absent required
//     flags. One lane case is generated per catalog command that matches the
//     lane's precondition, so the sweep always tracks the registry.
//   - The per-code trigger tables (stableFailureTriggers, and
//     previewFailureTriggers from the preview build) cover codes that need a
//     specific command, argument, local file state, or faked dependency.
//
// Every trigger asserts that the catalog command it names really declares the
// code, and that running the trigger observes exactly that Failure.Code.

// failureTrigger exercises one declared failure code in-process against a real
// command that declares it, returning the observed Failure.Code.
type failureTrigger struct {
	command string
	run     func(t *testing.T) string
}

// previewFailureTriggers is populated by init() in schema_failures_trigger_preview_test.go.
var previewFailureTriggers = map[string]failureTrigger{}

// ── helper process ────────────────────────────────────────────────────────

// declaredFailuresHelperEnv marks the re-executed test binary as the agr CLI.
// Re-executing keeps flag parsing, config preflight, envelope rendering and
// exit codes identical to the shipped binary while isolating Cobra flag state
// between invocations (see runDeclaredFailureCLI).
const declaredFailuresHelperEnv = "AGR_DECLARED_FAILURES_HELPER"

// closedLoopbackEndpoint is a port nothing listens on, so a case that escapes
// its validation step fails on a refused connection instead of a real request.
const closedLoopbackEndpoint = "127.0.0.1:1"

// isolatedSubprocessEnv pins the properties every isolated CLI invocation must
// have, whichever lane it runs in:
//
//   - AGR_NON_INTERACTIVE=1 keeps the cold-cache background CDN update check
//     from starting, so no case depends on (or races with) it.
//   - AGR_CLOUD_ENDPOINT=127.0.0.1:1 routes any escaped control-plane call to a
//     closed loopback port, so no case can reach the real cloud API.
//
// Each caller appends its own credential overrides on top, so a lane that
// deliberately withholds credentials still runs against the closed endpoint.
func isolatedSubprocessEnv(home string) []string {
	return []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"PATH=" + os.Getenv("PATH"),
		"GORACE=atexit_sleep_ms=0",
		"AGR_NON_INTERACTIVE=1",
		"AGR_CLOUD_ENDPOINT=" + closedLoopbackEndpoint,
	}
}

// TestDeclaredFailuresHelper is the child process for runDeclaredFailureCLI.
func TestDeclaredFailuresHelper(t *testing.T) {
	if os.Getenv(declaredFailuresHelperEnv) != "1" {
		return
	}
	if os.Getenv(remoteCodeFailureFixtureEnv) == "1" {
		installRemoteCodeFailureFixture(t)
	}
	if fixture := os.Getenv(execFailureFixtureEnv); fixture != "" {
		installExecFailureFixture(t, fixture)
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 {
		t.Fatal("missing CLI arguments after --")
	}
	os.Args = append([]string{"agr"}, os.Args[separator+1:]...)
	cli.SetIOStreams(&iostreams.IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr})
	attach := attachCommands
	if os.Getenv(loginFailureFixtureEnv) == "1" {
		attach = attachLoginFailureFixture
	}
	if err := attach(); err != nil {
		t.Fatalf("build command registry: %v", err)
	}
	cli.Execute()
	os.Exit(0)
}

// cliInvocation is one isolated agr invocation in a child process.
type cliInvocation struct {
	args  []string
	env   []string
	stdin io.Reader
	// home overrides the isolated HOME. An empty value reproduces a user
	// without a resolvable home directory.
	home *string
}

// runObservedFailureCode executes the invocation and returns the observed
// Failure.Code. Failures are read from the text renderer ("Code: X") or, for
// JSON output, from the envelope on stdout.
func runObservedFailureCode(t *testing.T, inv cliInvocation) string {
	t.Helper()
	code, _, _, _ := runObservedFailureCapture(t, inv)
	return code
}

func runObservedFailureCapture(t *testing.T, inv cliInvocation) (code string, exit int, stdout, stderr string) {
	t.Helper()
	exit, stdout, stderr = runObservedCLICapture(t, inv)
	var ok bool
	code, ok = failureCodeFromOutput(stdout, stderr)
	if !ok {
		t.Fatalf("no Failure.Code for agr %s\nstdout: %s\nstderr: %s", strings.Join(inv.args, " "), stdout, stderr)
	}
	return code, exit, stdout, stderr
}

func runObservedCLICapture(t *testing.T, inv cliInvocation) (exit int, stdout, stderr string) {
	t.Helper()
	home := t.TempDir()
	if inv.home != nil {
		home = *inv.home
	}
	stdin := inv.stdin
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestDeclaredFailuresHelper$", "--"}, inv.args...)...)
	cmd.Env = append(isolatedSubprocessEnv(home), inv.env...)
	cmd.Env = append(cmd.Env, "GOCOVERDIR="+t.TempDir(), declaredFailuresHelperEnv+"=1")
	cmd.Stdin = stdin
	var stdoutBuf, stderrBuf strings.Builder
	cmd.Stdout, cmd.Stderr = &stdoutBuf, &stderrBuf
	err := cmd.Run()
	stdout = stdoutBuf.String()
	stderr = stderrBuf.String()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exit = exitErr.ExitCode()
		} else {
			t.Fatalf("run agr %s: %v (stderr=%s)", strings.Join(inv.args, " "), err, stderr)
		}
	}
	return exit, stdout, stderr
}

// failureCodeFromOutput extracts the structured Failure.Code from either the
// JSON envelope (stdout) or the text failure block (stderr).
func failureCodeFromOutput(stdout, stderr string) (string, bool) {
	if strings.Contains(stdout, `"Failure"`) {
		start := strings.Index(stdout, "{")
		if start >= 0 {
			var envelope struct {
				Failure *struct{ Code string } `json:"Failure"`
			}
			if err := json.Unmarshal([]byte(stdout[start:]), &envelope); err == nil && envelope.Failure != nil && envelope.Failure.Code != "" {
				return envelope.Failure.Code, true
			}
		}
	}
	for _, line := range strings.Split(stderr, "\n") {
		if code, ok := strings.CutPrefix(strings.TrimSpace(line), "Code: "); ok {
			code = strings.TrimSpace(code)
			if code != "" {
				return code, true
			}
		}
	}
	return "", false
}

func commandArgs(commandID string, extra ...string) []string {
	args := strings.Split(commandID, ".")
	return append(args, extra...)
}

// ── schema catalog ────────────────────────────────────────────────────────

// failureCatalogRequestProperty is one published --request member.
type failureCatalogRequestProperty struct {
	Type    string   `json:"Type"`
	Values  []string `json:"Values"`
	CliFlag *string  `json:"CliFlag"`
}

type failureCatalogFlag struct {
	Name string `json:"Name"`
	Type string `json:"Type"`
}

// failureCatalogCommand is the slice of the published schema this test needs.
type failureCatalogCommand struct {
	Name            string `json:"Name"`
	Kind            string `json:"Kind"`
	RequiresAuth    bool   `json:"RequiresAuth"`
	SupportsJson    bool   `json:"SupportsJson"`
	SupportsNdjson  bool   `json:"SupportsNdjson"`
	SupportsJq      bool   `json:"SupportsJq"`
	SupportsRequest bool   `json:"SupportsRequest"`
	Args            []struct {
		Name      string `json:"Name"`
		Required  bool   `json:"Required"`
		Variadic  bool   `json:"Variadic"`
		AfterDash bool   `json:"AfterDash"`
	} `json:"Args"`
	Flags         []failureCatalogFlag `json:"Flags"`
	RequestSchema *struct {
		Required []string `json:"Required"`
		AnyOf    []struct {
			Required []string `json:"Required"`
		} `json:"AnyOf"`
		Properties map[string]failureCatalogRequestProperty `json:"Properties"`
	} `json:"RequestSchema"`
	Failures []string `json:"Failures"`
}

var schemaCatalogOnce struct {
	once struct {
		commands []failureCatalogCommand
		err      error
	}
}

// loadFailureCatalog reads the whole command catalog from the attached root
// command. The catalog is the single source of truth for which commands exist
// and which failure codes they declare.
func loadFailureCatalog(t *testing.T) []failureCatalogCommand {
	t.Helper()
	if schemaCatalogOnce.once.commands == nil && schemaCatalogOnce.once.err == nil {
		out := runSchemaOnly(t)
		schemaCatalogOnce.once.commands, schemaCatalogOnce.once.err = parseFailureCatalog(out)
	}
	if schemaCatalogOnce.once.err != nil {
		t.Fatalf("load schema catalog: %v", schemaCatalogOnce.once.err)
	}
	return schemaCatalogOnce.once.commands
}

// runSchemaOnly re-executes the CLI once to print `schema -o json`.
func runSchemaOnly(t *testing.T) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDeclaredFailuresHelper$", "--", "schema", "-o", "json")
	cmd.Env = append(isolatedSubprocessEnv(t.TempDir()),
		"GOCOVERDIR="+t.TempDir(),
		declaredFailuresHelperEnv+"=1",
	)
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("agr schema -o json: %v", err)
	}
	return string(out)
}

func parseFailureCatalog(output string) ([]failureCatalogCommand, error) {
	start := strings.Index(output, "{")
	if start < 0 {
		return nil, fmt.Errorf("schema output is not JSON: %s", output)
	}
	var envelope struct {
		Data struct {
			Commands []failureCatalogCommand `json:"Commands"`
		} `json:"Data"`
	}
	if err := json.Unmarshal([]byte(output[start:]), &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Data.Commands) == 0 {
		return nil, errors.New("schema catalog is empty")
	}
	return envelope.Data.Commands, nil
}

func (c failureCatalogCommand) declares(code string) bool { return slices.Contains(c.Failures, code) }

// requiredPositionalCount counts the positional slots Cobra validates (the
// AfterDash tail is validated by the handler itself).
func (c failureCatalogCommand) requiredPositionalCount() int {
	count := 0
	for _, arg := range c.Args {
		if arg.Required && !arg.AfterDash {
			count++
		}
	}
	return count
}

func (c failureCatalogCommand) firstJSONFlag() string {
	for _, flag := range c.Flags {
		if flag.Type == "json" {
			return flag.Name
		}
	}
	return ""
}

// firstRequestMappedFlag returns a flag that maps to a --request member.
func (c failureCatalogCommand) firstRequestMappedFlag() (string, string) {
	if c.RequestSchema == nil {
		return "", ""
	}
	names := make([]string, 0, len(c.RequestSchema.Properties))
	for name := range c.RequestSchema.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		property := c.RequestSchema.Properties[name]
		if property.CliFlag == nil || *property.CliFlag == "" {
			continue
		}
		return *property.CliFlag, dummyFlagValue(property.Type)
	}
	return "", ""
}

func dummyFlagValue(propertyType string) string {
	switch propertyType {
	case "bool", "boolean":
		return "true"
	case "integer", "int", "number":
		return "1"
	default:
		return "invariant-value"
	}
}

// ── rule-driven lanes ─────────────────────────────────────────────────────

// declaredFailuresRuleLane is one generic code that is generated for every
// command whose published surface implies it.
type declaredFailuresRuleLane struct {
	code  string
	label string
	// applies reports whether the lane generates a case for this command.
	applies func(failureCatalogCommand) bool
	// invoke builds the isolated invocation for one command.
	invoke func(failureCatalogCommand) cliInvocation
	// missingCredentials runs the case without cloud credentials; the other
	// lanes run with fake ones so credential checks cannot mask the code.
	missingCredentials bool
}

// fakeCloudCredentials separates "this input is invalid" from "no credentials
// configured" without reaching any control plane. The closed loopback endpoint
// comes from isolatedSubprocessEnv, so this lane only adds credentials.
var fakeCloudCredentials = []string{
	"TENCENTCLOUD_SECRET_ID=invariant-secret-id",
	"TENCENTCLOUD_SECRET_KEY=invariant-secret-key",
}

const missingInputPath = "/nonexistent/agr-declared-failures-missing.json"

func declaredFailuresRuleLanes() []declaredFailuresRuleLane {
	return []declaredFailuresRuleLane{
		{
			code:    "INVALID_USAGE",
			label:   "unknown flag",
			applies: func(failureCatalogCommand) bool { return true },
			invoke: func(command failureCatalogCommand) cliInvocation {
				return cliInvocation{
					args: commandArgs(command.Name, "--definitely-unknown-invariant-flag"),
					env:  fakeCloudCredentials,
				}
			},
		},
		{
			code:    "MISSING_REQUIRED_ARG",
			label:   "no positional arguments",
			applies: func(c failureCatalogCommand) bool { return c.requiredPositionalCount() > 0 },
			invoke: func(command failureCatalogCommand) cliInvocation {
				return cliInvocation{args: commandArgs(command.Name), env: fakeCloudCredentials}
			},
		},
		{
			code:    "INVALID_REQUEST_JSON",
			label:   "malformed --request",
			applies: func(c failureCatalogCommand) bool { return c.SupportsRequest },
			invoke: func(command failureCatalogCommand) cliInvocation {
				// No positional arguments: --request already satisfies the
				// positional slots, and a supplied argument would report
				// REQUEST_ARG_CONFLICT before the payload is parsed.
				return cliInvocation{args: commandArgs(command.Name, "--request", "{bad"), env: fakeCloudCredentials}
			},
		},
		{
			code:  "REQUEST_FLAG_CONFLICT",
			label: "--request with a mapped flag or --generate-skeleton",
			applies: func(c failureCatalogCommand) bool {
				flag, _ := c.firstRequestMappedFlag()
				return c.SupportsRequest && (flag != "" || slices.ContainsFunc(c.Flags, func(f failureCatalogFlag) bool {
					return f.Name == "generate-skeleton"
				}))
			},
			invoke: func(command failureCatalogCommand) cliInvocation {
				flag, value := command.firstRequestMappedFlag()
				conflict := "--generate-skeleton"
				if flag != "" {
					conflict = "--" + flag + "=" + value
				}
				args := commandArgs(command.Name, "--request", "{}", conflict)
				return cliInvocation{args: args, env: fakeCloudCredentials}
			},
		},
		{
			code:  "REQUEST_ARG_CONFLICT",
			label: "--request with a positional argument",
			applies: func(c failureCatalogCommand) bool {
				property, _ := c.positionalRequestProperty()
				return c.SupportsRequest && property != ""
			},
			invoke: func(command failureCatalogCommand) cliInvocation {
				property, value := command.positionalRequestProperty()
				args := append(commandArgs(command.Name, dummyPositionalArgs(command)...), "--request", `{"`+property+`":`+value+`}`)
				return cliInvocation{args: args, env: fakeCloudCredentials}
			},
		},
		{
			code:    "NDJSON_REQUIRES_STREAM",
			label:   "-o ndjson on a non-streaming command",
			applies: func(c failureCatalogCommand) bool { return c.SupportsJson && !c.SupportsNdjson },
			invoke: func(command failureCatalogCommand) cliInvocation {
				args := append(commandArgs(command.Name, dummyRequiredArgs(command)...), "-o", "ndjson")
				return cliInvocation{args: args}
			},
		},
		{
			code:  "UNSUPPORTED_OUTPUT",
			label: "-o json on a command without JSON envelopes",
			applies: func(c failureCatalogCommand) bool {
				return c.Kind == "command" && !c.SupportsJson
			},
			invoke: func(command failureCatalogCommand) cliInvocation {
				args := append(commandArgs(command.Name, dummyRequiredArgs(command)...), "-o", "json")
				return cliInvocation{args: args}
			},
		},
		{
			code:    "INVALID_JSON_FLAG",
			label:   "malformed JSON flag",
			applies: func(c failureCatalogCommand) bool { return c.firstJSONFlag() != "" },
			invoke: func(command failureCatalogCommand) cliInvocation {
				args := append(commandArgs(command.Name, dummyRequiredArgs(command)...), ruleLaneExtraArgs(ruleLaneKey("INVALID_JSON_FLAG", command.Name))...)
				args = append(args, "--"+command.firstJSONFlag(), "{bad")
				return cliInvocation{args: args, env: fakeCloudCredentials}
			},
		},
		{
			code:    "INVALID_REQUEST_INPUT",
			label:   "unreadable @file input",
			applies: func(c failureCatalogCommand) bool { return c.SupportsRequest || c.firstJSONFlag() != "" },
			invoke: func(command failureCatalogCommand) cliInvocation {
				args := append(commandArgs(command.Name), ruleLaneExtraArgs(ruleLaneKey("INVALID_REQUEST_INPUT", command.Name))...)
				if command.SupportsRequest {
					args = append(args, "--request", "@"+missingInputPath)
				} else {
					args = append(args, dummyRequiredArgs(command)...)
					args = append(args, "--"+command.firstJSONFlag(), "@"+missingInputPath)
				}
				return cliInvocation{args: args, env: fakeCloudCredentials}
			},
		},
		{
			code:    "INVALID_JQ_EXPRESSION",
			label:   "malformed --jq expression",
			applies: func(failureCatalogCommand) bool { return true },
			invoke: func(command failureCatalogCommand) cliInvocation {
				if command.Name == "help" {
					return cliInvocation{args: []string{"help", "-o", "json", "--jq", "invalid["}, env: fakeCloudCredentials}
				}
				if !command.SupportsJq {
					args := append(commandArgs(command.Name, dummyRequiredArgs(command)...), "-o", "json", "--jq", "invalid[")
					return cliInvocation{args: args}
				}
				// An unknown flag fails before the handler runs, so most commands
				// exercise failure-envelope jq rendering without reaching a dependency.
				args := append(commandArgs(command.Name, "--definitely-unknown-invariant-flag"), "-o", "json", "--jq", "invalid[")
				return cliInvocation{args: args, env: fakeCloudCredentials}
			},
		},
		{
			code:  "MISSING_CLOUD_CREDENTIALS",
			label: "no cloud credentials",
			// Supply validated positionals and request members so authenticated
			// commands reach credential preflight.
			applies:            func(c failureCatalogCommand) bool { return c.RequiresAuth },
			missingCredentials: true,
			invoke: func(command failureCatalogCommand) cliInvocation {
				key := ruleLaneKey("MISSING_CLOUD_CREDENTIALS", command.Name)
				invocation := cliInvocation{args: commandArgs(command.Name)}
				extra := ruleLaneExtraArgs(key)
				// A positional, a mapped flag and --request cannot all carry the
				// same member (that reports REQUEST_ARG_CONFLICT / REQUEST_FLAG_CONFLICT),
				// so supply exactly one input mode per command.
				switch {
				case command.SupportsRequest && slices.Contains(extra, "--request"):
					// Request-mode override supplies the required inputs via --request.
				case command.requiredPositionalCount() > 0:
					invocation.args = append(invocation.args, ruleLanePositionalArgs(key, command)...)
				case len(extra) > 0:
					// The pinned inputs already satisfy the required members.
				case true:
					if payload, ok := command.satisfyingRequestJSON(); ok {
						invocation.args = append(invocation.args, "--request", payload)
					}
				}
				invocation.args = append(invocation.args, extra...)
				if stdin, ok := ruleLaneStdin[key]; ok {
					invocation.stdin = strings.NewReader(stdin)
				}
				return invocation
			},
		},
		{
			code:  "MISSING_REQUIRED_FLAG",
			label: "a required input is omitted",
			// Zero flags omit every request-schema required member. Commands
			// whose only required input is a flag combination (a paired flag, a
			// flag that needs a parent flag) supply the omitted half through
			// ruleLaneExtraArgsInputs instead.
			applies: func(c failureCatalogCommand) bool {
				if (c.SupportsRequest && c.hasFlagOnlyRequiredMember()) || c.declares("MISSING_REQUIRED_FLAG") {
					return true
				}
				key := ruleLaneKey("MISSING_REQUIRED_FLAG", c.Name)
				_, pinned := ruleLaneExtraArgsInputs[key]
				if pinned {
					return true
				}
				_, pinned = ruleLaneStdin[key]
				return pinned
			},
			invoke: func(command failureCatalogCommand) cliInvocation {
				key := ruleLaneKey("MISSING_REQUIRED_FLAG", command.Name)
				invocation := cliInvocation{args: commandArgs(command.Name, dummyRequiredArgs(command)...), env: fakeCloudCredentials}
				invocation.args = append(invocation.args, ruleLaneExtraArgs(key)...)
				if stdin, ok := ruleLaneStdin[key]; ok {
					invocation.stdin = strings.NewReader(stdin)
				}
				return invocation
			},
		},
	}
}

// positionalRequestProperty returns a --request member that carries the same
// value as a validated positional argument, plus a JSON literal for it.
func (c failureCatalogCommand) positionalRequestProperty() (string, string) {
	properties := map[string]failureCatalogRequestProperty{}
	if c.RequestSchema != nil {
		properties = c.RequestSchema.Properties
	}
	for _, arg := range c.Args {
		if arg.AfterDash {
			continue
		}
		property, ok := properties[arg.Name]
		if !ok {
			continue
		}
		switch property.Type {
		case "array":
			return arg.Name, `["invariant-value"]`
		case "integer", "int", "number":
			return arg.Name, "1"
		case "bool", "boolean":
			return arg.Name, "true"
		default:
			return arg.Name, `"invariant-value"`
		}
	}
	return "", ""
}

// satisfyingRequestJSON builds a --request payload that carries every required
// member of the published request schema.
func (c failureCatalogCommand) satisfyingRequestJSON() (string, bool) {
	if c.RequestSchema == nil {
		return "", false
	}
	required := c.RequestSchema.Required
	if len(required) == 0 && len(c.RequestSchema.AnyOf) > 0 {
		required = c.RequestSchema.AnyOf[0].Required
	}
	if len(required) == 0 {
		return "", false
	}
	payload := map[string]any{}
	for _, name := range required {
		property, ok := c.RequestSchema.Properties[name]
		if !ok {
			payload[name] = "invariant-value"
			continue
		}
		if override, ok := requestPropertyValueOverrides[c.Name+"/"+name]; ok {
			payload[name] = override
			continue
		}
		payload[name] = dummyJSONValue(property.Type, property.Values)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func dummyJSONValue(propertyType string, values []string) any {
	if len(values) > 0 {
		return values[0]
	}
	switch propertyType {
	case "object":
		return map[string]any{}
	case "array":
		return []any{}
	case "integer", "int", "number":
		return 1
	case "bool", "boolean":
		return true
	default:
		return "invariant-value"
	}
}

func (c failureCatalogCommand) hasFlagOnlyRequiredMember() bool {
	if c.RequestSchema == nil {
		return false
	}
	for _, name := range c.RequestSchema.Required {
		if hasFailureCatalogArgName(c.Args, name) {
			continue
		}
		return true
	}
	for _, branch := range c.RequestSchema.AnyOf {
		if !slices.ContainsFunc(branch.Required, func(name string) bool { return !hasFailureCatalogArgName(c.Args, name) }) {
			return false
		}
	}
	return len(c.RequestSchema.AnyOf) > 0
}

func hasFailureCatalogArgName(args []struct {
	Name      string `json:"Name"`
	Required  bool   `json:"Required"`
	Variadic  bool   `json:"Variadic"`
	AfterDash bool   `json:"AfterDash"`
}, name string) bool {
	for _, arg := range args {
		if arg.Name == name {
			return true
		}
	}
	return false
}

// dummyRequiredArgs supplies placeholder values for required positionals so a
// later validation step, not the positional validator, reports the code.
func dummyRequiredArgs(c failureCatalogCommand) []string {
	var args []string
	for _, arg := range c.Args {
		if arg.Required && !arg.AfterDash {
			args = append(args, "invariant-"+strings.TrimPrefix(arg.Name, "<"))
		}
	}
	return args
}

// dummyPositionalArgs fills every validated positional slot once.
func dummyPositionalArgs(c failureCatalogCommand) []string {
	var args []string
	for _, arg := range c.Args {
		if arg.AfterDash {
			continue
		}
		args = append(args, "invariant-"+strings.TrimPrefix(arg.Name, "<"))
	}
	return args
}

// ruleLanePositionalArgs supplies plausible values for every validated
// positional. A few members are also parsed before the credential preflight, so
// the map below pins values that survive that parsing.
func ruleLanePositionalArgs(key string, c failureCatalogCommand) []string {
	if overrides, ok := ruleLanePositionalValues[key]; ok {
		return overrides
	}
	return dummyPositionalArgs(c)
}

// ruleLanePositionalValues pins positional values for commands whose positional
// is parsed before the credential preflight (a port spec, a file input, and so
// on), so the case reaches the credential check instead of the parser.
var ruleLanePositionalValues = map[string][]string{
	"MISSING_CLOUD_CREDENTIALS/deployment.proxy":     {"dep-invariant", "8080"},
	"MISSING_CLOUD_CREDENTIALS/instance.proxy":       {"ins-invariant", "8080"},
	"MISSING_CLOUD_CREDENTIALS/instance.file.upload": {"ins-invariant", "-", "/remote/invariant.txt"},
	"MISSING_CLOUD_CREDENTIALS/deployment.delete":    {"dep-invariant"},
	"MISSING_CLOUD_CREDENTIALS/apikey.delete":        {"key-invariant"},
	"MISSING_CLOUD_CREDENTIALS/instance.lookup":      {"ins-invariant"},

	// Preview-only revision commands parse the revision positional as an integer
	// (and reject 0) before the credential preflight.
	"MISSING_CLOUD_CREDENTIALS/harness.revision.get":        {"hns-invariant", "1"},
	"MISSING_CLOUD_CREDENTIALS/harness.revision.publish":    {"hns-invariant", "1"},
	"MISSING_CLOUD_CREDENTIALS/model-provider.revision.get": {"mp-invariant", "1"},
	"MISSING_CLOUD_CREDENTIALS/harness.revision.diff":       {"hns-invariant", "live", "draft"},
}

// ruleLaneExtraArgs supplies inputs a command needs before it reaches the
// validation step a lane exercises, for example a required selection flag that
// is checked ahead of JSON flag parsing. These are inputs, not exclusions: the
// case still runs and must observe the lane's code.
var ruleLaneExtraArgsInputs = map[string][]string{
	"INVALID_JSON_FLAG/instance.create":               {"--tool-name", "invariant-tool"},
	"INVALID_JSON_FLAG/tool.fork":                     {"--tool-name", "invariant-tool"},
	"INVALID_REQUEST_INPUT/tool.fork":                 {"--tool-name", "invariant-tool"},
	"INVALID_JSON_FLAG/credential.secret.set":         {"--credential-provider-id", "p", "--user-id", "u", "--secret", "s", "--scope", "read"},
	"INVALID_REQUEST_INPUT/credential.secret.set":     {"--credential-provider-id", "p", "--user-id", "u", "--secret", "s", "--scope", "read"},
	"INVALID_JSON_FLAG/credential.oauth2.acquire":     {"--workload-identity-token", "t", "--credential-provider-id", "p", "--flow", "AUTHORIZATION_CODE"},
	"INVALID_REQUEST_INPUT/credential.oauth2.acquire": {"--workload-identity-token", "t", "--credential-provider-id", "p", "--flow", "AUTHORIZATION_CODE"},

	// MISSING_REQUIRED_FLAG reachable through the temporary-instance overlay
	// (which requires a tool selection) rather than the request builder.
	"MISSING_REQUIRED_FLAG/instance.exec":     {"--create-temp-instance", "--", "true"},
	"MISSING_REQUIRED_FLAG/instance.code.run": {"--create-temp-instance"},
	"MISSING_REQUIRED_FLAG/tool.fork":         {"--tool-name="},

	// MISSING_REQUIRED_FLAG for commands whose required inputs are paired flags
	// rather than absent request members. Zero flags legitimately reports
	// something else first (harness.update and model-provider.update patch the
	// current resource and report NOTHING_TO_UPDATE; harness tool list has no
	// request body at all), so each case supplies the one half of a pair.
	"MISSING_REQUIRED_FLAG/harness.tool.list":     {"--engine", "pi"},
	"MISSING_REQUIRED_FLAG/harness.update":        {"--mcp-header", "github:Authorization=Bearer token"},
	"MISSING_REQUIRED_FLAG/model-provider.update": {"--base-url", "https://llm.example.com/v1", "--credential-provider-id", "agc-invariant"},

	// Commands whose required selection flags are validated before the
	// credential preflight. Supplied so the case reaches the credential check.
	"MISSING_CLOUD_CREDENTIALS/apikey.create":                         {"--name", "invariant-key"},
	"MISSING_CLOUD_CREDENTIALS/api.call":                              {"--request", "{}"},
	"MISSING_CLOUD_CREDENTIALS/deployment.create":                     {"--deployment-name", "invariant-deployment"},
	"MISSING_CLOUD_CREDENTIALS/gpu.group.rename":                      {"--name", "invariant-group"},
	"MISSING_CLOUD_CREDENTIALS/credential.provider.update":            {"--name", "invariant-provider"},
	"MISSING_CLOUD_CREDENTIALS/identity.update":                       {"--name", "invariant-identity"},
	"MISSING_CLOUD_CREDENTIALS/instance.create":                       {"--tool-name", "invariant-tool"},
	"MISSING_CLOUD_CREDENTIALS/instance.debug":                        {"--tool-name", "invariant-tool"},
	"MISSING_CLOUD_CREDENTIALS/instance.mobile.adb":                   {"--", "logcat"},
	"MISSING_CLOUD_CREDENTIALS/pre-cache-image-cleanup-policy.update": {"--idle-ttl", "24h"},
	"MISSING_CLOUD_CREDENTIALS/tool.delete":                           {"--request", `{"ToolId":"sdt-invariant"}`},
	"MISSING_CLOUD_CREDENTIALS/tool.fork":                             {"--tool-name", "invariant-tool"},
	"MISSING_CLOUD_CREDENTIALS/tool.update":                           {"--description", "invariant-description"},
	// Destructive preview commands need --yes in a non-interactive child.
	"MISSING_CLOUD_CREDENTIALS/harness.delete":        {"--yes"},
	"MISSING_CLOUD_CREDENTIALS/model-provider.delete": {"--yes"},
	// Patch-style updates reject an empty change set before the preflight.
	"MISSING_CLOUD_CREDENTIALS/harness.update":             {"--system-prompt", "invariant"},
	"MISSING_CLOUD_CREDENTIALS/model-provider.update":      {"--name", "invariant-provider"},
	"MISSING_CLOUD_CREDENTIALS/credential.secret.set":      {"--credential-provider-id", "p", "--user-id", "u", "--secret", "s", "--scope", "read"},
	"MISSING_CLOUD_CREDENTIALS/credential.secret.get":      {"--credential-provider-id", "p", "--workload-identity-token", "t", "--scope", "read"},
	"MISSING_CLOUD_CREDENTIALS/credential.secret.delete":   {"--credential-provider-id", "p", "--user-id", "u"},
	"MISSING_CLOUD_CREDENTIALS/credential.secret.list":     {"--credential-provider-id", "p"},
	"MISSING_CLOUD_CREDENTIALS/credential.provider.create": {"--name", "n", "--type", "AKSK"},
	"MISSING_CLOUD_CREDENTIALS/credential.oauth2.acquire":  {"--workload-identity-token", "t", "--credential-provider-id", "p", "--flow", "AUTHORIZATION_CODE"},
	"MISSING_CLOUD_CREDENTIALS/credential.oauth2.complete": {"--session-uri", "s", "--user-id", "u"},
	"MISSING_CLOUD_CREDENTIALS/identity.token.create":      {"--identity-id", "i", "--user-id", "u"},
	"MISSING_CLOUD_CREDENTIALS/instance.code.run":          {"--create-temp-instance"},
	"MISSING_CLOUD_CREDENTIALS/instance.exec":              {"--", "true"},
	"MISSING_CLOUD_CREDENTIALS/pre-cache-image-task.get":   {"invariant-digest", "--pre-cache-type", "image", "--image", "registry.example/invariant", "--image-registry-type", "enterprise"},
}

func ruleLaneExtraArgs(key string) []string { return ruleLaneExtraArgsInputs[key] }

// ruleLaneStdin feeds a command that reads its input from stdin, where passing
// the same value as a flag would report CONFLICTING_INPUTS.
var ruleLaneStdin = map[string]string{
	"MISSING_CLOUD_CREDENTIALS/instance.code.run": "print(1)",
	"MISSING_REQUIRED_FLAG/instance.code.run":     "print(1)",
}

// requestPropertyValueOverrides pins values for schema members whose generic
// placeholder is rejected by command validation, such as a duration string.
var requestPropertyValueOverrides = map[string]any{
	"pre-cache-image-cleanup-policy.create/IdleTTL": "24h",
}

func ruleLaneKey(code, command string) string { return code + "/" + command }

// TestDeclaredFailures is the only entry point for both invariants in this
// file, so a single -run selector covers the whole surface and each invariant
// runs exactly once. The subtests are unexported helpers on purpose: a
// top-level TestDeclaredFailures* function would also match -run
// TestDeclaredFailures and execute the whole sweep a second time.
func TestDeclaredFailures(t *testing.T) {
	t.Run("AreTriggerable", testDeclaredFailuresAreTriggerable)
	t.Run("ExemptionsStayHonest", testDeclaredFailuresExemptionsStayHonest)
}

func TestNestedMidPathHelp(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		command string
		topic   string
		code    string
		exit    int
	}{
		{
			name: "long help", args: []string{"session", "--help", "space", "list", "-o", "json"},
			command: "help", topic: "session.space.list",
		},
		{
			name: "short help", args: []string{"session", "-h", "space", "list", "-o", "json"},
			command: "help", topic: "session.space.list",
		},
		{
			name: "output before help", args: []string{"session", "-o", "json", "--help", "space", "list"},
			command: "help", topic: "session.space.list",
		},
		{
			name: "disabled help", args: []string{"session", "--help=false", "space", "list", "-o", "json"},
			command: "session.space.list", code: "MISSING_CLOUD_CREDENTIALS", exit: output.ExitAuthOrPermission,
		},
		{
			name: "mobile help", args: []string{"instance", "--help", "mobile", "adb", "-o", "json"},
			command: "help", topic: "instance.mobile.adb",
		},
		{
			name: "invalid jq", args: []string{"session", "--help", "space", "list", "-o", "json", "--jq", "invalid["},
			command: "help", code: "INVALID_JQ_EXPRESSION", exit: output.ExitUsage,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: tc.args})
			var envelope struct {
				Command string
				Data    struct{ Name string }
				Failure *output.Failure
			}
			if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
				t.Fatalf("decode envelope: %v (exit=%d stdout=%q stderr=%q)", err, exit, stdout, stderr)
			}
			var code string
			if envelope.Failure != nil {
				code = envelope.Failure.Code
			}
			if exit != tc.exit || stderr != "" || envelope.Command != tc.command || envelope.Data.Name != tc.topic || code != tc.code {
				t.Fatalf("exit=%d stdout=%s stderr=%q, want exit=%d Command=%q Data.Name=%q Failure.Code=%q and empty stderr",
					exit, stdout, stderr, tc.exit, tc.command, tc.topic, tc.code)
			}
		})
	}
}

func TestHelpInvalidJQCommand(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code string
	}{
		{name: "help", args: []string{"help", "-o", "json"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "help known topic", args: []string{"help", "instance", "login", "-o", "json"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "help unknown topic", args: []string{"help", "does-not-exist", "-o", "json"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "root help flag", args: []string{"--help", "-o", "json"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "JSON command help flag", args: []string{"status", "--help", "-o", "json"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "text command help flag", args: []string{"instance", "login", "--help", "-o", "json"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "text command shorthand", args: []string{"instance", "login", "-h", "-o", "json"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "explicit boolean help flag", args: []string{"status", "--help=true", "-ojson"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "unknown command help flag", args: []string{"does-not-exist", "--help", "-o", "json"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "unknown topic without jq", args: []string{"help", "does-not-exist", "-o", "json"}, code: "INVALID_USAGE"},
		{name: "unknown topic after global flags", args: []string{"-o", "json", "help", "does-not-exist"}, code: "INVALID_USAGE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := slices.Clone(tc.args)
			if tc.code == "INVALID_JQ_EXPRESSION" {
				args = append(args, "--jq", "invalid[")
			}
			inv := cliInvocation{args: args}
			exit, stdout, stderr := runObservedCLICapture(t, inv)
			var envelope struct {
				Command string
				Failure *output.Failure
			}
			if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
				t.Fatalf("decode help failure: %v (exit=%d stdout=%q stderr=%q)", err, exit, stdout, stderr)
			}
			if exit != output.ExitUsage || stderr != "" || envelope.Command != "help" ||
				envelope.Failure == nil || envelope.Failure.Code != tc.code {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want a help %s envelope and exit 2", exit, stdout, stderr, tc.code)
			}
			t.Logf("agr %v: Command=%s Failure.Code=%s exit=%d stderr=%q", args, envelope.Command, envelope.Failure.Code, exit, stderr)
		})
	}
}

func TestDisabledHelpFlagPreservesCommandError(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code string
	}{
		{name: "long false", args: []string{"--help=false", "-o", "json", "--jq", "invalid["}, code: "INVALID_JQ_EXPRESSION"},
		{name: "short false", args: []string{"-h=false", "-o", "json", "--jq", "invalid["}, code: "INVALID_JQ_EXPRESSION"},
		{name: "last value false", args: []string{"--help", "-h=0", "-o", "json", "--jq", "invalid["}, code: "INVALID_JQ_EXPRESSION"},
		{name: "invalid boolean", args: []string{"--help=bogus", "--help=true", "-o", "json"}, code: "INVALID_USAGE"},
		{name: "literal help", args: []string{"ins-review", "-o", "json", "--", "--help"}, code: "INVALID_USAGE"},
		{name: "literal short help", args: []string{"ins-review", "-o", "json", "--", "-h"}, code: "INVALID_USAGE"},
		{name: "jq value", args: []string{"-o", "json", "--jq", "--help"}, code: "INVALID_JQ_EXPRESSION"},
		{name: "command flag value", args: []string{"--user", "--help", "-o", "json", "--jq", "invalid["}, code: "INVALID_JQ_EXPRESSION"},
		{name: "command flag value is a dash delimiter", args: []string{"--user", "--", "-o", "json", "--jq", "invalid["}, code: "INVALID_JQ_EXPRESSION"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := commandArgs("instance.login", tc.args...)
			exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: args})
			var envelope struct {
				Command string
				Failure *output.Failure
			}
			if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
				t.Fatalf("decode login failure: %v (exit=%d stdout=%q stderr=%q)", err, exit, stdout, stderr)
			}
			if exit != output.ExitUsage || stderr != "" || envelope.Command != "instance.login" ||
				envelope.Failure == nil || envelope.Failure.Code != tc.code {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want an instance.login %s envelope and exit 2", exit, stdout, stderr, tc.code)
			}
		})
	}
	t.Run("literal output flag", func(t *testing.T) {
		args := commandArgs("instance.login", "ins-review", "--", "-o", "json")
		exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: args})
		if exit != output.ExitUsage || stdout != "" || !strings.Contains(stderr, "INVALID_USAGE") {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want a text usage error and exit 2", exit, stdout, stderr)
		}
	})
}

func TestJSONHelpHonorsCobraFlagErrors(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"tool", "create", "--not-a-flag", "value", "--help", "-o=json"}, "unknown flag: --not-a-flag"},
		{[]string{"tool", "create", "--not-a-flag", "value", "--help", "-o", "json"}, "unknown flag: --not-a-flag"},
		{[]string{"tool", "create", "--help", "-o", "json", "-hZ"}, "unknown shorthand"},
		{[]string{"tool", "create", "--help", "-o", "json", "---description"}, "bad flag syntax"},
		{[]string{"tool", "create", "--help", "-o", "json", "--description"}, "flag needs an argument"},
		{[]string{"tool", "create", "--help", "-o", "json", "--generate-skeleton=bad"}, "invalid argument"},
		{[]string{"help", "tool", "create", "-o", "json", "--not-a-flag"}, "unknown flag: --not-a-flag"},
		{[]string{"help", "does-not-exist", "--help", "-o", "json", "--not-a-flag"}, "unknown flag: --not-a-flag"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: tc.args})
			var envelope struct {
				Failure *output.Failure
			}
			if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
				t.Fatalf("decode usage error: %v (exit=%d stdout=%q stderr=%q)", err, exit, stdout, stderr)
			}
			if exit != output.ExitUsage || stderr != "" || envelope.Failure == nil ||
				envelope.Failure.Code != "INVALID_USAGE" || !strings.Contains(envelope.Failure.Message, tc.message) {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want INVALID_USAGE with %q", exit, stdout, stderr, tc.message)
			}
		})
	}
}

func TestJSONOutputSurvivesCobraFlagErrors(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		env     []string
		command string
		message string
	}{
		{args: []string{"tool", "create", "---description", "-o", "json"}, command: "tool.create", message: "bad flag syntax: ---description"},
		{args: []string{"tool", "create", "-o", "json", "---description"}, command: "tool.create", message: "bad flag syntax: ---description"},
		{args: []string{"status", "-foo"}, env: []string{"AGR_OUTPUT=json"}, command: "status", message: "unknown shorthand flag: 'f'"},
		{args: []string{"i", "rm", "-yfo"}, env: []string{"AGR_OUTPUT=json"}, command: "instance.delete", message: "unknown shorthand flag: 'f'"},
		{args: []string{"i", "rm", "-yfoo"}, env: []string{"AGR_OUTPUT=json"}, command: "instance.delete", message: "unknown shorthand flag: 'f'"},
		{args: []string{"status", "--output"}, env: []string{"AGR_OUTPUT=json"}, command: "status", message: "flag needs an argument: --output"},
		{args: []string{"instance", "list", "--max-results=abc", "-o", "json"}, command: "instance.list", message: `parsing "abc"`},
		{args: []string{"tool", "create", "--description", "-foo", "---bad", "-o", "json"}, command: "tool.create", message: "bad flag syntax: ---bad"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: tc.args, env: tc.env})
			var envelope struct {
				Command string
				Failure *output.Failure
			}
			if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
				t.Fatalf("decode usage error: %v (exit=%d stdout=%q stderr=%q)", err, exit, stdout, stderr)
			}
			if exit != output.ExitUsage || stderr != "" || envelope.Command != tc.command || envelope.Failure == nil ||
				envelope.Failure.Code != "INVALID_USAGE" || !strings.Contains(envelope.Failure.Message, tc.message) {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want %s INVALID_USAGE with %q and exit 2", exit, stdout, stderr, tc.command, tc.message)
			}
		})
	}
}

func TestLastOutputFlagWinsForHelpAndJQ(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		exit   int
		needle string
	}{
		{[]string{"tool", "create", "--help", "-o", "json", "-o", "text"}, 0, "agr tool create"},
		{[]string{"tool", "create", "--help", "-o", "json", "-o", "text", "--jq", "."}, output.ExitUsage, "--jq can only be used with explicit -o json"},
		{[]string{"tool", "create", "--generate-skeleton", "-o", "json", "-o", "text", "--jq", "."}, output.ExitUsage, "JQ_REQUIRES_JSON"},
		{[]string{"tool", "create", "--help", "-o", "json", "---description", "-o", "text"}, output.ExitUsage, "bad flag syntax: ---description"},
		{[]string{"status", "-o", "json", "--debug=bogus", "-o", "text"}, output.ExitUsage, `parsing "bogus"`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: tc.args})
			if exit != tc.exit || json.Valid([]byte(stdout)) || !strings.Contains(stdout+stderr, tc.needle) {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want text %q with exit %d", exit, stdout, stderr, tc.needle, tc.exit)
			}
		})
	}

	t.Run("last jq survives cobra flag error", func(t *testing.T) {
		exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{
			args: []string{"status", "-o", "json", "--jq", ".Failure.Code", "---bad", "--jq", ".Failure.Message"},
		})
		if exit != output.ExitUsage || stderr != "" || strings.TrimSpace(stdout) != "bad flag syntax: ---bad" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want last --jq output %q with exit 2", exit, stdout, stderr, "bad flag syntax: ---bad")
		}
	})

	t.Run("last output explicitly enables jq", func(t *testing.T) {
		exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{
			args: []string{"status", "-o", "text", "-o", "json", "--jq", ".Data.EffectiveOutput"},
		})
		if exit != 0 || stderr != "" || strings.TrimSpace(stdout) != "json" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want JSON projected to json", exit, stdout, stderr)
		}
	})

	t.Run("environment output does not enable jq", func(t *testing.T) {
		code, exit, _, _ := runObservedFailureCapture(t, cliInvocation{
			args: []string{"status", "--jq", "."},
			env:  []string{"AGR_OUTPUT=json"},
		})
		if exit != output.ExitUsage || code != "JQ_REQUIRES_JSON" {
			t.Fatalf("exit=%d code=%s, want exit 2 and JQ_REQUIRES_JSON", exit, code)
		}
	})
}

func TestConfiguredNDJSONRequiresExplicitOutput(t *testing.T) {
	env := []string{"AGR_OUTPUT=ndjson"}
	t.Run("command", func(t *testing.T) {
		code, exit, stdout, stderr := runObservedFailureCapture(t, cliInvocation{
			args: []string{"instance", "list"},
			env:  env,
		})
		if exit != output.ExitUsage || code != "INVALID_CONFIG" || stdout != "" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want a text INVALID_CONFIG failure with exit 2", exit, stdout, stderr)
		}
	})
	t.Run("status", func(t *testing.T) {
		exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: []string{"status"}, env: env})
		if exit != 0 || stderr != "" || !strings.Contains(stdout, "Render out:   text") ||
			!strings.Contains(stdout, "Config error: ndjson is only supported for streaming when passed explicitly") {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want a successful text diagnostic", exit, stdout, stderr)
		}
	})
}

func TestLocalFlagValuesPreserveJSONOutput(t *testing.T) {
	for _, tc := range []struct {
		command string
		prefix  []string
		flags   []string
		tail    []string
		help    bool
		failure string
	}{
		{command: "version", prefix: []string{"-ho", "version"}, tail: []string{"json"}, help: true},
		{command: "tool.create", prefix: []string{"tool", "-ho", "create"}, tail: []string{"json"}, help: true},
		{command: "tool.create", prefix: []string{"tool", "--description", "--", "create"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}},
		{command: "tool.create", prefix: []string{"tool", "--description", "--config", "create"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}},
		{command: "tool.create", prefix: []string{"tool", "--description", "--debug", "create"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}},
		{command: "tool.create", prefix: []string{"--description", "--", "tool", "create"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}},
		{command: "tool.create", prefix: []string{"tool", "--description", "--", "create"}, tail: []string{"--help", "-o", "json"}, help: true},
		{command: "instance.delete", prefix: []string{"i", "rm", "-yho"}, tail: []string{"json"}, help: true},
		{command: "tool.create", flags: []string{"--description", "--"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}},
		{command: "tool.create", flags: []string{"--description=--"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}},
		{command: "tool.create", flags: []string{"--description", "--help"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}},
		{command: "tool.create", flags: []string{"--description", "--"}, tail: []string{"--help", "-o", "json"}, help: true},
		{command: "tool.create", flags: []string{"--description=--"}, tail: []string{"--help", "-o", "json"}, help: true},
		{command: "instance.code.run", flags: []string{"-c", "--"}, tail: []string{"--help", "-o", "json"}, help: true},
		{command: "instance.code.run", flags: []string{"-c=--"}, tail: []string{"--help", "-o", "json"}, help: true},
		{command: "instance.code.run", flags: []string{"-c", "--"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}, failure: "SKELETON_UNSUPPORTED"},
		{command: "instance.code.run", flags: []string{"-c=--"}, tail: []string{"--generate-skeleton", "-o", "json", "--jq", "."}, failure: "SKELETON_UNSUPPORTED"},
		{command: "tool.delete", flags: []string{"-yho"}, tail: []string{"json"}, help: true},
	} {
		args := commandArgs(tc.command, slices.Concat(tc.flags, tc.tail)...)
		if tc.prefix != nil {
			args = slices.Concat(tc.prefix, tc.tail)
		}
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: args})
			var envelope struct {
				Command string
				Status  string
				Data    map[string]json.RawMessage
				Failure *output.Failure
			}
			if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
				t.Fatalf("decode JSON output: %v (exit=%d stdout=%q stderr=%q)", err, exit, stdout, stderr)
			}
			if tc.failure != "" {
				if exit != output.ExitUsage || stderr != "" || envelope.Command != tc.command ||
					envelope.Failure == nil || envelope.Failure.Code != tc.failure {
					t.Fatalf("exit=%d stdout=%q stderr=%q, want %s for %s", exit, stdout, stderr, tc.failure, tc.command)
				}
				return
			}
			wantCommand := tc.command
			if tc.help {
				wantCommand = "help"
				if got := string(envelope.Data["Name"]); got != strconv.Quote(tc.command) {
					t.Errorf("help schema name = %q, want %s", got, tc.command)
				}
			} else if _, ok := envelope.Data["ToolName"]; !ok {
				t.Errorf("tool.create skeleton lacks ToolName: %s", stdout)
			}
			if exit != 0 || stderr != "" || envelope.Command != wantCommand || envelope.Status != "succeeded" || envelope.Failure != nil {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want success for %s", exit, stdout, stderr, wantCommand)
			}
		})
	}
}

func TestDelimiterAndFlagValueBoundaries(t *testing.T) {
	for _, tc := range []struct {
		args                    []string
		exit                    int
		command, code, fragment string
	}{
		{args: []string{"-ho", "version", "ndjson"}, exit: output.ExitUsage, fragment: "-o ndjson is not supported with --help"},
		{args: []string{"tool", "--description", "--", "--help", "-o", "json"}, exit: output.ExitUsage, fragment: "unknown flag: --description"},
		{args: []string{"status", "--", "--help", "-o", "json"}, fragment: "Region:"},
		{args: []string{"instance", "exec", "ins-1", "-o", "json", "--", "--help", "-o", "text"}, exit: output.ExitAuthOrPermission, command: "instance.exec", code: "MISSING_CLOUD_CREDENTIALS"},
		{args: []string{"--config", "--", "status", "-o", "json"}, exit: output.ExitUsage, command: "status", code: "CONFIG_INIT_FAILED", fragment: `"Path":"--"`},
		{args: []string{"help", "instance", "login", "-o", "json"}, command: "help", fragment: `"Name":"instance.login"`},
		{args: []string{"instance", "login", "--help", "-o", "json"}, command: "help", fragment: `"Name":"instance.login"`},
		{args: []string{"help", "help", "-o", "json"}, command: "help", fragment: `"Name":"help"`},
		{args: []string{"does-not-exist", "--help", "-o", "json"}, exit: output.ExitUsage, command: "help", code: "INVALID_USAGE"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: tc.args})
			if exit != tc.exit || !strings.Contains(stdout+stderr, tc.fragment) {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want exit %d and %q", exit, stdout, stderr, tc.exit, tc.fragment)
			}
			if tc.command == "" {
				if json.Valid([]byte(stdout)) {
					t.Fatalf("want text output, got %s", stdout)
				}
				return
			}
			var envelope struct {
				Command string
				Failure *output.Failure
			}
			if err := json.Unmarshal([]byte(stdout), &envelope); err != nil || envelope.Command != tc.command || stderr != "" {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want JSON for %s: %v", exit, stdout, stderr, tc.command, err)
			}
			var code string
			if envelope.Failure != nil {
				code = envelope.Failure.Code
			}
			if code != tc.code {
				t.Fatalf("Failure.Code = %q, want %q", code, tc.code)
			}
		})
	}
}

func TestCodeRunLocalFlagConsumesDashBeforeJQ(t *testing.T) {
	for _, flags := range [][]string{{"-c", "--"}, {"-c=--"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			args := commandArgs("instance.code.run", remoteCodeFixtureInstance, "--domain", remoteCodeFixtureDomain)
			args = append(args, flags...)
			args = append(args, "-o", "json", "--jq", ".")
			// The child treats a pipe as a second code source, even when it is empty.
			stdin, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stdin.Close() })
			code, exit, stdout, stderr := runObservedFailureCapture(t, cliInvocation{
				args:  args,
				env:   append(slices.Clone(fakeCloudCredentials), remoteCodeFailureFixtureEnv+"=1"),
				stdin: stdin,
			})
			if exit != output.ExitRemoteExecFailed || code != "REMOTE_CODE_FAILED" || stderr != "" {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want remote code execution failure", exit, stdout, stderr)
			}
		})
	}
}

func TestNDJSONWithoutStreaming(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code string
	}{
		{args: []string{"-o", "ndjson"}, code: "NDJSON_REQUIRES_STREAM"},
		{args: []string{"instance", "exec", "ins-invariant", "-o", "ndjson", "--", "true"}, code: "NDJSON_REQUIRES_STREAM"},
		{args: []string{"instance", "login", "ins-invariant", "-o", "ndjson"}, code: "UNSUPPORTED_OUTPUT"},
	} {
		if code, exit, stdout, stderr := runObservedFailureCapture(t, cliInvocation{args: tc.args, env: fakeCloudCredentials}); code != tc.code || exit != output.ExitUsage || stdout != "" {
			t.Errorf("agr %v: exit=%d stdout=%q stderr=%q, want %s and exit 2", tc.args, exit, stdout, stderr, tc.code)
		}
	}
}

func TestCredentialFailureBoundaries(t *testing.T) {
	exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{args: commandArgs("instance.mobile.list", "-o", "json")})
	if exit != 0 || stderr != "" {
		t.Fatalf("instance mobile list without credentials: exit=%d stdout=%q stderr=%q", exit, stdout, stderr)
	}
	for _, tc := range []struct {
		command string
		code    string
	}{
		{command: "instance.mobile.disconnect", code: "NO_ACTIVE_TUNNEL"},
		{command: "instance.delete", code: "PARTIAL_DELETE_FAILED"},
	} {
		args := commandArgs(tc.command, "ins-invariant", "-o", "json")
		if got := runObservedFailureCode(t, cliInvocation{args: args}); got != tc.code {
			t.Errorf("%s without credentials: got %s, want %s", tc.command, got, tc.code)
		}
	}
}

func TestCredentialEmptyFlagFailures(t *testing.T) {
	catalog := loadFailureCatalog(t)
	for _, tc := range []struct {
		command  string
		flag     string
		required bool
		args     []string
	}{
		{"credential.secret.set", "scope", true, []string{"--credential-provider-id", "p", "--user-id", "u", "--secret", "s"}},
		{"credential.secret.get", "scope", true, []string{"--credential-provider-id", "p", "--workload-identity-token", "t"}},
		{"credential.secret.delete", "scope", false, []string{"--credential-provider-id", "p", "--user-id", "u"}},
		{"credential.oauth2.complete", "user-id", true, []string{"--session-uri", "s"}},
		{"credential.oauth2.complete", "session-uri", true, []string{"--user-id", "u"}},
	} {
		t.Run(tc.command+"/"+tc.flag, func(t *testing.T) {
			const code = "INVALID_REQUEST_INPUT"
			command, ok := findFailureCatalogCommand(catalog, tc.command)
			if !ok || !command.declares(code) {
				t.Fatalf("%s must declare %s", tc.command, code)
			}
			args := commandArgs(tc.command, tc.args...)
			if tc.required {
				if got := runObservedFailureCode(t, cliInvocation{args: args, env: fakeCloudCredentials}); got != "INVALID_USAGE" {
					t.Errorf("omitted --%s returned %s, want INVALID_USAGE", tc.flag, got)
				}
			}
			if got := runObservedFailureCode(t, cliInvocation{args: append(args, "--"+tc.flag, ""), env: fakeCloudCredentials}); got != code {
				t.Fatalf("empty --%s returned %s, want %s", tc.flag, got, code)
			}
		})
	}
}

// testDeclaredFailuresAreTriggerable proves every failure code the schema
// declares is observable from a command that declares it.
func testDeclaredFailuresAreTriggerable(t *testing.T) {
	catalog := loadFailureCatalog(t)
	declared := map[string][]string{}
	for _, command := range catalog {
		for _, code := range command.Failures {
			declared[code] = append(declared[code], command.Name)
		}
	}
	if len(declared) == 0 {
		t.Fatal("schema catalog declares no failure codes")
	}

	ruleCovered := map[string]bool{}
	for _, lane := range declaredFailuresRuleLanes() {
		lane := lane
		t.Run("rule/"+lane.code, func(t *testing.T) {
			cases := 0
			for _, command := range catalog {
				if !lane.applies(command) {
					if lane.code == "REQUEST_ARG_CONFLICT" && command.declares(lane.code) {
						t.Errorf("%s declares %s without a positional request binding", command.Name, lane.code)
					}
					if lane.code == "REQUEST_ARG_CONFLICT" && command.SupportsRequest && len(command.Args) == 0 {
						args := commandArgs(command.Name, "invariant-extra", "--request", "{}")
						if got := runObservedFailureCode(t, cliInvocation{args: args}); got != "INVALID_USAGE" {
							t.Errorf("%s with an extra positional argument: got %s, want INVALID_USAGE", command.Name, got)
						}
					}
					continue
				}
				want := lane.code
				// A bulk handler may report credential failures in its result.
				// Exercise it either way so an incorrect declaration is visible.
				if lane.missingCredentials && !command.declares(lane.code) && command.declares("PARTIAL_DELETE_FAILED") {
					want = "PARTIAL_DELETE_FAILED"
				}
				if !command.declares(want) {
					t.Errorf("%s (%s) does not declare %s; the lane precondition and the published schema disagree", command.Name, lane.label, lane.code)
					if !lane.missingCredentials {
						continue
					}
				}
				invocation := lane.invoke(command)
				if lane.missingCredentials {
					switch command.Name {
					case "instance.login":
						// Bypass the TTY check so the actual login handler validates credentials.
						invocation.env = []string{loginFailureFixtureEnv + "=1"}
					case "instance.mobile.connect":
						// Connect resolves ADB before checking credentials. The file
						// only needs to pass path validation for this case.
						adb := filepath.Join(t.TempDir(), "adb.exe")
						if err := os.WriteFile(adb, nil, 0o700); err != nil {
							t.Fatalf("create ADB fixture: %v", err)
						}
						invocation.env = []string{"ADB_PATH=" + adb}
					}
				}
				cases++
				if got := runObservedFailureCode(t, invocation); got != want {
					t.Errorf("%s (%s): got %s, want %s\n  args: %v", command.Name, lane.label, got, want, invocation.args)
				}
			}
			if cases == 0 {
				t.Fatalf("lane %s generated no cases", lane.code)
			}
			if lane.code == "INVALID_JQ_EXPRESSION" {
				// The per-command sweep above renders a failure envelope. Assert
				// the success-envelope path too, on a command with no inputs.
				success := cliInvocation{args: []string{"schema", "-o", "json", "--jq", "invalid["}}
				if got := runObservedFailureCode(t, success); got != lane.code {
					t.Errorf("succeeded-envelope path: got %s, want %s", got, lane.code)
				}
			}
			t.Logf("%s: %d command(s) triggered", lane.code, cases)
			ruleCovered[lane.code] = true
		})
	}

	triggers, conflicts := declaredFailureTriggers()
	for _, code := range conflicts {
		t.Errorf("previewFailureTriggers[%s] duplicates a stable trigger; pick a code the stable build does not cover", code)
	}
	usedExemptions := map[string]bool{}
	for _, code := range sortedKeys(declared) {
		code := code
		t.Run("table/"+code, func(t *testing.T) {
			trigger, ok := triggers[code]
			if !ok {
				if ruleCovered[code] {
					return
				}
				if exemption, exempt := stableFailureExemptions[code]; exempt {
					usedExemptions[code] = true
					t.Logf("declared by %s; exempt: %s", strings.Join(declared[code], ", "), exemption.reason)
					return
				}
				t.Fatalf("declared by %s but no in-process trigger is registered: add a rule lane, a stableFailureTriggers entry, or a reasoned stableFailureExemptions entry",
					strings.Join(declared[code], ", "))
			}
			command, ok := findFailureCatalogCommand(catalog, trigger.command)
			if !ok {
				t.Fatalf("trigger command %q is not in the schema catalog", trigger.command)
			}
			if !command.declares(code) {
				t.Fatalf("trigger command %q does not declare %s (declared by %s)", trigger.command, code, strings.Join(declared[code], ", "))
			}
			if got := trigger.run(t); got != code {
				t.Fatalf("trigger for %s via %s observed %s", code, trigger.command, got)
			}
		})
	}

	for code, trigger := range triggers {
		if _, ok := declared[code]; !ok {
			t.Errorf("stableFailureTriggers[%s] (via %s) is stale: no command declares %s", code, trigger.command, code)
		}
	}
	for code := range stableFailureExemptions {
		if _, declaredNow := declared[code]; !declaredNow {
			t.Errorf("stableFailureExemptions[%s] is stale: no command declares %s", code, code)
		}
	}
}

func findFailureCatalogCommand(commands []failureCatalogCommand, name string) (failureCatalogCommand, bool) {
	for _, command := range commands {
		if command.Name == name {
			return command, true
		}
	}
	return failureCatalogCommand{}, false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ── per-code trigger table ────────────────────────────────────────────────

// stableFailureTriggers maps a declared failure code to a real command that
// declares it and an in-process run that observes the code. Codes covered by
// declaredFailuresRuleLanes must not be duplicated here.
var stableFailureTriggers = map[string]failureTrigger{
	// ── isolated CLI invocations ─────────────────────────────────────────
	// Each entry re-executes the real command tree with fake cloud credentials
	// and a closed loopback endpoint, so a case that escapes its validation
	// step fails on a refused connection rather than a real network call.
	"ADB_NOT_FOUND": declaredFailureCLITrigger("instance.mobile.connect", cliInvocation{
		args: commandArgs("instance.mobile.connect", "ins-invariant"),
		env:  append([]string{"ADB_PATH=" + missingInputPath}, fakeCloudCredentials...),
	}),
	"CONFIG_EXISTS": {command: "init", run: func(t *testing.T) string {
		home := t.TempDir()
		writeInvariantHomeFile(t, home, ".agr/config.toml", "[auth]\nsecret_id = \"invariant\"\n")
		return runObservedFailureCode(t, cliInvocation{
			home: &home,
			args: commandArgs("init", "--secret-id", "invariant", "--secret-key", "invariant"),
		})
	}},
	"CONFIG_INIT_FAILED": declaredFailureCLITrigger("init", cliInvocation{
		// An empty HOME leaves no resolvable config path.
		args: commandArgs("init", "--secret-id", "invariant", "--secret-key", "invariant"),
		env:  []string{"HOME="},
	}),
	"CONFIG_WRITE_FAILED": {command: "config.set", run: func(t *testing.T) string {
		home := t.TempDir()
		// A regular file where the config directory must be makes the persist
		// step fail deterministically, including as root (chmod 0400 does not
		// stop a privileged writer).
		if err := os.WriteFile(filepath.Join(home, ".agr"), []byte("not a directory\n"), 0o600); err != nil {
			t.Fatalf("create blocking ~/.agr file: %v", err)
		}
		code := runObservedFailureCode(t, cliInvocation{home: &home, args: commandArgs("config.set", "output", "json")})
		if code != "CONFIG_WRITE_FAILED" {
			t.Fatalf("config.set against a non-directory ~/.agr observed %s, want CONFIG_WRITE_FAILED", code)
		}
		return code
	}},
	"CONFLICTING_FLAGS": {command: "instance.code.run", run: func(t *testing.T) string {
		return runCodeRunFailure(t, []string{"ins-invariant"}, map[string]command.FlagValue{
			"code":                 stringFlagValue("code", "print(1)"),
			"language":             stringFlagValue("language", "python"),
			"create-temp-instance": boolFlagValue("create-temp-instance", true),
			"tool-name":            stringFlagValue("tool-name", "invariant-tool"),
			"tool-id":              stringFlagValue("tool-id", "sdt-invariant"),
		})
	}},
	"CONFLICTING_INPUTS": declaredFailureCLITrigger("credential.secret.set", cliInvocation{
		args: commandArgs("credential.secret.set", "--credential-provider-id", "p", "--user-id", "u", "--scope", "read", "--secret", "s", "--from-stdin"),
		env:  fakeCloudCredentials,
	}),
	"DOCTOR_CHECKS_FAILED": declaredFailureCLITrigger("doctor", cliInvocation{args: commandArgs("doctor")}),
	"INVALID_ADDRESS": declaredFailureCLITrigger("instance.proxy", cliInvocation{
		args: commandArgs("instance.proxy", "ins-invariant", "8080", "--address", "1.2.3.999"),
		env:  fakeCloudCredentials,
	}),
	"INVALID_CLEANUP": {command: "instance.code.run", run: func(t *testing.T) string {
		return runCodeRunFailure(t, []string{"ins-invariant"}, map[string]command.FlagValue{
			"code":                 stringFlagValue("code", "print(1)"),
			"language":             stringFlagValue("language", "python"),
			"create-temp-instance": boolFlagValue("create-temp-instance", true),
			"tool-name":            stringFlagValue("tool-name", "invariant-tool"),
			"cleanup":              stringFlagValue("cleanup", "bogus"),
		})
	}},
	"INVALID_CONFIG":     declaredFailureCLITrigger("config.set", cliInvocation{args: commandArgs("config.set", "output", "bogus")}),
	"INVALID_CONFIG_KEY": declaredFailureCLITrigger("config.set", cliInvocation{args: commandArgs("config.set", "bogus.key", "v")}),
	"INVALID_ENV": declaredFailureCLITrigger("instance.exec", cliInvocation{
		args: commandArgs("instance.exec", "ins-invariant", "--env", "BAD", "--", "echo", "hi"),
		env:  fakeCloudCredentials,
	}),
	"INVALID_IDLE_TTL": declaredFailureCLITrigger("pre-cache-image-cleanup-policy.create", cliInvocation{
		args: commandArgs("pre-cache-image-cleanup-policy.create", "--name", "n", "--idle-ttl", "0s"),
		env:  fakeCloudCredentials,
	}),
	"INVALID_LOCAL_PATH": declaredFailureCLITrigger("instance.file.upload", cliInvocation{
		args: commandArgs("instance.file.upload", "ins-invariant", missingInputPath, "/remote/file"),
		env:  fakeCloudCredentials,
	}),
	"INVALID_PAGINATION": declaredFailureCLITrigger("instance.list", cliInvocation{
		args: commandArgs("instance.list", "--all", "--limit", "5"),
		env:  fakeCloudCredentials,
	}),
	"INVALID_PORT": declaredFailureCLITrigger("instance.proxy", cliInvocation{
		args: commandArgs("instance.proxy", "ins-invariant", "99999"),
		env:  fakeCloudCredentials,
	}),
	"INVALID_SECRET": {command: "credential.secret.set", run: func(t *testing.T) string {
		// One byte past the documented 64 KiB cap is rejected before any call.
		return runObservedFailureCode(t, cliInvocation{
			args:  commandArgs("credential.secret.set", "--credential-provider-id", "p", "--user-id", "u", "--scope", "read", "--from-stdin"),
			stdin: strings.NewReader(strings.Repeat("x", 65537)),
			env:   fakeCloudCredentials,
		})
	}},
	"INVALID_SHELL":  declaredFailureCLITrigger("completion", cliInvocation{args: commandArgs("completion", "invariant-shell")}),
	"MISSING_ACTION": declaredFailureCLITrigger("api.call", cliInvocation{args: commandArgs("api.call", "--request", "{}"), env: fakeCloudCredentials}),
	"MISSING_CODE": declaredFailureCLITrigger("instance.code.run", cliInvocation{
		args: commandArgs("instance.code.run", "ins-invariant", "--language", "python"),
		env:  fakeCloudCredentials,
	}),
	"MISSING_COMMAND_SEPARATOR": declaredFailureCLITrigger("instance.exec", cliInvocation{
		args: commandArgs("instance.exec", "ins-invariant", "echo", "hi"),
		env:  fakeCloudCredentials,
	}),
	"MISSING_INSTANCE": {command: "instance.code.run", run: func(t *testing.T) string {
		return runCodeRunFailure(t, nil, map[string]command.FlagValue{
			"code":     stringFlagValue("code", "print(1)"),
			"language": stringFlagValue("language", "python"),
		})
	}},
	"MISSING_REQUIRED_INPUT": declaredFailureCLITrigger("pre-cache-image-task.get", cliInvocation{
		args: commandArgs("pre-cache-image-task.get"),
		env:  fakeCloudCredentials,
	}),
	"MISSING_SECRET": declaredFailureCLITrigger("credential.secret.set", cliInvocation{
		args: commandArgs("credential.secret.set", "--credential-provider-id", "p", "--user-id", "u", "--scope", "read"),
		env:  fakeCloudCredentials,
	}),
	"MISSING_SEPARATOR": declaredFailureCLITrigger("instance.mobile.adb", cliInvocation{
		args: commandArgs("instance.mobile.adb", "ins-invariant"),
		env:  fakeCloudCredentials,
	}),
	"NDJSON_REQUIRES_STREAM": declaredFailureCLITrigger("instance.code.run", cliInvocation{
		args: commandArgs("instance.code.run", "ins-invariant", "-o", "ndjson"),
		env:  fakeCloudCredentials,
	}),
	"NO_ACTIVE_TUNNEL": declaredFailureCLITrigger("instance.mobile.disconnect", cliInvocation{
		args: commandArgs("instance.mobile.disconnect", "ins-invariant"),
		env:  fakeCloudCredentials,
	}),
	"NO_UPDATE_FIELDS": declaredFailureCLITrigger("identity.update", cliInvocation{
		args: commandArgs("identity.update", "wi-invariant"),
		env:  fakeCloudCredentials,
	}),
	"REMOTE_CODE_FAILED": {command: "instance.code.run", run: func(t *testing.T) string {
		return runObservedFailureCode(t, remoteCodeFailureInvocation("json"))
	}},
	"REMOTE_COMMAND_FAILED": {command: "instance.mobile.adb", run: func(t *testing.T) string {
		return runObservedFailureCode(t, mobileADBFailureInvocation(t, "json", 17))
	}},
	"STDOUT_CONFLICT": declaredFailureCLITrigger("instance.file.download", cliInvocation{
		args: commandArgs("instance.file.download", "ins-invariant", "/remote/file", "-", "-o", "json"),
		env:  fakeCloudCredentials,
	}),
	"STREAM_JSON_CONFLICT": declaredFailureCLITrigger("instance.code.run", cliInvocation{
		args: commandArgs("instance.code.run", "ins-invariant", "-c", "print(1)", "--stream", "-o", "json"),
		env:  fakeCloudCredentials,
	}),
	"TTY_REQUIRED": declaredFailureCLITrigger("instance.login", cliInvocation{
		args: commandArgs("instance.login", "ins-invariant"),
		env:  fakeCloudCredentials,
	}),
	"UNSUPPORTED_OUTPUT": declaredFailureCLITrigger("completion", cliInvocation{
		args: commandArgs("completion", "bash", "-o", "json"),
	}),
	"UNSUPPORTED_LANGUAGE": declaredFailureCLITrigger("instance.code.run", cliInvocation{
		args: commandArgs("instance.code.run", "ins-invariant", "--language", "invariant-language", "-c", "print(1)"),
		env:  fakeCloudCredentials,
	}),
	"UPDATE_CHECK_FAILED": declaredFailureCLITrigger("update", cliInvocation{
		// A closed loopback port fails the VERSION fetch without network access.
		args: commandArgs("update"),
		env:  []string{"_TEST_VERSION_URL=http://127.0.0.1:1/version"},
	}),

	// ── in-process module triggers ───────────────────────────────────────
	"AFFINITY_DISABLED": {command: "deployment.proxy", run: func(t *testing.T) string {
		// The deployment resolves but enables no affinity.
		withFakeCloudCredentials(t)
		cp := invariantDeploymentControlPlane{deployment: apivalue.Object{"DeploymentId": "dep-invariant"}}
		return runModuleFailure(t, deploymentproxy.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("deployment.proxy", []string{"dep-invariant", "8080"}, map[string]command.FlagValue{
			"address":     stringFlagValue("address", "127.0.0.1"),
			"affinity-id": stringFlagValue("affinity-id", "affinity-invariant"),
		}))
	}},
	"CLIENT_TOKEN_CONFLICT": {command: "instance.create", run: func(t *testing.T) string {
		cp := invariantCallControlPlane{call: func(string, map[string]any) (apivalue.Object, error) {
			return nil, sdkerrors.NewTencentCloudSDKError("DuplicatedClientToken", "token reused", "req-invariant")
		}}
		return runModuleFailure(t, instancecreate.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("instance.create", nil, map[string]command.FlagValue{
			"tool-name": stringFlagValue("tool-name", "invariant-tool"),
		}))
	}},
	"DATA_PLANE_SESSION_ERROR": {command: "instance.login", run: runLoginConnectFailure},
	"DEBUG_MOUNT_CONFLICT": {command: "instance.debug", run: func(t *testing.T) string {
		// The source tool already claims the debug mount path /envd.
		cp := invariantDebugControlPlane{tool: apivalue.Object{
			"ToolId":        "sdt-invariant",
			"StorageMounts": []any{map[string]any{"Name": "invariant-other", "MountPath": "/envd"}},
		}}
		return runModuleFailure(t, instancedebug.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("instance.debug", nil, map[string]command.FlagValue{
			"tool-id": stringFlagValue("tool-id", "sdt-invariant"),
		}))
	}},
	"DEBUG_ROLE_ARN_REQUIRED": {command: "instance.debug", run: func(t *testing.T) string {
		cp := invariantDebugControlPlane{tool: apivalue.Object{"ToolId": "sdt-invariant", "ToolName": "invariant-tool"}}
		return runModuleFailure(t, instancedebug.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("instance.debug", nil, map[string]command.FlagValue{
			"tool-id": stringFlagValue("tool-id", "sdt-invariant"),
		}))
	}},
	"IDENTITY_NOT_FOUND": {command: "identity.get", run: func(t *testing.T) string {
		cp := invariantCallControlPlane{call: func(string, map[string]any) (apivalue.Object, error) { return map[string]any{}, nil }}
		return runModuleFailure(t, identityget.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("identity.get", []string{"wi-invariant"}, nil))
	}},
	"INSTANCE_NOT_FOUND": {command: "instance.get", run: func(t *testing.T) string {
		cp := invariantInstanceControlPlane{instance: func(context.Context, string) (apivalue.Object, error) {
			return nil, output.NewNotFoundError("INSTANCE_NOT_FOUND", "resource not found: ins-invariant", "List resources to find an available ID.")
		}}
		return runModuleFailure(t, instanceget.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("instance.get", []string{"ins-invariant"}, nil))
	}},
	"INTERNAL_ERROR": {command: "instance.create", run: func(t *testing.T) string {
		// The control plane answers without an Instance object.
		cp := invariantCallControlPlane{call: func(string, map[string]any) (apivalue.Object, error) { return map[string]any{}, nil }}
		return runModuleFailure(t, instancecreate.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("instance.create", nil, map[string]command.FlagValue{
			"tool-name": stringFlagValue("tool-name", "invariant-tool"),
		}))
	}},
	"PARTIAL_DELETE_FAILED": {command: "instance.delete", run: func(t *testing.T) string {
		cp := invariantDeleteControlPlane{deleteErr: errors.New("delete refused")}
		return runModuleFailure(t, instancedelete.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("instance.delete", []string{"ins-invariant"}, nil))
	}},
	"PORT_IN_USE": {command: "instance.mobile.connect", run: func(t *testing.T) string {
		return runConnectTunnelFailure(t, invariantTunnel{startErr: syscall.EADDRINUSE})
	}},
	"PROVIDER_NOT_FOUND": {command: "credential.provider.get", run: func(t *testing.T) string {
		cp := invariantCallControlPlane{call: func(string, map[string]any) (apivalue.Object, error) { return map[string]any{}, nil }}
		return runModuleFailure(t, providerget.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("credential.provider.get", []string{"p-invariant"}, nil))
	}},
	"TOOL_NOT_FOUND": {command: "instance.debug", run: func(t *testing.T) string {
		// The name lookup returns no matching tool.
		cp := invariantDebugControlPlane{toolNameLookup: func() (apivalue.Object, error) { return map[string]any{}, nil }}
		return runModuleFailure(t, instancedebug.Module(), command.Deps{ControlPlane: cp}, moduleCommandRequest("instance.debug", nil, map[string]command.FlagValue{
			"tool-name": stringFlagValue("tool-name", "invariant-missing-tool"),
		}))
	}},
	"TUNNEL_AUTH_FAILED": {command: "instance.mobile.connect", run: func(t *testing.T) string {
		return runConnectTunnelFailure(t, invariantTunnel{probeErr: &adbtunnel.HandshakeError{
			Cause: errors.New("handshake rejected"), HTTPStatus: http.StatusUnauthorized,
		}})
	}},
	"TUNNEL_ERROR": {command: "instance.mobile.connect", run: func(t *testing.T) string {
		return runConnectTunnelFailure(t, invariantTunnel{startErr: errors.New("tunnel exploded")})
	}},
	"WAIT_FAILED": {command: "instance.get", run: func(t *testing.T) string {
		return runWaitFailure(t, instanceget.Module(), "instance.get", "FAILED")
	}},
	"WAIT_PREEMPTED": {command: "instance.pause", run: func(t *testing.T) string {
		return runWaitFailure(t, instancepause.Module(), "instance.pause", "STOPPED")
	}},
}

// stableFailureExemptions documents declared codes that this file cannot
// trigger in-process. Every entry must also carry a verifiable claim, checked in
// TestDeclaredFailuresExemptionsStayHonest, so an exemption cannot silently
// hide a code that lost its only emitter or gained an unreachable declaration.
type failureExemption struct {
	reason string
	// emitters is the number of production emission sites the reason depends on.
	emitters int
}

var stableFailureExemptions = map[string]failureExemption{
	// Reachable in production, but only from the connect daemon parent, which
	// spawns a real tunnel child process. TestDaemonFailureProcess in
	// internal/commands/instance/mobile/connect asserts every one of them.
	"TUNNEL_START_FAILED":   {reason: "emitted by the connect daemon parent when spawning the tunnel child", emitters: 3},
	"TUNNEL_EXITED":         {reason: "emitted by the connect daemon parent when the tunnel child exits early", emitters: 1},
	"TUNNEL_PROTOCOL_ERROR": {reason: "emitted by the connect daemon parent on a malformed readiness frame", emitters: 2},
	"TUNNEL_READY_TIMEOUT":  {reason: "emitted by the connect daemon parent when tunnel readiness times out", emitters: 1},
	// The poll timeout lives in internal/commands/internal/resourcewait, which
	// cmd/agr cannot import (nested internal boundary). The internal command
	// tests shorten it through resourcewait.OptionsKey.
	"WAIT_TIMEOUT": {reason: "requires shortening the resourcewait poll timeout, unavailable from cmd/agr", emitters: 1},
}

// testDeclaredFailuresExemptionsStayHonest re-derives each exemption's claim
// from the production sources. Every exemption must have a runtime emitter,
// and a changed emitter count requires reviewing the trigger or exemption.
func testDeclaredFailuresExemptionsStayHonest(t *testing.T) {
	counts := countEmissionSites(t, loadProductionSources(t))
	for code, exemption := range stableFailureExemptions {
		if exemption.emitters <= 0 {
			t.Errorf("stableFailureExemptions[%s] must have a runtime emitter", code)
		}
		got := counts[code]
		if got != exemption.emitters {
			t.Errorf("stableFailureExemptions[%s] claims %d emission site(s) (%s), found %d: %s",
				code, exemption.emitters, exemption.reason, got, "fix the trigger or the exemption")
		}
	}
}

// loadProductionSources reads every production Go file in the module, keyed by
// repo-relative path, so the exemption audit never depends on a hand list.
func loadProductionSources(t *testing.T) map[string]string {
	t.Helper()
	root := filepath.Join("..", "..")
	sources := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		sources[relative] = string(content)
		return nil
	})
	if err != nil {
		t.Fatalf("walk production sources: %v", err)
	}
	if len(sources) < 100 {
		t.Fatalf("read only %d production sources", len(sources))
	}
	return sources
}

// countEmissionSites counts failure constructions, code assignments, and calls
// that pass a code to an error constructor. The AST keeps declaration lists,
// comments, and comparisons outside those positions.
func countEmissionSites(t *testing.T, sources map[string]string) map[string]int {
	t.Helper()
	type packageKey struct{ dir, name string }
	files := make(map[string]*ast.File, len(sources))
	packageConsts := map[packageKey]map[string]*ast.ValueSpec{}
	consts := map[*ast.ValueSpec][]ast.Expr{}
	for path, content := range sources {
		file, err := parser.ParseFile(token.NewFileSet(), path, content, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files[path] = file
		collectEmissionConstValues(file, consts)
		key := packageKey{filepath.Dir(path), file.Name.Name}
		pkg := packageConsts[key]
		if pkg == nil {
			pkg = map[string]*ast.ValueSpec{}
			packageConsts[key] = pkg
		}
		for name, object := range file.Scope.Objects {
			if object.Kind == ast.Con {
				pkg[name] = object.Decl.(*ast.ValueSpec)
			}
		}
	}

	counts := map[string]int{}
	for path, file := range files {
		dir := filepath.Dir(path)
		pkg := packageConsts[packageKey{dir, file.Name.Name}]
		outputName := ""
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if path == "github.com/TencentCloudAgentRuntime/ags-cli/internal/output" {
				outputName = "output"
				if imp.Name != nil {
					outputName = imp.Name.Name
				}
				break
			}
		}
		unqualifiedOutput := filepath.ToSlash(dir) == "internal/output" || outputName == "."
		count := func(expr ast.Expr) {
			if code := resolveEmissionCode(expr, consts, pkg); code != "" {
				counts[code]++
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				name := emissionOutputMember(node.Fun, outputName, unqualifiedOutput)
				if id, ok := node.Fun.(*ast.Ident); ok && id.Name == "daemonFailure" {
					name = id.Name
				}
				switch name {
				case "NewUsageError", "NewNotFoundError", "NewAuthError", "NewConflictError", "NewRemoteExecutionError", "daemonFailure":
					if len(node.Args) > 0 {
						count(node.Args[0])
					}
				}
			case *ast.CompositeLit:
				if emissionOutputMember(node.Type, outputName, unqualifiedOutput) != "Failure" {
					break
				}
				for _, element := range node.Elts {
					if field, ok := element.(*ast.KeyValueExpr); ok {
						if key, ok := field.Key.(*ast.Ident); ok && key.Name == "Code" {
							count(field.Value)
						}
					}
				}
			case *ast.AssignStmt:
				if node.Tok != token.ASSIGN || len(node.Lhs) != len(node.Rhs) {
					break
				}
				for i, lhs := range node.Lhs {
					if field, ok := lhs.(*ast.SelectorExpr); ok && field.Sel.Name == "Code" {
						count(node.Rhs[i])
					}
				}
			}
			return true
		})
	}
	return counts
}

// emissionOutputMember recognizes qualified output members and members used
// without a qualifier inside the output package.
func emissionOutputMember(expr ast.Expr, outputName string, unqualified bool) string {
	switch node := ast.Unparen(expr).(type) {
	case *ast.SelectorExpr:
		if qualifier, ok := node.X.(*ast.Ident); ok && qualifier.Obj == nil && qualifier.Name == outputName {
			return node.Sel.Name
		}
	case *ast.Ident:
		if unqualified {
			return node.Name
		}
	}
	return ""
}

// collectEmissionConstValues records explicit and inherited initializers for each
// const spec. Identifier references are resolved to the declaring spec, so a
// later local shadow cannot change an earlier alias's value.
func collectEmissionConstValues(file *ast.File, values map[*ast.ValueSpec][]ast.Expr) {
	ast.Inspect(file, func(node ast.Node) bool {
		decl, ok := node.(*ast.GenDecl)
		if !ok || decl.Tok != token.CONST {
			return true
		}
		var initializers []ast.Expr
		for _, spec := range decl.Specs {
			value := spec.(*ast.ValueSpec)
			if len(value.Values) > 0 {
				initializers = value.Values
			}
			values[value] = initializers
		}
		return false
	})
}

func resolveEmissionCode(expr ast.Expr, consts map[*ast.ValueSpec][]ast.Expr, packageConsts map[string]*ast.ValueSpec) string {
	seen := map[*ast.Ident]bool{}
	for {
		switch value := ast.Unparen(expr).(type) {
		case *ast.BasicLit:
			if value.Kind == token.STRING {
				code, _ := strconv.Unquote(value.Value)
				return code
			}
		case *ast.Ident:
			if seen[value] {
				return ""
			}
			seen[value] = true
			var spec *ast.ValueSpec
			if value.Obj == nil {
				spec = packageConsts[value.Name]
			} else {
				spec, _ = value.Obj.Decl.(*ast.ValueSpec)
			}
			expr = nil
			for i, initializer := range consts[spec] {
				if i < len(spec.Names) && spec.Names[i].Name == value.Name {
					expr = initializer
					break
				}
			}
			continue
		}
		return ""
	}
}

func TestStringConstAliasesGroupedConst(t *testing.T) {
	const source = `package sample

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

const (
	authCode = "AUTH_FAILED"
)

var failure = output.Failure{Code: authCode}
`
	counts := countEmissionSites(t, map[string]string{"sample.go": source})
	if got := counts["AUTH_FAILED"]; got != 1 {
		t.Fatalf("grouped const authCode produced %d emissions, want 1", got)
	}
}

func TestCountEmissionSitesGroupedTransitiveConst(t *testing.T) {
	const source = `package sample

import out "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

const (
	a = "AUTH_FAILED"
	b = a
)

func emit() {
	%s
}
`
	for _, tc := range []struct {
		name  string
		body  string
		count int
	}{
		{"failure literal", `_ = out.NewCLIError(&out.Failure{Code: b})`, 1},
		{"field assignment", `var failure out.Failure; failure.Code = b`, 1},
		{"error constructor", `_ = out.NewAuthError(b, "denied", "fix")`, 1},
		{"declaration and comparison", `var failure out.Failure; _ = []string{b}; _ = failure.Code == b`, 0},
		{"shadowed alias", `const b = "OTHER"; _ = out.Failure{Code: b}`, 0},
		{"earlier alias", `const c = b; const b = "OTHER"; _ = out.Failure{Code: c}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := countEmissionSites(t, map[string]string{"sample.go": fmt.Sprintf(source, tc.body)})
			if got := counts["AUTH_FAILED"]; got != tc.count {
				t.Fatalf("AUTH_FAILED emissions = %d, want %d", got, tc.count)
			}
		})
	}
	t.Run("cross-file package const", func(t *testing.T) {
		counts := countEmissionSites(t, map[string]string{
			"sample/codes.go": `package sample
const a = "AUTH_FAILED"
`,
			"sample/aliases.go": `package sample
const (
	b = a
	c
)
`,
			"sample/emit.go": `package sample
import out "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
func emit() {
	const earlier = c
	const c = "OTHER"
	_ = out.NewAuthError(earlier, "denied", "fix")
	_ = out.Failure{Code: c}
}
func emitLocalVariable() {
	c := "RUNTIME_CODE"
	_ = out.Failure{Code: c}
}
`,
			"elsewhere/codes.go": `package sample
const a = "WRONG_PACKAGE"
`,
		})
		if counts["AUTH_FAILED"] != 1 || counts["OTHER"] != 1 || len(counts) != 2 {
			t.Fatalf("emissions = %v, want one each for AUTH_FAILED and OTHER", counts)
		}
	})
}

// declaredFailureCLITrigger builds a table entry that runs one isolated CLI
// invocation.
func declaredFailureCLITrigger(command string, invocation cliInvocation) failureTrigger {
	return failureTrigger{command: command, run: func(t *testing.T) string {
		return runObservedFailureCode(t, invocation)
	}}
}

// writeInvariantHomeFile creates one file underneath an isolated HOME.
func writeInvariantHomeFile(t *testing.T, home, relative, content string) {
	t.Helper()
	path := filepath.Join(home, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// ── in-process control-plane fakes ────────────────────────────────────────
// Each fake implements exactly the capability its command asserts, so a trigger
// cannot drift onto an unexpected code path.

// invariantCallControlPlane serves the generated API commands.
type invariantCallControlPlane struct {
	call func(action string, request map[string]any) (apivalue.Object, error)
}

func (c invariantCallControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	return c.call(action, request)
}

// invariantInstanceControlPlane serves commands that read one instance.
type invariantInstanceControlPlane struct {
	instance func(context.Context, string) (apivalue.Object, error)
}

func (c invariantInstanceControlPlane) GetInstance(ctx context.Context, instanceID string) (apivalue.Object, error) {
	return c.instance(ctx, instanceID)
}

// invariantDeploymentControlPlane serves deployment.proxy's lookups.
type invariantDeploymentControlPlane struct{ deployment apivalue.Object }

func (c invariantDeploymentControlPlane) GetDeployment(context.Context, string) (apivalue.Object, error) {
	return c.deployment, nil
}

func (invariantDeploymentControlPlane) GetDeploymentToken(context.Context, string) (apivalue.Object, error) {
	return apivalue.Object{"Token": "invariant-token"}, nil
}

const loginFailureFixtureEnv = "AGR_TEST_LOGIN_CONNECT_FAILURE"

func attachLoginFailureFixture() error {
	module := instancelogin.Module()
	build := module.Build
	module.Build = func(deps command.Deps) (command.Runtime, error) {
		deps.ControlPlane = invariantLoginControlPlane{}
		deps.DataPlane = instancelogin.RuntimeDeps{
			RequireTTY:  func() error { return nil },
			Interactive: func() bool { return true },
			NewSession:  func(string, string) instancelogin.Session { return invariantSession{} },
		}
		return build(deps)
	}
	registry := command.NewRegistry()
	if err := registry.Register(module); err != nil {
		return err
	}
	return cli.AttachCommandRegistry(registry)
}

func runLoginConnectFailure(t *testing.T) string {
	t.Helper()
	code, exit, stdout, stderr := runObservedFailureCapture(t, cliInvocation{
		args: commandArgs("instance.login", "ins-invariant", "-o", "text"),
		env:  append(slices.Clone(fakeCloudCredentials), loginFailureFixtureEnv+"=1"),
	})
	if exit != output.ExitGenericError || stdout != "" ||
		!slices.Contains(strings.Split(stderr, "\n"), "ConnectCode: INTERNAL") {
		t.Fatalf("instance login: exit=%d stdout=%q stderr=%q, want a text failure with ConnectCode: INTERNAL", exit, stdout, stderr)
	}
	return code
}

// invariantLoginControlPlane answers the pre-session instance lookup.
type invariantLoginControlPlane struct{}

func (invariantLoginControlPlane) GetInstance(context.Context, string) (apivalue.Object, error) {
	return apivalue.Object{"InstanceId": "ins-invariant", "Status": "RUNNING", "AuthMode": "NONE"}, nil
}

// invariantSession fails every interactive login session at the data plane.
type invariantSession struct{}

func (invariantSession) Connect(context.Context, string, string) (int, error) {
	return 0, connect.NewError(connect.CodeInternal, errors.New("data-plane session refused"))
}

// invariantDebugControlPlane serves instance.debug, which needs both a single
// tool lookup and the tool-name search.
type invariantDebugControlPlane struct {
	tool           apivalue.Object
	toolNameLookup func() (apivalue.Object, error)
}

func (c invariantDebugControlPlane) GetTool(context.Context, string) (apivalue.Object, error) {
	return c.tool, nil
}

func (c invariantDebugControlPlane) GetInstance(context.Context, string) (apivalue.Object, error) {
	return apivalue.Object{"InstanceId": "ins-invariant", "Status": "RUNNING", "AuthMode": "NONE"}, nil
}

func (invariantDebugControlPlane) DeleteTool(context.Context, string) error     { return nil }
func (invariantDebugControlPlane) DeleteInstance(context.Context, string) error { return nil }

func (c invariantDebugControlPlane) Call(_ context.Context, action string, _ map[string]any) (apivalue.Object, error) {
	if action == "DescribeSandboxToolList" && c.toolNameLookup != nil {
		return c.toolNameLookup()
	}
	return map[string]any{}, nil
}

// invariantDeleteControlPlane fails instance deletion so the summary is partial.
type invariantDeleteControlPlane struct{ deleteErr error }

func (c invariantDeleteControlPlane) DeleteInstance(context.Context, string) error {
	return c.deleteErr
}

// invariantTunnel is a tunnel whose lifecycle step fails as configured.
type invariantTunnel struct {
	startErr error
	probeErr error
}

func (f invariantTunnel) Start() (string, error) {
	if f.startErr != nil {
		return "", f.startErr
	}
	return "127.0.0.1:5037", nil
}

func (f invariantTunnel) Probe() error { return f.probeErr }
func (invariantTunnel) Stop()          {}

// runConnectTunnelFailure produces the code with the real tunnel command's error
// classification, then surfaces it through instance.mobile.connect, the catalog
// command that declares PORT_IN_USE, TUNNEL_AUTH_FAILED and TUNNEL_ERROR.
func runConnectTunnelFailure(t *testing.T, tunnel invariantTunnel) string {
	t.Helper()
	withFakeCloudCredentials(t)

	tunnelRuntime, err := mobiletunnel.Module().Build(command.Deps{DataPlane: mobiletunnel.RuntimeDeps{
		ValidateConfig: func() error { return nil },
		AcquireToken:   func(context.Context, string) (string, error) { return "invariant-token", nil },
		NewTunnel:      func(adbtunnel.TunnelOptions) (mobiletunnel.Tunnel, error) { return tunnel, nil },
		Wait:           func(context.Context) {},
	}})
	if err != nil {
		t.Fatalf("build tunnel module: %v", err)
	}
	_, tunnelErr := tunnelRuntime.Handler.Run(context.Background(), moduleCommandRequest("instance.mobile.tunnel", []string{"ins-invariant"}, nil))
	if tunnelErr == nil {
		t.Fatal("invariant tunnel unexpectedly succeeded")
	}

	connectRuntime, err := mobileconnect.Module().Build(command.Deps{DataPlane: mobileconnect.RuntimeDeps{
		RequireADB:     func() (string, error) { return "invariant-adb", nil },
		ValidateConfig: func() error { return nil },
		NewStore:       func() (mobileconnect.Store, error) { return invariantTunnelStore{}, nil },
		DisconnectADB:  func(string, string) error { return nil },
		StartTunnel: func(context.Context, string, int) (mobileconnect.TunnelReady, error) {
			return mobileconnect.TunnelReady{}, tunnelErr
		},
		ConnectADB: func(string, string, int, io.Writer) error { return nil },
	}})
	if err != nil {
		t.Fatalf("build connect module: %v", err)
	}
	_, connectErr := connectRuntime.Handler.Run(context.Background(), moduleCommandRequest("instance.mobile.connect", []string{"ins-invariant"}, nil))
	if connectErr == nil {
		t.Fatal("connect unexpectedly succeeded")
	}
	classified := cli.ClassifyCLIError(connectErr)
	if classified == nil || classified.Failure == nil {
		t.Fatalf("connect error without a failure code: %v", connectErr)
	}
	return classified.Failure.Code
}

// invariantTunnelStore reports an empty local tunnel registry.
type invariantTunnelStore struct{}

func (invariantTunnelStore) Get(string) (tunnelstore.TunnelEntry, bool, error) {
	return tunnelstore.TunnelEntry{}, false, nil
}
func (invariantTunnelStore) Cleanup(string) error                       { return nil }
func (invariantTunnelStore) Save(string, tunnelstore.TunnelEntry) error { return nil }

// runWaitFailure runs a --wait command whose first poll already observes a
// terminal status, so no polling delay is incurred.
func runWaitFailure(t *testing.T, module command.Module, commandID, status string) string {
	t.Helper()
	withFakeCloudCredentials(t)
	cp := invariantWaitControlPlane{status: status}
	req := moduleCommandRequest(commandID, []string{"ins-invariant"}, map[string]command.FlagValue{
		"wait": boolFlagValue("wait", true),
	})
	// Generated API commands read the positional from ArgValues, not Args.
	req.ArgValues["instance-id"] = "ins-invariant"
	return runModuleFailure(t, module, command.Deps{ControlPlane: cp}, req)
}

// runCodeRunFailure runs instance.code.run's real handler with the given flags
// and a stdin that reports no pending bytes, so it is not mistaken for piped
// code input.
func runCodeRunFailure(t *testing.T, args []string, flags map[string]command.FlagValue) string {
	t.Helper()
	withFakeCloudCredentials(t)
	deps := command.Deps{Stdin: &emptyStdinReader{}}
	return runModuleFailure(t, coderun.Module(), deps, moduleCommandRequest("instance.code.run", args, flags))
}

// emptyStdinReader reports no pending bytes, so commands that sniff stdin for
// piped input treat it as an interactive terminal rather than content.
type emptyStdinReader struct{}

func (*emptyStdinReader) Read([]byte) (int, error) { return 0, io.EOF }
func (*emptyStdinReader) Len() int                 { return 0 }

// invariantWaitControlPlane answers both the mutation call and the instance
// poll with one fixed status.
type invariantWaitControlPlane struct{ status string }

func (c invariantWaitControlPlane) Call(context.Context, string, map[string]any) (apivalue.Object, error) {
	return map[string]any{"InstanceId": "ins-invariant"}, nil
}

func (c invariantWaitControlPlane) GetInstance(context.Context, string) (apivalue.Object, error) {
	return apivalue.Object{"InstanceId": "ins-invariant", "Status": c.status}, nil
}

// declaredFailureTriggers merges the stable table with the preview extension
// hook. A code present in both is a conflict, not an override: the preview
// table exists for codes the stable build cannot cover, so a duplicate means the
// extension was pointed at the wrong code.
func declaredFailureTriggers() (map[string]failureTrigger, []string) {
	out := make(map[string]failureTrigger, len(stableFailureTriggers)+len(previewFailureTriggers))
	for code, trigger := range stableFailureTriggers {
		out[code] = trigger
	}
	var conflicts []string
	for code, trigger := range previewFailureTriggers {
		if _, exists := out[code]; exists {
			conflicts = append(conflicts, code)
			continue
		}
		out[code] = trigger
	}
	slices.Sort(conflicts)
	return out, conflicts
}

// ── in-process module triggers ────────────────────────────────────────────

// runModuleFailure builds a real command module with injected dependencies and
// returns the Failure.Code the handler produces. Errors are classified with the
// same helper cli.Wrap uses, so the observed code matches production.
func runModuleFailure(t *testing.T, module command.Module, deps command.Deps, req command.Request) string {
	t.Helper()
	if deps.IO == nil {
		deps.IO = &iostreams.IOStreams{In: strings.NewReader(""), Out: io.Discard, ErrOut: io.Discard}
	}
	if deps.Stdin == nil {
		deps.Stdin = deps.IO.In
	}
	runtime, err := module.Build(deps)
	if err != nil {
		t.Fatalf("%s: build module: %v", module.Descriptor.Spec.ID, err)
	}
	if runtime.Handler == nil {
		t.Fatalf("%s: module has no handler", module.Descriptor.Spec.ID)
	}
	result, err := runtime.Handler.Run(context.Background(), req)
	if err != nil {
		classified := cli.ClassifyCLIError(err)
		if classified == nil || classified.Failure == nil {
			t.Fatalf("%s: error without a failure code: %v", module.Descriptor.Spec.ID, err)
		}
		return classified.Failure.Code
	}
	if result == nil || result.Failure == nil {
		t.Fatalf("%s: handler reported no failure", module.Descriptor.Spec.ID)
	}
	return result.Failure.Code
}

func moduleCommandRequest(commandID string, args []string, flags map[string]command.FlagValue) command.Request {
	request := command.Request{
		CommandID:    commandID,
		Path:         strings.Split(commandID, "."),
		Args:         args,
		ArgValues:    map[string]string{},
		Flags:        flags,
		ChangedFlags: map[string]bool{},
		DashPos:      -1,
	}
	for name, flag := range flags {
		if flag.Changed {
			request.ChangedFlags[name] = true
		}
	}
	return request
}

func stringFlagValue(name, value string) command.FlagValue {
	return command.FlagValue{Name: name, Type: command.FlagString, String: value, Changed: true}
}

func boolFlagValue(name string, value bool) command.FlagValue {
	return command.FlagValue{Name: name, Type: command.FlagBool, Bool: value, Changed: true}
}

// withFakeCloudCredentials lets an in-process module reach code that validates
// credentials without contacting any control plane. The cleanup restores the
// original values *and* their provenance, so a later test that reads
// config.GetSource("secret_id") does not see a leftover "flag" source.
func withFakeCloudCredentials(t *testing.T) {
	t.Helper()
	cfg := config.Get()
	previousID, previousKey := cfg.Auth.SecretID, cfg.Auth.SecretKey
	previousIDSource, previousKeySource := config.GetSource("secret_id"), config.GetSource("secret_key")
	config.SetSecretID("invariant-secret-id")
	config.SetSecretKey("invariant-secret-key")
	t.Cleanup(func() {
		cfg.Auth.SecretID, cfg.Auth.SecretKey = previousID, previousKey
		config.SetSource("secret_id", previousIDSource)
		config.SetSource("secret_key", previousKeySource)
	})
}
