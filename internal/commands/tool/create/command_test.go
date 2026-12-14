package create

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	ags "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ags/v20250920"
)

// fakeMixedControlPlane implements apicli.ControlPlane for testing the full
// tool create flow (validation → request build → executor → response render).
type fakeMixedControlPlane struct {
	action    string
	request   map[string]any
	resp      *ags.CreateSandboxToolResponseParams
	calls     int
	getCalls  int
	finalTool *ags.SandboxTool
}

func (f *fakeMixedControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	f.calls++
	if f.resp != nil {
		return apivalue.Decode(f.resp)
	}
	return map[string]any{"ok": true}, nil
}

func (f *fakeMixedControlPlane) GetTool(_ context.Context, _ string) (apivalue.Object, error) {
	f.getCalls++
	return apivalue.Decode(f.finalTool)
}

// allToolCreateFlags returns a complete flag set mimicking what Cobra registers
// for `agr tool create`. Unset optional flags have Changed=false.
func allToolCreateFlags() map[string]command.FlagValue {
	return map[string]command.FlagValue{
		"tool-name":              {Name: "tool-name", Type: command.FlagString},
		"tool-type":              {Name: "tool-type", Type: command.FlagString},
		"network-configuration":  {Name: "network-configuration", Type: command.FlagString},
		"description":            {Name: "description", Type: command.FlagString},
		"default-timeout":        {Name: "default-timeout", Type: command.FlagString},
		"tags":                   {Name: "tags", Type: command.FlagString},
		"client-token":           {Name: "client-token", Type: command.FlagString},
		"role-arn":               {Name: "role-arn", Type: command.FlagString},
		"storage-mounts":         {Name: "storage-mounts", Type: command.FlagString},
		"custom-configuration":   {Name: "custom-configuration", Type: command.FlagString},
		"computer-configuration": {Name: "computer-configuration", Type: command.FlagString},
		"log-configuration":      {Name: "log-configuration", Type: command.FlagString},
		"persistent":             {Name: "persistent", Type: command.FlagBool},
		"request":                {Name: "request", Type: command.FlagString},
	}
}

func TestModuleBuildsComputerConfigurationFromSupportedInputs(t *testing.T) {
	const payload = `{"WAAConfiguration":{"ImageId":"img-unit"},"OSWorldConfiguration":{"Version":"osworld2"}}`
	requestPayload := `{"ToolName":"my-tool","ToolType":"waa","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":` + payload + `}`
	filePath := filepath.Join(t.TempDir(), "computer-configuration.json")
	if err := os.WriteFile(filePath, []byte(payload), 0o600); err != nil {
		t.Fatalf("write ComputerConfiguration fixture: %v", err)
	}

	tests := []struct {
		name  string
		flags func() map[string]command.FlagValue
		stdin string
	}{
		{
			name: "direct JSON",
			flags: func() map[string]command.FlagValue {
				return withChanged(minRequiredFlags(), "computer-configuration", payload)
			},
		},
		{
			name: "file",
			flags: func() map[string]command.FlagValue {
				return withChanged(minRequiredFlags(), "computer-configuration", "@"+filePath)
			},
		},
		{
			name: "stdin",
			flags: func() map[string]command.FlagValue {
				return withChanged(minRequiredFlags(), "computer-configuration", "-")
			},
			stdin: payload,
		},
		{
			name: "request",
			flags: func() map[string]command.FlagValue {
				return withChanged(allToolCreateFlags(), "request", requestPayload)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeMixedControlPlane{resp: &ags.CreateSandboxToolResponseParams{ToolId: func() *string { s := "sdt-test"; return &s }()}}
			runtime, err := Module().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			req := command.Request{Flags: tc.flags()}
			if tc.stdin != "" {
				req.Stdin = strings.NewReader(tc.stdin)
			}
			if _, err := runtime.Handler.Run(context.Background(), req); err != nil {
				t.Fatalf("Run: %v", err)
			}
			configuration, ok := cp.request["ComputerConfiguration"].(map[string]any)
			if !ok {
				t.Fatalf("ComputerConfiguration = %#v", cp.request["ComputerConfiguration"])
			}
			waa, ok := configuration["WAAConfiguration"].(map[string]any)
			if !ok || waa["ImageId"] != "img-unit" {
				t.Fatalf("WAAConfiguration = %#v", configuration["WAAConfiguration"])
			}
			osWorld, ok := configuration["OSWorldConfiguration"].(map[string]any)
			if !ok || osWorld["Version"] != "osworld2" {
				t.Fatalf("OSWorldConfiguration = %#v", configuration["OSWorldConfiguration"])
			}
		})
	}
}

