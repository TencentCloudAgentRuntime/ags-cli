package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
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

func TestInvalidPreviewConfigScope(t *testing.T) {
	withFreshCLI(t, func() {
		t.Setenv("AGR_UNSTABLE_PREVIEW", "invalid")
		_, err := ResolveChannel(os.Getenv)
		SetPreviewError(err)
		var stdout, stderr bytes.Buffer
		SetIOStreams(&iostreams.IOStreams{In: strings.NewReader(""), Out: &stdout, ErrOut: &stderr})
		rootCmd.SetOut(&stdout)
		rootCmd.SetErr(&stderr)
		data, _ := explainCodeData("INVALID_CONFIG")
		ids := buildSchemaCatalog(rootCmd).allCommands
		if !slices.Contains(ids, "instance.list") || !slices.Contains(ids, "config.set") {
			t.Fatal("incomplete command catalog")
		}
		for _, id := range ids {
			stdout.Reset()
			stderr.Reset()
			os.Args = append([]string{"agr", "-o", "json"}, strings.Split(id, ".")...)
			if id == "explain" {
				os.Args = append(os.Args, "INVALID_CONFIG")
			}
			exit := execute()
			if id == "mcp.serve" {
				if stdout.Len() != 0 || !strings.Contains(stderr.String(), "Code: INVALID_CONFIG") || exit != 2 || !slices.Contains(data.AffectedCommands, id) {
					t.Fatalf("stdio preflight: exit=%d stdout=%q stderr=%q", exit, stdout.String(), stderr.String())
				}
				continue
			}
			var env output.Envelope
			if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
				t.Fatalf("%s: %v, stderr %s", id, err, &stderr)
			}
			emitted := env.Failure != nil && env.Failure.Code == "INVALID_CONFIG"
			listed := slices.Contains(data.AffectedCommands, id)
			if (emitted && exit != 2) || listed != (emitted || id == "config.set") || (id == "config.set" && emitted) {
				t.Errorf("%s: exit=%d emitted=%t listed=%t", id, exit, emitted, listed)
			}
		}
	})
}
