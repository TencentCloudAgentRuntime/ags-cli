package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
)

// fakeCreateMixedControlPlane implements apicli.ControlPlane for testing the full
// create flow (parameter validation → request build → executor → response render).
type fakeCreateMixedControlPlane struct {
	action        string
	request       map[string]any
	resp          apivalue.Object
	calls         int
	getCalls      int
	finalInstance apivalue.Object
}

func (f *fakeCreateMixedControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	f.calls++
	if f.resp != nil {
		return f.resp, nil
	}
	return map[string]any{"ok": true}, nil
}

func (f *fakeCreateMixedControlPlane) GetInstance(_ context.Context, _ string) (apivalue.Object, error) {
	f.getCalls++
	return f.finalInstance, nil
}

// allInstanceCreateFlags returns a complete flag set mimicking what Cobra registers
// for `agr instance create`. Unset optional flags have Changed=false.
func allInstanceCreateFlags() map[string]command.FlagValue {
	return map[string]command.FlagValue{
		"tool-id":                {Name: "tool-id", Type: command.FlagString},
		"tool-name":              {Name: "tool-name", Type: command.FlagString},
		"timeout":                {Name: "timeout", Type: command.FlagString},
		"client-token":           {Name: "client-token", Type: command.FlagString},
		"mount-options":          {Name: "mount-options", Type: command.FlagString},
		"custom-configuration":   {Name: "custom-configuration", Type: command.FlagString},
		"auth-mode":              {Name: "auth-mode", Type: command.FlagString},
		"metadata":               {Name: "metadata", Type: command.FlagString},
		"storage-mounts":         {Name: "storage-mounts", Type: command.FlagString},
		"source-instance-id":     {Name: "source-instance-id", Type: command.FlagString},
		"snapshot-id":            {Name: "snapshot-id", Type: command.FlagString},
		"start-mode":             {Name: "start-mode", Type: command.FlagString},
		"computer-configuration": {Name: "computer-configuration", Type: command.FlagString},
		"request":                {Name: "request", Type: command.FlagString},
	}
}

// withChanged returns a copy of flags with the named flag set to the given value.
func withChanged(flags map[string]command.FlagValue, name, value string) map[string]command.FlagValue {
	out := map[string]command.FlagValue{}
	for k, v := range flags {
		out[k] = v
	}
	f := out[name]
	f.String = value
	f.Changed = true
	out[name] = f
	return out
}

func TestCreateBuildsWithoutError(t *testing.T) {
	module := createDef()
	if module.Spec.ID == "" {
		t.Fatalf("expected non-empty spec ID")
	}
	if module.Build == nil {
		t.Fatalf("expected non-nil Build func")
	}
}

