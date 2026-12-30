package client

import (
	"errors"
	"strings"

	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/clouderror"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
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

	if code == "ClientError.NetworkError" {
		// The SDK discards the transport error, so the request may have reached the service.
		return newCloudCLIError(output.KindNetwork, code, msg,
			"Check network connectivity, proxy settings and cloud_endpoint. Check the operation's outcome before retrying.", "agr doctor", false, requestID)
	}
	family, _, _ := strings.Cut(code, ".")
	if family != "LimitExceeded" && (strings.Contains(code, "DuplicatedClientToken") || strings.Contains(code, "ClientTokenConflict")) {
		return newCloudCLIError(output.KindConflict, string(failure.ClientTokenConflict), msg,
			"This token may have been used already. Use a different --client-token or omit it for a new instance.", "agr explain CLIENT_TOKEN_CONFLICT", false, requestID)
	}

	entry := clouderror.Lookup(code)
	hint := strings.Join(entry.Fix, " ")
	fix := "agr explain " + entry.Code
	switch strings.ToLower(entry.Code) {
	case "authfailure.secretidnotfound", "authfailure.invalidsecretid", "authfailure.signaturefailure":
		fix = "agr doctor"
	case "authfailure.tokeninvalidexpired", "authfailure.tokenfailure", "authfailure.invalidtoken", "authfailure.tokenexpired", "authfailure.tokeninvalid":
		if config.Resolve(cfg).Auth.Token != "" {
			hint = "Session token may have expired. Run your STS refresh script and retry."
			fix = "agr doctor"
		}
	}
	return newCloudCLIError(entry.Kind, code, msg, hint, fix, entry.Retryable, requestID)
}

func newCloudCLIError(kind, code, message, hint, fix string, retryable bool, requestID string) *output.CLIError {
	return output.NewCLIError(withCloudRequestID(&output.Failure{
		Code:      code,
		Kind:      kind,
		Message:   message,
		Hint:      hint + " Run '" + fix + "'.",
		Fix:       fix,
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
