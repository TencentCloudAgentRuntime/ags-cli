package tool

import (
	"context"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

type fakeListControlPlane struct {
	action  string
	request map[string]any
}

func (f *fakeListControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	return map[string]any{"ok": true}, nil
}

func TestGeneratedBindingBuildsListToolsRequest(t *testing.T) {
	cp := &fakeListControlPlane{}
	runtime, err := apicli.NewDef(apicli.BindingFor("tool.list")).Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"tool-ids": {Name: "tool-ids", Type: command.FlagStringArray, Strings: []string{"sdt-a"}, Changed: true},
			"limit":    {Name: "limit", Type: command.FlagInt, Int: 20, Changed: true},
			"filters":  {Name: "filters", Type: command.FlagString, String: `[{"Name":"Tag","Values":["env=unit"]}]`, Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "DescribeSandboxToolList" || cp.request["Limit"] != 20 {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	ids := cp.request["ToolIds"].([]string)
	if len(ids) != 1 || ids[0] != "sdt-a" {
		t.Fatalf("ToolIds = %#v", cp.request["ToolIds"])
	}
	filters, ok := cp.request["Filters"].([]any)
	if !ok || len(filters) != 1 {
		t.Fatalf("Filters = %#v", cp.request["Filters"])
	}
}
