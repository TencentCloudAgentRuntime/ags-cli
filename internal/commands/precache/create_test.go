package precache

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type fakeMixedControlPlane struct {
	action  string
	request map[string]any
}

func (f *fakeMixedControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	return apivalue.Object{}, nil
}

func TestCreateTaskAndRendersOK(t *testing.T) {
	cp := &fakeMixedControlPlane{}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"image":               {Name: "image", Type: command.FlagString, String: "nginx", Changed: true},
		"image-registry-type": {Name: "image-registry-type", Type: command.FlagString, String: "personal", Changed: true},
	}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "CreatePreCacheImageTask" || cp.request["Image"] != "nginx" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "OK") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestCreateRejectsMissingRequiredFields(t *testing.T) {
	cp := &fakeMixedControlPlane{}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"image": {Name: "image", Type: command.FlagString, String: "nginx", Changed: true},
	}})
	if err == nil || !strings.Contains(err.Error(), "--image-registry-type is required") {
		t.Fatalf("error = %v, want missing required field error", err)
	}
	if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" {
		t.Fatalf("error = %#v, want MISSING_REQUIRED_FLAG", err)
	}
}

func TestCreateWithRegistryCredentialOnly(t *testing.T) {
	cp := &fakeMixedControlPlane{}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"image":                 {Name: "image", Type: command.FlagString, String: "registry.example.com/app:v1", Changed: true},
		"image-registry-type":   {Name: "image-registry-type", Type: command.FlagString, String: "custom", Changed: true},
		"image-registry-config": {Name: "image-registry-config", Type: command.FlagString, String: `{"CredentialId":"agc-test"}`, Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	config, ok := cp.request["ImageRegistryConfig"].(map[string]any)
	if !ok || len(config) != 1 || config["CredentialId"] != "agc-test" {
		t.Fatalf("request=%#v", cp.request)
	}
	for _, key := range []string{"PreCacheType", "IdleTTL"} {
		if _, ok := cp.request[key]; ok {
			t.Fatalf("unexpected %s in request=%#v", key, cp.request)
		}
	}
}

func TestCreateVolumeWithIdleTTLZero(t *testing.T) {
	cp := &fakeMixedControlPlane{}
	runtime, err := createDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"image":               {Name: "image", Type: command.FlagString, String: "nginx:latest", Changed: true},
		"image-registry-type": {Name: "image-registry-type", Type: command.FlagString, String: "personal", Changed: true},
		"pre-cache-type":      {Name: "pre-cache-type", Type: command.FlagString, String: "image_volume", Changed: true},
		"idle-ttl":            {Name: "idle-ttl", Type: command.FlagString, String: "0", Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cp.request["ImageRegistryConfig"]; ok || cp.request["IdleTTL"] != "0" || cp.request["PreCacheType"] != "image_volume" {
		t.Fatalf("request=%#v", cp.request)
	}
}
