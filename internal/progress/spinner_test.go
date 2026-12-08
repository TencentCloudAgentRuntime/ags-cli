package progress

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"
)

func TestNopSpinnerDoesNothing(t *testing.T) {
	sp := Nop()
	// Should not panic.
	sp.Start("hello")
	sp.StartAfter(time.Second, "pending")
	sp.Update("updated")
	sp.UpdateFunc(func() string {
		t.Error("no-op spinner evaluated its message callback")
		return ""
	})
	sp.Stop("✓", "done")
	sp.Cleanup()
}

func TestNopSpinnerWithNilWriter(t *testing.T) {
	sp := New(nil)
	// Should not panic.
	sp.Start("hello")
	sp.Stop("✓", "done")
	sp.Cleanup()
}

func TestSpinnerWritesFramesToWriter(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)
	sp.Start("Loading...")
	// Wait for at least 2 frames to render (80ms per frame; 300ms is ~3-4 frames).
	time.Sleep(300 * time.Millisecond)
	sp.Stop("✓", "Done")

	output := buf.String()
	// Should contain at least one spinner frame.
	hasFrame := false
	for _, f := range frames {
		if strings.Contains(output, f) {
			hasFrame = true
			break
		}
	}
	if !hasFrame {
		t.Fatalf("expected spinner frame in output, got: %q", output)
	}
	// Should contain the final status line.
	if !strings.Contains(output, "✓ Done") {
		t.Fatalf("expected final status '✓ Done' in output, got: %q", output)
	}
}

func TestSpinnerStopWithError(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)
	sp.Start("Creating...")
	time.Sleep(100 * time.Millisecond)
	sp.Stop("✗", "Failed")

	output := buf.String()
	if !strings.Contains(output, "✗ Failed") {
		t.Fatalf("expected '✗ Failed' in output, got: %q", output)
	}
}

func TestSpinnerCleanupDoesNotPrintStatus(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)
	sp.Start("Working...")
	time.Sleep(100 * time.Millisecond)
	sp.Cleanup()

	output := buf.String()
	// Cleanup should NOT print a status line (no ✓ or ✗).
	if strings.Contains(output, "✓") || strings.Contains(output, "✗") {
		t.Fatalf("cleanup should not print status, got: %q", output)
	}
}

func TestSpinnerMultiStep(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)

	// Step 1
	sp.Start("Step 1...")
	time.Sleep(100 * time.Millisecond)
	sp.Stop("✓", "Step 1 complete")

	// Step 2
	sp.Start("Step 2...")
	time.Sleep(100 * time.Millisecond)
	sp.Stop("✓", "Step 2 complete")

	output := buf.String()
	if !strings.Contains(output, "✓ Step 1 complete") {
		t.Fatalf("missing step 1 in output: %q", output)
	}
	if !strings.Contains(output, "✓ Step 2 complete") {
		t.Fatalf("missing step 2 in output: %q", output)
	}
}

func TestSpinnerDoubleStopDoesNotPanic(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)
	sp.Start("test")
	time.Sleep(100 * time.Millisecond)
	sp.Stop("✓", "first")
	// Second stop should not panic.
	sp.Stop("✓", "second")
}

func TestSpinnerStartOverwritesPreviousStep(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)
	sp.Start("First step")
	time.Sleep(100 * time.Millisecond)
	// Starting a new step without stopping should cleanly transition.
	sp.Start("Second step")
	time.Sleep(100 * time.Millisecond)
	sp.Stop("✓", "Done")

	output := buf.String()
	if !strings.Contains(output, "✓ Done") {
		t.Fatalf("expected final status in output: %q", output)
	}
}

func TestSpinnerMessage(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)
	sp.Start("Creating instance...")
	time.Sleep(150 * time.Millisecond)
	sp.Stop("✓", "Instance created")

	output := buf.String()
	if !strings.Contains(output, "Creating instance...") {
		t.Fatalf("expected message in spinner output: %q", output)
	}
}

func TestSpinnerStopWithoutStartIsNoop(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)
	// Stop without Start should not print anything or panic.
	sp.Stop("✓", "should not appear")

	output := buf.String()
	if output != "" {
		t.Fatalf("expected no output when Stop called without Start, got: %q", output)
	}
}

func TestSpinnerCleanupWithoutStartIsNoop(t *testing.T) {
	var buf bytes.Buffer
	sp := New(&buf)
	// Cleanup without Start should not panic.
	sp.Cleanup()

	output := buf.String()
	if output != "" {
		t.Fatalf("expected no output, got: %q", output)
	}
}

func TestSpinnerCleanupBeforeDelayWritesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		sp := New(&buf)
		sp.StartAfter(time.Second, "pending")
		synctest.Wait()
		time.Sleep(500 * time.Millisecond)
		sp.Cleanup()
		time.Sleep(time.Second)
		if got := buf.String(); got != "" {
			t.Fatalf("cleanup before delay wrote %q", got)
		}
	})
}

