package instance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	toolcode "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/code"
	sdkcommand "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type failingExecution struct {
	sandbox.Commands
	err      error
	exitCode int32
}

func (f failingExecution) Run(context.Context, string, *sdkcommand.ProcessConfig, *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	return &sdkcommand.Result{ExitCode: f.exitCode, Stdout: []byte("partial output")}, f.err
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
				dp := failingExecution{err: cause, exitCode: 7}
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

func TestInvocationExecutionFailures(t *testing.T) {
	setupConfig(t)
	for _, def := range []command.Def{execDef(), codeRunDef()} {
		for _, mode := range []string{"json", "text", "ndjson", "ndjson-auth", "ndjson-timeout"} {
			t.Run(def.Spec.ID+"/"+mode, func(t *testing.T) {
				streams, _, stdout, stderr := iostreams.Test()
				format, reason, _ := strings.Cut(mode, "-")
				req := command.Request{Args: []string{"ins-test"}, Flags: map[string]command.FlagValue{"stream": {Bool: format != "json"}}}
				wantCode, wantExit := "REMOTE_COMMAND_FAILED", 1
				if def.Spec.ID == "instance.exec" {
					req.Args = append(req.Args, "false")
					req.DashPos = 1
				} else {
					req.Flags["code"] = command.FlagValue{String: "raise Exception()"}
					req.Flags["language"] = command.FlagValue{String: "python"}
					wantCode, wantExit = "REMOTE_CODE_FAILED", output.ExitRemoteExecFailed
				}
				dp := failingExecution{exitCode: 1}
				if reason == "auth" {
					wantCode, wantExit = "MISSING_CLOUD_CREDENTIALS", output.ExitAuthOrPermission
				}
				if reason == "timeout" {
					wantCode, wantExit = "TIMEOUT", output.ExitTimeout
					dp.err = context.DeadlineExceeded
				}
				classifications := 0
				got := invocation.Run(t.Context(), def, req, invocation.Options{
					IO: streams, Config: config.Snapshot(), Globals: command.Globals{Output: format, IsJSON: format == "json", IsNDJSON: format == "ndjson"},
					Override: func(d *command.Deps) {
						d.ClassifyError = func(err error) *output.CLIError {
							classifications++
							return output.ClassifyError(err)
						}
						d.Sandbox = func(context.Context, string) (*sandbox.Clients, error) {
							if reason == "auth" {
								return nil, output.NewAuthError(wantCode, "denied", "")
							}
							return &sandbox.Clients{Commands: dp, Code: dp}, nil
						}
					},
				})
				if reason != "" && classifications != 1 {
					t.Errorf("classified a single stream error %d times", classifications)
				}
				if got.ExitCode != wantExit || got.Envelope.Status != "failed" || got.Envelope.Failure == nil || got.Envelope.Failure.Code != wantCode ||
					got.Result == nil || got.Result.Failure == nil || got.Result.Failure.Code != wantCode || got.Result.StreamDone != (format != "json") || (got.Result.Cause != nil) != (reason != "") {
					t.Fatalf("result=%+v envelope=%+v", got.Result, got.Envelope)
				}
				if format == "ndjson" {
					decoder := json.NewDecoder(stdout)
					var first, last, extra output.NDJSONEvent
					if decoder.Decode(&first) != nil || first.Type != "started" || decoder.Decode(&last) != nil || last.Type != "failed" || last.Failure == nil || last.Failure.Code != wantCode || !errors.Is(decoder.Decode(&extra), io.EOF) || stderr.Len() != 0 {
						t.Fatalf("unexpected stream: first=%+v last=%+v extra=%+v stderr=%q", first, last, extra, stderr)
					}
				} else if stdout.Len() != 0 || (stderr.Len() != 0) != (format == "text" && def.Spec.ID == "instance.code.run") {
					t.Fatalf("unexpected output: %q %q", stdout, stderr)
				}
			})
		}
	}
}
