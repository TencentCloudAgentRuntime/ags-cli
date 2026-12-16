// Package proxy provides an HTTP/WebSocket reverse proxy for sandbox port forwarding.
//
// It bridges local HTTP/WebSocket connections to a remote sandbox service through
// the AGS TLS-encrypted gateway. The proxy automatically injects access tokens
// into all requests, supporting both HTTP and WebSocket protocols seamlessly.
package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/gorilla/websocket"
)

// Options defines configuration for the port-forward proxy.
type Options struct {
	InstanceID string // e.g. "sandbox-xxx"
	Domain     string // e.g. "ap-guangzhou.tencentags.com" (region-qualified)
	RemotePort int    // Port on the remote sandbox to proxy to
	// Token is the access token for the sandbox. Its lifetime is bound to the
	// sandbox instance lifecycle — it stays valid as long as the instance is
	// running, so no refresh or 401-retry logic is required.
	Token string
	// TokenProvider supplies a token for each incoming HTTP request or WebSocket
	// connection. It enables lazy, refreshable Deployment credentials. When it
	// is nil, Token retains the existing static instance-proxy behavior.
	TokenProvider func(context.Context) (string, error)
	// RewriteOrigin normalizes each non-empty Origin to the upstream authority.
	// Deployment proxy enables it because that proxy is intended for local
	// debugging; instance proxy leaves it disabled for compatibility.
	RewriteOrigin bool
	// PreserveHeaders enables Deployment WebSocket forwarding of application
	// headers. When false, the legacy instance proxy forwards only Origin and
	// Sec-WebSocket-Protocol in addition to its gateway token.
	PreserveHeaders bool
	// Affinity enables process-local Deployment session affinity. The proxy
	// replaces any client-supplied affinity header with the currently tracked
	// ID, then learns authoritative IDs from upstream responses.
	Affinity      *AffinityOptions
	ListenAddress string      // e.g. "127.0.0.1:3000"
	Logger        *log.Logger // Optional logger; defaults to log.Default()
	Insecure      bool        // Skip TLS verification
	Verbose       bool        // Enable verbose request logging
	// DialContext overrides upstream TCP dialing. Production leaves it nil;
	// integration tests use it to route synthetic authorities to a local TLS server.
	DialContext func(context.Context, string, string) (net.Conn, error)
}

// AffinityOptions configures process-local Deployment session affinity.
type AffinityOptions struct {
	HeaderName string
	InitialID  string
	// OnIDChange is called after the proxy learns a new non-empty ID from an
	// upstream response. It is not called for InitialID.
	OnIDChange func(string)
}

// Proxy manages an active HTTP/WebSocket reverse proxy that forwards local
// requests to a remote sandbox service through SandPortal.
type Proxy struct {
	options    Options
	listener   net.Listener
	server     *http.Server
	ctx        context.Context
	cancel     context.CancelFunc
	logger     *log.Logger
	targetHost string // e.g. "3000-sandbox-xxx.ap-guangzhou.tencentags.com"
	affinity   *affinityState
}

// New creates and initializes a new port-forward proxy but does not start it.
func New(opts Options) (*Proxy, error) {
	if opts.InstanceID == "" || opts.Domain == "" {
		return nil, fmt.Errorf("instanceID and domain are required")
	}
	if opts.Token == "" && opts.TokenProvider == nil {
		return nil, fmt.Errorf("token or tokenProvider is required")
	}
	if opts.RemotePort <= 0 || opts.RemotePort > 65535 {
		return nil, fmt.Errorf("remotePort must be between 1 and 65535")
	}
	if opts.ListenAddress == "" {
		opts.ListenAddress = "127.0.0.1:0"
	}
	var affinity *affinityState
	if opts.Affinity != nil {
		if opts.Affinity.HeaderName == "" {
			return nil, fmt.Errorf("affinity headerName is required")
		}
		affinity = newAffinityState(opts.Affinity.HeaderName, opts.Affinity.InitialID, opts.Affinity.OnIDChange)
	}

	logger := opts.Logger
	if logger == nil {
		logger = log.Default()
	}

	targetHost := fmt.Sprintf("%d-%s.%s", opts.RemotePort, opts.InstanceID, opts.Domain)

	ctx, cancel := context.WithCancel(context.Background())

	return &Proxy{
		options:    opts,
		ctx:        ctx,
		cancel:     cancel,
		logger:     logger,
		targetHost: targetHost,
		affinity:   affinity,
	}, nil
}

