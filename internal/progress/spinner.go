// Package progress provides a lightweight terminal spinner for long-running
// operations. The spinner writes to stderr and is automatically disabled when
// stderr is not a TTY, --non-interactive is set, or -o json is active.
//
// Design inspired by AgentCore CLI's deploy/progress.ts:
//   - onProgress(step, status) callback pattern with start/success/error states
//   - 80ms Braille dot animation on \r overwrite
//   - --json mode: Nop() spinner (no output, stdout stays pure)
//   - cleanup() for safe teardown on interrupt/error
//   - Multi-step support via repeated Start()/Stop() calls
package progress

import (
	"fmt"
	"io"
	"sync"
	"time"
	"unicode"

	"golang.org/x/term"
	"golang.org/x/text/width"
)

// frames is the Braille dots spinner animation (10 frames, matching AgentCore).
var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Spinner displays a terminal spinner with a message on stderr.
// It is safe for concurrent use. Use New() for interactive mode or
// Nop() for JSON/non-interactive mode.
type Spinner struct {
	w       io.Writer
	noColor bool
	widthFn func() int

	lifecycleMu sync.Mutex
	stop        chan struct{}
	stopped     chan struct{}
	started     bool // tracks whether a run was ever started

	msgMu sync.Mutex
	msg   string
	msgFn func() string
}

// New creates a new Spinner that writes to the given writer (typically stderr).
// If w is nil, the spinner is a no-op.
func New(w io.Writer) *Spinner {
	return &Spinner{w: w, widthFn: func() int { return writerTerminalWidth(w) }}
}

// Nop returns a no-op Spinner that does nothing.
// Use this when output is JSON or non-interactive (mirrors AgentCore's
// "onProgress = undefined" pattern).
func Nop() *Spinner {
	return &Spinner{w: nil}
}

// NewForCLI creates a Spinner appropriate for a CLI command context.
// It returns a real spinner only when all conditions are met:
//   - jsonOutput is false (text mode)
//   - nonInteractive is false
//   - w is not nil (stderr writer)
//   - isTTY is true (stderr is a terminal)
//
// When noColor is true, the spinner omits ANSI escape sequences (uses simple
// overwrite with spaces instead of \033[K). Otherwise returns Nop().
// This eliminates duplicate guard logic across commands.
func NewForCLI(w io.Writer, jsonOutput, nonInteractive, isTTY, noColor bool) *Spinner {
	if !jsonOutput && !nonInteractive && w != nil && isTTY {
		sp := New(w)
		sp.noColor = noColor
		return sp
	}
	return Nop()
}

// MaxMessageWidth returns the available message columns, or zero when the
// terminal width is unknown or the spinner is disabled.
func (s *Spinner) MaxMessageWidth() int {
	if s.w == nil {
		return 0
	}
	maxCols := frameWidth(s.widthFn())
	if maxCols == 0 {
		return 0
	}
	return max(1, maxCols-2) // Leave two columns for the frame glyph and space.
}

// Start begins the spinner animation with the given message.
// Can be called multiple times for multi-step flows (each call resets the
// spinner to the new step, matching AgentCore's startStep() pattern).
func (s *Spinner) Start(msg string) {
	s.StartAfter(0, msg)
}

