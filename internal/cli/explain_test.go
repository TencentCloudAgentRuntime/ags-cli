package cli_test

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

// The error output points users at `agr explain <Code>`, so explain must agree
// with the classifier rather than describe a client error as a server one.
func TestExplainCloudNetworkErrorMatchesClassification(t *testing.T) {
	const code = "ClientError.NetworkError"
	classified := client.ClassifyError(sdkerrors.NewTencentCloudSDKError(code, "Fail to get response", ""))
	explained := readExplainData(t, code)
	if explained.Kind != classified.Failure.Kind || explained.ExitCode != classified.ExitCode || explained.Retryable != classified.Failure.Retryable {
		t.Fatalf("explain=%#v classified=%#v exit=%d", explained, classified.Failure, classified.ExitCode)
	}
	if strings.Contains(explained.Meaning, "server-side") {
		t.Fatalf("client network error explained as server error: %s", explained.Meaning)
	}
}

func TestExplainInvalidJQExpression(t *testing.T) {
	got := readExplainData(t, "INVALID_JQ_EXPRESSION")
	if got.Kind != output.KindUsage || got.ExitCode != output.ExitUsage {
		t.Errorf("got kind %q, exit %d, want usage, exit 2", got.Kind, got.ExitCode)
	}
	if !strings.Contains(got.Meaning, "parse or compile before command execution") ||
		!strings.Contains(got.Meaning, "evaluating or encoding the JSON envelope after execution") {
		t.Errorf("missing --jq failure phases in %q", got.Meaning)
	}
	if len(got.Fix) != 2 || !strings.Contains(got.Fix[0], "syntax or compile errors") ||
		!strings.Contains(got.Fix[1], "evaluation or encoding errors") ||
		!strings.Contains(got.Fix[1], "verify its effects before retrying") {
		t.Errorf("unexpected --jq retry guidance: %q", got.Fix)
	}
}

func TestExplainCompatibilityCodes(t *testing.T) {
	if got := readExplainData(t, "TOOL_NOT_FOUND"); slices.Contains(got.AffectedCommands, "instance.create") {
		t.Errorf("TOOL_NOT_FOUND lists instance.create: %v", got.AffectedCommands)
	}
	if got := readExplainData(t, "INVALID_TOOL"); got.Kind != output.KindUsage || got.ExitCode != output.ExitUsage || len(got.AffectedCommands) != 0 {
		t.Errorf("INVALID_TOOL explanation = %+v", got)
	}
	if got := readExplainData(t, "DATA_PLANE_INTERNAL"); got.Kind != output.KindGenericError || !slices.Contains(got.AffectedCommands, "instance.login") || len(got.Related) == 0 {
		t.Errorf("legacy DATA_PLANE_INTERNAL explanation = %+v", got)
	}
	for _, code := range []string{"AUTH_FAILED", "4", "AuthFailure.SignatureFailure", "UnauthorizedOperation"} {
		if got := readExplainData(t, code); got.Kind != output.KindAuthOrPermission || got.ExitCode != output.ExitAuthOrPermission || !slices.Contains(got.AffectedCommands, "instance.list") {
			t.Errorf("%s explanation = %+v", code, got)
		}
	}
}

func TestExplainWaitReasons(t *testing.T) {
	for _, code := range []string{"WAIT_FAILED", "WAIT_PREEMPTED"} {
		got := readExplainData(t, code)
		if !strings.Contains(got.Meaning, "StopReason") || !strings.Contains(got.Meaning, "StatusReason") {
			t.Errorf("%s missing instance or tool reason in %q", code, got.Meaning)
		}
	}
}

// TestExplainRegisteredCodesMetadata pins the classification, retry hint and
// guidance of the codes whose meaning a user relies on.
func TestExplainRegisteredCodesMetadata(t *testing.T) {
	testchannel.Isolated(t, testExplainRegisteredCodesMetadata)
}

