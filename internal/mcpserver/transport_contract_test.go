package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process/processconnect"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/code"
	"google.golang.org/protobuf/encoding/protojson"
)

type recordingTransport struct {
	calls atomic.Int32
	last  atomic.Pointer[http.Request]
	fn    func(*http.Request) (*http.Response, error)
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.calls.Add(1)
	cp := req.Clone(req.Context())
	r.last.Store(cp)
	if r.fn != nil {
		return r.fn(req)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       http.NoBody,
		Request:    req,
	}, nil
}

func handlerTransport(h http.Handler) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Result(), nil
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type trackCloseReader struct {
	io.Reader
	closed atomic.Bool
}

func (t *trackCloseReader) Close() error {
	t.closed.Store(true)
	return nil
}

type byteGenerator struct{ left int }

func (g *byteGenerator) Read(p []byte) (int, error) {
	if g.left <= 0 {
		return 0, io.EOF
	}
	n := min(len(p), g.left)
	for i := range p[:n] {
		p[i] = 'x'
	}
	g.left -= n
	return n, nil
}

func sizedByteBody(n int) io.ReadCloser {
	return io.NopCloser(&byteGenerator{left: n})
}

// exactWriteInfoArrayBody returns a WriteInfo JSON array whose HTTP body length is total bytes.
func exactWriteInfoArrayBody(total int) []byte {
	const open, close = `[{"name":"`, `","path":"/tmp/big"}]`
	inner := total - len(open) - len(close)
	if inner < 0 {
		panic("exactWriteInfoArrayBody: total too small")
	}
	b := make([]byte, total)
	copy(b, open)
	for i := len(open); i < len(open)+inner; i++ {
		b[i] = 'a'
	}
	copy(b[total-len(close):], close)
	return b
}

type contractEnv struct {
	Clients *sandbox.Clients
	Ctx     context.Context
	Cancel  context.CancelCauseFunc
	Source  *sandbox.MemoryTokens
	Key     sandbox.TokenKey
	Base    *recordingTransport
}

func installContractEnv(t *testing.T, inner http.RoundTripper) *contractEnv {
	t.Helper()
	original := http.DefaultTransport
	rec := &recordingTransport{}
	if inner == nil {
		inner = roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
		})
	}
	rec.fn = func(req *http.Request) (*http.Response, error) { return inner.RoundTrip(req) }
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = rec
	installDataTransport()

	clients, err := sandbox.New("ins-contract", "example.test", "tok-contract")
	if err != nil {
		t.Fatal(err)
	}
	source := sandbox.NewMemoryTokens(t.Context())
	key := sandbox.TokenKey{Instance: "ins-contract"}
	ctx, cancel := context.WithCancelCause(t.Context())
	ctx = context.WithValue(ctx, callKey{}, transfer{key: key, source: source, cancel: cancel})
	if _, err := source.Token(t.Context(), key, func(context.Context) (string, error) {
		return "tok-contract", nil
	}); err != nil {
		t.Fatal(err)
	}
	return &contractEnv{Clients: clients, Ctx: ctx, Cancel: cancel, Source: source, Key: key, Base: rec}
}

func connectEnvelope(flags uint8, payload []byte) []byte {
	frame := make([]byte, connectEnvelopePrefix+len(payload))
	frame[0] = flags
	binary.BigEndian.PutUint32(frame[1:connectEnvelopePrefix], uint32(len(payload)))
	copy(frame[connectEnvelopePrefix:], payload)
	return frame
}

const connectEnvelopePrefix = 5

func connectEventFrame(t *testing.T, event *process.ProcessEvent) []byte {
	t.Helper()
	payload, err := protojson.Marshal(&process.StartResponse{Event: event})
	if err != nil {
		t.Fatal(err)
	}
	return connectEnvelope(0, payload)
}

func connectDataFrameWire(stdoutLen int) int {
	return connectEnvelopePrefix + 32 + base64.StdEncoding.EncodedLen(stdoutLen)
}

func connectDataFrame(t *testing.T, stdoutLen int) []byte {
	t.Helper()
	stdout := make([]byte, stdoutLen)
	return connectEventFrame(t, &process.ProcessEvent{Event: &process.ProcessEvent_Data{Data: &process.ProcessEvent_DataEvent{
		Output: &process.ProcessEvent_DataEvent_Stdout{Stdout: stdout},
	}}})
}

