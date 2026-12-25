// Package registry tests the stable and preview Registry contracts through one CLI binary.
// The server is a serialization fixture, not evidence of cloud service acceptance.
package registry

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	apimetapatch "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var textOutputActions = map[string]bool{
	"DescribeRegistryList": true,
	"CreateRegistryRecord": true,
	"UpdateRegistry":       true,
	"DeleteRegistryRecord": true,
}

func TestRegistryChannels(t *testing.T) {
	bin := testBinary(t)
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, channel := range []string{"stable", "preview"} {
		t.Run(channel, func(t *testing.T) { testRegistryChannel(t, root, bin, channel) })
	}
}

func testRegistryChannel(t *testing.T, root, bin, channel string) {
	contract, err := apimetapatch.LoadContract(filepath.Join(root, "api/ags/v20250920"), apimeta.Preview)
	if err != nil {
		t.Fatal(err)
	}
	stable, err := apimetapatch.LoadContract(filepath.Join(root, "api/ags/v20250920"), apimeta.Stable)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var action string
	var payload map[string]any
	var response map[string]any
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" || r.Header.Get("X-TC-Token") != "fixture-token" || r.Header.Get("X-TC-Version") != "2025-09-20" {
			t.Error("missing signed Cloud API headers")
		}
		mu.Lock()
		defer mu.Unlock()
		calls++
		action = r.Header.Get("X-TC-Action")
		payload = nil
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		if err := dec.Decode(&payload); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		if action == "DeleteRegistryRecord" {
			if version, present := payload["VersionId"]; present && strings.TrimSpace(version.(string)) == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"Response": map[string]any{"Error": map[string]string{"Code": "InvalidParameter.VersionId", "Message": "VersionId must be non-empty when present"}}})
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Response": response})
	}))
	defer server.Close()
	dir := t.TempDir()
	env := []string{"HOME=" + dir, "USERPROFILE=" + dir, "PATH=" + os.Getenv("PATH"), "TENCENTCLOUD_SECRET_ID=fake", "TENCENTCLOUD_SECRET_KEY=fake", "TENCENTCLOUD_TOKEN=fixture-token", "AGR_REGION=ap-guangzhou", "AGR_CLOUD_ENDPOINT=" + strings.TrimPrefix(server.URL, "https://"), "AGR_INSECURE_SKIP_VERIFY=1"}
	run := func(tb *testing.T, channel, input string, want bool, args ...string) map[string]any {
		tb.Helper()
		out, stderr, err := runCLI(tb, bin, env, channel, input, args...)
		if (err == nil) != want {
			tb.Fatalf("%v: %v %s %s", args, err, out, stderr)
		}
		if stderr != "" {
			tb.Fatalf("%v json stderr=%q", args, stderr)
		}
		return decodeJSON(tb, out)
	}
	runTextData := func(tb *testing.T, channel, input string, args ...string) map[string]any {
		tb.Helper()
		out, stderr, err := runCLI(tb, bin, env, channel, input, args...)
		if err != nil {
			tb.Fatalf("%v: %v %s %s", args, err, out, stderr)
		}
		if len(out) == 0 {
			tb.Fatalf("%v: empty stdout", args)
		}
		if channel == "preview" {
			if strings.TrimSpace(stderr) != "[PREVIEW] "+output.PreviewNotice {
				tb.Fatalf("%v preview stderr=%q", args, stderr)
			}
		} else if stderr != "" {
			tb.Fatalf("%v stable stderr=%q", args, stderr)
		}
		return decodeJSON(tb, out)
	}
	encode := func(tb *testing.T, v any) string {
		tb.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			tb.Fatal(err)
		}
		return string(b)
	}
	count := 0
	for _, name := range contract.Spec.SortedActionNames() {
		mapping := contract.Mapping.Actions[name]
		if !strings.HasPrefix(mapping.Command, "registry.") {
			continue
		}
		count++
		if _, ok := stable.Spec.Actions[name]; !ok {
			t.Fatalf("%s missing from stable API", name)
		}
		t.Run(name, func(t *testing.T) {
			a := contract.Spec.Actions[name]
			request := sampleObject(contract.Spec, a.Input)
			expected := sampleObject(contract.Spec, a.Output)
			// Values beyond float64's exact range and future fields must survive JSON output.
			expected["Future"] = json.Number("9007199254740993")
			mu.Lock()
			response = expected
			before := calls
			mu.Unlock()
			args := strings.Split(mapping.Command, ".")
			got := run(t, channel, "", true, append(args, "--request", encode(t, request), "-o", "json")...)
			mu.Lock()
			observedAction, observedRequest, after := action, payload, calls
			mu.Unlock()
			if observedAction != name || after != before+1 || !reflect.DeepEqual(observedRequest, request) {
				t.Fatalf("wire mismatch: action=%s request=%v want=%v", observedAction, observedRequest, request)
			}
			if !reflect.DeepEqual(got["Data"], expected) {
				t.Fatalf("response lost: got=%v want=%v", got["Data"], expected)
			}
			if textOutputActions[name] {
				for _, mode := range []struct {
					name string
					args []string
				}{
					{"default", nil},
					{"text", []string{"-o", "text"}},
				} {
					t.Run(mode.name, func(t *testing.T) {
						callArgs := append([]string{}, args...)
						callArgs = append(callArgs, "--request", encode(t, request))
						if mode.args != nil {
							callArgs = append(callArgs, mode.args...)
						}
						mu.Lock()
						response = expected
						before := calls
						mu.Unlock()
						gotText := runTextData(t, channel, "", callArgs...)
						mu.Lock()
						after := calls
						mu.Unlock()
						if after != before+1 {
							t.Fatal("text mode skipped the API")
						}
						if !reflect.DeepEqual(gotText, expected) {
							t.Fatalf("text output lost fields: got=%v want=%v", gotText, expected)
						}
					})
				}
			}
			if name == "DescribeRegistryList" {
				jqOut, jqStderr, err := runCLI(t, bin, env, channel, "", append(args, "--request", encode(t, request), "-o", "json", "--jq", ".Data.Future")...)
				if err != nil {
					t.Fatalf("jq: %v %s %s", err, jqOut, jqStderr)
				}
				if jqStderr != "" {
					t.Fatalf("jq stderr=%q", jqStderr)
				}
				if strings.TrimSpace(string(jqOut)) != "9007199254740993" {
					t.Fatalf("jq Future=%q", jqOut)
				}
			}
			schema := run(t, channel, "", true, "schema", mapping.Command, "-o", "json")["Data"].(map[string]any)
			if schema["RequiresAuth"] != true || schema["SupportsRequest"] != true {
				t.Fatalf("invalid schema: %v", schema)
			}
			wantMutation := !strings.HasPrefix(name, "Describe") && !strings.HasPrefix(name, "Preview") && name != "GetSkillPackageDownloadURL"
			if schema["Mutation"] != wantMutation {
				t.Fatalf("%s mutation=%v, want %v", name, schema["Mutation"], wantMutation)
			}
			props := schema["RequestSchema"].(map[string]any)["Properties"].(map[string]any)
			if len(props) != len(contract.Spec.Object(a.Input).Members) {
				t.Fatal("schema omits request fields")
			}
			flagArgs := append([]string{}, args...)
			for _, m := range contract.Spec.Object(a.Input).Members {
				p, ok := props[m.Name].(map[string]any)
				if !ok {
					t.Fatalf("missing %s", m.Name)
				}
				flag, ok := p["CliFlag"].(string)
				if !ok {
					t.Fatalf("missing CLI flag for %s", m.Name)
				}
				value := request[m.Name]
				text, ok := value.(string)
				if !ok {
					text = encode(t, value)
				}
				flagArgs = append(flagArgs, "--"+flag, text)
			}
			run(t, channel, "", true, append(flagArgs, "-o", "json")...)
			mu.Lock()
			same := reflect.DeepEqual(payload, request)
			mu.Unlock()
			if !same {
				t.Fatal("dedicated flags changed the request")
			}
		})
	}
	if count != 19 {
		t.Fatalf("Registry action count=%d, want 19", count)
	}
	for _, transport := range []string{"inline", "file", "stdin"} {
		t.Run(transport, func(t *testing.T) {
			source := `{"Type":"MANUAL","SkillMd":"---\nname: test\ndescription: Test\n---\n# Test"}`
			value, input := source, ""
			if transport == "file" {
				p := filepath.Join(dir, "source.json")
				if err := os.WriteFile(p, []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
				value = "@" + p
			}
			if transport == "stdin" {
				value, input = "-", source
			}
			run(t, channel, input, true, "registry", "record", "create", "--registry-id", "reg-test", "--name", "test", "--descriptor-type", "AGENT_SKILLS", "--skill-source", value, "-o", "json")
			var want any
			_ = json.Unmarshal([]byte(source), &want)
			mu.Lock()
			same := reflect.DeepEqual(payload["SkillSource"], want)
			mu.Unlock()
			if !same {
				t.Fatal("source transport changed value")
			}
		})
	}
	for _, body := range []string{
		`{"RegistryId":"reg-test","Name":"x","DescriptorType":"MCP","MCPSource":{"Type":"MANUAL","Unknown":true}}`,
		`{"RegistryId":"reg-test","Name":"x","DescriptorType":"MCP","MCPSource":{"Type":"MANUAL","Descriptors":{}}}`,
		`{"RegistryId":"reg-test","Name":"x","DescriptorType":"PLUGIN","FileSource":{"Type":"FILE","SizeBytes":"1"}}`,
		`{"RegistryId":"reg-test","Name":"x","DescriptorType":"PLUGIN","Metadata":{"publisher":"value"}}`,
		`{"RegistryId":"reg-test","Name":"x","DescriptorType":"PLUGIN","SupportedHarnessVersions":["pi:1.3.0"]}`,
	} {
		mu.Lock()
		before := calls
		mu.Unlock()
		got := run(t, channel, "", false, "registry", "record", "create", "--request", body, "-o", "json")
		if got["Failure"].(map[string]any)["Code"] != "INVALID_REQUEST_JSON" {
			t.Fatalf("unexpected failure: %v", got)
		}
		mu.Lock()
		after := calls
		mu.Unlock()
		if after != before {
			t.Fatal("invalid request reached server")
		}
	}
	t.Run("PluginInputTransport", func(t *testing.T) {
		source := filepath.Join(dir, "plugin-source.json")
		if err := os.WriteFile(source, []byte(`{"Type":"FILE","SizeBytes":5}`), 0600); err != nil {
			t.Fatal(err)
		}
		run(t, channel, `[{"Name":"publisher","Value":""}]`, true, "registry", "record", "create",
			"--registry-id", "reg-test", "--name", "plugin", "--descriptor-type", "PLUGIN",
			"--file-source", "@"+source, "--metadata", "-", "--supported-harness-versions", "[]", "-o", "json")
		mu.Lock()
		defer mu.Unlock()
		if !reflect.DeepEqual(payload["FileSource"], map[string]any{"Type": "FILE", "SizeBytes": json.Number("5")}) ||
			!reflect.DeepEqual(payload["Metadata"], []any{map[string]any{"Name": "publisher", "Value": ""}}) ||
			!reflect.DeepEqual(payload["SupportedHarnessVersions"], []any{}) {
			t.Fatalf("plugin input transport changed the request: %v", payload)
		}
	})
	// Explicit selectors must never disappear and widen the deletion scope.
	for _, raw := range []bool{false, true} {
		for _, selector := range []struct {
			present bool
			value   string
		}{{false, ""}, {true, ""}, {true, " "}, {true, "rv-test"}} {
			request := map[string]any{"RegistryId": "reg-test", "RecordId": "rec-test", "Reason": "version cleanup"}
			args := []string{"registry", "record", "delete"}
			if selector.present {
				request["VersionId"] = selector.value
			}
			if raw {
				args = append(args, "--request", encode(t, request))
			} else {
				args = append(args, "--registry-id", "reg-test", "--record-id", "rec-test", "--reason", "version cleanup")
				if selector.present {
					args = append(args, "--version-id", selector.value)
				}
			}
			valid := !selector.present || strings.TrimSpace(selector.value) != ""
			result := run(t, channel, "", valid, append(args, "-o", "json")...)
			if !valid && result["Failure"].(map[string]any)["Code"] != "InvalidParameter.VersionId" {
				t.Fatalf("empty delete selector was not rejected: %v", result)
			}
			mu.Lock()
			matches := reflect.DeepEqual(payload, request)
			mu.Unlock()
			if !matches {
				t.Fatalf("raw=%v: deletion scope changed", raw)
			}
		}
	}
	// Required Description must preserve an explicit empty value for clearing it.
	run(t, channel, "", true, "registry", "update", "--registry-id", "reg-test", "--description", "", "-o", "json")
	mu.Lock()
	description, exists := payload["Description"]
	mu.Unlock()
	if !exists || description != "" {
		t.Fatal("explicit empty description lost")
	}
}

func runCLI(t *testing.T, bin string, env []string, channel, input string, args ...string) ([]byte, string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Env = slices.Concat(env, []string{"AGR_UNSTABLE_PREVIEW=" + strconv.FormatBool(channel == "preview")})
	cmd.Stdin = strings.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	return out, stderr.String(), err
}

func sampleObject(spec *apimeta.Spec, name string) map[string]any {
	out := map[string]any{}
	for _, m := range spec.Object(name).Members {
		switch m.Type {
		case "object":
			out[m.Name] = sampleObject(spec, m.Member)
		case "list":
			if spec.Object(m.Member) != nil {
				out[m.Name] = []any{sampleObject(spec, m.Member)}
			} else {
				out[m.Name] = []any{"fixture"}
			}
		case "int", "int64", "uint64":
			out[m.Name] = json.Number("1")
		case "bool":
			out[m.Name] = true
		default:
			out[m.Name] = "fixture"
		}
	}
	return out
}
