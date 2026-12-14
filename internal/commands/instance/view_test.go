package instance

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
)

func TestTimeout(t *testing.T) {
	for _, tc := range []struct {
		seconds uint64
		want    string
	}{
		{seconds: 7200, want: "2h"},
		{seconds: 300, want: "5m"},
		{seconds: 45, want: "45s"},
	} {
		if got := formatTimeout(tc.seconds); got != tc.want {
			t.Fatalf("Timeout(%d) = %q, want %q", tc.seconds, got, tc.want)
		}
	}
}

func TestMountOptionsDetailDefaults(t *testing.T) {
	name := "workspace"
	detail := mountOptionsDetail([]apivalue.Object{{"Name": name}})
	if !strings.Contains(detail, "MountPath: (default)") || !strings.Contains(detail, "ReadOnly:  (default)") {
		t.Fatalf("detail = %q", detail)
	}
	if got := mountOptionsDetail(nil); got != "" {
		t.Fatalf("empty detail = %q", got)
	}
}

func TestCanonicalDataPreservesScalars(t *testing.T) {
	id := "ins-unit"
	timeout := uint64(300)
	data := canonicalData(apivalue.Object{"InstanceId": id, "TimeoutSeconds": timeout})
	if data["InstanceId"] != id || data["TimeoutSeconds"] != timeout {
		t.Fatalf("data = %#v", data)
	}
}

func TestCanonicalDataDefaultsAndExtensions(t *testing.T) {
	want := map[string]any{
		"InstanceId": "", "ToolId": "", "ToolName": "", "Status": "",
		"Persistent": nil, "TimeoutSeconds": nil, "ExpiresAt": "", "StopReason": "",
		"CreateTime": "", "MountOptions": nil, "CustomConfiguration": nil,
		"NetworkMode": "", "Metadata": nil, "AuthMode": "",
	}
	if got := canonicalData(apivalue.Object{"Status": nil}); !reflect.DeepEqual(got, want) {
		t.Fatalf("missing or null fields normalized to %#v, want %#v", got, want)
	}
	wire := apivalue.Object{
		"UpdateTime": nil, "Persistent": false, "TimeoutSeconds": json.Number("0"),
		"MountOptions":        []any{map[string]any{"Name": "data", "Extension": json.Number("9007199254740993")}},
		"CustomConfiguration": map[string]any{"Future": nil}, "Extra": []any{},
	}
	for key, value := range wire {
		want[key] = value
	}
	if got := canonicalData(wire); !reflect.DeepEqual(got, want) {
		t.Fatalf("extended response = %#v, want %#v", got, want)
	}
}
