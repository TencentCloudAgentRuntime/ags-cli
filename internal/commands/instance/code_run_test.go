package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	toolcode "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/code"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil/cloudmock"
)

func TestCodeRunDescriptor(t *testing.T) {
	module := codeRunDef()
	spec := module.Spec
	if spec.ID != "instance.code.run" || !spec.SupportsJSON || !spec.SupportsNDJSON {
		t.Fatalf("spec = %#v", spec)
	}
	if len(spec.Flags) == 0 || spec.Flags[0].Name != "code" {
		t.Fatalf("flags = %#v", spec.Flags)
	}
}

func TestValidateRunLanguage(t *testing.T) {
	for _, lang := range []string{"python", "javascript", "typescript", "bash", "r", "java"} {
		if err := validateRunLanguage(lang); err != nil {
			t.Fatalf("validateRunLanguage(%q): %v", lang, err)
		}
	}
	err := validateRunLanguage("ruby")
	if err == nil || !strings.Contains(err.Error(), "unsupported language") {
		t.Fatalf("error = %v, want unsupported language", err)
	}
}

func TestRunCodeWithTestDataPlaneAndTempOverlay(t *testing.T) {
	setupConfig(t)
	calls := cloudmock.Overlay(t, "ins-temp-1")

	dp := &fakeCodeDataPlane{}

	ios, _, stdout, _ := iostreams.Test()
	runtime, err := codeRunDef().Build(command.Deps{Sandbox: dp.connect, OverlayCreate: overlay.CloudCreate, OverlayDelete: overlay.CloudDelete, IO: ios})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"create-temp-instance": {Name: "create-temp-instance", Type: command.FlagBool, Bool: true, Changed: true},
			"tool-name":            {Name: "tool-name", Type: command.FlagString, String: "code-interpreter-v1", Changed: true},
			"cleanup":              {Name: "cleanup", Type: command.FlagString, String: string(overlay.CleanupAlways)},
			"code":                 {Name: "code", Type: command.FlagString, String: "print('hi')", Changed: true},
			"language":             {Name: "language", Type: command.FlagString, String: "python"},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if calls.Starts != 1 || calls.Stops != 1 {
		t.Fatalf("create=%d delete=%d", calls.Starts, calls.Stops)
	}
	if dp.gotInstanceID != "ins-temp-1" || dp.gotCode != "print('hi')" || dp.gotLanguage != "python" {
		t.Fatalf("dp=%#v", dp)
	}
	data, ok := result.Data.(*output.CodeRunData)
	if !ok {
		t.Fatalf("data type=%T", result.Data)
	}
	ec, ok := data.ExecutionContext.(*overlay.ExecutionContext)
	if !ok || !ec.TemporarySandboxInstance || ec.Cleanup == nil || ec.Cleanup.Status != "deleted" {
		t.Fatalf("execution context=%#v", data.ExecutionContext)
	}
	result.Text(stdout)
	if stdout.String() != "ok\n" {
		t.Fatalf("stdout=%q", stdout.String())
	}
	b, _ := json.Marshal(data)
	if !strings.Contains(string(b), `"TemporarySandboxInstance":true`) || !strings.Contains(string(b), `"Status":"deleted"`) {
		t.Fatalf("marshal missing overlay fields: %s", b)
	}
}

func TestRunCodeCleanupNever(t *testing.T) {
	setupConfig(t)
	calls := cloudmock.Overlay(t, "ins-temp-keep")
	dp := &fakeCodeDataPlane{}

	runtime, err := codeRunDef().Build(command.Deps{Sandbox: dp.connect, IO: testIO(), OverlayCreate: overlay.CloudCreate, OverlayDelete: overlay.CloudDelete})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"create-temp-instance": {Name: "create-temp-instance", Type: command.FlagBool, Bool: true, Changed: true},
		"tool-name":            {Name: "tool-name", Type: command.FlagString, String: "code-interpreter-v1", Changed: true},
		"cleanup":              {Name: "cleanup", Type: command.FlagString, String: string(overlay.CleanupNever)},
		"code":                 {Name: "code", Type: command.FlagString, String: "print('hi')", Changed: true},
		"language":             {Name: "language", Type: command.FlagString, String: "python"},
	}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if calls.Starts != 1 || calls.Stops != 0 {
		t.Fatalf("create=%d delete=%d", calls.Starts, calls.Stops)
	}
}

