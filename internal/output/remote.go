package output

func RemoteCodeFailure() *Failure {
	return &Failure{Code: "REMOTE_CODE_FAILED", Kind: KindRemoteExecFailed, Message: "remote code execution failed", Hint: "Inspect Data.Error in -o json ", Retryable: false}
}

func RemoteCommandFailure() *Failure {
	return &Failure{Code: "REMOTE_COMMAND_FAILED", Kind: KindRemoteExecFailed, Message: "remote command failed", Hint: "Inspect Data.ExitCode, Data.Stdout, and Data.Stderr in -o json ", Retryable: false}
}
