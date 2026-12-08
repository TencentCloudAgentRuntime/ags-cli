package resourcewait

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	"golang.org/x/sys/unix"
)

type terminalBuffer struct {
	syncBuffer
	fd uintptr
}

func (b *terminalBuffer) Fd() uintptr { return b.fd }

func TestWaitForHarnessRevisionProgressOnNarrowTerminal(t *testing.T) {
	const cols = 60
	terminal, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ENODEV) || errors.Is(err, os.ErrPermission) {
		t.Skipf("PTY unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close() }()
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: cols}); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name    string
		noColor bool
		clear   string
	}{
		{name: "ANSI", clear: "\r\033[K"},
		{name: "no color", noColor: true, clear: "\r" + strings.Repeat(" ", cols-1) + "\r"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stderr := &terminalBuffer{fd: terminal.Fd()}
				calls := 0
				_, err := WaitForHarnessRevisionPublish(t.Context(), "hns-12345678", 12, func(context.Context, string) (map[string]any, error) {
					calls++
					if calls == 1 {
						return map[string]any{"Status": "PUBLISHING"}, nil
					}
					return map[string]any{"Status": "PUBLISHED"}, nil
				}, Options{
					Interval: 3500 * time.Millisecond,
					Timeout:  5 * time.Second,
					NewSpinner: func() *progress.Spinner {
						return progress.NewForCLI(stderr, false, false, true, tt.noColor)
					},
				})
				if err != nil {
					t.Fatal(err)
				}

				got := stderr.String()
				for seconds := range 4 {
					want := fmt.Sprintf("(PUBLISHING, %ds)...", seconds)
					if !strings.Contains(got, want) {
						t.Errorf("missing progress suffix %q", want)
					}
				}
				for frame := range strings.SplitSeq(got, "\r") {
					if utf8.RuneCountInString(frame) > cols-1 {
						t.Errorf("frame exceeds %d columns: %q", cols-1, frame)
					}
				}
				if !strings.HasSuffix(got, tt.clear) {
					t.Error("spinner line was not cleared before return")
				}
				time.Sleep(time.Second)
				synctest.Wait()
				if stderr.String() != got {
					t.Error("spinner rendered after return")
				}
			})
		})
	}
}