func TestCreateRequiresToolSelection(t *testing.T) {
	module := createDef()
	runtime, err := module.Build(command.Deps{ControlPlane: &fakeCreateMixedControlPlane{}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// No --tool-name or --tool-id set → should fail.
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Flags: allInstanceCreateFlags(),
	})
	if err == nil {
		t.Fatalf("expected missing tool selection error")
	}
	if !strings.Contains(err.Error(), "tool-name") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCreateRejectsConflictingToolFlags(t *testing.T) {
	module := createDef()
	runtime, err := module.Build(command.Deps{ControlPlane: &fakeCreateMixedControlPlane{}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// Both --tool-name and --tool-id set → should fail.
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "my-tool")
	flags = withChanged(flags, "tool-id", "sdt-123")
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err == nil {
		t.Fatalf("expected conflicting flags error")
	}
	if !strings.Contains(err.Error(), "both") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCreateInstanceAndRendersText(t *testing.T) {
	id := "ins-created"
	name := "tool-name"
	status := "RUNNING"
	created := "2026-05-21T10:00:00Z"
	mountName := "workspace"
	cp := &fakeCreateMixedControlPlane{resp: apivalue.Object{
		"Instance": apivalue.Object{
			"InstanceId":   id,
			"ToolName":     name,
			"Status":       status,
			"CreateTime":   created,
			"MountOptions": []apivalue.Object{{"Name": mountName}},
		},
	}}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// Simulate: agr instance create --tool-name tool-name --timeout 6m --mount-options '[...]'
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "tool-name")
	flags = withChanged(flags, "timeout", "6m")
	flags = withChanged(flags, "mount-options", `[{"Name":"workspace","MountPath":"/workspace"}]`)
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "StartSandboxInstance" {
		t.Fatalf("action = %q, want StartSandboxInstance", cp.action)
	}
	// Verify request fields were sent.
	if cp.request["ToolName"] != "tool-name" {
		t.Fatalf("request ToolName = %v", cp.request["ToolName"])
	}
	if cp.request["Timeout"] != "6m" {
		t.Fatalf("request Timeout = %v", cp.request["Timeout"])
	}
	// Verify text output contains instance ID and mount info.
	var buf bytes.Buffer
	if result.Text == nil {
		t.Fatalf("expected text renderer, got nil")
	}
	result.Text(&buf)
	text := buf.String()
	if !strings.Contains(text, id) {
		t.Fatalf("text output missing instance ID %q: %s", id, text)
	}
	if !strings.Contains(text, "workspace") {
		t.Fatalf("text output missing mount name: %s", text)
	}
	if !strings.Contains(text, "RUNNING") {
		t.Fatalf("text output missing status: %s", text)
	}
}

func TestCreateWaitsAfterCreatingExactlyOnce(t *testing.T) {
	id := "ins-created"
	starting := "STARTING"
	running := "RUNNING"
	cp := &fakeCreateMixedControlPlane{
		resp:          apivalue.Object{"Instance": apivalue.Object{"InstanceId": id, "Status": starting}},
		finalInstance: apivalue.Object{"InstanceId": id, "Status": running},
	}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp, Instances: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "tool-name")
	flags = withChanged(flags, "start-mode", "WAIT_UNTIL_HEALTHY")
	flags["wait"] = command.FlagValue{Name: "wait", Type: command.FlagBool, Bool: true}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cp.calls != 1 || cp.getCalls != 1 {
		t.Fatalf("Call = %d, GetInstance = %d", cp.calls, cp.getCalls)
	}
	if cp.request["StartMode"] != "WAIT_UNTIL_HEALTHY" {
		t.Fatalf("StartMode = %v", cp.request["StartMode"])
	}
	if result.Data.(map[string]any)["Status"] != running || len(result.Effects) != 1 {
		t.Fatalf("result = %#v", result)
	}
}

func TestCreateWaitDoesNotTreatStoppedInstanceAsCreated(t *testing.T) {
	id := "ins-created"
	starting := "STARTING"
	stopped := "STOPPED"
	cp := &fakeCreateMixedControlPlane{
		resp:          apivalue.Object{"Instance": apivalue.Object{"InstanceId": id, "Status": starting}},
		finalInstance: apivalue.Object{"InstanceId": id, "Status": stopped},
	}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp, Instances: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "tool-name")
	flags["wait"] = command.FlagValue{Name: "wait", Type: command.FlagBool, Bool: true}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "WAIT_PREEMPTED" {
		t.Fatalf("error = %#v, want WAIT_PREEMPTED", err)
	}
	if cp.calls != 1 || cp.getCalls != 1 {
		t.Fatalf("Call = %d, GetInstance = %d", cp.calls, cp.getCalls)
	}
}

func TestCreateInstanceWithToolID(t *testing.T) {
	id := "ins-byid"
	toolID := "sdt-abc123"
	status := "RUNNING"
	created := "2026-05-21T10:00:00Z"
	cp := &fakeCreateMixedControlPlane{resp: apivalue.Object{
		"Instance": apivalue.Object{
			"InstanceId": id,
			"ToolId":     toolID,
			"Status":     status,
			"CreateTime": created,
		},
	}}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// Simulate: agr instance create --tool-id sdt-abc123 --auth-mode TOKEN
	flags := withChanged(allInstanceCreateFlags(), "tool-id", toolID)
	flags = withChanged(flags, "auth-mode", "TOKEN")
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "StartSandboxInstance" {
		t.Fatalf("action = %q, want StartSandboxInstance", cp.action)
	}
	if got := cp.request["ToolId"]; got != toolID {
		t.Fatalf("request ToolId = %v, want %q", got, toolID)
	}
	if got := cp.request["AuthMode"]; got != "TOKEN" {
		t.Fatalf("request AuthMode = %v, want TOKEN", got)
	}
	var buf bytes.Buffer
	result.Text(&buf)
	if !strings.Contains(buf.String(), id) {
		t.Fatalf("text output missing instance ID: %s", buf.String())
	}
}

