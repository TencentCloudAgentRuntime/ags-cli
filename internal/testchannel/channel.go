// Package testchannel exercises runtime projections without replacing a live Cobra tree.
package testchannel

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

// Env pins CLI subprocesses even when the outer shell has an override.
func Env() string {
	if apimeta.ActiveChannel() == apimeta.Preview {
		return "AGR_UNSTABLE_PREVIEW=1"
	}
	return "AGR_UNSTABLE_PREVIEW=0"
}

type channelTest[T any] interface {
	Helper()
	Cleanup(func())
	Run(string, func(T)) bool
	Context() context.Context
	Name() string
	TempDir() string
	Fatalf(string, ...any)
}

// Both is for tests that inspect catalogs or construct fresh definitions.
func Both[T channelTest[T]](t T, test func(T)) {
	t.Helper()
	for _, ch := range []apimeta.Channel{apimeta.Stable, apimeta.Preview} {
		t.Run(string(ch), func(t T) {
			apimeta.UseChannel(t, ch)
			test(t)
		})
	}
}

// Isolated re-executes a top-level test per channel when it attaches the
// process-wide registry or caches schema results.
func Isolated[T channelTest[T]](t T, test func(T), channels ...apimeta.Channel) {
	t.Helper()
	const child = "AGR_TEST_CHANNEL_PROCESS"
	if os.Getenv(child) == t.Name() {
		if os.Getenv("AGR_UNSTABLE_PREVIEW") == "1" {
			apimeta.UseChannel(t, apimeta.Preview)
		}
		test(t)
		return
	}
	if len(channels) == 0 {
		channels = []apimeta.Channel{apimeta.Stable, apimeta.Preview}
	}
	name := t.Name()
	for _, ch := range channels {
		t.Run(string(ch), func(t T) {
			apimeta.UseChannel(t, ch)
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+regexp.QuoteMeta(name)+"$")
			env := make([]string, 0, len(os.Environ())+4)
			for _, entry := range os.Environ() {
				if key, _, _ := strings.Cut(entry, "="); strings.EqualFold(key, "AGR_UNSTABLE_PREVIEW") {
					continue
				}
				env = append(env, entry)
			}
			cmd.Env = append(env, child+"="+name, Env(), "GORACE=atexit_sleep_ms=0", "GOCOVERDIR="+t.TempDir())
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", name, err, out)
			}
		})
	}
}