func TestModuleBuildsWAAComputerConfigurationNestedFields(t *testing.T) {
	const payload = `{"WAAConfiguration":{"ImageId":"img-unit","Resolution":{"Width":1280,"Height":720},"InitScript":{"Type":"python","Content":"print('ok')","TimeoutSeconds":45}}}`
	cp := &fakeMixedControlPlane{resp: &ags.CreateSandboxToolResponseParams{ToolId: func() *string { s := "sdt-test"; return &s }()}}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	flags := withChanged(minRequiredFlags(), "computer-configuration", payload)
	if _, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	configuration, ok := cp.request["ComputerConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("ComputerConfiguration = %#v", cp.request["ComputerConfiguration"])
	}
	waa := configuration["WAAConfiguration"].(map[string]any)
	if waa["ImageId"] != "img-unit" {
		t.Fatalf("ImageId = %#v", waa["ImageId"])
	}
	resolution := waa["Resolution"].(map[string]any)
	if resolution["Width"] != json.Number("1280") || resolution["Height"] != json.Number("720") {
		t.Fatalf("Resolution = %#v", resolution)
	}
	script := waa["InitScript"].(map[string]any)
	if script["Type"] != "python" || script["Content"] != "print('ok')" || script["TimeoutSeconds"] != json.Number("45") {
		t.Fatalf("InitScript = %#v", script)
	}
}

// withChanged returns a copy of flags with the named flag set to the given string value.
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

// withBoolChanged returns a copy of flags with the named bool flag set.
func withBoolChanged(flags map[string]command.FlagValue, name string, value bool) map[string]command.FlagValue {
	out := map[string]command.FlagValue{}
	for k, v := range flags {
		out[k] = v
	}
	f := out[name]
	f.Bool = value
	f.Changed = true
	out[name] = f
	return out
}

// minRequiredFlags returns flags with the three required fields set.
func minRequiredFlags() map[string]command.FlagValue {
	flags := allToolCreateFlags()
	flags = withChanged(flags, "tool-name", "my-tool")
	flags = withChanged(flags, "tool-type", "code-interpreter")
	flags = withChanged(flags, "network-configuration", `{"NetworkMode":"SANDBOX"}`)
	return flags
}

func TestModuleBuildsWithoutError(t *testing.T) {
	module := Module()
	if module.Descriptor.Spec.ID == "" {
		t.Fatalf("expected non-empty spec ID")
	}
	if module.Build == nil {
		t.Fatalf("expected non-nil Build func")
	}
}

func TestModuleRequiresToolName(t *testing.T) {
	runtime, err := Module().Build(command.Deps{ControlPlane: &fakeMixedControlPlane{}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// Missing --tool-name; other required fields present.
	flags := allToolCreateFlags()
	flags = withChanged(flags, "tool-type", "code-interpreter")
	flags = withChanged(flags, "network-configuration", `{"NetworkMode":"SANDBOX"}`)
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err == nil {
		t.Fatalf("expected missing tool name error")
	}
	if !strings.Contains(err.Error(), "tool-name") {
		t.Fatalf("unexpected error: %v", err)
	}
	// Verify structured error code (stable contract, not just message text).
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("expected *output.CLIError, got %T", err)
	}
	if cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" {
		t.Fatalf("Failure.Code = %q, want MISSING_REQUIRED_FLAG", cliErr.Failure.Code)
	}
}