func testExplainRegisteredCodesMetadata(t *testing.T) {
	type commandReference struct {
		path        string
		flags       []string
		previewOnly bool
	}
	registry, err := commands.Registry()
	if err != nil {
		t.Fatal(err)
	}
	root, err := cmdtree.Build(registry, command.Deps{}, cmdtree.Options{})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		code      string
		kind      string
		exit      int
		retryable bool
		// fixContains is a substring that must appear in one Fix entry.
		fixContains   string
		meaning       string
		fix           []string
		references    []commandReference
		checkAffected bool
	}{
		{
			// HTTP 401/403 downgrade to kind=auth; every other readiness failure is
			// kind=network with the default exit code.
			code: "WEB_READY_FAILED", kind: output.KindNetwork, exit: output.ExitNetwork,
			fixContains: "--no-open",
		},
		{
			// A failing configuration check classifies the envelope as usage.
			code: "DOCTOR_CHECKS_FAILED", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "doctor",
		},
		{
			code: "MISSING_REQUIRED_FLAG", kind: output.KindUsage, exit: output.ExitUsage,
			meaning:     "A required flag or request field was omitted, or the command rejected an empty value.",
			fixContains: "Provide a non-empty value for the required flag",
		},
		{
			code: "MISSING_CLOUD_CREDENTIALS", kind: output.KindAuthOrPermission, exit: output.ExitAuthOrPermission,
			fixContains: "agr init",
		},
		{
			// A deadline may have interrupted a live mutation, so the guidance
			// must ask the user to check the outcome before retrying.
			code: "TIMEOUT", kind: output.KindTimeout, exit: output.ExitTimeout, retryable: true,
			fixContains: "outcome",
		},
		{
			code: "WAIT_TIMEOUT", kind: output.KindTimeout, exit: output.ExitTimeout, retryable: false,
			fixContains: "--wait",
			meaning:     "Polling a resource did not reach the awaited state before the wait budget expired. For mutating commands with --wait, Failure.Retryable is false; when returned, Data and Meta.Effects preserve the confirmed resource, and Failure.Details carries ResourceType, ResourceId, Operation, LastStatus, Attempts and Elapsed (plus command-specific identifiers such as HarnessId when present). For read-only get --wait commands, Failure.Retryable is true.",
			fix: []string{
				"Check the resource with its get or list command, for example agr instance get <instance-id> --wait or agr instance list, using Data, Meta.Effects, or Failure.Details.ResourceId.",
				"Do not re-submit a create or mutation command until you confirm the remote resource state.",
			},
			references: []commandReference{
				{path: "instance get", flags: []string{"wait"}},
				{path: "instance list"},
			},
		},
		{
			code: "BROWSER_OPEN_FAILED", kind: output.KindGenericError, exit: output.ExitGenericError,
			fixContains: "--no-open",
		},
		{
			code: "DATA_PLANE_SESSION_ERROR", kind: output.KindGenericError, exit: output.ExitGenericError,
			fixContains:   "instance get",
			meaning:       "The instance login data-plane PTY session failed. When an uppercase Connect code is available, stderr prints it on a ConnectCode: line.",
			references:    []commandReference{{path: "instance login"}},
			checkAffected: true,
		},
		{
			code: "REMOTE_CODE_FAILED", kind: output.KindRemoteExecFailed, exit: output.ExitRemoteExecFailed,
			meaning:       "instance code run exits 255 when the sandbox reports a remote exception. The exception is available in Data.Error in JSON output.",
			fixContains:   "Data.Error",
			references:    []commandReference{{path: "instance code run"}},
			checkAffected: true,
		},
		{
			code: "REMOTE_COMMAND_FAILED", kind: output.KindRemoteExecFailed, exit: output.ExitRemoteExecFailed,
			meaning:       "The process exit code depends on the command. instance exec and instance mobile adb preserve the remote or ADB process exit code. ExitCode 255 is the remote_execution_failed fallback when no process exit code is forwarded.",
			fixContains:   "actual process exit code from the shell or Data.ExitCode",
			references:    []commandReference{{path: "instance exec"}, {path: "instance mobile adb"}},
			checkAffected: true,
		},
		{
			code: "255", kind: output.KindRemoteExecFailed, exit: output.ExitRemoteExecFailed,
			fixContains:   "Data.ExitCode",
			references:    []commandReference{{path: "instance code run"}, {path: "instance exec"}, {path: "instance mobile adb"}},
			checkAffected: true,
		},
		{
			code: "INVALID_POSITIONAL_ARG", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "integer",
		},
		{
			code: "INVALID_REQUEST_INPUT", kind: output.KindUsage, exit: output.ExitUsage,
			meaning:     "A request flag value is invalid, the request input could not be read, or the input has an unexpected shape.",
			fixContains: "valid flag values",
		},
		{
			code: "TOOL_NOT_FOUND", kind: output.KindNotFound, exit: output.ExitGenericError,
			fixContains: "tool list",
		},
		{
			code: "UNSUPPORTED_OUTPUT", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "-o text",
		},
		{
			code: "DEBUG_ROLE_ARN_REQUIRED", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "--role-arn",
			meaning:     "The selected source tool has no RoleArn, which image storage mounts require.",
			fix: []string{
				"Select a source tool that already has RoleArn configured.",
				"To create a source tool, pass --role-arn <arn> to agr tool create along with the required tool settings.",
			},
			references: []commandReference{{path: "tool create", flags: []string{"role-arn"}}},
		},
		{
			code: "DEFAULT_MODEL_NOT_SELECTED", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "--model",
			meaning:     "The supplied --default-model names a model outside the selection made with --model.",
			fix:         []string{"Add the model with --model, or set --default-model to one of the selected --model values."},
			references:  []commandReference{{path: "harness create", flags: []string{"model", "default-model"}, previewOnly: true}},
		},
		{
			code: "NETWORK_CONFLICT", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "--initialize-configuration",
			meaning:     "A VPC shortcut flag disagrees with the matching VpcConfig field inside --initialize-configuration.",
			fix:         []string{"Set the subnet and security group in one place. Use --subnet-id and --security-group-id, or set VpcConfig inside --initialize-configuration."},
			references:  []commandReference{{path: "harness create", flags: []string{"subnet-id", "security-group-id", "initialize-configuration"}, previewOnly: true}},
		},
		{
			code: "INVALID_TAG", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "--tags env=prod",
			fix: []string{
				"Use --tags key=value for each tag, for example --tags env=prod.",
				"For commands with a --tag filter, use --tag key=value, for example --tag env=prod.",
			},
			references: []commandReference{
				{path: "identity create", flags: []string{"tags"}},
				{path: "identity update", flags: []string{"tags"}},
				{path: "credential provider create", flags: []string{"tags"}},
				{path: "credential provider update", flags: []string{"tags"}},
				{path: "harness create", flags: []string{"tags"}, previewOnly: true},
				{path: "harness update", flags: []string{"tags"}, previewOnly: true},
				{path: "harness list", flags: []string{"tag"}, previewOnly: true},
				{path: "model-provider create", flags: []string{"tags"}, previewOnly: true},
				{path: "model-provider update", flags: []string{"tags"}, previewOnly: true},
				{path: "model-provider list", flags: []string{"tag"}, previewOnly: true},
			},
			checkAffected: true,
		},
		{
			code: "MISSING_MODEL", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "--model <provider-id>:<model-id>",
			meaning:     "The Harness needs at least one model reference.",
			fix:         []string{"Pass at least one --model <provider-id>:<model-id> to agr harness create or agr harness update."},
			references: []commandReference{
				{path: "harness create", flags: []string{"model"}, previewOnly: true},
				{path: "harness update", flags: []string{"model"}, previewOnly: true},
			},
			checkAffected: true,
		},
		{
			code: "ACP_HTTP_ERROR", kind: output.KindNetwork, exit: output.ExitNetwork, retryable: true,
			fixContains: "Failure.Details.HTTPStatus",
			meaning:     "The ACP data-plane endpoint returned a non-2xx HTTP response, such as HTTP 400, 404, or 500.",
			fix: []string{
				"Inspect Failure.Details.HTTPStatus and, when present, Failure.Details.PlatformCode to identify the cause before retrying.",
				"Check the endpoint with agr harness endpoint <id> --check.",
			},
			references: []commandReference{
				{path: "harness acp", previewOnly: true},
				{path: "harness endpoint", flags: []string{"check"}, previewOnly: true},
				{path: "harness prompt", previewOnly: true},
			},
			checkAffected: true,
		},
	}

	for _, code := range []string{"ACP_UNAVAILABLE", "ACP_UNREACHABLE"} {
		t.Run(code, func(t *testing.T) {
			explained := readExplainData(t, code)
			if explained.Kind != output.KindNetwork || explained.ExitCode != output.ExitNetwork || !explained.Retryable ||
				!strings.Contains(explained.Meaning, "platform-returned PlatformCode and PlatformRequestId") ||
				strings.Contains(explained.Meaning, "allowlist") {
				t.Errorf("%s explanation = %+v", code, explained)
			}
		})
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			explained := readExplainData(t, tt.code)
			if explained.Kind != tt.kind {
				t.Errorf("Kind = %q, want %q", explained.Kind, tt.kind)
			}
			if explained.ExitCode != tt.exit {
				t.Errorf("ExitCode = %d, want %d", explained.ExitCode, tt.exit)
			}
			if explained.Retryable != tt.retryable {
				t.Errorf("Retryable = %t, want %t", explained.Retryable, tt.retryable)
			}
			if tt.meaning != "" && explained.Meaning != tt.meaning {
				t.Errorf("Meaning = %q, want %q", explained.Meaning, tt.meaning)
			}
			if tt.fix != nil && !slices.Equal(explained.Fix, tt.fix) {
				t.Errorf("Fix = %q, want %q", explained.Fix, tt.fix)
			}
			var wantAffected []string
			for _, ref := range tt.references {
				if ref.previewOnly && apimeta.ActiveChannel() != apimeta.Preview {
					continue
				}
				cmd, remaining, err := root.Find(strings.Fields(ref.path))
				if err != nil || len(remaining) != 0 || cmd.CommandPath() != root.Name()+" "+ref.path {
					t.Fatalf("Fix refers to missing command agr %s", ref.path)
				}
				for _, flag := range ref.flags {
					if cmd.Flags().Lookup(flag) == nil {
						t.Errorf("Fix refers to missing flag agr %s --%s", ref.path, flag)
					}
				}
				wantAffected = append(wantAffected, strings.ReplaceAll(ref.path, " ", "."))
			}
			if tt.checkAffected {
				slices.Sort(wantAffected)
				if !slices.Equal(explained.AffectedCommands, wantAffected) {
					t.Errorf("AffectedCommands = %v, want %v", explained.AffectedCommands, wantAffected)
				}
			}
			if tt.code == "DOCTOR_CHECKS_FAILED" {
				meaning := strings.ToLower(explained.Meaning)
				for _, detail := range []string{"first failing check", "default is kind=usage (exit 2)", "kind=auth (exit 4)", "kind=network (exit 1, retryable)"} {
					if !strings.Contains(meaning, detail) {
						t.Errorf("Meaning = %q, want %q", explained.Meaning, detail)
					}
				}
			}
			if tt.code == "BROWSER_OPEN_FAILED" {
				combined := strings.ToLower(explained.Meaning + " " + strings.Join(explained.Fix, " "))
				if strings.Contains(combined, "url is still available") || strings.Contains(combined, "printed no url") {
					t.Errorf("BROWSER_OPEN_FAILED must not claim whether a URL was printed")
				}
				if !strings.Contains(combined, "--no-open") || !strings.Contains(combined, "--show-token") {
					t.Errorf("BROWSER_OPEN_FAILED fix must mention --no-open --show-token")
				}
			}
			if tt.code == "DATA_PLANE_SESSION_ERROR" {
				combined := strings.ToLower(explained.Meaning + " " + strings.Join(explained.Fix, " "))
				if strings.Contains(combined, "harness") || strings.Contains(combined, "acp") {
					t.Errorf("DATA_PLANE_SESSION_ERROR must guide sandbox instance login users, not Harness/ACP")
				}
				if !strings.Contains(combined, "instance get") || !strings.Contains(combined, "instance login") {
					t.Errorf("DATA_PLANE_SESSION_ERROR fix must mention instance get and instance login")
				}
			}
			if !slices.ContainsFunc(explained.Fix, func(fix string) bool {
				return strings.Contains(strings.ToLower(fix), strings.ToLower(tt.fixContains))
			}) {
				t.Errorf("Fix = %v, want an entry mentioning %q", explained.Fix, tt.fixContains)
			}
		})
	}
}

