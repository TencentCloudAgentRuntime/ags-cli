package apikey

import (
	"context"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestGeneratedBindingBuildsListAPIKeysRequest(t *testing.T) {
	module := apicli.NewDef(apicli.BindingFor("apikey.list"))
	if len(module.Spec.Flags) != 0 {
		t.Fatalf("apikey.list should not expose --request: %#v", module.Spec.Flags)
	}
	cp := &fakeControlPlane{}
	runtime, err := module.Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "DescribeAPIKeyList" || len(cp.request) != 0 {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
}
