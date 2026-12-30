package tool

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

type fakeDeleteControlPlane struct {
	deleted       []string
	fail          map[string]error
	getErr        map[string]error
	notFoundOnGet map[string]bool
	events        []string
}

func TestDeleteExposesWorkflowWaitWithoutChangingGeneratedDescriptor(t *testing.T) {
	module := deleteDef()
	if !slices.ContainsFunc(module.Spec.Flags, func(flag command.FlagSpec) bool {
		return flag.Name == "wait"
	}) {
		t.Fatalf("tool.delete must expose workflow --wait")
	}
	if module.API == nil {
		t.Fatal("mixed module missing generated descriptor")
	}
	if slices.ContainsFunc(module.API.CommandSpec().Flags, func(flag command.FlagSpec) bool {
		return flag.Name == "wait"
	}) {
		t.Fatalf("generated API descriptor must not include workflow --wait")
	}
}

func (f *fakeDeleteControlPlane) DeleteTool(_ context.Context, toolID string) error {
	f.events = append(f.events, "delete:"+toolID)
	if err := f.fail[toolID]; err != nil {
		return err
	}
	f.deleted = append(f.deleted, toolID)
	return nil
}

func (f *fakeDeleteControlPlane) GetTool(_ context.Context, toolID string) (apivalue.Object, error) {
	f.events = append(f.events, "get:"+toolID)
	if f.notFoundOnGet[toolID] {
		return nil, output.NewError(failure.ToolNotFound, "missing", "hint")
	}
	if err := f.getErr[toolID]; err != nil {
		return nil, err
	}
	status := "DELETING"
	return apivalue.Object{"ToolId": toolID, "Status": status}, nil
}

func (f *fakeDeleteControlPlane) IsNotFound(err error) bool {
	var cliErr *output.CLIError
	return errors.As(err, &cliErr) && cliErr.Failure != nil && cliErr.Failure.Kind == output.KindNotFound
}

func (cp *fakeDeleteControlPlane) nonInteractiveDeps() command.Deps {
	return command.Deps{Globals: command.Globals{NonInteractive: true}, ToolDeletion: cp, Tools: cp, NotFound: cp}
}

func TestDeleteMultipleTools(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(cp.nonInteractiveDeps())
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-a", "sdt-b"},
		ArgValues: map[string]string{"tool-id": "sdt-a"},
		Flags:     map[string]command.FlagValue{},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(cp.deleted) != 2 || cp.deleted[0] != "sdt-a" || cp.deleted[1] != "sdt-b" {
		t.Fatalf("deleted = %#v", cp.deleted)
	}
	summary, ok := result.Data.(map[string]any)
	if !ok || summary["Deleted"] != 2 || summary["Failed"] != 0 {
		t.Fatalf("summary = %#v", result.Data)
	}
}

func TestDeleteReturnsPartialSummary(t *testing.T) {
	cp := &fakeDeleteControlPlane{fail: map[string]error{"sdt-b": errors.New("boom")}}
	runtime, err := deleteDef().Build(cp.nonInteractiveDeps())
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-a", "sdt-b"},
		ArgValues: map[string]string{"tool-id": "sdt-a"},
		Flags:     map[string]command.FlagValue{},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	summary := result.Data.(map[string]any)
	failed := summary["FailedIds"].([]string)
	if summary["Deleted"] != 1 || summary["Failed"] != 1 || len(failed) != 1 || failed[0] != "sdt-b" {
		t.Fatalf("summary = %#v", summary)
	}
	if result.ExitCode == 0 || len(result.Warnings) != 1 {
		t.Fatalf("partial result = %#v", result)
	}
	if result.ExitCode != output.ExitPartialSuccess || result.Failure == nil {
		t.Fatalf("partial result = %#v", result)
	}
	if result.Failure.Code != "PARTIAL_DELETE_FAILED" || result.Failure.Kind != output.KindPartialSuccess {
		t.Fatalf("failure = %#v", result.Failure)
	}
}

