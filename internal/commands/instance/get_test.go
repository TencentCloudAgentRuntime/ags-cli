package instance

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
)

func TestGetDescriptor(t *testing.T) {
	module := getDef()
	spec := module.Spec
	if spec.ID != "instance.get" || spec.Output.DataType != "Instance" {
		t.Fatalf("spec = %#v", spec)
	}
	if !spec.SupportsJSON {
		t.Fatalf("get should support JSON")
	}
	if !hasFlag(spec.Flags, "wait") {
		t.Fatalf("flags = %#v, want --wait", spec.Flags)
	}
}

func TestGetInstance(t *testing.T) {
	id := "ins-unit"
	toolID := "sdt-unit"
	toolName := "unit-tool"
	status := "RUNNING"
	created := "2026-05-21T10:00:00Z"
	updated := "2026-05-21T10:05:00Z"
	expires := "2026-05-21T11:00:00Z"
	stopReason := "manual"
	networkMode := "PUBLIC"
	authMode := "TOKEN"
	timeout := uint64(300)
	mountName := "workspace"
	mountPath := "/workspace"
	subPath := "src"
	readOnly := true
	cp := &fakeGetControlPlane{instance: apivalue.Object{
		"InstanceId":     id,
		"ToolId":         toolID,
		"ToolName":       toolName,
		"Status":         status,
		"CreateTime":     created,
		"UpdateTime":     updated,
		"ExpiresAt":      expires,
		"StopReason":     stopReason,
		"NetworkMode":    networkMode,
		"AuthMode":       authMode,
		"TimeoutSeconds": timeout,
		"MountOptions": []apivalue.Object{{
			"Name":      mountName,
			"MountPath": mountPath,
			"SubPath":   subPath,
			"ReadOnly":  readOnly,
		}},
	}}
	runtime, err := getDef().Build(command.Deps{Instances: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{id},
		ArgValues: map[string]string{"instance-id": id},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.instanceID != id {
		t.Fatalf("instanceID = %q, want %q", cp.instanceID, id)
	}
	data := result.Data.(map[string]any)
	if data["InstanceId"] != id || data["TimeoutSeconds"] != timeout {
		t.Fatalf("data = %#v", data)
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "ToolName:") || !strings.Contains(text.String(), toolName) {
		t.Fatalf("text = %q", text.String())
	}
	if !strings.Contains(text.String(), "MountOptions:") || !strings.Contains(text.String(), "ReadOnly:  true") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestGetRequiresControlPlane(t *testing.T) {
	_, err := getDef().Build(command.Deps{})
	if err == nil || !strings.Contains(err.Error(), "command.Deps.Instances") {
		t.Fatalf("error = %v, want missing control plane", err)
	}
}

func TestGetRejectsMissingInstanceID(t *testing.T) {
	runtime, err := getDef().Build(command.Deps{Instances: &fakeGetControlPlane{}})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{})
	if err == nil || !strings.Contains(err.Error(), "missing instance id") {
		t.Fatalf("error = %v, want missing instance id", err)
	}
}

type fakeGetControlPlane struct {
	instanceID string
	instance   apivalue.Object
	instances  []apivalue.Object
	calls      int
}

func (f *fakeGetControlPlane) GetInstance(_ context.Context, instanceID string) (apivalue.Object, error) {
	f.instanceID = instanceID
	f.calls++
	if len(f.instances) > 0 {
		index := f.calls - 1
		if index >= len(f.instances) {
			index = len(f.instances) - 1
		}
		return f.instances[index], nil
	}
	return f.instance, nil
}

func TestGetWaitsForInstanceTerminalState(t *testing.T) {
	starting := "STARTING"
	running := "RUNNING"
	cp := &fakeGetControlPlane{instances: []apivalue.Object{
		{"Status": starting},
		{"Status": running},
	}}
	runtime, err := getDef().Build(command.Deps{
		Instances: cp,
		Wait: &resourcewait.Options{
			Interval: time.Millisecond,
			Timeout:  50 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-unit"},
		Flags: map[string]command.FlagValue{
			"wait": {Name: "wait", Type: command.FlagBool, Bool: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.calls != 2 {
		t.Fatalf("GetInstance calls = %d, want 2", cp.calls)
	}
	if result.Data.(map[string]any)["Status"] != running {
		t.Fatalf("data = %#v", result.Data)
	}
}

func TestFormatTimeout(t *testing.T) {
	for _, tc := range []struct {
		seconds uint64
		want    string
	}{
		{seconds: 7200, want: "2h"},
		{seconds: 300, want: "5m"},
		{seconds: 45, want: "45s"},
	} {
		if got := formatTimeout(tc.seconds); got != tc.want {
			t.Fatalf("Timeout(%d) = %q, want %q", tc.seconds, got, tc.want)
		}
	}
}

func TestFormatMountOptionsDetailDefaults(t *testing.T) {
	name := "workspace"
	detail := mountOptionsDetail([]apivalue.Object{{"Name": name}})
	if !strings.Contains(detail, "MountPath: (default)") || !strings.Contains(detail, "ReadOnly:  (default)") {
		t.Fatalf("detail = %q", detail)
	}
	if got := mountOptionsDetail(nil); got != "" {
		t.Fatalf("empty detail = %q", got)
	}
}
