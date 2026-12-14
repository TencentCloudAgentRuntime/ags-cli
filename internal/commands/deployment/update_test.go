package deployment

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestUpdateRendersModifiedDeploymentAndPreservesResponse(t *testing.T) {
	id, name := "dpl-update", "workspace-service"
	response := apivalue.Object{"Deployment": apivalue.Object{"DeploymentId": id, "DeploymentName": name}}
	cp := &recordingControlPlane{response: response}
	runtime, err := detailsDef("deployment.update", "update").Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{ArgValues: map[string]string{"deployment-id": id}})
	if err != nil {
		t.Fatal(err)
	}
	if cp.action != "ModifyDeployment" || cp.request["DeploymentId"] != id || !reflect.DeepEqual(result.Data, response) {
		t.Fatalf("action=%q request=%#v data=%T", cp.action, cp.request, result.Data)
	}
	if len(result.Effects) != 1 || result.Effects[0].Kind != "update" || result.Effects[0].Resource != "deployment" || result.Effects[0].Id != id {
		t.Fatalf("Effects = %#v", result.Effects)
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "Name:          workspace-service") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestUpdatePreservesExplicitEmptyTags(t *testing.T) {
	id := "dpl-update"
	response := apivalue.Object{"Deployment": apivalue.Object{"DeploymentId": id}}
	cp := &recordingControlPlane{response: response}
	runtime, err := detailsDef("deployment.update", "update").Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		ArgValues: map[string]string{"deployment-id": id},
		Flags: map[string]command.FlagValue{
			"tags": {Name: "tags", Type: command.FlagString, String: "[]", Changed: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tags, ok := cp.request["Tags"].([]any)
	if !ok || tags == nil || len(tags) != 0 {
		t.Fatalf("Tags = %#v, want explicit empty array", cp.request["Tags"])
	}
}
