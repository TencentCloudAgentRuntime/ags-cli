package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func TestRegistryRuntimeDepsSpinnerWithDebugLogPTY(t *testing.T) {
	const cols = 60
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ENODEV) || errors.Is(err, os.ErrPermission) {
		t.Skipf("PTY unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = master.Close() }()
	fd := int(master.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close() }()
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: cols}); err != nil {
		t.Fatal(err)
	}

	streams, stdout, _ := installRegistrySpinnerGlobals(t)
	streams.ErrOut = terminal
	streams.SetStderrTTY(true)
	previousDebug, previousPath := debugFlag, debugLogFlag
	t.Cleanup(func() {
		closeDebugLog()
		debugFlag, debugLogFlag = previousDebug, previousPath
	})
	debugFlag, debugLogFlag = true, filepath.Join(t.TempDir(), "debug.log")
	startDebugLog()
	if _, ok := streams.ErrOut.(*debugLog); !ok {
		t.Fatal("debug log did not wrap stderr")
	}

	synctest.Test(t, func(t *testing.T) {
		sp := registryRuntimeDeps("instance.create").Spinner()
		if got := sp.MaxMessageWidth(); got != cols-3 {
			t.Errorf("message width with debug log = %d, want %d", got, cols-3)
		}
		sp.StartAfter(time.Millisecond, "Creating instance "+strings.Repeat("x", 100))
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		sp.Cleanup()
	})

	closeDebugLog()
	if err := terminal.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(master)
	if err != nil && !errors.Is(err, unix.EIO) { // Linux PTYs return EIO once the slave closes.
		t.Fatal(err)
	}
	animation, _, ok := strings.Cut(string(output), "Debug log: ")
	const clearLine = "\r\033[K"
	if !ok || strings.Contains(animation, "\n") || !strings.HasSuffix(animation, clearLine) {
		t.Fatalf("PTY output = %q, want a cleared spinner followed by the debug log path", output)
	}
	frames := 0
	for frame := range strings.SplitSeq(animation, clearLine) {
		if frame == "" {
			continue
		}
		frames++
		columns := utf8.RuneCountInString(strings.TrimPrefix(frame, "\r"))
		if columns > cols-1 || !strings.HasSuffix(frame, "...") {
			t.Errorf("frame = %q (%d columns), want truncation to at most %d columns", frame, columns, cols-1)
		}
	}
	if frames == 0 || stdout.Len() != 0 {
		t.Fatalf("frames = %d, stdout = %q; want animation on stderr only", frames, stdout)
	}
}
