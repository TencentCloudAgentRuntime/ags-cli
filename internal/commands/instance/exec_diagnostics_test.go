package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	sdkcommand "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
)

func TestExecNDJSONConnectionFailureRetainsCause(t *testing.T) {
	// A file in place of HOME makes token-cache creation fail locally before any
	// cloud client is constructed, exercising the real connection failure path.
	home := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(home, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ios, _, stdout, _ := iostreams.Test()
	result, err := runExecStreamNDJSON(t.Context(), command.Deps{IO: ios, Sandbox: sandbox.ConnectWithCache}, execOptions{}, &overlay.ResolvedOverlay{}, "ins-test", "true", nil)
	if err != nil || result == nil || !result.StreamDone || result.ExitCode != 1 {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	var pathErr *os.PathError
	if !errors.As(result.Cause, &pathErr) {
		t.Fatalf("lost filesystem cause: %v", result.Cause)
	}
	lines := bytes.Split(bytes.TrimSpace(stdout.Bytes()), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("stream=%s", stdout)
	}
	got := client.ClassifyError(result.Cause)
	if got.Failure.Details["Stage"] != "remote_connect" || got.Failure.Details["InstanceId"] != "ins-test" {
		t.Fatalf("missing connection context: %#v", got.Failure)
	}
	for i, line := range lines {
		var event output.NDJSONEvent
		if json.Unmarshal(line, &event) != nil || event.Type != []string{"started", "failed"}[i] {
			t.Fatalf("event=%s", line)
		}
	}
}

type failingExecDataPlane struct {
	fakeExecDataPlane
	cause error
}

func (f *failingExecDataPlane) Run(context.Context, string, *sdkcommand.ProcessConfig, *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	return &sdkcommand.Result{Stdout: []byte("remote stdout"), Stderr: []byte("remote stderr"), ExitCode: 17}, f.cause
}
func TestExecutionErrorVersusRemoteExit(t *testing.T) {
	setupConfig(t)
	for _, cause := range []error{context.DeadlineExceeded, nil} {
		dp := &failingExecDataPlane{cause: cause}

		runtime, err := execDef().Build(command.Deps{Sandbox: func(context.Context, string) (*sandbox.Clients, error) { return &sandbox.Clients{Commands: dp}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		result, err := runtime.Handler.Run(t.Context(), command.Request{Args: []string{"ins-test", "true"}, DashPos: 1})

		if cause != nil {
			got := client.ClassifyError(err)
			if got == nil || !errors.Is(got, cause) || got.Failure.Code != "TIMEOUT" || got.Failure.Details["Stage"] != "remote_execute" || got.Failure.Details["Operation"] != "exec" {
				t.Fatalf("execution context lost: %#v, %v", got, err)
			}
		} else {
			if err != nil || result == nil || result.ExitCode != 17 {
				t.Fatalf("business exit changed: %#v %v", result, err)
			}
			data := result.Data.(*output.ExecData)
			if data.Stdout != "remote stdout" || data.Stderr != "remote stderr" || data.ExitCode != 17 {
				t.Fatalf("business data changed: %#v", data)
			}
		}
	}
}
