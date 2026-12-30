package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// Install a registry leaf in withFreshCLI's isolated process. Repeated runs
// share the real Cobra tree, including execute's reset of the previous command.
func installScopeCommand(t *testing.T, handler command.HandlerFunc) (run func(int, string, ...string) string, stderr *bytes.Buffer) {
	t.Helper()
	const id = "scope-test"
	def := command.Def{
		Spec: command.Spec{
			ID: id, Path: []string{id}, Use: id, SupportsJSON: true,
			Failures: []string{"INVALID_JQ_EXPRESSION", "INVALID_USAGE"},
		},
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{Handler: handler}, nil
		},
	}
	t.Cleanup(RegisterRegistrySchemaDefsForTest([]command.Def{def}))
	cmd, err := buildCLIRegistryCommand(def, command.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	rootCmd.AddCommand(cmd)
	oldArgs, oldIO, oldCommand, oldJQ := os.Args, ios, previousCommand, jqExpr
	state, cfg := snapshotConfigTestState(), *config.Get()
	t.Cleanup(func() {
		if err := resetInvocation(cmd); err != nil {
			t.Error(err)
		}
		rootCmd.RemoveCommand(cmd)
		os.Args, ios, previousCommand, jqExpr = oldArgs, oldIO, oldCommand, oldJQ
		restoreConfigTestState(state)
		*config.Get() = cfg
	})

	streams, _, stdout, stderr := iostreams.Test()
	SetIOStreams(streams)
	return func(wantExit int, format string, args ...string) string {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		os.Args = append([]string{"agr", id, "-o", format}, args...)
		if got := execute(); got != wantExit {
			t.Fatalf("exit = %d, want %d, stdout=%q stderr=%q", got, wantExit, stdout, stderr)
		}
		if format == "json" && !json.Valid(stdout.Bytes()) {
			t.Fatalf("invalid JSON output %q", stdout)
		}
		return stdout.String()
	}, stderr
}

func TestJQEvalErrorProtectionResetsBetweenInvocations(t *testing.T) {
	withFreshCLI(t, func() {
		const secret = "cross-invocation-dynamic-token"
		const protected = "[REDACTED] to protect credentials"
		register := true
		run, _ := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
			if register {
				redact.Register(ctx, secret)
			}
			return &command.Result{Data: map[string]any{"ApiKey": secret}}, nil
		})
		const expr = ".Data.ApiKey | tonumber"
		first := run(output.ExitUsage, "json", "--jq", expr)
		if !strings.Contains(first, protected) || strings.Contains(first, secret) {
			t.Fatalf("unprotected jq error: %s", first)
		}
		register = false
		second := run(output.ExitUsage, "json", "--jq", expr)
		if !strings.Contains(second, "INVALID_JQ_EXPRESSION") || !strings.Contains(second, "evaluation error") ||
			strings.Contains(second, protected) {
			t.Fatalf("unexpected second jq error: %s", second)
		}
	})
}

func TestDebugProtectedJQErrorRedactedOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		effects []output.Effect
	}{
		{"without-effects", nil},
		{"with-effects", []output.Effect{{Kind: "create", Resource: "instance", Id: "ins-1"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withFreshCLI(t, func() {
				path := filepath.Join(t.TempDir(), "debug.log")
				run, stderr := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
					redact.Register(ctx, "REDA")
					fmt.Fprint(ios.ErrOut, "raw RE")
					fmt.Fprint(ios.ErrOut, "DA\npending RE")
					debugf("DA Debug: value=%s\n", "REDA")
					return &command.Result{Effects: tc.effects}, nil
				})
				body := run(output.ExitUsage, "json", "--debug", "--debug-log", path, "--jq", `error("REDA")`)
				var env output.Envelope
				if err := json.Unmarshal([]byte(body), &env); err != nil || env.Failure == nil || env.Failure.Message != protectedJQMessage ||
					env.Meta == nil || len(env.Meta.Effects) != len(tc.effects) {
					t.Fatalf("unexpected jq failure: %s", body)
				}
				log, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(log), "raw [REDACTED]\npending [REDACTED]") || strings.Contains(string(log), "raw REDA") {
					t.Fatalf("unmasked stderr in debug log: %q", log)
				}
				if strings.Count(stderr.String(), protectedJQMessage) != 1 || strings.Contains(stderr.String(), "[[REDACTED]CTED]") ||
					!strings.Contains(stderr.String(), "Debug: value=[REDACTED]\n") {
					t.Errorf("unexpected stderr diagnostic: %q", stderr.String())
				}
			})
		})
	}
}

func TestDebugLogDiagnosticToRaw(t *testing.T) {
	withFreshCLI(t, func() {
		path := filepath.Join(t.TempDir(), "debug.log")
		run, _ := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
			redact.Register(ctx, "REDA")
			redact.Register(ctx, "first-half\nsecond-half")
			redact.Register(ctx, "boundaryProbe\n")
			debugf("already RE")
			fmt.Fprint(ios.ErrOut, "DA marker\n")
			debugError(errors.New("failed first-half"))
			fmt.Fprint(ios.ErrOut, "second-half detail\n")
			debugError(errors.New("boundaryProbe"))
			return &command.Result{}, nil
		})
		run(0, "json", "--debug", "--debug-log", path)
		log, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(log)
		if !strings.Contains(text, "already [REDACTED] marker\n") || !strings.Contains(text, "failed [REDACTED] detail\n") ||
			strings.Contains(text, "already REDA") || strings.Contains(text, "first-half") || strings.Contains(text, "second-half") ||
			strings.Contains(text, "boundaryProbe\n") {
			t.Fatalf("unexpected debug log: %q", text)
		}
	})
}

