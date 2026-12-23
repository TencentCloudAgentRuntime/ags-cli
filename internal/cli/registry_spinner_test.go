package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
)

// installRegistrySpinnerGlobals replaces the process-wide IO streams and the
// global output flags the spinner factory reads, restoring both afterwards.
func installRegistrySpinnerGlobals(t *testing.T) (streams *iostreams.IOStreams, stdout, stderr *bytes.Buffer) {
	t.Helper()
	previousIO, previousOutput, previousNonInteractive, previousNoColor := ios, outputFmt, nonInteractive, noColor
	t.Cleanup(func() {
		ios, outputFmt, nonInteractive, noColor = previousIO, previousOutput, previousNonInteractive, previousNoColor
	})

	streams, _, stdout, stderr = iostreams.Test()
	SetIOStreams(streams)
	outputFmt, nonInteractive, noColor = "text", false, false
	return streams, stdout, stderr
}

// runRegistrySpinner builds the runtime dependencies for commandID, renders one
// spinner frame, and cleans up so assertions observe a complete lifecycle.
func runRegistrySpinner(t *testing.T, commandID string) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		deps := registryRuntimeDeps(commandID)
		sp := deps.Spinner()
		sp.Start("Creating instance...")
		// The first frame renders on the 80ms animation tick.
		time.Sleep(100 * time.Millisecond)
		sp.Cleanup()
	})
}

// TestRegistryRuntimeDepsSpinner covers the display modes the unified spinner
// factory must honour: interactive text animates on stderr, while every
// machine-readable or non-interactive mode writes nothing at all.
func TestRegistryRuntimeDepsSpinner(t *testing.T) {
	const frames = "⠋"

	t.Run("interactive text animates on stderr only", func(t *testing.T) {
		streams, stdout, stderr := installRegistrySpinnerGlobals(t)
		streams.SetStderrTTY(true)

		runRegistrySpinner(t, "instance.create")

		if got := stderr.String(); !strings.Contains(got, frames) || !strings.Contains(got, "Creating instance...") {
			t.Fatalf("stderr = %q, want spinner frame with message", got)
		}
		if got := stdout.String(); got != "" {
			t.Fatalf("stdout = %q, want no bytes", got)
		}
		if got := stderr.String(); !strings.HasSuffix(got, "\r\033[K") {
			t.Fatalf("stderr = %q, want a cleared line after cleanup", got)
		}
	})

	t.Run("json output is silent", func(t *testing.T) {
		streams, stdout, stderr := installRegistrySpinnerGlobals(t)
		streams.SetStderrTTY(true)
		outputFmt = "json"

		runRegistrySpinner(t, "instance.create")

		if got := stderr.String(); got != "" {
			t.Fatalf("stderr = %q, want no bytes", got)
		}
		if got := stdout.String(); got != "" {
			t.Fatalf("stdout = %q, want no bytes", got)
		}
	})

	t.Run("ndjson output is silent", func(t *testing.T) {
		streams, stdout, stderr := installRegistrySpinnerGlobals(t)
		streams.SetStderrTTY(true)
		outputFmt = "ndjson"

		runRegistrySpinner(t, "instance.create")

		if got := stderr.String(); got != "" {
			t.Fatalf("stderr = %q, want no bytes", got)
		}
		if got := stdout.String(); got != "" {
			t.Fatalf("stdout = %q, want no bytes", got)
		}
	})

	t.Run("non-interactive is silent", func(t *testing.T) {
		streams, stdout, stderr := installRegistrySpinnerGlobals(t)
		streams.SetStderrTTY(true)
		nonInteractive = true

		runRegistrySpinner(t, "instance.create")

		if got := stderr.String(); got != "" {
			t.Fatalf("stderr = %q, want no bytes", got)
		}
		if got := stdout.String(); got != "" {
			t.Fatalf("stdout = %q, want no bytes", got)
		}
	})

	t.Run("non-TTY stderr is silent", func(t *testing.T) {
		streams, stdout, stderr := installRegistrySpinnerGlobals(t)
		streams.SetStderrTTY(false)

		runRegistrySpinner(t, "instance.create")

		if got := stderr.String(); got != "" {
			t.Fatalf("stderr = %q, want no bytes", got)
		}
		if got := stdout.String(); got != "" {
			t.Fatalf("stdout = %q, want no bytes", got)
		}
	})

	t.Run("no-color animates without ANSI erase", func(t *testing.T) {
		streams, stdout, stderr := installRegistrySpinnerGlobals(t)
		streams.SetStderrTTY(true)
		noColor = true

		runRegistrySpinner(t, "instance.create")

		got := stderr.String()
		if !strings.Contains(got, frames) || !strings.Contains(got, "Creating instance...") {
			t.Fatalf("stderr = %q, want spinner frame with message", got)
		}
		if strings.Contains(got, "\033[K") {
			t.Fatalf("stderr = %q, want no \\033[K erase sequence", got)
		}
		if out := stdout.String(); out != "" {
			t.Fatalf("stdout = %q, want no bytes", out)
		}
	})

	t.Run("nil streams yields a no-op spinner", func(t *testing.T) {
		previousIO := ios
		t.Cleanup(func() { ios = previousIO })
		SetIOStreams(nil)

		deps := registryRuntimeDeps("instance.create")
		if deps.IO.In != nil || deps.IO.ErrOut != io.Discard {
			t.Fatal("missing CLI streams must remain isolated")
		}
		// Stop without Start proves the spinner has no writer and cannot panic.
		deps.Spinner().Cleanup()
	})
}

// TestRegistryRuntimeDepsSpinnerDepsWiring pins the dependency the create
// commands consume.
func TestRegistryRuntimeDepsSpinnerDepsWiring(t *testing.T) {
	installRegistrySpinnerGlobals(t)

	deps := registryRuntimeDeps("instance.create")
	if deps.NewSpinner == nil {
		t.Fatal("registryRuntimeDeps did not set NewSpinner")
	}
}
