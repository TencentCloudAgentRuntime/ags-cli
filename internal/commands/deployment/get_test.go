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

func TestGetRendersDeploymentDetailsAndMapsPositionalID(t *testing.T) {
	id, name := "dpl-get", "workspace-service"
	response := apivalue.Object{"Deployment": apivalue.Object{"DeploymentId": id, "DeploymentName": name}}
	cp := &recordingControlPlane{response: response}
	runtime, err := detailsDef("deployment.get", "").Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{ArgValues: map[string]string{"deployment-id": id}})
	if err != nil {
		t.Fatal(err)
	}
	if cp.action != "DescribeDeployment" || cp.request["DeploymentId"] != id {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	if !reflect.DeepEqual(result.Data, response) {
		t.Fatal("JSON data was normalized instead of preserved")
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "ID:            dpl-get") {
		t.Fatalf("text = %q", text.String())
	}
}
