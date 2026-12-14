package cli

import (
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

func TestResolveChannel(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want apimeta.Channel
		code string
	}{
		{"", apimeta.Stable, ""},
		{"0", apimeta.Stable, ""},
		{"False", apimeta.Stable, ""},
		{"1", apimeta.Preview, ""},
		{"true", apimeta.Preview, ""},
		{"T", apimeta.Preview, ""},
		{"bogus", apimeta.Stable, "INVALID_CONFIG"},
	} {
		got, err := ResolveChannel(func(name string) string {
			if name != "AGR_UNSTABLE_PREVIEW" {
				t.Fatalf("unexpected env lookup %q", name)
			}
			return tc.env
		})
		if got != tc.want || (err != nil) != (tc.code != "") || err != nil && ClassifyCLIError(err).Failure.Code != tc.code {
			t.Errorf("AGR_UNSTABLE_PREVIEW=%q: got %s, %v, want %s %s", tc.env, got, err, tc.want, tc.code)
		}
	}
}

func TestRejectRegistryChannelSwitch(t *testing.T) {
	withFreshCLI(t, func() {
		apimeta.UseChannel(t, apimeta.Preview)
		if err := AttachCommandRegistry(commandRegistry); err == nil {
			t.Fatal("accepted a second channel on the same root")
		}
	})
}