func TestExplainRemoteCommandTextShowsVariableExit(t *testing.T) {
	result := runSchemaCLI(t, "explain", "REMOTE_COMMAND_FAILED")
	if result.exitCode != 0 || len(result.stderr) != 0 ||
		!strings.Contains(string(result.stdout), "exit: varies (255 default)") ||
		!strings.Contains(string(result.stdout), "preserve the remote or ADB process exit code") {
		t.Fatalf("agr explain REMOTE_COMMAND_FAILED: exit=%d stdout=%q stderr=%q", result.exitCode, result.stdout, result.stderr)
	}
}

func TestExplainInvalidPaginationPageLimit(t *testing.T) {
	const pageLimit = "Failure.Details.MaxPages"
	got := readExplainData(t, "INVALID_PAGINATION")
	if got.Kind != output.KindUsage || got.ExitCode != output.ExitUsage ||
		!strings.Contains(got.Meaning, "pagination flags are invalid") ||
		!strings.Contains(got.Meaning, "--all") || !strings.Contains(got.Meaning, pageLimit) {
		t.Fatalf("unexpected INVALID_PAGINATION explanation: %+v", got)
	}
	if !slices.ContainsFunc(got.Fix, func(fix string) bool {
		return strings.Contains(fix, "--all") && strings.Contains(fix, pageLimit) &&
			strings.Contains(fix, "narrow the query with filters") &&
			strings.Contains(fix, "--offset and --limit")
	}) {
		t.Errorf("Fix = %v, want filtering and manual pagination guidance for --all", got.Fix)
	}
}

