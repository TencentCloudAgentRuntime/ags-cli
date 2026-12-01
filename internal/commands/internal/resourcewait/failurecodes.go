package resourcewait

// FailureCodes returns every failure code this package can emit, so command
// descriptors can declare the wait failures they actually reach.
func FailureCodes() []string {
	return []string{"WAIT_FAILED", "WAIT_PREEMPTED", "WAIT_TIMEOUT"}
}
