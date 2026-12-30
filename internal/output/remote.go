package output

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"

func RemoteCodeFailure() *Failure {
	return NewFailure(failure.RemoteCodeFailed, "remote code execution failed", "Inspect Data.Error in -o json ")
}

func RemoteCommandFailure() *Failure {
	return NewFailure(failure.RemoteCommandFailed, "remote command failed", "Inspect Data.ExitCode, Data.Stdout, and Data.Stderr in -o json ")
}
