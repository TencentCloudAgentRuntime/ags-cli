package parsers

// FailureCodes returns every failure code this package can emit.
func FailureCodes() []string {
	return []string{"INVALID_JSON_FLAG", "INVALID_POSITIONAL_ARG", "INVALID_REQUEST_INPUT"}
}