func TestDeleteRequestDeletesSingleTool(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(cp.nonInteractiveDeps())
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-a"},
		ArgValues: map[string]string{"tool-id": "sdt-a"},
		Flags: map[string]command.FlagValue{
			"request": {Name: "request", Type: command.FlagString, String: `{}`, Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(cp.deleted) != 1 || cp.deleted[0] != "sdt-a" {
		t.Fatalf("deleted = %#v", cp.deleted)
	}
	summary := result.Data.(map[string]any)
	if summary["Deleted"] != 1 || summary["Failed"] != 0 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestSummaryDataIncludesFailedIdsOnlyWhenPresent(t *testing.T) {
	data := Summary{Deleted: 1}.Data()
	if _, ok := data["FailedIds"]; ok {
		t.Fatalf("unexpected FailedIds in %#v", data)
	}
	data = Summary{Deleted: 1, Failed: 1, FailedIDs: []string{"sdt-b"}}.Data()
	failed, ok := data["FailedIds"].([]string)
	if !ok || len(failed) != 1 || failed[0] != "sdt-b" {
		t.Fatalf("FailedIds = %#v", data["FailedIds"])
	}
}

func TestDeleteRequiresControlPlane(t *testing.T) {
	_, err := deleteDef().Build(command.Deps{})
	if err == nil {
		t.Fatalf("expected missing control plane error")
	}
}

func TestDeleteRequestDeleteReturnsControlPlaneError(t *testing.T) {
	cp := &fakeDeleteControlPlane{fail: map[string]error{"sdt-a": errors.New("boom")}}
	runtime, err := deleteDef().Build(cp.nonInteractiveDeps())
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-a"},
		ArgValues: map[string]string{"tool-id": "sdt-a"},
		Flags: map[string]command.FlagValue{
			"request": {Name: "request", Type: command.FlagString, String: `{}`, Changed: true},
		},
	})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("error = %v, want boom", err)
	}
}

func TestDeleteRejectsRequestWithMultipleTools(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(command.Deps{ToolDeletion: cp, Tools: cp, NotFound: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-a", "sdt-b"},
		ArgValues: map[string]string{"tool-id": "sdt-a"},
		Flags: map[string]command.FlagValue{
			"request": {Name: "request", Type: command.FlagString, String: `{}`, Changed: true},
		},
	})
	if err == nil {
		t.Fatalf("expected request conflict error")
	}
}

func TestResultFromSummaryWritesSuccessToStdoutAndWarningsToStderr(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	result := resultFromSummary(
		Summary{Deleted: 1, DeletedIDs: []string{"sdt-a"}},
		[]string{"failed to delete sdt-b: boom"},
		&stderr,
		redact.Redactor{},
	)
	if result.Text == nil {
		t.Fatal("expected text renderer")
	}

	result.Text(&stdout)

	if got := stdout.String(); got != "Tool deleted: sdt-a\n" {
		t.Fatalf("stdout = %q", got)
	}
	if got := stderr.String(); got != "Warning: failed to delete sdt-b: boom\n" {
		t.Fatalf("stderr = %q", got)
	}
}

type rejectingToolDeleter struct{}

func (rejectingToolDeleter) DeleteTool(ctx context.Context, id string) error {
	if id == "sdt-a" {
		return nil
	}
	redact.Register(ctx, "sample-token-auth")
	return errors.New("rejected sample-token-auth")
}

