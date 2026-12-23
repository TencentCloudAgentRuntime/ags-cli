package harness

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/acpclient"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

func TestPromptRejectsOversizedStdinBeforeEndpointPreparation(t *testing.T) {
	const limit = 4 << 20
	req := command.Request{
		ArgValues: map[string]string{"harness-id": "hns-test", "text": "-"},
		Stdin:     strings.NewReader(strings.Repeat("a", limit) + "tail"),
	}
	deps := command.Deps{}
	client := harnesscli.Client{Endpoint: func(string) (acpclient.Endpoint, harnesscli.Target) {
		t.Fatal("oversized stdin reached endpoint preparation")
		return acpclient.Endpoint{}, harnesscli.Target{}
	},
	}
	_, err := runPrompt(t.Context(), req, deps, client)
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "INVALID_PROMPT_INPUT" {
		t.Fatalf("expected INVALID_PROMPT_INPUT, got %v", err)
	}

	req.Stdin = strings.NewReader(strings.Repeat("a", limit))
	if text, err := promptText(req); err != nil || len(text) != limit {
		t.Fatalf("stdin at the size limit: length = %d, error = %v", len(text), err)
	}
}

func TestPromptDeadlineInterruptsStalledPOST(t *testing.T) {
	for _, tc := range []struct {
		format, cancel string
	}{
		{"json", "accepted"}, {"text", "accepted"}, {"ndjson", "accepted"},
		{"json", "rejected"}, {"ndjson", "stalled"},
	} {
		t.Run(tc.format+"/cancel-"+tc.cancel, func(t *testing.T) {

			release := make(chan struct{})
			releasePOST := sync.OnceFunc(func() { close(release) })
			defer releasePOST()
			arrived, interrupted := make(chan struct{}), make(chan struct{})
			deleteStarted := make(chan struct{})
			cancelResponded := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Tencent-Agr-Affinity-Id", "aff-timeout")
				switch r.Method {
				case http.MethodGet:
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				case http.MethodDelete:
					close(deleteStarted)
					if tc.cancel == "stalled" {
						// A stalled cancellation must leave time for DELETE, and
						// both requests must fit within the same cleanup budget.
						select {
						case <-r.Context().Done():
						case <-release:
						}
						return
					}
					select {
					case <-cancelResponded:
					default:
						t.Error("DELETE closed the connection before the cancel response")
					}
					w.WriteHeader(http.StatusNoContent)
					return
				}
				var message struct {
					ID     json.RawMessage        `json:"id"`
					Method string                 `json:"method"`
					Params acp.CancelNotification `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
					t.Error(err)
					return
				}
				switch message.Method {
				case "initialize":
					w.Header().Set("Acp-Connection-Id", "conn-timeout")
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}, "authMethods": []any{}}})
				case "session/new":
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": map[string]any{"sessionId": "sess-timeout"}})
				case "session/prompt":
					close(arrived)
					select {
					case <-r.Context().Done():
						close(interrupted)
					case <-release:
					}
					w.WriteHeader(http.StatusAccepted)
				case "session/cancel":
					if message.Params.SessionId != "sess-timeout" || r.Header.Get("Acp-Session-Id") != "sess-timeout" || r.Header.Get("Acp-Connection-Id") != "conn-timeout" || r.Header.Get("X-Access-Token") != "test-token" || r.Header.Get("X-Tencent-Agr-Affinity-Id") != "aff-timeout" {
						t.Error("cancellation lost the session, connection, token or affinity")
					}
					if tc.cancel != "stalled" {
						select {
						case <-deleteStarted:
							w.WriteHeader(http.StatusNotFound)
							return
						case <-time.After(50 * time.Millisecond):
						}
						close(cancelResponded)
					}
					switch tc.cancel {
					case "rejected":
						w.WriteHeader(http.StatusServiceUnavailable)
					case "stalled":
						select {
						case <-r.Context().Done():
						case <-release:
						}
					default:
						w.WriteHeader(http.StatusAccepted)
					}
				case "$/cancel_request":
					w.WriteHeader(http.StatusAccepted)
				default:
					t.Errorf("unexpected method %s", message.Method)
				}
			}))
			defer server.Close()
			// Release blocked handlers before Server.Close even on failure.
			defer releasePOST()
			ios, _, stdout, _ := iostreams.Test()
			deps := command.Deps{IO: ios, Globals: command.Globals{Output: tc.format, IsJSON: tc.format == "json", IsNDJSON: tc.format == "ndjson"}}
			client := harnesscli.Client{Endpoint: func(string) (acpclient.Endpoint, harnesscli.Target) {
				return acpclient.Endpoint{URL: server.URL, HTTP: server.Client(), AffinityHeader: "X-Tencent-Agr-Affinity-Id", Token: func(context.Context) (string, error) { return "test-token", nil }}, harnesscli.Target{}
			},
			}
			req := command.Request{ArgValues: map[string]string{"harness-id": "hns-test", "text": "hello"}, Flags: map[string]command.FlagValue{"timeout": {Changed: true, String: "300ms"}}}
			var result *command.Result
			var runErr error
			done := make(chan struct{})
			go func() { result, runErr = runPrompt(t.Context(), req, deps, client); close(done) }()
			select {
			case <-arrived:
			case <-time.After(2 * time.Second):
				t.Fatal("prompt never reached the blocked POST")
			}
			budget := 2 * time.Second
			if tc.cancel == "stalled" {
				budget = 6 * time.Second
			}
			select {
			case <-done:
			case <-time.After(budget):
				releasePOST()
				<-done
				t.Fatal("prompt outlived its deadline and cancellation budget while POST was blocked")
			}
			select {
			case <-interrupted:
			case <-time.After(time.Second):
				t.Fatal("deadline did not cancel the in-flight prompt POST")
			}
			select {
			case <-deleteStarted:
			default:
				t.Fatal("connection cleanup was never attempted")
			}
			var failure *output.Failure
			if tc.format == "ndjson" {
				if result == nil || !result.StreamDone || result.ExitCode == 0 || runErr != nil {
					t.Fatalf("result=%+v error=%v", result, runErr)
				}
				decoder := json.NewDecoder(stdout)
				var events []output.NDJSONEvent
				for {
					var event output.NDJSONEvent
					if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
						break
					} else if err != nil {
						t.Fatal(err)
					}
					events = append(events, event)
				}
				if len(events) != 2 || events[0].Type != "started" || events[1].Type != "failed" {
					t.Fatalf("expected one terminal failed event: %+v", events)
				}
				failure = events[1].Failure
			} else {
				var cliErr *output.CLIError
				if !errors.As(runErr, &cliErr) || cliErr.ExitCode == 0 {
					t.Fatalf("expected nonzero timeout result: %v", runErr)
				}
				failure = cliErr.Failure
			}
			if failure == nil || failure.Code != "PROMPT_TIMEOUT" || failure.Details["SessionId"] != "sess-timeout" || failure.Details["AffinityId"] != "aff-timeout" {
				t.Fatalf("timeout lost recovery identifiers: %+v", failure)
			}
			if tc.cancel != "accepted" && (strings.Contains(failure.Message, "was sent") || strings.Contains(failure.Message, "was accepted")) {
				t.Fatalf("timeout falsely claimed cancellation: %s", failure.Message)
			}
			if tc.cancel == "accepted" && !strings.Contains(failure.Message, "was accepted") {
				t.Fatalf("timeout did not confirm the accepted cancellation: %s", failure.Message)
			}
		})
	}
}

func TestPromptNDJSONIgnoresUpdatesAfterCompletion(t *testing.T) {
	var stdout bytes.Buffer
	sink := &updates{mode: renderNDJSON, events: output.NewNDJSONWriter(&stdout, "harness.prompt")}
	sink.reset()
	reply, calls := sink.freeze()
	// A notification can arrive while failure diagnostics are being sanitized.
	if err := sink.SessionUpdate(t.Context(), acp.SessionNotification{Update: acp.SessionUpdate{
		ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "late", Status: acp.ToolCallStatusPending},
	}}); err != nil {
		t.Fatal(err)
	}
	finish(renderNDJSON, sink, map[string]any{"SessionId": "sess-test", "Reply": reply, "ToolCalls": calls})
	if err := sink.SessionUpdate(t.Context(), acp.SessionNotification{Update: acp.SessionUpdate{
		AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.TextBlock("late reply")},
	}}); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&stdout)
	var event output.NDJSONEvent
	if err := decoder.Decode(&event); err != nil || event.Type != "completed" {
		t.Fatalf("terminal event = %+v, error = %v", event, err)
	}
	if err := decoder.Decode(&event); !errors.Is(err, io.EOF) {
		t.Fatalf("event after completion: %+v, error = %v", event, err)
	}
}

func TestPromptNDJSONTerminalEvent(t *testing.T) {
	for _, tc := range []struct {
		name, code, kind string
	}{
		{name: "success"},
		{name: "timeout", code: "PROMPT_TIMEOUT", kind: output.KindTimeout},
		{name: "cancel", code: "PROMPT_FAILED", kind: output.KindGenericError},
		{name: "rpc-error", code: "PROMPT_FAILED", kind: output.KindGenericError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			updates := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Tencent-Agr-Affinity-Id", "aff-test")
				switch r.Method {
				case http.MethodGet:
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					var events <-chan string
					if r.Header.Get("Acp-Session-Id") != "" {
						events = updates
					}
					for {
						select {
						case <-r.Context().Done():
							return
						case event := <-events:
							fmt.Fprintf(w, "data: %s\n\n", event)
							w.(http.Flusher).Flush()
						}
					}
				case http.MethodDelete:
					w.WriteHeader(http.StatusNoContent)
					return
				}
				var message struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
					t.Error(err)
					return
				}
				switch message.Method {
				case "initialize":
					w.Header().Set("Acp-Connection-Id", "conn-test")
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}, "authMethods": []any{}}})
				case "session/new":
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": map[string]any{"sessionId": "sess-test"}})
				case "session/prompt":
					w.WriteHeader(http.StatusAccepted)
					switch tc.name {
					case "success", "rpc-error":
						updates <- `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"partial reply"}}}}`
						outcome := `"result":{"stopReason":"end_turn"}`
						if tc.name == "rpc-error" {
							outcome = `"error":{"code":-32603,"message":"remote prompt failed for test-token"}`
						}
						updates <- fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,%s}`, message.ID, outcome)
					case "cancel":
						cancel()
					}
				case "session/cancel", "$/cancel_request":
					w.WriteHeader(http.StatusAccepted)
				default:
					t.Errorf("unexpected method %s", message.Method)
				}
			}))
			defer server.Close()
			ios, _, stdout, stderr := iostreams.Test()
			var scope redact.SecretScope
			defer scope.Close()
			ctx = redact.WithScope(ctx, &scope)
			deps := command.Deps{IO: ios, Globals: command.Globals{Output: "ndjson", IsNDJSON: true}, RedactScope: &scope}
			client := harnesscli.Client{Endpoint: func(string) (acpclient.Endpoint, harnesscli.Target) {
				return acpclient.Endpoint{URL: server.URL, HTTP: server.Client(), AffinityHeader: "X-Tencent-Agr-Affinity-Id", Token: func(ctx context.Context) (string, error) {
					redact.Register(ctx, "test-token")
					return "test-token", nil
				}}, harnesscli.Target{}
			},
			}
			req := command.Request{ArgValues: map[string]string{"harness-id": "hns-test", "text": "hello"}}
			if tc.name == "timeout" {
				req.Flags = map[string]command.FlagValue{"timeout": {Changed: true, String: "300ms"}}
			}
			result, err := runPrompt(ctx, req, deps, client)
			var events []output.NDJSONEvent
			lines := bufio.NewScanner(stdout)
			for lines.Scan() {
				var event output.NDJSONEvent
				if err := json.Unmarshal(lines.Bytes(), &event); err != nil {
					t.Fatal(err)
				}
				if event.SchemaVersion != "agr.events.v1" || event.Command != "harness.prompt" {
					t.Fatalf("unexpected event envelope: %+v", event)
				}
				events = append(events, event)
			}
			if err := lines.Err(); err != nil {
				t.Fatal(err)
			}
			wantTypes := []string{"started", "failed"}
			switch tc.name {
			case "success":
				wantTypes = []string{"started", "update", "completed"}
			case "rpc-error":
				wantTypes = []string{"started", "update", "failed"}
			}
			var types []string
			for _, event := range events {
				types = append(types, event.Type)
			}
			if !reflect.DeepEqual(types, wantTypes) {
				t.Fatalf("event types = %v, want %v (returned error: %v)", types, wantTypes, err)
			}
			if err != nil || result == nil || !result.StreamDone {
				t.Fatalf("result = %+v, error = %v", result, err)
			}
			last := events[len(events)-1]
			data := last.Data.(map[string]any)
			if data["SessionId"] != "sess-test" || data["AffinityId"] != "aff-test" {
				t.Fatalf("missing recovery identifiers: %v", data)
			}
			if tc.code != "" {
				if result.ExitCode != output.ExitGenericError || result.Cause == nil || result.Failure == nil || result.Failure.Code != tc.code || last.Failure == nil || last.Failure.Code != tc.code || last.Failure.Kind != tc.kind {
					t.Fatalf("failed result = %+v, event = %+v", result, last)
				}
				if !reflect.DeepEqual(last.Failure.Details, data) {
					t.Fatalf("failure details lost: %v, want %v", last.Failure.Details, data)
				}
				if tc.name == "rpc-error" && (!strings.Contains(last.Failure.Message, "failed for [REDACTED]") ||
					!strings.Contains(result.Failure.Message, "failed for test-token")) {
					t.Fatalf("expected only the failed event to redact the token: event=%v result=%v", last.Failure, result.Failure)
				}
			} else if result.ExitCode != 0 || last.Failure != nil {
				t.Fatalf("success result = %+v, event = %+v", result, last)
			}
			if tc.name == "success" || tc.name == "rpc-error" {
				if data["Reply"] != "partial reply" {
					t.Fatalf("reply lost: %v", data)
				}
			}
			if stderr.Len() != 0 {
				t.Fatalf("NDJSON wrote diagnostics to stderr: %s", stderr)
			}
		})
	}
}