func TestCreateInstanceWithMetadata(t *testing.T) {
	id := "ins-meta"
	status := "RUNNING"
	created := "2026-05-21T10:00:00Z"
	cp := &fakeCreateMixedControlPlane{resp: apivalue.Object{
		"Instance": apivalue.Object{
			"InstanceId": id,
			"Status":     status,
			"CreateTime": created,
		},
	}}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// Simulate: agr instance create --tool-name my-tool --metadata '[{"Name":"env","Value":"test"}]'
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "my-tool")
	flags = withChanged(flags, "metadata", `[{"Name":"env","Value":"test"}]`)
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	// Metadata should be in request.
	if cp.request["Metadata"] == nil {
		t.Fatalf("request Metadata is nil")
	}
	if result.Text == nil {
		t.Fatalf("expected text renderer")
	}
}

func TestCreateBypassesValidationWithRequestFlag(t *testing.T) {
	// --request mode sends raw JSON and skips tool-name/tool-id validation.
	id := "ins-raw"
	status := "RUNNING"
	created := "2026-05-21T10:00:00Z"
	cp := &fakeCreateMixedControlPlane{resp: apivalue.Object{
		"Instance": apivalue.Object{
			"InstanceId": id,
			"Status":     status,
			"CreateTime": created,
		},
	}}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// Simulate: agr instance create --request '{"ToolId":"sdt-xyz","Timeout":"10m"}'
	flags := allInstanceCreateFlags()
	f := flags["request"]
	f.String = `{"ToolId":"sdt-xyz","Timeout":"10m"}`
	f.Changed = true
	flags["request"] = f
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.request["ToolId"] != "sdt-xyz" {
		t.Fatalf("request ToolId = %v", cp.request["ToolId"])
	}
	var buf bytes.Buffer
	result.Text(&buf)
	if !strings.Contains(buf.String(), id) {
		t.Fatalf("text output missing instance ID: %s", buf.String())
	}
}

func TestCreateRejectsMalformedResponse(t *testing.T) {
	// A response without an Instance must fail without panicking.
	cp := &fakeCreateMixedControlPlane{} // no resp → returns map[string]any{"ok": true}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "t")
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err == nil || result != nil {
		t.Fatalf("malformed response: result=%#v err=%v", result, err)
	}
}

func TestCreateReturnsErrorWhenInstanceIsNil(t *testing.T) {
	// Regression: when the API returns a null Instance,
	// the spinner must NOT print "✓ Instance created".
	cp := &fakeCreateMixedControlPlane{resp: apivalue.Object{
		"Instance": nil, // no instance in response
	}}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "t")
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err == nil {
		t.Fatal("expected error for nil Instance")
	}
	if !strings.Contains(err.Error(), "no instance returned from API") {
		t.Fatalf("unexpected error: %v", err)
	}
	// Verify structured error code is preserved.
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatal("expected *output.CLIError")
	}
	if cliErr.Failure.Code != "INTERNAL_ERROR" {
		t.Fatalf("Failure.Code = %q, want INTERNAL_ERROR", cliErr.Failure.Code)
	}
}

// stderrIO returns an IOStreams backed by in-memory buffers with stderr forced
// to look like a TTY (or not), for spinner wiring tests.
func stderrIO(stderrTTY bool) (*iostreams.IOStreams, *bytes.Buffer) {
	_, _, _, stderr := iostreams.Test()
	ios := &iostreams.IOStreams{ErrOut: stderr}
	ios.SetStderrTTY(stderrTTY)
	return ios, stderr
}

// testSpinner mirrors the registry factory for a text-mode interactive run.
func testSpinner(ios *iostreams.IOStreams) func() *progress.Spinner {
	return func() *progress.Spinner {
		return progress.NewForCLI(ios.ErrOut, false, false, ios.IsStderrTTY(), false)
	}
}

