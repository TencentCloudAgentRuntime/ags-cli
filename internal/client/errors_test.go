package client

import (
	"errors"
	"fmt"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestRateLimitErrorHelpers(t *testing.T) {
	cliError := func(code, kind string) error {
		return fmt.Errorf("wrapped: %w", output.NewCLIError(&output.Failure{
			Code: code, Kind: kind, Message: "cloud failure",
		}))
	}
	sdkError := func(code string) error {
		return fmt.Errorf("wrapped: %w", sdkerrors.NewTencentCloudSDKError(code, "cloud failure", "req-1"))
	}

	for _, tt := range []struct {
		name         string
		err          error
		requestLimit bool
		rateLimit    bool
	}{
		{name: "nil"},
		{name: "CLI exact code", err: cliError("RequestLimitExceeded", output.KindGenericError), requestLimit: true, rateLimit: true},
		{name: "CLI dotted code", err: cliError("RequestLimitExceeded.UinLimitExceeded", output.KindGenericError), requestLimit: true, rateLimit: true},
		{name: "SDK exact code", err: sdkError("RequestLimitExceeded"), requestLimit: true, rateLimit: true},
		{name: "SDK dotted code", err: sdkError("RequestLimitExceeded.UinLimitExceeded"), requestLimit: true, rateLimit: true},
		{name: "CLI rate-limit kind", err: cliError("", output.KindRateLimit), rateLimit: true},
		{name: "CLI similar code", err: cliError("RequestLimitExceededOther", output.KindGenericError)},
		{name: "SDK similar code", err: sdkError("RequestLimitExceededOther")},
		{name: "unclassified SDK code", err: sdkError("ResourceInsufficient")},
		{name: "text alone", err: errors.New("RequestLimitExceeded")},
		{name: "missing failure", err: &output.CLIError{Cause: sdkError("RequestLimitExceeded")}, requestLimit: true, rateLimit: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsRequestLimitExceeded(tt.err); got != tt.requestLimit {
				t.Errorf("IsRequestLimitExceeded() = %t, want %t", got, tt.requestLimit)
			}
			if got := IsRateLimitError(tt.err); got != tt.rateLimit {
				t.Errorf("IsRateLimitError() = %t, want %t", got, tt.rateLimit)
			}
		})
	}
}

var _ = Describe("ClassifyCloudError", func() {
	It("preserves TencentCloud service error request IDs in failure details", func() {
		err := sdkerrors.NewTencentCloudSDKError("InternalError.Backend", "backend failed", "req-123")

		classified := ClassifyCloudError(err)

		var cliErr *output.CLIError
		Expect(errors.As(classified, &cliErr)).To(BeTrue())
		Expect(cliErr.Failure.Code).To(Equal("InternalError.Backend"))
		Expect(cliErr.Failure.Message).To(Equal("backend failed"))
		Expect(cliErr.Failure.Details).To(HaveKeyWithValue("RequestId", "req-123"))
	})

	It("omits request ID details when the service did not return one", func() {
		err := sdkerrors.NewTencentCloudSDKError("InternalError.Backend", "backend failed", "")

		classified := ClassifyCloudError(err)

		var cliErr *output.CLIError
		Expect(errors.As(classified, &cliErr)).To(BeTrue())
		Expect(cliErr.Failure.Details).To(BeNil())
	})

	It("adds an STS refresh hint for token auth failures", func() {
		config.SetToken("session-token")
		defer config.SetToken("")
		for _, code := range []string{"AuthFailure.TokenInvalidExpired", "authfailure.tokeninvalidexpired", "AUTHFAILURE.InvalidToken"} {
			err := sdkerrors.NewTencentCloudSDKError(code, "token expired", "req-123")
			classified := ClassifyCloudError(err)

			var cliErr *output.CLIError
			Expect(errors.As(classified, &cliErr)).To(BeTrue())
			Expect(cliErr.Failure.Code).To(Equal(code))
			Expect(cliErr.Failure.Fix).To(Equal("agr doctor"))
			Expect(cliErr.Failure.Hint).To(ContainSubstring("STS refresh"))
			Expect(cliErr.Failure.Hint).To(ContainSubstring("retry"))
		}
	})

	It("classifies RequestLimitExceeded subcodes as retryable rate limits", func() {
		err := sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded.UinLimitExceeded", "rate limited", "req-456")

		classified := ClassifyCloudError(err)

		var cliErr *output.CLIError
		Expect(errors.As(classified, &cliErr)).To(BeTrue())
		Expect(cliErr.Failure.Kind).To(Equal(output.KindRateLimit))
		Expect(cliErr.Failure.Code).To(Equal("RequestLimitExceeded.UinLimitExceeded"))
		Expect(cliErr.Failure.Retryable).To(BeTrue())
		Expect(cliErr.Failure.Hint).To(ContainSubstring("exponential backoff"))
		Expect(cliErr.Failure.Details).To(HaveKeyWithValue("RequestId", "req-456"))
	})

	It("does not classify similar non-dotted RequestLimitExceeded codes as rate limits", func() {
		err := sdkerrors.NewTencentCloudSDKError("RequestLimitExceededOther", "other error", "req-789")

		classified := ClassifyCloudError(err)

		var cliErr *output.CLIError
		Expect(errors.As(classified, &cliErr)).To(BeTrue())
		Expect(cliErr.Failure.Kind).To(Equal(output.KindGenericError))
		Expect(cliErr.Failure.Retryable).To(BeFalse())
	})
})