func TestDebugLogFlushRunsBeforeSecretScopeClose(t *testing.T) {
	for _, mode := range []string{"wrapped-error", "pending-tail"} {
		t.Run(mode, func(t *testing.T) {
			withFreshCLI(t, func() {
				const token = "dynamic-debug-flush-token-value"
				// The closing notice redacts the log path after flushing the stream.
				path := filepath.Join(t.TempDir(), token+".log")
				var scope *redact.SecretScope
				run, stderr := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
					scope = redact.Scope(ctx)
					scope.Register(token)
					if !scope.HasSecrets() {
						t.Fatal("missing live invocation scope")
					}
					// A complete match is emitted immediately. On success, also
					// make it a longer token's prefix so only Flush emits the marker.
					if mode == "pending-tail" {
						scope.Register(token + "-suffix")
					}
					fmt.Fprint(ios.ErrOut, "trailing "+token[:12])
					fmt.Fprint(ios.ErrOut, token[12:])
					if mode == "wrapped-error" {
						return nil, output.NewError(failure.InvalidUsage, "outer", "").WithCause(errors.New("inner " + token + " detail"))
					}
					return &command.Result{}, nil
				})
				exit := 0
				if mode == "wrapped-error" {
					exit = output.ExitUsage
				}
				run(exit, "json", "--debug", "--debug-log", path)
				if scope == nil || scope.HasSecrets() {
					t.Fatal("execute did not close the invocation scope")
				}
				contents, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				logText := string(contents)
				if strings.Contains(logText, token) || !strings.Contains(logText, "trailing [REDACTED]") {
					t.Fatalf("debug log = %q", logText)
				}
				// Raw command stderr is passed through to the terminal unchanged.
				// Check all debug diagnostics separately from that one raw write.
				diagnostics := strings.Replace(stderr.String(), "trailing "+token, "", 1)
				if strings.Contains(diagnostics, token) || !strings.Contains(diagnostics, "Debug log: ") ||
					!strings.Contains(diagnostics, "[REDACTED].log") {
					t.Fatalf("stderr diagnostics = %q", diagnostics)
				}
				if mode == "wrapped-error" {
					for _, text := range []string{diagnostics, logText} {
						if !strings.Contains(text, "caused by:") || !strings.Contains(text, "inner [REDACTED] detail") {
							t.Fatalf("missing redacted cause in %q", text)
						}
					}
				}
			})
		})
	}
}

func TestExecutePreservesPublicAPIMetadata(t *testing.T) {
	for _, key := range []string{"Action", "Sandbox"} {
		t.Run(key, func(t *testing.T) {
			withFreshCLI(t, func() {
				run, _ := installScopeCommand(t, func(context.Context, command.Request) (*command.Result, error) {
					return &command.Result{MetaExtra: map[string]any{
						"Action":       "DescribeSandboxInstances",
						"RequestType":  "DescribeSandboxInstancesRequest",
						"ResponseType": "DescribeSandboxInstancesResponse",
						"url":          "https://user:pass@host/?token=Sandbox",
					}}, nil
				})
				body := run(0, "json", "--secret-key", key)
				var env output.Envelope
				if err := json.Unmarshal([]byte(body), &env); err != nil {
					t.Fatal(err)
				}
				if config.GetSecretKey() != key {
					t.Fatal("test credential was not applied")
				}
				if env.Meta == nil || env.Meta.Extra["Action"] != "DescribeSandboxInstances" ||
					env.Meta.Extra["RequestType"] != "DescribeSandboxInstancesRequest" ||
					env.Meta.Extra["ResponseType"] != "DescribeSandboxInstancesResponse" ||
					env.Meta.Extra["url"] != "https://user:REDACTED@host/?token=REDACTED" {
					t.Fatalf("unexpected API metadata: %+v", env.Meta)
				}
			})
		})
	}
}

