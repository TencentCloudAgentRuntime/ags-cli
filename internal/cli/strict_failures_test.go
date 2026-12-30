package cli

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestMain(m *testing.M) {
	EnableStrictFailureCodeCheck()
	m.Run()
}

func TestStrictFailureRejectsUndeclaredCode(t *testing.T) {
	for _, tc := range []struct{ code, reason string }{
		{"PORT_IN_USE", "undeclared"},
		{"UNIMPLEMENTED_COMMAND", "undeclared"},
		{"COMMAND_FAILED", "undeclared"},
		{"JQ_REQUIRES_JSON", "undeclared"},
		{"SKELETON_UNSUPPORTED", "undeclared"},
		{"CONFIG_INIT_FAILED", "undeclared"},
		{"FAKE_UNDECLARED_CODE", "unregistered"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			defer func() {
				got := fmt.Sprint(recover())
				if !strings.Contains(got, "config.path emitted "+tc.reason) || !strings.Contains(got, tc.code) {
					t.Fatalf("unexpected strict check result: %s", got)
				}
			}()
			env := output.NewFailedEnvelope("config.path", &output.Failure{Code: tc.code}, "cloud", 0)
			_ = output.RenderEnvelope(io.Discard, env, ".Data")
		})
	}
}

func TestStrictFailureRejectsUndeclaredCodeBeforeJQCompile(t *testing.T) {
	for _, expr := range []string{"invalid[", "unknown_filter"} {
		t.Run(expr, func(t *testing.T) {
			defer func() {
				if got := recover(); got != "config.path emitted undeclared failure PORT_IN_USE" {
					t.Fatalf("unexpected strict check result: %v", got)
				}
			}()
			env := output.NewFailedEnvelope("config.path", &output.Failure{Code: "PORT_IN_USE"}, "cloud", 0)
			_ = output.RenderEnvelopeWithProtection(io.Discard, env, expr, false)
		})
	}
}

func TestStrictFailureAllowsOriginalSDKCodeOnly(t *testing.T) {
	for _, code := range []string{"AuthFailure.SignatureFailure", "ResourceNotFound", "SOME_CLOUD_CODE"} {
		classified := client.ClassifyError(sdkerrors.NewTencentCloudSDKError(code, "denied", ""))
		output.CheckFailure("config.path", classified.Failure)
	}
	classified := client.ClassifyError(sdkerrors.NewTencentCloudSDKError("DuplicatedClientToken", "conflict", ""))
	defer func() {
		if got := fmt.Sprint(recover()); !strings.Contains(got, "undeclared failure CLIENT_TOKEN_CONFLICT") {
			t.Fatalf("translated SDK code escaped strict mode: %s", got)
		}
	}()
	output.CheckFailure("config.path", classified.Failure)
}

func TestStrictFailureRejectsMismatchedSDKCode(t *testing.T) {
	failure := &output.Failure{Code: "UNREGISTERED_CHILD_FAILURE"}
	failure.RecordSDKCode("AuthFailure.SignatureFailure")
	if failure.SDKCode() != "" {
		t.Fatalf("accepted mismatched SDK code %q", failure.SDKCode())
	}
	defer func() {
		if got := fmt.Sprint(recover()); !strings.Contains(got, `unregistered failure "UNREGISTERED_CHILD_FAILURE"`) {
			t.Fatalf("mismatched child failure escaped strict mode: %s", got)
		}
	}()
	output.CheckFailure("instance.mobile.connect", failure)
}

func TestStrictFailureRequiresPreviewProvenance(t *testing.T) {
	old := previewEnvErr
	t.Cleanup(func() { SetPreviewError(old) })
	_, err := ResolveChannel(func(string) string { return "invalid" })
	SetPreviewError(err)
	genuine := ClassifyCLIError(err).Failure
	output.CheckFailure("instance.list", genuine)
	for id, failure := range map[string]*output.Failure{
		"instance.list": output.NewFailure(failure.InvalidConfig, "forged", ""),
		"explain":       genuine,
		"config.show":   genuine,
		"config.set":    genuine,
	} {
		t.Run(id, func(t *testing.T) {
			defer func() {
				if got := fmt.Sprint(recover()); !strings.Contains(got, "undeclared failure INVALID_CONFIG") {
					t.Fatalf("unexpected strict check result: %s", got)
				}
			}()
			output.CheckFailure(id, failure)
		})
	}
}

func TestStrictFailureRequiresJQPreflightProvenance(t *testing.T) {
	flag := rootCmd.PersistentFlags().Lookup("output")
	oldExpr, oldOutput, oldChanged := jqExpr, outputFmt, flag.Changed
	oldErr := jqPreflightErr
	t.Cleanup(func() {
		jqExpr, outputFmt, flag.Changed = oldExpr, oldOutput, oldChanged
		jqPreflightErr = oldErr
	})
	jqExpr, outputFmt, flag.Changed = "invalid[", "json", true
	err := persistentPreRun(rootCmd, nil)
	if err == nil || err != jqPreflightErr {
		t.Fatalf("expected a recorded jq preflight error, got %v", err)
	}
	genuine := ClassifyCLIError(err).Failure
	output.CheckFailure("status", genuine)
	output.CheckFailure("instance.login", genuine)
	forged := preflight(output.NewError(failure.InvalidJQExpression, "forged", "")).Failure
	for _, tc := range []struct {
		name, id, expr string
		explicit       bool
		failure        *output.Failure
	}{
		{"empty", "config.path", "", true, forged},
		{"valid", "config.path", ".Data", true, forged},
		{"implicit-json", "config.path", "invalid[", false, forged},
		{"explicit-json", "config.path", "invalid[", true, forged},
		{"mcp-serve", "mcp.serve", "invalid[", true, genuine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jqExpr, outputFmt, flag.Changed = tc.expr, "json", tc.explicit
			defer func() {
				if got := fmt.Sprint(recover()); !strings.Contains(got, "undeclared failure INVALID_JQ_EXPRESSION during preflight") {
					t.Fatalf("unexpected strict check result: %s", got)
				}
			}()
			output.CheckFailure(tc.id, tc.failure)
		})
	}
}
