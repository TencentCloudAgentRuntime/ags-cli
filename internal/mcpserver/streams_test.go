package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
)

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for MCP event")
		panic("unreachable")
	}
}

func TestProgressWriteShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r, w := io.Pipe()
		defer func() { _ = r.Close(); _ = w.Close() }()
		writer := shutdownWriter{ctx, w}
		done := make(chan error, 1)
		go func() {
			_, err := writer.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"1","progress":1}}`))
			done <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-done; err != io.ErrClosedPipe {
			t.Fatalf("blocked progress write returned %v", err)
		}
	})
}

type frameSink chan string

func (f frameSink) Write(p []byte) (int, error) {
	f <- string(p)
	return len(p), nil
}

func (frameSink) Close() error { return nil }

func TestLegacyCancelKeepsEffects(t *testing.T) {
	for _, tc := range []struct{ id, args, code string }{
		{"instance.create", `{"tool_id":"sdt-1","wait":true}`, "CANCELED"},
		{"instance.delete", `{"instance_id":["ins-ok","ins-blocked"],"confirm":true}`, "PARTIAL_DELETE_FAILED"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			p := core(t, Options{Include: []string{tc.id}})[0]
			started := make(chan struct{})
			opts := invocation.Options{Globals: command.Globals{IsJSON: true, NonInteractive: true, Output: "json"}, Config: &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}}, WatchSignals: context.WithCancel, Override: func(d *command.Deps) {
				d.ControlPlane.(*controlplane.SDK).RawSender = func(ctx context.Context, action, _ string, payload []byte) ([]byte, error) {
					switch action {
					case "StartSandboxInstance":
						return []byte(`{"Response":{"Instance":{"InstanceId":"ins-1","Status":"STARTING"}}}`), nil
					case "StopSandboxInstance":
						if bytes.Contains(payload, []byte("ins-ok")) {
							return []byte(`{"Response":{"RequestId":"ok"}}`), nil
						}
					case "DescribeSandboxInstanceList":
					default:
						return nil, fmt.Errorf("unexpected action %q", action)
					}
					close(started)
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}}
			info := &mcp.Implementation{Name: "test", Version: "1"}
			srv := mcp.NewServer(info, nil)
			srv.AddTool(p.Tool, toolHandler(t.Context(), info, p, opts, nil))
			in, send := io.Pipe()
			defer func() { _ = send.Close() }()
			frames := make(frameSink, 2)
			done := make(chan error, 1)
			go func() { done <- srv.Run(t.Context(), &mcp.IOTransport{Reader: in, Writer: frames}) }()
			write := func(frame string) {
				t.Helper()
				if _, err := io.WriteString(send, frame+"\n"); err != nil {
					t.Fatal(err)
				}
			}
			write(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
			if !strings.Contains(receive(t, frames), "2025-11-25") {
				t.Fatal("handshake failed")
			}
			write(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
			write(fmt.Sprintf(`{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"%s","arguments":%s}}`, p.Tool.Name, tc.args))
			receive(t, started)
			write(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
			var response struct {
				ID     int
				Result struct {
					IsError           bool
					StructuredContent struct {
						Status  string
						Failure struct{ Code string }
						Data    struct {
							InstanceID string
							Deleted    int
							Failed     int
						}
					}
				}
			}
			frame := receive(t, frames)
			_ = send.Close()
			if err := receive(t, done); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(frame), &response); err != nil {
				t.Fatal(err)
			}
			env := response.Result.StructuredContent
			if response.ID != 1 || !response.Result.IsError || env.Failure.Code != tc.code ||
				(tc.id == "instance.create" && env.Data.InstanceID != "ins-1") ||
				(tc.id == "instance.delete" && (env.Status != "partial" || env.Data.Deleted != 1 || env.Data.Failed != 1)) {
				t.Fatalf("lost cancellation outcome: %.800s", frame)
			}
		})
	}
}