// Start binds to the local address and begins serving proxy requests.
// It returns the actual listen address (useful when port 0 is specified).
func (p *Proxy) Start() (string, error) {
	listener, err := net.Listen("tcp", p.options.ListenAddress)
	if err != nil {
		return "", fmt.Errorf("failed to bind local address: %w", err)
	}
	p.listener = listener

	// Build the HTTP reverse proxy
	targetURL := &url.URL{
		Scheme: "https",
		Host:   p.targetHost,
	}
	upstreamOrigin := targetURL.String()

	reverseProxy := httputil.NewSingleHostReverseProxy(targetURL)

	// Customize the transport for TLS
	reverseProxy.Transport = &http.Transport{
		DialContext: p.options.DialContext,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: p.options.Insecure, //nolint:gosec
		},
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}

	// Customize the Director to inject token and fix Host header
	originalDirector := reverseProxy.Director
	reverseProxy.Director = func(req *http.Request) {
		originalDirector(req)
		// Set the correct Host header (changeOrigin equivalent)
		req.Host = p.targetHost
		// Inject access token. The sandbox gateway authenticates via X-Access-Token only.
		token, _ := req.Context().Value(requestTokenKey{}).(string)
		req.Header.Set("X-Access-Token", token)
		p.applyAffinityHeader(req.Header, requestAffinityID(req.Context()))
		p.normalizeOrigin(req.Header)
		if p.options.Verbose {
			p.logger.Printf("[HTTP] %s %s", req.Method, req.URL.Path)
		}
	}
	reverseProxy.ModifyResponse = func(response *http.Response) error {
		p.captureAffinityResponse(response.Request.Context(), response.Header)
		if response.StatusCode >= 500 || (response.StatusCode >= 400 && p.options.Verbose) {
			level := "HTTP"
			if response.StatusCode >= 500 {
				level = "ERROR"
			}
			p.logger.Printf("[%s] Proxy upstream response: %v", level, output.HTTPContext(context.Background(), "http_response", p.diagnosticEndpoint(upstreamOrigin, response.Request.URL), 0, response))
		}
		return nil
	}

	// Error handler: log the full error internally, but only expose details
	// to the client when verbose mode is enabled to avoid leaking internal
	// host names or network topology to network-accessible clients.
	reverseProxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		p.logger.Printf("[ERROR] Proxy error: %v: %v", output.HTTPContext(context.Background(), "http_request", p.diagnosticEndpoint(upstreamOrigin, r.URL), 0, nil), err)
		w.WriteHeader(http.StatusBadGateway)
		if p.options.Verbose {
			fmt.Fprintf(w, "Bad Gateway: %v", err)
		} else {
			fmt.Fprint(w, "Bad Gateway")
		}
	}

	// Create a WebSocket upgrader (we use gorilla/websocket to handle WS proxying).
	// Use explicit buffer sizes so large WebSocket frames (e.g. binary payloads)
	// are handled efficiently without fragmentation.
	wsUpgrader := &websocket.Upgrader{
		ReadBufferSize:  65536,
		WriteBufferSize: 65536,
		CheckOrigin: func(r *http.Request) bool {
			return true // Allow all origins for local proxy
		},
	}

	// Build the HTTP handler that routes between HTTP proxy and WebSocket proxy
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestContext := r.Context()
		if p.affinity != nil {
			affinityRequest, err := p.affinity.acquire(requestContext)
			if err != nil {
				return
			}
			defer affinityRequest.complete("")
			requestContext = context.WithValue(requestContext, requestAffinityRequestKey{}, affinityRequest)
		}
		r = r.WithContext(requestContext)
		token, ok := p.acquireRequestToken(w, r)
		if !ok {
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), requestTokenKey{}, token))
		if isWebSocketRequest(r) {
			p.handleWebSocket(w, r, wsUpgrader)
			return
		}
		reverseProxy.ServeHTTP(w, r)
	})

	p.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout is intentionally omitted for the HTTP server: setting it
		// would also cap WebSocket connections (which are long-lived upgrades).
		// ReadHeaderTimeout alone is sufficient to mitigate Slowloris on the
		// handshake phase. For the HTTP-only path, the upstream
		// ResponseHeaderTimeout on the transport provides an additional bound.
		BaseContext: func(_ net.Listener) context.Context {
			return p.ctx
		},
	}

	p.logger.Printf("Proxy listening on %s (forwarding to https://%s)", listener.Addr().String(), p.targetHost)

	go func() {
		if err := p.server.Serve(listener); err != nil && err != http.ErrServerClosed {
			p.logger.Printf("[ERROR] Server error: %v", err)
		}
	}()

	return listener.Addr().String(), nil
}

