package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestWrappedCLIErrorTakesPriorityOverSDKCause(t *testing.T) {
	cause := sdkerrors.NewTencentCloudSDKError("AuthFailure.Test", "SDK message", "req-sdk")
	original := output.NewCLIError(&output.Failure{Code: "CUSTOM", Kind: output.KindConflict, Message: "public message", Hint: "hint"}).WithCause(cause)
	original.Failure.Details = map[string]any{"RequestId": "req-custom"}
	original.ExitCode = 7
	wrapped := fmt.Errorf("operation context: %w", original)
	got := ClassifyError(wrapped)
	if got.Failure.Code != "CUSTOM" || got.Failure.Kind != output.KindConflict || got.ExitCode != 7 || got.Failure.Details["RequestId"] != "req-custom" {
		t.Fatalf("classification overwritten: %#v", got)
	}
	if !errors.Is(got, cause) || errors.Unwrap(got) != wrapped {
		t.Fatal("outer context or SDK cause lost")
	}
	cloud := ClassifyCloudError(wrapped).(*output.CLIError)
	if cloud.Failure.Code != "CUSTOM" || cloud.ExitCode != 7 || !errors.Is(cloud, cause) {
		t.Fatalf("direct cloud classifier overwrote classification: %#v", cloud)
	}
}

func TestWrappedCloudErrorRetainsCauseAndRequestID(t *testing.T) {
	for _, requestID := range []string{"", "req-test"} {
		cause := sdkerrors.NewTencentCloudSDKError("AuthFailure.Test", "SDK message", requestID)
		wrapped := fmt.Errorf("acquiring token: %w", cause)
		got := ClassifyError(wrapped)
		if got.Failure.Code != "AuthFailure.Test" || got.Failure.Message != "SDK message" || !errors.Is(got, cause) {
			t.Fatalf("SDK error lost: %#v", got)
		}
		if requestID == "" {
			if _, present := got.Failure.Details["RequestId"]; present {
				t.Fatal("invented RequestId")
			}
		} else if got.Failure.Details["RequestId"] != requestID {
			t.Fatal("RequestId lost")
		}
	}
}

func TestClassifyErrorNil(t *testing.T) {
	result := ClassifyError(nil)
	if result != nil {
		t.Fatalf("expected nil, got %+v", result)
	}
}

func TestClassifyErrorAlreadyCLIError(t *testing.T) {
	original := output.NewCLIError(&output.Failure{Code: "TEST_NOT_FOUND", Kind: output.KindNotFound, Message: "not found", Hint: "hint"})
	result := ClassifyError(original)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Failure.Code != "TEST_NOT_FOUND" {
		t.Fatalf("Code = %q, want TEST_NOT_FOUND", result.Failure.Code)
	}
	if result.Failure.Fix == "" {
		t.Fatal("expected Fix to be populated for not_found kind")
	}
}

func TestClassifySharedCLIError(t *testing.T) {
	cause := errors.New("denied")
	shared := output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "authentication failed"}).WithCause(cause)
	wrapped := fmt.Errorf("request: %w", shared)
	var wg sync.WaitGroup
	for _, err := range []error{shared, wrapped} {
		wg.Go(func() {
			got := ClassifyError(err)
			if got == shared || got.Failure == shared.Failure || got.Failure.Fix != "agr init / agr doctor" || !errors.Is(got, cause) {
				t.Errorf("expected independent classification with fix and cause, got %#v", got)
			}
		})
	}
	wg.Wait()
	if shared.Failure.Fix != "" || shared.Cause != cause {
		t.Fatal("classification modified the shared error")
	}
}

func TestClassifyErrorSDKNotFound(t *testing.T) {
	sdkErr := sdkerrors.NewTencentCloudSDKError("ResourceNotFound.SandboxInstance", "instance not found", "req-123")
	result := ClassifyError(sdkErr)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Failure.Kind != output.KindNotFound {
		t.Fatalf("Kind = %q, want not_found", result.Failure.Kind)
	}
	if result.Failure.Code != "ResourceNotFound.SandboxInstance" {
		t.Fatalf("Code = %q", result.Failure.Code)
	}
	if result.Failure.Fix == "" {
		t.Fatal("expected Fix to be populated")
	}
}

