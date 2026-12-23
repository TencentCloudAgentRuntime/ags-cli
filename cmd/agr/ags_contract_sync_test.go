package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const preCacheRequestWithIdleTTL = `{"Image":"example:latest","ImageRegistryType":"personal","IdleTTL":"30m"}`

func TestPreCacheCreateIdleTTLWireValue(t *testing.T) {
	const response = `{"PreCacheImageId":"cache-test","RequestId":"req-test"}`
	const imageFields = `"Image":"example:latest","ImageRegistryType":"personal"`
	for _, tc := range []struct {
		name, request string
		flags         []string
	}{
		{"inherit", `{` + imageFields + `,"IdleTTL":"inherit"}`, []string{"--idle-ttl", "inherit"}},
		{"never clean", `{` + imageFields + `,"IdleTTL":"0"}`, []string{"--idle-ttl", "0"}},
		{"duration", preCacheRequestWithIdleTTL, []string{"--idle-ttl", "30m"}},
		{"omitted", `{` + imageFields + `}`, nil},
		{"explicit empty", `{` + imageFields + `,"IdleTTL":""}`, []string{"--idle-ttl="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"pre-cache-image-task", "create", "--image", "example:latest", "--image-registry-type", "personal"}
			runAGSContractFixture(t, "CreatePreCacheImageTask", tc.request, response, "json", append(args, tc.flags...)...)
		})
	}
	t.Run("request JSON", func(t *testing.T) {
		runAGSContractFixture(t, "CreatePreCacheImageTask", preCacheRequestWithIdleTTL, response, "json",
			"pre-cache-image-task", "create", "--request", preCacheRequestWithIdleTTL)
	})
}

func TestPreCacheCreateIdleTTLRequestConflict(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{"non-empty", []string{"--idle-ttl", "0"}},
		{"explicit empty", []string{"--idle-ttl="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"pre-cache-image-task", "create", "--request", preCacheRequestWithIdleTTL}
			assertPreCacheUsageError(t, "REQUEST_FLAG_CONFLICT", append(args, tc.flags...)...)
		})
	}
}

func TestPreCacheGetIdleCleanupOutput(t *testing.T) {
	const request = `{"PreCacheImageId":"cache-test"}`
	const expireTime = "2026-11-20T16:26:00+08:00"
	for _, tc := range []struct{ name, fields, text string }{
		{"both", `,"IdleTTL":"30m","ExpireTime":"` + expireTime + `"`, "OK\nIdleTTL: 30m\nExpireTime: " + expireTime + "\n"},
		{"idle TTL only", `,"IdleTTL":"0"`, "OK\nIdleTTL: 0\n"},
		{"expiry only", `,"ExpireTime":"` + expireTime + `"`, "OK\nExpireTime: " + expireTime + "\n"},
		{"neither", "", "OK\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := `{"PreCacheImageId":"cache-test","RequestId":"req-test"` + tc.fields + "}"
			args := []string{"pre-cache-image-task", "get", "--pre-cache-image-id", "cache-test"}
			out := runAGSContractFixture(t, "DescribePreCacheImageTask", request, response, "json", args...)
			data := syncedContractData(t, out)
			var want map[string]json.RawMessage
			if err := json.Unmarshal([]byte(response), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(data, want) {
				t.Errorf("query data = %s, want %s", out, response)
			}
			out = runAGSContractFixture(t, "DescribePreCacheImageTask", request, response, "text", args...)
			if string(out) != tc.text {
				t.Errorf("text output = %q, want %q", out, tc.text)
			}
		})
	}
}

func TestInstanceSubAccountUinOutput(t *testing.T) {
	const uin = `"009007199254740993"`
	for _, tc := range []struct {
		name, action, request, resultKey string
		args                             []string
	}{
		{"create", "StartSandboxInstance", `{"ToolId":"sdt-test"}`, "Instance", []string{"--tool-id", "sdt-test"}},
		{"get", "DescribeSandboxInstanceList", `{"InstanceIds":["ins-test"]}`, "", []string{"ins-test"}},
		{"list", "DescribeSandboxInstanceList", `{}`, "Items", nil},
		{"lookup", "DescribeSandboxInstances", `{"InstanceIds":["ins-test"]}`, "InstanceSet", []string{"ins-test"}},
	} {
		for _, uinCase := range []struct{ name, want string }{{"present", uin}, {"omitted", ""}} {
			t.Run(tc.name+"/"+uinCase.name, func(t *testing.T) {
				// AuthMode NONE keeps the create fixture on the instance creation call.
				instance := `{"InstanceId":"ins-test","Status":"UNHEALTHY","AuthMode":"NONE"`
				if uinCase.want != "" {
					instance += `,"SubAccountUin":` + uinCase.want
				}
				instance += "}"
				response := `{"InstanceSet":[` + instance + `],"RequestId":"req-test"}`
				if tc.name == "create" {
					response = `{"Instance":` + instance + `,"RequestId":"req-test"}`
				}
				args := append([]string{"instance", tc.name}, tc.args...)
				data := syncedContractData(t, runAGSContractFixture(t, tc.action, tc.request, response, "json", args...))
				var instances []map[string]json.RawMessage
				switch tc.name {
				case "create":
					var nested map[string]json.RawMessage
					if err := json.Unmarshal(data[tc.resultKey], &nested); err != nil {
						t.Fatal(err)
					}
					instances = []map[string]json.RawMessage{data, nested}
				case "get":
					instances = []map[string]json.RawMessage{data}
				default:
					if err := json.Unmarshal(data[tc.resultKey], &instances); err != nil || len(instances) != 1 {
						t.Fatalf("expected one instance, got %s: %v", data[tc.resultKey], err)
					}
				}
				for _, got := range instances {
					if string(got["InstanceId"]) != `"ins-test"` || string(got["Status"]) != `"UNHEALTHY"` || string(got["SubAccountUin"]) != uinCase.want {
						t.Errorf("instance ID, status, or UIN changed: ID=%s status=%s UIN=%s (want UIN %q)", got["InstanceId"], got["Status"], got["SubAccountUin"], uinCase.want)
					}
				}
			})
		}
	}
}

