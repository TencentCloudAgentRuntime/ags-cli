package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/code"
	sdkcommand "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"

	js "github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/adapter"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/fsguard"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/policy"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func testRegistry(t *testing.T) *command.Registry {
	t.Helper()
	reg, err := commands.Registry()
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func core(t *testing.T, o Options) []adapter.Plan {
	t.Helper()
	ps, err := plans(testRegistry(t), o)
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func TestToolSnapshots(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		tools := []*mcp.Tool{}
		for _, p := range core(t, Options{}) {
			tools = append(tools, p.Tool)
		}
		if len(tools) != 11 {
			t.Fatal(len(tools))
		}
		b, err := json.MarshalIndent(tools, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join("testdata", "tools_"+string(apimeta.ActiveChannel())+".golden.json")
		b = append(b, '\n')
		if os.Getenv("UPDATE_GOLDEN") == "1" {
			if err := os.WriteFile(file, b, 0644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(want, b) {
			t.Fatalf("review changed %s then regenerate with UPDATE_GOLDEN=1: %v", file, err)
		}
	})
}

func TestExecutionPlansRequireExistingInstance(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		for _, id := range []string{"instance.exec", "instance.code.run"} {
			p := core(t, Options{Include: []string{id}})[0]
			schema := p.Tool.InputSchema.(*js.Schema)
			if p.Def.Spec.ID != id || p.CreatesResource || !slices.Contains(schema.Required, "instance_id") {
				t.Errorf("%s must use an existing instance, got %+v", id, p)
			}
			for _, effect := range []string{"create:instance", "delete:instance"} {
				if !slices.Contains(p.Def.Spec.Output.ConditionalEffects, effect) {
					t.Errorf("%s must declare conditional effect %s", id, effect)
				}
			}
			for _, name := range []string{"create-temp-instance", "cleanup"} {
				if !slices.ContainsFunc(p.Def.Spec.Flags, func(f command.FlagSpec) bool { return f.Name == name }) {
					t.Errorf("%s missing CLI flag --%s", id, name)
				}
				if _, ok := schema.Properties[strings.ReplaceAll(name, "-", "_")]; ok {
					t.Errorf("%s exposes --%s through MCP", id, name)
				}
			}
		}
	})
}

func TestExposure(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		got := []string{}
		for _, p := range core(t, Options{ReadOnly: true}) {
			if !p.Tool.Annotations.ReadOnlyHint {
				t.Fatal(p.Tool.Name)
			}
			got = append(got, p.Tool.Name)
		}
		if !slices.Equal(got, []string{"agr_instance_get", "agr_instance_list", "agr_tool_get", "agr_tool_list", "agr_search"}) {
			t.Fatal(got)
		}
		reg := testRegistry(t)
		for _, id := range []string{
			"api.call", "credential.secret.get", "identity.token.create", "instance.browser.vnc", "instance.debug", "apikey.create", "harness.endpoint", "instance.rm", "missing", "agr_search", "",
			"credential.provider.get", "credential.provider.list",
			"registry.record.approve", "registry.record.reject", "registry.record.get", "registry.record.version.list",
			"registry.record.sync", "registry.record.cancel", "registry.record.preview",
		} {
			if _, err := plans(reg, Options{Include: []string{id}}); err == nil {
				t.Errorf("allowed %q", id)
			}
		}
		for _, id := range []string{"instance.create", "instance.delete", "instance.exec", "instance.code.run", "instance.file.upload", "instance.file.download", "tool.fork"} {
			if _, err := plans(reg, Options{ReadOnly: true, Include: []string{id}}); err == nil {
				t.Errorf("read-only allowed %q", id)
			}
		}
		if apimeta.ActiveChannel() == apimeta.Preview {
			include := []string{"volume.create"}
			ps := core(t, Options{Include: include})
			if len(ps) != 1 || ps[0].Tool.Name != "agr_volume_create" {
				t.Fatalf("unexpected volume tools: %+v", ps)
			}
			a := ps[0].Tool.Annotations
			if a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
				t.Fatalf("unexpected volume.create annotations: %+v", a)
			}
			if _, err := plans(reg, Options{ReadOnly: true, Include: include}); err == nil {
				t.Error("read-only allowed volume.create")
			}
		}
		for d := range reg.All() {
			if policy.Classify(d) == policy.AlwaysDenied {
				if _, err := policy.Select(reg, []string{"instance.get", d.Spec.ID}, false); err == nil {
					t.Errorf("allowed %s", d.Spec.ID)
				}
			}
		}
		ids := []string{"tool.fork", "session.list", "instance.exec"}
		ps := core(t, Options{Include: append(ids, "tool.fork")})
		if len(ps) != len(ids) {
			t.Fatal("not exact replacement")
		}
		for i, p := range ps {
			if p.Def.Spec.ID != ids[i] {
				t.Errorf("tool %d: %s", i, p.Def.Spec.ID)
			}
		}
		if ps := core(t, Options{Include: []string{"session.list"}, ReadOnly: true}); len(ps) != 1 || !ps[0].Tool.Annotations.ReadOnlyHint {
			t.Fatal("missing read-only session.list")
		}
	})
}

func computerTimeout(n json.Number) map[string]any {
	return map[string]any{"WAAConfiguration": map[string]any{"InitScript": map[string]any{"TimeoutSeconds": n}}}
}

func TestCoreInputs(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "sentinel")
		if err := os.WriteFile(sentinel, []byte(`[{"Name":"secret","Values":["sentinel"]}]`), 0600); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		opts := mockOptions(func(context.Context, string, string, []byte) ([]byte, error) {
			calls.Add(1)
			return nil, errors.New("unexpected request")
		})
		run := func(p adapter.Plan, args map[string]any) string {
			t.Helper()
			return auditRun(t, p, args, opts)
		}
		for _, p := range core(t, Options{}) {
			name := p.Def.Spec.ID
			props := p.Tool.InputSchema.(*js.Schema).Properties
			args := map[string]any{}
			for _, key := range p.Tool.InputSchema.(*js.Schema).Required {
				args[key] = "ins-1"
			}
			switch name {
			case "instance.delete":
				args["confirm"] = true
				args["instance_id"] = []string{"ins-1"}
			case "instance.exec":
				args["command"] = []string{"true"}
			case "instance.create":
				args["tool_id"] = "sdt-1"
			case "instance.file.upload":
				args["content"] = ""
			case "instance.file.download":
				args["inline"] = true
			}
			// JSON inputs must arrive as structured values. TestInlineOnlyReaders
			// separately exercises the underlying readers without schema validation.
			for k, prop := range props {
				if prop.Type != "array" && prop.Type != "object" {
					continue
				}
				for _, probe := range []string{"@" + sentinel, "-"} {
					bad := maps.Clone(args)
					bad[k] = probe
					if got := run(p, bad); got != "INVALID_USAGE" {
						t.Errorf("%s.%s %s got %s", name, k, probe, got)
					}
				}
			}
			for _, key := range []string{"request", "stream", "generate_skeleton", "yes", "create_temp_instance", "cleanup", "file", "unknown", "instance-id", "s"} {
				bad := maps.Clone(args)
				bad[key] = "value"
				if got := run(p, bad); got != "INVALID_USAGE" {
					t.Errorf("%s.%s got %s", name, key, got)
				}
			}
			switch name {
			case "instance.delete":
				delete(args, "confirm")
				if got := run(p, args); got != "CONFIRMATION_REQUIRED" {
					t.Error(got)
				}
				args["dry_run"] = true
				if got := run(p, args); got != "" {
					t.Error(got)
				}
			case "instance.create":
				for _, n := range []json.Number{"1.00000000000000001", "1e-1000000"} {
					args["computer_configuration"] = computerTimeout(n)
					if got := run(p, args); got != "INVALID_REQUEST_JSON" {
						t.Errorf("nested timeout %s: %s", n, got)
					}
				}
			case "instance.code.run":
				if run(p, map[string]any{"instance_id": "ins-abc", "code": 42}) != "INVALID_USAGE" {
					t.Error("accepted numeric code")
				}
				args["code"] = "  "
				if run(p, args) != "INVALID_USAGE" {
					t.Error("blank code")
				}
			case "instance.exec":
				for _, key := range []string{"env", "command"} {
					bad := maps.Clone(args)
					bad[key] = []string{}
					if got := run(p, bad); got != "INVALID_USAGE" {
						t.Errorf("empty %s: got %s", key, got)
					}
				}
				if run(p, map[string]any{"instance_id": "ins-abc", "command": []any{"echo", 42}}) != "INVALID_USAGE" {
					t.Error("accepted numeric command argument")
				}
				args["instance_id"] = "other.test/path"
				if run(p, args) != "INVALID_USAGE" {
					t.Error("unsafe instance ID")
				}
			case "instance.list":
				for _, v := range []any{0.25, json.Number("9223372036854775808"), "1"} {
					if run(p, map[string]any{"offset": v}) != "INVALID_USAGE" {
						t.Error(v)
					}
				}
			case "instance.file.download", "instance.file.upload":
				if name == "instance.file.upload" && run(p, map[string]any{"instance_id": "ins-abc", "remote_path": "/remote", "content": 123}) != "INVALID_USAGE" {
					t.Error("accepted numeric content")
				}
				args["local_path"] = filepath.Join(t.TempDir(), "dest")
				if run(p, args) != "INVALID_USAGE" {
					t.Error("two file modes")
				}
				delete(args, "content")
				delete(args, "inline")
				if got := run(p, args); got != "LOCAL_FILE_ACCESS_DISABLED" {
					t.Error(got)
				}
				args["encoding"] = "base64"
				if run(p, args) != "INVALID_USAGE" {
					t.Error("encoding for local path")
				}
				delete(args, "local_path")
				if run(p, args) != "INVALID_USAGE" {
					t.Error("no file mode")
				}
				if name == "instance.file.download" {
					args["inline"] = true
					args["overwrite"] = false
					if run(p, args) != "INVALID_USAGE" {
						t.Error("overwrite inline")
					}
				}
			}
		}
		if calls.Load() != 0 {
			t.Errorf("preflight reached cloud %d times", calls.Load())
		}
	})
}

