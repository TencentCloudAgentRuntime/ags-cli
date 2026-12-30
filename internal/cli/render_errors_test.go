package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

func TestJQPreflightAndEvaluation(t *testing.T) {
	withFreshCLI(t, func() {
		const secret = "dynamic-jq-credential"
		calls := 0
		run, stderr := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
			calls++
			redact.Register(ctx, secret)
			return &command.Result{Data: secret}, nil
		})
		for _, tc := range []struct {
			expr, message, hint string
			wantCalls           int
		}{
			{"invalid[", "invalid --jq expression:", "Check your --jq expression syntax.", 0},
			{"undefined_filter", "invalid --jq expression:", "Check your --jq expression syntax.", 0},
			{".Data | tonumber", "--jq evaluation error: details [REDACTED] to protect credentials", "The command may already have completed. Verify its effects before retrying. Check your --jq expression against the JSON envelope structure.", 1},
		} {
			body := run(output.ExitUsage, "json", "--jq", tc.expr)
			var env output.Envelope
			if err := json.Unmarshal([]byte(body), &env); err != nil || env.Failure == nil ||
				env.Failure.Code != "INVALID_JQ_EXPRESSION" || !strings.HasPrefix(env.Failure.Message, tc.message) ||
				env.Failure.Hint != tc.hint || calls != tc.wantCalls || strings.Contains(body, secret) || stderr.Len() != 0 {
				t.Fatalf("%s: handler calls=%d stdout=%s stderr=%s", tc.expr, calls, body, stderr)
			}
		}

		// Rendering outside persistentPreRun must ignore the last cached filter.
		var buf bytes.Buffer
		jqExpr = ".Data"
		if err := renderEnvelope(&buf, &output.Envelope{Data: "fresh"}, jqExpr); err != nil || buf.String() != "fresh\n" {
			t.Fatalf("changed filter: got %q, %v", &buf, err)
		}
	})
}

func TestJQResultEncodingErrors(t *testing.T) {
	withFreshCLI(t, func() {
		var protect bool
		run, stderr := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
			if protect {
				redact.Register(ctx, "dynamic-jq-credential")
			}
			return &command.Result{Data: "ok"}, nil
		})
		for _, tc := range []struct {
			protect bool
			extra   []string
		}{
			{false, nil},
			{true, nil},
			{false, []string{"--generate-skeleton"}}, // Filter the preflight failure envelope.
		} {
			protect = tc.protect
			for _, expr := range []string{"nan", "(-1 | sqrt)", "1, nan", "{a: nan}"} {
				args := append(tc.extra, "--jq", expr)
				body := run(output.ExitUsage, "json", args...)
				var env output.Envelope
				if err := json.Unmarshal([]byte(body), &env); err != nil || env.Failure == nil ||
					env.Failure.Code != "INVALID_JQ_EXPRESSION" || !strings.HasPrefix(env.Failure.Message, "--jq evaluation error:") ||
					strings.Contains(env.Failure.Message, "[REDACTED]") != protect || stderr.Len() != 0 {
					t.Errorf("%q protected=%t: stdout=%s stderr=%s", args, protect, body, stderr)
				}
			}
		}
	})
}

func TestFailureEnvelopeEncodingError(t *testing.T) {
	withFreshCLI(t, func() {
		var stdout, stderr bytes.Buffer
		initIOStreams()
		ios.Out, ios.ErrOut = &stdout, &stderr
		outputFmt = "json"
		// Inject after sanitization, which normally drops unencodable details.
		err := output.NewError(failure.InvalidUsage, "bad input", "")
		err.Failure.Details = map[string]any{"invalid": make(chan int)}
		for _, expr := range []string{"", "."} {
			jqExpr = expr
			stderr.Reset()
			exit := renderCommandError(rootCmd, "version", &sanitizedCLIError{err}, nil)
			if exit != output.ExitGenericError || stdout.Len() != 0 || !strings.Contains(stderr.String(), "Code: INTERNAL_ERROR") ||
				strings.Contains(stderr.String(), "Path: stdout") {
				t.Errorf("jq=%q: exit=%d stdout=%q stderr=%q", jqExpr, exit, &stdout, &stderr)
			}
		}
	})
}

type brokenStdout struct{ calls int }

func (w *brokenStdout) Write([]byte) (int, error) {
	w.calls++
	return 0, io.ErrClosedPipe
}

type renderTestPlane struct{ data apivalue.Object }

