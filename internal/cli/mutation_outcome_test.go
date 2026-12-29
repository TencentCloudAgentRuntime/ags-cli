package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/adapter"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// Install the real command on its lazy Cobra node, replacing only the SDK
// transport. Each execution must submit exactly one mutation.
func mockMutation(t *testing.T, id, code string) (command.Def, func() context.Context) {
	t.Helper()
	def, ok := lookupDef(id)
	if !ok {
		t.Fatalf("missing %s", id)
	}
	var cancel context.CancelFunc
	var mutations, polls int
	build := def.Build
	def.Build = func(d command.Deps) (command.Runtime, error) {
		d.Wait = &command.WaitOptions{Timeout: 20 * time.Millisecond}
		d.ControlPlane.(*controlplane.SDK).RawSender = func(ctx context.Context, action, _ string, _ []byte) ([]byte, error) {
			switch action {
			case "StartSandboxInstance":
				mutations++
				return []byte(`{"Response":{"RequestId":"req-1","Instance":{"InstanceId":"ins-1","AuthMode":"NONE","Status":"STARTING"}}}`), nil
			case "DeleteDeployment", "ResumeSandboxInstance":
				mutations++
				if action == "DeleteDeployment" {
					redact.Register(ctx, "REDA")
				}
				return []byte(`{"Response":{"RequestId":"req-1"}}`), nil
			case "DescribeSandboxInstanceList", "DescribeDeployment":
				polls++
				if code == "WAIT_FAILED" {
					return []byte(`{"Response":{"InstanceSet":[{"InstanceId":"ins-1","Status":"RESUME_FAILED"}]}}`), nil
				}
				if code == "CANCELED" {
					cancel()
				}
				<-ctx.Done()
				return nil, ctx.Err()
			default:
				t.Fatalf("unexpected API call %s", action)
				return nil, nil
			}
		}
		return build(d)
	}
	cmd, _, err := rootCmd.Find(def.Spec.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := configureRegistryCommand(cmd, def); err != nil {
		t.Fatal(err)
	}
	runs := 0
	t.Cleanup(func() {
		wantPolls := runs
		if code == "" || code == "INTERNAL_ERROR" {
			wantPolls = 0
		}
		if mutations != runs || polls != wantPolls {
			t.Errorf("runs=%d mutations=%d polls=%d, expected %d polls", runs, mutations, polls, wantPolls)
		}
	})
	return def, func() context.Context {
		runs++
		ctx, stop := context.WithCancel(t.Context())
		t.Cleanup(stop)
		cancel = stop
		return ctx
	}
}

func TestMutationOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, id, code string
		args           []string
		effect         output.Effect
	}{
		{"create-timeout", "instance.create", "WAIT_TIMEOUT", []string{"--tool-id", "sdt-1", "--wait"}, output.Effect{Kind: "create", Resource: "instance", Id: "ins-1"}},
		{"create-canceled", "instance.create", "CANCELED", []string{"--tool-id", "sdt-1", "--wait"}, output.Effect{Kind: "create", Resource: "instance", Id: "ins-1"}},
		{"resume-failed", "instance.resume", "WAIT_FAILED", []string{"ins-1", "--wait"}, output.Effect{Kind: "update", Resource: "instance", Id: "ins-1"}},
		{"delete-timeout", "deployment.delete", "WAIT_TIMEOUT", []string{"dep-1", "--wait"}, output.Effect{Kind: "delete", Resource: "deployment", Id: "dep-1"}},
		{"create-broken-stdout", "instance.create", "INTERNAL_ERROR", []string{"--tool-id", "sdt-1"}, output.Effect{Kind: "create", Resource: "instance", Id: "ins-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withFreshCLI(t, func() {
				def, next := mockMutation(t, tc.id, tc.code)
				for _, format := range []string{"json", "text"} {
					writeFailure := tc.code == "INTERNAL_ERROR"
					streams, _, stdout, stderr := iostreams.Test()
					broken := &brokenStdout{}
					if writeFailure {
						streams.Out = broken
					}
					SetIOStreams(streams)
					rootCmd.SetContext(next())
					os.Args = append([]string{"agr"}, def.Spec.Path...)
					os.Args = append(os.Args, tc.args...)
					os.Args = append(os.Args, "-o", format, "--secret-id", "mock-id", "--secret-key", "mock-key")
					exit := execute()
					if exit != 1 || strings.Contains(stdout.String()+stderr.String(), "--client-token") {
						t.Fatalf("%s exit=%d stdout=%q stderr=%q", format, exit, stdout, stderr)
					}
					if format == "json" && !writeFailure {
						var env output.Envelope
						if err := json.Unmarshal(stdout.Bytes(), &env); err != nil || stderr.Len() != 0 || env.Command != tc.id || env.Status != "failed" ||
							env.Failure == nil || env.Failure.Code != tc.code || env.Failure.Retryable || env.Meta == nil || !slices.Equal(env.Meta.Effects, []output.Effect{tc.effect}) {
							t.Fatalf("stdout=%s stderr=%s err=%v", stdout, stderr, err)
						}
						data, ok := env.Data.(map[string]any)
						if !ok || data["RequestId"] != "req-1" {
							t.Fatalf("lost mutation response: %v", env.Data)
						}
						if tc.id == "instance.create" {
							if data["InstanceId"] != tc.effect.Id {
								t.Fatalf("lost instance: %v", data)
							}
							checkMutationMCPParity(t, next(), def, env)
						}
						continue
					}
					line := "Effects: " + tc.effect.Kind + " " + tc.effect.Resource + " " + tc.effect.Id + "\n"
					log := stderr.String()
					if strings.Count(log, line) != 1 || !strings.Contains(log, "Code: "+tc.code+"\n") || strings.Contains(log, "Retryable: yes") {
						t.Fatalf("%s stdout=%q stderr=%q", format, stdout, stderr)
					}
					if writeFailure && broken.calls != 1 {
						t.Fatalf("%s writes=%d", format, broken.calls)
					}
					if writeFailure && (!strings.Contains(log, "Path: stdout\n") || !strings.Contains(log, "One or more mutations were accepted before stdout write failed. Inspect the confirmed effects and verify remote state before retrying.")) {
						t.Fatalf("%s stderr=%q", format, log)
					}
					if stdout.Len() != 0 {
						t.Fatalf("unexpected success text: %q", stdout)
					}
				}
			})
		})
	}
}