func TestSpinnerStopBeforeDelayWritesStatusOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		sp := New(&buf)
		sp.StartAfter(time.Second, "pending")
		synctest.Wait()
		sp.Stop("✓", "done")
		if got := buf.String(); got != "✓ done\n" {
			t.Fatalf("output before delay = %q, want status line only", got)
		}
	})
}

func TestSpinnerStartAfterRendersLatestMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf spinnerOutput
		sp := New(&buf)
		defer sp.Cleanup()
		sp.StartAfter(time.Second, "initial")
		synctest.Wait()
		time.Sleep(500 * time.Millisecond)
		sp.Update("pending update")
		synctest.Wait()
		if got := buf.String(); got != "" {
			t.Fatalf("spinner rendered before delay: %q", got)
		}

		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if got := buf.String(); !strings.HasSuffix(got, frames[0]+" pending update") {
			t.Fatalf("frame at delay = %q, want first frame with pending update", got)
		}

		sp.Update("active update")
		time.Sleep(80 * time.Millisecond)
		synctest.Wait()
		if got := buf.String(); !strings.HasSuffix(got, frames[1]+" active update") {
			t.Fatalf("frame after Update = %q, want next frame with active update", got)
		}
	})
}

func TestSpinnerUpdateFuncRendersEachFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf spinnerOutput
		sp := New(&buf)
		defer sp.Cleanup()
		started := time.Now()
		sp.StartAfter(80*time.Millisecond, "pending")
		sp.UpdateFunc(func() string { return time.Since(started).String() })
		for _, want := range []string{"80ms", "160ms", "240ms"} {
			time.Sleep(80 * time.Millisecond)
			synctest.Wait()
			if got := buf.String(); !strings.HasSuffix(got, " "+want) {
				t.Fatalf("output = %q, want frame with %s", got, want)
			}
		}

		sp.Update("static message")
		time.Sleep(80 * time.Millisecond)
		synctest.Wait()
		if got := buf.String(); !strings.HasSuffix(got, " static message") {
			t.Fatalf("output = %q, want static message", got)
		}

		sp.UpdateFunc(func() string { return "previous run" })
		sp.Start("new run")
		synctest.Wait()
		time.Sleep(80 * time.Millisecond)
		synctest.Wait()
		if got := buf.String(); !strings.HasSuffix(got, " new run") {
			t.Fatalf("output = %q, want message from Start", got)
		}
	})
}

func TestSpinnerCleanupJoinsMessageCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf spinnerOutput
		sp := New(&buf)
		entered, release, cleaned := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var calls int
		sp.StartAfter(time.Millisecond, "pending")
		sp.UpdateFunc(func() string {
			calls++
			if calls == 1 {
				close(entered)
				<-release
			}
			return "frame"
		})
		<-entered
		go func() {
			sp.Cleanup()
			close(cleaned)
		}()
		synctest.Wait()
		select {
		case <-cleaned:
			t.Error("Cleanup returned while the message callback was running")
		default:
		}
		close(release)
		<-cleaned
		time.Sleep(time.Second)
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("message callback called %d times, want one call before Cleanup returned", calls)
		}
	})
}

type spinnerOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *spinnerOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *spinnerOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestSpinnerUpdateDoesNotStartInactiveRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		sp := New(&buf)
		sp.Update("inactive")
		time.Sleep(time.Second)
		sp.Stop("✓", "done")
		if got := buf.String(); got != "" {
			t.Fatalf("update of inactive spinner wrote %q", got)
		}
	})
}

func TestSpinnerNoColorClearsPreviousFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		sp := NewForCLI(&buf, false, false, true, true)
		defer sp.Cleanup()
		long := strings.Repeat("é", 100)
		sp.StartAfter(time.Millisecond, long)
		synctest.Wait()
		time.Sleep(time.Millisecond)
		synctest.Wait()
		sp.Update("short")
		time.Sleep(80 * time.Millisecond)
		synctest.Wait()
		sp.Cleanup()

		clearLong := "\r" + strings.Repeat(" ", utf8.RuneCountInString(frames[0]+" "+long)) + "\r"
		clearShort := "\r       \r"
		got := buf.String()
		want := "\r" + frames[0] + " " + long + clearLong + "\r" + frames[1] + " short" + clearShort
		if got != want {
			t.Fatalf("no-color output = %q, want %q", got, want)
		}
	})
}

func TestSpinnerMaxMessageWidth(t *testing.T) {
	if got := New(nil).MaxMessageWidth(); got != 0 {
		t.Errorf("nil writer message width = %d, want 0", got)
	}
	sp := New(io.Discard)
	if got := sp.MaxMessageWidth(); got != 0 {
		t.Errorf("unknown terminal message width = %d, want 0", got)
	}
	for _, tt := range []struct{ cols, want int }{
		{cols: -1, want: 0},
		{cols: 1, want: 1},
		{cols: 2, want: 1},
		{cols: 3, want: 1},
		{cols: 4, want: 1},
		{cols: 60, want: 57},
	} {
		sp.widthFn = func() int { return tt.cols }
		if got := sp.MaxMessageWidth(); got != tt.want {
			t.Errorf("message width at %d terminal columns = %d, want %d", tt.cols, got, tt.want)
		}
	}
}