func TestDescriptorRoundTrip(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		p := core(t, Options{Include: []string{"instance.create"}})[0]
		var seen string
		opts := invocation.Options{Config: &config.Config{Auth: config.AuthConfig{SecretID: "id", SecretKey: "key"}}, WatchSignals: context.WithCancel, Override: func(d *command.Deps) {
			d.ControlPlane.(*controlplane.SDK).RawSender = func(_ context.Context, action, endpoint string, raw []byte) ([]byte, error) {
				seen = string(raw)
				return []byte(`{"Response":{"Instance":{"InstanceId":"ins-a","AuthMode":"NONE"}}}`), nil
			}
		}}
		raw := json.RawMessage(`{"tool_id":"sdt-x","metadata":[{"Name":"k","Value":"v"}]}`)
		preview := apimeta.ActiveChannel() == apimeta.Preview
		if preview {
			raw = json.RawMessage(`{"tool_id":"sdt-x","metadata":[{"Name":"k","Value":"v"}],"auto_pause":false}`)
		}
		env, err := p.Run(t.Context(), raw, opts, &fsguard.Guard{})
		if err != nil || env.Failure != nil || !strings.Contains(seen, `"Metadata":[{`) || preview != strings.Contains(seen, `"AutoPause":false`) {
			t.Fatalf("request=%s, err=%v, env=%+v", seen, err, env)
		}
		seen = ""
		opts.WatchSignals = nil
		env, err = p.Run(t.Context(), raw, opts, &fsguard.Guard{})
		if err == nil || env != nil || seen != "" {
			t.Fatalf("missing deps: %v %+v", err, env)
		}
	})
}

func TestOversizedResponsePreservesCompletedEffects(t *testing.T) {
	p := core(t, Options{Include: []string{"instance.delete"}})[0]
	const (
		cfgSecret   = "cfg-secret-oversized-meta"
		scopeSecret = "scope-secret-oversized-meta"
	)
	scope := &redact.SecretScope{}
	defer scope.Close()
	redact.Register(redact.WithScope(t.Context(), scope), scopeSecret)
	deps := command.Deps{
		Config:      &config.Config{Auth: config.AuthConfig{SecretKey: cfgSecret}},
		RedactScope: scope,
	}

	redact.Register(redact.WithScope(t.Context(), scope), "REDA")
	result := invocation.SanitizeDiagnostics(&command.Result{
		Effects: []output.Effect{{Kind: "delete", Resource: "instance", Id: "ins-" + cfgSecret}},
		Failure: &output.Failure{Code: "ERR_" + scopeSecret},
	}, deps.Redactor())
	env := invocation.BuildEnvelope(p.Def, result, 0)
	failure := deps.Classify(fsguard.TooLarge()).Failure
	summary := oversizedResponse(p, env, failure, deps.Redactor())

	wantEffects := []output.Effect{{Kind: "delete", Resource: "instance", Id: "ins-[REDACTED]"}}
	if !slices.Equal(summary.Meta.Effects, wantEffects) || summary.Failure.Retryable {
		t.Fatalf("unexpected fallback effects: %+v", summary.Meta)
	}
	if got := summary.Meta.Extra["OriginalFailureCode"]; got != "ERR_[REDACTED]" {
		t.Fatalf("OriginalFailureCode = %v, want ERR_[REDACTED]", got)
	}
	if env.Meta.Effects[0].Id != "ins-[REDACTED]" {
		t.Fatalf("oversizedResponse mutated input effects: %+v", env.Meta.Effects)
	}
	summary.Meta.Effects[0].Id = "mutated"
	if env.Meta.Effects[0].Id != "ins-[REDACTED]" {
		t.Fatalf("oversizedResponse aliased input effects slice")
	}

	// End-to-end toolHandler check: oversized response redacts both static and scoped secrets in metadata.
	p.Def.Build = func(d command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
			redact.Register(ctx, scopeSecret)
			redact.Register(ctx, "REDA")
			f := &output.Failure{Code: "ERR_" + cfgSecret, Kind: output.KindGenericError, Message: "failed"}
			f.RecordSDKCode(f.Code)
			return &command.Result{
				Data:    map[string]any{"Text": strings.Repeat("<", 2<<20)},
				Effects: []output.Effect{{Kind: "delete", Resource: "instance", Id: "ins-" + cfgSecret + "-" + scopeSecret}},
				Failure: f,
			}, nil
		})}, nil
	}
	opts := invocation.Options{
		Config:       &config.Config{Auth: config.AuthConfig{SecretKey: cfgSecret}},
		WatchSignals: context.WithCancel,
	}
	handler := toolHandler(t.Context(), &mcp.Implementation{Name: "agr", Version: "test"}, p, opts, &fsguard.Guard{})
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"instance_id":["ins-done"],"confirm":true}`)}}
	res, err := handler(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(res.StructuredContent.(json.RawMessage))
	if strings.Contains(raw, cfgSecret) || strings.Contains(raw, scopeSecret) {
		t.Fatalf("oversized fallback leaked secret: %s", raw)
	}
	var got output.Envelope
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if got.Failure == nil || got.Failure.Code != "OUTPUT_TOO_LARGE" || got.Failure.Retryable {
		t.Fatalf("unexpected failure: %+v", got.Failure)
	}
	if got.Meta == nil || len(got.Meta.Effects) != 1 || got.Meta.Effects[0].Id != "ins-[REDACTED]-[REDACTED]" {
		t.Fatalf("unexpected redacted effects: %+v", got.Meta)
	}
	if got.Meta.Extra["OriginalFailureCode"] != "ERR_[REDACTED]" {
		t.Fatalf("unexpected OriginalFailureCode: %+v", got.Meta.Extra)
	}
}

func TestConfirmedEffectRedactedOnce(t *testing.T) {
	p := core(t, Options{Include: []string{"instance.delete"}})[0]
	p.Def.Build = func(command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
			redact.Register(ctx, "REDA")
			return &command.Result{
				Effects: []output.Effect{{Kind: "delete", Resource: "instance", Id: "REDA"}},
			}, output.NewCLIError(&output.Failure{Code: "WAIT_TIMEOUT", Kind: output.KindTimeout})
		})}, nil
	}
	opts := invocation.Options{Config: &config.Config{}, WatchSignals: context.WithCancel}
	env := callTool(t, p, opts, map[string]any{"instance_id": []string{"ins-1"}, "confirm": true})
	if env.Failure == nil || env.Failure.Code != "WAIT_TIMEOUT" || env.Meta == nil || len(env.Meta.Effects) != 1 || env.Meta.Effects[0].Id != "[REDACTED]" {
		t.Fatalf("failure=%+v meta=%+v", env.Failure, env.Meta)
	}
}

func TestDeadlinePreservesCompletedEffects(t *testing.T) {
	p := core(t, Options{Include: []string{"instance.delete"}})[0]
	effect := output.Effect{Kind: "delete", Resource: "instance", Id: "ins-done"}
	p.Def.Build = func(command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("expected expired deadline, got %v", ctx.Err())
			}
			return &command.Result{Effects: []output.Effect{effect}, Warnings: []string{"already deleted"}}, nil
		})}, nil
	}
	opts := invocation.Options{Config: &config.Config{}, WatchSignals: context.WithCancel}
	handler := toolHandler(t.Context(), nil, p, opts, &fsguard.Guard{})
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"instance_id":["ins-done"],"confirm":true}`)}}
	res, err := handler(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var env output.Envelope
	if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
		t.Fatal(err)
	}
	if res.IsError || env.Meta == nil || !slices.Contains(env.Meta.Effects, effect) || !slices.Contains(env.Warnings, "already deleted") {
		t.Fatalf("deadline lost completed effect: %+v", env)
	}
}