func TestModuleRequiresToolType(t *testing.T) {
	runtime, err := Module().Build(command.Deps{ControlPlane: &fakeMixedControlPlane{}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// Missing --tool-type; other required fields present.
	flags := allToolCreateFlags()
	flags = withChanged(flags, "tool-name", "my-tool")
	flags = withChanged(flags, "network-configuration", `{"NetworkMode":"SANDBOX"}`)
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err == nil {
		t.Fatalf("expected missing tool type error")
	}
	if !strings.Contains(err.Error(), "tool-type") {
		t.Fatalf("unexpected error: %v", err)
	}
	// Verify structured error code (stable contract, not just message text).
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("expected *output.CLIError, got %T", err)
	}
	if cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" {
		t.Fatalf("Failure.Code = %q, want MISSING_REQUIRED_FLAG", cliErr.Failure.Code)
	}
}

func TestModuleRequiresNetworkConfiguration(t *testing.T) {
	runtime, err := Module().Build(command.Deps{ControlPlane: &fakeMixedControlPlane{}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// Missing --network-configuration; other required fields present.
	flags := allToolCreateFlags()
	flags = withChanged(flags, "tool-name", "my-tool")
	flags = withChanged(flags, "tool-type", "code-interpreter")
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err == nil {
		t.Fatalf("expected missing network-configuration error")
	}
	if !strings.Contains(err.Error(), "network-configuration") {
		t.Fatalf("unexpected error: %v", err)
	}
	// Verify structured error code (stable contract, not just message text).
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("expected *output.CLIError, got %T", err)
	}
	if cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" {
		t.Fatalf("Failure.Code = %q, want MISSING_REQUIRED_FLAG", cliErr.Failure.Code)
	}
}

func TestModuleCreatesToolAndRendersText(t *testing.T) {
	toolID := "sdt-new123"
	cp := &fakeMixedControlPlane{resp: &ags.CreateSandboxToolResponseParams{
		ToolId: &toolID,
	}}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// Simulate: agr tool create -n my-tool -t code-interpreter --network-configuration '...' -d "A test tool"
	flags := minRequiredFlags()
	flags = withChanged(flags, "description", "A test tool")
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "CreateSandboxTool" {
		t.Fatalf("action = %q, want CreateSandboxTool", cp.action)
	}
	// Verify request fields.
	if cp.request["ToolName"] != "my-tool" {
		t.Fatalf("request ToolName = %v", cp.request["ToolName"])
	}
	if cp.request["ToolType"] != "code-interpreter" {
		t.Fatalf("request ToolType = %v", cp.request["ToolType"])
	}
	if cp.request["Description"] != "A test tool" {
		t.Fatalf("request Description = %v", cp.request["Description"])
	}
	// Verify text output.
	var buf bytes.Buffer
	if result.Text == nil {
		t.Fatalf("expected text renderer, got nil")
	}
	result.Text(&buf)
	text := buf.String()
	if !strings.Contains(text, toolID) {
		t.Fatalf("text output missing tool ID %q: %s", toolID, text)
	}
	if !strings.Contains(text, "my-tool") {
		t.Fatalf("text output missing tool name: %s", text)
	}
	if !strings.Contains(text, "code-interpreter") {
		t.Fatalf("text output missing tool type: %s", text)
	}
	// Verify effects.
	if len(result.Effects) == 0 {
		t.Fatalf("expected at least one effect")
	}
	if result.Effects[0].Kind != "create" || result.Effects[0].Resource != "tool" {
		t.Fatalf("effect = %+v", result.Effects[0])
	}
}

func TestModuleWaitsAfterCreatingExactlyOnce(t *testing.T) {
	toolID := "sdt-new123"
	active := "ACTIVE"
	cp := &fakeMixedControlPlane{
		resp:      &ags.CreateSandboxToolResponseParams{ToolId: &toolID},
		finalTool: &ags.SandboxTool{ToolId: &toolID, Status: &active},
	}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp, Values: map[string]any{
		resourcewait.OptionsKey: resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond},
	}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	flags := minRequiredFlags()
	flags["wait"] = command.FlagValue{Name: "wait", Type: command.FlagBool, Bool: true}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cp.calls != 1 || cp.getCalls != 1 {
		t.Fatalf("Call = %d, GetTool = %d", cp.calls, cp.getCalls)
	}
	if result.Data.(map[string]any)["Status"] != active || len(result.Effects) != 1 {
		t.Fatalf("result = %#v", result)
	}
}

