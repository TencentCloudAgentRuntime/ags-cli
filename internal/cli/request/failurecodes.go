// Package request contains shared helpers for the CLI --request input mode.
package request

// FailureCodes returns every failure code this package can emit.
func FailureCodes() []string {
	return []string{"INVALID_JSON_FLAG", "INVALID_REQUEST_INPUT", "INVALID_REQUEST_JSON", "REQUEST_ARG_CONFLICT"}
}