func TestPlanRestrictsInputAtReader(t *testing.T) {
	// Exercise the adapter with a string flag whose handler really does
	// dereference local sources. A pre-validation string scan must not pass.
	var seen string
	p, err := adapter.Project(command.Def{
		Spec: command.Spec{ID: "test.read", Flags: []command.FlagSpec{{Name: "payload", Type: command.FlagString}}},
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{Handler: command.HandlerFunc(func(_ context.Context, req command.Request) (*command.Result, error) {
				seen = req.Flags["payload"].String
				_, err := req.InputSource.ReadFlagFrom(seen, req.Stdin)
				return &command.Result{}, err
			})}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"@" + path, "-"} {
		raw, err := json.Marshal(map[string]string{"payload": value})
		if err != nil {
			t.Fatal(err)
		}
		opts := invocation.Options{Config: &config.Config{}, WatchSignals: context.WithCancel}
		_, err = p.Run(t.Context(), raw, opts, &fsguard.Guard{})
		if seen != value || err == nil || output.ClassifyError(err).Failure.Code != "INVALID_REQUEST_INPUT" {
			t.Fatalf("input %q reached reader as %q, err=%v", value, seen, err)
		}
	}
}

type submittedExecution struct {
	sandbox.Commands
	sandbox.Files
	submitted bool
	cancel    context.CancelFunc
}

func (s *submittedExecution) wait(ctx context.Context) error {
	s.submitted = ctx.Err() == nil
	if s.cancel != nil {
		s.cancel()
		return errors.New("transport closed")
	}
	<-ctx.Done()
	return ctx.Err()
}

func (s *submittedExecution) Run(ctx context.Context, _ string, _ *sdkcommand.ProcessConfig, _ *sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	return nil, s.wait(ctx)
}
func (s *submittedExecution) RunCode(ctx context.Context, _ string, _ *code.RunCodeConfig, _ *code.OnOutputConfig) (*code.Execution, error) {
	return nil, s.wait(ctx)
}

func (s *submittedExecution) Write(ctx context.Context, _ string, _ io.Reader, _ *filesystem.WriteConfig) (*filesystem.WriteInfo, error) {
	return nil, s.wait(ctx)
}

var executionCases = []struct{ op, args string }{
	{"file.upload", `{"instance_id":"ins-1","remote_path":"/test","content":"hello"}`},
	{"exec", `{"instance_id":"ins-1","command":["touch","marker"]}`},
	{"code.run", `{"instance_id":"ins-1","code":"write()"}`},
}

func TestExecutionTimeoutBeforeSubmission(t *testing.T) {
	for _, tc := range executionCases {
		for _, stage := range []string{"http_request", "remote_connect"} {
			t.Run(tc.op+"/"+stage, func(t *testing.T) {
				p := core(t, Options{Include: []string{"instance." + tc.op}})[0]
				synctest.Test(t, func(t *testing.T) {
					opts := invocation.Options{
						Config:       &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}},
						WatchSignals: context.WithCancel, TokenSource: sandbox.NewMemoryTokens(t.Context()),
						Override: func(d *command.Deps) {
							if stage == "remote_connect" {
								d.Sandbox = func(ctx context.Context, id string) (*sandbox.Clients, error) {
									<-ctx.Done()
									return nil, output.WithContext(ctx.Err(), map[string]any{"Stage": "remote_connect", "InstanceId": id})
								}
								return
							}
							d.ControlPlane.(*controlplane.SDK).RawSender = func(ctx context.Context, action, endpoint string, payload []byte) ([]byte, error) {
								<-ctx.Done()
								return nil, ctx.Err()
							}
						},
					}
					handler := toolHandler(t.Context(), nil, p, opts, &fsguard.Guard{})
					res, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(tc.args)}})
					if err != nil || !res.IsError {
						t.Fatalf("result=%+v err=%v", res, err)
					}
					var env output.Envelope
					if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
						t.Fatal(err)
					}
					f := env.Failure
					if tc.op == "file.upload" && (f == nil || f.Hint != "Operation was not submitted. Check the connection before retrying.") {
						t.Fatalf("upload hint: %+v", f)
					}
					if f == nil || f.Code != "TIMEOUT" || !f.Retryable || f.Details["Stage"] != stage || f.Details["InstanceId"] != "ins-1" ||
						stage == "http_request" && f.Details["Operation"] != "AcquireSandboxInstanceToken" ||
						!strings.Contains(f.Hint, "retry") || strings.Contains(f.Hint+f.Fix, "--timeout") || strings.Contains(f.Hint+f.Fix, "Execution may still be running") {
						t.Fatalf("pre-submission failure: %+v", f)
					}
				})
			})
		}
	}
}

func TestExecutionInterruptedAfterSubmission(t *testing.T) {
	for _, tc := range executionCases {
		for _, want := range []string{"TIMEOUT", "CANCELED"} {
			t.Run(tc.op+"/"+want, func(t *testing.T) {
				p := core(t, Options{Include: []string{"instance." + tc.op}})[0]
				synctest.Test(t, func(t *testing.T) {
					remote := &submittedExecution{}
					parent, cancel := context.WithCancel(t.Context())
					defer cancel()
					if want == "CANCELED" {
						remote.cancel = cancel
					}
					opts := invocation.Options{Config: &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}}, WatchSignals: context.WithCancel, Override: func(d *command.Deps) {
						d.Sandbox = func(context.Context, string) (*sandbox.Clients, error) {
							return &sandbox.Clients{Commands: remote, Code: remote, Files: remote}, nil
						}
					}}
					handler := toolHandler(t.Context(), nil, p, opts, &fsguard.Guard{})
					res, err := handler(parent, &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(tc.args)}})
					if err != nil || !remote.submitted || !res.IsError {
						t.Fatalf("submitted=%t result=%+v err=%v", remote.submitted, res, err)
					}
					var env output.Envelope
					if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
						t.Fatal(err)
					}
					f := env.Failure
					subject := "Execution"
					if tc.op == "file.upload" {
						subject = "Operation"
					}
					if f == nil || f.Code != want || f.Retryable ||
						f.Details["Stage"] != "remote_execute" || f.Details["Operation"] != tc.op || f.Details["InstanceId"] != "ins-1" ||
						f.Hint != subject+" may still be running. Inspect the remote state on the instance before retrying." || strings.Contains(f.Hint+f.Fix, "Safe to retry") || strings.Contains(f.Hint+f.Fix, "--timeout") {
						t.Fatalf("unsafe retry: %+v", f)
					}
				})
			})
		}
	}
}

func withCreatePlan(t *testing.T, check func(*testing.T, adapter.Plan, string, string)) {
	t.Helper()
	for _, tc := range []struct {
		name, listHint, getHint string
		include                 []string
	}{
		{"default", "agr_instance_list", "agr_instance_get", nil},
		{"create-only", "CLI or console", "CLI or console", []string{"instance.create"}},
		{"with-list", "agr_instance_list", "CLI or console", []string{"instance.create", "instance.list"}},
		{"with-get", "CLI or console", "agr_instance_get", []string{"instance.create", "instance.get"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, p := range core(t, Options{Include: tc.include}) {
				if p.Def.Spec.ID == "instance.create" {
					check(t, p, tc.listHint, tc.getHint)
					return
				}
			}
			t.Fatal("missing instance.create")
		})
	}
}

func TestCreateWaitTimeoutKeepsInstance(t *testing.T) {
	withCreatePlan(t, func(t *testing.T, p adapter.Plan, _, getHint string) {
		synctest.Test(t, func(t *testing.T) {
			var creates, polls int
			opts := invocation.Options{Config: &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}}, WatchSignals: context.WithCancel, Override: func(d *command.Deps) {
				d.ControlPlane.(*controlplane.SDK).RawSender = func(ctx context.Context, action, endpoint string, payload []byte) ([]byte, error) {
					switch action {
					case "StartSandboxInstance":
						creates++
						return []byte(`{"Response":{"Instance":{"InstanceId":"ins-1","Status":"STARTING"}}}`), nil
					case "DescribeSandboxInstanceList":
						polls++
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return nil, errors.New("unexpected action")
				}
			}}
			env, err := p.Run(t.Context(), json.RawMessage(`{"tool_id":"sdt-1","wait":true}`), opts, &fsguard.Guard{})
			effect := output.Effect{Kind: "create", Resource: "instance", Id: "ins-1"}
			if err != nil || creates != 1 || polls != 1 || env.Status != "failed" ||
				env.Failure.Code != "WAIT_TIMEOUT" || env.Failure.Retryable || !strings.Contains(env.Failure.Hint, getHint) || !strings.Contains(env.Failure.Hint, "InstanceId") ||
				getHint == "CLI or console" && strings.Contains(env.Failure.Hint, "agr_instance_get") ||
				!slices.Contains(env.Meta.Effects, effect) || env.Data.(map[string]any)["InstanceId"] != "ins-1" {
				t.Fatalf("created %d, polls %d: %+v %v", creates, polls, env, err)
			}
		})
	})
}

