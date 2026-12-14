package main

import (
	"bytes"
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

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// A normal create/list/get workflow must remain discoverable through resource
// commands. A reasoned raw-only mapping alone does not satisfy this contract.
func TestPrecacheWorkflowHasResourceCommands(t *testing.T) {
	catalog, err := apimeta.Get()
	if err != nil {
		t.Fatal(err)
	}
	for action, id := range map[string]string{
		"CreatePreCacheImageTask":   "pre-cache-image-task.create",
		"DescribePreCacheImageList": "pre-cache-image-task.list",
		"DescribePreCacheImageTask": "pre-cache-image-task.get",
	} {
		mapped := catalog.Mapping.Actions[action]
		if mapped == nil || mapped.Status != "mapped" || mapped.Command != id {
			t.Fatalf("workflow action %s must expose %s, got %+v", action, id, mapped)
		}
		cmd, ok := findCobraCommand(contractRoot(), id)
		if !ok {
			t.Fatalf("resource command missing: %s", id)
		}
		if !strings.Contains(commandHelp(t, cmd), "agr pre-cache-image-task") {
			t.Errorf("%s lacks executable workflow examples", id)
		}
		if !schemaForCommand(t, id).SupportsRequest {
			t.Errorf("%s has no request schema", id)
		}
	}
	list := schemaForCommand(t, "pre-cache-image-task.list")
	if list.RequestSchema["Filters"].Type != "array" || list.Flags["filters"].Type != "json" {
		t.Fatalf("filter schema drift: %+v %+v", list.RequestSchema["Filters"], list.Flags["filters"])
	}
}

func TestPrecacheListSignedTransport(t *testing.T) {
	const filters = `[{"Name":"image","Values":["Registry.EXAMPLE:443/Mixed_Name%+","Other/Repo-1"]},{"Name":"pre-cache-image-repository-id","Values":["pcrepo-test"]}]`
	const request = `{"Filters":` + filters + `,"MaxResults":20,"NextToken":"cursor","NeedTotalCount":false}`
	for _, mode := range []string{"flags", "filters file", "filters stdin", "request", "text", "empty"} {
		t.Run(mode, func(t *testing.T) {
			requests := make(chan map[string]any, 1)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-TC-Action") != "DescribePreCacheImageList" || r.Header.Get("Authorization") == "" {
					t.Error("wrong action or unsigned resource request")
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				requests <- payload
				_, _ = w.Write([]byte(`{"Response":{"PreCacheImageList":[{"PreCacheImageId":"pcimg-test","Image":"example:latest","Status":"Success","ReadyTime":"2026-11-09T22:54:47+08:00","CachedImageSizeBytes":9007199254740993},{"PreCacheImageId":"pcimg-no-time","Status":"Success"}],"NextToken":"next-cursor","Future":9007199254740993}}`))
			}))
			defer server.Close()
			input, stdin := filters, ""
			switch mode {
			case "filters file":
				path := filepath.Join(t.TempDir(), "filters.json")
				if err := os.WriteFile(path, []byte(filters), 0600); err != nil {
					t.Fatal(err)
				}
				input = "@" + path
			case "filters stdin":
				input, stdin = "-", filters
			}
			args := []string{"pre-cache-image-task", "list", "--filters", input, "--max-results", "20", "--next-token", "cursor", "--need-total-count=false"}
			switch mode {
			case "request":
				args = []string{"pre-cache-image-task", "list", "--request", request}
			case "empty":
				args = []string{"pre-cache-image-task", "list"}
			}
			format := "json"
			if mode == "text" {
				format = "text"
			}
			out, stderr, err := runSnapshotCLIWithOutput(t, server, strings.NewReader(stdin), format, args...)
			if err != nil || stderr != "" {
				t.Fatalf("CLI failed: %v %s %s", err, out, stderr)
			}
			if mode == "text" {
				for _, value := range []string{"ID", "IMAGE", "STATUS", "READY TIME", "pcimg-test", "2026-11-09T22:54:47+08:00", "Next token: next-cursor"} {
					if !bytes.Contains(out, []byte(value)) {
						t.Errorf("table missing %q: %s", value, out)
					}
				}
			} else {
				var envelope struct {
					Command string
					Data    map[string]any
				}
				decoder := json.NewDecoder(bytes.NewReader(out))
				decoder.UseNumber()
				if err := decoder.Decode(&envelope); err != nil {
					t.Fatal(err)
				}
				if envelope.Command != "pre-cache-image-task.list" || envelope.Data["NextToken"] != "next-cursor" || envelope.Data["Future"] != json.Number("9007199254740993") {
					t.Fatalf("response changed: %+v", envelope)
				}
				items := envelope.Data["PreCacheImageList"].([]any)
				item := items[0].(map[string]any)
				if item["ReadyTime"] != "2026-11-09T22:54:47+08:00" || item["CachedImageSizeBytes"] != json.Number("9007199254740993") {
					t.Fatalf("list fields changed: %v", item)
				}
				if _, present := items[1].(map[string]any)["ReadyTime"]; present {
					t.Fatal("invented an absent ReadyTime")
				}
				if _, present := envelope.Data["TotalCount"]; present {
					t.Fatal("invented an unrequested TotalCount")
				}
			}
			payload := <-requests
			if mode == "empty" {
				if len(payload) != 0 {
					t.Fatalf("default flags changed the request: %v", payload)
				}
			} else {
				var want map[string]any
				if err := json.Unmarshal([]byte(request), &want); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(payload, want) {
					t.Fatalf("request = %v, want %v", payload, want)
				}
			}
		})
	}
}