func TestRunCodeLocalValidationHappensBeforeTempOverlay(t *testing.T) {
	setupConfig(t)
	calls := cloudmock.Overlay(t, "ins-tmp-bad")

	runtime, err := codeRunDef().Build(command.Deps{IO: testIO(), OverlayCreate: overlay.CloudCreate, OverlayDelete: overlay.CloudDelete})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	request := command.Request{Flags: map[string]command.FlagValue{
		"create-temp-instance": {Name: "create-temp-instance", Type: command.FlagBool, Bool: true, Changed: true},
		"tool-name":            {Name: "tool-name", Type: command.FlagString, String: "code-interpreter-v1", Changed: true},
		"cleanup":              {Name: "cleanup", Type: command.FlagString, String: string(overlay.CleanupSuccess)},
		"language":             {Name: "language", Type: command.FlagString, String: "python"},
	}}
	if _, err := runtime.Handler.Run(context.Background(), request); err == nil {
		t.Fatalf("expected pre-execution failure")
	}
	if calls.Starts != 0 || calls.Stops != 0 {
		t.Fatalf("--cleanup success: create=%d delete=%d", calls.Starts, calls.Stops)
	}
	request.Flags["cleanup"] = command.FlagValue{Name: "cleanup", Type: command.FlagString, String: string(overlay.CleanupAlways)}
	if _, err := runtime.Handler.Run(context.Background(), request); err == nil {
		t.Fatalf("expected pre-execution failure")
	}
	if calls.Starts != 0 || calls.Stops != 0 {
		t.Fatalf("--cleanup always: create=%d delete=%d", calls.Starts, calls.Stops)
	}
	request.Flags["language"] = command.FlagValue{Name: "language", Type: command.FlagString, String: "ruby"}
	request.Flags["code"] = command.FlagValue{Name: "code", Type: command.FlagString, String: "print('hi')", Changed: true}
	if _, err := runtime.Handler.Run(context.Background(), request); err == nil {
		t.Fatalf("expected invalid language failure")
	}
	if calls.Starts != 0 || calls.Stops != 0 {
		t.Fatalf("invalid language should not create temp instance: create=%d delete=%d", calls.Starts, calls.Stops)
	}
}

func TestRunCodeEmptyFileFlag(t *testing.T) {
	for _, tc := range []struct{ code, want string }{
		{"", "MISSING_CODE"},
		{"print(1)", "CONFLICTING_INPUTS"},
	} {
		req := command.Request{Stdin: strings.NewReader("")}
		_, err := resolvePreflightCodeInput(req, command.Deps{}, codeOptions{Files: []string{""}, Code: tc.code})
		if err == nil || output.ClassifyError(err).Failure.Code != tc.want {
			t.Errorf("code=%q: got %v, want %s", tc.code, err, tc.want)
		}
	}
}

func TestRunCodeRejectsConflictingInputs(t *testing.T) {
	setupConfig(t)
	runtime, err := codeRunDef().Build(command.Deps{IO: testIO(), OverlayCreate: overlay.CloudCreate, OverlayDelete: overlay.CloudDelete})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:  []string{"ins-1"},
		Stdin: bytes.NewBufferString("print('stdin')"),
		Flags: map[string]command.FlagValue{
			"code":     {Name: "code", Type: command.FlagString, String: "print('flag')", Changed: true},
			"language": {Name: "language", Type: command.FlagString, String: "python"},
			"cleanup":  {Name: "cleanup", Type: command.FlagString, String: string(overlay.CleanupAlways)},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "provide exactly one code source") {
		t.Fatalf("error = %v, want conflicting inputs", err)
	}
}

func TestRunCodeRemoteFailureWithTestDataPlane(t *testing.T) {
	setupConfig(t)
	dp := &fakeCodeDataPlane{remoteErr: "fixture exception"}

	runtime, err := codeRunDef().Build(command.Deps{Sandbox: dp.connect, IO: testIO(), OverlayCreate: overlay.CloudCreate, OverlayDelete: overlay.CloudDelete})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{
		Args: []string{"ins-1"},
		Flags: map[string]command.FlagValue{
			"code":     {Name: "code", Type: command.FlagString, String: "raise ValueError()", Changed: true},
			"language": {Name: "language", Type: command.FlagString, String: "python"},
			"cleanup":  {Name: "cleanup", Type: command.FlagString, String: string(overlay.CleanupAlways)},
		},
	})
	if err != nil || result == nil || result.ExitCode != output.ExitRemoteExecFailed || result.Failure == nil || result.Failure.Code != "REMOTE_CODE_FAILED" {
		t.Fatalf("result = %#v, err = %v", result, err)
	}
	if data := result.Data.(*output.CodeRunData); data.Error.(map[string]any)["Value"] != "fixture exception" {
		t.Fatalf("remote exception missing: %#v", data)
	}
}

type fakeCodeDataPlane struct {
	gotInstanceID string
	gotCode       string
	gotLanguage   string
	remoteErr     string
}

func (f *fakeCodeDataPlane) connect(_ context.Context, id string) (*sandbox.Clients, error) {
	f.gotInstanceID = id
	return &sandbox.Clients{Code: f}, nil
}
func (f *fakeCodeDataPlane) RunCode(_ context.Context, code string, cfg *toolcode.RunCodeConfig, _ *toolcode.OnOutputConfig) (*toolcode.Execution, error) {
	f.gotCode = code
	f.gotLanguage = cfg.Language
	result := &toolcode.Execution{Logs: toolcode.Logs{Stdout: []string{"ok\n"}}}
	if f.remoteErr != "" {
		result.Error = &toolcode.ExecutionError{Value: f.remoteErr}
	}
	return result, nil
}

func setupConfig(t *testing.T) {
	t.Helper()
	if err := config.Init(); err != nil {
		t.Fatalf("config.Init: %v", err)
	}
	config.SetSecretID("AKIDfake")
	config.SetSecretKey("fakeSecretKey")
	config.SetRegion("ap-guangzhou")
}
