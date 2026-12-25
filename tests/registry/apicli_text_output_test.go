package registry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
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
			[]string{"gpu", "group", "rename", "--request", `{"ResourceGroupId":"gpug-test","Name":"inference"}`}, nil)
	})

	t.Run("volume.list/preview", func(t *testing.T) {
		testSignedTextOutput(t, bin, baseEnv, "preview", "DescribeVolumeList",
			`{"VolumeSet":[],"TotalCount":1,"RequestId":"vol-request","Future":9007199254740993}`,
			[]string{"volume", "list", "--request", `{}`}, nil)
	})
}

func TestAPICLITextOutputWithoutRequestJSON(t *testing.T) {
	bin := testBinary(t)
	dir := t.TempDir()
	baseEnv := []string{"HOME=" + dir, "USERPROFILE=" + dir, "PATH=" + os.Getenv("PATH"), "TENCENTCLOUD_SECRET_ID=fake", "TENCENTCLOUD_SECRET_KEY=fake", "TENCENTCLOUD_TOKEN=fixture-token", "AGR_REGION=ap-guangzhou", "AGR_INSECURE_SKIP_VERIFY=1"}

	t.Run("registry.list/stable presigned URL", func(t *testing.T) {
		presigned := "https://cos.example.com/pkg.tgz?sign=abc&expires=123&tag=<v1>"
		resp, _ := json.Marshal(map[string]any{
			"RegistrySet": []any{},
			"TotalCount":  0,
			"RequestId":   "reg-request",
			"DownloadURL": presigned,
			"Future":      json.Number("9007199254740993"),
		})
		testSignedTextOutput(t, bin, baseEnv, "stable", "DescribeRegistryList", string(resp),
			[]string{"registry", "list"}, func(t *testing.T, raw []byte) {
				t.Helper()
				text := string(raw)
				if !strings.Contains(text, presigned) {
					t.Fatalf("stdout missing %q: %s", presigned, text)
				}
				for _, esc := range []string{`\u0026`, `\u003c`, `\u003e`} {
					if strings.Contains(text, esc) {
						t.Fatalf("stdout escaped %s: %s", esc, text)
					}
				}
			})
	})

	t.Run("gpu.group.rename/stable flags", func(t *testing.T) {
		var mu sync.Mutex
		var payload map[string]any
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-TC-Action") != "ModifyGPUResourceGroup" {
				t.Errorf("action=%s", r.Header.Get("X-TC-Action"))
			}
			dec := json.NewDecoder(r.Body)
			dec.UseNumber()
			var body map[string]any
			if err := dec.Decode(&body); err != nil {
				t.Error(err)
			}
			mu.Lock()
			payload = body
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"Response": map[string]any{"RequestId": "gpu-request"}})
		}))
		defer server.Close()
		env := slices.Concat(baseEnv, []string{"AGR_CLOUD_ENDPOINT=" + strings.TrimPrefix(server.URL, "https://")})
		for _, mode := range []struct {
			name string
			args []string
		}{
			{"default", nil},
			{"text", []string{"-o", "text"}},
		} {
			t.Run(mode.name, func(t *testing.T) {
				args := append([]string{"gpu", "group", "rename", "gpug-test", "--name", "inference"}, mode.args...)
				out, stderr, err := runCLI(t, bin, env, "stable", "", args...)
				if err != nil {
					t.Fatalf("%v: %v stdout=%s stderr=%s", args, err, out, stderr)
				}
				if stderr != "" {
					t.Fatalf("stderr=%q", stderr)
				}
				got := decodeJSON(t, out)
				if got["RequestId"] != "gpu-request" {
					t.Fatalf("stdout=%#v", got)
				}
				mu.Lock()
				want := map[string]any{"ResourceGroupId": "gpug-test", "Name": "inference"}
				same := reflect.DeepEqual(payload, want)
				mu.Unlock()
				if !same {
					t.Fatalf("payload=%#v want %#v", payload, want)
				}
			})
		}
	})

	t.Run("volume.list/preview", func(t *testing.T) {
		testSignedTextOutput(t, bin, baseEnv, "preview", "DescribeVolumeList",
			`{"VolumeSet":[],"TotalCount":1,"RequestId":"vol-request","Future":9007199254740993}`,
			[]string{"volume", "list"}, nil)
	})
}

