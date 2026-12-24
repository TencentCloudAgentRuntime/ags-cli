package instance

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type fakeTransitionPlane struct {
	action   string
	request  map[string]any
	calls    int
	getCalls int
	status   string
	statuses []string
}

func (f *fakeTransitionPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	f.calls++
	return apivalue.Object{}, nil
}

func (f *fakeTransitionPlane) GetInstance(_ context.Context, instanceID string) (apivalue.Object, error) {
	status := f.status
	if len(f.statuses) > 0 {
		index := f.getCalls
		if index >= len(f.statuses) {
			index = len(f.statuses) - 1
		}
		status = f.statuses[index]
	}
	f.getCalls++
	return apivalue.Object{"InstanceId": instanceID, "Status": status}, nil
}

func TestPauseInstanceAndRendersText(t *testing.T) {
	cp := &fakeTransitionPlane{}
	runtime, err := transitionDef(resourcewait.OperationPause).Build(command.Deps{ControlPlane: cp})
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
	if cp.action != "PauseSandboxInstance" || cp.request["InstanceId"] != "ins-unit" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	assertInstanceEffect(t, result)
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "Pause requested: ins-unit") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestPauseWaitsThroughStaleRunningAfterPausingExactlyOnce(t *testing.T) {
	cp := &fakeTransitionPlane{statuses: []string{"RUNNING", "PAUSING", "PAUSED"}}
	runtime, err := transitionDef(resourcewait.OperationPause).Build(command.Deps{ControlPlane: cp, Instances: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}})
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
	if cp.calls != 1 || cp.getCalls != 3 {
		t.Fatalf("Call = %d, GetInstance = %d", cp.calls, cp.getCalls)
	}
	assertInstanceEffect(t, result)
	if result.Data.(map[string]any)["Status"] != "PAUSED" {
		t.Fatalf("result = %#v", result.Data)
	}
}

func TestPauseWaitReportsBackendRollbackToRunning(t *testing.T) {
	cp := &fakeTransitionPlane{statuses: []string{"PAUSING", "RUNNING"}}
	runtime, err := transitionDef(resourcewait.OperationPause).Build(command.Deps{ControlPlane: cp, Instances: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-unit"},
		ArgValues: map[string]string{"instance-id": "ins-unit"},
		Flags:     map[string]command.FlagValue{"wait": {Name: "wait", Type: command.FlagBool, Bool: true}},
	})
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "WAIT_FAILED" {
		t.Fatalf("error = %#v, want WAIT_FAILED", err)
	}
	if cp.calls != 1 || cp.getCalls != 2 {
		t.Fatalf("Call = %d, GetInstance = %d", cp.calls, cp.getCalls)
	}
}

func assertInstanceEffect(t *testing.T, result *command.Result) {
	t.Helper()
	want := output.Effect{Kind: "update", Resource: "instance", Id: "ins-unit"}
	if len(result.Effects) != 1 || result.Effects[0] != want {
		t.Fatalf("effects = %+v, want %+v", result.Effects, want)
	}
}

func TestTransitionRequiresGetterBeforeMutation(t *testing.T) {
	cp := &fakeTransitionPlane{}
	rt, err := transitionDef(resourcewait.OperationPause).Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rt.Handler.Run(t.Context(), command.Request{
		ArgValues: map[string]string{"instance-id": "ins-unit"},
		Flags:     map[string]command.FlagValue{"wait": {Bool: true}},
	})
	if err == nil || !strings.Contains(err.Error(), "GetInstance") || cp.calls != 0 {
		t.Fatalf("calls=%d err=%v", cp.calls, err)
	}
}
