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
				if !strings.Contains(meaning, "exit 4") || !strings.Contains(meaning, "auth") ||
					!strings.Contains(meaning, "exit 1") || !strings.Contains(meaning, "network") {
					t.Errorf("Meaning = %q, want explicit auth/exit 4 and network/exit 1 guidance", explained.Meaning)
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
