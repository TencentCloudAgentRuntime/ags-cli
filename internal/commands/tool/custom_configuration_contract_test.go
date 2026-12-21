package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

const customConfigurationLivenessPayload = `{"LivenessProbe":{"HttpGet":{"Path":"/health","Port":8080,"Scheme":"HTTP"},"InitialDelaySeconds":30,"TimeoutSeconds":3,"PeriodSeconds":10,"SuccessThreshold":1,"FailureThreshold":3},"RestartPolicy":"Always","RestartConfig":{"MaxRestarts":0,"StableDurationSeconds":300,"MaxIntervalSeconds":60}}`

func assertCustomConfigurationLiveness(t *testing.T, custom map[string]any) {
	t.Helper()
	probe, ok := custom["LivenessProbe"].(map[string]any)
	if !ok {
		t.Fatalf("LivenessProbe = %#v", custom["LivenessProbe"])
	}
	httpGet, ok := probe["HttpGet"].(map[string]any)
	if !ok || httpGet["Path"] != "/health" || httpGet["Port"] != json.Number("8080") || httpGet["Scheme"] != "HTTP" {
		t.Fatalf("HttpGet = %#v", probe["HttpGet"])
	}
	if custom["RestartPolicy"] != "Always" {
		t.Fatalf("RestartPolicy = %#v", custom["RestartPolicy"])
	}
	restart, ok := custom["RestartConfig"].(map[string]any)
	if !ok || restart["MaxRestarts"] != json.Number("0") {
		t.Fatalf("RestartConfig = %#v", custom["RestartConfig"])
	}
}

func TestCreateBuildsCustomConfigurationLivenessFromSupportedInputs(t *testing.T) {
	requestPayload := `{"ToolName":"my-tool","ToolType":"custom","NetworkConfiguration":{"NetworkMode":"SANDBOX"},"CustomConfiguration":` + customConfigurationLivenessPayload + `}`
	filePath := filepath.Join(t.TempDir(), "custom-configuration.json")
	if err := os.WriteFile(filePath, []byte(customConfigurationLivenessPayload), 0o600); err != nil {
		t.Fatal(err)
	}
	flags := minRequiredFlags()
	flags = withChanged(flags, "tool-type", "custom")
	flags = withChanged(flags, "role-arn", "qcs::cam::uin/100000:roleName/my-role")
	tests := []struct {
		name  string
		flags map[string]command.FlagValue
		stdin string
	}{
		{"direct JSON", withChanged(flags, "custom-configuration", customConfigurationLivenessPayload), ""},
		{"file", withChanged(flags, "custom-configuration", "@"+filePath), ""},
		{"stdin", withChanged(flags, "custom-configuration", "-"), customConfigurationLivenessPayload},
		{"request", withChanged(allToolCreateFlags(), "request", requestPayload), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cp := &fakeCreateMixedControlPlane{resp: apivalue.Object{"ToolId": "sdt-test"}}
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
			if !ok {
				t.Fatalf("CustomConfiguration = %#v", cp.request["CustomConfiguration"])
			}
			assertCustomConfigurationLiveness(t, custom)
		})
	}
}

func TestUpdateBuildsCustomConfigurationLivenessFromSupportedInputs(t *testing.T) {
	requestPayload := `{"CustomConfiguration":` + customConfigurationLivenessPayload + `}`
	filePath := filepath.Join(t.TempDir(), "custom-configuration.json")
	if err := os.WriteFile(filePath, []byte(customConfigurationLivenessPayload), 0o600); err != nil {
		t.Fatal(err)
	}
	base := map[string]command.FlagValue{
		"request": {Name: "request", Type: command.FlagString},
	}
	tests := []struct {
		name  string
		flags map[string]command.FlagValue
		stdin string
	}{
		{"direct JSON", withUpdateFlag(base, "custom-configuration", customConfigurationLivenessPayload), ""},
		{"file", withUpdateFlag(base, "custom-configuration", "@"+filePath), ""},
		{"stdin", withUpdateFlag(base, "custom-configuration", "-"), customConfigurationLivenessPayload},
		{"request", withUpdateFlag(base, "request", requestPayload), ""},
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
				Flags:     tc.flags,
			}
			if tc.stdin != "" {
				req.Stdin = strings.NewReader(tc.stdin)
			}
			if _, err := runtime.Handler.Run(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			custom, ok := cp.request["CustomConfiguration"].(map[string]any)
			if !ok {
				t.Fatalf("CustomConfiguration = %#v", cp.request["CustomConfiguration"])
			}
			assertCustomConfigurationLiveness(t, custom)
		})
	}
}

func TestUpdateCustomConfigurationRestartPolicyNever(t *testing.T) {
	payload := `{"RestartPolicy":"Never","RestartConfig":{"MaxRestarts":5}}`
	cp := &fakeUpdateControlPlane{}
	runtime, err := updateDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"sdt-unit"},
		ArgValues: map[string]string{"tool-id": "sdt-unit"},
		Flags: map[string]command.FlagValue{
			"custom-configuration": {Name: "custom-configuration", Type: command.FlagString, String: payload, Changed: true},
			"request":              {Name: "request", Type: command.FlagString},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	custom := cp.request["CustomConfiguration"].(map[string]any)
	if custom["RestartPolicy"] != "Never" {
		t.Fatalf("RestartPolicy = %#v", custom["RestartPolicy"])
	}
}

