package invocation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

func TestRunSanitizesDiagnosticFieldsAndPreservesResult(t *testing.T) {
	apimeta.UseChannel(t, apimeta.Preview)
	cfg := &config.Config{Auth: config.AuthConfig{SecretKey: "fixed/key"}}
	raw := &command.Result{
		Data: "unchanged", ExitCode: output.ExitPartialSuccess,
		Failure:  &output.Failure{Code: "INTERNAL_ERROR", Kind: output.KindGenericError, Retryable: true, Message: "fixed/key", Hint: "dynamic-value", Details: map[string]any{"nested": []string{"dynamic-value"}, "Authorization": "credential"}},
		Warnings: []string{"dynamic-value"}, MetaExtra: map[string]any{"url": "fixed%2Fkey", "nested": map[string]string{"item": "dynamic-value"}, "n": int64(9007199254740993)},
	}
	var scope *redact.SecretScope
	def := command.Def{Spec: command.Spec{ID: "probe", Idempotency: "client_token"}, Build: func(d command.Deps) (command.Runtime, error) {
		if d.Config == cfg || d.Config.Auth != cfg.Auth || d.ControlPlane != nil {
			t.Fatal("snapshot or service override ignored")
		}
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
			scope = redact.Scope(ctx)
			redact.Register(ctx, "dynamic-value")
			if req.Stdin != nil || req.CommandID != "probe" {
				t.Fatal("stdin or command ID not isolated")
			}
			return raw, nil
		})}, nil
	}}
	checks := 0
	old := output.FailureCheckForTest
	t.Cleanup(func() { output.FailureCheckForTest = old })
	output.FailureCheckForTest = func(id string, f *output.Failure) {
		if id == "probe" && f.Code == "INTERNAL_ERROR" {
			checks++
		}
	}
	got := Run(t.Context(), def, command.Request{}, Options{Config: cfg, Override: func(d *command.Deps) { d.ControlPlane = nil }})
	env := got.Envelope
	if scope == nil || checks != 1 || got.Result != raw || got.ExitCode != raw.ExitCode || env.Status != "failed" || env.Data != raw.Data || env.Meta.Channel != "preview" || !slices.Contains(env.Warnings, output.PreviewNotice) || !strings.Contains(env.Failure.Hint, "--client-token") {
		t.Fatalf("outcome=%+v envelope=%+v", got, env)
	}
	b, err := json.Marshal(env)
	if err != nil || !strings.Contains(string(b), "9007199254740993") {
		t.Fatalf("metadata: %s err=%v", b, err)
	}
	for _, secret := range []string{"dynamic-value", "fixed/key", "fixed%2Fkey", "credential"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("credential in envelope: %s", b)
		}
	}
	if raw.Warnings[0] != "dynamic-value" || raw.Failure.Hint != "dynamic-value" || raw.MetaExtra["url"] != "fixed%2Fkey" {
		t.Fatal("mutated raw result")
	}
	if redact.New(scope).RedactString("dynamic-value") != "dynamic-value" {
		t.Fatal("leaked scope")
	}
}

func TestRunClassifiesBuildAndHandlerErrors(t *testing.T) {
	for _, buildFails := range []bool{true, false} {
		var scope redact.SecretScope
		def := command.Def{Spec: command.Spec{ID: "probe"}, Build: func(command.Deps) (command.Runtime, error) {
			err := output.NewUsageError("REQUEST_FLAG_CONFLICT", "secret-flag", "fix")
			if buildFails {
				return command.Runtime{}, err
			}
			return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) { return nil, err })}, nil
		}}
		redact.Register(redact.WithScope(t.Context(), &scope), "secret-flag")
		got := Run(t.Context(), def, command.Request{}, Options{Config: &config.Config{}, RedactScope: &scope})
		if got.ExitCode != output.ExitUsage || got.Envelope.Failure.Code != "REQUEST_FLAG_CONFLICT" || got.Envelope.Failure.Message != "[REDACTED]" || redact.New(&scope).RedactString("secret-flag") != "[REDACTED]" {
			t.Fatalf("outcome=%+v failure=%+v", got, got.Envelope.Failure)
		}
		scope.Close()
	}
}