func TestModuleWaitReportsNewToolIsolatedAsUnavailable(t *testing.T) {
	toolID := "sdt-new123"
	isolated := "ISOLATED"
	cp := &fakeMixedControlPlane{
		resp:      &ags.CreateSandboxToolResponseParams{ToolId: &toolID},
		finalTool: &ags.SandboxTool{ToolId: &toolID, Status: &isolated},
	}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp, Values: map[string]any{
		resourcewait.OptionsKey: resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond},
	}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	flags := minRequiredFlags()
	flags["wait"] = command.FlagValue{Name: "wait", Type: command.FlagBool, Bool: true}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "WAIT_PREEMPTED" {
		t.Fatalf("error = %#v, want WAIT_PREEMPTED", err)
	}
	if cp.calls != 1 || cp.getCalls != 1 {
		t.Fatalf("Call = %d, GetTool = %d", cp.calls, cp.getCalls)
	}
}

func TestModuleCreatesToolWithAllOptionalFlags(t *testing.T) {
	toolID := "sdt-full"
	cp := &fakeMixedControlPlane{resp: &ags.CreateSandboxToolResponseParams{
		ToolId: &toolID,
	}}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// Simulate a fully-loaded create command with all optional flags.
	flags := minRequiredFlags()
	flags = withChanged(flags, "description", "full tool")
	flags = withChanged(flags, "default-timeout", "30m")
	flags = withChanged(flags, "tags", `[{"Key":"team","Value":"platform"}]`)
	flags = withChanged(flags, "client-token", "tok-abc")
	flags = withBoolChanged(flags, "persistent", true)
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	// Verify optional fields in request.
	if cp.request["DefaultTimeout"] != "30m" {
		t.Fatalf("request DefaultTimeout = %v", cp.request["DefaultTimeout"])
	}
	if cp.request["ClientToken"] != "tok-abc" {
		t.Fatalf("request ClientToken = %v", cp.request["ClientToken"])
	}
	if cp.request["Tags"] == nil {
		t.Fatalf("request Tags is nil")
	}
	var buf bytes.Buffer
	result.Text(&buf)
	if !strings.Contains(buf.String(), toolID) {
		t.Fatalf("text output missing tool ID: %s", buf.String())
	}
}

func TestModuleCreatesToolWithStorageMountsRequiresRoleArn(t *testing.T) {
	runtime, err := Module().Build(command.Deps{ControlPlane: &fakeMixedControlPlane{}})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// --storage-mounts without --role-arn should fail convenience validation.
	flags := minRequiredFlags()
	flags = withChanged(flags, "storage-mounts", `[{"Name":"data","MountPath":"/data","StorageSource":{"Cos":{"Endpoint":"cos.ap-guangzhou.myqcloud.com","BucketName":"b","BucketPath":"/"}}}]`)
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err == nil {
		t.Fatalf("expected role-arn required error")
	}
	if !strings.Contains(err.Error(), "role-arn") {
		t.Fatalf("unexpected error: %v", err)
	}
	// Verify structured error code (stable contract, not just message text).
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("expected *output.CLIError, got %T", err)
	}
	if cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" {
		t.Fatalf("Failure.Code = %q, want MISSING_REQUIRED_FLAG", cliErr.Failure.Code)
	}
}