func TestToolWaitTimeoutKeepsCreation(t *testing.T) {
	for _, id := range []string{"tool.create", "tool.fork"} {
		for _, tc := range []struct {
			name, token, hint string
			withGet           bool
		}{
			{"without-token", "", "CLI or console", false},
			{"with-token", "stable-token", "agr_tool_get", true},
		} {
			t.Run(id+"/"+tc.name, func(t *testing.T) {
				include := []string{id}
				if tc.withGet {
					include = append(include, "tool.get")
				}
				p := core(t, Options{Include: include})[0]
				args := map[string]any{"tool_name": "new-tool", "wait": true}
				if id == "tool.fork" {
					args["source_tool_id"] = "sdt-source"
				} else {
					args["tool_type"] = "code-interpreter"
					args["network_configuration"] = map[string]any{"NetworkMode": "SANDBOX"}
				}
				if tc.token != "" {
					args["client_token"] = tc.token
				}
				raw, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				synctest.Test(t, func(t *testing.T) {
					var creates, polls int
					opts := mockOptions(func(ctx context.Context, action, _ string, payload []byte) ([]byte, error) {
						switch action {
						case "DescribeSandboxToolList":
							if id == "tool.fork" && bytes.Contains(payload, []byte("sdt-source")) {
								return []byte(`{"Response":{"SandboxToolSet":[{"ToolId":"sdt-source","ToolType":"code-interpreter","NetworkConfiguration":{"NetworkMode":"SANDBOX"}}]}}`), nil
							}
							polls++
							<-ctx.Done()
							return nil, ctx.Err()
						case "CreateSandboxTool":
							creates++
							var req struct{ ClientToken string }
							if json.Unmarshal(payload, &req) != nil || req.ClientToken != tc.token {
								t.Fatalf("unexpected create request: %s", payload)
							}
							return []byte(`{"Response":{"ToolId":"sdt-new"}}`), nil
						default:
							t.Fatalf("unexpected action %s", action)
							return nil, nil
						}
					})
					handler := toolHandler(t.Context(), nil, p, opts, &fsguard.Guard{})
					res, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}})
					if err != nil || !res.IsError || creates != 1 || polls != 1 {
						t.Fatalf("creates=%d polls=%d result=%v err=%v", creates, polls, res, err)
					}
					var env output.Envelope
					if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
						t.Fatal(err)
					}
					f := env.Failure
					if env.Status != "failed" || f == nil || f.Code != "WAIT_TIMEOUT" || f.Retryable || f.Fix != "" ||
						!strings.Contains(f.Hint, tc.hint) || !strings.Contains(f.Hint, "ToolId") {
						t.Fatalf("status=%s failure=%+v", env.Status, f)
					}
					effect := output.Effect{Kind: "create", Resource: "tool", Id: "sdt-new"}
					data, _ := env.Data.(map[string]any)
					if data["ToolId"] != effect.Id || env.Meta == nil || !slices.Contains(env.Meta.Effects, effect) {
						t.Fatalf("lost creation: data=%v meta=%+v", env.Data, env.Meta)
					}
				})
			})
		}
	}
}

func callTool(t *testing.T, p adapter.Plan, opts invocation.Options, args map[string]any) output.Envelope {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	handler := toolHandler(t.Context(), nil, p, opts, &fsguard.Guard{})
	res, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}})
	if err != nil {
		t.Fatal(err)
	}
	var env output.Envelope
	if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
		t.Fatal(err)
	}
	if res.IsError != (env.Failure != nil) {
		t.Fatalf("inconsistent tool result: %+v", env)
	}
	return env
}

func TestMCPWaitTimeout(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		for _, tc := range []struct {
			id, action, poll string
			args             map[string]any
			effects          []output.Effect
		}{
			{"instance.update", "UpdateSandboxInstance", "DescribeSandboxInstanceList",
				map[string]any{"instance_id": "ins-review", "timeout": "1h"}, []output.Effect{{Kind: "update", Resource: "instance", Id: "ins-review"}}},
			{"instance.pause", "PauseSandboxInstance", "DescribeSandboxInstanceList",
				map[string]any{"instance_id": "ins-review"}, []output.Effect{{Kind: "update", Resource: "instance", Id: "ins-review"}}},
			{"instance.resume", "ResumeSandboxInstance", "DescribeSandboxInstanceList",
				map[string]any{"instance_id": "ins-review"}, []output.Effect{{Kind: "update", Resource: "instance", Id: "ins-review"}}},
			{"tool.update", "UpdateSandboxTool", "DescribeSandboxToolList",
				map[string]any{"tool_id": "sdt-review", "description": "updated"}, []output.Effect{{Kind: "update", Resource: "tool", Id: "sdt-review"}}},
			{"deployment.delete", "DeleteDeployment", "DescribeDeployment",
				map[string]any{"deployment_id": "dep-review", "confirm": true}, []output.Effect{{Kind: "delete", Resource: "deployment", Id: "dep-review"}}},
			{"harness.delete", "DeleteHarness", "DescribeHarness",
				map[string]any{"harness_id": "hns-review", "confirm": true}, []output.Effect{{Kind: "delete", Resource: "harness", Id: "hns-review"}, {Kind: "delete", Resource: "deployment", Id: "dep-review"}}},
			{"instance.get", "", "DescribeSandboxInstanceList", map[string]any{"instance_id": "ins-review"}, nil},
			{"tool.get", "", "DescribeSandboxToolList", map[string]any{"tool_id": "sdt-review"}, nil},
		} {
			if tc.id == "harness.delete" && apimeta.ActiveChannel() != apimeta.Preview {
				continue
			}
			t.Run(tc.id, func(t *testing.T) {
				p := core(t, Options{Include: []string{tc.id}})[0]
				read := tc.action == ""
				// A timeout without a result must also be safe to report.
				fallback := &output.Failure{Code: "WAIT_TIMEOUT", Retryable: true, Fix: "Retry."}
				adjustRetry(p, "", fallback)
				if fallback.Retryable != read || !read && (fallback.Fix != "" || !strings.Contains(fallback.Hint, "accepted")) {
					t.Errorf("unexpected fallback: %+v", fallback)
				}
				synctest.Test(t, func(t *testing.T) {
					accepted := false
					opts := mockOptions(func(ctx context.Context, action, _ string, _ []byte) ([]byte, error) {
						switch {
						case action == "DescribeHarness" && !accepted:
							return []byte(`{"Response":{"Harness":{"HarnessId":"hns-review","ResourceInfo":{"DeploymentId":"dep-review"}}}}`), nil
						case action == tc.action && !accepted:
							accepted = true
							return []byte(`{"Response":{"RequestId":"req-accepted"}}`), nil
						case action == tc.poll && (read || accepted):
							<-ctx.Done()
							return nil, ctx.Err()
						default:
							t.Fatalf("unexpected action %s", action)
							return nil, nil
						}
					})
					tc.args["wait"] = true
					env := callTool(t, p, opts, tc.args)
					f := env.Failure
					if env.Status != "failed" || f == nil || f.Code != "WAIT_TIMEOUT" || f.Retryable != read {
						t.Fatalf("unexpected wait failure: %+v", f)
					}
					if read {
						return
					}
					data, _ := env.Data.(map[string]any)
					if tc.id == "harness.delete" && data["Status"] != "DELETING" {
						t.Fatalf("missing accepted deletion state: %v", data)
					}
					if data["RequestId"] != "req-accepted" || env.Meta == nil || !slices.Equal(env.Meta.Effects, tc.effects) ||
						f.Fix != "" || !strings.Contains(f.Hint, "Meta.Effects or the resource ID") {
						t.Fatalf("data=%v meta=%+v failure=%+v", env.Data, env.Meta, f)
					}
				})
			})
		}
	})
}

func TestMCPModelProviderRevision(t *testing.T) {
	apimeta.UseChannel(t, apimeta.Preview)
	ps := core(t, Options{Include: []string{"model-provider.revision.list", "model-provider.revision.get"}})
	gets := 0
	opts := mockOptions(func(_ context.Context, action, _ string, payload []byte) ([]byte, error) {
		switch action {
		case "DescribeModelProviderRevisionList":
			return []byte(`{"Response":{"ModelProviderRevisionSet":[{"Revision":1}],"TotalCount":1}}`), nil
		case "DescribeModelProviderRevision":
			gets++
			var req struct {
				ModelProviderId string
				Revision        int
			}
			if err := json.Unmarshal(payload, &req); err != nil || req.ModelProviderId != "mp-review" || req.Revision != 1 {
				t.Fatalf("unexpected request: %s", payload)
			}
			return []byte(`{"Response":{"ModelProviderRevision":{"Revision":1}}}`), nil
		default:
			t.Fatalf("unexpected action %s", action)
			return nil, nil
		}
	})
	args := map[string]any{"model_provider_id": "mp-review"}
	list := callTool(t, ps[0], opts, args)
	if list.Failure != nil {
		t.Fatal(list.Failure)
	}
	revisions := list.Data.(map[string]any)["ModelProviderRevisionSet"].([]any)
	args["revision"] = revisions[0].(map[string]any)["Revision"]
	if env := callTool(t, ps[1], opts, args); env.Failure != nil || gets != 1 {
		t.Fatalf("numeric revision: gets=%d failure=%+v", gets, env.Failure)
	}
	args["revision"] = "1"
	if env := callTool(t, ps[1], opts, args); env.Failure == nil || env.Failure.Code != "INVALID_USAGE" || gets != 1 {
		t.Fatalf("string revision: gets=%d failure=%+v", gets, env.Failure)
	}
}

