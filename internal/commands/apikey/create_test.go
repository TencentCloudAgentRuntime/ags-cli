package apikey

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

type fakeCreateMixedControlPlane struct {
	action  string
	request map[string]any
}

func (f *fakeCreateMixedControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	keyID, name, apiKey := "ak-unit", "unit-key", "secret"
	return apivalue.Object{"KeyId": keyID, "Name": name, "APIKey": apiKey}, nil
}

func TestCreateAPIKeyAndRendersText(t *testing.T) {
	ios, _, _, stderr := iostreams.Test()
	cp := &fakeCreateMixedControlPlane{}
	runtime, err := createDef().Build(command.Deps{IO: ios, ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"name": {Name: "name", Type: command.FlagString, String: "unit-key", Changed: true},
	}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "CreateAPIKey" || cp.request["Name"] != "unit-key" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	if result.Data.(map[string]any)["KeyId"] != "ak-unit" || len(result.Effects) != 1 {
		t.Fatalf("result = %#v", result)
	}
	var stdout bytes.Buffer
	result.Text(&stdout)
	if !strings.Contains(stdout.String(), "API key created: ak-unit") || !strings.Contains(stdout.String(), "APIKey:") {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Save this API key securely") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestCreateRejectsMissingName(t *testing.T) {
	runtime, err := createDef().Build(command.Deps{ControlPlane: &fakeCreateMixedControlPlane{}})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"name": {Name: "name", Type: command.FlagString},
	}})
	if err == nil || !strings.Contains(err.Error(), "API key name") {
		t.Fatalf("error = %v, want missing name", err)
	}
}