func TestGetPreservesCustomConfigurationLivenessFields(t *testing.T) {
	cp := &fakeGetControlPlane{tools: []any{map[string]any{
		"ToolId": "sdt-unit",
		"CustomConfiguration": map[string]any{
			"Image":         "repo/app:latest",
			"LivenessProbe": map[string]any{"HttpGet": map[string]any{"Path": "/health", "Port": json.Number("8080")}},
			"RestartPolicy": "Never",
			"RestartConfig": map[string]any{"MaxRestarts": json.Number("0")},
		},
	}}}
	runtime, err := getDef().Build(command.Deps{Tools: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Args: []string{"sdt-unit"}})
	if err != nil {
		t.Fatal(err)
	}
	custom := result.Data.(map[string]any)["CustomConfiguration"].(map[string]any)
	probe, ok := custom["LivenessProbe"].(map[string]any)
	if !ok {
		t.Fatalf("LivenessProbe = %#v", custom["LivenessProbe"])
	}
	httpGet, ok := probe["HttpGet"].(map[string]any)
	if !ok || httpGet["Path"] != "/health" || httpGet["Port"] != json.Number("8080") {
		t.Fatalf("LivenessProbe.HttpGet = %#v", probe["HttpGet"])
	}
	if custom["RestartPolicy"] != "Never" {
		t.Fatalf("RestartPolicy = %#v", custom["RestartPolicy"])
	}
	restart, ok := custom["RestartConfig"].(map[string]any)
	if !ok || restart["MaxRestarts"] != json.Number("0") {
		t.Fatalf("RestartConfig = %#v", custom["RestartConfig"])
	}
}

func TestGetOmitsCustomConfigurationLivenessWhenAbsent(t *testing.T) {
	cp := &fakeGetControlPlane{tools: []any{map[string]any{
		"ToolId": "sdt-unit",
		"CustomConfiguration": map[string]any{
			"Image": "repo/app:latest",
		},
	}}}
	runtime, err := getDef().Build(command.Deps{Tools: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Args: []string{"sdt-unit"}})
	if err != nil {
		t.Fatal(err)
	}
	custom := result.Data.(map[string]any)["CustomConfiguration"].(map[string]any)
	for _, name := range []string{"LivenessProbe", "RestartPolicy", "RestartConfig"} {
		if _, ok := custom[name]; ok {
			t.Fatalf("%s was synthesized: %#v", name, custom)
		}
	}
}

func TestListPreservesCustomConfigurationLivenessFields(t *testing.T) {
	response := apivalue.Object{
		"SandboxToolSet": []any{map[string]any{
			"ToolId": "sdt-unit", "ToolName": "probe", "ToolType": "custom", "Status": "ACTIVE",
			"CustomConfiguration": map[string]any{
				"Image":         "repo/app:latest",
				"LivenessProbe": map[string]any{"HttpGet": map[string]any{"Path": "/health", "Port": json.Number("8080")}},
				"RestartPolicy": "Never",
				"RestartConfig": map[string]any{"MaxRestarts": json.Number("0")},
			},
		}},
		"TotalCount": json.Number("1"),
	}
	result, err := toolListResult(response, 0, nil, &command.Result{})
	if err != nil {
		t.Fatal(err)
	}
	items := result.Data.(map[string]any)["Items"].([]map[string]any)
	custom := items[0]["CustomConfiguration"].(map[string]any)
	probe, ok := custom["LivenessProbe"].(map[string]any)
	if !ok {
		t.Fatalf("LivenessProbe = %#v", custom["LivenessProbe"])
	}
	httpGet, ok := probe["HttpGet"].(map[string]any)
	if !ok || httpGet["Path"] != "/health" || httpGet["Port"] != json.Number("8080") {
		t.Fatalf("LivenessProbe.HttpGet = %#v", probe["HttpGet"])
	}
	if custom["RestartPolicy"] != "Never" {
		t.Fatalf("RestartPolicy = %#v", custom["RestartPolicy"])
	}
	restart, ok := custom["RestartConfig"].(map[string]any)
	if !ok || restart["MaxRestarts"] != json.Number("0") {
		t.Fatalf("RestartConfig = %#v", custom["RestartConfig"])
	}
}

func TestListOmitsCustomConfigurationLivenessWhenAbsent(t *testing.T) {
	response := apivalue.Object{
		"SandboxToolSet": []any{map[string]any{
			"ToolId": "sdt-unit", "ToolName": "probe", "ToolType": "custom", "Status": "ACTIVE",
			"CustomConfiguration": map[string]any{"Image": "repo/app:latest"},
		}},
		"TotalCount": json.Number("1"),
	}
	result, err := toolListResult(response, 0, nil, &command.Result{})
	if err != nil {
		t.Fatal(err)
	}
	items := result.Data.(map[string]any)["Items"].([]map[string]any)
	custom := items[0]["CustomConfiguration"].(map[string]any)
	for _, name := range []string{"LivenessProbe", "RestartPolicy", "RestartConfig"} {
		if _, ok := custom[name]; ok {
			t.Fatalf("%s was synthesized: %#v", name, custom)
		}
	}
}

func withUpdateFlag(flags map[string]command.FlagValue, name, value string) map[string]command.FlagValue {
	out := map[string]command.FlagValue{}
	for k, v := range flags {
		out[k] = v
	}
	out[name] = command.FlagValue{Name: name, Type: command.FlagString, String: value, Changed: true}
	return out
}