// StartAfter starts the spinner after delay. Stopping a pending run before the
// first frame leaves the terminal line untouched.
func (s *Spinner) StartAfter(delay time.Duration, msg string) {
	if s.w == nil {
		return
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.stopInternal()
	s.Update(msg)
	s.started = true
	s.stop = make(chan struct{})
	s.stopped = make(chan struct{})
	go s.run(delay, s.stop, s.stopped)
}

// Update changes the message of a running or pending spinner in place.
func (s *Spinner) Update(msg string) {
	if s.w == nil {
		return
	}
	s.msgMu.Lock()
	s.msg = msg
	s.msgFn = nil
	s.msgMu.Unlock()
}

// UpdateFunc sets a message callback for each frame of a running or pending
// spinner. The callback runs on the rendering goroutine and should return
// promptly. Cleanup waits for any running callback to finish.
func (s *Spinner) UpdateFunc(fn func() string) {
	if s.w == nil {
		return
	}
	s.msgMu.Lock()
	s.msgFn = fn
	s.msgMu.Unlock()
}

// Stop stops the spinner and prints a final status line.
// status is typically "✓" (success) or "✗" (error).
// If no run was ever started, Stop is a no-op (prevents orphan status lines).
// This matches AgentCore's endStep(status) pattern.
func (s *Spinner) Stop(status string, msg string) {
	if s.w == nil {
		return
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if !s.started {
		return
	}
	s.stopInternal()
	// Print final status line.
	fmt.Fprintf(s.w, "%s %s\n", status, msg)
}

// Cleanup stops the spinner without printing a final status.
// Use in defer or signal handlers to prevent orphan spinner output.
// Matches AgentCore's cleanup() pattern.
func (s *Spinner) Cleanup() {
	if s.w == nil {
		return
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.stopInternal()
}

// stopInternal must be called with lifecycleMu held.
func (s *Spinner) stopInternal() {
	if s.stop == nil {
		return
	}
	close(s.stop)
	<-s.stopped
	s.stop = nil
	s.stopped = nil
}

func (s *Spinner) run(delay time.Duration, stopCh <-chan struct{}, stoppedCh chan<- struct{}) {
	defer close(stoppedCh)
	lastWidth := 0
	frame := 0
	render := func() {
		s.msgMu.Lock()
		msg, fn := s.msg, s.msgFn
		s.msgMu.Unlock()
		if fn != nil {
			msg = fn()
		}
		termWidth := s.widthFn()
		line, renderedWidth := fitFrame(frames[frame]+" "+msg, frameWidth(termWidth))
		s.clearLine(lastWidth, termWidth)
		fmt.Fprintf(s.w, "\r%s", line)
		lastWidth = renderedWidth
		frame = (frame + 1) % len(frames)
	}

	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-stopCh:
			timer.Stop()
			return
		case <-timer.C:
		}
		// The run may have been stopped before the goroutine got to render.
		select {
		case <-stopCh:
			return
		default:
			render()
		}
	}

	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			if lastWidth > 0 {
				s.clearLine(lastWidth, s.widthFn())
			}
			return
		case <-ticker.C:
			render()
		}
	}
}

// clearLine clears the previous frame with ANSI or with spaces in no-color mode.
func (s *Spinner) clearLine(lastWidth, termWidth int) {
	if !s.noColor {
		fmt.Fprintf(s.w, "\r\033[K")
	} else if lastWidth > 0 {
		clearCols := lastWidth
		if maxCols := frameWidth(termWidth); maxCols > 0 {
			clearCols = min(clearCols, maxCols)
		}
		fmt.Fprintf(s.w, "\r%*s\r", clearCols, "")
	}
}

func frameWidth(termWidth int) int {
	if termWidth <= 0 {
		return 0
	}
	return max(1, termWidth-1)
}

func writerTerminalWidth(w io.Writer) int {
	// Bound traversal so cycles cannot stall rendering or cleanup.
	for range 32 {
		if wrapper, ok := w.(interface{ Unwrap() io.Writer }); ok {
			w = wrapper.Unwrap()
			continue
		}
		if file, ok := w.(interface{ Fd() uintptr }); ok {
			if cols, _, err := term.GetSize(int(file.Fd())); err == nil {
				return cols
			}
		}
		break
	}
	return 0
}

// fitFrame returns the rendered text and its column width. A zero limit leaves
// the frame intact when the writer has no known terminal size.
func fitFrame(line string, maxCols int) (string, int) {
	suffix := ""
	if maxCols >= 4 {
		suffix = "..."
	}
	var columns, prefixEnd, prefixWidth int
	for i, r := range line {
		if columns <= maxCols-len(suffix) {
			prefixEnd, prefixWidth = i, columns
		}
		columns += runeColumns(r)
		if maxCols > 0 && columns > maxCols {
			return line[:prefixEnd] + suffix, prefixWidth + len(suffix)
		}
	}
	return line, columns
}

// DisplayWidth counts the columns occupied by text using the spinner's rules.
func DisplayWidth(text string) (columns int) {
	for _, r := range text {
		columns += runeColumns(r)
	}
	return columns
}

// TruncateToWidth fits text in maxCols columns, adding "..." when space allows.
// A nonpositive limit leaves the text intact.
func TruncateToWidth(text string, maxCols int) string {
	line, _ := fitFrame(text, maxCols)
	return line
}

func runeColumns(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianFullwidth, width.EastAsianWide:
		return 2
	default:
		return 1
	}
}