func TestSpinnerNarrowTerminalFramesAndCleanup(t *testing.T) {
	for _, tt := range []struct {
		cols    int
		noColor bool
	}{
		{cols: 40}, {cols: 40, noColor: true}, {cols: 60}, {cols: 60, noColor: true},
	} {
		t.Run(fmt.Sprintf("cols=%d/no-color=%t", tt.cols, tt.noColor), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var buf bytes.Buffer
				sp := NewForCLI(&buf, false, false, true, tt.noColor)
				sp.widthFn = func() int { return tt.cols }
				defer sp.Cleanup()
				msg := "Waiting for harness revision " + strings.Repeat("x", 64) + " (DEPLOYING, 3s)..."
				sp.StartAfter(time.Millisecond, msg)
				synctest.Wait()
				time.Sleep(time.Millisecond)
				synctest.Wait()
				sp.Update("界" + strings.Repeat("y", 64))
				time.Sleep(80 * time.Millisecond)
				synctest.Wait()
				sp.Cleanup()

				maxCols := tt.cols - 1
				// Both lines use exactly maxCols, including the two columns for 界.
				first := "\r" + frames[0] + " " + msg[:maxCols-5] + "..."
				second := "\r" + frames[1] + " 界" + strings.Repeat("y", maxCols-7) + "..."
				clear := "\r\033[K"
				want := clear + first + clear + second + clear
				if tt.noColor {
					clear = "\r" + strings.Repeat(" ", maxCols) + "\r"
					want = first + clear + second + clear
				}
				if got := buf.String(); got != want {
					t.Fatalf("terminal output = %q, want %q", got, want)
				}
			})
		})
	}
}

type wrappedWriter struct{ io.Writer }

func (w *wrappedWriter) Unwrap() io.Writer { return w.Writer }

type fdProbeWriter struct {
	io.Writer
	called bool
}

func (w *fdProbeWriter) Fd() uintptr {
	w.called = true
	return ^uintptr(0) // An invalid descriptor still lets us observe the lookup.
}

func TestWriterTerminalWidthUnwrapsWriter(t *testing.T) {
	probe := &fdProbeWriter{Writer: io.Discard}
	wrapped := &wrappedWriter{Writer: &wrappedWriter{Writer: probe}}
	if got := writerTerminalWidth(wrapped); got != 0 || !probe.called {
		t.Fatalf("terminal width = %d, Fd called = %t; want unknown width after querying Fd", got, probe.called)
	}

	cycle := &wrappedWriter{}
	cycle.Writer = cycle
	if got := writerTerminalWidth(cycle); got != 0 {
		t.Errorf("terminal width for a self-wrapping writer = %d, want 0", got)
	}
	if got := writerTerminalWidth(&wrappedWriter{}); got != 0 {
		t.Errorf("terminal width for a nil wrapped writer = %d, want 0", got)
	}
}

func TestFitFrameColumnWidths(t *testing.T) {
	for _, tt := range []struct {
		line        string
		limit       int
		want        string
		wantColumns int
	}{
		{line: "⠋ 界e\u0301", want: "⠋ 界e\u0301", wantColumns: 5},
		{line: "⠋ 界e\u0301", limit: 5, want: "⠋ 界e\u0301", wantColumns: 5},
		{line: "⠋ 界", limit: 1, want: "⠋", wantColumns: 1},
		{line: "⠋ 界ab", limit: 3, want: "⠋ ", wantColumns: 2},
		{line: "⠋ 界abc", limit: 6, want: "⠋ ...", wantColumns: 5},
	} {
		if got, columns := fitFrame(tt.line, tt.limit); got != tt.want || columns != tt.wantColumns {
			t.Errorf("fitFrame(%q, %d) = %q, %d, want %q, %d", tt.line, tt.limit, got, columns, tt.want, tt.wantColumns)
		}
	}
}

func TestSpinnerConcurrentLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		sp := New(&buf)
		var wg sync.WaitGroup
		for worker := range 12 {
			wg.Go(func() {
				for step := range 100 {
					switch (worker + step) % 6 {
					case 0:
						sp.Start("active")
					case 1:
						sp.StartAfter(time.Millisecond, "pending")
					case 2:
						sp.Update("updated")
					case 3:
						sp.Stop("✓", "done")
					case 4:
						sp.Cleanup()
					case 5:
						sp.UpdateFunc(func() string { return fmt.Sprintf("worker %d step %d", worker, step) })
					}
					time.Sleep(time.Millisecond)
				}
			})
		}
		wg.Wait()
		sp.Cleanup()
		before := buf.String()
		time.Sleep(time.Second)
		synctest.Wait()
		if got := buf.String(); got != before {
			t.Fatal("spinner wrote after cleanup")
		}
	})
}