func TestMCPToolForkRetry(t *testing.T) {
	p := core(t, Options{Include: []string{"tool.fork"}})[0]
	for _, tc := range []struct {
		name, operation, token string
		retryable              bool
	}{
		{"lookup", "DescribeSandboxToolList", "", true},
		{"create", "CreateSandboxTool", "", false},
		{"create-with-token", "CreateSandboxTool", "stable-token", true},
	} {
		for _, c := range []struct {
			code  string
			cause error
		}{
			{"TIMEOUT", context.DeadlineExceeded},
			{"NETWORK_ERROR", &net.OpError{Op: "read", Net: "tcp", Err: io.ErrUnexpectedEOF}},
			{"ClientError.NetworkError", sdkerrors.NewTencentCloudSDKError("ClientError.NetworkError", "connection reset", "")},
		} {
			t.Run(tc.name+"/"+c.code, func(t *testing.T) {
				creates := 0
				opts := mockOptions(func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
					switch action {
					case "DescribeSandboxToolList":
						if tc.operation != action {
							return []byte(`{"Response":{"SandboxToolSet":[{"ToolId":"sdt-source","ToolType":"code-interpreter","NetworkConfiguration":{"NetworkMode":"SANDBOX"}}]}}`), nil
						}
					case "CreateSandboxTool":
						creates++
					default:
						t.Fatalf("unexpected action %s", action)
					}
					return nil, c.cause
				})
				args := map[string]any{"source_tool_id": "sdt-source", "tool_name": "new-tool"}
				if tc.token != "" {
					args["client_token"] = tc.token
				}
				f := callTool(t, p, opts, args).Failure
				if f == nil || f.Code != c.code || f.Details["Operation"] != tc.operation || f.Retryable != tc.retryable {
					t.Fatalf("creates=%d failure=%+v", creates, f)
				}
				if tc.operation == "DescribeSandboxToolList" {
					if creates != 0 || strings.Contains(f.Hint, "Creation may have succeeded") || strings.Contains(f.Hint, "outcome before retrying") {
						t.Fatalf("lookup: creates=%d failure=%+v", creates, f)
					}
				} else if creates != 1 || !strings.Contains(f.Hint, "Creation may have succeeded") || strings.Contains(f.Hint, "same client_token") != tc.retryable {
					t.Fatalf("submission: creates=%d failure=%+v", creates, f)
				}
			})
		}
	}
}

func TestSearchDescriptionAndDataKeys(t *testing.T) {
	ps := core(t, Options{})
	p := ps[len(ps)-1]
	opts := invocation.Options{Config: &config.Config{Auth: config.AuthConfig{SecretID: "ID", SecretKey: "InstanceId"}}, WatchSignals: context.WithCancel}
	handler := toolHandler(t.Context(), nil, p, opts, &fsguard.Guard{})
	for _, q := range []string{"temporary", "existing instance"} {
		res, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"query":"` + q + `"}`)}})
		if err != nil {
			t.Fatal(err)
		}
		var env struct{ Data []map[string]any }
		if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, match := range env.Data {
			if match["ID"] == nil {
				t.Fatalf("missing ID: %v", match)
			}
			if match["ID"] == "instance.exec" || match["ID"] == "instance.code.run" {
				found++
				if !strings.Contains(match["Summary"].(string), "Requires an existing instance") {
					t.Fatal(match)
				}
			}
		}
		if q == "temporary" && found != 0 || q != "temporary" && found != 2 {
			t.Fatalf("%q: %v", q, env.Data)
		}
	}
	for _, bad := range []bool{false, true} {
		p.Def.Build = func(command.Deps) (command.Runtime, error) {
			return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
				if bad {
					return &command.Result{Data: make(chan int)}, nil
				}
				return &command.Result{Data: map[string]any{"InstanceId": "ID", "ID": "InstanceId"}}, nil
			})}, nil
		}
		res, err := toolHandler(t.Context(), nil, p, opts, nil)(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}})
		if bad {
			if err == nil || res != nil {
				t.Fatal("unencodable data reported success")
			}
		} else if err != nil || !bytes.Contains(res.StructuredContent.(json.RawMessage), []byte(`"ID":"[REDACTED]","InstanceId":"[REDACTED]"`)) {
			t.Fatalf("%+v %v", res, err)
		}
	}
}

func TestInstallDataTransportOnce(t *testing.T) {
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	installDataTransport()
	first := http.DefaultTransport
	installDataTransport()
	if first != http.DefaultTransport || first.(*dataTransport).base != original {
		t.Fatal("nested data transport")
	}
}

type compressedResponse struct {
	closed bool
}

func (b *compressedResponse) Read([]byte) (int, error) { return 0, errors.New("unexpected read") }
func (b *compressedResponse) Close() error             { b.closed = true; return errors.New("close failed") }
func (b *compressedResponse) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Connect-Content-Encoding": {"gzip"}}, Body: b}, nil
}

func TestCompressedResponseCloseError(t *testing.T) {
	body := &compressedResponse{}
	transport := dataTransport{base: body}
	req, err := http.NewRequestWithContext(context.WithValue(t.Context(), callKey{}, transfer{}), http.MethodGet, "https://example.test/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Access-Token", "test")
	if _, err := transport.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "compressed") || !body.closed {
		t.Fatalf("closed=%v error=%v", body.closed, err)
	}
}

func TestOptInCreateLostResponse(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		const inspect = "Creation may have succeeded. Inspect the remote state before retrying."
		for _, tc := range []struct {
			id, token string
			retryable bool
			hint      string
		}{
			{"deployment.create", "", false, inspect},
			{"session.create", "", false, inspect},
			{"tool.create", "", false, "Creation may have succeeded. Check the remote state before retrying. Set a stable client_token for future requests."},
			{"tool.create", "stable-token", true, "Creation may have succeeded. Retry with the same client_token."},
		} {
			p := core(t, Options{Include: []string{tc.id}})[0]
			t.Run(tc.id+"/WAIT_TIMEOUT/"+tc.token, func(t *testing.T) {
				f := &output.Failure{Code: "WAIT_TIMEOUT", Retryable: true, Fix: "Retry the request."}
				toolAdvice(p, tc.token, f)
				adjustRetry(p, tc.token, f)
				if f.Retryable || f.Fix != "" || !strings.Contains(f.Hint, "remote state") {
					t.Fatalf("unsafe wait timeout: %+v", f)
				}
			})
			for _, code := range []string{"NETWORK_ERROR", "ClientError.NetworkError", "TIMEOUT", "CANCELED"} {
				t.Run(tc.id+"/"+code+"/"+tc.token, func(t *testing.T) {
					f := &output.Failure{Code: code, Retryable: true, Fix: "Retry the request."}
					toolAdvice(p, tc.token, f)
					adjustRetry(p, tc.token, f)
					if f.Retryable != tc.retryable || f.Fix != "" || f.Hint != tc.hint {
						t.Fatalf("unexpected retry advice: %+v", f)
					}
				})
			}
		}
	})
}

func TestCreateLostResponse(t *testing.T) {
	withCreatePlan(t, func(t *testing.T, p adapter.Plan, listHint, _ string) {
		for _, token := range []string{"", "stable-token"} {
			for _, code := range []string{"CANCELED", "TIMEOUT", "NETWORK_ERROR"} {
				t.Run(code+"/"+token, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						calls := 0
						opts := invocation.Options{Config: &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}}, WatchSignals: context.WithCancel, Override: func(d *command.Deps) {
							d.ControlPlane.(*controlplane.SDK).RawSender = func(ctx context.Context, action, _ string, payload []byte) ([]byte, error) {
								calls++
								var req struct{ ClientToken string }
								if action != "StartSandboxInstance" || json.Unmarshal(payload, &req) != nil || req.ClientToken != token {
									t.Fatalf("unexpected %s: %s", action, payload)
								}
								switch code {
								case "CANCELED":
									cancel()
								case "TIMEOUT":
									<-ctx.Done()
								}
								return nil, &net.OpError{Op: "read", Net: "tcp", Err: io.ErrUnexpectedEOF}
							}
						}}
						args := map[string]string{"tool_id": "sdt-1"}
						if token != "" {
							args["client_token"] = token
						}
						raw, _ := json.Marshal(args)
						handler := toolHandler(ctx, nil, p, opts, nil)
						res, err := handler(ctx, &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}})
						if err != nil || !res.IsError || calls != 1 {
							t.Fatalf("calls=%d result=%v err=%v", calls, res, err)
						}
						var env output.Envelope
						if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
							t.Fatal(err)
						}
						want := listHint
						if token != "" {
							want = "same client_token"
						}
						f := env.Failure
						if f.Code != code || f.Retryable != (token != "") || f.Fix != "" || !strings.Contains(f.Hint, want) || strings.Contains(f.Hint, "--client-token") ||
							listHint == "CLI or console" && strings.Contains(f.Hint, "agr_instance_list") {
							t.Fatalf("unsafe retry: %+v", f)
						}
					})
				})
			}
		}
	})
}

func TestToolErrorsRedactedOnceBeforeEffects(t *testing.T) {
	const auth = "AuthFailure.SignatureFailure"
	for _, tc := range []struct {
		name, code, wantCode string
		cancel, resultCause  bool
	}{
		{"auth", auth, auth, false, false},
		{"auth-canceled", auth, auth, true, false},
		{"auth-result-cause", auth, auth, false, true},
		{"transport-canceled", "ClientError.NetworkError", "CANCELED", true, false},
	} {
		for _, id := range []struct{ raw, want string }{
			{"req-REDA", "req-[REDACTED]"},
			{"GetTools", "Get[REDACTED]"},
		} {
			t.Run(tc.name+"/"+id.raw, func(t *testing.T) {
				parent, cancel := context.WithCancel(t.Context())
				defer cancel()
				p := core(t, Options{Include: []string{"instance.create"}})[0]
				p.Def.Build = func(command.Deps) (command.Runtime, error) {
					return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
						redact.Register(ctx, "REDA")
						redact.Register(ctx, "Tools")
						if tc.cancel {
							cancel()
						}
						err := sdkerrors.NewTencentCloudSDKError(tc.code, "request failed", id.raw)
						if tc.resultCause {
							return &command.Result{Cause: err}, nil
						}
						return nil, err
					})}, nil
				}
				opts := invocation.Options{Config: &config.Config{Auth: config.AuthConfig{SecretKey: "Get"}}, WatchSignals: context.WithCancel}
				handler := toolHandler(t.Context(), nil, p, opts, nil)
				res, err := handler(parent, &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"tool_id":"sdt-1"}`)}})
				if err != nil || !res.IsError {
					t.Fatalf("result=%v err=%v", res, err)
				}
				raw := res.StructuredContent.(json.RawMessage)
				var env output.Envelope
				if err := json.Unmarshal(raw, &env); err != nil {
					t.Fatal(err)
				}
				if f := env.Failure; f == nil || f.Code != tc.wantCode || f.Details["RequestId"] != id.want ||
					strings.Contains(string(raw), id.raw) || strings.Contains(string(raw), "[[REDACTED]CTED]") {
					t.Fatalf("result=%s, want %s with RequestId %q", raw, tc.wantCode, id.want)
				}
			})
		}
	}
}