func TestClassifyErrorSDKAuth(t *testing.T) {
	sdkErr := sdkerrors.NewTencentCloudSDKError("AuthFailure.SecretIdNotFound", "id not found", "req-456")
	result := ClassifyError(sdkErr)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Failure.Kind != output.KindAuthOrPermission {
		t.Fatalf("Kind = %q, want auth", result.Failure.Kind)
	}
	if result.Failure.Fix != "agr doctor" || !strings.Contains(result.Failure.Hint, "agr doctor") {
		t.Fatalf("invalid local credentials: %+v", result.Failure)
	}
}

func TestClassifyErrorSDKRateLimit(t *testing.T) {
	sdkErr := sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded", "too many requests", "req-789")
	result := ClassifyError(sdkErr)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Failure.Kind != output.KindRateLimit {
		t.Fatalf("Kind = %q, want rate_limit", result.Failure.Kind)
	}
	if !result.Failure.Retryable {
		t.Fatal("expected Retryable=true")
	}
	if result.Failure.Fix != "agr explain RequestLimitExceeded" {
		t.Fatalf("Fix = %q", result.Failure.Fix)
	}
}

func TestClassifyErrorSDKNetworkError(t *testing.T) {
	sdkErr := sdkerrors.NewTencentCloudSDKError("ClientError.NetworkError", `Fail to get response because Post "https://127.0.0.1:1/": dial tcp 127.0.0.1:1: connect: connection refused`, "")
	result := ClassifyError(sdkErr)
	if result.Failure.Code != "ClientError.NetworkError" || result.Failure.Kind != output.KindNetwork || result.ExitCode != output.ExitNetwork {
		t.Fatalf("failure = %#v, exit = %d", result.Failure, result.ExitCode)
	}
	// The request may have reached the service, so a replay is not known to be safe.
	if result.Failure.Retryable || !strings.Contains(result.Failure.Hint, "cloud_endpoint") || result.Failure.Fix != "agr doctor" {
		t.Fatalf("failure = %#v", result.Failure)
	}
	if _, ok := result.Failure.Details["RequestId"]; ok {
		t.Fatal("request ID fabricated")
	}
}

func TestClassifyErrorTimeout(t *testing.T) {
	result := ClassifyError(context.DeadlineExceeded)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Failure.Kind != output.KindTimeout {
		t.Fatalf("Kind = %q, want timeout", result.Failure.Kind)
	}
	if result.Failure.Fix == "" {
		t.Fatal("expected Fix to be populated for timeout kind")
	}
}

func TestClassifyErrorNetwork(t *testing.T) {
	netErr := &net.DNSError{Err: "no such host", Name: "example.com"}
	result := ClassifyError(netErr)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Failure.Kind != output.KindNetwork {
		t.Fatalf("Kind = %q, want network", result.Failure.Kind)
	}
	if result.Failure.Fix != "agr doctor" {
		t.Fatalf("Fix = %q, want 'agr doctor'", result.Failure.Fix)
	}
}

func TestClassifyErrorGeneric(t *testing.T) {
	result := ClassifyError(errors.New("something unexpected"))
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Failure.Kind != output.KindGenericError {
		t.Fatalf("Kind = %q, want error", result.Failure.Kind)
	}
	// Generic errors don't get a Fix.
	if result.Failure.Fix != "" {
		t.Fatalf("Fix = %q, want empty for generic error", result.Failure.Fix)
	}
}

func TestClassifyErrorPreservesExistingFix(t *testing.T) {
	original := &output.CLIError{
		Failure: &output.Failure{
			Code: "CUSTOM",
			Kind: output.KindNotFound,
			Fix:  "custom fix already set",
		},
		ExitCode: 1,
	}
	result := ClassifyError(original)
	if result.Failure.Fix != "custom fix already set" {
		t.Fatalf("Fix = %q, expected existing fix to be preserved", result.Failure.Fix)
	}
}

func TestAttachFixNotFound(t *testing.T) {
	cliErr := &output.CLIError{Failure: &output.Failure{Kind: output.KindNotFound}}
	result := attachFix(cliErr)
	if result.Failure.Fix != "agr instance list / agr tool list" {
		t.Fatalf("Fix = %q", result.Failure.Fix)
	}
}

func TestAttachFixAuth(t *testing.T) {
	cliErr := &output.CLIError{Failure: &output.Failure{Code: "MISSING_CLOUD_CREDENTIALS", Kind: output.KindAuthOrPermission}}
	result := attachFix(cliErr)
	if result.Failure.Fix != "agr init / agr doctor" {
		t.Fatalf("Fix = %q", result.Failure.Fix)
	}
}