func TestSpinnerWritesSuccessLineWhenStderrIsTTY(t *testing.T) {
	// In a real interactive terminal (stderr is a TTY, text mode, interactive),
	// the spinner must run and emit the final "✓ Instance created" status line
	// to stderr — while stdout stays pure (no spinner noise on the data stream).
	id := "ins-sp"
	status := "RUNNING"
	created := "2026-05-21T10:00:00Z"
	cp := &fakeCreateMixedControlPlane{resp: apivalue.Object{
		"Instance": apivalue.Object{
			"InstanceId": id, "Status": status, "CreateTime": created,
		},
	}}
	ios, stderrBuf := stderrIO(true)
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp, IO: ios, NewSpinner: testSpinner(ios)})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "t")
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Final status line reached stderr.
	if got := stderrBuf.String(); !strings.Contains(got, "✓ Instance created") {
		t.Fatalf("stderr missing success status line: %q", got)
	}
	// stdout (the text renderer) must not be polluted by spinner frames.
	var stdout bytes.Buffer
	if result.Text == nil {
		t.Fatalf("expected text renderer")
	}
	result.Text(&stdout)
	for _, frame := range []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"} {
		if strings.Contains(stdout.String(), frame) {
			t.Fatalf("stdout polluted with spinner frame %q: %q", frame, stdout.String())
		}
	}
}

func TestSpinnerIsNopWhenStderrIsNotTTY(t *testing.T) {
	// Piped/redirected stderr (non-TTY): the spinner is a Nop. No frames, no
	// status line, and the command still succeeds normally.
	id := "ins-nop"
	status := "RUNNING"
	created := "2026-05-21T10:00:00Z"
	cp := &fakeCreateMixedControlPlane{resp: apivalue.Object{
		"Instance": apivalue.Object{
			"InstanceId": id, "Status": status, "CreateTime": created,
		},
	}}
	ios, stderrBuf := stderrIO(false)
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp, IO: ios, NewSpinner: testSpinner(ios)})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	flags := withChanged(allInstanceCreateFlags(), "tool-name", "t")
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := stderrBuf.String(); got != "" {
		t.Fatalf("expected empty stderr in non-TTY mode, got: %q", got)
	}
	var stdout bytes.Buffer
	if result.Text == nil {
		t.Fatalf("expected text renderer")
	}
	result.Text(&stdout)
	if !strings.Contains(stdout.String(), id) {
		t.Fatalf("text output missing instance ID: %s", stdout.String())
	}
}

func TestCreateBuildsStorageMountsForToolAndSnapshot(t *testing.T) {
	const imageMounts = `[{"Name":"runtime","MountPath":"/mnt/agr-start","ReadOnly":true,"StorageSource":{"Image":{"Reference":"ccr.ccs.tencentyun.com/ags-image/envd:v0.5.14","ImageRegistryType":"personal","SubPath":"/usr/bin"}}}]`
	const cosMounts = `[{"Name":"objects","MountPath":"/mnt/cos","StorageSource":{"Cos":{"BucketName":"example-1250000000","Endpoint":"cos.ap-guangzhou.myqcloud.com"}}}]`
	filePath := filepath.Join(t.TempDir(), "mounts.json")
	if err := os.WriteFile(filePath, []byte(imageMounts), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		flags  map[string]command.FlagValue
		stdin  string
		mounts string
	}{
		{
			name:   "tool inline",
			flags:  withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "storage-mounts", imageMounts),
			mounts: imageMounts,
		},
		{
			name:   "tool file",
			flags:  withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "storage-mounts", "@"+filePath),
			mounts: imageMounts,
		},
		{
			name:   "tool stdin",
			flags:  withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "storage-mounts", "-"),
			stdin:  imageMounts,
			mounts: imageMounts,
		},
		{
			name:   "tool request",
			flags:  withChanged(allInstanceCreateFlags(), "request", `{"ToolId":"sdt-unit","StorageMounts":`+imageMounts+`}`),
			mounts: imageMounts,
		},
		{
			name:   "snapshot image",
			flags:  withChanged(withChanged(allInstanceCreateFlags(), "snapshot-id", "snapshot-unit"), "storage-mounts", imageMounts),
			mounts: imageMounts,
		},
		{
			name:   "snapshot cos",
			flags:  withChanged(withChanged(allInstanceCreateFlags(), "snapshot-id", "snapshot-unit"), "storage-mounts", cosMounts),
			mounts: cosMounts,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeCreateMixedControlPlane{resp: createdInstanceResponse("ins-unit")}
			runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			req := command.Request{Flags: tc.flags}
			if tc.stdin != "" {
				req.Stdin = strings.NewReader(tc.stdin)
			}
			result, err := runtime.Handler.Run(t.Context(), req)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			var want []any
			if err := json.Unmarshal([]byte(tc.mounts), &want); err != nil {
				t.Fatal(err)
			}
			got, ok := cp.request["StorageMounts"].([]any)
			if !ok || !reflect.DeepEqual(got, want) {
				t.Fatalf("StorageMounts = %#v, want %#v", cp.request["StorageMounts"], want)
			}
			if cp.action != "StartSandboxInstance" || result.Data.(map[string]any)["InstanceId"] != "ins-unit" {
				t.Fatalf("unexpected result: %s %#v", cp.action, result.Data)
			}
		})
	}
}

