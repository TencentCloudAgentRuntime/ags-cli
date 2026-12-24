package cli

import (
	"bytes"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("error rendering", func() {
	It("extracts request IDs from failure details for text output", func() {
		failure := &output.Failure{
			Code:    "InternalError.Backend",
			Kind:    output.KindGenericError,
			Message: "backend failed",
			Details: map[string]any{"RequestId": "req-123"},
		}

		Expect(failureRequestID(failure)).To(Equal("req-123"))
	})

	It("ignores missing or non-string request IDs", func() {
		Expect(failureRequestID(nil)).To(BeEmpty())
		Expect(failureRequestID(&output.Failure{})).To(BeEmpty())
		Expect(failureRequestID(&output.Failure{Details: map[string]any{"RequestId": 123}})).To(BeEmpty())
	})

	Describe("writeFailureText", func() {
		It("renders Code, Message, and RequestId on dedicated labeled lines", func() {
			var buf bytes.Buffer
			writeFailureText(&buf, &output.Failure{
				Code:    "InternalError.Backend",
				Kind:    output.KindGenericError,
				Message: "backend failed",
				Hint:    "Retain the RequestId for support.",
				Details: map[string]any{"RequestId": "req-123"},
			})

			Expect(buf.String()).To(Equal(
				"Error: backend failed\n" +
					"Code: InternalError.Backend\n" +
					"RequestId: req-123\n" +
					"Hint: Retain the RequestId for support.\n" +
					"\n  → Use \"agr explain InternalError.Backend\" for fix suggestions.\n",
			))
		})

		It("omits RequestId when the failure does not carry one", func() {
			var buf bytes.Buffer
			writeFailureText(&buf, &output.Failure{
				Code:    "INVALID_USAGE",
				Kind:    output.KindUsage,
				Message: "bad flag",
				Hint:    "Run 'agr --help'.",
			})

			// Usage errors do not get the "agr explain" suggestion.
			Expect(buf.String()).To(Equal(
				"Error: bad flag\n" +
					"Code: INVALID_USAGE\n" +
					"Hint: Run 'agr --help'.\n",
			))
		})

		It("suggests explain only once when the fix uses canonical casing", func() {
			var buf bytes.Buffer
			writeFailureText(&buf, &output.Failure{
				Code: "operationdenied",
				Kind: output.KindConflict,
				Fix:  "agr explain OperationDenied",
			})
			Expect(buf.String()).To(ContainSubstring("Fix: agr explain OperationDenied"))
			Expect(buf.String()).NotTo(ContainSubstring("agr explain operationdenied"))
		})

		It("omits the Code line when no error code is present", func() {
			var buf bytes.Buffer
			writeFailureText(&buf, &output.Failure{
				Message: "something broke",
			})

			Expect(buf.String()).To(Equal("Error: something broke\n"))
		})

		It("includes Retryable when the failure is marked retryable", func() {
			var buf bytes.Buffer
			writeFailureText(&buf, &output.Failure{
				Code:      "RequestLimitExceeded",
				Kind:      output.KindRateLimit,
				Message:   "throttled",
				Retryable: true,
				Details:   map[string]any{"RequestId": "req-xyz"},
			})

			Expect(buf.String()).To(Equal(
				"Error: throttled\n" +
					"Code: RequestLimitExceeded\n" +
					"RequestId: req-xyz\n" +
					"Retryable: yes\n" +
					"\n  → Use \"agr explain RequestLimitExceeded\" for fix suggestions.\n",
			))
		})

		It("renders progress and filter guidance for a failed page request", func() {
			var buf bytes.Buffer
			writeFailureText(&buf, &output.Failure{
				Code:    "AuthFailure.SignatureFailure",
				Kind:    output.KindAuthOrPermission,
				Message: "signature check failed",
				Hint:    "Check your credentials.",
				Details: map[string]any{
					"RequestId":    "req-page-2",
					"PagesFetched": 1,
					"ItemsFetched": 100,
					"TotalPages":   3,
					"FailedOffset": 100,
					"FilterHint":   "Narrow the query with --tool-id.",
				},
			})
			Expect(buf.String()).To(Equal(
				"Error: signature check failed\n" +
					"Code: AuthFailure.SignatureFailure\n" +
					"RequestId: req-page-2\n" +
					"PagesFetched: 1\n" +
					"ItemsFetched: 100\n" +
					"TotalPages: 3\n" +
					"FailedOffset: 100\n" +
					"Hint: Check your credentials.\n" +
					"FilterHint: Narrow the query with --tool-id.\n" +
					"\n  → Use \"agr explain AuthFailure.SignatureFailure\" for fix suggestions.\n",
			))
		})

		It("renders the failed batch number for a chunked ID query", func() {
			var buf bytes.Buffer
			writeFailureText(&buf, &output.Failure{
				Code:    "UnauthorizedOperation",
				Kind:    output.KindAuthOrPermission,
				Message: "permission denied",
				Details: map[string]any{"FailedBatch": 3},
			})
			Expect(buf.String()).To(ContainSubstring("FailedBatch: 3\n"))
		})

		It("renders page-limit details and prints repeated guidance once", func() {
			var buf bytes.Buffer
			const hint = "Narrow the query with --tool-id."
			writeFailureText(&buf, &output.Failure{
				Code:    "INVALID_PAGINATION",
				Kind:    output.KindUsage,
				Message: "pagination exceeds the limit",
				Hint:    hint,
				Details: map[string]any{"MaxPages": 1000, "TotalCount": 100001, "FilterHint": hint},
			})
			Expect(buf.String()).To(Equal(
				"Error: pagination exceeds the limit\n" +
					"Code: INVALID_PAGINATION\n" +
					"MaxPages: 1000\n" +
					"TotalCount: 100001\n" +
					"Hint: " + hint + "\n",
			))
		})

		It("is a no-op when the failure is nil", func() {
			var buf bytes.Buffer
			writeFailureText(&buf, nil)
			Expect(buf.String()).To(BeEmpty())
		})
	})
})