func TestInstanceLookupLiveHealthText(t *testing.T) {
	const response = `{"InstanceSet":[{"InstanceId":"ins-test","ToolId":"sdt-test","Status":"UNHEALTHY"}]}`
	out := runAGSContractFixture(t, "DescribeSandboxInstances", `{"InstanceIds":["ins-test"]}`, response, "text", "instance", "lookup", "ins-test")
	if !slices.Equal(strings.Fields(string(out)), []string{"ID", "TOOL", "STATUS", "ins-test", "sdt-test", "UNHEALTHY"}) {
		t.Errorf("lookup changed the live status: %s", out)
	}
}

func TestInstanceListMixedStatusFiltersWithPagination(t *testing.T) {
	const filters = `[{"Name":"Status","Values":["RUNNING","UNHEALTHY"]}]`
	for _, tc := range []struct {
		name, pagination string
		flags            []string
	}{
		{"offset", `"Offset":10,"Limit":5`, []string{"--offset", "10", "--limit", "5"}},
		{"token", `"MaxResults":5,"NextToken":"cursor","NeedTotalCount":true`, []string{"--max-results", "5", "--next-token", "cursor", "--need-total-count"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"instance", "list", "--filters", filters}, tc.flags...)
			request := `{"Filters":` + filters + "," + tc.pagination + "}"
			runAGSContractFixture(t, "DescribeSandboxInstanceList", request, `{"InstanceSet":[],"TotalCount":0}`, "json", args...)
		})
	}
}

func TestToolListCombinedFiltersAndTopLevelIDs(t *testing.T) {
	const filters = `[{"Name":"ToolId","Values":["sdt-z","sdt-a"]},{"Name":"ToolType","Values":["browser","custom"]},{"Name":"SubAccountUin","Values":["000123","456"]}]`
	const request = `{"Filters":` + filters + "}"
	for _, tc := range []struct {
		name, request string
		args          []string
	}{
		{"filters flag", request, []string{"--filters", filters}},
		{"request flag", request, []string{"--request", request}},
		{"top-level IDs only", `{"ToolIds":["sdt-z","sdt-a"]}`, []string{"--tool-ids", "sdt-z", "--tool-ids", "sdt-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runAGSContractFixture(t, "DescribeSandboxToolList", tc.request, `{"SandboxToolSet":[],"TotalCount":0}`, "json", append([]string{"tool", "list"}, tc.args...)...)
		})
	}
}

func runAGSContractFixture(t *testing.T, action, request, response, format string, args ...string) []byte {
	t.Helper()
	return runAGSContractFixtureWithStdin(t, action, request, response, format, "", args...)
}

func runAGSContractFixtureWithStdin(t *testing.T, action, request, response, format, stdin string, args ...string) []byte {
	t.Helper()
	var want map[string]any
	if err := json.Unmarshal([]byte(request), &want); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-TC-Action") != action || r.Header.Get("X-TC-Version") != "2025-09-20" || r.Header.Get("Authorization") == "" {
			t.Errorf("expected signed %s request for 2025-09-20: %v", action, r.Header)
		}
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s request = %#v, want %#v", action, got, want)
		}
		_, _ = w.Write([]byte(`{"Response":` + response + "}"))
	}))
	defer server.Close()
	out, stderr, err := runSnapshotCLIWithOutput(t, server, strings.NewReader(stdin), format, args...)
	if err != nil || calls.Load() != 1 {
		t.Fatalf("%v: %v, calls=%d\nstdout=%s\nstderr=%s", args, err, calls.Load(), out, stderr)
	}
	return out
}

func syncedContractData(t *testing.T, out []byte) map[string]json.RawMessage {
	t.Helper()
	var envelope struct {
		Status string
		Data   map[string]json.RawMessage
	}
	if err := json.Unmarshal(out, &envelope); err != nil {
		t.Fatalf("decode output: %v\n%s", err, out)
	}
	if envelope.Status != "succeeded" || envelope.Data == nil {
		t.Fatalf("unexpected output: %s", out)
	}
	return envelope.Data
}

