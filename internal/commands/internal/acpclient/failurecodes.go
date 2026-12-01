//go:build preview

package acpclient

// FailureCodes returns every failure code this package can emit, so command
// descriptors can declare the data-plane failures they actually reach.
func FailureCodes() []string {
	return []string{"ACP_AUTH_FAILED", "ACP_HTTP_ERROR", "ACP_UNAVAILABLE", "ACP_UNREACHABLE"}
}
