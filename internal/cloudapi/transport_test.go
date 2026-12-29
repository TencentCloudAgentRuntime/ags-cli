package cloudapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

func TestJSONTransportPreservesFieldsAndTemporaryCredentials(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-TC-Token") != "session-token" {
			t.Error("temporary credential omitted")
		}
		if r.Header.Get("X-TC-Action") != "StartSandboxInstance" || r.Header.Get("Authorization") == "" {
			t.Error("request was not signed for the action")
		}
		body, _ := io.ReadAll(r.Body)
		var got map[string]any
		if err := json.Unmarshal(body, &got); err != nil {
			t.Error(err)
		}
		if got["ClientToken"] != "once" || got["Preview"] == nil {
			t.Errorf("request fields lost: %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"Response":{"Preview":{"Value":"kept"},"RequestId":"test"}}`)
	}))
	defer server.Close()
	caller, err := NewWithToken("id", "key", "session-token", "region", strings.TrimPrefix(server.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	caller.client.WithHttpTransport(server.Client().Transport)
	got, err := caller.Call(t.Context(), "StartSandboxInstance", []byte(`{"ClientToken":"once","Preview":{"Nested":[1,"two"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"Value":"kept"`) || calls.Load() != 1 {
		t.Fatalf("response=%s calls=%d", got, calls.Load())
	}
}

func TestJSONTransportNeverResendsBusinessFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"InternalError","Message":"failed"},"RequestId":"test"}}`)
	}))
	defer server.Close()
	caller, err := New("id", "key", "region", strings.TrimPrefix(server.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	caller.client.WithHttpTransport(server.Client().Transport)
	if _, err := caller.Call(t.Context(), "CreateSandboxTool", []byte(`{}`)); err == nil {
		t.Fatal("business error hidden")
	}
	if calls.Load() != 1 {
		t.Fatalf("write sent %d times", calls.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := caller.Call(ctx, "CreateSandboxTool", []byte(`{}`)); err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation=%v", err)
	}
	if calls.Load() != 1 {
		t.Fatal("cancelled request reached server")
	}
}

type authFailureTransport struct{ cancel context.CancelFunc }

func (tr authFailureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
	const body = `{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"invalid signature"},"RequestId":"req-auth"}}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       &cancelOnClose{Reader: strings.NewReader(body), cancel: tr.cancel},
	}, nil
}

type cancelOnClose struct {
	io.Reader
	cancel context.CancelFunc
}

func (b *cancelOnClose) Close() error {
	b.cancel()
	return nil
}

func TestCallPreservesServiceErrorOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	caller, err := New("id", "key", "region", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	caller.client.WithHttpTransport(authFailureTransport{cancel})
	_, err = caller.Call(ctx, "DescribeSandboxInstance", []byte(`{}`))
	var sdkErr *sdkerrors.TencentCloudSDKError
	if ctx.Err() == nil || !errors.As(err, &sdkErr) || sdkErr.GetCode() != "AuthFailure.SignatureFailure" || sdkErr.GetRequestId() != "req-auth" {
		t.Fatalf("ctx=%v, Call error=%v", ctx.Err(), err)
	}
}

func TestNewWithTokenSharesPooledTransport(t *testing.T) {
	var newConns atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"Response":{"RequestId":"test"}}`)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	server.StartTLS()
	defer server.Close()

	t.Setenv("AGR_INSECURE_SKIP_VERIFY", "1")
	endpoint := strings.TrimPrefix(server.URL, "https://")

	first, err := NewWithToken("id", "key", "", "region", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewWithToken("id", "key", "", "region", endpoint)
	if err != nil {
		t.Fatal(err)
	}

	for i, caller := range []*Caller{first, second} {
		if _, err := caller.Call(t.Context(), "DescribeSandboxInstance", []byte(`{}`)); err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}
	if got := newConns.Load(); got != 1 {
		t.Fatalf("server saw %d new connections, want 1 (connection was not reused)", got)
	}
}

func TestNewWithTokenUsesCurrentDefaultTransport(t *testing.T) {
	t.Setenv("AGR_INSECURE_SKIP_VERIFY", "0")
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })

	for _, id := range []string{"one", "two"} {
		http.DefaultTransport = requestIDTransport(id)
		caller, err := NewWithToken("id", "key", "", "region", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		response, err := caller.Call(t.Context(), "DescribeSandboxInstance", []byte(`{}`))
		want := `{"Response":{"RequestId":"` + id + `"}}`
		if err != nil || string(response) != want {
			t.Fatalf("Call() = %s, %v; want %s", response, err, want)
		}
	}
}

type requestIDTransport string

func (id requestIDTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"Response":{"RequestId":"` + string(id) + `"}}`)),
	}, nil
}

func TestControlPlaneUserAgent(t *testing.T) {
	previous := cliVersion
	t.Cleanup(func() { SetVersion(previous) })
	SetVersion("v1.2.3")
	for _, tc := range []struct {
		channel apimeta.Channel
		want    string
	}{
		{apimeta.Stable, "agr-cli/v1.2.3"},
		{apimeta.Preview, "agr-cli/v1.2.3 (preview)"},
	} {
		t.Run(string(tc.channel), func(t *testing.T) {
			apimeta.UseChannel(t, tc.channel)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.UserAgent(); got != tc.want {
					t.Errorf("User-Agent = %q, want %q", got, tc.want)
				}
				_, _ = io.WriteString(w, `{"Response":{"RequestId":"test"}}`)
			}))
			defer server.Close()
			t.Setenv("AGR_INSECURE_SKIP_VERIFY", "1")
			caller, err := New("id", "key", "region", strings.TrimPrefix(server.URL, "https://"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := caller.Call(t.Context(), "DescribeSandboxInstance", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
