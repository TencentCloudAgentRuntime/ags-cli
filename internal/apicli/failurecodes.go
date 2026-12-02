package apicli

// FailureCodes returns every failure code this package can emit.
func FailureCodes() []string {
	return []string{
		"INVALID_JSON_FLAG", "INVALID_REQUEST_JSON", "MISSING_REQUIRED_ARG",
		"MISSING_REQUIRED_FLAG", "REQUEST_ARG_CONFLICT", "REQUEST_FLAG_CONFLICT",
	}
}