func TestAPICLITextEmptyObjectResponse(t *testing.T) {
	bin := testBinary(t)
	dir := t.TempDir()
	baseEnv := []string{"HOME=" + dir, "USERPROFILE=" + dir, "PATH=" + os.Getenv("PATH"), "TENCENTCLOUD_SECRET_ID=fake", "TENCENTCLOUD_SECRET_KEY=fake", "TENCENTCLOUD_TOKEN=fixture-token", "AGR_REGION=ap-guangzhou", "AGR_INSECURE_SKIP_VERIFY=1"}
	testSignedTextOutput(t, bin, baseEnv, "stable", "DescribeRegistryList", `{}`,
		[]string{"registry", "list", "--request", `{}`}, nil)
}

func TestAPICLITextOutputFailurePaths(t *testing.T) {
	bin := testBinary(t)
	dir := t.TempDir()
	baseEnv := []string{"HOME=" + dir, "USERPROFILE=" + dir, "PATH=" + os.Getenv("PATH"), "TENCENTCLOUD_SECRET_ID=fake", "TENCENTCLOUD_SECRET_KEY=fake", "TENCENTCLOUD_TOKEN=fixture-token", "AGR_REGION=ap-guangzhou", "AGR_INSECURE_SKIP_VERIFY=1"}

	t.Run("invalid request JSON", func(t *testing.T) {
		for _, mode := range []struct {
			name string
			args []string
		}{
			{"default", nil},
			{"text", []string{"-o", "text"}},
		} {
			t.Run(mode.name, func(t *testing.T) {
				args := append([]string{"registry", "list", "--request", "bad"}, mode.args...)
				assertTextFailure(t, bin, baseEnv, "stable", args, "INVALID_REQUEST_JSON")
			})
		}
	})

	t.Run("cloud ResourceNotFound", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"Error": map[string]string{"Code": "ResourceNotFound", "Message": "registry missing"},
				},
			})
		}))
		defer server.Close()
		env := slices.Concat(baseEnv, []string{"AGR_CLOUD_ENDPOINT=" + strings.TrimPrefix(server.URL, "https://")})
		for _, mode := range []struct {
			name string
			args []string
		}{
			{"default", nil},
			{"text", []string{"-o", "text"}},
		} {
			t.Run(mode.name, func(t *testing.T) {
				args := append([]string{"registry", "list", "--request", `{}`}, mode.args...)
				assertTextFailure(t, bin, env, "stable", args, "ResourceNotFound")
			})
		}
	})
}

func assertTextFailure(t *testing.T, bin string, env []string, channel string, args []string, wantCode string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Env = slices.Concat(env, []string{"AGR_UNSTABLE_PREVIEW=" + strconv.FormatBool(channel == "preview")})
	var stdoutBuf, stderrBuf strings.Builder
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	if err := cmd.Run(); err == nil {
		t.Fatal("expected non-zero exit")
	}
	if stdoutBuf.Len() != 0 {
		t.Fatalf("stdout must be empty, got %q", stdoutBuf.String())
	}
	if !strings.Contains(stderrBuf.String(), wantCode) {
		t.Fatalf("stderr=%q want code %q", stderrBuf.String(), wantCode)
	}
}

func testSignedTextOutput(t *testing.T, bin string, baseEnv []string, channel, action, responseJSON string, baseArgs []string, checkText func(*testing.T, []byte)) {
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
					if strings.TrimSpace(stderr) != "[PREVIEW] "+output.PreviewNotice {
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
			if checkText != nil {
				checkText(t, out)
			}
		})
	}
}