func TestFailedWaitBrokenJSONStdout(t *testing.T) {
	withFreshCLI(t, func() {
		_, next := mockMutation(t, "instance.create", "WAIT_TIMEOUT")
		streams, _, _, stderr := iostreams.Test()
		broken := &brokenStdout{}
		streams.Out = broken
		SetIOStreams(streams)
		rootCmd.SetContext(next())
		os.Args = []string{"agr", "instance", "create", "--tool-id", "sdt-1", "--wait", "-o", "json", "--secret-id", "mock-id", "--secret-key", "mock-key"}
		exit := execute()
		log := stderr.String()
		if exit != 1 || broken.calls != 1 || !strings.Contains(log, "Code: INTERNAL_ERROR\n") ||
			!strings.Contains(log, "Path: stdout\n") || strings.Count(log, "Effects: create instance ins-1\n") != 1 {
			t.Fatalf("exit=%d writes=%d stderr=%q", exit, broken.calls, log)
		}
	})
}

func TestDeploymentDeleteConfirmedEffectRedaction(t *testing.T) {
	for _, tc := range []struct{ name, id, key string }{
		{"configured", "dep-1", "dep-1"},
		{"registered", "REDA", "mock-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withFreshCLI(t, func() {
				_, next := mockMutation(t, "deployment.delete", "WAIT_TIMEOUT")
				for _, format := range []string{"json", "text"} {
					streams, _, stdout, stderr := iostreams.Test()
					SetIOStreams(streams)
					rootCmd.SetContext(next())
					os.Args = []string{"agr", "deployment", "delete", tc.id, "--wait", "-o", format, "--secret-id", "mock-id", "--secret-key", tc.key}
					if exit := execute(); exit != 1 {
						t.Fatalf("exit=%d stdout=%q stderr=%q", exit, stdout, stderr)
					}
					if format == "json" {
						var env output.Envelope
						if err := json.Unmarshal(stdout.Bytes(), &env); err != nil || stderr.Len() != 0 ||
							env.Failure == nil || env.Failure.Code != "WAIT_TIMEOUT" || env.Meta == nil ||
							len(env.Meta.Effects) != 1 || env.Meta.Effects[0].Id != "[REDACTED]" {
							t.Fatalf("stdout=%q stderr=%q err=%v", stdout, stderr, err)
						}
					} else if stdout.Len() != 0 || strings.Count(stderr.String(), "Effects: delete deployment [REDACTED]\n") != 1 {
						t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
					}
				}
			})
		})
	}
}

