package progress

import (
	"bytes"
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

func TestSpinnerNoColorClearsLongestFrame(t *testing.T) {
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

		clear := "\r" + strings.Repeat(" ", utf8.RuneCountInString(frames[0]+" "+long)) + "\r"
		got := buf.String()
		if strings.Contains(got, "\033") || !strings.Contains(got, long+clear+"\r"+frames[1]+" short") || !strings.HasSuffix(got, "short"+clear) {
			t.Fatalf("no-color output did not clear the longest frame: %q", got)
		}
	})
}

func TestSpinnerConcurrentLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buf bytes.Buffer
		sp := New(&buf)
		var wg sync.WaitGroup
		for worker := range 12 {
			wg.Go(func() {
				for step := range 100 {
					switch (worker + step) % 5 {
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
