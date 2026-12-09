//go:build preview

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestPreCacheListPreviewSchema(t *testing.T) {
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
		t.Fatal("preview list command missing")
	}
	help := commandHelp(t, cmd)
	for _, want := range []string{"--offset 0", "--limit", "mutually exclusive", "defaults to true", "defaults to false", "empty string", "JSON null", "first page"} {
		if !strings.Contains(help, want) {
			t.Errorf("preview help omits %q", want)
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

func TestPreCacheListStandardPagination(t *testing.T) {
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
		{"null token", `{"Offset":0,"NextToken":null}`, []string{"--request", `{"Offset":0,"NextToken":null}`}, true},
		{"null max results", `{"Offset":0,"MaxResults":null}`, []string{"--request", `{"Offset":0,"MaxResults":null}`}, true},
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

func TestPreCacheListOffsetPages(t *testing.T) {
	for _, tc := range []struct {
		name, request, id string
		args              []string
	}{
		{"first page", `{"Offset":0,"Limit":1}`, "pcimg-001", []string{"--offset", "0", "--limit", "1"}},
		{"second page flags", `{"Offset":1,"Limit":1}`, "pcimg-002", []string{"--offset", "1", "--limit", "1"}},
		{"second page request", `{"Offset":1,"Limit":1}`, "pcimg-002", []string{"--request", `{"Offset":1,"Limit":1}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := `[{"PreCacheImageId":"` + tc.id + `"}]`
			response := `{"PreCacheImageList":` + rows + `,"NextToken":"","TotalCount":2}`
			args := append([]string{"pre-cache-image-task", "list"}, tc.args...)
			out := runAGSContractFixture(t, "DescribePreCacheImageList", tc.request, response, "json", args...)
			if got := string(syncedContractData(t, out)["PreCacheImageList"]); got != rows {
				t.Fatalf("rows=%s want=%s", got, rows)
			}
		})
	}
}

func TestPreCacheListNullStandardFieldsWithCursor(t *testing.T) {
	for _, request := range []string{`{"Offset":null,"MaxResults":30}`, `{"Limit":null,"MaxResults":30}`} {
		t.Run(request, func(t *testing.T) {
			out := runAGSContractFixture(t, "DescribePreCacheImageList", request, `{"PreCacheImageList":[],"NextToken":"cur"}`,
				"json", "pre-cache-image-task", "list", "--request", request)
			data := syncedContractData(t, out)
			if string(data["NextToken"]) != `"cur"` || data["TotalCount"] != nil {
				t.Fatalf("unexpected cursor page: %s", out)
			}
		})
	}
}

func TestPreCacheListRejectsInvalidPaginationBeforeHTTP(t *testing.T) {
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