func TestRunDistinguishesPartialAndFailed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result command.Result
		status string
	}{
		{"partial", command.Result{ExitCode: 1, Data: "some"}, "partial"},
		{"no-data", command.Result{ExitCode: 1}, "failed"},
		{"stream", command.Result{ExitCode: 1, StreamDone: true, Data: "some"}, "failed"},
		{"cause", command.Result{ExitCode: 1, Data: "some", Cause: output.NewAuthError("AUTH_FAILED", "sensitive", "")}, "failed"},
		{"partial-failure", command.Result{ExitCode: 1, Data: "some", Failure: &output.Failure{Code: "PARTIAL_DELETE_FAILED", Kind: output.KindPartialSuccess, Message: "sensitive"}}, "partial"},
		{"stream-partial-failure", command.Result{ExitCode: 1, StreamDone: true, Data: "some", Failure: &output.Failure{Code: "PARTIAL_DELETE_FAILED", Kind: output.KindPartialSuccess, Message: "sensitive"}}, "failed"},
		{"failure", command.Result{ExitCode: 1, Data: "some", Failure: &output.Failure{Code: "REMOTE_COMMAND_FAILED", Kind: output.KindRemoteExecFailed, Message: "sensitive"}}, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := command.Def{Spec: command.Spec{ID: "probe"}, Build: func(command.Deps) (command.Runtime, error) {
				return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) { return &tc.result, nil })}, nil
			}}
			got := Run(t.Context(), def, command.Request{}, Options{Config: &config.Config{Auth: config.AuthConfig{SecretKey: "sensitive"}}})
			if got.Envelope.Status != tc.status {
				t.Fatalf("got %+v", got.Envelope)
			}
			if tc.result.Failure != nil || tc.result.Cause != nil {
				if f := got.Envelope.Failure; f == nil || f.Message != "[REDACTED]" {
					t.Fatalf("missing sanitized failure: %+v", f)
				}
			}
		})
	}
}

func TestInvocationDiagnosticBoundaries(t *testing.T) {
	const token = "prefix-private-suffix"
	for _, entry := range []string{"execute", "run"} {
		for _, mode := range []string{"error", "cause", "classified"} {
			t.Run(entry+"/"+mode, func(t *testing.T) {
				var scope redact.SecretScope
				defer scope.Close()
				ctx := redact.WithScope(t.Context(), &scope)
				raw := output.NewAuthError("AUTH_FAILED", "rejected "+token, "")
				wrapped := fmt.Errorf("auth: %w", raw)
				def := command.Def{Spec: command.Spec{ID: "probe"}, Build: func(d command.Deps) (command.Runtime, error) {
					return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
						if d.RedactScope != &scope || redact.Scope(ctx) != &scope {
							t.Fatal("did not borrow the context scope")
						}
						redact.Register(ctx, token)
						if mode == "error" {
							return nil, wrapped
						}
						result := &command.Result{Cause: wrapped, ExitCode: output.ExitAuthOrPermission}
						if mode == "classified" {
							result.Failure = d.Classify(wrapped).Failure
						}
						return result, nil
					})}, nil
				}}
				calls := 0
				opts := Options{Globals: command.Globals{Token: "prefix-"}, Override: func(d *command.Deps) {
					d.ClassifyError = func(err error) *output.CLIError {
						calls++
						return output.ClassifyError(err)
					}
				}}
				if entry == "execute" {
					result, err := Execute(ctx, def, opts, func() (command.Request, error) { return command.Request{}, nil })
					if mode != "error" {
						if err != nil || result == nil {
							t.Fatalf("expected result, got %v", err)
						}
						err = result.Cause
					}
					if err == nil || err.Error() != "rejected [REDACTED]" || errors.Unwrap(err) != nil {
						t.Errorf("unsafe error: %v", err)
					}
				} else {
					got := Run(ctx, def, command.Request{}, opts)
					if got.ExitCode != output.ExitAuthOrPermission || got.Envelope.Failure.Message != "rejected [REDACTED]" {
						t.Errorf("unexpected outcome: %+v", got.Envelope)
					}
					if mode != "error" && got.Result.Cause != wrapped {
						t.Error("lost handler-owned cause")
					}
				}
				if calls != 1 || raw.Failure.Message != "rejected "+token || redact.New(&scope).RedactString(token) != "[REDACTED]" {
					t.Error("reclassified the error, modified its source, or closed a borrowed scope")
				}
			})
		}
	}
}

