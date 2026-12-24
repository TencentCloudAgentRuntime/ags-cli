package progress

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

func TestProgress(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := redact.New(nil, "WaitPoll")
	sent := make(chan mcp.ProgressNotificationParams, 8)
	release := make(chan struct{})
	send := func(ctx context.Context, p *mcp.ProgressNotificationParams) error {
		sent <- *p
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}
	if o, stop := Start(ctx, nil, r, send); o != nil {
		t.Fatal("missing token")
	} else {
		stop()
	}
	o, stop := Start(ctx, 0, r, send)
	defer stop()
	read := func() mcp.ProgressNotificationParams {
		select {
		case p := <-sent:
			return p
		case <-time.After(2 * time.Second):
			t.Fatal("missing progress")
			return mcp.ProgressNotificationParams{}
		}
	}
	o(observe.Event{Phase: observe.Started})
	if p := read(); p.ProgressToken != 0 || p.Progress != 1 {
		t.Fatal(p)
	}
	done := make(chan struct{})
	go func() {
		for i := range 10000 {
			o(observe.Event{Phase: observe.ExecProgress, Count: int64(i)})
		}
		o(observe.Event{Phase: observe.WaitPoll, Count: 12})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("producer blocked on slow sender")
	}
	start := time.Now()
	close(release)
	if p := read(); time.Since(start) < 245*time.Millisecond || p.Progress != 2 || p.Message != "[REDACTED] (12)" {
		t.Fatal(p)
	}
	o(observe.Event{Phase: observe.Completed})
	cancel()
	stop()
	if len(sent) != 0 {
		t.Fatal("sent after cancel")
	}
}

func TestProgressTokens(t *testing.T) {
	sent := make(chan any, 1)
	send := func(_ context.Context, p *mcp.ProgressNotificationParams) error { sent <- p.ProgressToken; return nil }
	for _, token := range []any{nil, true, map[string]any{}, []any{}, 1.5, math.NaN(), math.Inf(1), math.Inf(-1), strings.Repeat("x", 4097), strings.Repeat("界", 1366)} {
		observer, stop := Start(t.Context(), token, redact.New(nil), send)
		stop()
		if observer != nil || len(sent) != 0 {
			t.Errorf("accepted %T", token)
		}
	}
	for _, token := range []any{"", strings.Repeat("x", 4096), int(1), int32(-2), int64(3), uint(4), uint32(5), uint64(6), float64(7)} {
		observer, stop := Start(t.Context(), token, redact.New(nil), send)
		if observer == nil {
			t.Fatalf("rejected %T", token)
		}
		observer(observe.Event{Phase: observe.Started})
		select {
		case got := <-sent:
			if got != token {
				t.Errorf("changed token %T", token)
			}
		case <-time.After(time.Second):
			t.Errorf("no progress for %T", token)
		}
		stop()
	}
}
