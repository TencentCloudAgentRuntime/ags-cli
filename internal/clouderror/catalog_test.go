package clouderror

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestPublicCatalog(t *testing.T) {
	var entries []Entry
	if err := json.Unmarshal([]byte(catalogJSON), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 197 {
		t.Fatalf("expected 197 public codes, got %d", len(entries))
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		entry.ExitCode = output.ExitCodeForKind(entry.Kind)
		key := strings.ToLower(entry.Code)
		if seen[key] || key == "" || entry.Kind == "" || entry.ExitCode == 0 ||
			entry.Meaning == "" || len(entry.Fix) == 0 || len(entry.Related) == 0 {
			t.Errorf("duplicate or incomplete entry: %+v", entry)
		}
		seen[key] = true
		if got := Lookup(key); !reflect.DeepEqual(got, entry) {
			t.Errorf("lookup for %s returned %+v", key, got)
		}
		if strings.HasPrefix(key, "limitexceeded") || key == "resourceinsufficient.subnetip" {
			if entry.Retryable || entry.Kind == output.KindRateLimit || strings.Contains(strings.ToLower(strings.Join(entry.Fix, " ")), "wait and retry") {
				t.Errorf("capacity error suggests retry: %+v", entry)
			}
		}
	}
}

func TestLookupReturnsIndependentGuidance(t *testing.T) {
	got := Lookup("AuthFailure.Registry")
	got.Fix[0], got.Related[0] = "", ""
	if next := Lookup("AuthFailure.Registry"); next.Fix[0] == "" || next.Related[0] == "" {
		t.Fatal("caller modified the embedded catalog")
	}
}