func TestOnlyExecuteAndRenderUsesRuntimeRenderer(t *testing.T) {
	calls := 0
	def := command.Def{Build: func(command.Deps) (command.Runtime, error) {
		return command.Runtime{
			Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
				return &command.Result{}, nil
			}),
			Renderer: command.RendererFunc(func(context.Context, *command.Result) error {
				calls++
				return nil
			}),
		}, nil
	}}
	request := func() (command.Request, error) { return command.Request{}, nil }
	if _, err := Execute(t.Context(), def, Options{}, request); err != nil {
		t.Fatal(err)
	}
	if got := Run(t.Context(), def, command.Request{}, Options{}); got.ExitCode != 0 || calls != 0 {
		t.Fatalf("unexpected result or rendering: exit=%d calls=%d", got.ExitCode, calls)
	}
	if _, err := ExecuteAndRender(t.Context(), def, Options{}, request, nil); err != nil || calls != 1 {
		t.Fatalf("runtime renderer without fallback: err=%v calls=%d", err, calls)
	}
}

func TestExecutePreserveCauseControlsErrorChain(t *testing.T) {
	const token = "preserve-cause-dynamic-token"
	raw := output.NewAuthError("AUTH_FAILED", "rejected "+token, "")
	wrapped := fmt.Errorf("invoke: %w", raw)
	def := command.Def{Spec: command.Spec{ID: "probe"}, Build: func(command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
			redact.Register(ctx, token)
			return nil, wrapped
		})}, nil
	}}
	for _, preserve := range []bool{true, false} {
		t.Run(fmt.Sprintf("preserve=%t", preserve), func(t *testing.T) {
			result, err := Execute(t.Context(), def, Options{PreserveCause: preserve, Config: &config.Config{}}, func() (command.Request, error) {
				return command.Request{}, nil
			})
			if preserve {
				if err != wrapped || errors.Unwrap(err) != raw {
					t.Fatalf("expected preserved chain: %v", err)
				}
			} else {
				if err == nil || err.Error() != "rejected [REDACTED]" || errors.Unwrap(err) != nil {
					t.Fatalf("expected sanitized leaf error: %v", err)
				}
			}
			if result != nil {
				t.Fatal("unexpected result on handler error")
			}
		})
	}
}

func TestRunFailureFallbacks(t *testing.T) {
	const token = "invocation-fallback-token"
	shared := output.NewAuthError("AUTH_FAILED", "rejected "+token, "")
	shared.ExitCode = output.ExitUsage // A custom classifier can override the kind.
	for _, tc := range []struct {
		name string
		raw  *command.Result
		err  error
		want int
	}{
		{"error", nil, shared, output.ExitUsage},
		{"cause", &command.Result{Cause: shared}, nil, output.ExitUsage},
		{"failure", &command.Result{Failure: shared.Failure}, nil, output.ExitAuthOrPermission},
		{"explicit", &command.Result{Cause: shared, ExitCode: output.ExitGenericError}, nil, output.ExitGenericError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := command.Def{Spec: command.Spec{ID: "probe"}, Build: func(command.Deps) (command.Runtime, error) {
				return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) { return tc.raw, tc.err })}, nil
			}}
			opts := Options{Config: &config.Config{}, Globals: command.Globals{Token: token}, Override: func(d *command.Deps) {
				d.ClassifyError = func(error) *output.CLIError { return shared }
			}}
			got := Run(t.Context(), def, command.Request{}, opts)
			if got.ExitCode != tc.want || got.Envelope.Status != "failed" || got.Result != tc.raw {
				t.Errorf("outcome=%+v, want exit %d and original result", got, tc.want)
			}
			if f := got.Envelope.Failure; f == nil || f.Message != "rejected [REDACTED]" || f.Fix == "" || shared.Failure.Fix != "" || shared.Failure.Message != "rejected "+token {
				t.Error("expected a sanitized failure and fix without changing the shared error")
			}
		})
	}
}