// LocalAddr returns the listener's local address, or empty string if not started.
func (p *Proxy) LocalAddr() string {
	if p.listener == nil {
		return ""
	}
	return p.listener.Addr().String()
}

// Stop gracefully shuts down the proxy server.
func (p *Proxy) Stop() {
	p.cancel()
	if p.server != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		_ = p.server.Shutdown(shutdownCtx)
		p.logger.Println("Proxy stopped.")
	}
}

// handleWebSocket bridges a WebSocket connection from the local client to the remote sandbox.
func (p *Proxy) handleWebSocket(w http.ResponseWriter, r *http.Request, upgrader *websocket.Upgrader) {
	// Build upstream WebSocket URL
	upstreamOrigin := "wss://" + p.targetHost
	upstreamURL := upstreamOrigin + r.URL.RequestURI()

	// Preserve application headers while replacing the gateway credential and
	// removing client-side WebSocket handshake headers that gorilla generates.
	token, _ := r.Context().Value(requestTokenKey{}).(string)
	upstreamHeaders := p.webSocketUpstreamHeaders(r, token)
	p.applyAffinityHeader(upstreamHeaders, requestAffinityID(r.Context()))
	upstreamHeaders.Set("Host", p.targetHost)

	// Connect to upstream WebSocket
	dialer := &websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
		ReadBufferSize:   65536,
		WriteBufferSize:  65536,
		NetDialContext:   p.options.DialContext,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: p.options.Insecure, //nolint:gosec
		},
	}

	details := output.HTTPContext(p.ctx, "ws_handshake", p.diagnosticEndpoint(upstreamOrigin, r.URL), dialer.HandshakeTimeout, nil)
	upstreamConn, upstreamResp, err := dialer.DialContext(p.ctx, upstreamURL, upstreamHeaders)
	// Close the HTTP response body if present (dial failure with a non-101 HTTP response).
	if upstreamResp != nil && upstreamResp.Body != nil {
		defer func() { _ = upstreamResp.Body.Close() }()
	}
	if err != nil {
		if upstreamResp != nil {
			details["HTTPStatus"] = upstreamResp.StatusCode
			if id := output.ResponseRequestID(upstreamResp.Header); id != "" {
				details["RequestId"] = id
			}
		}
		p.logger.Printf("[ERROR] WebSocket upstream dial failed: %v: %v", details, err)
		// Only expose error details in verbose mode to avoid leaking internal
		// host names or network topology to network-accessible clients.
		errMsg := "Bad Gateway"
		if p.options.Verbose {
			errMsg = fmt.Sprintf("WebSocket upstream connection failed: %v", err)
		}
		http.Error(w, errMsg, http.StatusBadGateway)
		return
	}
	defer func() { _ = upstreamConn.Close() }()
	var affinityHeaders http.Header
	if upstreamResp != nil {
		affinityHeaders = upstreamResp.Header
	}
	p.captureAffinityResponse(r.Context(), affinityHeaders)

	// Pass negotiated subprotocol back to client
	responseHeader := http.Header{}
	if upstreamResp != nil {
		if proto := upstreamResp.Header.Get("Sec-WebSocket-Protocol"); proto != "" {
			responseHeader.Set("Sec-WebSocket-Protocol", proto)
		}
		if p.affinity != nil {
			if id := upstreamResp.Header.Get(p.affinity.headerName); id != "" {
				responseHeader.Set(p.affinity.headerName, id)
			}
		}
	}

	// Upgrade client connection to WebSocket
	clientConn, err := upgrader.Upgrade(w, r, responseHeader)
	if err != nil {
		p.logger.Printf("[ERROR] WebSocket client upgrade failed: %v", err)
		return
	}
	defer func() { _ = clientConn.Close() }()

	if p.options.Verbose {
		p.logger.Printf("[WS] WebSocket connection established: %s", r.URL.Path)
	}

	// Bridge the two WebSocket connections bidirectionally.
	// When the proxy is stopped (p.ctx cancelled), force-unblock any pending
	// ReadMessage calls by setting an immediate read deadline on both sides.
	var wg sync.WaitGroup
	wg.Add(2)

	stopCh := make(chan struct{})
	go func() {
		select {
		case <-p.ctx.Done():
			// Proxy is shutting down: unblock bridgeWebSocket goroutines immediately.
			_ = clientConn.SetReadDeadline(time.Now())
			_ = upstreamConn.SetReadDeadline(time.Now())
		case <-stopCh:
		}
	}()

	// Client -> Upstream
	go func() {
		defer wg.Done()
		p.bridgeWebSocket(clientConn, upstreamConn, "client->upstream")
		_ = upstreamConn.Close() // signal the peer goroutine to exit
	}()

	// Upstream -> Client
	go func() {
		defer wg.Done()
		p.bridgeWebSocket(upstreamConn, clientConn, "upstream->client")
		_ = clientConn.Close() // signal the peer goroutine to exit
	}()

	wg.Wait()
	close(stopCh) // both bridges finished; stop the deadline-setter goroutine
	if p.options.Verbose {
		p.logger.Printf("[WS] WebSocket connection closed: %s", r.URL.Path)
	}
}

