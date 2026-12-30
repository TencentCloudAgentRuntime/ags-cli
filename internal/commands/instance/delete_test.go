package instance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestDeleteAddsWaitWithoutChangingAPIBinding(t *testing.T) {
	module := deleteDef()
	if module.API == nil {
		t.Fatalf("mixed module missing generated descriptor snapshot")
	}
	if module.API.Spec.ID != "instance.delete" {
		t.Fatalf("generated id = %q", module.API.Spec.ID)
	}
	if got := module.API.Spec.Path; len(got) != 2 || got[0] != "instance" || got[1] != "delete" {
		t.Fatalf("generated path = %#v", got)
	}
	api := module.API
	if api.Action != "StopSandboxInstance" {
		t.Fatalf("API action = %q, want StopSandboxInstance", api.Action)
	}
	if api.RequestType != "StopSandboxInstanceRequest" {
		t.Fatalf("request type = %q", api.RequestType)
	}
	if api.ResponseType != "StopSandboxInstanceResponse" {
		t.Fatalf("response type = %q", api.ResponseType)
	}
	if !hasFlag(module.Spec.Flags, "ignore-not-found") {
		t.Fatalf("final spec missing --ignore-not-found")
	}
	if !hasFlag(module.Spec.Flags, "wait") {
		t.Fatalf("final spec missing --wait")
	}
	if hasFlag(module.API.CommandSpec().Flags, "wait") {
		t.Fatalf("generated API descriptor must not include workflow --wait")
	}
}

func (cp *fakeDeleteControlPlane) nonInteractiveDeps() command.Deps {
	return command.Deps{Globals: command.Globals{NonInteractive: true}, InstanceDeletion: cp, Instances: cp, NotFound: cp}
}

