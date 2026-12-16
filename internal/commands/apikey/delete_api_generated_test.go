package apikey

import (
	"context"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestGeneratedBindingBuildsDeleteAPIKeyRequest(t *testing.T) {
	module := apicli.NewDef(apicli.BindingFor("apikey.delete"))
	cp := &fakeControlPlane{}
	runtime, err := module.Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		ArgValues: map[string]string{"key-id": "ak-unit"},
		Flags:     map[string]command.FlagValue{},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "DeleteAPIKey" || cp.request["KeyId"] != "ak-unit" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
}
