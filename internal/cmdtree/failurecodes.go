package cmdtree

// FailureCodes returns every failure code this package can emit when it
// projects registry metadata into Cobra commands.
func FailureCodes() []string {
	return []string{"COMMAND_FAILED", "CONFLICTING_FLAGS", "MISSING_REQUIRED_ARG"}
}