func TestDeleteSupportsMultiDeleteWorkflow(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(cp.nonInteractiveDeps())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-a", "ins-b"},
		Flags: map[string]command.FlagValue{
			"ignore-not-found": {Name: "ignore-not-found", Type: command.FlagBool},
			"request":          {Name: "request", Type: command.FlagString},
		},
		ArgValues: map[string]string{"instance-id": "ins-a"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	summary, ok := result.Data.(map[string]any)
	if !ok {
		t.Fatalf("summary type = %T", result.Data)
	}
	if summary["Deleted"] != 2 || summary["Failed"] != 0 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestDeleteIgnoreNotFoundTreatsMissingAsAlreadyAbsent(t *testing.T) {
	cp := &fakeDeleteControlPlane{notFound: map[string]bool{"ins-missing": true}}
	runtime, err := deleteDef().Build(cp.nonInteractiveDeps())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-missing"},
		Flags: map[string]command.FlagValue{
			"ignore-not-found": {Name: "ignore-not-found", Type: command.FlagBool, Changed: true, Bool: true},
			"request":          {Name: "request", Type: command.FlagString},
		},
		ArgValues: map[string]string{"instance-id": "ins-missing"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	summary := result.Data.(map[string]any)
	absent := summary["AlreadyAbsent"].([]string)
	if len(absent) != 1 || absent[0] != "ins-missing" {
		t.Fatalf("summary = %#v", summary)
	}
	if summary["Deleted"] != 0 || summary["Failed"] != 0 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestDeletePartialFailure(t *testing.T) {
	cp := &fakeDeleteControlPlane{fail: map[string]error{"ins-b": errors.New("boom")}}
	runtime, err := deleteDef().Build(cp.nonInteractiveDeps())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-a", "ins-b"},
		Flags: map[string]command.FlagValue{
			"ignore-not-found": {Name: "ignore-not-found", Type: command.FlagBool},
			"request":          {Name: "request", Type: command.FlagString},
		},
		ArgValues: map[string]string{"instance-id": "ins-a"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.ExitCode != output.ExitPartialSuccess || result.Failure == nil {
		t.Fatalf("result = %#v", result)
	}
	summary := result.Data.(map[string]any)
	failed := summary["FailedIds"].([]string)
	if summary["Deleted"] != 1 || summary["Failed"] != 1 || failed[0] != "ins-b" {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestSummaryDataReturnsCopies(t *testing.T) {
	summary := Summary{
		Deleted:       1,
		Failed:        1,
		FailedIDs:     []string{"ins-failed"},
		AlreadyAbsent: []string{"ins-missing"},
	}
	data := summary.Data()
	failed := data["FailedIds"].([]string)
	absent := data["AlreadyAbsent"].([]string)
	failed[0] = "mutated"
	absent[0] = "mutated"
	if summary.FailedIDs[0] != "ins-failed" || summary.AlreadyAbsent[0] != "ins-missing" {
		t.Fatalf("Data leaked backing slices: %#v", summary)
	}
}

func TestDeleteRequiresControlPlane(t *testing.T) {
	_, err := deleteDef().Build(command.Deps{})
	if err == nil {
		t.Fatalf("expected missing control plane error")
	}
}

func TestDeleteRequestDeletesSingleInstance(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(cp.nonInteractiveDeps())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-a"},
		ArgValues: map[string]string{"instance-id": "ins-a"},
		Flags: map[string]command.FlagValue{
			"request":          {Name: "request", Type: command.FlagString, String: `{}`, Changed: true},
			"ignore-not-found": {Name: "ignore-not-found", Type: command.FlagBool},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	summary := result.Data.(map[string]any)
	if summary["Deleted"] != 1 || summary["Failed"] != 0 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestDeleteRejectsRequestWithMultipleInstances(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(command.Deps{InstanceDeletion: cp, Instances: cp, NotFound: cp})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-a", "ins-b"},
		ArgValues: map[string]string{"instance-id": "ins-a"},
		Flags: map[string]command.FlagValue{
			"request": {Name: "request", Type: command.FlagString, String: `{}`, Changed: true},
		},
	})
	if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != "REQUEST_FLAG_CONFLICT" {
		t.Fatalf("error = %#v, want REQUEST_FLAG_CONFLICT", err)
	}
}

func TestIsNotFoundWithoutClassifier(t *testing.T) {
	if isNotFound(nil, output.NewError(failure.InstanceNotFound, "missing", "hint")) {
		t.Fatalf("isNotFound should require a classifier")
	}
}

func hasFlag(flags []command.FlagSpec, name string) bool {
	for _, flag := range flags {
		if flag.Name == name {
			return true
		}
	}
	return false
}

type fakeDeleteControlPlane struct {
	deleted  []string
	fail     map[string]error
	notFound map[string]bool
	statuses map[string][]string
	getCalls map[string]int
	events   []string
}

func (f *fakeDeleteControlPlane) DeleteInstance(_ context.Context, instanceID string) error {
	f.events = append(f.events, "delete:"+instanceID)
	if f.notFound[instanceID] {
		return output.NewError(failure.InstanceNotFound, "missing", "hint")
	}
	if err := f.fail[instanceID]; err != nil {
		return err
	}
	f.deleted = append(f.deleted, instanceID)
	return nil
}

func (f *fakeDeleteControlPlane) GetInstance(_ context.Context, instanceID string) (apivalue.Object, error) {
	if f.getCalls == nil {
		f.getCalls = map[string]int{}
	}
	f.events = append(f.events, "get:"+instanceID)
	index := f.getCalls[instanceID]
	f.getCalls[instanceID]++
	statuses := f.statuses[instanceID]
	if len(statuses) == 0 {
		statuses = []string{"STOPPED"}
	}
	if index >= len(statuses) {
		index = len(statuses) - 1
	}
	status := statuses[index]
	return apivalue.Object{"InstanceId": instanceID, "Status": status}, nil
}

func (f *fakeDeleteControlPlane) IsNotFound(err error) bool {
	var cliErr *output.CLIError
	return errors.As(err, &cliErr) && cliErr.Failure != nil && cliErr.Failure.Kind == output.KindNotFound
}

func TestDeleteWaitSubmitsAllDeletesBeforePolling(t *testing.T) {
	cp := &fakeDeleteControlPlane{statuses: map[string][]string{
		"ins-a": {"STOPPED"},
		"ins-b": {"STOPPED"},
	}}
	deps := cp.nonInteractiveDeps()
	deps.Wait = &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}
	runtime, err := deleteDef().Build(deps)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-a", "ins-b"},
		Flags: map[string]command.FlagValue{
			"wait": {Name: "wait", Type: command.FlagBool, Bool: true},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantEvents := []string{"delete:ins-a", "delete:ins-b", "get:ins-a", "get:ins-b"}
	if len(cp.events) != len(wantEvents) {
		t.Fatalf("events = %#v, want %#v", cp.events, wantEvents)
	}
	for i := range wantEvents {
		if cp.events[i] != wantEvents[i] {
			t.Fatalf("events = %#v, want %#v", cp.events, wantEvents)
		}
	}
	if len(cp.deleted) != 2 {
		t.Fatalf("mutations = %#v, want exactly two", cp.deleted)
	}
	summary := result.Data.(map[string]any)
	if summary["Deleted"] != 2 || summary["Failed"] != 0 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestDeleteWaitReportsStopFailureAsPartialFailure(t *testing.T) {
	cp := &fakeDeleteControlPlane{statuses: map[string][]string{
		"ins-a": {"STOPPING_FAILED"},
	}}
	deps := cp.nonInteractiveDeps()
	deps.Wait = &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}
	runtime, err := deleteDef().Build(deps)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-a"},
		Flags: map[string]command.FlagValue{
			"wait": {Name: "wait", Type: command.FlagBool, Bool: true},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(cp.deleted) != 1 {
		t.Fatalf("mutations = %#v, want exactly one", cp.deleted)
	}
	if result.ExitCode != output.ExitPartialSuccess || result.Failure == nil {
		t.Fatalf("result = %#v", result)
	}
	summary := result.Data.(map[string]any)
	if summary["Deleted"] != 0 || summary["Failed"] != 1 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestDeleteDryRunDoesNotDelete(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(command.Deps{InstanceDeletion: cp, Instances: cp, NotFound: cp})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-a", "ins-b"},
		Flags: map[string]command.FlagValue{
			"dry-run":          {Name: "dry-run", Type: command.FlagBool, Bool: true, Changed: true},
			"ignore-not-found": {Name: "ignore-not-found", Type: command.FlagBool},
			"request":          {Name: "request", Type: command.FlagString},
		},
		ArgValues: map[string]string{"instance-id": "ins-a"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(cp.deleted) != 0 {
		t.Fatalf("dry-run should not delete, got deleted = %#v", cp.deleted)
	}
	data := result.Data.(map[string]any)
	if data["DryRun"] != true {
		t.Fatalf("expected DryRun=true, got %#v", data)
	}
	wouldDelete := data["WouldDelete"].([]string)
	if len(wouldDelete) != 2 || wouldDelete[0] != "ins-a" || wouldDelete[1] != "ins-b" {
		t.Fatalf("WouldDelete = %#v", wouldDelete)
	}
}

func TestDeleteYesSkipsConfirmation(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(command.Deps{InstanceDeletion: cp, Instances: cp, NotFound: cp})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"ins-a"},
		Flags: map[string]command.FlagValue{
			"yes":              {Name: "yes", Type: command.FlagBool, Bool: true, Changed: true},
			"ignore-not-found": {Name: "ignore-not-found", Type: command.FlagBool},
			"request":          {Name: "request", Type: command.FlagString},
		},
		ArgValues: map[string]string{"instance-id": "ins-a"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(cp.deleted) != 1 || cp.deleted[0] != "ins-a" {
		t.Fatalf("expected deletion with --yes, got deleted = %#v", cp.deleted)
	}
	summary := result.Data.(map[string]any)
	if summary["Deleted"] != 1 {
		t.Fatalf("summary = %#v", summary)
	}
}