// Application paths may carry credentials, so only explicitly requested verbose
// diagnostics include them. Queries are never logged.
func (p *Proxy) diagnosticEndpoint(origin string, requestURL *url.URL) string {
	if p.options.Verbose {
		return origin + requestURL.EscapedPath()
	}
	return origin
}

type requestTokenKey struct{}

type requestAffinityRequestKey struct{}

func requestAffinityID(ctx context.Context) string {
	request, _ := ctx.Value(requestAffinityRequestKey{}).(*affinityRequest)
	if request == nil {
		return ""
	}
	return request.sentID
}

type affinityState struct {
	idMu          sync.RWMutex
	headerName    string
	id            string
	discoveryGate chan struct{}
	onChange      func(string)
}

func newAffinityState(headerName, initialID string, onChange func(string)) *affinityState {
	return &affinityState{
		headerName:    headerName,
		id:            initialID,
		discoveryGate: make(chan struct{}, 1),
		onChange:      onChange,
	}
}

func (s *affinityState) currentID() string {
	s.idMu.RLock()
	defer s.idMu.RUnlock()
	return s.id
}

// acquire admits requests with a known affinity ID immediately. While the ID
// is unknown, a separate discovery gate admits exactly one unbound request.
// The ID is checked again after acquiring the gate because another request may
// have populated it while this request was waiting.
func (s *affinityState) acquire(ctx context.Context) (*affinityRequest, error) {
	if id := s.currentID(); id != "" {
		return &affinityRequest{state: s, sentID: id}, nil
	}

	select {
	case s.discoveryGate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if id := s.currentID(); id != "" {
		<-s.discoveryGate
		return &affinityRequest{state: s, sentID: id}, nil
	}
	return &affinityRequest{state: s, discovery: true}, nil
}

type affinityRequest struct {
	state     *affinityState
	sentID    string
	discovery bool
	once      sync.Once
}

func (r *affinityRequest) complete(responseID string) {
	if r == nil {
		return
	}
	r.once.Do(func() {
		if r.discovery {
			r.state.completeDiscovery(responseID)
			return
		}
		r.state.observe(r.sentID, responseID)
	})
}

func (s *affinityState) completeDiscovery(responseID string) {
	s.idMu.Lock()
	changed := responseID != "" && s.id == ""
	if changed {
		s.id = responseID
	}
	onChange := s.onChange
	s.idMu.Unlock()
	<-s.discoveryGate

	if changed && onChange != nil {
		onChange(responseID)
	}
}

// observe accepts a response only when it corresponds to the currently tracked
// request ID. For concurrent bound requests, the first response to rotate the
// ID wins; late responses carrying the previous ID cannot replace it.
func (s *affinityState) observe(sentID, responseID string) {
	if responseID == "" {
		return
	}
	s.idMu.Lock()
	if (sentID == "" && s.id != "") || (sentID != "" && s.id != sentID) || s.id == responseID {
		s.idMu.Unlock()
		return
	}
	s.id = responseID
	onChange := s.onChange
	s.idMu.Unlock()
	if onChange != nil {
		onChange(responseID)
	}
}

func (p *Proxy) applyAffinityHeader(headers http.Header, id string) {
	if p.affinity == nil {
		return
	}
	headers.Del(p.affinity.headerName)
	if id != "" {
		headers.Set(p.affinity.headerName, id)
	}
}

func (p *Proxy) captureAffinityResponse(ctx context.Context, headers http.Header) {
	request, _ := ctx.Value(requestAffinityRequestKey{}).(*affinityRequest)
	if request == nil || headers == nil {
		return
	}
	responseID := headers.Get(request.state.headerName)
	if responseID == "" {
		return
	}
	request.complete(responseID)
}

func (p *Proxy) tokenForRequest(ctx context.Context) (string, error) {
	if p.options.TokenProvider == nil {
		return p.options.Token, nil
	}
	token, err := p.options.TokenProvider(ctx)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", fmt.Errorf("token provider returned an empty token")
	}
	return token, nil
}

