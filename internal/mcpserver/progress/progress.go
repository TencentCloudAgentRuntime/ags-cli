// Package progress coalesces request-local events into MCP notifications.
package progress

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

type Send func(context.Context, *mcp.ProgressNotificationParams) error

// Start never makes producers wait for the transport. Stop joins the only
// sender before the tool returns, so a response cannot overtake progress.
func Start(parent context.Context, token any, r redact.Redactor, send Send) (observe.Observer, func()) {
	if !validToken(token) {
		return nil, func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	wake := make(chan struct{}, 1)
	var mu sync.Mutex
	var latest observe.Event
	report := func(e observe.Event) {
		mu.Lock()
		latest = e
		select {
		case wake <- struct{}{}:
		default:
		}
		mu.Unlock()
	}
	go func() {
		defer close(done)
		var next time.Time
		for count := 1; ; count++ {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
			if delay := time.Until(next); delay > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
			mu.Lock()
			select {
			case <-wake:
			default:
			}
			e := latest
			mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			msg := string(e.Phase)
			if e.Count > 0 {
				msg = fmt.Sprintf("%s (%d)", msg, e.Count)
			}
			if err := send(ctx, &mcp.ProgressNotificationParams{ProgressToken: token, Progress: float64(count), Message: r.RedactString(msg)}); err != nil {
				return
			}
			next = time.Now().Add(time.Second / 4)
		}
	}()
	return report, func() { cancel(); <-done }
}

func validToken(token any) bool {
	switch v := token.(type) {
	case string:
		return len(v) <= 4096
	case int, int32, int64, uint, uint32, uint64:
		return true
	case float64:
		return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Trunc(v) == v
	default:
		return false
	}
}
