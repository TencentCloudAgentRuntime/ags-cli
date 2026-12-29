package output

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"

func RemoteCodeFailure() *Failure {
	return &Failure{Code: string(failure.RemoteCodeFailed), Kind: KindRemoteExecFailed, Message: "remote code execution failed", Hint: "Inspect Data.Error in -o json ", Retryable: false}
}

func RemoteCommandFailure() *Failure {
	return &Failure{Code: string(failure.RemoteCommandFailed), Kind: KindRemoteExecFailed, Message: "remote command failed", Hint: "Inspect Data.ExitCode, Data.Stdout, and Data.Stderr in -o json ", Retryable: false}
}
