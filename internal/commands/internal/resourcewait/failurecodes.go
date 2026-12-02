package resourcewait

// FailureCodes returns every failure code this package can emit, so command
// descriptors can declare the wait failures they actually reach.
func FailureCodes() []string {
	return []string{"WAIT_FAILED", "WAIT_PREEMPTED", "WAIT_TIMEOUT"}
}

// StatusFailureCodes returns the codes for wait policies whose Decide can
// report a failure without preemption, including get, update and delete.
// A Failed decision produces WAIT_FAILED, and exhausting the wait produces WAIT_TIMEOUT.
func StatusFailureCodes() []string {
	return []string{"WAIT_FAILED", "WAIT_TIMEOUT"}
}