func TestCreateOmitsAbsentStorageMounts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		selector string
		sourceID string
		value    string
		want     []any
	}{
		{"tool absent", "tool-id", "sdt-unit", "", nil},
		{"tool empty array", "tool-id", "sdt-unit", "[]", []any{}},
		{"clone absent", "source-instance-id", "ins-source", "", nil},
		{"clone empty array", "source-instance-id", "ins-source", "[]", []any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeCreateMixedControlPlane{resp: createdInstanceResponse("ins-unit")}
			runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			flags := withChanged(allInstanceCreateFlags(), tc.selector, tc.sourceID)
			if tc.value != "" {
				flags = withChanged(flags, "storage-mounts", tc.value)
			}
			if _, err := runtime.Handler.Run(t.Context(), command.Request{Flags: flags}); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if cp.action != "StartSandboxInstance" || cp.calls != 1 {
				t.Fatalf("calls = %d, action = %q, want one StartSandboxInstance request", cp.calls, cp.action)
			}
			got, present := cp.request["StorageMounts"]
			if tc.want == nil {
				if present {
					t.Fatalf("invented StorageMounts: %#v", got)
				}
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("StorageMounts = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestCreateRejectsInvalidStorageMountsLocally(t *testing.T) {
	const mounts = `[{"Name":"runtime"}]`
	for _, tc := range []struct {
		name  string
		flags map[string]command.FlagValue
		code  string
	}{
		{
			name:  "invalid json flag",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "storage-mounts", `[{"Name":`),
			code:  "INVALID_JSON_FLAG",
		},
		{
			name:  "request and flag conflict",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "request", `{"ToolId":"sdt-unit"}`), "storage-mounts", `[]`),
			code:  "REQUEST_FLAG_CONFLICT",
		},
		{
			name:  "clone storage mounts flag",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "source-instance-id", "ins-source"), "storage-mounts", mounts),
			code:  "CONFLICTING_FLAGS",
		},
		{
			name:  "clone storage mounts raw request",
			flags: withChanged(allInstanceCreateFlags(), "request", `{"SourceInstanceId":"ins-source","StorageMounts":`+mounts+`}`),
			code:  "CONFLICTING_FLAGS",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeCreateMixedControlPlane{resp: createdInstanceResponse("ins-unit")}
			runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: tc.flags})
			var cliErr *output.CLIError
			if !errors.As(err, &cliErr) || cliErr.Failure.Code != tc.code {
				t.Fatalf("error = %v, want %s", err, tc.code)
			}
			if cp.calls != 0 {
				t.Fatal("invalid mounts caused an API call")
			}
		})
	}
}

