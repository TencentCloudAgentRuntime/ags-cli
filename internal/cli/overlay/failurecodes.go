package overlay

// FailureCodes returns every failure code this package can emit, so command
// descriptors can declare the shared workflow failures they actually reach.
func FailureCodes() []string {
	return []string{"CONFLICTING_FLAGS", "INVALID_CLEANUP", "MISSING_INSTANCE", "MISSING_REQUIRED_FLAG"}
}