func TestToolValidationErrorRedactedOnce(t *testing.T) {
	p := core(t, Options{Include: []string{"instance.create"}})[0]
	opts := invocation.Options{
		Config:   &config.Config{Auth: config.AuthConfig{SecretKey: "REDA"}},
		Override: func(*command.Deps) { t.Fatal("invalid input reached invocation") },
	}
	env := callTool(t, p, opts, map[string]any{"tool_id": "sdt-1", "extra-REDA": true})
	if f := env.Failure; f == nil || f.Code != "INVALID_USAGE" || !strings.Contains(f.Message, "extra-[REDACTED]") || strings.Contains(f.Message, "extra-REDA") {
		t.Fatalf("unexpected validation failure: %+v", f)
	}
}

func TestCreateWaitCanceledTransport(t *testing.T) {
	p := core(t, Options{Include: []string{"instance.create"}})[0]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opts := invocation.Options{Config: &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}}, WatchSignals: context.WithCancel, Override: func(d *command.Deps) {
		d.ControlPlane.(*controlplane.SDK).RawSender = func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
			if action == "StartSandboxInstance" {
				return []byte(`{"Response":{"Instance":{"InstanceId":"ins-1","Status":"STARTING"}}}`), nil
			}
			if action != "DescribeSandboxInstanceList" {
				t.Fatalf("unexpected %s", action)
			}
			return nil, &net.OpError{Op: "read", Net: "tcp", Err: io.ErrUnexpectedEOF}
		}
	}}
	// Cancel after the waiter has returned a wrapped transport error, before
	// the adapter classifies the outcome.
	opts.Observer = func(e observe.Event) {
		if e.Phase == observe.Completed {
			cancel()
		}
	}
	env, err := p.Run(ctx, json.RawMessage(`{"tool_id":"sdt-1","wait":true}`), opts, nil)
	if err != nil || env.Failure.Code != "CANCELED" || env.Failure.Details["Operation"] != "DescribeSandboxInstanceList" || env.Data.(map[string]any)["InstanceId"] != "ins-1" || len(env.Meta.Effects) != 1 {
		t.Fatalf("lost canceled creation: %+v err=%v", env.Failure, err)
	}
}

func TestFrameSizePerRequest(t *testing.T) {
	info := &mcp.Implementation{Name: "agr", Version: "test"}
	id, err := jsonrpc.MakeID("probe")
	if err != nil {
		t.Fatal(err)
	}
	req := &mcp.CallToolRequest{ID: id, Params: &mcp.CallToolParamsRaw{Meta: mcp.Meta{mcp.MetaKeyProtocolVersion: perRequestVersion}}}
	result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}
	size, err := frameSize(info, req, result)
	if err != nil || result.GetMeta() != nil {
		t.Fatalf("modified result: %+v err=%v", result, err)
	}
	want := `{"jsonrpc":"2.0","id":"probe","result":{"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"agr","version":"test"}},"content":[{"type":"text","text":"ok"}],"resultType":"complete"}}` + "\n"
	if size != len(want) {
		t.Fatalf("size=%d want=%d", size, len(want))
	}
}

func TestToolFailureAdvice(t *testing.T) {
	for _, tc := range []struct {
		id, code     string
		cause        error
		capacityHint string
	}{
		{"instance.create", "RequestLimitExceeded", sdkerrors.NewTencentCloudSDKError("RequestLimitExceeded", "rate limited", "request"), ""},
		{"instance.create", "ResourceInsufficient", sdkerrors.NewTencentCloudSDKError("ResourceInsufficient", "busy", "request"), "capacity"},
		{"instance.create", "ResourceInsufficient.SubnetIP", sdkerrors.NewTencentCloudSDKError("ResourceInsufficient.SubnetIP", "busy", "request"), "subnet"},
		{"instance.create", "LimitExceeded.Instance", sdkerrors.NewTencentCloudSDKError("LimitExceeded.Instance", "busy", "request"), "quota"},
		{"instance.create", "DNS_ERROR", &net.DNSError{Err: "unavailable"}, ""},
		{"instance.list", "TIMEOUT", context.DeadlineExceeded, ""},
		{"instance.list", "INTERNAL_ERROR", errors.New("unexpected"), ""},
	} {
		p := core(t, Options{Include: []string{tc.id}})[0]
		for _, asResult := range []bool{false, true} {
			p.Def.Build = func(d command.Deps) (command.Runtime, error) {
				return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
					if asResult {
						return &command.Result{Failure: d.Classify(tc.cause).Failure}, nil
					}
					return nil, tc.cause
				})}, nil
			}
			opts := invocation.Options{Config: &config.Config{}, WatchSignals: context.WithCancel}
			handler := toolHandler(t.Context(), nil, p, opts, nil)
			inputs := []string{`{}`}
			if tc.id == "instance.create" {
				inputs = []string{`{"tool_id":"sdt-1"}`, `{"tool_id":"sdt-1","client_token":"stable"}`}
			}
			for _, input := range inputs {
				res, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(input)}})
				if err != nil || !res.IsError {
					t.Fatalf("%s: %v %v", tc.code, res, err)
				}
				var env output.Envelope
				if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
					t.Fatal(err)
				}
				f := env.Failure
				if f == nil || f.Code != tc.code || strings.Contains(f.Hint+f.Fix, "--") || strings.Contains(f.Hint+f.Fix, "agr ") || strings.Contains(f.Hint+f.Fix, "-o ") {
					t.Fatalf("%s result=%t: %+v", tc.code, asResult, f)
				}
				if tc.capacityHint != "" {
					if f.Retryable || f.Kind != output.KindConflict || strings.Contains(f.Hint, "client_token") || !strings.Contains(f.Hint, tc.capacityHint) {
						t.Errorf("%s result=%t: %+v", input, asResult, f)
					}
				} else if tc.id == "instance.create" && (!f.Retryable || !strings.Contains(f.Hint, "client_token") || strings.Contains(f.Hint, "same client_token") != strings.Contains(input, "client_token")) {
					t.Errorf("%s result=%t: %+v", input, asResult, f)
				}
			}
		}
	}
	for _, tc := range []struct {
		id, input, wantHint string
		failure             *output.Failure
	}{
		{"instance.code.run", `{"instance_id":"ins-1","code":"x"}`, "Inspect Data.Error in the tool result.", output.RemoteCodeFailure()},
		{"instance.exec", `{"instance_id":"ins-1","command":["sh"]}`, "Inspect Data.ExitCode, Data.Stdout, and Data.Stderr in the tool result.", output.RemoteCommandFailure()},
	} {
		p := core(t, Options{Include: []string{tc.id}})[0]
		p.Def.Build = func(command.Deps) (command.Runtime, error) {
			return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
				return &command.Result{Failure: tc.failure}, nil
			})}, nil
		}
		handler := toolHandler(t.Context(), nil, p, invocation.Options{Config: &config.Config{}, WatchSignals: context.WithCancel}, nil)
		res, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(tc.input)}})
		if err != nil || !res.IsError {
			t.Fatalf("%s: %v %v", tc.id, res, err)
		}
		var env output.Envelope
		if err := json.Unmarshal(res.StructuredContent.(json.RawMessage), &env); err != nil {
			t.Fatal(err)
		}
		if env.Failure == nil || env.Failure.Hint != tc.wantHint || strings.Contains(env.Failure.Hint+env.Failure.Fix, "-o ") {
			t.Fatalf("%s: got %+v, want hint %q", tc.id, env.Failure, tc.wantHint)
		}
	}
}

func TestToolAdviceWithoutCLI(t *testing.T) {
	for _, tc := range []struct {
		code, hint, fix, want string
	}{
		{"FILE_AUTH_FAILED", "", "Select an existing sandbox account with --user.", "user parameter"},
		{"LOCAL_ERROR", "Check the account. Run agr status.", "agr explain LOCAL_ERROR", "Check the account."},
		{"LOCAL_ERROR", "Run agr status.", "agr explain LOCAL_ERROR", "Check the tool input schema"},
		{"AuthFailure", "Run agr doctor.", "agr explain AuthFailure", "could not authenticate"},
	} {
		f := &output.Failure{Code: tc.code, Hint: tc.hint, Fix: tc.fix}
		toolAdvice(adapter.Plan{}, "", f)
		if f.Fix != "" || !strings.Contains(f.Hint, tc.want) || strings.Contains(f.Hint, "agr ") || strings.Contains(f.Hint, "--") {
			t.Errorf("%s: got %+v, want hint containing %q", tc.code, f, tc.want)
		}
	}
}