func TestCreateBuildsComputerConfigurationFromSupportedInputs(t *testing.T) {
	const fullPayload = `{"WAAConfiguration":{"ImageId":"img-unit","Resolution":{"Width":4096,"Height":2160},"InitScript":{"Type":"python","Content":"print('ok')","TimeoutSeconds":1}}}`
	const emptyScriptPayload = `{"WAAConfiguration":{"InitScript":{"Content":""}}}`
	const imageOnlyPayload = `{"WAAConfiguration":{"ImageId":"img-only"}}`
	requestFull := `{"ToolId":"sdt-unit","ComputerConfiguration":` + fullPayload + `}`
	filePath := filepath.Join(t.TempDir(), "computer-configuration.json")
	if err := os.WriteFile(filePath, []byte(fullPayload), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	tests := []struct {
		name       string
		flags      map[string]command.FlagValue
		stdin      string
		wantConfig map[string]any
	}{
		{
			name:  "direct JSON full",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", fullPayload),
			wantConfig: map[string]any{
				"WAAConfiguration": map[string]any{
					"ImageId": "img-unit",
					"Resolution": map[string]any{
						"Width": json.Number("4096"), "Height": json.Number("2160"),
					},
					"InitScript": map[string]any{
						"Type": "python", "Content": "print('ok')", "TimeoutSeconds": json.Number("1"),
					},
				},
			},
		},
		{
			name:  "boundary resolution",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", `{"WAAConfiguration":{"Resolution":{"Width":640,"Height":480}}}`),
			wantConfig: map[string]any{
				"WAAConfiguration": map[string]any{
					"Resolution": map[string]any{"Width": json.Number("640"), "Height": json.Number("480")},
				},
			},
		},
		{
			name:  "powershell timeout 300",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", `{"WAAConfiguration":{"InitScript":{"Type":"powershell","Content":"ok","TimeoutSeconds":300}}}`),
			wantConfig: map[string]any{
				"WAAConfiguration": map[string]any{
					"InitScript": map[string]any{
						"Type": "powershell", "Content": "ok", "TimeoutSeconds": json.Number("300"),
					},
				},
			},
		},
		{
			name:  "explicit empty script",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", emptyScriptPayload),
			wantConfig: map[string]any{
				"WAAConfiguration": map[string]any{
					"InitScript": map[string]any{"Content": ""},
				},
			},
		},
		{
			name:  "image only",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", imageOnlyPayload),
			wantConfig: map[string]any{
				"WAAConfiguration": map[string]any{"ImageId": "img-only"},
			},
		},
		{
			name:  "file",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", "@"+filePath),
			wantConfig: map[string]any{
				"WAAConfiguration": map[string]any{
					"ImageId": "img-unit",
					"Resolution": map[string]any{
						"Width": json.Number("4096"), "Height": json.Number("2160"),
					},
					"InitScript": map[string]any{
						"Type": "python", "Content": "print('ok')", "TimeoutSeconds": json.Number("1"),
					},
				},
			},
		},
		{
			name:  "stdin",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", "-"),
			stdin: fullPayload,
			wantConfig: map[string]any{
				"WAAConfiguration": map[string]any{
					"ImageId": "img-unit",
					"Resolution": map[string]any{
						"Width": json.Number("4096"), "Height": json.Number("2160"),
					},
					"InitScript": map[string]any{
						"Type": "python", "Content": "print('ok')", "TimeoutSeconds": json.Number("1"),
					},
				},
			},
		},
		{
			name:  "request",
			flags: withChanged(allInstanceCreateFlags(), "request", requestFull),
			wantConfig: map[string]any{
				"WAAConfiguration": map[string]any{
					"ImageId": "img-unit",
					"Resolution": map[string]any{
						"Width": json.Number("4096"), "Height": json.Number("2160"),
					},
					"InitScript": map[string]any{
						"Type": "python", "Content": "print('ok')", "TimeoutSeconds": json.Number("1"),
					},
				},
			},
		},
		{
			name:  "omitted",
			flags: withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeCreateMixedControlPlane{resp: createdInstanceResponse("ins-unit")}
			runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			req := command.Request{Flags: tc.flags}
			if tc.stdin != "" {
				req.Stdin = strings.NewReader(tc.stdin)
			}
			if _, err := runtime.Handler.Run(context.Background(), req); err != nil {
				t.Fatalf("Run: %v", err)
			}
			got, present := cp.request["ComputerConfiguration"]
			if tc.wantConfig == nil {
				if present {
					t.Fatalf("invented ComputerConfiguration: %#v", got)
				}
				return
			}
			if !reflect.DeepEqual(got, tc.wantConfig) {
				t.Fatalf("ComputerConfiguration = %#v, want %#v", got, tc.wantConfig)
			}
		})
	}
}

