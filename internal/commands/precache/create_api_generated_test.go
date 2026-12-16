package precache

import (
	"context"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

type recordingControlPlane struct {
	action  string
	request map[string]any
}

func (f *recordingControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	return map[string]any{"ok": true}, nil
}

func TestGeneratedBindingBuildsCreatePrecacheRequest(t *testing.T) {
	cp := &recordingControlPlane{}
	runtime, err := apicli.NewDef(apicli.BindingFor("pre-cache-image-task.create")).Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"image":               {Name: "image", Type: command.FlagString, String: "nginx:latest", Changed: true},
			"image-registry-type": {Name: "image-registry-type", Type: command.FlagString, String: "personal", Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "CreatePreCacheImageTask" || cp.request["Image"] != "nginx:latest" || cp.request["ImageRegistryType"] != "personal" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
}
