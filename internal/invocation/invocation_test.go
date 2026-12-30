package invocation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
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
			err := output.NewError(failure.RequestFlagConflict, "secret-flag", "fix")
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
		{"cause", command.Result{ExitCode: 1, Data: "some", Cause: output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "sensitive"})}, "failed"},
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
				raw := output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "rejected " + token})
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
	raw := output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "rejected " + token})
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
	shared := output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "rejected " + token})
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

func mutationDef(raw *command.Result, err error) command.Def {
	return command.Def{
		Spec: command.Spec{ID: "instance.create", Idempotency: "client_token"},
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
				return raw, err
			})}, nil
		},
	}
}

func TestConfirmedEffectOutcome(t *testing.T) {
	for _, preserve := range []bool{false, true} {
		t.Run(fmt.Sprintf("preserve=%t", preserve), func(t *testing.T) {
			raw := &command.Result{
				Data: "ins-1", Effects: []output.Effect{{Kind: "create", Resource: "instance", Id: "ins-1"}},
				Warnings: []string{"warning REDA"}, MetaExtra: map[string]any{"url": "REDA"},
				Text: func(io.Writer) {}, TextErr: func(io.Writer) error { return nil },
			}
			shared := &output.CLIError{Failure: &output.Failure{
				Kind: output.KindNetwork, Code: "NETWORK_ERROR", Retryable: true,
				Message: "failed REDA", Details: map[string]any{"Operation": "REDA"},
				Hint: "Retry with --client-token", Fix: "agr doctor",
			}}
			opts := Options{PreserveCause: preserve, Globals: command.Globals{Token: "REDA"}, Override: func(d *command.Deps) {
				d.ClassifyError = func(error) *output.CLIError { return shared }
			}}
			cause := errors.New("raw REDA")
			def := mutationDef(raw, cause)
			result, err := Execute(t.Context(), def, opts, func() (command.Request, error) { return command.Request{}, nil })
			if err != nil || result == nil || result.Text != nil || result.TextErr != nil || result.ExitCode != output.ExitNetwork {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if preserve {
				if !errors.Is(result.Cause, cause) {
					t.Fatalf("missing original cause: %v", result.Cause)
				}
			} else {
				var clean *output.CLIError
				if !errors.As(result.Cause, &clean) || clean.Failure != result.Failure || clean.ExitCode != result.ExitCode || errors.Unwrap(clean) != nil {
					t.Fatalf("unexpected embedded cause: %#v", result.Cause)
				}
			}
			got := Run(t.Context(), def, command.Request{}, opts)
			if got.Result != raw || got.ExitCode != result.ExitCode {
				t.Fatalf("outcome=%+v", got)
			}
			for _, env := range []*output.Envelope{BuildEnvelope(def, result, 0), got.Envelope} {
				if env.Status != "failed" || env.Data != raw.Data || !slices.Equal(env.Meta.Effects, raw.Effects) ||
					!slices.Contains(env.Warnings, "warning [REDACTED]") || env.Meta.Extra["url"] != "[REDACTED]" {
					t.Fatalf("lost mutation or diagnostics: %+v meta=%+v", env, env.Meta)
				}
				f := env.Failure
				if f == nil || f.Code != "NETWORK_ERROR" || f.Retryable || f.Message != "failed [REDACTED]" || f.Details["Operation"] != "[REDACTED]" ||
					f.Fix != "" || f.Hint != "The operation was accepted. Inspect Meta.Effects or the returned resource ID and check the remote state before retrying." {
					t.Fatalf("unsafe failure: %+v", f)
				}
			}
			if raw.Text == nil || raw.TextErr == nil || raw.Failure != nil || raw.Cause != nil || raw.ExitCode != 0 || raw.Warnings[0] != "warning REDA" || raw.MetaExtra["url"] != "REDA" ||
				!shared.Failure.Retryable || shared.Failure.Fix != "agr doctor" || shared.Failure.Details["Operation"] != "REDA" {
				t.Fatal("modified handler or classifier owned data")
			}
		})
	}
}

func TestConfirmedEffectRedaction(t *testing.T) {
	for _, tc := range []struct {
		name, secret string
		dynamic      bool
	}{
		{"configured", "dep-1", false},
		{"registered", "dep-1", true},
		{"non-idempotent", "REDA", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := output.Effect{Kind: tc.secret, Resource: tc.secret, Id: tc.secret}
			raw := &command.Result{Effects: []output.Effect{original}}
			opts := Options{Config: &config.Config{}}
			if !tc.dynamic {
				opts.Config.Auth.SecretKey = tc.secret
			}
			def := command.Def{Spec: command.Spec{ID: "deployment.delete"}, Build: func(command.Deps) (command.Runtime, error) {
				return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
					if tc.dynamic {
						redact.Register(ctx, tc.secret)
					}
					return raw, output.NewCLIError(&output.Failure{Code: "WAIT_TIMEOUT", Kind: output.KindTimeout})
				})}, nil
			}}
			result, err := Execute(t.Context(), def, opts, func() (command.Request, error) { return command.Request{}, nil })
			if err != nil || result == nil {
				t.Fatalf("Execute: %+v, %v", result, err)
			}
			outcome := Run(t.Context(), def, command.Request{}, opts)
			want := []output.Effect{{Kind: "[REDACTED]", Resource: "[REDACTED]", Id: "[REDACTED]"}}
			for _, env := range []*output.Envelope{BuildEnvelope(def, result, 0), outcome.Envelope} {
				if env.Status != "failed" || env.Meta == nil || !slices.Equal(env.Meta.Effects, want) {
					t.Fatalf("unexpected confirmed effects: %+v", env.Meta)
				}
				env.Meta.Effects[0].Id = "changed"
				if raw.Effects[0] != original {
					t.Fatalf("modified or aliased handler effects: %+v", raw.Effects)
				}
			}
		})
	}
}

func TestConfirmedEffectCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		code, kind, want string
	}{
		{"DNS_ERROR", output.KindNetwork, "CANCELED"},
		{"NETWORK_ERROR", output.KindGenericError, "CANCELED"},
		{"ClientError.NetworkError", output.KindGenericError, "CANCELED"},
		{"WAIT_TIMEOUT", output.KindTimeout, "WAIT_TIMEOUT"},
		{"WAIT_FAILED", output.KindGenericError, "WAIT_FAILED"},
		{"WAIT_PREEMPTED", output.KindConflict, "WAIT_PREEMPTED"},
		{"AuthFailure.SignatureFailure", output.KindAuthOrPermission, "AuthFailure.SignatureFailure"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			raw := &command.Result{Effects: []output.Effect{{Kind: "create", Resource: "instance", Id: "ins-1"}}}
			const hint = "Inspect the resource with agr instance get ins-1."
			shared := &output.CLIError{Failure: &output.Failure{
				Code: tc.code, Kind: tc.kind, Retryable: true, Hint: hint,
				Details: map[string]any{"Operation": "GetInstance", "ResourceId": "REDA"},
			}}
			cause := errors.New("classified by override")
			opts := Options{Globals: command.Globals{Token: "REDA"}, Override: func(d *command.Deps) {
				d.ClassifyError = func(err error) *output.CLIError {
					if errors.Is(err, cause) {
						return shared
					}
					return nil
				}
			}}
			def := mutationDef(raw, cause)
			result, err := Execute(ctx, def, opts, func() (command.Request, error) { return command.Request{}, nil })
			if err != nil || result == nil {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			out := Run(ctx, def, command.Request{}, opts)
			for _, f := range []*output.Failure{result.Failure, out.Envelope.Failure} {
				if f == nil || f.Code != tc.want || f.Retryable || f.Details["Operation"] != "GetInstance" || f.Details["ResourceId"] != "[REDACTED]" {
					t.Fatalf("unexpected classification: %+v", f)
				}
				if strings.HasPrefix(tc.code, "WAIT_") && f.Hint != hint {
					t.Fatalf("lost waiter hint: %+v", f)
				}
			}
			if result.ExitCode != output.ExitCodeForKind(result.Failure.Kind) || out.ExitCode != result.ExitCode || shared.Failure.Fix != "" {
				t.Fatalf("exit=%d outcome=%+v shared=%+v", result.ExitCode, out, shared.Failure)
			}
		})
	}
}

func TestConfirmedEffectNormalizationExclusions(t *testing.T) {
	effects := []output.Effect{{Kind: "delete", Resource: "instance", Id: "ins-1"}}
	for _, raw := range []*command.Result{
		nil,
		{Data: "unconfirmed"},
		{Effects: effects, StreamDone: true},
		{Effects: effects, Failure: &output.Failure{Code: "PARTIAL_DELETE_FAILED", Kind: output.KindPartialSuccess}},
	} {
		cause := output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "unhandled REDA"})
		def := mutationDef(raw, cause)
		opts := Options{Globals: command.Globals{Token: "REDA"}}
		result, err := Execute(t.Context(), def, opts, func() (command.Request, error) { return command.Request{}, nil })
		if err == nil || err.Error() != "unhandled [REDACTED]" || result != nil && (raw == nil || len(raw.Effects) == 0) {
			t.Fatalf("raw=%+v result=%+v err=%v", raw, result, err)
		}
		if raw != nil && len(raw.Effects) > 0 && (result == nil || result.StreamDone != raw.StreamDone || raw.Failure != nil && result.Failure.Code != raw.Failure.Code) {
			t.Fatalf("changed handler outcome: %+v", result)
		}
		got := Run(t.Context(), def, command.Request{}, opts)
		if got.Result != raw || got.Envelope.Failure.Message != "unhandled [REDACTED]" || got.Envelope.Data != nil || len(got.Envelope.Meta.Effects) != 0 {
			t.Fatalf("unexpected normalization: %+v", got.Envelope)
		}
	}
}

func TestExecuteAndRenderPreservesCommandFailure(t *testing.T) {
	raw := &command.Result{Effects: []output.Effect{{Kind: "create", Resource: "instance", Id: "ins-1"}}}
	cause := &output.CLIError{Failure: &output.Failure{Code: "WAIT_FAILED", Kind: output.KindGenericError}, ExitCode: 17}
	rendered := false
	renderer := command.RendererFunc(func(context.Context, *command.Result) error {
		rendered = true
		return io.ErrClosedPipe
	})
	result, err := ExecuteAndRender(t.Context(), mutationDef(raw, cause), Options{}, func() (command.Request, error) {
		return command.Request{}, nil
	}, renderer)
	if !rendered || err != nil || result.Failure.Code != "WAIT_FAILED" || result.ExitCode != cause.ExitCode {
		t.Fatalf("rendered=%t result=%+v err=%v", rendered, result, err)
	}
}
