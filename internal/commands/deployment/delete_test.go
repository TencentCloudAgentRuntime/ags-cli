package deployment

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
)

var errDeploymentNotFound = errors.New("ResourceNotFound.Deployment")

type getResult struct {
	deployment apivalue.Object
	err        error
}

type fakeDeleteControlPlane struct {
	callAction  string
	callRequest map[string]any
	response    apivalue.Object
	gets        []getResult
	getCalls    int
}

func (f *fakeDeleteControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.callAction, f.callRequest = action, request
	if f.response == nil {
		f.response = apivalue.Object{}
	}
	return f.response, nil
}

func (f *fakeDeleteControlPlane) GetDeployment(_ context.Context, _ string) (apivalue.Object, error) {
	index := f.getCalls
	f.getCalls++
	if index >= len(f.gets) {
		index = len(f.gets) - 1
	}
	if resourceErr := f.gets[index].err; resourceErr != nil {
		return nil, resourceErr
	}
	return f.gets[index].deployment, nil
}

func (f *fakeDeleteControlPlane) IsDeploymentNotFound(err error) bool {
	return errors.Is(err, errDeploymentNotFound)
}

func TestDeleteUsesSharedOptionalWaitFlag(t *testing.T) {
	module := deleteDef()
	waitIndex := slices.IndexFunc(module.Spec.Flags, func(flag command.FlagSpec) bool { return flag.Name == "wait" })
	timeoutIndex := slices.IndexFunc(module.Spec.Flags, func(flag command.FlagSpec) bool { return flag.Name == "timeout" })
	if waitIndex < 0 || module.Spec.Flags[waitIndex].Default != nil {
		t.Fatalf("wait flag = %#v, want opt-in shared flag", module.Spec.Flags)
	}
	if timeoutIndex >= 0 {
		t.Fatalf("timeout flag = %#v, want shared internal timing", module.Spec.Flags)
	}
	if module.API == nil || slices.ContainsFunc(module.API.CommandSpec().Flags, func(flag command.FlagSpec) bool {
		return flag.Name == "wait"
	}) {
		t.Fatal("workflow flags leaked into generated descriptor")
	}
}

func TestDeleteWaitsUntilExactDeploymentNotFound(t *testing.T) {
	deleting := "DELETING"
	cp := &fakeDeleteControlPlane{gets: []getResult{
		{deployment: apivalue.Object{"Status": deleting}},
		{err: errDeploymentNotFound},
	}}
	runtime := buildDeleteRuntime(t, cp)
	result, err := runtime.Handler.Run(context.Background(), deleteRequest(map[string]command.FlagValue{
		"wait": {Name: "wait", Type: command.FlagBool, Bool: true, Changed: true},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cp.callAction != "DeleteDeployment" || cp.callRequest["DeploymentId"] != "dpl-a1b2c3d4" || cp.getCalls != 2 {
		t.Fatalf("action=%q request=%#v getCalls=%d", cp.callAction, cp.callRequest, cp.getCalls)
	}
	var text bytes.Buffer
	result.Text(&text)
	if text.String() != "Deployment deleted: dpl-a1b2c3d4\n" {
		t.Fatalf("text = %q", text.String())
	}
	if !reflect.DeepEqual(result.Data, cp.response) {
		t.Fatal("delete JSON response was not preserved")
	}
}

func TestDeleteReturnsAfterDeleteRequestByDefault(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime := buildDeleteRuntime(t, cp)
	result, err := runtime.Handler.Run(context.Background(), deleteRequest(nil))
	if err != nil || cp.getCalls != 0 {
		t.Fatalf("error=%v getCalls=%d", err, cp.getCalls)
	}
	var text bytes.Buffer
	result.Text(&text)
	if text.String() != "Deployment deletion requested: dpl-a1b2c3d4\n" {
		t.Fatalf("text = %q", text.String())
	}
}

func TestDeleteSurfacesDeleteFailedStatusReason(t *testing.T) {
	status, reason := "DELETE_FAILED", "ProviderError: sandbox cleanup failed"
	cp := &fakeDeleteControlPlane{gets: []getResult{{deployment: apivalue.Object{"Status": status, "StatusReason": reason}}}}
	runtime := buildDeleteRuntime(t, cp)
	_, err := runtime.Handler.Run(context.Background(), deleteRequest(map[string]command.FlagValue{
		"wait": {Name: "wait", Type: command.FlagBool, Bool: true, Changed: true},
	}))
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("error = %v, want status reason", err)
	}
}

func TestDeleteUsesSharedPollingErrorSemantics(t *testing.T) {
	pollError := errors.New("describe failed")
	cp := &fakeDeleteControlPlane{gets: []getResult{{err: pollError}, {err: errDeploymentNotFound}}}
	runtime := buildDeleteRuntime(t, cp)
	_, err := runtime.Handler.Run(context.Background(), deleteRequest(map[string]command.FlagValue{
		"wait": {Name: "wait", Type: command.FlagBool, Bool: true, Changed: true},
	}))
	if err == nil || !errors.Is(err, pollError) {
		t.Fatalf("error = %v, want polling error", err)
	}
	if cp.getCalls != 1 {
		t.Fatalf("getCalls = %d, want 1", cp.getCalls)
	}
}

func buildDeleteRuntime(t *testing.T, cp *fakeDeleteControlPlane) command.Runtime {
	t.Helper()
	runtime, err := deleteDef().Build(command.Deps{ControlPlane: cp, DeploymentWait: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 100 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	return runtime
}

func deleteRequest(flags map[string]command.FlagValue) command.Request {
	if flags == nil {
		flags = map[string]command.FlagValue{}
	}
	return command.Request{ArgValues: map[string]string{"deployment-id": "dpl-a1b2c3d4"}, Flags: flags}
}