func TestExplainExitCodeVaries(t *testing.T) {
	for _, tc := range []struct {
		code   string
		exit   int
		varies bool
		text   string
	}{
		{code: "REMOTE_COMMAND_FAILED", exit: 255, varies: true, text: "255 default"},
		{code: "COMMAND_FAILED", exit: 1, varies: true, text: "1 default"},
		{code: "MISSING_CLOUD_CREDENTIALS", exit: 4, varies: true, text: "4 default"},
		{code: "DOCTOR_CHECKS_FAILED", exit: 2, varies: true, text: "2 default"},
		{code: "WEB_READY_FAILED", exit: 1, varies: true, text: "1 default"},
		{code: "AUTH_FAILED", exit: 4, text: "4"},
		{code: "REMOTE_CODE_FAILED", exit: 255, text: "255"},
		{code: "REMOTE_EXECUTION_FAILED", exit: 255, text: "255"},
		{code: "255", exit: 255, text: "255"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			result := explainResult(t, tc.code)
			data := result.Data.(cli.ExplainData)
			raw, err := json.Marshal(data)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			_, present := fields["ExitCodeVaries"]
			if data.ExitCode != tc.exit || data.ExitCodeVaries != tc.varies || present != tc.varies {
				t.Errorf("agr explain %s JSON = %s, want ExitCode=%d and ExitCodeVaries present and true only when %t", tc.code, raw, tc.exit, tc.varies)
			}

			var text strings.Builder
			result.RenderText(&text)
			want := "exit: " + tc.text + ","
			if tc.varies {
				want = "exit: varies (" + tc.text + "),"
			}
			if !strings.Contains(text.String(), want) {
				t.Errorf("agr explain %s: got %q, want %q", tc.code, text.String(), want)
			}
		})
	}
}

