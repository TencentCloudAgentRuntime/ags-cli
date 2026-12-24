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

func TestLookupKnown(t *testing.T) {
	for _, tt := range []struct {
		input, code, kind string
		retryable         bool
	}{
		{"operationdenied", "OperationDenied", output.KindConflict, false},
		{"operationdenied.concurrentquotagroupoperation", "OperationDenied.ConcurrentQuotaGroupOperation", output.KindConflict, true},
		{"operationdenied.Other", "operationdenied.Other", output.KindConflict, false},
		{"ResourceInsufficient.SubnetIP.Other", "ResourceInsufficient.SubnetIP.Other", output.KindConflict, false},
		{"FailedOperation.Other", "FailedOperation.Other", output.KindGenericError, false},
	} {
		t.Run(tt.input, func(t *testing.T) {
			got, ok := LookupKnown(tt.input)
			if !ok || got.Code != tt.code || got.Kind != tt.kind || got.ExitCode != output.ExitCodeForKind(tt.kind) || got.Retryable != tt.retryable {
				t.Fatalf("LookupKnown(%q) = %+v, %t", tt.input, got, ok)
			}
			if !reflect.DeepEqual(Lookup(tt.input), got) {
				t.Errorf("Lookup and LookupKnown disagree for %q", tt.input)
			}
		})
	}
}

func TestLookupUnknown(t *testing.T) {
	for _, code := range []string{"", "OperationDeniedOther", "Unknown.Subcode"} {
		if got, ok := LookupKnown(code); ok || !reflect.DeepEqual(got, Entry{}) {
			t.Errorf("LookupKnown(%q) = %+v, %t", code, got, ok)
		}
		if got := Lookup(code); got.Code != code || got.Kind != output.KindGenericError || got.ExitCode != output.ExitGenericError || len(got.Fix) == 0 {
			t.Errorf("Lookup(%q) = %+v", code, got)
		}
	}
}

func TestHasExact(t *testing.T) {
	for _, code := range []string{"AuthFailure.Registry", "authfailure.registry", "OperationDenied"} {
		if !HasExact(code) {
			t.Errorf("HasExact(%q) = false, want true", code)
		}
	}
	for _, code := range []string{"", "AuthFailure.Regsitry", "FailedOperation.Other", "Unknown.Subcode"} {
		if HasExact(code) {
			t.Errorf("HasExact(%q) = true, want false", code)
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