func TestAttachFixNetwork(t *testing.T) {
	cliErr := &output.CLIError{Failure: &output.Failure{Kind: output.KindNetwork}}
	result := attachFix(cliErr)
	if result.Failure.Fix != "agr doctor" {
		t.Fatalf("Fix = %q", result.Failure.Fix)
	}
}

func TestAttachFixTimeout(t *testing.T) {
	cliErr := &output.CLIError{Failure: &output.Failure{Kind: output.KindTimeout}}
	result := attachFix(cliErr)
	if !strings.Contains(result.Failure.Fix, "outcome") || strings.Contains(result.Failure.Fix, "agr doctor") {
		t.Fatalf("Fix = %q", result.Failure.Fix)
	}
}

func TestAttachFixRateLimit(t *testing.T) {
	cliErr := &output.CLIError{Failure: &output.Failure{Kind: output.KindRateLimit}}
	result := attachFix(cliErr)
	if result.Failure.Fix != "" {
		t.Fatalf("Fix = %q", result.Failure.Fix)
	}
}

func TestAttachFixUsageNoFix(t *testing.T) {
	cliErr := &output.CLIError{Failure: &output.Failure{Kind: output.KindUsage}}
	result := attachFix(cliErr)
	if result.Failure.Fix != "" {
		t.Fatalf("Fix = %q, want empty for usage kind", result.Failure.Fix)
	}
}

func TestAttachFixNilSafe(t *testing.T) {
	if attachFix(nil) != nil {
		t.Fatal("expected nil")
	}
	if attachFix(&output.CLIError{}) != nil {
		// Failure is nil → should not panic.
		t.Log("non-nil CLIError with nil Failure handled")
	}
}

// sliceError contains a slice field, making it uncomparable with ==.
type sliceError struct{ values []string }

func (e sliceError) Error() string { return "slice error" }

func TestClassifyErrorDoesNotPanicOnUncomparableError(t *testing.T) {
	// Regression: using == to compare error interfaces panics if the
	// underlying type contains slices/maps. ClassifyError must handle this.
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("ClassifyError panicked: %v", r)
		}
	}()
	result := ClassifyError(sliceError{values: []string{"x"}})
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Failure.Kind != output.KindGenericError {
		t.Fatalf("Kind = %q, want error", result.Failure.Kind)
	}
}

func TestAttachFixExported(t *testing.T) {
	// Verify the exported AttachFix works on bare Failure (for CmdResult path).
	f := &output.Failure{Kind: output.KindNotFound}
	AttachFix(f)
	if f.Fix != "agr instance list / agr tool list" {
		t.Fatalf("Fix = %q", f.Fix)
	}
}

func TestAttachFixExportedPreservesExisting(t *testing.T) {
	f := &output.Failure{Kind: output.KindNotFound, Fix: "custom"}
	AttachFix(f)
	if f.Fix != "custom" {
		t.Fatalf("Fix = %q, expected preserved 'custom'", f.Fix)
	}
}

func TestIsTransportFailureNil(t *testing.T) {
	if IsTransportFailure(nil) {
		t.Fatal("nil failure classified as transport")
	}
}

func TestIsContextOrTransportError(t *testing.T) {
	authErr := sdkerrors.NewTencentCloudSDKError("AuthFailure.SignatureFailure", "invalid signature", "req-auth")
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"no-failure", &output.CLIError{}, false},
		{"auth", authErr, false},
		{"joined-auth", errors.Join(authErr, context.Canceled), false},
		{"joined-cli", errors.Join(context.DeadlineExceeded, output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "denied"})), false},
		{"sdk-network", sdkerrors.NewTencentCloudSDKError("ClientError.NetworkError", "network down", ""), true},
		{"sdk-parse-json", sdkerrors.NewTencentCloudSDKError("ClientError.ParseJsonError", "unexpected EOF", ""), true},
		{"network", &net.OpError{Op: "dial", Err: errors.New("network down")}, true},
		{"canceled", fmt.Errorf("call: %w", context.Canceled), true},
		{"deadline", context.DeadlineExceeded, true},
		{"throttled", sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded", "busy", ""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsContextOrTransportError(tc.err); got != tc.want {
				t.Fatalf("IsContextOrTransportError = %t, want %t", got, tc.want)
			}
		})
	}
}
