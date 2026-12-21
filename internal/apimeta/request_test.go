package apimeta

import (
	"encoding/json"
	"testing"
)

func TestRequestIntegerBounds(t *testing.T) {
	for _, kind := range []string{"int", "int64", "integer", "uint", "uint64"} {
		unsigned := kind == "uint" || kind == "uint64"
		for _, tc := range []struct {
			value string
			valid bool
		}{
			{"-9223372036854775809", false}, {"-9223372036854775808", !unsigned},
			{"9223372036854775807", true}, {"9223372036854775808", unsigned},
			{"18446744073709551615", unsigned}, {"18446744073709551616", false},
			{"1.5", false}, {"1e6", true},
		} {
			err := objectLookup(nil).validateValue(kind, kind, json.Number(tc.value), "field")
			if (err == nil) != tc.valid {
				t.Errorf("%s %s: %v", kind, tc.value, err)
			}
		}
	}
}

func TestCatalogIntegerSignedness(t *testing.T) {
	for _, tc := range []struct {
		action, field string
		unsigned      bool
	}{
		{"DescribeDeploymentList", "Offset", false},
		{"DescribeHarnessRevision", "Revision", true},
		{"DescribeModelProviderRevision", "Revision", true},
	} {
		for _, n := range []json.Number{"-1", "18446744073709551615", "18446744073709551616"} {
			err := ForChannel(Preview).ValidateRequest(tc.action, map[string]any{tc.field: n})
			wantValid := n == "-1" && !tc.unsigned || n == "18446744073709551615" && tc.unsigned
			if (err == nil) != wantValid {
				t.Errorf("%s.%s=%s: %v", tc.action, tc.field, n, err)
			}
		}
	}
}