func assertPreCacheUsageError(t *testing.T, code string, args ...string) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	out, stderr, err := runSnapshotCLI(t, server, "", args...)
	if count := calls.Load(); count != 0 {
		t.Errorf("invalid input made %d API calls, want 0", count)
	}
	var envelope output.Envelope
	if exitCodeOf(err) != output.ExitUsage || json.Unmarshal(out, &envelope) != nil || envelope.Failure == nil || envelope.Failure.Code != code || envelope.Failure.Kind != output.KindUsage {
		t.Fatalf("expected %s with exit 2: %v\nstdout=%s\nstderr=%s", code, err, out, stderr)
	}
}

func TestPreCacheRegistryConfig(t *testing.T) {
	const config = `{"CredentialId":"agc-test","NetworkConfig":{"VpcId":"vpc-test","SubnetId":"subnet-test","SecurityGroupId":"sg-test"}}`
	const request = `{"Image":"example:latest","ImageRegistryType":"custom","ImageRegistryConfig":` + config + `}`
	const response = `{"PreCacheImageId":"pcimg-test","RequestId":"req-test"}`
	path := filepath.Join(t.TempDir(), "registry.json")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, input, stdin string }{
		{"inline", config, ""}, {"file", "@" + path, ""}, {"stdin", "-", config},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runAGSContractFixtureWithStdin(t, "CreatePreCacheImageTask", request, response, "json", tc.stdin,
				"pre-cache-image-task", "create", "--image", "example:latest", "--image-registry-type", "custom", "--image-registry-config", tc.input)
		})
	}
	runAGSContractFixture(t, "CreatePreCacheImageTask", request, response, "json", "pre-cache-image-task", "create", "--request", request)
}

func TestPreCacheVolumeCreateIdleTTL(t *testing.T) {
	const request = `{"Image":"example:latest","ImageRegistryType":"personal","PreCacheType":"image_volume","IdleTTL":"30m"}`
	const response = `{"PreCacheImageId":"pcvol-test","RequestId":"req-test"}`
	for _, args := range [][]string{
		{"--image", "example:latest", "--image-registry-type", "personal", "--pre-cache-type", "image_volume", "--idle-ttl", "30m"},
		{"--request", request},
	} {
		out := runAGSContractFixture(t, "CreatePreCacheImageTask", request, response, "json", append([]string{"pre-cache-image-task", "create"}, args...)...)
		if id := syncedContractData(t, out)["PreCacheImageId"]; string(id) != `"pcvol-test"` {
			t.Fatalf("volume ID = %s, want pcvol-test", id)
		}
	}
}

func TestPreCacheRegistryConfigFailures(t *testing.T) {
	for _, tc := range []struct{ name, input, code string }{
		{"invalid JSON", "{", "INVALID_JSON_FLAG"},
		{"empty stdin", "-", "INVALID_JSON_FLAG"},
		{"missing file", "@" + filepath.Join(t.TempDir(), "missing.json"), "INVALID_REQUEST_INPUT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertPreCacheUsageError(t, tc.code, "pre-cache-image-task", "create", "--image", "example:latest", "--image-registry-type", "custom", "--image-registry-config", tc.input)
		})
	}
	assertPreCacheUsageError(t, "REQUEST_FLAG_CONFLICT", "pre-cache-image-task", "create", "--request", preCacheRequestWithIdleTTL, "--image-registry-config", "{}")
}

func TestPreCacheVolumeSelectors(t *testing.T) {
	const byID = `{"PreCacheType":"image_volume","PreCacheImageId":"pcvol-test"}`
	const byImage = `{"PreCacheType":"image_volume","Image":"example:latest","ImageDigest":"sha256:test","ImageRegistryType":"personal"}`
	for _, tc := range []struct {
		name, request, response string
		args                    []string
	}{
		{"ID", byID, `{"PreCacheImageId":"pcvol-test","Status":"Success"}`, []string{"--pre-cache-type", "image_volume", "--pre-cache-image-id", "pcvol-test"}},
		{"unregistered triple", byImage, `{"Status":"Pending"}`, []string{"sha256:test", "--image", "example:latest", "--image-registry-type", "personal", "--pre-cache-type", "image_volume"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, args := range [][]string{tc.args, {"--request", tc.request}} {
				data := syncedContractData(t, runAGSContractFixture(t, "DescribePreCacheImageTask", tc.request, tc.response, "json", append([]string{"pre-cache-image-task", "get"}, args...)...))
				if tc.request == byImage {
					if _, ok := data["PreCacheImageId"]; ok || string(data["Status"]) != `"Pending"` {
						t.Fatalf("unexpected unregistered response: %s", data)
					}
				} else if string(data["PreCacheImageId"]) != `"pcvol-test"` {
					t.Fatalf("lost volume ID: %s", data)
				}
			}
		})
	}
	for _, request := range []string{byID, byImage, `{"PreCacheImageId":"pcimg-test"}`} {
		runAGSContractFixture(t, "DeletePreCacheImage", request, `{"RequestId":"req-test"}`, "json", "api", "call", "DeletePreCacheImage", "--request", request)
	}
}