func (p renderTestPlane) Call(context.Context, string, map[string]any) (apivalue.Object, error) {
	return p.data, nil
}

func TestBrokenStdout(t *testing.T) {
	withFreshCLI(t, func() {
		def := apicli.NewDef(apicli.BindingFor("registry.list"))
		data := apivalue.Object{"RequestId": "req-test"}
		runtime, err := def.Build(command.Deps{ControlPlane: renderTestPlane{data}})
		if err != nil {
			t.Fatal(err)
		}
		run, stderr := installScopeCommand(t, func(ctx context.Context, _ command.Request) (*command.Result, error) {
			return runtime.Handler.Run(ctx, command.Request{Flags: map[string]command.FlagValue{
				"request": {Changed: true, String: "{}"},
			}})
		})
		out := ios.Out
		check := func(args string, wantWrites int) {
			t.Helper()
			stdout := &brokenStdout{}
			ios.Out = stdout
			stderr.Reset()
			os.Args = append([]string{"agr"}, strings.Fields(args)...)
			exit := execute()
			if exit != output.ExitGenericError || stdout.calls != wantWrites || !strings.Contains(stderr.String(), "Code: INTERNAL_ERROR") ||
				strings.Contains(stderr.String(), "Path: stdout") != (wantWrites > 0) || strings.Contains(stderr.String(), "INVALID_JQ_EXPRESSION") {
				t.Errorf("%s: exit=%d writes=%d stderr=%q", args, exit, stdout.calls, stderr)
			}
		}
		for _, args := range []string{
			"version -o json",
			"version -o json --jq .Data",
			"schema missing-command -o json",
			"version -o json --generate-skeleton",
			"version -o json --generate-skeleton --jq error(1)",
			"version -o json --generate-skeleton --jq nan",
			"version -o json --jq invalid[",
			"version -o json --jq error(1)",
			"version -o json --jq nan",
			"scope-test -o text",
			"version -o text",
		} {
			check(args, 1)
		}
		// Encoding must fail before a write, even with the legacy Text callback present.
		data["invalid"] = make(chan int)
		check("scope-test -o text", 0)
		// A JSON marshal failure still permits writing a valid failure envelope.
		ios.Out = out
		for _, args := range [][]string{nil, {"--jq", "."}} {
			body := run(output.ExitGenericError, "json", args...)
			var env output.Envelope
			if err := json.Unmarshal([]byte(body), &env); err != nil || env.Failure == nil ||
				env.Failure.Code != "INTERNAL_ERROR" || env.Failure.Details["Path"] == "stdout" || stderr.Len() != 0 {
				t.Errorf("%v: stdout=%s stderr=%s", args, body, stderr)
			}
		}
	})
}

func TestTextOnlyRenderErrors(t *testing.T) {
	withFreshCLI(t, func() {
		var stderr bytes.Buffer
		initIOStreams()
		ios.ErrOut = &stderr
		for _, useTextErr := range []bool{false, true} {
			stdout := &brokenStdout{}
			ios.Out = stdout
			stderr.Reset()
			result := &command.Result{Text: func(w io.Writer) {
				fmt.Fprintln(w, "first")
				fmt.Fprintln(w, "second")
			}}
			if useTextErr {
				result.TextErr = func(w io.Writer) error {
					_, err := fmt.Fprintln(w, "first")
					return err
				}
			}
			def := command.Def{
				Spec: command.Spec{ID: "render-test", Use: "render-test", Path: []string{"render-test"}},
				Build: func(command.Deps) (command.Runtime, error) {
					return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
						return result, nil
					})}, nil
				},
			}
			cmd, err := buildCLIRegistryCommand(def, command.Deps{})
			if err != nil {
				t.Fatal(err)
			}
			cmd.SetContext(t.Context())
			err = cmd.RunE(cmd, nil)
			if err == nil || renderCommandError(cmd, def.Spec.ID, err, nil) != output.ExitGenericError ||
				!strings.Contains(stderr.String(), "Path: stdout") || stdout.calls != 1 {
				t.Fatalf("TextErr=%t: err=%v writes=%d stderr=%q", useTextErr, err, stdout.calls, &stderr)
			}
			result.ExitCode = output.ExitAuthOrPermission
			err = cmd.RunE(cmd, nil)
			if err == nil || renderCommandError(cmd, def.Spec.ID, err, nil) != output.ExitAuthOrPermission {
				t.Fatalf("rendering masked command failure: %v", err)
			}
		}
	})
}
