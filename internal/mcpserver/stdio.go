package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func runStdio(ctx context.Context, server *mcp.Server) error {
	writes, stopWrites := context.WithCancel(ctx)
	defer stopWrites()
	var once sync.Once
	var timer *time.Timer
	onEnd := func() {
		once.Do(func() { timer = time.AfterFunc(250*time.Millisecond, stopWrites) })
	}
	defer func() {
		// Join an in-flight read callback or prevent a late one from starting.
		once.Do(func() {})
		if timer != nil {
			timer.Stop()
		}
	}()
	transport := &mcp.IOTransport{
		Reader: io.NopCloser(os.Stdin),
		Writer: shutdownWriter{writes, os.Stdout},
	}
	err := server.Run(ctx, &mcp.LoggingTransport{Transport: transport, Writer: readEndObserver{onEnd}})
	if ctx.Err() != nil || writes.Err() != nil && errors.Is(err, io.ErrClosedPipe) {
		return nil
	}
	return err
}

// The SDK may stop reading before stdin EOF and waits for writes before
// Close. Its LoggingTransport forwards the private session hooks and reports
// every terminal Read error (including EOF) immediately. Discard all records
// without logging any payload. The marker is specific to go-sdk v1.9.1.
type readEndObserver struct{ onEnd func() }

func (o readEndObserver) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("read error: ")) {
		o.onEnd()
	}
	return len(p), nil
}

// IOTransport serializes whole frames, including progress. Wait for each
// write before accepting another. Under sustained stdout backpressure,
// shutdown can truncate the final frame. The dedicated process exits to
// release the one blocked OS write, which owns its copy of the frame.
type shutdownWriter struct {
	ctx context.Context
	out io.Writer
}

func (w shutdownWriter) Write(p []byte) (int, error) {
	if w.ctx.Err() != nil {
		return 0, io.ErrClosedPipe
	}
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	frame := bytes.Clone(p)
	go func() { n, err := w.out.Write(frame); done <- result{n, err} }()
	select {
	case r := <-done:
		return r.n, r.err
	case <-w.ctx.Done():
		return 0, io.ErrClosedPipe
	}
}

func (shutdownWriter) Close() error { return nil } // stdout belongs to the process