func TestCreateRejectsInvalidComputerConfigurationLocally(t *testing.T) {
	unreadable := filepath.Join(t.TempDir(), "missing.json")
	for _, tc := range []struct {
		name  string
		flags map[string]command.FlagValue
		code  string
	}{
		{
			name:  "invalid json",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", `{"WAAConfiguration":`),
			code:  "INVALID_JSON_FLAG",
		},
		{
			name:  "unreadable file",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "computer-configuration", "@"+unreadable),
			code:  "INVALID_REQUEST_INPUT",
		},
		{
			name:  "request conflict",
			flags: withChanged(withChanged(allInstanceCreateFlags(), "request", `{"ToolId":"sdt-unit"}`), "computer-configuration", `{"WAAConfiguration":{"ImageId":"img-unit"}}`),
			code:  "REQUEST_FLAG_CONFLICT",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeCreateMixedControlPlane{resp: createdInstanceResponse("ins-unit")}
			runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: tc.flags})
			var cliErr *output.CLIError
			if !errors.As(err, &cliErr) || cliErr.Failure.Code != tc.code {
				t.Fatalf("error = %v, want %s", err, tc.code)
			}
			if cp.calls != 0 {
				t.Fatal("invalid computer configuration caused an API call")
			}
		})
	}
}

func TestCreateBuildsCustomConfigurationLivenessFromSupportedInputs(t *testing.T) {
	const payload = `{"LivenessProbe":{"HttpGet":{"Path":"/health","Port":8080,"Scheme":"HTTP"}},"RestartPolicy":"Never","RestartConfig":{"MaxRestarts":0}}`
	requestPayload := `{"ToolId":"sdt-unit","CustomConfiguration":` + payload + `}`
	filePath := filepath.Join(t.TempDir(), "custom-configuration.json")
	if err := os.WriteFile(filePath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		flags map[string]command.FlagValue
		stdin string
	}{
		{"direct JSON", withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "custom-configuration", payload), ""},
		{"file", withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "custom-configuration", "@"+filePath), ""},
		{"stdin", withChanged(withChanged(allInstanceCreateFlags(), "tool-id", "sdt-unit"), "custom-configuration", "-"), payload},
		{"request", withChanged(allInstanceCreateFlags(), "request", requestPayload), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeCreateMixedControlPlane{resp: createdInstanceResponse("ins-unit")}
			runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatal(err)
			}
			req := command.Request{Flags: tc.flags}
			if tc.stdin != "" {
				req.Stdin = strings.NewReader(tc.stdin)
			}
			if _, err := runtime.Handler.Run(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			custom, ok := cp.request["CustomConfiguration"].(map[string]any)
			if !ok || custom["RestartPolicy"] != "Never" {
				t.Fatalf("CustomConfiguration = %#v", cp.request["CustomConfiguration"])
			}
			probe, ok := custom["LivenessProbe"].(map[string]any)
			if !ok {
				t.Fatalf("LivenessProbe = %#v", custom["LivenessProbe"])
			}
			httpGet, ok := probe["HttpGet"].(map[string]any)
			if !ok || httpGet["Path"] != "/health" || httpGet["Port"] != json.Number("8080") || httpGet["Scheme"] != "HTTP" {
				t.Fatalf("LivenessProbe.HttpGet = %#v", probe["HttpGet"])
			}
			restart, ok := custom["RestartConfig"].(map[string]any)
			if !ok || restart["MaxRestarts"] != json.Number("0") {
				t.Fatalf("RestartConfig = %#v", custom["RestartConfig"])
			}
		})
	}
}

func createdInstanceResponse(id string) apivalue.Object {
	status := "RUNNING"
	return apivalue.Object{
		"Instance":  apivalue.Object{"InstanceId": id, "Status": status},
		"RequestId": "request-create",
	}
}
