package create

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestModuleRendersCreatedDeploymentWithoutChangingJSONData(t *testing.T) {
	response := apivalue.Object{"Deployment": map[string]any{"DeploymentId": "dpl-create", "DeploymentName": "workspace-service", "Status": "ACTIVE", "Extension": true}}
	cp := &fakeControlPlane{response: response}
	runtime, err := Module().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"deployment-name": {Name: "deployment-name", Type: command.FlagString, String: "workspace-service", Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if cp.action != "CreateDeployment" || cp.request["DeploymentName"] != "workspace-service" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	if !reflect.DeepEqual(result.Data, response) {
		t.Fatalf("Data = %v, want original response", result.Data)
	}
	if len(result.Effects) != 1 || result.Effects[0].Kind != "create" || result.Effects[0].Resource != "deployment" || result.Effects[0].Id != "dpl-create" {
		t.Fatalf("Effects = %#v", result.Effects)
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "Name:          workspace-service") {
		t.Fatalf("text = %q", text.String())
	}
}

type fakeControlPlane struct {
	action   string
	request  map[string]any
	response apivalue.Object
}

func (f *fakeControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action, f.request = action, request
	return f.response, nil
}
