package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

// The error output points users at `agr explain <Code>`, so explain must agree
// with the classifier rather than describe a client error as a server one.
func TestExplainCloudNetworkErrorMatchesClassification(t *testing.T) {
	const code = "ClientError.NetworkError"
	classified := client.ClassifyError(sdkerrors.NewTencentCloudSDKError(code, "Fail to get response", ""))
	explained, ok := explainCodeData(strings.ToUpper(code))
	if !ok || explained.Kind != classified.Failure.Kind || explained.ExitCode != classified.ExitCode || explained.Retryable != classified.Failure.Retryable {
		t.Fatalf("explain=%#v classified=%#v exit=%d", explained, classified.Failure, classified.ExitCode)
	}
	if strings.Contains(explained.Meaning, "server-side") {
		t.Fatalf("client network error explained as server error: %s", explained.Meaning)
	}
}

// TestExplainRegisteredCodesMetadata pins the classification, retry hint and
// guidance of the codes whose meaning a user relies on. AffectedCommands is
// asserted separately through the assembled CLI, because the in-process catalog
// only holds built-in commands.
func TestExplainRegisteredCodesMetadata(t *testing.T) {
	tests := []struct {
		code      string
		kind      string
		exit      int
		retryable bool
		// fixContains is a substring that must appear in one Fix entry.
		fixContains string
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
			code: "WAIT_TIMEOUT", kind: output.KindTimeout, exit: output.ExitTimeout, retryable: true,
			fixContains: "--wait",
		},
		{
			code: "BROWSER_OPEN_FAILED", kind: output.KindGenericError, exit: output.ExitGenericError,
			fixContains: "--no-open",
		},
		{
			code: "DATA_PLANE_SESSION_ERROR", kind: output.KindGenericError, exit: output.ExitGenericError,
			fixContains: "instance get",
		},
		{
			code: "INVALID_POSITIONAL_ARG", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "integer",
		},
		{
			code: "TOOL_NOT_FOUND", kind: output.KindNotFound, exit: output.ExitGenericError,
			fixContains: "tool list",
		},
		{
			code: "UNSUPPORTED_OUTPUT", kind: output.KindUsage, exit: output.ExitUsage,
			fixContains: "-o text",
		},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			explained, ok := explainCodeData(tt.code)
			if !ok {
				t.Fatalf("%s is not registered", tt.code)
			}
			if explained.Kind != tt.kind {
				t.Errorf("Kind = %q, want %q", explained.Kind, tt.kind)
			}
			if explained.ExitCode != tt.exit {
				t.Errorf("ExitCode = %d, want %d", explained.ExitCode, tt.exit)
			}
			if explained.Retryable != tt.retryable {
				t.Errorf("Retryable = %t, want %t", explained.Retryable, tt.retryable)
			}
			if explained.Meaning == "" || strings.Contains(explained.Meaning, "not registered") {
				t.Errorf("Meaning = %q, want a registered explanation", explained.Meaning)
			}
			if tt.code == "DOCTOR_CHECKS_FAILED" {
				meaning := strings.ToLower(explained.Meaning)
				authExit := strings.Index(meaning, "kind=auth (exit 4")
				netExit := strings.Index(meaning, "kind=network (exit 1")
				if authExit < 0 || netExit < 0 || authExit > netExit {
					t.Errorf("Meaning = %q, want auth paired with exit 4 before network paired with exit 1", explained.Meaning)
				}
			}
			if tt.code == "WAIT_TIMEOUT" {
				combined := strings.ToLower(explained.Meaning + " " + strings.Join(explained.Fix, " "))
				if !strings.Contains(combined, "re-submitting") && !strings.Contains(combined, "re-submit") {
					t.Errorf("WAIT_TIMEOUT guidance must steer to waiting on an existing resource, not rerunning create")
				}
				if strings.Contains(combined, "rerun") && strings.Contains(combined, "create") {
					t.Errorf("WAIT_TIMEOUT must not advise rerunning a create command")
				}
				if strings.Contains(combined, "get <id> --wait") {
					t.Errorf("WAIT_TIMEOUT must not unconditionally recommend get <id> --wait")
				}
			}
			if tt.code == "DEBUG_ROLE_ARN_REQUIRED" {
				combined := strings.ToLower(explained.Meaning + " " + strings.Join(explained.Fix, " "))
				if strings.Contains(combined, "instance debug --role-arn") || strings.Contains(combined, "debug --role-arn") {
					t.Errorf("DEBUG_ROLE_ARN_REQUIRED must not suggest instance debug --role-arn")
				}
				if !strings.Contains(combined, "tool create") || !strings.Contains(combined, "tool update") {
					t.Errorf("DEBUG_ROLE_ARN_REQUIRED fix must mention configuring RoleArn on the source tool")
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