func TestToolAdviceHintConditions(t *testing.T) {
	const account = "Pass an existing sandbox account in the user parameter, or verify the sandbox access token."
	for _, tc := range []struct {
		code, hint, fix, want string
	}{
		{"FILE_AUTH_FAILED", "  ", "", account},
		{"FILE_AUTH_FAILED", "Run agr doctor.", "", account},
		{"FILE_AUTH_FAILED", "Check access.", "", "Check access."},
		{"FILE_AUTH_FAILED", "Check access. Run agr doctor.", "Verify account.", "Check access."},
		{"WAIT_TIMEOUT", "Creation succeeded.", "", "Creation succeeded."},
		{"WAIT_TIMEOUT", "", "", ""},
		{"REMOTE_CODE_FAILED", "Use -o json.", "", "Inspect Data.Error in the tool result."},
		{"REMOTE_COMMAND_FAILED", "Use -o json.", "", "Inspect Data.ExitCode, Data.Stdout, and Data.Stderr in the tool result."},
		{"CLIENT_TOKEN_CONFLICT", "Change --client-token.", "", "Use a different client_token only for a new operation."},
		{"LOCAL_FILE_ACCESS_DISABLED", "Use --allow-dir.", "", "Use inline transfer or ask the server operator to authorize a local directory."},
	} {
		f := &output.Failure{Code: tc.code, Hint: tc.hint, Fix: tc.fix}
		toolAdvice(adapter.Plan{}, "", f)
		if f.Hint != tc.want || f.Fix != tc.fix {
			t.Errorf("%s with hint %q: got %+v, want hint %q and fix %q", tc.code, tc.hint, f, tc.want, tc.fix)
		}
	}
	f := &output.Failure{Code: "PARTIAL_DELETE_FAILED", Retryable: true, Hint: "Retry now.", Fix: "Retry."}
	toolAdvice(adapter.Plan{ClientTokenIdempotent: true}, "stable", f)
	if f.Retryable || f.Fix != "" || !strings.Contains(f.Hint, "Data.FailedIds") {
		t.Errorf("unsafe partial deletion advice: %+v", f)
	}
}

func TestToolAdviceCloudRemediation(t *testing.T) {
	for code, want := range map[string]string{
		"LimitExceeded":                            "Release idle instances or request a quota increase.",
		"LimitExceeded.APIKeyQuota":                "Remove unused API keys",
		"LimitExceeded.CPU":                        "reduce CPU requests",
		"LimitExceeded.Deployment":                 "Remove unused deployments",
		"LimitExceeded.Memory":                     "reduce memory requests",
		"LimitExceeded.PausedInstance":             "Resume or remove unused paused instances",
		"LimitExceeded.PreCacheImageCleanupPolicy": "Remove unused policies. Disabled policies also count toward the limit.",
		"LimitExceeded.RecordLabelCount":           "Reduce the number of labels",
		"LimitExceeded.SandboxInstance":            "request a higher instance quota",
		"LimitExceeded.SandboxTool":                "Remove unused tools",
		"LimitExceeded.Volume":                     "Release unused volumes",
		"LimitExceeded.VolumeTemplate":             "Remove unused volume templates",
		"ResourceInsufficient.AllocatableQuota":    "Release unused allocations",
		"ResourceNotFound.SandboxTool":             "Verify the tool ID and region.",
		"ResourceNotFound.SandboxInstance":         "Verify the instance ID and region.",
		"InvalidParameter.ToolId":                  "Copy a valid ToolId",
		"InvalidParameterValue.InstanceID":         "Copy a valid instance ID",
		"FailedOperation.PrecacheFailed":           "verify the image targets linux/amd64",
	} {
		f := command.Deps{}.Classify(sdkerrors.NewTencentCloudSDKError(code, "failed", "request")).Failure
		toolAdvice(adapter.Plan{ClientTokenIdempotent: true}, "", f)
		if f.Fix != "" || !strings.Contains(f.Hint, want) || strings.Contains(f.Hint, "agr ") || strings.Contains(f.Hint, "--") {
			t.Errorf("%s: got %+v, want hint containing %q", code, f, want)
		}
	}
}

func TestToolAdviceCreateRetry(t *testing.T) {
	createPlan := adapter.Plan{ClientTokenIdempotent: true}
	for _, token := range []string{"", "stable"} {
		f := command.Deps{}.Classify(sdkerrors.NewTencentCloudSDKError("ResourceUnavailable.SandboxTool", "busy", "request")).Failure
		toolAdvice(createPlan, token, f)
		if !strings.HasPrefix(f.Hint, "Inspect StatusReason and use an ACTIVE tool. ") || !strings.Contains(f.Hint, "client_token") ||
			strings.Contains(f.Hint, "same client_token") != (token != "") || strings.Contains(f.Hint, "agr ") || f.Fix != "" {
			t.Errorf("token=%q: %+v", token, f)
		}
	}
	for _, hint := range []string{"", "Check the tool input schema and server configuration.", "Retry with exponential backoff up to three times. If the failure persists, contact support with the RequestId."} {
		f := &output.Failure{Code: "InternalError", Hint: hint, Retryable: true}
		toolAdvice(createPlan, "stable", f)
		if f.Hint != "Retry with the same client_token to prevent duplicate creation." {
			t.Errorf("generic hint %q: %+v", hint, f)
		}
	}
}

func TestDataTransportUnauthorizedTokenCache(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, wantToken string
	}{
		{"missing user", "/files", "invalid username: 'user'\n", "cached"},
		{"missing user JSON", "/files", `{"message":"error looking up user 'user': user: unknown user user"}`, "cached"},
		{"rejected", "/files", "token expired", "fresh"},
		{"long rejection", "/files", "token rejected: " + strings.Repeat("x", 8<<10), "fresh"},
		{"other endpoint", "/execute", "invalid username: 'user'", "fresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			source := sandbox.NewMemoryTokens(t.Context())
			key := sandbox.TokenKey{Instance: "ins-1"}
			getToken := func(value string) string {
				token, err := source.Token(t.Context(), key, func(context.Context) (string, error) { return value, nil })
				if err != nil {
					t.Fatal(err)
				}
				return token
			}
			ctx := context.WithValue(t.Context(), callKey{}, transfer{key: key, source: source})
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-Access-Token", getToken("cached"))
			transport := dataTransport{base: server.Client().Transport}
			resp, err := transport.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil || string(body) != tc.body {
				t.Fatalf("body changed: got %d bytes, want %d, err=%v", len(body), len(tc.body), err)
			}
			if got := getToken("fresh"); got != tc.wantToken {
				t.Errorf("token=%q, want %q", got, tc.wantToken)
			}
		})
	}
}

func TestDataTransportRedirectAndUnauthorized(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/other", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	client := &http.Client{Transport: &dataTransport{base: server.Client().Transport}}
	get := func(path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(context.WithValue(t.Context(), callKey{}, transfer{}), http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Access-Token", "test")
		return client.Do(req)
	}
	if resp, err := get("/redirect"); err == nil || !strings.Contains(err.Error(), "sandbox redirects are disabled") || calls.Load() != 1 {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Fatalf("redirect calls=%d err=%v", calls.Load(), err)
	}
	resp, err := get("/unauthorized")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatal(resp.Status)
	}
}

func TestSearchSelectable(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		for _, readOnly := range []bool{false, true} {
			ps := core(t, Options{ReadOnly: readOnly})
			env, err := ps[len(ps)-1].Run(t.Context(), nil, invocation.Options{Config: &config.Config{}, WatchSignals: context.WithCancel}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if env.Failure != nil {
				t.Fatal(env.Failure)
			}
			found := map[string]bool{}
			for _, item := range env.Data.([]map[string]any) {
				id := item["ID"].(string)
				read := item["ReadOnly"].(bool)
				if len(item) != 3 || item["Summary"] == nil || readOnly && !read {
					t.Errorf("invalid search entry %v", item)
				}
				found[id] = read
			}
			for d := range testRegistry(t).All() {
				got, ok := found[d.Spec.ID]
				want := policy.Classify(d) != policy.AlwaysDenied && (!readOnly || policy.ReadOnly(d))
				if ok != want || ok && got != policy.ReadOnly(d) {
					t.Errorf("search %s readOnly=%v: found=%t read=%t", d.Spec.ID, readOnly, ok, got)
				}
			}
		}
	})
}

func TestMCPIdentityUpdateEmptyTags(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		p := core(t, Options{Include: []string{"identity.update"}})[0]
		opts := mockOptions(func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
			t.Fatalf("invalid input reached %s", action)
			return nil, nil
		})
		for _, tc := range []struct {
			args map[string]any
			code string
		}{
			{map[string]any{"tags": []string{}}, "INVALID_USAGE"},
			{map[string]any{"tags": []string{""}}, "INVALID_USAGE"},
			{map[string]any{"workload_identity_id": "wi-1", "tags": []string{}, "unknown_field": 123}, "INVALID_USAGE"},
			{map[string]any{"workload_identity_id": "wi-1", "tags": []string{}}, "INVALID_USAGE"},
			{map[string]any{"workload_identity_id": "wi-1", "tags": []string{""}}, "INVALID_TAG"},
		} {
			if env := callTool(t, p, opts, tc.args); env.Failure == nil || env.Failure.Code != tc.code {
				t.Errorf("args %#v: failure=%+v, want %s", tc.args, env.Failure, tc.code)
			}
		}
	})
}

