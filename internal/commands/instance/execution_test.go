package instance

import (
	"context"
	"errors"
	"strings"
	"testing"

	toolcode "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/code"
	sdkcommand "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type failingExecution struct {
	sandbox.Commands
	err error
}

func (f failingExecution) Run(context.Context, string, *sdkcommand.ProcessConfig, *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	return &sdkcommand.Result{ExitCode: 7, Stdout: []byte("partial output")}, f.err
}

func (f failingExecution) RunCode(context.Context, string, *toolcode.RunCodeConfig, *toolcode.OnOutputConfig) (*toolcode.Execution, error) {
	return &toolcode.Execution{Error: &toolcode.ExecutionError{Value: "exception"}}, f.err
}

func TestExecutionFailureWithFailedCleanup(t *testing.T) {
	setupConfig(t)
	for _, def := range []command.Def{execDef(), codeRunDef()} {
		for _, tc := range []struct {
			name  string
			cause error
		}{{"transport", context.DeadlineExceeded}, {"remote", nil}} {
			cause := tc.cause
			t.Run(def.Spec.ID+"/"+tc.name, func(t *testing.T) {
				streams, _, _, stderr := iostreams.Test()
				dp := failingExecution{err: cause}
				runtime, err := def.Build(command.Deps{
					IO:            streams,
					OverlayCreate: func(context.Context, string, string) (string, error) { return "ins-test", nil },
					OverlayDelete: func(context.Context, string) error {
						return output.NewAuthError("UnauthorizedOperation", "cleanup denied", "")
					},
					Sandbox: func(context.Context, string) (*sandbox.Clients, error) {
						return &sandbox.Clients{Commands: dp, Code: dp}, nil
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				req := command.Request{Flags: map[string]command.FlagValue{"create-temp-instance": {Bool: true}, "tool-id": {String: "sdt-test"}}}
				if def.Spec.ID == "instance.exec" {
					req.Args = []string{"false"}
				} else {
					req.Flags["code"] = command.FlagValue{String: "raise Exception()"}
					req.Flags["language"] = command.FlagValue{String: "python"}
				}
				res, err := runtime.Handler.Run(t.Context(), req)
				if err != nil || res == nil || res.Failure == nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "cleanup denied") || !strings.Contains(stderr.String(), "cleanup denied") {
					t.Fatalf("result=%+v err=%v stderr=%q", res, err, stderr)
				}
				if cause != nil {
					f := res.Failure
					if !errors.Is(res.Cause, cause) || res.ExitCode != output.ExitTimeout || f.Code != "TIMEOUT" || f.Kind != output.KindTimeout || !f.Retryable || f.Hint == "" || f.Fix == "" || f.Details["InstanceId"] != "ins-test" || f.Details["Stage"] != "remote_execute" {
						t.Fatalf("lost transport failure: %+v %+v", res, f)
					}
				} else if def.Spec.ID == "instance.exec" {
					if res.ExitCode != 7 || res.Failure.Code != "REMOTE_COMMAND_FAILED" || res.Data.(*output.ExecData).Stdout != "partial output" {
						t.Fatalf("lost command result: %+v", res)
					}
				} else if res.ExitCode != output.ExitRemoteExecFailed || res.Failure.Code != "REMOTE_CODE_FAILED" || res.Data.(*output.CodeRunData).Error == nil {
					t.Fatalf("lost code result: %+v", res)
				}
			})
		}
	}
}
