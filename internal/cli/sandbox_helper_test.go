package cli

import (
	"fmt"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil/cloudmock"
)

// testHome puts the token cache in a directory the test owns, so a real
// ~/.agr/tokens.json never participates.
func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestOverlayAcquiresOnceAtConnectAndLeavesCacheOnStop(t *testing.T) {
	t.Cleanup(startSecretScope())
	testHome(t)
	const id = "ins-overlay"
	const secret = "overlay-mock-token"
	var calls []string
	cloudmock.Install(t, func(action string, request map[string]any) (map[string]any, error) {
		calls = append(calls, action)
		if action != "StartSandboxInstance" && request["InstanceId"] != id {
			t.Fatalf("unexpected %s request: %v", action, request)
		}
		switch action {
		case "StartSandboxInstance":
			if len(request) != 1 || request["ToolId"] != "sdt-test" {
				t.Fatalf("unexpected start request: %v", request)
			}
			return map[string]any{"Instance": map[string]any{"InstanceId": id, "AuthMode": "TOKEN"}}, nil
		case "AcquireSandboxInstanceToken":
			return map[string]any{"Token": secret}, nil
		case "StopSandboxInstance":
			return map[string]any{}, nil
		default:
			t.Fatalf("unexpected action %s", action)
			return nil, nil
		}
	})
	deps := registryRuntimeDeps("instance.exec")
	got, err := deps.OverlayCreate(t.Context(), "", "sdt-test")
	if err != nil || got != id || len(calls) != 1 {
		t.Fatalf("start: %q %v calls=%v", got, err, calls)
	}
	if _, err := deps.Sandbox(t.Context(), got); err != nil {
		t.Fatal(err)
	}
	if redactSensitive(secret) == secret {
		t.Error("acquired token was not masked")
	}
	if err := deps.OverlayDelete(t.Context(), got); err != nil {
		t.Fatal(err)
	}
	cache, err := token.NewCache()
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := cache.Get(id); !ok || value != secret {
		t.Fatal("overlay cleanup evicted the cached token")
	}
	if fmt.Sprint(calls) != "[StartSandboxInstance AcquireSandboxInstanceToken StopSandboxInstance]" {
		t.Errorf("unexpected overlay calls: %v", calls)
	}
}
