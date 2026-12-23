package precache

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestGetTaskAndRendersOK(t *testing.T) {
	cp := &fakeMixedControlPlane{}
	runtime, err := getDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		ArgValues: map[string]string{"image-digest": "sha256:unit"},
		Flags: map[string]command.FlagValue{
			"image":               {Name: "image", Type: command.FlagString, String: "nginx", Changed: true},
			"image-registry-type": {Name: "image-registry-type", Type: command.FlagString, String: "personal", Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if cp.action != "DescribePreCacheImageTask" || cp.request["ImageDigest"] != "sha256:unit" {
		t.Fatalf("action=%q request=%#v", cp.action, cp.request)
	}
	var text bytes.Buffer
	result.Text(&text)
	if !strings.Contains(text.String(), "OK") {
		t.Fatalf("text = %q", text.String())
	}
}

func TestVolumeIDSelector(t *testing.T) {
	cp := &fakeMixedControlPlane{}
	runtime, err := getDef().Build(command.Deps{ControlPlane: cp})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
		"pre-cache-type":     {Name: "pre-cache-type", Type: command.FlagString, String: "image_volume", Changed: true},
		"pre-cache-image-id": {Name: "pre-cache-image-id", Type: command.FlagString, String: "pcvol-test", Changed: true},
	}})
	if err != nil || len(cp.request) != 2 || cp.request["PreCacheImageId"] != "pcvol-test" || cp.request["PreCacheType"] != "image_volume" {
		t.Fatalf("request=%v err=%v", cp.request, err)
	}
}
