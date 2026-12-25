package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
)

const outputLimit = 4 << 20

var errBudget = errors.New("execution response exceeds budget")

type callKey struct{}
type transfer struct {
	key    sandbox.TokenKey
	source sandbox.TokenSource
	cancel context.CancelCauseFunc
}

var transportMu sync.Mutex

func installDataTransport() {
	transportMu.Lock()
	defer transportMu.Unlock()
	if _, ok := http.DefaultTransport.(*dataTransport); !ok {
		http.DefaultTransport = &dataTransport{base: http.DefaultTransport}
	}
}

// ags-go-sdk v0.0.10 constructs private http.Clients with nil Transport.
// Install once at dedicated stdio process startup, never per invocation.
// Only data-plane requests carrying the call context use this policy.
type dataTransport struct{ base http.RoundTripper }

func (t *dataTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	call, ok := req.Context().Value(callKey{}).(transfer)
	token := req.Header.Get("X-Access-Token")
	if !ok || token == "" {
		return t.base.RoundTrip(req)
	}
	if req.Response != nil {
		return nil, errors.New("sandbox redirects are disabled")
	}
	// Connect compression is distinct from HTTP compression. Do not accept
	// compressed frames which bypass the byte bound on the HTTP body.
	req = req.Clone(req.Context())
	req.Header.Del("Connect-Accept-Encoding")
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && call.source != nil {
		if req.URL.Path != "/files" || !missingDefaultUser(resp) {
			call.source.Invalidate(call.key, token)
		}
	}
	if resp.Header.Get("Connect-Content-Encoding") != "" && resp.Header.Get("Connect-Content-Encoding") != "identity" {
		_ = resp.Body.Close() // Preserve the protocol error even if closing fails.
		return nil, errors.New("unexpected compressed sandbox response")
	}
	if req.URL.Path == "/files" && req.Method == http.MethodGet && resp.StatusCode/100 == 2 {
		// The filesystem SDK only closes on EOF. A short copy cancels this
		// request's child context and releases the body as well.
		body := resp.Body
		context.AfterFunc(req.Context(), func() { _ = body.Close() })
	} else {
		resp.Body = &budgetBody{ReadCloser: resp.Body, left: outputLimit, cancel: call.cancel}
	}
	return resp, nil
}

// envd also returns 401 for a missing account. Replay the body so the file
// client can recognize that case and retry with the fallback user.
func missingDefaultUser(resp *http.Response) bool {
	const limit = 4 << 10
	peek, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(peek), resp.Body), resp.Body}
	return err == nil && len(peek) <= limit && sandbox.IsUnknownDefaultUserBody(peek)
}

type budgetBody struct {
	io.ReadCloser
	left   int
	cancel context.CancelCauseFunc
}

func (b *budgetBody) Read(p []byte) (int, error) {
	if b.left < 0 {
		return 0, errBudget
	}
	n, err := b.ReadCloser.Read(p[:min(len(p), b.left+1)])
	b.left -= n
	if b.left < 0 {
		b.cancel(errBudget)
		return 0, errBudget
	}
	return n, err
}