func (p *Proxy) acquireRequestToken(w http.ResponseWriter, r *http.Request) (string, bool) {
	token, err := p.tokenForRequest(r.Context())
	if err != nil {
		// Credential errors may contain sensitive response details. Keep both the
		// client response and logs deliberately generic, including in verbose mode.
		p.logger.Printf("[ERROR] Failed to acquire upstream access credential")
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return "", false
	}
	return token, true
}

func (p *Proxy) normalizeOrigin(headers http.Header) {
	if !p.options.RewriteOrigin || headers.Get("Origin") == "" {
		return
	}
	headers.Set("Origin", "https://"+p.targetHost)
}

func (p *Proxy) prepareUpstreamHeaders(r *http.Request, token string) http.Header {
	headers := r.Header.Clone()
	for _, name := range []string{
		"Connection",
		"Upgrade",
		"Proxy-Connection",
		"Keep-Alive",
		"Sec-WebSocket-Key",
		"Sec-WebSocket-Version",
		"Sec-WebSocket-Extensions",
	} {
		headers.Del(name)
	}
	headers.Set("X-Access-Token", token)
	p.normalizeOrigin(headers)
	return headers
}

func (p *Proxy) webSocketUpstreamHeaders(r *http.Request, token string) http.Header {
	if p.options.PreserveHeaders {
		return p.prepareUpstreamHeaders(r, token)
	}
	headers := http.Header{}
	headers.Set("X-Access-Token", token)
	if origin := r.Header.Get("Origin"); origin != "" {
		headers.Set("Origin", origin)
	}
	for _, protocol := range r.Header.Values("Sec-WebSocket-Protocol") {
		headers.Add("Sec-WebSocket-Protocol", protocol)
	}
	return headers
}

// bridgeWebSocket copies messages from src to dst WebSocket connection.
func (p *Proxy) bridgeWebSocket(src, dst *websocket.Conn, direction string) {
	for {
		msgType, msg, err := src.ReadMessage()
		if err != nil {
			// Normal close or error
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				p.logger.Printf("[WS] %s read error: %v", direction, err)
			}
			// Forward the original close code if available, otherwise use NormalClosure
			closeCode := websocket.CloseNormalClosure
			closeText := ""
			if closeErr, ok := err.(*websocket.CloseError); ok {
				closeCode = closeErr.Code
				closeText = closeErr.Text
			}
			closeMsg := websocket.FormatCloseMessage(closeCode, closeText)
			_ = dst.WriteControl(websocket.CloseMessage, closeMsg, time.Now().Add(3*time.Second))
			return
		}

		if err := dst.WriteMessage(msgType, msg); err != nil {
			p.logger.Printf("[WS] %s write error: %v", direction, err)
			return
		}
	}
}

// isWebSocketRequest checks if the HTTP request is a WebSocket upgrade request.
// Per RFC 6455, a valid WebSocket handshake must have both:
//   - Upgrade: websocket
//   - Connection: Upgrade
func isWebSocketRequest(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	for _, v := range r.Header["Connection"] {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "upgrade") {
				return true
			}
		}
	}
	return false
}

// Server is the lifecycle shared by local port-forwarding commands.
type Server interface {
	Start() (string, error)
	Stop()
}
