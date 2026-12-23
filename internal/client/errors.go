package client

import (
	"errors"
	"strings"

	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// IsRequestLimitExceeded reports whether err has a TencentCloud request-limit code.
func IsRequestLimitExceeded(err error) bool {
	var cliErr *output.CLIError
	if errors.As(err, &cliErr) && cliErr != nil && cliErr.Failure != nil && isRequestLimitExceededCode(cliErr.Failure.Code) {
		return true
	}
	var sdkErr *sdkerrors.TencentCloudSDKError
	return errors.As(err, &sdkErr) && sdkErr != nil && isRequestLimitExceededCode(sdkErr.GetCode())
}

// IsRateLimitError reports whether err is classified as rate limiting or has a
// TencentCloud request-limit code.
func IsRateLimitError(err error) bool {
	if IsRequestLimitExceeded(err) {
		return true
	}
	var cliErr *output.CLIError
	return errors.As(err, &cliErr) && cliErr != nil && cliErr.Failure != nil && cliErr.Failure.Kind == output.KindRateLimit
}

func isRequestLimitExceededCode(code string) bool {
	return code == "RequestLimitExceeded" || strings.HasPrefix(code, "RequestLimitExceeded.")
}

// ClassifyCloudError wraps a TencentCloud SDK error into a CLIError with
// the correct kind/exit code based on the SDK error code. This eliminates
// string matching in the generic ClassifyError.
func ClassifyCloudError(err error) error { return ClassifyCloudErrorWithConfig(err, nil) }

func ClassifyCloudErrorWithConfig(err error, cfg *config.Config) (result error) {
	if err == nil {
		return nil
	}
	var cliErr *output.CLIError
	if errors.As(err, &cliErr) {
		return cliErr.WithCause(err)
	}
	var sdkErr *sdkerrors.TencentCloudSDKError
	if !errors.As(err, &sdkErr) {
		return err
	}
	defer func() {
		if classified, ok := result.(*output.CLIError); ok {
			classified.Failure.RecordSDKCode(sdkErr.GetCode())
			result = classified.WithCause(err)
		}
	}()

	code := sdkErr.GetCode()
	msg := sdkErr.GetMessage()
	requestID := sdkErr.GetRequestId()

	switch {
	case code == "AuthFailure" || strings.HasPrefix(code, "AuthFailure."):
		return newCloudCLIError(output.KindAuthOrPermission, code, msg, authFailureHint(code, cfg), false, requestID)
	case code == "ResourceNotFound.SandboxTool":
		return newCloudCLIError(output.KindNotFound, code, msg, "Run 'agr tool list' to find available tools.", false, requestID)
	case code == "ResourceNotFound.SandboxInstance":
		return newCloudCLIError(output.KindNotFound, code, msg, "Run 'agr instance list' to find active instances.", false, requestID)
	case code == "ResourceNotFound" || strings.HasPrefix(code, "ResourceNotFound."):
		return newCloudCLIError(output.KindNotFound, code, msg, "Verify the resource ID is correct and the resource has not been deleted.", false, requestID)
	case code == "ResourceInsufficient" || strings.HasPrefix(code, "LimitExceeded."):
		return newCloudCLIError(output.KindRateLimit, code, msg, "Safe to retry after a brief wait.", true, requestID)
	case strings.Contains(code, "DuplicatedClientToken") || strings.Contains(code, "ClientTokenConflict"):
		return newCloudCLIError(output.KindConflict, "CLIENT_TOKEN_CONFLICT", msg,
			"This token may have been used already. Use a different --client-token or omit it for a new instance.", false, requestID)
	case code == "UnauthorizedOperation" || strings.HasPrefix(code, "UnauthorizedOperation."):
		return newCloudCLIError(output.KindAuthOrPermission, code, msg, "Check your permissions.", false, requestID)
	case strings.HasPrefix(code, "InvalidParameter") || strings.HasPrefix(code, "MissingParameter") || strings.HasPrefix(code, "InvalidParameterValue"):
		return newCloudCLIError(output.KindUsage, code, msg, "Check the command flags or request payload and try again.", false, requestID)
	case isRequestLimitExceededCode(code):
		return newCloudCLIError(output.KindRateLimit, code, msg, "Safe to retry after a brief wait.", true, requestID)
	case code == "ClientError.NetworkError":
		// The SDK discards the transport error, so a refused connection cannot be
		// told apart from a request that reached the service before timing out.
		return newCloudCLIError(output.KindNetwork, code, msg,
			"Check network connectivity, proxy settings and cloud_endpoint. The request may have reached the service; check the operation's outcome before retrying.", false, requestID)
	default:
		return newCloudCLIError(output.KindGenericError, code, msg, "Run 'agr doctor' to diagnose configuration and connectivity.", false, requestID)
	}
}

func authFailureHint(code string, cfg *config.Config) string {
	if config.Resolve(cfg).Auth.Token == "" {
		return "Check your credentials (TENCENTCLOUD_SECRET_ID/TENCENTCLOUD_SECRET_KEY)."
	}
	if code == "AuthFailure.TokenInvalidExpired" ||
		code == "AuthFailure.TokenFailure" ||
		code == "AuthFailure.InvalidToken" ||
		strings.Contains(strings.ToLower(code), "token") {
		return "Session token may have expired. Run your STS refresh script and retry."
	}
	return "Check your STS credentials (TENCENTCLOUD_SECRET_ID/TENCENTCLOUD_SECRET_KEY/TENCENTCLOUD_TOKEN), refresh the session token if needed, and retry."
}

func newCloudCLIError(kind, code, message, hint string, retryable bool, requestID string) *output.CLIError {
	return output.NewCLIError(withCloudRequestID(&output.Failure{
		Code:      code,
		Kind:      kind,
		Message:   message,
		Hint:      hint,
		Retryable: retryable,
	}, requestID))
}

func withCloudRequestID(f *output.Failure, requestID string) *output.Failure {
	if requestID == "" {
		return f
	}
	if f.Details == nil {
		f.Details = map[string]any{}
	}
	f.Details["RequestId"] = requestID
	return f
}
