package output

import (
	"context"
	"errors"
	"net"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
)

// Exit codes per agr.v1 CLI contract.
const (
	ExitSuccess          = failure.ExitSuccess
	ExitGenericError     = failure.ExitGenericError
	ExitUsage            = failure.ExitUsage
	ExitAuthOrPermission = failure.ExitAuthOrPermission
	ExitRemoteExecFailed = failure.ExitRemoteExecFailed

	// Detailed failure kinds still collapse to the coarse shell exit code above.
	ExitNotFound       = failure.ExitNotFound
	ExitConflict       = failure.ExitConflict
	ExitRateLimit      = failure.ExitRateLimit
	ExitTimeout        = failure.ExitTimeout
	ExitNetwork        = failure.ExitNetwork
	ExitPartialSuccess = failure.ExitPartialSuccess
)

// Failure kinds.
const (
	KindSuccess          = failure.KindSuccess
	KindGenericError     = failure.KindGenericError
	KindUsage            = failure.KindUsage
	KindNotFound         = failure.KindNotFound
	KindAuthOrPermission = failure.KindAuthOrPermission
	KindConflict         = failure.KindConflict
	KindRateLimit        = failure.KindRateLimit
	KindTimeout          = failure.KindTimeout
	KindNetwork          = failure.KindNetwork
	KindPartialSuccess   = failure.KindPartialSuccess
	KindRemoteExecFailed = failure.KindRemoteExecFailed
)

// ExitCodeForKind maps a detailed failure kind to the coarse shell exit code.
func ExitCodeForKind(kind string) int {
	return failure.ExitCodeForKind(kind)
}

// CLIError is a structured error that carries failure info and exit code.
type CLIError struct {
	Failure  *Failure
	ExitCode int
	Cause    error `json:"-"`
}

func (e *CLIError) Error() string { return e.Failure.Message }

func (e *CLIError) Unwrap() error { return e.Cause }

// WithCause preserves classification without mutating an error already in the
// cause chain (which would create a cycle for wrapped CLI errors).
func (e *CLIError) WithCause(cause error) *CLIError {
	if original, ok := cause.(*CLIError); ok && original == e {
		return e
	}
	copy := *e
	copy.Cause = cause
	copy.Failure = withErrorContext(e.Failure, cause)
	return &copy
}

// NewCLIError creates a CLIError from a Failure.
func NewCLIError(f *Failure) *CLIError {
	return &CLIError{Failure: f, ExitCode: ExitCodeForKind(f.Kind)}
}

// NewError constructs a failure with its registered kind and retry policy.
// An unknown or explanation-only code is a programming error.
func NewError(code failure.Code, message, hint string) *CLIError {
	def := mustEmittable(code)
	return NewCLIError(&Failure{Code: string(code), Kind: def.Kind, Message: message, Hint: hint, Retryable: def.Retryable})
}

// NewErrorWithKind requires a registered default or alternate kind.
func NewErrorWithKind(code failure.Code, kind, message, hint string) *CLIError {
	def := mustEmittable(code)
	if !def.AllowsKind(kind) {
		panic("unexpected failure kind " + kind + " for " + string(code))
	}
	return NewCLIError(&Failure{Code: string(code), Kind: kind, Message: message, Hint: hint, Retryable: def.Retryable})
}

func mustEmittable(code failure.Code) failure.Definition {
	def, ok := failure.LookupEmittable(code)
	if !ok {
		panic("unregistered or explain-only failure code: " + string(code))
	}
	return def
}

// NewUsageError creates a usage error (exit 2).
func NewUsageError(code, message, hint string) *CLIError {
	return NewCLIError(&Failure{Code: code, Kind: KindUsage, Message: message, Hint: hint})
}

// NewNotFoundError creates a not-found error (exit 1, Kind=not_found).
func NewNotFoundError(code, message, hint string) *CLIError {
	return NewCLIError(&Failure{Code: code, Kind: KindNotFound, Message: message, Hint: hint})
}

// NewAuthError creates an auth/permission error (exit 4).
func NewAuthError(code, message, hint string) *CLIError {
	return NewCLIError(&Failure{Code: code, Kind: KindAuthOrPermission, Message: message, Hint: hint})
}

// NewConflictError creates a conflict error (exit 1, Kind=conflict).
func NewConflictError(code, message, hint string) *CLIError {
	return NewCLIError(&Failure{Code: code, Kind: KindConflict, Message: message, Hint: hint})
}

// NewRemoteExecutionError creates a remote execution failure (exit 255).
func NewRemoteExecutionError(code, message, hint string) *CLIError {
	return NewCLIError(&Failure{Code: code, Kind: KindRemoteExecFailed, Message: message, Hint: hint})
}

// ClassifyError translates a Go error into a CLIError.
func ClassifyError(err error) (result *CLIError) {
	if err == nil {
		return nil
	}
	defer func() { result = result.WithCause(err) }()

	var cliErr *CLIError
	if errors.As(err, &cliErr) {
		return cliErr
	}

	msg := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		return NewError(failure.Timeout, msg, "Safe to retry. Run the same command again after a brief wait.")
	}
	if errors.Is(err, context.Canceled) {
		return NewError(failure.Canceled, msg, "Run the command again if the cancellation was unexpected.")
	}

	// Transport errors are retryable here even though their registry defaults
	// account for operations that may already have taken effect.
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		cliErr = NewError(failure.DNSError, msg, "Check network connectivity and DNS settings, then retry.")
		cliErr.Failure.Retryable = true
		return cliErr
	}
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		cliErr = NewError(failure.NetworkError, msg, "Check network connectivity, then retry.")
		cliErr.Failure.Retryable = true
		return cliErr
	}

	return NewError(failure.InternalError, "internal error", "Run 'agr doctor'. If the problem persists, rerun with --debug and share stderr diagnostics.")
}