func TestMCPIdentityTagValidation(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		for _, tc := range []struct {
			id, action string
			base       map[string]any
		}{
			{"identity.update", "UpdateWorkloadIdentity", map[string]any{"workload_identity_id": "wi-review"}},
			{"identity.create", "CreateWorkloadIdentity", map[string]any{"name": "wi-review"}},
		} {
			t.Run(tc.id, func(t *testing.T) {
				p := core(t, Options{Include: []string{tc.id}})[0]
				calls := 0
				var gotTags []map[string]string
				opts := mockOptions(func(_ context.Context, action, _ string, payload []byte) ([]byte, error) {
					calls++
					if action != tc.action {
						t.Fatalf("unexpected action %s", action)
					}
					var req struct{ Tags []map[string]string }
					if err := json.Unmarshal(payload, &req); err != nil {
						t.Fatal(err)
					}
					gotTags = req.Tags
					return []byte(`{"Response":{"WorkloadIdentityId":"wi-review"}}`), nil
				})
				bad := maps.Clone(tc.base)
				for _, test := range []struct {
					tags []string
					code string
				}{
					{[]string{"env=prod", "team:runtime"}, "INVALID_TAG"},
					{[]string{"=missing-key"}, "INVALID_TAG"},
					{[]string{"  =missing"}, "INVALID_TAG"},
					{[]string{}, "INVALID_USAGE"},
					{[]string{"novalue"}, "INVALID_TAG"},
					{[]string{""}, "INVALID_TAG"},
					{[]string{"", "env=prod"}, "INVALID_TAG"},
					{[]string{"env=prod", " env =test"}, "DUPLICATE_TAG"},
				} {
					bad["tags"] = test.tags
					if env := callTool(t, p, opts, bad); env.Failure == nil || env.Failure.Code != test.code || calls != 0 {
						t.Errorf("tags %q: calls=%d failure=%+v, want %s", test.tags, calls, env.Failure, test.code)
					}
				}
				good := maps.Clone(tc.base)
				good["tags"] = []string{"env=prod", "team=runtime=2026"}
				if env := callTool(t, p, opts, good); env.Failure != nil || calls != 1 {
					t.Fatalf("valid tags: calls=%d failure=%+v", calls, env.Failure)
				}
				want := []map[string]string{{"Key": "env", "Value": "prod"}, {"Key": "team", "Value": "runtime=2026"}}
				if len(gotTags) != len(want) || gotTags[0]["Key"] != want[0]["Key"] || gotTags[0]["Value"] != want[0]["Value"] ||
					gotTags[1]["Key"] != want[1]["Key"] || gotTags[1]["Value"] != want[1]["Value"] {
					t.Fatalf("tags = %#v, want %#v", gotTags, want)
				}
			})
		}
	})
}

func TestMCPToolDeletePartialWaitHint(t *testing.T) {
	p := core(t, Options{Include: []string{"tool.delete"}})[0]
	synctest.Test(t, func(t *testing.T) {
		opts := mockOptions(func(ctx context.Context, action, _ string, payload []byte) ([]byte, error) {
			var req struct {
				ToolId  string
				ToolIds []string
			}
			_ = json.Unmarshal(payload, &req)
			switch action {
			case "DeleteSandboxTool":
				if req.ToolId == "sdt-accepted" {
					return []byte(`{"Response":{"RequestId":"req-del"}}`), nil
				}
				return nil, sdkerrors.NewTencentCloudSDKError("FailedOperation.Conflict", "tool busy", "")
			case "DescribeSandboxToolList":
				<-ctx.Done()
				return nil, ctx.Err()
			default:
				t.Fatalf("unexpected action %s", action)
				return nil, nil
			}
		})
		env := callTool(t, p, opts, map[string]any{"tool_id": []string{"sdt-accepted", "sdt-rejected"}, "confirm": true, "wait": true})
		f := env.Failure
		if env.Status != "partial" || f == nil || f.Code != "PARTIAL_DELETE_FAILED" || f.Retryable || f.Fix != "" ||
			strings.Contains(f.Hint, "retry failed tool IDs") || !strings.Contains(f.Hint, "check remote resource status") {
			t.Fatalf("unexpected partial delete response: status=%s failure=%+v", env.Status, f)
		}
	})
}

func mockOptions(send controlplane.RawAPISender) invocation.Options {
	return invocation.Options{
		Config:       &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}},
		Globals:      command.Globals{IsJSON: true, NonInteractive: true},
		WatchSignals: context.WithCancel,
		Override: func(d *command.Deps) {
			d.ControlPlane.(*controlplane.SDK).RawSender = send
			d.Sandbox = func(ctx context.Context, id string) (*sandbox.Clients, error) {
				_, err := send(ctx, "sandbox", "", []byte(id))
				return nil, err
			}
		},
	}
}

func TestMCPIdentityFilterValidation(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		p := core(t, Options{Include: []string{"identity.list"}})[0]
		calls := 0
		opts := mockOptions(func(_ context.Context, action, _ string, payload []byte) ([]byte, error) {
			calls++
			var req struct {
				Filters []struct {
					Name   string
					Values []string
				}
			}
			if err := json.Unmarshal(payload, &req); err != nil {
				t.Fatal(err)
			}
			if action != "DescribeWorkloadIdentityList" || len(req.Filters) != 3 ||
				req.Filters[0].Name != "tag-key" || !slices.Equal(req.Filters[0].Values, []string{"env"}) ||
				req.Filters[1].Name != "k" || !slices.Equal(req.Filters[1].Values, []string{"a=b"}) ||
				req.Filters[2].Name != "tag:env" || !slices.Equal(req.Filters[2].Values, []string{""}) {
				t.Fatalf("unexpected %s filters: %+v", action, req.Filters)
			}
			return []byte(`{"Response":{"WorkloadIdentitySet":[]}}`), nil
		})
		for _, filters := range [][]string{{}, {""}, {"tag-key:env"}, {"=AKSK"}, {"tag-key=env", "  =missing"}} {
			env := callTool(t, p, opts, map[string]any{"filter": filters})
			want := "INVALID_FILTER"
			if len(filters) == 0 {
				want = "INVALID_USAGE"
			}
			if env.Failure == nil || env.Failure.Code != want || calls != 0 {
				t.Fatalf("invalid filters %q: calls=%d failure=%+v", filters, calls, env.Failure)
			}
		}
		env := callTool(t, p, opts, map[string]any{"filter": []string{"tag-key=env", "k=a=b", "tag:env="}})
		if env.Failure != nil || calls != 1 {
			t.Fatalf("valid filters: calls=%d failure=%+v", calls, env.Failure)
		}
	})
}

func TestMCPListToolsStringHints(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		fields := map[string]string{
			"tool.create":                 "tool-type",
			"gpu.resource.list":           "state",
			"pre-cache-image-task.create": "idle-ttl",
		}
		if apimeta.ActiveChannel() == apimeta.Preview {
			fields["model-provider.list"] = "type"
			fields["harness.tool.list"] = "type"
		}
		ctx := t.Context()
		info := &mcp.Implementation{Name: "agr-test", Version: "1"}
		server := mcp.NewServer(info, nil)
		plans := core(t, Options{Include: slices.Sorted(maps.Keys(fields))})
		for _, p := range plans {
			server.AddTool(p.Tool, toolHandler(ctx, info, p, invocation.Options{}, nil))
		}
		st, ct := mcp.NewInMemoryTransports()
		ss, err := server.Connect(ctx, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ss.Close() }()
		cs, err := mcp.NewClient(info, nil).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cs.Close() }()
		list, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range plans {
			name := p.Tool.Name
			i := slices.IndexFunc(list.Tools, func(tool *mcp.Tool) bool { return tool.Name == name })
			if i < 0 {
				t.Fatalf("missing %s", name)
			}
			flag := fields[p.Def.Spec.ID]
			j := slices.IndexFunc(p.Def.Spec.Flags, func(f command.FlagSpec) bool { return f.Name == flag })
			if j < 0 || len(p.Def.Spec.Flags[j].Values) == 0 {
				t.Fatalf("missing source values for %s.%s", name, flag)
			}
			props := list.Tools[i].InputSchema.(map[string]any)["properties"].(map[string]any)
			prop := props[propertyName(flag)].(map[string]any)
			if prop["type"] != "string" || prop["enum"] != nil {
				t.Errorf("unexpected constraint for %s.%s: %v", name, flag, prop)
			}
			for _, value := range p.Def.Spec.Flags[j].Values {
				if !strings.Contains(prop["description"].(string), value) {
					t.Errorf("%s.%s missing hint %q", name, flag, value)
				}
			}
		}
	})
}

func TestMCPToolAdvice(t *testing.T) {
	for code, want := range map[string]string{
		"WAIT_TIMEOUT":   "still be running",
		"WAIT_FAILED":    "LastStatus",
		"WAIT_PREEMPTED": "current status",
		"ResourceInUse":  "references",
	} {
		f := &output.Failure{Code: code, Hint: "Run agr example --help", Fix: "Retry with --wait"}
		toolAdvice(adapter.Plan{}, "", f)
		if !strings.Contains(f.Hint, want) || f.Fix != "" {
			t.Errorf("%s: %+v", code, f)
		}
	}
}
