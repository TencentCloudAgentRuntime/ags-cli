package command

import (
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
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

func TestCommandSpecProjectsRequiredFlags(t *testing.T) {
	binding := APIBinding{Fields: []apimeta.FieldSpec{
		{Name: "Name", Required: true, Inputs: []apimeta.InputSpec{{Flag: "name"}}},
		{Name: "ID", Required: true, Inputs: []apimeta.InputSpec{{Flag: "id"}, {Positional: true, Name: "id"}}},
		{Name: "Description", Inputs: []apimeta.InputSpec{{Flag: "description"}}},
		{Name: "Source", Required: true, Inputs: []apimeta.InputSpec{{Flag: "file"}, {Flag: "url"}}},
		{Name: "Limit", Required: true, Inputs: []apimeta.InputSpec{{Flag: "limit", SendDefault: true, Default: 20}}},
	}}
	for _, disabled := range []bool{false, true} {
		binding.DisableRequestFlag = disabled
		flags := binding.CommandSpec().Flags
		if len(flags) < 6 {
			t.Fatalf("missing flags: %+v", flags)
		}
		for _, flag := range flags {
			if want := disabled && flag.Name == "name"; flag.Required != want {
				t.Errorf("DisableRequestFlag=%t: --%s Required = %t, want %t", disabled, flag.Name, flag.Required, want)
			}
		}
	}
}

func TestParseEffect(t *testing.T) {
	for _, raw := range []string{"create:*", "read:instance", "update:identity", "delete:tunnel"} {
		kind, resource, ok := ParseEffect(raw)
		if !ok || kind+":"+resource != raw || !ValidateEffects([]string{raw}) {
			t.Errorf("rejected effect %q", raw)
		}
	}
	for _, raw := range []string{"", "write:instance", "read", "create: ", ":tool"} {
		if _, _, ok := ParseEffect(raw); ok || ValidateEffects([]string{"read:x", raw}) {
			t.Errorf("accepted invalid effect %q", raw)
		}
	}
}
