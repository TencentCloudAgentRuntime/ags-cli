package instance

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

const customConfigurationDetailWithLivenessJSON = `{"Image":"img:latest","ImageRegistryType":"personal","LivenessProbe":{"HttpGet":{"Path":"/health","Port":8080}},"RestartPolicy":"Never","RestartConfig":{"MaxRestarts":0}}`

const customConfigurationDetailLegacyJSON = `{"Image":"img:latest","ImageRegistryType":"personal"}`

func decodeCustomConfigurationDetail(t *testing.T, payload string) map[string]any {
	t.Helper()
	var custom map[string]any
	if err := json.Unmarshal([]byte(payload), &custom); err != nil {
		t.Fatal(err)
	}
	return custom
}

func assertCustomConfigurationDetailLivenessPresent(t *testing.T, custom map[string]any) {
	t.Helper()
	if custom["RestartPolicy"] != "Never" {
		t.Fatalf("RestartPolicy = %#v", custom["RestartPolicy"])
	}
	restartConfig, ok := custom["RestartConfig"].(map[string]any)
	if !ok || restartConfig["MaxRestarts"] != json.Number("0") && restartConfig["MaxRestarts"] != float64(0) {
		t.Fatalf("RestartConfig = %#v", custom["RestartConfig"])
	}
	probe, ok := custom["LivenessProbe"].(map[string]any)
	if !ok {
		t.Fatalf("LivenessProbe = %#v", custom["LivenessProbe"])
	}
	httpGet, ok := probe["HttpGet"].(map[string]any)
	if !ok || httpGet["Path"] != "/health" {
		t.Fatalf("HttpGet = %#v", probe["HttpGet"])
	}
}

func assertCustomConfigurationDetailLivenessAbsent(t *testing.T, custom map[string]any) {
	t.Helper()
	for _, name := range []string{"LivenessProbe", "RestartPolicy", "RestartConfig"} {
		if _, ok := custom[name]; ok {
			t.Fatalf("%s was synthesized: %#v", name, custom)
		}
	}
}

func TestGetPreservesCustomConfigurationDetailLivenessFields(t *testing.T) {
	custom := decodeCustomConfigurationDetail(t, customConfigurationDetailWithLivenessJSON)
	result := getResult(apivalue.Object{"InstanceId": "ins-unit", "CustomConfiguration": custom})
	dataCustom, ok := result.Data.(map[string]any)["CustomConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("CustomConfiguration = %#v", result.Data)
	}
	assertCustomConfigurationDetailLivenessPresent(t, dataCustom)
}

func TestGetOmitsCustomConfigurationDetailLivenessWhenAbsent(t *testing.T) {
	custom := decodeCustomConfigurationDetail(t, customConfigurationDetailLegacyJSON)
	result := getResult(apivalue.Object{"InstanceId": "ins-unit", "CustomConfiguration": custom})
	dataCustom, ok := result.Data.(map[string]any)["CustomConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("CustomConfiguration = %#v", result.Data)
	}
	assertCustomConfigurationDetailLivenessAbsent(t, dataCustom)
}

func TestListPreservesCustomConfigurationDetailLivenessFields(t *testing.T) {
	custom := decodeCustomConfigurationDetail(t, customConfigurationDetailWithLivenessJSON)
	response := apivalue.Object{
		"InstanceSet": []any{map[string]any{
			"InstanceId": "ins-unit", "ToolName": "probe", "Status": "RUNNING",
			"CustomConfiguration": custom,
		}},
		"TotalCount": json.Number("1"),
	}
	result, err := instanceListResult(response, 0, nil, &command.Result{})
	if err != nil {
		t.Fatal(err)
	}
	items := result.Data.(map[string]any)["Items"].([]map[string]any)
	dataCustom, ok := items[0]["CustomConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("CustomConfiguration = %#v", items[0])
	}
	assertCustomConfigurationDetailLivenessPresent(t, dataCustom)
}

func TestListOmitsCustomConfigurationDetailLivenessWhenAbsent(t *testing.T) {
	custom := decodeCustomConfigurationDetail(t, customConfigurationDetailLegacyJSON)
	response := apivalue.Object{
		"InstanceSet": []any{map[string]any{
			"InstanceId": "ins-unit", "ToolName": "probe", "Status": "RUNNING",
			"CustomConfiguration": custom,
		}},
		"TotalCount": json.Number("1"),
	}
	result, err := instanceListResult(response, 0, nil, &command.Result{})
	if err != nil {
		t.Fatal(err)
	}
	items := result.Data.(map[string]any)["Items"].([]map[string]any)
	dataCustom, ok := items[0]["CustomConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("CustomConfiguration = %#v", items[0])
	}
	assertCustomConfigurationDetailLivenessAbsent(t, dataCustom)
}

func TestGetHandlerPreservesCustomConfigurationDetailLivenessFields(t *testing.T) {
	custom := decodeCustomConfigurationDetail(t, customConfigurationDetailWithLivenessJSON)
	cp := &fakeGetControlPlane{instance: apivalue.Object{
		"InstanceId": "ins-unit", "CustomConfiguration": custom,
	}}
	runtime, err := getDef().Build(command.Deps{Instances: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args:      []string{"ins-unit"},
		ArgValues: map[string]string{"instance-id": "ins-unit"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dataCustom, ok := result.Data.(map[string]any)["CustomConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("CustomConfiguration = %#v", result.Data)
	}
	assertCustomConfigurationDetailLivenessPresent(t, dataCustom)
}