func connectStartStreamFrames(t *testing.T) (start, endMessage, endStream []byte) {
	t.Helper()
	start = connectEventFrame(t, &process.ProcessEvent{Event: &process.ProcessEvent_Start{Start: &process.ProcessEvent_StartEvent{Pid: 1}}})
	endMessage = connectEventFrame(t, &process.ProcessEvent{Event: &process.ProcessEvent_End{End: &process.ProcessEvent_EndEvent{ExitCode: 0}}})
	endStream = connectEnvelope(0x02, []byte("{}"))
	return start, endMessage, endStream
}

func stdoutLenForDataWire(t *testing.T, wire int) int {
	t.Helper()
	if wire < connectEnvelopePrefix+32 {
		t.Fatalf("data wire %d too small", wire)
	}
	want := wire - (connectEnvelopePrefix + 32)
	if want%4 != 0 {
		t.Fatalf("data wire %d not reachable with protojson stdout", wire)
	}
	lo, hi := 0, (want/4)*3+3
	for lo < hi {
		mid := (lo + hi) / 2
		if connectDataFrameWire(mid) < wire {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if connectDataFrameWire(lo) != wire {
		t.Fatalf("no stdout length for data wire %d", wire)
	}
	return lo
}

// solveDataWireTarget returns stdout lengths whose Connect data frames sum to target.
func solveDataWireTarget(t *testing.T, target int) []int {
	t.Helper()
	if target == 0 {
		return nil
	}
	for nSmall := 0; nSmall < 4; nSmall++ {
		rem := target
		var small []int
		for range nSmall {
			rem -= connectDataFrameWire(0)
			small = append(small, 0)
		}
		if rem == 0 {
			return small
		}
		if rem < connectDataFrameWire(0) || rem%4 != 1 {
			continue
		}
		out := append(small, stdoutLenForDataWire(t, rem))
		sum := 0
		for _, n := range out {
			sum += connectDataFrameWire(n)
		}
		if sum != target {
			t.Fatalf("data wire solve mismatch got %d want %d", sum, target)
		}
		return out
	}
	t.Fatalf("cannot solve data wire target %d", target)
	return nil
}

// buildProcessStartConnectBody assembles Start, Data, and End frames so the
// first countedWire bytes end at the End event message. The Connect EOS trailer
// is appended after countedWire because clients return once they decode End.
func buildProcessStartConnectBody(t *testing.T, countedWire int) []byte {
	t.Helper()
	start, endMessage, endStream := connectStartStreamFrames(t)
	dataTarget := countedWire - len(start) - len(endMessage)
	if dataTarget < 0 {
		t.Fatalf("countedWire=%d too small for start/end frames", countedWire)
	}
	var body []byte
	body = append(body, start...)
	for _, stdoutLen := range solveDataWireTarget(t, dataTarget) {
		body = append(body, connectDataFrame(t, stdoutLen)...)
	}
	body = append(body, endMessage...)
	if len(body) != countedWire {
		t.Fatalf("counted connect body len=%d want %d", len(body), countedWire)
	}
	body = append(body, endStream...)
	return body
}

func processStartConnectBodyHandler(body []byte) http.Handler {
	path, handler := processconnect.NewProcessHandler(processconnect.UnimplementedProcessHandler{})
	mux := http.NewServeMux()
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/Start") {
			w.Header().Set("Content-Type", "application/connect+json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	return mux
}

func TestDataTransportSDKContract(t *testing.T) {
	t.Run("redirect", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			call func(*contractEnv) error
		}{
			{"Files.Read", func(e *contractEnv) error {
				_, err := e.Clients.Files.Read(e.Ctx, "/etc/hosts", nil)
				return err
			}},
			{"Files.Write", func(e *contractEnv) error {
				_, err := e.Clients.Files.Write(e.Ctx, "/tmp/out", strings.NewReader("x"), nil)
				return err
			}},
			{"Commands.Run", func(e *contractEnv) error {
				_, err := e.Clients.Commands.Run(e.Ctx, "true", nil, nil)
				return err
			}},
			{"Code.RunCode", func(e *contractEnv) error {
				_, err := e.Clients.Code.RunCode(e.Ctx, "print(1)", nil, nil)
				return err
			}},
			{"RunSh", func(e *contractEnv) error {
				_, err := e.Clients.RunSh(e.Ctx, "true", nil, nil)
				return err
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := installContractEnv(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": {"/never-followed"}},
						Body:       http.NoBody,
						Request:    req,
					}, nil
				}))
				err := tc.call(env)
				if err == nil || !strings.Contains(err.Error(), "sandbox redirects are disabled") {
					t.Fatalf("err=%v", err)
				}
				if env.Base.calls.Load() != 1 {
					t.Fatalf("base round-trips=%d, want 1", env.Base.calls.Load())
				}
			})
		}
	})

	t.Run("unauthorized_invalidates_token", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			call func(*contractEnv) error
		}{
			{"Files.Read", func(e *contractEnv) error {
				_, err := e.Clients.Files.Read(e.Ctx, "/etc/hosts", nil)
				return err
			}},
			{"Files.Write", func(e *contractEnv) error {
				_, err := e.Clients.Files.Write(e.Ctx, "/tmp/out", strings.NewReader("x"), nil)
				return err
			}},
			{"Commands.Run", func(e *contractEnv) error {
				_, err := e.Clients.Commands.Run(e.Ctx, "true", nil, nil)
				return err
			}},
			{"Code.RunCode", func(e *contractEnv) error {
				_, err := e.Clients.Code.RunCode(e.Ctx, "print(1)", nil, nil)
				return err
			}},
			{"RunSh", func(e *contractEnv) error {
				_, err := e.Clients.RunSh(e.Ctx, "true", nil, nil)
				return err
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := installContractEnv(t, handlerTransport(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = io.WriteString(w, "token expired")
				})))
				if err := tc.call(env); err == nil {
					t.Fatal("expected unauthorized failure")
				}
				var minted atomic.Int32
				tok, err := env.Source.Token(t.Context(), env.Key, func(context.Context) (string, error) {
					minted.Add(1)
					return "fresh-token", nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if minted.Load() != 1 || tok != "fresh-token" {
					t.Fatalf("minted=%d token=%q", minted.Load(), tok)
				}
			})
		}
	})

	t.Run("connect_compression", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			call func(*contractEnv) error
		}{
			{"Commands.Run", func(e *contractEnv) error {
				_, err := e.Clients.Commands.Run(e.Ctx, "true", nil, nil)
				return err
			}},
			{"RunSh", func(e *contractEnv) error {
				_, err := e.Clients.RunSh(e.Ctx, "true", nil, nil)
				return err
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := installContractEnv(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Header.Get("Connect-Accept-Encoding") != "" {
						t.Fatalf("Connect-Accept-Encoding must be stripped before base transport: %q", req.Header.Get("Connect-Accept-Encoding"))
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header: http.Header{
							"Content-Type":             {"application/connect+json"},
							"Connect-Content-Encoding": {"gzip"},
						},
						Body:    io.NopCloser(strings.NewReader("{}")),
						Request: req,
					}, nil
				}))
				err := tc.call(env)
				if err == nil || !strings.Contains(err.Error(), "unexpected compressed sandbox response") {
					t.Fatalf("err=%v", err)
				}
				if env.Base.calls.Load() < 1 {
					t.Fatal("request did not traverse installed transport")
				}
			})
		}
	})

	t.Run("output_budget", func(t *testing.T) {
		const documentedOutputLimit = 4 << 20
		if outputLimit != documentedOutputLimit {
			t.Fatalf("outputLimit=%d, want documented %d", outputLimit, documentedOutputLimit)
		}

		assertOverBudget := func(t *testing.T, env *contractEnv, err error) {
			t.Helper()
			if err == nil {
				t.Fatal("expected budget failure")
			}
			if !errors.Is(context.Cause(env.Ctx), errBudget) {
				t.Fatalf("cause=%v err=%v", context.Cause(env.Ctx), err)
			}
			if env.Base.calls.Load() < 1 {
				t.Fatal("request did not traverse installed transport")
			}
		}
		assertWithinBudget := func(t *testing.T, env *contractEnv, err error) {
			t.Helper()
			if err != nil {
				t.Fatalf("expected success within budget, err=%v", err)
			}
			if cause := context.Cause(env.Ctx); cause != nil {
				t.Fatalf("context cause=%v, want nil", cause)
			}
			if env.Base.calls.Load() < 1 {
				t.Fatal("request did not traverse installed transport")
			}
		}

		for _, tc := range []struct {
			name  string
			setup func() http.RoundTripper
			call  func(*contractEnv) error
		}{
			{
				name: "Files.Write",
				setup: func() http.RoundTripper {
					return handlerTransport(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(http.StatusOK)
						// Keep JSON decoding reading until the byte budget trips; raw 'x' fails decode immediately.
						_, _ = w.Write([]byte(`["`))
						// HTTP body must be documentedOutputLimit+1 bytes; prefix is 2 bytes.
						_, _ = io.Copy(w, &byteGenerator{left: documentedOutputLimit - 1})
					}))
				},
				call: func(e *contractEnv) error {
					_, err := e.Clients.Files.Write(e.Ctx, "/tmp/big", strings.NewReader("x"), nil)
					return err
				},
			},
			{
				name: "Code.RunCode",
				setup: func() http.RoundTripper {
					return handlerTransport(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						_, _ = io.Copy(w, sizedByteBody(documentedOutputLimit+1))
					}))
				},
				call: func(e *contractEnv) error {
					_, err := e.Clients.Code.RunCode(e.Ctx, "print(1)", &code.RunCodeConfig{MaxBufferSize: 8 << 20}, nil)
					return err
				},
			},
			{
				name: "Commands.Run",
				setup: func() http.RoundTripper {
					return handlerTransport(processStartConnectBodyHandler(buildProcessStartConnectBody(t, documentedOutputLimit+1)))
				},
				call: func(e *contractEnv) error {
					_, err := e.Clients.Commands.Run(e.Ctx, "true", nil, nil)
					return err
				},
			},
			{
				name: "RunSh",
				setup: func() http.RoundTripper {
					return handlerTransport(processStartConnectBodyHandler(buildProcessStartConnectBody(t, documentedOutputLimit+1)))
				},
				call: func(e *contractEnv) error {
					_, err := e.Clients.RunSh(e.Ctx, "true", nil, nil)
					return err
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := installContractEnv(t, tc.setup())
				assertOverBudget(t, env, tc.call(env))
			})
		}

		for _, tc := range []struct {
			name  string
			setup func() http.RoundTripper
			call  func(*contractEnv) error
		}{
			{
				name: "Files.Write",
				setup: func() http.RoundTripper {
					return handlerTransport(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(http.StatusOK)
						body := exactWriteInfoArrayBody(documentedOutputLimit)
						if len(body) != documentedOutputLimit {
							t.Fatalf("body len=%d, want %d", len(body), documentedOutputLimit)
						}
						_, _ = w.Write(body)
					}))
				},
				call: func(e *contractEnv) error {
					_, err := e.Clients.Files.Write(e.Ctx, "/tmp/big", strings.NewReader("x"), nil)
					return err
				},
			},
			{
				name: "Code.RunCode",
				setup: func() http.RoundTripper {
					return handlerTransport(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						// Single scanner line fills the byte budget without tripping MaxBufferSize.
						_, _ = io.Copy(w, sizedByteBody(documentedOutputLimit))
					}))
				},
				call: func(e *contractEnv) error {
					_, err := e.Clients.Code.RunCode(e.Ctx, "print(1)", &code.RunCodeConfig{MaxBufferSize: 8 << 20}, nil)
					return err
				},
			},
			{
				name: "Commands.Run",
				setup: func() http.RoundTripper {
					return handlerTransport(processStartConnectBodyHandler(buildProcessStartConnectBody(t, documentedOutputLimit)))
				},
				call: func(e *contractEnv) error {
					_, err := e.Clients.Commands.Run(e.Ctx, "true", nil, nil)
					return err
				},
			},
			{
				name: "RunSh",
				setup: func() http.RoundTripper {
					return handlerTransport(processStartConnectBodyHandler(buildProcessStartConnectBody(t, documentedOutputLimit)))
				},
				call: func(e *contractEnv) error {
					_, err := e.Clients.RunSh(e.Ctx, "true", nil, nil)
					return err
				},
			},
		} {
			t.Run("within_budget/"+tc.name, func(t *testing.T) {
				env := installContractEnv(t, tc.setup())
				assertWithinBudget(t, env, tc.call(env))
			})
		}
	})

	t.Run("file_read_cancel_closes_body", func(t *testing.T) {
		body := &trackCloseReader{Reader: strings.NewReader("file-bytes")}
		env := installContractEnv(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Path != "/files" {
				t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       body,
				Request:    req,
			}, nil
		}))
		readCtx, stop := context.WithCancel(env.Ctx)
		defer stop()
		reader, err := env.Clients.Files.Read(readCtx, "/tmp/x", nil)
		if err != nil {
			t.Fatal(err)
		}
		if body.closed.Load() {
			t.Fatal("response body closed before cancel")
		}
		buf := make([]byte, 4)
		if _, err := io.ReadFull(reader, buf); err != nil {
			t.Fatalf("partial read: %v", err)
		}
		if string(buf) != "file" {
			t.Fatalf("partial read=%q, want %q", buf, "file")
		}
		if body.closed.Load() {
			t.Fatal("response body closed after partial read, before cancel")
		}
		stop()
		deadline := time.Now().Add(2 * time.Second)
		for !body.closed.Load() {
			if time.Now().After(deadline) {
				t.Fatal("response body not closed after context cancel")
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
}
