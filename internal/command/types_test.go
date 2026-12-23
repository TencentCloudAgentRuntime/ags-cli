package command

import (
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
)

func TestDepsSpinnerUsesFactory(t *testing.T) {
	want := progress.Nop()
	calls := 0
	deps := Deps{NewSpinner: func() *progress.Spinner {
		calls++
		return want
	}}
	if got := deps.WithDefaults().Spinner(); got != want || calls != 1 {
		t.Fatalf("Spinner() = %p, factory called %d times; want %p and one call", got, calls, want)
	}
}

func TestDepsSpinnerDefaultsToNoopEvenOnTTY(t *testing.T) {
	for _, tt := range []struct {
		name    string
		factory func() *progress.Spinner
	}{
		{name: "missing factory"},
		{name: "nil result", factory: func() *progress.Spinner { return nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			streams, _, _, stderr := iostreams.Test()
			streams.SetStderrTTY(true)
			sp := (Deps{IO: streams, NewSpinner: tt.factory}).WithDefaults().Spinner()
			sp.Start("working")
			sp.Stop("✓", "done")
			if got := stderr.String(); got != "" {
				t.Fatalf("fallback spinner wrote %q", got)
			}
		})
	}
}

func TestWithDefaultsKeepsProcessStdinImplicit(t *testing.T) {
	if got := (Deps{}).WithDefaults().WithDefaults(); got.Stdin != nil {
		t.Fatal("repeated defaults exposed process stdin")
	}
}