func TestPrecacheListSchemaAndHelp(t *testing.T) {
	const id = "pre-cache-image-task.list"
	list := schemaForCommand(t, id)
	for field, flag := range map[string]string{"Offset": "offset", "Limit": "limit"} {
		property := list.RequestSchema[field]
		if property.Type != "integer" || property.CliFlag == nil || *property.CliFlag != flag || list.Flags[flag].Type != "integer" {
			t.Fatalf("pagination schema drift for %s: %+v %+v", field, property, list.Flags[flag])
		}
	}
	if !slices.Contains(list.Failures, "INVALID_PAGINATION") {
		t.Fatal("list schema omits INVALID_PAGINATION")
	}
	cmd, ok := findCobraCommand(contractRoot(), id)
	if !ok {
		t.Fatal("list command missing")
	}
	help := commandHelp(t, cmd)
	for _, want := range []string{"--offset 0", "--limit", "mutually exclusive", "defaults to true", "defaults to false", "empty string", "JSON null is invalid", "first page", "--need-total-count=false", "--max-results", "--next-token",
		"case-insensitive literal left-prefix", "up to 5 values", "pre-cache-image-repository-id", "exact repository ID", "both ascending"} {
		if !strings.Contains(help, want) {
			t.Errorf("help omits %q", want)
		}
	}
	out, err := runAGR(t, "explain", "INVALID_PAGINATION", "-o", "json")
	var explain struct {
		Data struct {
			Kind             string
			ExitCode         int
			AffectedCommands []string
			Fix              []string
		}
	}
	if err != nil || json.Unmarshal([]byte(out), &explain) != nil || explain.Data.Kind != output.KindUsage ||
		explain.Data.ExitCode != output.ExitUsage || !slices.Contains(explain.Data.AffectedCommands, id) ||
		!slices.Contains(explain.Data.AffectedCommands, "instance.list") ||
		!slices.Contains(explain.Data.AffectedCommands, "instance.snapshot.list") {
		t.Fatalf("explain did not link pagination failure to list: %v %s", err, out)
	}
	if !slices.Equal(explain.Data.Fix, []string{"Follow the pagination bounds and supported flag combinations in the failure hint and command help."}) {
		t.Fatalf("global pagination guidance must apply to all affected commands: %v", explain.Data.Fix)
	}
}