func TestDeleteRedactsTextWarningsAfterRequest(t *testing.T) {
	streams, _, stdout, stderr := iostreams.Test()
	got := invocation.Run(t.Context(), deleteDef(), command.Request{Args: []string{"sdt-a", "sdt-b"}}, invocation.Options{
		IO:      streams,
		Config:  &config.Config{Auth: config.AuthConfig{Token: "sample-"}},
		Globals: command.Globals{NonInteractive: true},
		Override: func(d *command.Deps) {
			d.ToolDeletion = rejectingToolDeleter{}
		},
	})
	const safe = "failed to delete sdt-b: rejected [REDACTED]"
	if got.ExitCode != output.ExitPartialSuccess || !slices.Contains(got.Envelope.Warnings, safe) {
		t.Fatalf("unexpected partial result: %+v", got.Envelope)
	}
	if !slices.Equal(got.Result.Warnings, []string{"failed to delete sdt-b: rejected sample-token-auth"}) {
		t.Fatalf("handler warnings changed: %q", got.Result.Warnings)
	}
	// Run has already released the token scope when the caller renders text.
	got.Result.Text(stdout)
	if stdout.String() != "Tool deleted: sdt-a\n" || stderr.String() != "Warning: "+safe+"\n" {
		t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
	}
}

func TestDeleteDryRunDoesNotDelete(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(command.Deps{ToolDeletion: cp, Tools: cp, NotFound: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-a", "sdt-b"},
		ArgValues: map[string]string{"tool-id": "sdt-a"},
		Flags: map[string]command.FlagValue{
			"dry-run": {Name: "dry-run", Type: command.FlagBool, Bool: true, Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	// No actual deletion should have occurred.
	if len(cp.deleted) != 0 {
		t.Fatalf("dry-run should not delete, got deleted = %#v", cp.deleted)
	}
	data := result.Data.(map[string]any)
	if data["DryRun"] != true {
		t.Fatalf("expected DryRun=true, got %#v", data)
	}
	wouldDelete := data["WouldDelete"].([]string)
	if len(wouldDelete) != 2 || wouldDelete[0] != "sdt-a" || wouldDelete[1] != "sdt-b" {
		t.Fatalf("WouldDelete = %#v", wouldDelete)
	}
}

func TestDeleteYesSkipsConfirmation(t *testing.T) {
	cp := &fakeDeleteControlPlane{}
	runtime, err := deleteDef().Build(command.Deps{ToolDeletion: cp, Tools: cp, NotFound: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-a"},
		ArgValues: map[string]string{"tool-id": "sdt-a"},
		Flags: map[string]command.FlagValue{
			"yes": {Name: "yes", Type: command.FlagBool, Bool: true, Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(cp.deleted) != 1 || cp.deleted[0] != "sdt-a" {
		t.Fatalf("expected deletion with --yes, got deleted = %#v", cp.deleted)
	}
	summary := result.Data.(map[string]any)
	if summary["Deleted"] != 1 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestDeleteWaitSubmitsAllDeletesBeforePollingForNotFound(t *testing.T) {
	cp := &fakeDeleteControlPlane{notFoundOnGet: map[string]bool{
		"sdt-a": true,
		"sdt-b": true,
	}}
	deps := cp.nonInteractiveDeps()
	deps.Wait = &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}
	runtime, err := deleteDef().Build(deps)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"sdt-a", "sdt-b"},
		Flags: map[string]command.FlagValue{
			"wait": {Name: "wait", Type: command.FlagBool, Bool: true},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantEvents := []string{"delete:sdt-a", "delete:sdt-b", "get:sdt-a", "get:sdt-b"}
	if !slices.Equal(cp.events, wantEvents) {
		t.Fatalf("events = %#v, want %#v", cp.events, wantEvents)
	}
	if len(cp.deleted) != 2 {
		t.Fatalf("mutations = %#v, want exactly two", cp.deleted)
	}
	summary := result.Data.(map[string]any)
	if summary["Deleted"] != 2 || summary["Failed"] != 0 {
		t.Fatalf("summary = %#v", summary)
	}
}

func TestDeleteWaitDoesNotTreatOtherGetErrorsAsDeleted(t *testing.T) {
	cp := &fakeDeleteControlPlane{getErr: map[string]error{"sdt-a": errors.New("network down")}}
	deps := cp.nonInteractiveDeps()
	deps.Wait = &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}
	runtime, err := deleteDef().Build(deps)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"sdt-a"},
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
