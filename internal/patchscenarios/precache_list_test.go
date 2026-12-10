package patchscenarios

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/patchcoverage"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/patchtest"
)

func TestPrecacheListPaginationCandidate(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	binary := buildPrecacheCandidate(t, root, filepath.Join(dir, "agr-preview"))
	plan := patchcoverage.Plan{Bindings: []patchcoverage.Binding{
		{Scenario: precacheListScenario, Assertions: precacheListAssertions},
	}}
	requests := []string{
		`{"Offset":0,"Limit":2}`,
		`{"Offset":0,"Limit":1}`, `{"Offset":0,"Limit":1}`,
		`{"Offset":1,"Limit":1}`, `{"Offset":1,"Limit":1}`,
		`{"Offset":0}`, `{"Offset":0,"Limit":1,"NeedTotalCount":false}`,
		`{"Offset":0,"NextToken":""}`, `{"Offset":0,"NextToken":""}`,
		`{"Offset":0,"NextToken":null}`, `{"Offset":0,"MaxResults":null}`,
		`{"MaxResults":1}`, `{"MaxResults":1,"NextToken":"1"}`,
		`{"Offset":null,"MaxResults":1}`, `{"MaxResults":1,"NextToken":"1"}`,
		`{"Limit":null,"MaxResults":1}`, `{"MaxResults":1,"NextToken":"1"}`,
	}
	negativeOffsetCall := int32(len(requests) + 1)

	for _, tc := range []struct {
		name     string
		failCall int32
	}{
		{name: "unmodified"},
		{"insufficient records", 1},
		{"flags lose default total", 2},
		{"request loses default total", 3},
		{"ignore-offset", 4},
		{"offset zero still selects cursor", 6},
		{"standard retains cursor", 2},
		{"explicit false still returns total", 7},
		{"cursor response loses token", 12},
		{"cursor exceeds page size", 12},
		{"empty-cursor", 12},
		{"ignore-next-token", 13},
		{"skip-cursor-item", 13},
		{"wrong-cursor-first-item", 14},
		{"negative offset reaches service", negativeOffsetCall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := binary
			wantRequests := requests
			if tc.failCall == negativeOffsetCall {
				candidate = buildPrecacheCandidate(t, root, filepath.Join(dir, "agr-invalid"), "-overlay="+precacheValidationFault(t, root))
				wantRequests = append(wantRequests, `{"Offset":-1}`)
			}
			rows := []map[string]string{
				{"PreCacheImageId": "pcimg-001"},
				{"PreCacheImageId": "pcimg-002"},
				{"PreCacheImageId": "pcimg-003"},
			}
			var calls, writes atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				action := r.Header.Get("X-TC-Action")
				if strings.HasPrefix(action, "Create") || strings.HasPrefix(action, "Update") || strings.HasPrefix(action, "Delete") {
					writes.Add(1)
				}
				if action != "DescribePreCacheImageList" || r.Header.Get("Authorization") == "" || call > int32(len(wantRequests)) {
					t.Errorf("unexpected HTTP call %d for action %q", call, action)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				// Decode booleans as raw JSON while preserving explicit numeric zero.
				wantFields := precacheRequestFields(t, strings.NewReader(wantRequests[call-1]))
				gotFields := precacheRequestFields(t, r.Body)
				if !maps.Equal(wantFields, gotFields) {
					t.Errorf("call %d payload=%v want=%v", call, gotFields, wantFields)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				offset, _ := strconv.Atoi(gotFields["Offset"])
				start := max(0, offset)
				limit, err := strconv.Atoi(gotFields["Limit"])
				if err != nil {
					limit = 20
				}
				cursorLimit, err := strconv.Atoi(gotFields["MaxResults"])
				cursor := err == nil
				if cursor {
					limit = cursorLimit
					if tc.name != "ignore-next-token" {
						token, _ := strconv.Unquote(gotFields["NextToken"])
						start, _ = strconv.Atoi(token)
						if tc.name == "skip-cursor-item" && start == 1 {
							start = 2
						}
					}
				}
				if tc.name == "ignore-offset" {
					start = 0
				}
				end := min(start+limit, len(rows))
				response := map[string]any{
					"PreCacheImageList": rows[start:end],
					"NextToken":         "",
				}
				if cursor {
					if end < len(rows) {
						response["NextToken"] = strconv.Itoa(end)
					}
					if tc.name == "empty-cursor" {
						response["PreCacheImageList"], response["NextToken"] = rows[:0], ""
					}
				} else if gotFields["NeedTotalCount"] != "false" {
					response["TotalCount"] = len(rows)
				}
				if call == tc.failCall {
					switch tc.name {
					case "insufficient records":
						response["PreCacheImageList"], response["TotalCount"] = rows[:1], 1
					case "flags lose default total", "request loses default total":
						delete(response, "TotalCount")
					case "offset zero still selects cursor":
						delete(response, "TotalCount")
						response["NextToken"] = "cur"
					case "standard retains cursor":
						response["NextToken"] = "cur"
					case "explicit false still returns total":
						response["TotalCount"] = len(rows)
					case "cursor response loses token":
						delete(response, "NextToken")
					case "cursor exceeds page size":
						response["PreCacheImageList"] = rows[:2]
					case "wrong-cursor-first-item":
						response["PreCacheImageList"] = rows[2:3]
					}
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"Response": response}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			results, err := patchtest.Run(t.Context(), plan, Registry, candidate, sandboxEnv(t, server.URL))
			if (err != nil) != (tc.failCall != 0) || len(results) != 1 || results[0].Cleanup != "pass" || writes.Load() != 0 {
				t.Fatalf("results=%+v err=%v write calls=%d", results, err, writes.Load())
			}
			if tc.failCall == 0 {
				if results[0].Calls != len(requests)+12 || calls.Load() != int32(len(requests)) {
					t.Fatalf("expected %d read-only calls and 12 local rejections, results=%+v HTTP calls=%d", len(requests), results, calls.Load())
				}
			} else if results[0].Status != "fail" || calls.Load() != tc.failCall {
				t.Fatalf("fault should fail at HTTP call %d, results=%+v HTTP calls=%d", tc.failCall, results, calls.Load())
			}
		})
	}
}

func precacheRequestFields(t *testing.T, body io.Reader) map[string]string {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.NewDecoder(body).Decode(&fields); err != nil {
		t.Errorf("invalid request body: %v", err)
	}
	result := make(map[string]string, len(fields))
	for field, raw := range fields {
		result[field] = string(raw)
	}
	return result
}

func buildPrecacheCandidate(t *testing.T, root, binary string, flags ...string) string {
	t.Helper()
	args := append([]string{"build", "-buildvcs=false", "-tags=preview", "-o", binary}, flags...)
	build := exec.CommandContext(t.Context(), "go", append(args, "./cmd/agr")...)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return binary
}

func precacheValidationFault(t *testing.T, root string) string {
	t.Helper()
	source := filepath.Join(root, "internal/commands/precacheimagetask/list/pagination_preview.go")
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	faulty := strings.Replace(string(data), "n < 0", "n < -1", 1)
	if faulty == string(data) {
		t.Fatal("negative offset check not found")
	}
	dir := t.TempDir()
	replacement := filepath.Join(dir, "pagination_preview.go")
	if err := os.WriteFile(replacement, []byte(faulty), 0o600); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(dir, "overlay.json")
	encoded, err := json.Marshal(map[string]map[string]string{"Replace": {source: replacement}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	return overlay
}
