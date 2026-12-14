package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process/processconnect"
	sdkcommand "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	instanceexec "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/exec"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const (
	execFailureFixtureEnv = "AGR_TEST_REMOTE_EXEC_FAILURE"
	execFixtureInstance   = "ins-exec-failure-fixture"
	execFixtureDomain     = "exec-fixture.invalid"
	execFixtureStdout     = "remote stdout\n"
	execFixtureStderr     = "remote stderr\n"
)

func TestExecRemoteFailure(t *testing.T) {
	for _, backend := range []string{"sdk", "override"} {
		for _, wantExit := range []int{1, 17} {
			for _, format := range []string{"text", "json"} {
				t.Run(fmt.Sprintf("%s/%s/exit-%d", backend, format, wantExit), func(t *testing.T) {
					exit, stdout, stderr := runObservedCLICapture(t, cliInvocation{
						args: commandArgs("instance.exec", execFixtureInstance, "-o", format, "--", "false"),
						env: append(slices.Clone(fakeCloudCredentials),
							execFailureFixtureEnv+"="+backend+":"+strconv.Itoa(wantExit),
							"AGR_DOMAIN="+execFixtureDomain,
						),
					})
					if exit != wantExit {
						t.Fatalf("exit=%d stdout=%q stderr=%q, want exit %d", exit, stdout, stderr, wantExit)
					}
					if format == "text" {
						wantStderr := "--- stderr ---\n" + execFixtureStderr
						if stdout != execFixtureStdout || stderr != wantStderr {
							t.Fatalf("stdout=%q stderr=%q, want %q and %q", stdout, stderr, execFixtureStdout, wantStderr)
						}
						return
					}
					var envelope struct {
						Command string
						Status  string
						Data    output.ExecData
						Failure *output.Failure
					}
					if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
						t.Fatalf("decode exec output: %v (stdout=%q, stderr=%q)", err, stdout, stderr)
					}
					if stderr != "" || envelope.Command != "instance.exec" || envelope.Status != "failed" ||
						envelope.Data.ExitCode != wantExit || envelope.Data.Stdout != execFixtureStdout || envelope.Data.Stderr != execFixtureStderr ||
						envelope.Failure == nil || envelope.Failure.Code != "REMOTE_COMMAND_FAILED" {
						t.Fatalf("stdout=%q stderr=%q, want a failed exec envelope preserving process output and exit code", stdout, stderr)
					}
				})
			}
		}
	}
}

func installExecFailureFixture(t *testing.T, fixture string) func() error {
	t.Helper()
	backend, rawExit, _ := strings.Cut(fixture, ":")
	exitCode, err := strconv.ParseInt(rawExit, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	if backend == "override" {
		return func() error {
			module := instanceexec.Module()
			build := module.Build
			module.Build = func(deps command.Deps) (command.Runtime, error) {
				deps.Sandbox = func(context.Context, string) (*sandbox.Clients, error) {
					return &sandbox.Clients{Commands: execFixtureOverride{exitCode: int32(exitCode)}}, nil
				}
				return build(deps)
			}
			registry := command.NewRegistry()
			registry.MustRegister(module)
			return cli.AttachCommandRegistry(registry)
		}
	}
	cache, err := token.NewCache()
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Set(execFixtureInstance, "fixture-token"); err != nil {
		t.Fatal(err)
	}
	_, handler := processconnect.NewProcessHandler(execFixtureProcess{exitCode: int32(exitCode)})
	// Exercise the SDK's real Connect client and response parser in memory.
	http.DefaultTransport = execFixtureTransport{handler: handler}
	return attachCommands
}

type execFixtureOverride struct {
	sandbox.Commands
	exitCode int32
}

func (f execFixtureOverride) Run(context.Context, string, *sdkcommand.ProcessConfig, *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	return &sdkcommand.Result{Stdout: []byte(execFixtureStdout), Stderr: []byte(execFixtureStderr), ExitCode: f.exitCode}, nil
}

type execFixtureProcess struct {
	processconnect.UnimplementedProcessHandler
	exitCode int32
}

func (p execFixtureProcess) Start(_ context.Context, _ *connect.Request[process.StartRequest], stream *connect.ServerStream[process.StartResponse]) error {
	for _, event := range []*process.ProcessEvent{
		{Event: &process.ProcessEvent_Start{Start: &process.ProcessEvent_StartEvent{Pid: 1}}},
		{Event: &process.ProcessEvent_Data{Data: &process.ProcessEvent_DataEvent{Output: &process.ProcessEvent_DataEvent_Stdout{Stdout: []byte(execFixtureStdout)}}}},
		{Event: &process.ProcessEvent_Data{Data: &process.ProcessEvent_DataEvent{Output: &process.ProcessEvent_DataEvent_Stderr{Stderr: []byte(execFixtureStderr)}}}},
		{Event: &process.ProcessEvent_End{End: &process.ProcessEvent_EndEvent{ExitCode: p.exitCode, Exited: true, Status: "exited"}}},
	} {
		if err := stream.Send(&process.StartResponse{Event: event}); err != nil {
			return err
		}
	}
	return nil
}

type execFixtureTransport struct {
	handler http.Handler
}

func (f execFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Hostname(), "."+execFixtureDomain) {
		return nil, fmt.Errorf("unexpected exec fixture request %s %s", req.Method, req.URL)
	}
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, req)
	return recorder.Result(), nil
}
