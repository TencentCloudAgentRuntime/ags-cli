package cli

import (
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

func TestResolveChannel(t *testing.T) {
	for _, tc := range []struct {
		env  string
		args []string
		want apimeta.Channel
		code string
	}{
		{"", nil, apimeta.Stable, ""},
		{"1", nil, apimeta.Preview, ""},
		{"T", nil, apimeta.Preview, ""},
		{"False", nil, apimeta.Stable, ""},
		{"bogus", nil, apimeta.Stable, "INVALID_CONFIG"},
		{"bogus", []string{"--preview"}, apimeta.Preview, ""},
		{"bogus", []string{"--preview=false"}, apimeta.Stable, ""},
		{"1", []string{"--preview=false"}, apimeta.Stable, ""},
		{"1", []string{"--preview", "version", "--preview=0"}, apimeta.Stable, ""},
		{"0", []string{"--preview=false", "--preview=TRUE"}, apimeta.Preview, ""},
		{"", []string{"--preview=invalid"}, apimeta.Stable, "INVALID_USAGE"},
		{"", []string{"--preview="}, apimeta.Stable, "INVALID_USAGE"},
		{"", []string{"instance", "exec", "x", "--", "--preview"}, apimeta.Stable, ""},
		{"", []string{"-ojson", "--region=foo", "--preview", "--", "--preview=false"}, apimeta.Preview, ""},
		{"", []string{"--debug", "--preview"}, apimeta.Preview, ""},
	} {
		got, err := ResolveChannel(tc.args, func(name string) string {
			if name != "AGR_PREVIEW" {
				t.Fatalf("unexpected env lookup %q", name)
			}
			return tc.env
		})
		if got != tc.want || (err != nil) != (tc.code != "") || err != nil && ClassifyCLIError(err).Failure.Code != tc.code {
			t.Errorf("AGR_PREVIEW=%q args=%q: got %s, %v, want %s %s", tc.env, tc.args, got, err, tc.want, tc.code)
		}
	}
	for _, flag := range []string{"--config", "--output", "-o", "--region", "--domain", "--cloud-endpoint", "--secret-id", "--secret-key", "--token", "--jq", "--debug-log"} {
		for _, args := range [][]string{{flag, "--preview"}, {flag + "=--preview"}} {
			ch, err := ResolveChannel(args, func(string) string { return "" })
			if err != nil || ch != apimeta.Stable {
				t.Errorf("%q: got %s, %v", args, ch, err)
			}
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
