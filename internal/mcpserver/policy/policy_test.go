package policy

import (
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func TestReadOnly(t *testing.T) {
	for _, tc := range []struct {
		id      string
		local   bool
		effects []string
		want    bool
	}{
		{"instance.list", false, nil, true},
		{"instance.get", false, nil, true},
		{"tool.list", false, nil, true},
		{"tool.get", false, nil, true},
		{"instance.create", false, nil, false},
		{"instance.list", true, nil, false},
		{"instance.list", true, []string{"read:instance"}, false},
		{"instance.list", false, []string{"read:"}, false},
		{"instance.list", false, []string{"read:instance", "update:instance"}, false},
		{"instance.list", false, []string{"read:instance", "read:tool"}, true},
		{"api.call", false, []string{"read:instance"}, false},
	} {
		d := command.Def{Spec: command.Spec{ID: tc.id, SupportsJSON: true, LocalMutation: tc.local}}
		d.Spec.Output.Effects = tc.effects
		if got := ReadOnly(d); got != tc.want {
			t.Errorf("%s local=%t effects=%v: got %t", tc.id, tc.local, tc.effects, got)
		}
	}
}
