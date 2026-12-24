package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type fakeUpdateControlPlane struct {
	action   string
	request  map[string]any
	err      error
	calls    int
	getCalls int
}

func (f *fakeUpdateControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"ok": true}, nil
}

func (f *fakeUpdateControlPlane) GetTool(_ context.Context, toolID string) (apivalue.Object, error) {
	f.getCalls++
	status := "ACTIVE"
	return apivalue.Object{"ToolId": toolID, "Status": status}, nil
}

func TestUpdateWaitsAfterUpdatingExactlyOnce(t *testing.T) {
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp, Tools: cp, Wait: &resourcewait.Options{Interval: 50 * time.Millisecond, Timeout: 10 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	const toolID = "sdt-unit"
	result, err := runtime.Handler.Run(t.Context(), command.Request{
		Args:      []string{toolID},
		ArgValues: map[string]string{"tool-id": toolID},
		Flags: map[string]command.FlagValue{
			"description": {Name: "description", Type: command.FlagString, String: "updated", Changed: true},
			"request":     {Name: "request", Type: command.FlagString},
			"wait":        {Name: "wait", Type: command.FlagBool, Bool: true, Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cp.calls != 1 || cp.getCalls != 1 || cp.request["ToolId"] != toolID {
		t.Fatalf("Call = %d, GetTool = %d, request = %#v", cp.calls, cp.getCalls, cp.request)
	}
	if want := (output.Effect{Kind: "update", Resource: "tool", Id: "sdt-unit"}); len(result.Effects) != 1 || result.Effects[0] != want {
		t.Fatalf("effects = %+v, want %+v", result.Effects, want)
	}
	tool := result.Data.(map[string]any)
	if tool["Status"] != "ACTIVE" || tool["ToolId"] != toolID {
		t.Fatalf("result = %#v, want active tool %q", tool, toolID)
	}
}

func TestUpdateBuildsUpdateRequest(t *testing.T) {
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(t.Context(), command.Request{
		Args:      []string{"sdt-unit"},
		ArgValues: map[string]string{"tool-id": "sdt-unit"},
		Flags: map[string]command.FlagValue{
			"description":           {Name: "description", Type: command.FlagString, String: "updated", Changed: true},
			"network-configuration": {Name: "network-configuration", Type: command.FlagString, String: `{"NetworkMode":"SANDBOX"}`, Changed: true},
			"tags":                  {Name: "tags", Type: command.FlagString, String: `[{"Key":"env","Value":"unit"}]`, Changed: true},
			"request":               {Name: "request", Type: command.FlagString},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if want := (output.Effect{Kind: "update", Resource: "tool", Id: "sdt-unit"}); len(result.Effects) != 1 || result.Effects[0] != want {
		t.Fatalf("effects = %+v, want %+v", result.Effects, want)
	}
	if cp.action != "UpdateSandboxTool" {
		t.Fatalf("action = %q", cp.action)
	}
	if cp.request["ToolId"] != "sdt-unit" || cp.request["Description"] != "updated" {
		t.Fatalf("request = %#v", cp.request)
	}
	network, ok := cp.request["NetworkConfiguration"].(map[string]any)
	if !ok || network["NetworkMode"] != "SANDBOX" {
		t.Fatalf("NetworkConfiguration = %#v", cp.request["NetworkConfiguration"])
	}
	tags, ok := cp.request["Tags"].([]any)
	if !ok || len(tags) != 1 {
		t.Fatalf("Tags = %#v", cp.request["Tags"])
	}
	tag, ok := tags[0].(map[string]any)
	if !ok || tag["Key"] != "env" || tag["Value"] != "unit" {
		t.Fatalf("Tags = %#v", cp.request["Tags"])
	}
}

func TestUpdateBuildsComputerConfigurationFromSupportedInputs(t *testing.T) {
	const payload = `{"WAAConfiguration":{"ImageId":"img-unit"},"OSWorldConfiguration":{"Version":"osworld2"}}`
	filePath := filepath.Join(t.TempDir(), "computer-configuration.json")
	if err := os.WriteFile(filePath, []byte(payload), 0o600); err != nil {
		t.Fatalf("write ComputerConfiguration fixture: %v", err)
	}

	tests := []struct {
		name  string
		flag  command.FlagValue
		stdin string
	}{
		{
			name: "direct JSON",
			flag: command.FlagValue{Name: "computer-configuration", Type: command.FlagString, String: payload, Changed: true},
		},
		{
			name: "file",
			flag: command.FlagValue{Name: "computer-configuration", Type: command.FlagString, String: "@" + filePath, Changed: true},
		},
		{
			name:  "stdin",
			flag:  command.FlagValue{Name: "computer-configuration", Type: command.FlagString, String: "-", Changed: true},
			stdin: payload,
		},
		{
			name: "request",
			flag: command.FlagValue{Name: "request", Type: command.FlagString, String: `{"ComputerConfiguration":` + payload + `}`, Changed: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeUpdateControlPlane{}
			runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			req := command.Request{
				Args:      []string{"sdt-unit"},
				ArgValues: map[string]string{"tool-id": "sdt-unit"},
				Flags:     map[string]command.FlagValue{tc.flag.Name: tc.flag},
			}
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

func TestUpdateBuildsWAAComputerConfigurationNestedFields(t *testing.T) {
	const payload = `{"WAAConfiguration":{"Resolution":{"Width":1920,"Height":1080},"InitScript":{"Type":"powershell","Content":"ok","TimeoutSeconds":120}}}`
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if _, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-test"},
		ArgValues: map[string]string{"tool-id": "sdt-test"},
		Flags: map[string]command.FlagValue{
			"computer-configuration": {Name: "computer-configuration", Type: command.FlagString, String: payload, Changed: true},
		},
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	waa := cp.request["ComputerConfiguration"].(map[string]any)["WAAConfiguration"].(map[string]any)
	if _, ok := waa["ImageId"]; ok {
		t.Fatalf("unexpected ImageId in update payload: %#v", waa)
	}
	resolution := waa["Resolution"].(map[string]any)
	if resolution["Width"] != json.Number("1920") {
		t.Fatalf("Resolution = %#v", resolution)
	}
}

func TestUpdateRejectsMissingUpdateField(t *testing.T) {
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-unit"},
		ArgValues: map[string]string{"tool-id": "sdt-unit"},
		Flags: map[string]command.FlagValue{
			"request": {Name: "request", Type: command.FlagString},
		},
	})
	if err == nil {
		t.Fatalf("expected missing update field error")
	}
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" {
		t.Fatalf("error = %v, want MISSING_REQUIRED_FLAG", err)
	}
	if !strings.Contains(cliErr.Failure.Message, "--log-configuration") {
		t.Fatalf("message = %q, want --log-configuration", cliErr.Failure.Message)
	}
}

func TestUpdateOmitsLogConfigurationWhenUnset(t *testing.T) {
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-unit"},
		ArgValues: map[string]string{"tool-id": "sdt-unit"},
		Flags: map[string]command.FlagValue{
			"description": {Name: "description", Type: command.FlagString, String: "updated", Changed: true},
			"request":     {Name: "request", Type: command.FlagString},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cp.request["LogConfiguration"]; ok {
		t.Fatalf("LogConfiguration sent although omitted: %#v", cp.request)
	}
}

func TestUpdateLogConfigurationSatisfiesRequiredField(t *testing.T) {
	const payload = `{"CLSConfig":{"TopicId":"topic-unit"},"LogSources":{"Files":["/logs/app.log"]}}`
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-unit"},
		ArgValues: map[string]string{"tool-id": "sdt-unit"},
		Flags: map[string]command.FlagValue{
			"log-configuration": {Name: "log-configuration", Type: command.FlagString, String: payload, Changed: true},
			"request":           {Name: "request", Type: command.FlagString},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	logConfiguration, ok := cp.request["LogConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("LogConfiguration = %#v", cp.request["LogConfiguration"])
	}
	cls := logConfiguration["CLSConfig"].(map[string]any)
	if cls["TopicId"] != "topic-unit" {
		t.Fatalf("TopicId = %#v", cls["TopicId"])
	}
	files := logConfiguration["LogSources"].(map[string]any)["Files"].([]any)
	if len(files) != 1 || files[0] != "/logs/app.log" {
		t.Fatalf("Files = %#v", files)
	}
}

func TestUpdateBuildsLogConfigurationFromSupportedInputs(t *testing.T) {
	const payload = `{"CLSConfig":{"TopicId":"topic-unit"},"LogSources":{"Files":["/logs/app.log"]}}`
	requestPayload := `{"LogConfiguration":` + payload + `}`
	filePath := filepath.Join(t.TempDir(), "log-configuration.json")
	if err := os.WriteFile(filePath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		flag  command.FlagValue
		stdin string
	}{
		{name: "direct JSON", flag: command.FlagValue{Name: "log-configuration", Type: command.FlagString, String: payload, Changed: true}},
		{name: "file", flag: command.FlagValue{Name: "log-configuration", Type: command.FlagString, String: "@" + filePath, Changed: true}},
		{name: "stdin", flag: command.FlagValue{Name: "log-configuration", Type: command.FlagString, String: "-", Changed: true}, stdin: payload},
		{name: "request", flag: command.FlagValue{Name: "request", Type: command.FlagString, String: requestPayload, Changed: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeUpdateControlPlane{}
			runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatal(err)
			}
			req := command.Request{
				Args:      []string{"sdt-unit"},
				ArgValues: map[string]string{"tool-id": "sdt-unit"},
				Flags:     map[string]command.FlagValue{tc.flag.Name: tc.flag},
			}
			if tc.stdin != "" {
				req.Stdin = strings.NewReader(tc.stdin)
			}
			if _, err := runtime.Handler.Run(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			logConfiguration, ok := cp.request["LogConfiguration"].(map[string]any)
			if !ok {
				t.Fatalf("LogConfiguration = %#v", cp.request["LogConfiguration"])
			}
			if logConfiguration["CLSConfig"] == nil || logConfiguration["LogSources"] == nil {
				t.Fatalf("LogConfiguration = %#v", logConfiguration)
			}
		})
	}
}

func TestUpdateMergesPositionalIntoRequest(t *testing.T) {
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-unit"},
		ArgValues: map[string]string{"tool-id": "sdt-unit"},
		Flags: map[string]command.FlagValue{
			"request": {Name: "request", Type: command.FlagString, String: `{"Description":"from-json"}`, Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.request["ToolId"] != "sdt-unit" || cp.request["Description"] != "from-json" {
		t.Fatalf("request = %#v", cp.request)
	}
}

func TestUpdateReturnsExecutorError(t *testing.T) {
	cp := &fakeUpdateControlPlane{err: errors.New("remote boom")}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-unit"},
		ArgValues: map[string]string{"tool-id": "sdt-unit"},
		Flags: map[string]command.FlagValue{
			"description": {Name: "description", Type: command.FlagString, String: "updated", Changed: true},
			"request":     {Name: "request", Type: command.FlagString},
		},
	})
	if err == nil || err.Error() != "remote boom" {
		t.Fatalf("error = %v, want remote boom", err)
	}
}

func TestUpdateRequiresToolIDBeforeUpdating(t *testing.T) {
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"request": {Name: "request", Type: command.FlagString, String: `{"Description":"updated"}`, Changed: true},
	}})
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "MISSING_REQUIRED_ARG" {
		t.Fatalf("error = %v, want MISSING_REQUIRED_ARG", err)
	}
	if cp.calls != 0 || cp.getCalls != 0 {
		t.Fatalf("Call = %d, GetTool = %d, want no API calls", cp.calls, cp.getCalls)
	}
}

var _ apicli.ControlPlane = (*fakeUpdateControlPlane)(nil)

func TestToolWaitRequiresGetterBeforeMutation(t *testing.T) {
	for _, def := range []command.Def{createDef(), updateDef()} {
		t.Run(def.Spec.ID, func(t *testing.T) {
			cp := &fakeUpdateControlPlane{}
			rt, err := def.Build(command.Deps{ControlPlane: cp})
			if err != nil {
				t.Fatal(err)
			}
			req := command.Request{Flags: minRequiredFlags()}
			if def.Spec.ID == "tool.update" {
				req.ArgValues = map[string]string{"tool-id": "sdt-unit"}
				req.Flags = map[string]command.FlagValue{"description": {String: "updated", Changed: true}}
			}
			req.Flags["wait"] = command.FlagValue{Bool: true}
			_, err = rt.Handler.Run(t.Context(), req)
			if err == nil || !strings.Contains(err.Error(), "GetTool") || cp.calls != 0 {
				t.Fatalf("calls=%d err=%v", cp.calls, err)
			}
		})
	}
}
