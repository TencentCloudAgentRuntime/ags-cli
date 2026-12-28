package client

import (
	"errors"
	"strings"

	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// ClassifyError is the unified error classification entry point. It tries
// cloud SDK error classification first (most specific), then falls back to
// the generic Go error classifier. All command-layer error returns should
// go through this function for consistent user-facing output.
//
// Classification priority:
//  1. Already a *output.CLIError → preserve its classification and cause
//  2. TencentCloud SDK error → ClassifyCloudError (kind/code/hint from API response)
//  3. Generic Go error → output.ClassifyError (timeout/network/canceled/internal)
func ClassifyError(err error) *output.CLIError { return ClassifyErrorWithConfig(err, nil) }

func ClassifyErrorWithConfig(err error, cfg *config.Config) *output.CLIError {
	if err == nil {
		return nil
	}

	var cliErr *output.CLIError
	if errors.As(err, &cliErr) {
		return attachFix(cliErr.WithCause(err))
	}

	// Check if it's a TencentCloud SDK error using errors.As (safe for
	// uncomparable error types that would panic with == comparison).
	var sdkErr *sdkerrors.TencentCloudSDKError
	if errors.As(err, &sdkErr) {
		classified := ClassifyCloudErrorWithConfig(err, cfg)
		if cliErr, ok := classified.(*output.CLIError); ok {
			return attachFix(cliErr)
		}
	}

	// Fall through to generic Go error classification.
	return attachFix(output.ClassifyError(err))
}

// WithCause can share the original error or its Failure across requests.
// Attach the fix to a private copy of both.
func attachFix(cliErr *output.CLIError) *output.CLIError {
	if cliErr == nil || cliErr.Failure == nil {
		return cliErr
	}
	classified := *cliErr
	failure := *cliErr.Failure
	classified.Failure = AttachFix(&failure)
	return &classified
}

// IsTransportFailure includes SDK and custom classifiers that retain a
// network code without setting the corresponding failure kind.
func IsTransportFailure(f *output.Failure) bool {
	if f == nil {
		return false
	}
	return f.Kind == output.KindNetwork || f.Code == "NETWORK_ERROR" || f.Code == "ClientError.NetworkError"
}

// IsContextOrTransportError classifies the whole error so a definitive CLI
// or service failure takes precedence over a joined context error.
func IsContextOrTransportError(err error) bool {
	if err == nil {
		return false
	}
	classified := ClassifyError(err)
	if classified == nil || classified.Failure == nil {
		return false
	}
	f := classified.Failure
	return IsTransportFailure(f) || strings.HasPrefix(f.Code, "ClientError.") || f.Code == "CANCELED" || f.Code == "TIMEOUT"
}

// AttachFix populates the Failure.Fix field with an actionable command based
// on the error kind. Exported so that non-error result paths (e.g.
// CmdResult{Failure: ...}) can also apply Fix consistently.
func AttachFix(failure *output.Failure) *output.Failure {
	if failure == nil || failure.Fix != "" {
		return failure
	}
	switch failure.Kind {
	case output.KindNotFound:
		failure.Fix = "agr instance list / agr tool list"
	case output.KindAuthOrPermission:
		if failure.Code == "MISSING_CLOUD_CREDENTIALS" || failure.Code == "AUTH_FAILED" {
			failure.Fix = "agr init / agr doctor"
		} else if failure.Code != "" {
			failure.Fix = "agr explain " + failure.Code
		}
	case output.KindNetwork:
		failure.Fix = "agr doctor"
	case output.KindTimeout:
		failure.Fix = "Check the operation's outcome before retrying."
	}
	return failure
}
