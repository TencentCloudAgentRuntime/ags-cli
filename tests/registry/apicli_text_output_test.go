package registry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestPureAPICLITextOutput(t *testing.T) {
	bin := testBinary(t)
	dir := t.TempDir()
	baseEnv := []string{"HOME=" + dir, "USERPROFILE=" + dir, "PATH=" + os.Getenv("PATH"), "TENCENTCLOUD_SECRET_ID=fake", "TENCENTCLOUD_SECRET_KEY=fake", "TENCENTCLOUD_TOKEN=fixture-token", "AGR_REGION=ap-guangzhou", "AGR_INSECURE_SKIP_VERIFY=1"}

	t.Run("gpu.group.rename/stable", func(t *testing.T) {
		testSignedTextOutput(t, bin, baseEnv, "stable", "ModifyGPUResourceGroup",
			`{"RequestId":"gpu-request","Future":9007199254740993}`,
			[]string{"gpu", "group", "rename", "--request", `{"ResourceGroupId":"gpug-test","Name":"inference"}`})
	})

	t.Run("volume.list/preview", func(t *testing.T) {
		testSignedTextOutput(t, bin, baseEnv, "preview", "DescribeVolumeList",
			`{"VolumeSet":[],"TotalCount":1,"RequestId":"vol-request","Future":9007199254740993}`,
			[]string{"volume", "list", "--request", `{}`})
	})
}

func testSignedTextOutput(t *testing.T, bin string, baseEnv []string, channel, action, responseJSON string, baseArgs []string) {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" || r.Header.Get("X-TC-Action") != action {
			t.Error("missing signed headers for " + action)
		}
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"Response": json.RawMessage(responseJSON)})
	}))
	defer server.Close()
	env := slices.Concat(baseEnv, []string{"AGR_CLOUD_ENDPOINT=" + strings.TrimPrefix(server.URL, "https://")})
	expected := decodeJSON(t, []byte(responseJSON))
	for _, mode := range []struct {
		name string
		args []string
	}{
		{"default", nil},
		{"text", []string{"-o", "text"}},
		{"json", []string{"-o", "json"}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			mu.Lock()
			before := calls
			mu.Unlock()
			args := append([]string{}, baseArgs...)
			if mode.args != nil {
				args = append(args, mode.args...)
			}
			out, stderr, err := runCLI(t, bin, env, channel, "", args...)
			if err != nil {
				t.Fatalf("%v: %v stdout=%s stderr=%s", args, err, out, stderr)
			}
			mu.Lock()
			after := calls
			mu.Unlock()
			if after != before+1 {
				t.Fatal("CLI did not call the API")
			}
			if mode.name != "json" {
				if channel == "preview" {
					if !strings.Contains(stderr, "[PREVIEW]") || !strings.Contains(stderr, output.PreviewNotice) {
						t.Fatalf("preview stderr=%q", stderr)
					}
				} else if stderr != "" {
					t.Fatalf("stable stderr=%q", stderr)
				}
			} else if stderr != "" {
				t.Fatalf("json stderr=%q", stderr)
			}
			if len(out) == 0 {
				t.Fatal("empty stdout")
			}
			if mode.name == "json" {
				envelope := decodeJSON(t, out)
				data, ok := envelope["Data"].(map[string]any)
				if !ok {
					t.Fatalf("json envelope missing Data: %s", out)
				}
				if !reflect.DeepEqual(data, expected) {
					t.Fatalf("json Data=%#v want %#v", data, expected)
				}
				return
			}
			got := decodeJSON(t, out)
			if !reflect.DeepEqual(got, expected) {
				t.Fatalf("text stdout=%#v want %#v", got, expected)
			}
		})
	}
}
