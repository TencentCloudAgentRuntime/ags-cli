package resourcewait

// FailureCodes returns every failure code this package can emit, so command
// descriptors can declare the wait failures they actually reach.
func FailureCodes() []string {
	return []string{"WAIT_FAILED", "WAIT_PREEMPTED", "WAIT_TIMEOUT"}
}

// StatusFailureCodes are the codes a wait policy that cannot preempt its
// operation can propagate: only a policy that treats an observed status as
// preempted (see wait.go) reaches WAIT_PREEMPTED, and a delete policy never
// fails on an observed status at all.
func StatusFailureCodes() []string {
	return []string{"WAIT_FAILED", "WAIT_TIMEOUT"}
}

// TimeoutOnlyFailureCodes are the codes a delete wait policy can propagate.
func TimeoutOnlyFailureCodes() []string {
	return []string{"WAIT_TIMEOUT"}
}