func checkMutationMCPParity(t *testing.T, ctx context.Context, def command.Def, cli output.Envelope) {
	t.Helper()
	plan, err := adapter.Project(def)
	if err != nil {
		t.Fatal(err)
	}
	opts := invocation.Options{Config: &config.Config{Auth: config.AuthConfig{SecretID: "mock-id", SecretKey: "mock-key"}}, WatchSignals: context.WithCancel}
	env, err := plan.Run(ctx, json.RawMessage(`{"tool_id":"sdt-1","wait":true}`), opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Compare serialized responses so typed command maps and JSON objects
	// are represented identically.
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var mcp output.Envelope
	if err := json.Unmarshal(b, &mcp); err != nil {
		t.Fatal(err)
	}
	if mcp.Status != cli.Status || mcp.Failure == nil || mcp.Failure.Code != cli.Failure.Code || mcp.Failure.Retryable != cli.Failure.Retryable ||
		!reflect.DeepEqual(mcp.Data, cli.Data) || mcp.Meta == nil || !slices.Equal(mcp.Meta.Effects, cli.Meta.Effects) {
		t.Fatalf("CLI=%+v MCP=%s", cli, b)
	}
}

func TestWrapFailureDerivesExitCode(t *testing.T) {
	t.Cleanup(startSecretScope())
	_, stdout, _ := installRegistrySpinnerGlobals(t)
	oldJQ := jqExpr
	t.Cleanup(func() { jqExpr = oldJQ })
	outputFmt, jqExpr = "json", ""
	for _, tc := range []struct {
		kind string
		exit int
	}{
		{output.KindUsage, output.ExitUsage},
		{output.KindSuccess, output.ExitGenericError},
	} {
		stdout.Reset()
		run := Wrap("version", func(*cobra.Command, []string) (*CmdResult, error) {
			return FailedData(nil, &output.Failure{Code: "INVALID_USAGE", Kind: tc.kind}, 0, nil), nil
		})
		err := run(rootCmd, nil)
		var done *envelopeAlreadyWritten
		var env output.Envelope
		if !errors.As(err, &done) || done.code != tc.exit || json.Unmarshal(stdout.Bytes(), &env) != nil || env.Status != "failed" {
			t.Fatalf("kind=%s err=%#v stdout=%s", tc.kind, err, stdout)
		}
	}
}

func TestLegacyConfirmedEffectsRedactedOnce(t *testing.T) {
	t.Cleanup(startSecretScope())
	activeSecretScope().Register("REDA")
	_, stdout, stderr := installRegistrySpinnerGlobals(t)
	oldJQ := jqExpr
	t.Cleanup(func() { jqExpr = oldJQ })
	jqExpr = ""
	raw := OKWithEffects(nil, nil,
		output.Effect{Kind: "create", Resource: "instance", Id: "ins-REDA"},
		output.Effect{Kind: "delete", Resource: "deployment", Id: "dep-2"},
	)
	raw.ExitCode = output.ExitGenericError
	run := Wrap("version", func(*cobra.Command, []string) (*CmdResult, error) { return raw, nil })
	if err := run(rootCmd, nil); err == nil || stderr.String() != "Effects: create instance ins-[REDACTED], delete deployment dep-2\n" {
		t.Fatalf("effects: %q err=%v", stderr, err)
	}
	outputFmt = "json"
	var env output.Envelope
	if err := run(rootCmd, nil); err == nil || json.Unmarshal(stdout.Bytes(), &env) != nil || env.Meta == nil ||
		len(env.Meta.Effects) != 2 || env.Meta.Effects[0].Id != "ins-[REDACTED]" || raw.Effects[0].Id != "ins-REDA" {
		t.Fatalf("stdout=%q err=%v raw=%+v", stdout, err, raw.Effects)
	}
}

func TestConfirmedMutationDiagnosticsSanitizedOnce(t *testing.T) {
	withFreshCLI(t, func() {
		const message = "failed REDA GetTools"
		const want = "failed [REDACTED] Get[REDACTED]"
		run, stderr := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
			redact.Register(ctx, "REDA")
			redact.Register(ctx, "Tools")
			res := &command.Result{
				Effects:  []output.Effect{{Kind: "create", Resource: "instance", Id: "GetTools"}},
				Warnings: []string{message}, MetaExtra: map[string]any{"note": message},
			}
			err := output.NewCLIError(&output.Failure{
				Code: "NETWORK_ERROR", Kind: output.KindNetwork, Retryable: true,
				Message: message, Details: map[string]any{"Operation": message},
			})
			return res, err
		})
		body := run(output.ExitNetwork, "json", "--secret-key", "Get")
		var env output.Envelope
		if err := json.Unmarshal([]byte(body), &env); err != nil || env.Failure == nil || env.Failure.Message != want ||
			env.Failure.Details["Operation"] != want || env.Failure.Fix != "" || env.Failure.Retryable ||
			!slices.Contains(env.Warnings, want) || env.Meta.Extra["note"] != want ||
			len(env.Meta.Effects) != 1 || env.Meta.Effects[0].Id != "Get[REDACTED]" {
			t.Fatalf("unexpected diagnostics: %s", body)
		}
		run(output.ExitNetwork, "text", "--secret-key", "Get", "--debug")
		log := stderr.String()
		if !strings.Contains(log, "Error: "+want+"\n") || !strings.Contains(log, "Operation: "+want+"\n") ||
			!strings.Contains(log, "Effects: create instance Get[REDACTED]\n") || strings.Contains(log, "[[REDACTED]CTED]") || strings.Contains(log, "Fix: agr doctor") {
			t.Fatalf("unexpected diagnostics: %s", log)
		}
	})
}