func TestModuleCreatesToolWithStorageMountsAndRoleArn(t *testing.T) {
	toolID := "sdt-cos"
	cp := &fakeMixedControlPlane{resp: &ags.CreateSandboxToolResponseParams{
		ToolId: &toolID,
	}}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// Valid: --storage-mounts with --role-arn.
	flags := minRequiredFlags()
	flags = withChanged(flags, "role-arn", "qcs::cam::uin/100000:roleName/my-role")
	flags = withChanged(flags, "storage-mounts", `[{"Name":"data","MountPath":"/data","StorageSource":{"Cos":{"Endpoint":"cos.ap-guangzhou.myqcloud.com","BucketName":"b","BucketPath":"/"}}}]`)
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.request["RoleArn"] != "qcs::cam::uin/100000:roleName/my-role" {
		t.Fatalf("request RoleArn = %v", cp.request["RoleArn"])
	}
	if cp.request["StorageMounts"] == nil {
		t.Fatalf("request StorageMounts is nil")
	}
}

func TestModuleBypassesConvenienceValidationWithRequestFlag(t *testing.T) {
	// --request mode sends raw JSON; convenience validation is skipped.
	toolID := "sdt-raw456"
	cp := &fakeMixedControlPlane{resp: &ags.CreateSandboxToolResponseParams{
		ToolId: &toolID,
	}}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	// Simulate: agr tool create --request '{"ToolName":"raw","ToolType":"code-interpreter","NetworkConfiguration":{...}}'
	flags := allToolCreateFlags()
	f := flags["request"]
	f.String = `{"ToolName":"raw","ToolType":"code-interpreter","NetworkConfiguration":{"NetworkMode":"SANDBOX"}}`
	f.Changed = true
	flags["request"] = f
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: flags})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "CreateSandboxTool" {
		t.Fatalf("action = %q, want CreateSandboxTool", cp.action)
	}
	if cp.request["ToolName"] != "raw" {
		t.Fatalf("request ToolName = %v", cp.request["ToolName"])
	}
	var buf bytes.Buffer
	if result.Text != nil {
		result.Text(&buf)
		if !strings.Contains(buf.String(), toolID) {
			t.Fatalf("text output missing tool ID: %s", buf.String())
		}
	}
}

func TestModuleRejectsMalformedResponse(t *testing.T) {
	// Non-typed response (e.g. API schema change) should not panic.
	cp := &fakeMixedControlPlane{} // returns map[string]any{"ok": true}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: minRequiredFlags()})
	if err == nil || result != nil {
		t.Fatalf("malformed response: result=%#v err=%v", result, err)
	}
}

// stderrIO returns an IOStreams backed by in-memory buffers with stderr forced
// to look like a TTY, for spinner wiring tests.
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
	// Interactive terminal (stderr TTY, text mode, interactive): the spinner
	// runs and emits "✓ Tool created" to stderr; stdout stays pure.
	toolID := "sdt-sp"
	cp := &fakeMixedControlPlane{resp: &ags.CreateSandboxToolResponseParams{ToolId: &toolID}}
	ios, stderrBuf := stderrIO(true)
	runtime, err := Module().Build(command.Deps{ControlPlane: cp, IO: ios, NewSpinner: testSpinner(ios)})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: minRequiredFlags()})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := stderrBuf.String(); !strings.Contains(got, "✓ Tool created") {
		t.Fatalf("stderr missing success status line: %q", got)
	}
	// stdout must not be polluted by spinner frames.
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
	// Piped/redirected stderr (non-TTY): spinner is a Nop — no frames, no
	// status line — and the command still succeeds normally.
	toolID := "sdt-nop"
	cp := &fakeMixedControlPlane{resp: &ags.CreateSandboxToolResponseParams{ToolId: &toolID}}
	ios, stderrBuf := stderrIO(false)
	runtime, err := Module().Build(command.Deps{ControlPlane: cp, IO: ios, NewSpinner: testSpinner(ios)})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: minRequiredFlags()})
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
	if !strings.Contains(stdout.String(), toolID) {
		t.Fatalf("text output missing tool ID: %s", stdout.String())
	}
}

func TestModuleDescriptor(t *testing.T) {
	module := Module()
	spec := module.Descriptor.Spec
	if spec.ID != "tool.create" {
		t.Fatalf("spec ID = %q, want tool.create", spec.ID)
	}
	if module.Descriptor.Generated == nil {
		t.Fatalf("expected generated descriptor")
	}
}