func TestExplainCommandFailedAffectedCommandsMatchSchema(t *testing.T) {
	const code = "COMMAND_FAILED"
	var want []string
	for name, schema := range schemaCatalog(t) {
		if schema.declares(code) {
			want = append(want, name)
		}
	}
	slices.Sort(want)
	got := readExplainData(t, code).AffectedCommands
	if got == nil || !slices.Equal(got, want) {
		t.Fatalf("AffectedCommands = %#v, want a JSON array with schema commands %v", got, want)
	}
	if len(want) == 0 {
		result := runSchemaCLI(t, "explain", code)
		if result.exitCode != 0 || len(result.stderr) != 0 || !strings.Contains(string(result.stdout), "Affected commands:\n  (none)\n") {
			t.Fatalf("agr explain %s: exit=%d stdout=%q stderr=%q", code, result.exitCode, result.stdout, result.stderr)
		}
	}
}

// Attach only in the process running the structural sweeps. Other test
// helpers build their own isolated command trees.
var attachExplainRegistry = sync.OnceValue(func() error {
	registry, err := commands.Registry()
	if err != nil {
		return err
	}
	return cli.AttachCommandRegistry(registry)
})

func explainResult(t *testing.T, code string) *cli.CmdResult {
	t.Helper()
	if err := attachExplainRegistry(); err != nil {
		t.Fatal(err)
	}
	return cli.ExplainResultForTest(code)
}