func TestPrecacheListStandardPagination(t *testing.T) {
	const filters = `[{"Name":"image","Values":["Registry.EXAMPLE:443/Mixed_Name%+","Other/Repo-1"]},{"Name":"pre-cache-image-repository-id","Values":["pcrepo-test"]}]`
	const list = `{"PreCacheImageList":[{"PreCacheImageId":"pcimg-test"}],"NextToken":""`
	for _, tc := range []struct {
		name, request string
		args          []string
		includeTotal  bool
	}{
		{"offset zero", `{"Offset":0}`, []string{"--offset", "0"}, true},
		{"offset and limit", `{"Offset":0,"Limit":20}`, []string{"--offset", "0", "--limit", "20"}, true},
		{"omit total", `{"Offset":0,"NeedTotalCount":false}`, []string{"--offset", "0", "--need-total-count=false"}, false},
		{"request", `{"Offset":0}`, []string{"--request", `{"Offset":0}`}, true},
		{"filters", `{"Limit":20,"Filters":` + filters + "}", []string{"--limit", "20", "--filters", filters}, true},
		{"empty token flag", `{"Offset":0,"NextToken":""}`, []string{"--offset", "0", "--next-token="}, true},
		{"empty token JSON", `{"Offset":0,"NextToken":""}`, []string{"--request", `{"Offset":0,"NextToken":""}`}, true},
		{"later page", `{"Offset":20,"Limit":20}`, []string{"--offset", "20", "--limit", "20"}, true},
		{"later page JSON", `{"Offset":20,"Limit":20,"NeedTotalCount":false}`, []string{"--request", `{"Offset":20,"Limit":20,"NeedTotalCount":false}`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := list
			if tc.includeTotal {
				response += `,"TotalCount":42`
			}
			response += "}"
			args := append([]string{"pre-cache-image-task", "list"}, tc.args...)
			out := runAGSContractFixture(t, "DescribePreCacheImageList", tc.request, response, "json", args...)
			var want map[string]json.RawMessage
			if err := json.Unmarshal([]byte(response), &want); err != nil {
				t.Fatal(err)
			}
			if got := syncedContractData(t, out); !reflect.DeepEqual(got, want) {
				t.Fatalf("data=%s, want %s", out, response)
			}
			text := string(runAGSContractFixture(t, "DescribePreCacheImageList", tc.request, response, "text", args...))
			if !strings.Contains(text, "pcimg-test") || strings.Contains(text, "Next token:") ||
				(tc.includeTotal && !strings.Contains(text, "Total: 42\n")) ||
				(!tc.includeTotal && strings.Contains(text, "Total:")) {
				t.Fatalf("unexpected text output: %s", text)
			}
		})
	}
}

func TestPrecacheListRejectsInvalidPaginationBeforeHTTP(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"negative offset", []string{"--offset", "-1"}},
		{"zero limit", []string{"--limit", "0"}},
		{"limit too large", []string{"--limit", "101"}},
		{"offset and max results", []string{"--offset", "0", "--max-results", "10"}},
		{"limit and token", []string{"--limit", "10", "--next-token", "cur"}},
		{"offset and token", []string{"--offset", "0", "--next-token", "cur"}},
		{"JSON offset and max results", []string{"--request", `{"Offset":0,"MaxResults":30}`}},
		{"JSON negative offset", []string{"--request", `{"Offset":-1}`}},
		{"JSON string offset", []string{"--request", `{"Offset":"0"}`}},
		{"JSON zero limit", []string{"--request", `{"Limit":0}`}},
		{"JSON limit too large", []string{"--request", `{"Limit":101}`}},
		{"JSON string limit", []string{"--request", `{"Limit":"bad"}`}},
		{"JSON fractional offset", []string{"--request", `{"Offset":1.5}`}},
		{"JSON fractional limit", []string{"--request", `{"Limit":1.5}`}},
		{"JSON null offset", []string{"--request", `{"Offset":null}`}},
		{"JSON null limit", []string{"--request", `{"Limit":null}`}},
		{"JSON null offset with cursor", []string{"--request", `{"Offset":null,"MaxResults":1}`}},
		{"JSON null limit with cursor", []string{"--request", `{"Limit":null,"MaxResults":1}`}},
		{"JSON null token with offset", []string{"--request", `{"Offset":0,"NextToken":null}`}},
		{"JSON null max results with offset", []string{"--request", `{"Offset":0,"MaxResults":null}`}},
		{"JSON null max results", []string{"--request", `{"MaxResults":null}`}},
		{"JSON null token", []string{"--request", `{"NextToken":null}`}},
		{"JSON overflowing offset", []string{"--request", `{"Offset":9223372036854775808}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			args := append([]string{"pre-cache-image-task", "list"}, tc.args...)
			out, stderr, err := runSnapshotCLI(t, server, "", args...)
			var envelope output.Envelope
			if calls.Load() != 0 || exitCodeOf(err) != output.ExitUsage || json.Unmarshal(out, &envelope) != nil ||
				envelope.Failure == nil || envelope.Failure.Code != "INVALID_PAGINATION" || envelope.Failure.Kind != output.KindUsage {
				t.Fatalf("wanted INVALID_PAGINATION and no HTTP calls: calls=%d err=%v\nstdout=%s\nstderr=%s", calls.Load(), err, out, stderr)
			}
			if tc.name == "offset and token" && (!strings.Contains(envelope.Failure.Hint, "--offset/--limit") ||
				!strings.Contains(envelope.Failure.Hint, "--max-results/--next-token")) {
				t.Fatalf("missing pre-cache pagination guidance: %s", out)
			}
		})
	}
}
