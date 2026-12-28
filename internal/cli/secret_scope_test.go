package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// Install a registry leaf in withFreshCLI's isolated process. Repeated runs
// share the real Cobra tree, including execute's reset of the previous command.
func installScopeCommand(t *testing.T, handler command.HandlerFunc) (run func(int, ...string) string, stderr *bytes.Buffer) {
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
	return func(wantExit int, args ...string) string {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		os.Args = append([]string{"agr", id, "-o", "json"}, args...)
		if got := execute(); got != wantExit {
			t.Fatalf("exit = %d, want %d, stdout=%q stderr=%q", got, wantExit, stdout, stderr)
		}
		if !json.Valid(stdout.Bytes()) {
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
		first := run(output.ExitUsage, "--jq", expr)
		if !strings.Contains(first, protected) || strings.Contains(first, secret) {
			t.Fatalf("unprotected jq error: %s", first)
		}
		register = false
		second := run(output.ExitUsage, "--jq", expr)
		if !strings.Contains(second, "INVALID_JQ_EXPRESSION") || !strings.Contains(second, "evaluation error") ||
			strings.Contains(second, protected) {
			t.Fatalf("unexpected second jq error: %s", second)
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
						return nil, output.NewUsageError("INVALID_USAGE", "outer", "").WithCause(errors.New("inner " + token + " detail"))
					}
					return &command.Result{}, nil
				})
				exit := 0
				if mode == "wrapped-error" {
					exit = output.ExitUsage
				}
				run(exit, "--debug", "--debug-log", path)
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
				body := run(0, "--secret-key", key)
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