func TestWriteConfirmedEffectsWithoutID(t *testing.T) {
	_, _, stderr := installRegistrySpinnerGlobals(t)
	secret := output.Effect{Kind: "create", Resource: "secret"}
	writeConfirmedEffects([]output.Effect{secret})
	if got := stderr.String(); got != "Effects: create secret\n" {
		t.Fatalf("stderr = %q", got)
	}
	stderr.Reset()
	writeConfirmedEffects([]output.Effect{
		secret,
		{Kind: "delete", Resource: "tool", Id: "sdt-1"},
		{Kind: "create", Resource: "token", Id: "  "},
	})
	if got := stderr.String(); got != "Effects: create secret, delete tool sdt-1, create token\n" {
		t.Fatalf("stderr = %q", got)
	}
}

const protectedJQMessage = "--jq evaluation error: details [REDACTED] to protect credentials"

func TestConfirmedMutationJQEvalFailure(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"success", ""},
		{"failed-wait", "WAIT_TIMEOUT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withFreshCLI(t, func() {
				_, next := mockMutation(t, "deployment.delete", tc.code)
				want := []output.Effect{{Kind: "delete", Resource: "deployment", Id: "[REDACTED]"}}
				for _, expr := range []string{`error("boom")`, "nan"} {
					for _, broken := range []bool{false, true} {
						streams, _, stdout, stderr := iostreams.Test()
						writer := &brokenStdout{}
						if broken {
							streams.Out = writer
						}
						SetIOStreams(streams)
						rootCmd.SetContext(next())
						os.Args = []string{"agr", "deployment", "delete", "REDA", "-o", "json", "--jq", expr, "--secret-id", "mock-id", "--secret-key", "mock-key"}
						if tc.code != "" {
							os.Args = append(os.Args, "--wait")
						}
						exit := execute()
						if broken {
							log := stderr.String()
							if exit != output.ExitGenericError || writer.calls != 1 || !strings.Contains(log, "Code: INTERNAL_ERROR\n") ||
								!strings.Contains(log, "Path: stdout\n") || strings.Count(log, "Effects: delete deployment [REDACTED]\n") != 1 {
								t.Fatalf("jq=%q exit=%d writes=%d stderr=%q", expr, exit, writer.calls, log)
							}
							continue
						}
						var env output.Envelope
						if err := json.Unmarshal(stdout.Bytes(), &env); err != nil || exit != output.ExitUsage || stderr.Len() != 0 ||
							env.Failure == nil || env.Failure.Code != "INVALID_JQ_EXPRESSION" || env.Failure.Message != protectedJQMessage ||
							env.Meta == nil || !slices.Equal(env.Meta.Effects, want) {
							t.Fatalf("jq=%q exit=%d stdout=%q stderr=%q err=%v", expr, exit, stdout, stderr, err)
						}
					}
				}
			})
		})
	}
}

func TestDirectFailureWithEffectsFixParity(t *testing.T) {
	withFreshCLI(t, func() {
		run, stderr := installScopeCommand(t, func(context.Context, command.Request) (*command.Result, error) {
			return &command.Result{
				Failure: &output.Failure{Code: "NETWORK_ERROR", Kind: output.KindNetwork},
				Effects: []output.Effect{{Kind: "create", Resource: "instance", Id: "ins-1"}},
			}, nil
		})
		def, ok := lookupDef("scope-test")
		if !ok {
			t.Fatal("missing test command")
		}
		outcome := invocation.Run(t.Context(), def, command.Request{}, invocation.Options{})
		want := outcome.Envelope.Failure
		if outcome.ExitCode != output.ExitNetwork || want == nil || want.Fix != "agr doctor" {
			t.Fatalf("invocation exit=%d failure=%+v", outcome.ExitCode, want)
		}
		body := run(outcome.ExitCode, "json")
		var env output.Envelope
		if err := json.Unmarshal([]byte(body), &env); err != nil || env.Failure == nil || env.Failure.Fix != want.Fix ||
			env.Meta == nil || !slices.Equal(env.Meta.Effects, outcome.Envelope.Meta.Effects) {
			t.Fatalf("CLI=%s invocation=%+v err=%v", body, want, err)
		}
		run(outcome.ExitCode, "text")
		if !strings.Contains(stderr.String(), "Fix: "+want.Fix+"\n") {
			t.Fatalf("stderr = %q", stderr)
		}
	})
}