func TestExecuteSanitizesDiagnosticsOnce(t *testing.T) {
	for _, route := range []string{"result", "handler-error"} {
		t.Run(route, func(t *testing.T) {
			withFreshCLI(t, func() {
				run, stderr := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
					redact.Register(ctx, "REDA")
					err := output.NewError(failure.InvalidUsage, "failed REDA", "")
					if route == "handler-error" {
						return nil, err.WithCause(errors.New("cause REDA"))
					}
					return &command.Result{
						Failure: err.Failure, ExitCode: err.ExitCode,
						Warnings: []string{"warning REDA"},
					}, nil
				})
				body := run(output.ExitUsage, "json")
				var env output.Envelope
				if err := json.Unmarshal([]byte(body), &env); err != nil || env.Failure == nil || env.Failure.Message != "failed [REDACTED]" {
					t.Fatalf("unexpected failure: %s", body)
				}
				if route == "result" && (len(env.Warnings) != 1 || env.Warnings[0] != "warning [REDACTED]") {
					t.Fatalf("unexpected warnings: %v", env.Warnings)
				}

				if stdout := run(output.ExitUsage, "text"); stdout != "" || stderr.String() != "Error: failed [REDACTED]\nCode: INVALID_USAGE\n" {
					t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
				}
				stdout := run(output.ExitUsage, "text", "--debug")
				got := stderr.String()
				if stdout != "" || !strings.Contains(got, "Error: failed [REDACTED]\n") || strings.Contains(got, "[[REDACTED]CTED]") {
					t.Fatalf("stdout=%q stderr=%q", stdout, got)
				}
				if route == "handler-error" && strings.Count(got, "cause [REDACTED]") != 1 {
					t.Fatalf("missing or duplicated debug cause: %q", got)
				}
			})
		})
	}
}

func TestExecutePreservesOriginalWarningBoundaries(t *testing.T) {
	withFreshCLI(t, func() {
		run, _ := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
			redact.Register(ctx, "Tools")
			return &command.Result{Warnings: []string{"GetTools"}}, nil
		})
		body := run(0, "json", "--secret-key", "Get")
		var env output.Envelope
		if err := json.Unmarshal([]byte(body), &env); err != nil || len(env.Warnings) != 1 || env.Warnings[0] != "Get[REDACTED]" {
			t.Fatalf("unexpected warning: %s", body)
		}
	})
}

func TestLegacyWrapSanitizesMetaExtraOnce(t *testing.T) {
	t.Cleanup(startSecretScope())
	activeSecretScope().Register("REDA")
	_, out, _ := installRegistrySpinnerGlobals(t)
	oldJQ := jqExpr
	t.Cleanup(func() { jqExpr = oldJQ })
	outputFmt, jqExpr = "json", ""
	run := Wrap("api.call", func(*cobra.Command, []string) (*CmdResult, error) {
		return &CmdResult{MetaExtra: map[string]any{
			"Action": "GetREDA", "url": "https://example.test/REDA",
		}}, nil
	})
	if err := run(&cobra.Command{}, nil); err != nil {
		t.Fatal(err)
	}
	var env output.Envelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil || env.Meta == nil ||
		env.Meta.Extra["Action"] != "GetREDA" || env.Meta.Extra["url"] != "https://example.test/[REDACTED]" {
		t.Fatalf("unexpected metadata: %s", out)
	}
}

func TestDirectSecretScopeCleanupRestoresJQErrors(t *testing.T) {
	t.Cleanup(startSecretScope())
	evaluate := func() error {
		return renderEnvelope(io.Discard, &output.Envelope{Data: "not-a-number"}, ".Data | tonumber")
	}
	t.Run("direct-registration", func(t *testing.T) {
		t.Cleanup(startSecretScope())
		activeSecretScope().Register("response-token")
		if err := evaluate(); err == nil || !strings.Contains(err.Error(), "[REDACTED] to protect credentials") {
			t.Fatalf("unprotected evaluation error: %v", err)
		}
	})
	if err := evaluate(); err == nil || !strings.Contains(err.Error(), "evaluation error") || strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("unexpected evaluation error after cleanup: %v", err)
	}
}

func TestJQErrorRedactionWithoutEffects(t *testing.T) {
	t.Cleanup(startSecretScope())
	activeSecretScope().Register("REDA")
	activeSecretScope().Register("Verify")
	_, stdout, stderr := installRegistrySpinnerGlobals(t)
	oldJQ := jqExpr
	t.Cleanup(func() { jqExpr = oldJQ })
	outputFmt, jqExpr = "json", `error("REDA")`

	for _, route := range []string{"wrapped", "fallback", "unprotected"} {
		t.Run(route, func(t *testing.T) {
			stdout.Reset()
			stderr.Reset()
			var err error
			want := protectedJQMessage
			switch route {
			case "wrapped":
				run := Wrap("version", func(*cobra.Command, []string) (*CmdResult, error) {
					return &CmdResult{}, nil
				})
				err = run(rootCmd, nil)
			case "fallback":
				err = output.NewError(failure.InvalidUsage, "failed REDA", "")
			case "unprotected":
				err = classifyEnvelopeRenderError(&output.JQError{Phase: output.JQPhaseEval, Err: errors.New("failed REDA")})
				want = "--jq evaluation error: failed [REDACTED]"
			}
			exit := renderCommandError(rootCmd, "version", err, nil)
			var env output.Envelope
			if exit != output.ExitUsage || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &env) != nil ||
				env.Failure == nil || env.Failure.Code != "INVALID_JQ_EXPRESSION" || env.Failure.Message != want ||
				strings.Contains(stdout.String(), "[[REDACTED]CTED]") || strings.Contains(env.Failure.Hint, "Verify") != (route != "unprotected") {
				t.Fatalf("exit=%d stdout=%s stderr=%s", exit, stdout, stderr)
			}
		})
	}
}
