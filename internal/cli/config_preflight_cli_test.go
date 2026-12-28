package cli_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestConfigPreflightWithInvalidFile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "bad.toml")
	if err := os.WriteFile(path, []byte("region = ["), 0600); err != nil {
		t.Fatal(err)
	}
	// Count connections before TLS so a regression cannot reach the cloud
	// or silently pass because the local server uses a test certificate.
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.StartTLS()
	defer server.Close()
	for _, tc := range []struct {
		id, args, preview string
	}{
		{"registry.record.version.list", "registry record version list --registry-id reg-example", "0"},
		{"harness.status", "harness status hns-a1b2c3d4", "1"},
	} {
		for _, credentials := range []bool{false, true} {
			env := []string{"AGR_UNSTABLE_PREVIEW=" + tc.preview}
			if credentials {
				env = append(env, "TENCENTCLOUD_SECRET_ID=AKIDexample", "TENCENTCLOUD_SECRET_KEY=exampleSecretKey")
			}
			args := append(strings.Fields(tc.args), "--config", path, "-o", "json", "--cloud-endpoint", server.Listener.Addr().String())
			res := runSchemaCLIWithEnv(t, home, env, args...)
			var got output.Envelope
			if json.Unmarshal(res.stdout, &got) != nil || res.exitCode != output.ExitUsage || got.Command != tc.id ||
				got.Failure == nil || got.Failure.Code != "CONFIG_INIT_FAILED" || len(res.stderr) != 0 || connections.Load() != 0 {
				t.Errorf("%s credentials=%t: exit=%d stdout=%s stderr=%s connections=%d", tc.id, credentials, res.exitCode, res.stdout, res.stderr, connections.Load())
			}
		}
	}
	for _, id := range []string{"status", "version", "config.show"} {
		args := append(strings.Split(id, "."), "--config", path, "-o", "json")
		res := runSchemaCLIWithEnv(t, home, nil, args...)
		var got output.Envelope
		if err := json.Unmarshal(res.stdout, &got); err != nil || got.Command != id || got.Data == nil || len(res.stderr) != 0 {
			t.Fatalf("%s did not render handler data: %s %s", id, res.stdout, res.stderr)
		}
		if id == "status" {
			// The diagnostic itself reports the load failure alongside its data.
			data, _ := got.Data.(map[string]any)
			configError, _ := data["ConfigError"].(string)
			if res.exitCode != output.ExitUsage || got.Failure == nil || got.Failure.Code != "CONFIG_INIT_FAILED" || configError == "" {
				t.Errorf("status: exit=%d stdout=%s", res.exitCode, res.stdout)
			}
		} else if res.exitCode != output.ExitSuccess || got.Failure != nil {
			t.Errorf("%s: exit=%d stdout=%s", id, res.exitCode, res.stdout)
		}
	}
}