func TestPromptSignalLifecycle(t *testing.T) {
	called, stopped := false, false
	deps := command.Deps{Config: &config.Config{}, WatchSignals: func(ctx context.Context) (context.Context, context.CancelFunc) {
		called = true
		return ctx, func() { stopped = true }
	}}
	_, err := runPrompt(t.Context(), command.Request{ArgValues: map[string]string{"text": "hello"}}, deps, harnesscli.Client{})
	if err == nil || !called || !stopped {
		t.Fatalf("called=%t stopped=%t err=%v", called, stopped, err)
	}
}

func TestPromptReplySurvivesToolUpdates(t *testing.T) {
	sink := &updates{mode: renderNone}
	sink.reset()
	status := acp.ToolCallStatusCompleted
	for _, update := range []acp.SessionUpdate{
		{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.TextBlock("hi")}},
		{ToolCall: &acp.SessionUpdateToolCall{ToolCallId: "id", Status: acp.ToolCallStatusPending}},
		{ToolCallUpdate: &acp.SessionToolCallUpdate{ToolCallId: "id", Status: &status}},
	} {
		if err := sink.SessionUpdate(t.Context(), acp.SessionNotification{Update: update}); err != nil {
			t.Fatal(err)
		}
	}
	reply, calls := sink.freeze()
	late := acp.ToolCallStatusFailed
	if err := sink.SessionUpdate(t.Context(), acp.SessionNotification{Update: acp.SessionUpdate{
		ToolCallUpdate: &acp.SessionToolCallUpdate{ToolCallId: "id", Status: &late},
	}}); err != nil {
		t.Fatal(err)
	}
	if reply != "hi" || len(calls) != 1 || calls[0]["Status"] != string(acp.ToolCallStatusCompleted) {
		t.Fatalf("reply=%q calls=%v", reply, calls)
	}
}
