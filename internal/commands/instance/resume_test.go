package instance

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestResumeInstanceAndRendersText(t *testing.T) {
	cp := &fakeTransitionPlane{}
	runtime, err := transitionDef(resourcewait.OperationResume).Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-unit"},
		ArgValues: map[string]string{"instance-id": "ins-unit"},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "ResumeSandboxInstance" || cp.request["InstanceId"] != "ins-unit" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	assertInstanceEffect(t, result)
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "Instance resumed: ins-unit") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestResumeWaitsAfterResumingExactlyOnce(t *testing.T) {
	cp := &fakeTransitionPlane{status: "RUNNING"}
	runtime, err := transitionDef(resourcewait.OperationResume).Build(command.Deps{ControlPlane: cp, Instances: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-unit"},
		ArgValues: map[string]string{"instance-id": "ins-unit"},
		Flags:     map[string]command.FlagValue{"wait": {Name: "wait", Type: command.FlagBool, Bool: true}},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cp.calls != 1 || cp.getCalls != 1 {
		t.Fatalf("Call = %d, GetInstance = %d", cp.calls, cp.getCalls)
	}
	assertInstanceEffect(t, result)
	if result.Data.(map[string]any)["Status"] != "RUNNING" {
		t.Fatalf("result = %#v", result.Data)
	}
}

func TestResumeWaitReportsConcurrentStopAsPreempted(t *testing.T) {
	cp := &fakeTransitionPlane{status: "STOPPED"}
	runtime, err := transitionDef(resourcewait.OperationResume).Build(command.Deps{ControlPlane: cp, Instances: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-unit"},
		ArgValues: map[string]string{"instance-id": "ins-unit"},
		Flags:     map[string]command.FlagValue{"wait": {Name: "wait", Type: command.FlagBool, Bool: true}},
	})
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "WAIT_PREEMPTED" {
		t.Fatalf("error = %#v, want WAIT_PREEMPTED", err)
	}
	if cp.calls != 1 || cp.getCalls != 1 {
		t.Fatalf("Call = %d, GetInstance = %d", cp.calls, cp.getCalls)
	}
}
