package instance

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
)

func TestUpdateInstanceAndRendersText(t *testing.T) {
	cp := &fakeTransitionPlane{}
	runtime, err := transitionDef(resourcewait.OperationUpdate).Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-unit"},
		ArgValues: map[string]string{"instance-id": "ins-unit"},
		Flags: map[string]command.FlagValue{
			"timeout": {Name: "timeout", Type: command.FlagString, String: "10m", Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "UpdateSandboxInstance" || cp.request["InstanceId"] != "ins-unit" || cp.request["Timeout"] != "10m" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	assertInstanceEffect(t, result)
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "Instance updated: ins-unit") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestUpdateWaitsAfterUpdatingExactlyOnce(t *testing.T) {
	cp := &fakeTransitionPlane{status: "RUNNING"}
	runtime, err := transitionDef(resourcewait.OperationUpdate).Build(command.Deps{ControlPlane: cp, Instances: cp, Wait: &resourcewait.Options{Interval: 50 * time.Millisecond, Timeout: 10 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-unit"},
		ArgValues: map[string]string{"instance-id": "ins-unit"},
		Flags: map[string]command.FlagValue{
			"timeout": {Name: "timeout", Type: command.FlagString, String: "10m", Changed: true},
			"wait":    {Name: "wait", Type: command.FlagBool, Bool: true},
		},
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
