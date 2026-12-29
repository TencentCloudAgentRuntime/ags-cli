package failure

// Exit codes per agr.v1 CLI contract.
const (
	ExitSuccess          = 0
	ExitGenericError     = 1
	ExitUsage            = 2
	ExitAuthOrPermission = 4
	ExitRemoteExecFailed = 255

	// Detailed failure kinds still collapse to the coarse shell exit code above.
	ExitNotFound       = ExitGenericError
	ExitConflict       = ExitGenericError
	ExitRateLimit      = ExitGenericError
	ExitTimeout        = ExitGenericError
	ExitNetwork        = ExitGenericError
	ExitPartialSuccess = ExitGenericError
)

// Failure kinds.
const (
	KindSuccess          = "success"
	KindGenericError     = "error"
	KindUsage            = "usage"
	KindNotFound         = "not_found"
	KindAuthOrPermission = "auth"
	KindConflict         = "conflict"
	KindRateLimit        = "rate_limit"
	KindTimeout          = "timeout"
	KindNetwork          = "network"
	KindPartialSuccess   = "partial"
	KindRemoteExecFailed = "remote_execution_failed"
)

// IsFailureKind reports whether kind classifies a non-success result.
func IsFailureKind(kind string) bool {
	switch kind {
	case KindGenericError, KindUsage, KindNotFound, KindAuthOrPermission, KindConflict,
		KindRateLimit, KindTimeout, KindNetwork, KindPartialSuccess, KindRemoteExecFailed:
		return true
	default:
		return false
	}
}

// ExitCodeForKind maps a detailed failure kind to the coarse shell exit code.
func ExitCodeForKind(kind string) int {
	switch kind {
	case KindSuccess:
		return ExitSuccess
	case KindUsage:
		return ExitUsage
	case KindAuthOrPermission:
		return ExitAuthOrPermission
	case KindRemoteExecFailed:
		return ExitRemoteExecFailed
	default:
		return ExitGenericError
	}
}
