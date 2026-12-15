package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
)

func TestCreateAndDebugPersistTokensOnlyForMappedStarts(t *testing.T) {
	const start = "StartSandboxInstance"
	const acquire = "AcquireSandboxInstanceToken"
	for _, tc := range []struct {
		name    string
		args    []string
		actions []string
	}{
		{"create", []string{"instance", "create", "--tool-id", "sdt-source"}, []string{start, acquire}},
		{"clone", []string{"instance", "create", "--source-instance-id", "ins-source"}, []string{start, acquire}},
		{"snapshot", []string{"instance", "create", "--snapshot-id", "snapshot-test"}, []string{start, acquire}},
		{"debug", []string{"instance", "debug", "--tool-id", "sdt-source"}, []string{"DescribeSandboxToolList", "CreateSandboxTool", "DescribeSandboxToolList", start, acquire, "DescribeSandboxInstanceList"}},
		{"raw", []string{"api", "call", start, "--request", `{"ToolId":"sdt-source"}`}, []string{start}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, requests := cleanupPolicyServer(t, func(action string, _ map[string]any) string {
				switch action {
				case "DescribeSandboxToolList":
					return `{"Response":{"SandboxToolSet":[{
 "ToolId":"sdt-source","ToolType":"custom","RoleArn":"qcs::role","Status":"ACTIVE","ToolName":"source",
 "CustomConfiguration":{"Image":"example.invalid/image","ImageRegistryType":"personal"}
 }]}}`
				case "CreateSandboxTool":
					return `{"Response":{"ToolId":"sdt-debug"}}`
				case start:
					return `{"Response":{"Instance":{"InstanceId":"ins-new","Status":"RUNNING","AuthMode":"TOKEN"}}}`
				case acquire:
					return `{"Response":{"Token":"mock-access-token"}}`
				case "DescribeSandboxInstanceList":
					return `{"Response":{"InstanceSet":[{"InstanceId":"ins-new","Status":"RUNNING"}]}}`
				default:
					t.Errorf("unexpected %s", action)
					return `{"Response":{}}`
				}
			})
			home := t.TempDir()
			stdout, stderr, err := runTokenCLI(t, server, home, nil, append(tc.args, "-o", "json"))
			if err != nil || !json.Valid([]byte(stdout)) {
				t.Fatalf("run: %v %s %s", err, stdout, stderr)
			}
			var actions []string
			for len(requests) > 0 {
				actions = append(actions, (<-requests).action)
			}
			if !slices.Equal(actions, tc.actions) {
				t.Fatalf("got %v, want %v", actions, tc.actions)
			}
			raw, err := os.ReadFile(filepath.Join(home, token.CacheDir, token.CacheFile))
			if tc.name == "raw" {
				if !os.IsNotExist(err) || !strings.Contains(stdout, "raw_action_call") {
					t.Fatalf("raw call wrote cache or lost metadata: %v %s", err, stdout)
				}
				return
			}
			var cache token.CacheData
			if err != nil || json.Unmarshal(raw, &cache) != nil || len(cache.Tokens) != 1 || cache.Tokens["ins-new"] == nil || cache.Tokens["ins-new"].AccessToken != "mock-access-token" {
				t.Fatalf("missing cached token: %v", err)
			}
			if strings.Contains(stdout, "mock-access-token") || strings.Contains(stdout, "raw_action_call") {
				t.Fatal("unexpected token or raw metadata in mapped output")
			}
		})
	}
}

func TestDoctorSignedProbe(t *testing.T) {
	for _, tc := range []struct{ name, body, message string }{
		{"ok", `{"Response":{"InstanceSet":[]}}`, "API reachable, credentials valid"},
		{"denied", `{"Response":{"Error":{"Code":"AuthFailure","Message":"denied"},"RequestId":"req-denied"}}`, "API probe failed: denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, requests := cleanupPolicyServer(t, func(string, map[string]any) string { return tc.body })
			home := t.TempDir()
			stdout, stderr, err := runTokenCLI(t, server, home, nil, []string{"doctor", "-o", "json"})
			if _, statErr := os.Stat(filepath.Join(home, token.CacheDir)); !os.IsNotExist(statErr) {
				t.Fatalf("doctor should leave a missing cache directory untouched, stat error = %v", statErr)
			}
			if (err != nil) != (tc.name == "denied") || !strings.Contains(stdout, tc.message) || len(requests) != 1 {
				t.Fatalf("doctor: %v %s %s", err, stdout, stderr)
			}
			probe := <-requests
			if probe.action != "DescribeSandboxInstanceList" || len(probe.payload) != 1 || probe.payload["Limit"] != float64(1) {
				t.Fatalf("unexpected probe: %+v", probe)
			}
		})
	}
}

func TestTemporaryInstanceCleanupFailureJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"exec", []string{"instance", "exec", "--create-temp-instance", "--tool-id", "sdt-test", "-o", "json", "--", "true"}},
		{"code", []string{"instance", "code", "run", "--create-temp-instance", "--tool-id", "sdt-test", "-o", "json", "--code", "pass"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, requests := cleanupPolicyServer(t, func(action string, payload map[string]any) string {
				switch action {
				case "StartSandboxInstance":
					return `{"Response":{"Instance":{"InstanceId":"ins-temp"}}}`
				case "AcquireSandboxInstanceToken":
					return `{"Response":{"Error":{"Code":"UnauthorizedOperation","Message":"token denied"}}}`
				case "StopSandboxInstance":
					if payload["InstanceId"] != "ins-temp" {
						t.Errorf("unexpected cleanup request: %v", payload)
					}
					return `{"Response":{"Error":{"Code":"UnauthorizedOperation","Message":"cleanup denied fixture-key https://example.com/?token=private"}}}`
				default:
					t.Errorf("unexpected action %s", action)
					return `{"Response":{}}`
				}
			})
			stdout, stderr, err := runTokenCLI(t, server, t.TempDir(), nil, tc.args)
			var env struct {
				Status   string
				Failure  struct{ Code, Message string }
				Warnings []string
				Data     struct {
					ExecutionContext struct {
						Cleanup struct{ Status, Reason string }
					}
				}
			}
			if err == nil || len(requests) != 3 || json.Unmarshal([]byte(stdout), &env) != nil ||
				env.Status != "failed" || env.Failure.Code != "UnauthorizedOperation" || env.Failure.Message != "token denied" {
				t.Fatalf("lost primary failure: %v %s %s", err, stdout, stderr)
			}
			cleanup := env.Data.ExecutionContext.Cleanup
			if cleanup.Status != "failed" || !strings.Contains(cleanup.Reason, "cleanup denied [REDACTED]") ||
				len(env.Warnings) != 1 || !strings.Contains(env.Warnings[0], "ins-temp cleanup failed") ||
				strings.Contains(stdout+stderr, "fixture-key") || strings.Contains(stdout+stderr, "private") {
				t.Fatalf("unexpected cleanup diagnostics: %s %s", stdout, stderr)
			}
		})
	}
}
