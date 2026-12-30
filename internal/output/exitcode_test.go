package output

import (
	"errors"
	"net"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
)

var _ = Describe("Exit codes", func() {
	It("maps detailed kinds to agr.v1 coarse exit codes", func() {
		Expect(ExitCodeForKind(KindSuccess)).To(Equal(0))
		for _, kind := range []string{KindGenericError, KindNotFound, KindConflict, KindRateLimit, KindTimeout, KindNetwork, KindPartialSuccess} {
			Expect(ExitCodeForKind(kind)).To(Equal(1))
		}
		Expect(ExitCodeForKind(KindUsage)).To(Equal(2))
		Expect(ExitCodeForKind(KindAuthOrPermission)).To(Equal(4))
		Expect(ExitCodeForKind(KindRemoteExecFailed)).To(Equal(255))
	})

	It("constructs structured errors", func() {
		Expect(NewCLIError(&Failure{Code: "BAD", Kind: KindUsage, Message: "bad", Hint: "hint"}).ExitCode).To(Equal(2))
		Expect(NewCLIError(&Failure{Code: "AUTH", Kind: KindAuthOrPermission, Message: "auth", Hint: "hint"}).ExitCode).To(Equal(4))
		Expect(NewCLIError(&Failure{Code: "CONFLICT", Kind: KindConflict, Message: "conflict", Hint: "hint"}).ExitCode).To(Equal(1))
		Expect(NewCLIError(&Failure{Code: "REMOTE", Kind: KindRemoteExecFailed, Message: "remote", Hint: "hint"}).ExitCode).To(Equal(255))
	})

	It("uses registered defaults and preserves classification-specific retries", func() {
		err := NewError(failure.Timeout, "timed out", "try again")
		Expect(err.ExitCode).To(Equal(ExitTimeout))
		Expect(err.Failure).To(Equal(&Failure{
			Code: "TIMEOUT", Kind: KindTimeout, Message: "timed out", Hint: "try again", Retryable: true,
		}))
		Expect(NewError(failure.NetworkError, "", "").Failure.Retryable).To(BeFalse())
		Expect(ClassifyError(&net.OpError{Op: "dial", Err: errors.New("refused")}).Failure.Retryable).To(BeTrue())
	})

	It("allows only registered default and alternate kinds", func() {
		err := NewErrorWithKind(failure.Timeout, KindTimeout, "", "")
		Expect(err.Failure.Retryable).To(BeTrue())
		err = NewErrorWithKind(failure.WebReadyFailed, KindAuthOrPermission, "denied", "check credentials")
		Expect(err.ExitCode).To(Equal(ExitAuthOrPermission))
		Expect(err.Failure.Kind).To(Equal(KindAuthOrPermission))
		err = NewErrorWithKind(failure.MissingCloudCredentials, KindUsage, "", "")
		Expect(err.ExitCode).To(Equal(ExitUsage))
		Expect(err.Failure.Kind).To(Equal(KindUsage))
		for _, kind := range []string{"", KindSuccess, "bogus", KindUsage} {
			Expect(func() { _ = NewErrorWithKind(failure.WebReadyFailed, kind, "", "") }).To(Panic())
		}
		for _, code := range []failure.Code{failure.CommandFailed, failure.RemoteCommandFailed} {
			Expect(func() { _ = NewErrorWithKind(code, KindUsage, "", "") }).To(Panic())
		}
		Expect(func() { _ = NewErrorWithKind(failure.InvalidUsage, KindNetwork, "", "") }).To(Panic())
	})

	It("rejects unregistered and explain-only codes", func() {
		for _, code := range []failure.Code{"UNKNOWN_TEST_CODE", failure.AuthFailed, failure.Success} {
			Expect(func() { _ = NewFailure(code, "", "") }).To(Panic())
			Expect(func() { _ = NewError(code, "", "") }).To(Panic())
			Expect(func() { _ = NewErrorWithKind(code, KindAuthOrPermission, "", "") }).To(Panic())
		}
	})

	It("preserves existing CLI errors", func() {
		orig := NewCLIError(&Failure{Code: "BAD", Kind: KindUsage, Message: "bad", Hint: "hint"})
		got := ClassifyError(orig)
		Expect(got).To(BeIdenticalTo(orig))
		Expect(errors.Is(orig, got)).To(BeTrue())
	})
})
