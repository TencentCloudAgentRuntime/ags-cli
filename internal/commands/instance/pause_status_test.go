package instance

import (
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
)

func TestPauseResultText(t *testing.T) {
	for _, tc := range []struct {
		name string
		data apivalue.Object
		want string
	}{
		{"paused", apivalue.Object{"InstanceStatus": "PAUSED"}, "Instance paused: ins-unit"},
		{"pausing", apivalue.Object{"InstanceStatus": "PAUSING"}, "Instance pause status: PAUSING (ins-unit)"},
		{"failed", apivalue.Object{"InstanceStatus": "PAUSE_FAILED"}, "Instance pause status: PAUSE_FAILED (ins-unit)"},
		{"missing", apivalue.Object{}, "Pause requested: ins-unit"},
		{"empty", apivalue.Object{"InstanceStatus": ""}, "Pause requested: ins-unit"},
		{"null", apivalue.Object{"InstanceStatus": nil}, "Pause requested: ins-unit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pauseResultText(tc.data, "ins-unit"); got != tc.want {
				t.Fatalf("pauseResultText() = %q, want %q", got, tc.want)
			}
		})
	}
}