func readExplainData(t *testing.T, code string) cli.ExplainData {
	t.Helper()
	data := explainResult(t, code).Data.(cli.ExplainData)
	if data.Code != code || data.Meaning == "" || strings.Contains(data.Meaning, "not registered") {
		t.Fatalf("agr explain %s returned no registered explanation: %+v", code, data)
	}
	return data
}

func TestExplainCacheFollowsDescriptorReplacement(t *testing.T) {
	before := readExplainData(t, "TOOL_NOT_FOUND").AffectedCommands
	desc := command.Def{Spec: command.Spec{ID: "tool.get", Path: []string{"tool", "get"}, Failures: []string{"INVALID_TOOL"}}}
	t.Run("replacement", func(t *testing.T) {
		t.Cleanup(cli.RegisterRegistrySchemaDefsForTest([]command.Def{desc}))
		if got := readExplainData(t, "INVALID_TOOL").AffectedCommands; !slices.Equal(got, []string{"tool.get"}) {
			t.Fatalf("replacement index = %v", got)
		}
	})
	if got := readExplainData(t, "INVALID_TOOL").AffectedCommands; len(got) != 0 {
		t.Fatalf("stale replacement index = %v", got)
	}
	if got := readExplainData(t, "TOOL_NOT_FOUND").AffectedCommands; len(before) == 0 || !slices.Equal(got, before) {
		t.Fatalf("restored index = %v, want %v", got, before)
	}
}

func TestExplainCloudCodesCLI(t *testing.T) {
	for _, tc := range []struct {
		input, code, kind, fix string
		retryable              bool
	}{
		{"missing_cloud_credentials", "MISSING_CLOUD_CREDENTIALS", "auth", "agr init", false},
		{"FailedOperation.ContainerStart", "FailedOperation.ContainerStart", "error", "startup command", false},
		{"failedoperation.containerstart", "FailedOperation.ContainerStart", "error", "startup command", false},
		{"AUTHFAILURE.CLSPUSHLOG", "AuthFailure.CLSPushLog", "auth", "CLS write", false},
		{"FailedOperation.Timeout", "FailedOperation.Timeout", "timeout", "resource state", false},
		{"FailedOperation.ImagePrepare", "FailedOperation.ImagePrepare", "error", "registry", false},
		{"limitexceeded.cpu", "LimitExceeded.CPU", "conflict", "DescribeQuotaOverview", false},
		{"LimitExceeded.Memory", "LimitExceeded.Memory", "conflict", "idle instances", false},
		{"LimitExceeded.NewCapacity", "LimitExceeded.NewCapacity", "conflict", "DescribeQuotaOverview", false},
		{"resourceinsufficient.subnetip", "ResourceInsufficient.SubnetIP", "conflict", "expand the subnet", false},
		{"ResourceInsufficient.SubnetIP.NewPool", "ResourceInsufficient.SubnetIP.NewPool", "conflict", "expand the subnet", false},
		{"ReQuEsTLimitExceeded.NewRate", "ReQuEsTLimitExceeded.NewRate", "rate_limit", "backoff", true},
		{"ResourceNotFound.Other", "ResourceNotFound.Other", "not_found", "resource ID", false},
		{"RequestLimitExceededOther", "RequestLimitExceededOther", "error", "RequestId", false},
		{"ClientError.NetworkError", "ClientError.NetworkError", "network", "agr doctor", false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			result := runSchemaCLI(t, "explain", tc.input, "-o", "json")
			var env struct{ Data cli.ExplainData }
			if result.exitCode != 0 || len(result.stderr) != 0 || json.Unmarshal(result.stdout, &env) != nil {
				t.Fatalf("exit=%d stdout=%q stderr=%q", result.exitCode, result.stdout, result.stderr)
			}
			d := env.Data
			if d.Code != tc.code || d.Kind != tc.kind || d.ExitCode != output.ExitCodeForKind(tc.kind) || d.Retryable != tc.retryable ||
				d.Meaning == "" || !strings.Contains(strings.Join(d.Fix, " "), tc.fix) || len(d.Related) == 0 {
				t.Fatalf("unexpected explanation: %+v", d)
			}
			if tc.fix != "agr init" && tc.fix != "agr doctor" && strings.Contains(string(result.stdout), "agr doctor") {
				t.Fatalf("cloud error referred to doctor: %s", result.stdout)
			}
		})
	}
}
