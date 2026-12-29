package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
)

func TestMCPServeHelp(t *testing.T) {
	result := runSchemaCLI(t, "mcp", "serve", "--help")
	help := string(result.stdout)
	if result.exitCode != 0 || strings.Contains(help, "Example - JSON output") || !strings.Contains(help, "Select specific tools:") || !strings.Contains(help, "absolute local_path") || !strings.Contains(help, "reserves stdout") || !strings.Contains(help, "--debug-log is ignored") || !strings.Contains(help, "Repeat --include") ||
		!strings.Contains(help, "string progressToken") || !strings.Contains(help, "standalone") || !strings.Contains(help, "legacy batches") {
		t.Fatalf("serve help: %s%s", help, result.stderr)
	}
}

func TestExplainConfirmationRequired(t *testing.T) {
	result := runSchemaCLI(t, "explain", "CONFIRMATION_REQUIRED", "-o", "json")
	var env struct{ Data cli.ExplainData }
	if err := json.Unmarshal(result.stdout, &env); err != nil || result.exitCode != 0 {
		t.Fatalf("explain: %v %s%s", err, result.stdout, result.stderr)
	}
	fix := strings.Join(env.Data.Fix, " ")
	if !slices.Contains(env.Data.AffectedCommands, "mcp.serve") || !strings.Contains(fix, "CLI") || !strings.Contains(fix, "--yes") ||
		!strings.Contains(fix, "MCP") || !strings.Contains(fix, "confirm: true") || !strings.Contains(fix, "dry_run: true") || strings.Contains(fix, "-o json") {
		t.Fatal(env.Data)
	}
}

func TestExplainInvalidLocalPath(t *testing.T) {
	result := runSchemaCLI(t, "explain", "INVALID_LOCAL_PATH", "-o", "json")
	var env struct{ Data cli.ExplainData }
	if err := json.Unmarshal(result.stdout, &env); err != nil || result.exitCode != 0 {
		t.Fatalf("explain: %v %s%s", err, result.stdout, result.stderr)
	}
	fix := strings.Join(env.Data.Fix, " ")
	if !slices.Contains(env.Data.AffectedCommands, "mcp.serve") || !strings.Contains(fix, "permissions") ||
		!strings.Contains(fix, "absolute local_path") || !strings.Contains(fix, "--allow-dir") || !strings.Contains(fix, "overwrite: true") {
		t.Fatal(env.Data)
	}
}

func TestMCPStartupIsolation(t *testing.T) {
	for _, env := range [][]string{{"AGR_UNSTABLE_PREVIEW=0"}, {"AGR_UNSTABLE_PREVIEW=1"}, {"AGR_OUTPUT=json", "AGR_UNSTABLE_PREVIEW=0"}, {"AGR_OUTPUT=json", "AGR_UNSTABLE_PREVIEW=1"}} {
		home := t.TempDir()
		log := filepath.Join(home, "startup.log")
		check := func(args []string, wantExit int) {
			t.Helper()
			res := runSchemaCLIWithEnv(t, home, env, args...)
			if len(res.stdout) != 0 || bytes.Contains(res.stderr, []byte("[PREVIEW]")) ||
				res.exitCode != wantExit || (wantExit == 0) != (len(res.stderr) == 0) || json.Valid(res.stderr) {
				t.Errorf("%v %q: exit=%d stdout=%.200s stderr=%.200s", env, args, res.exitCode, res.stdout, res.stderr)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatalf("%v %q: unexpected debug log, stat=%v", env, args, err)
			}
		}
		path := []string{"mcp", "serve"}
		for _, tc := range []struct {
			flags    []string
			wantExit [3]int // before mcp, before serve, after serve
		}{
			{[]string{"--region", "x"}, [3]int{0, 0, 0}},
			{[]string{"--debug"}, [3]int{0, 0, 0}},
			{[]string{"--debug-log", log}, [3]int{0, 0, 0}},
			{[]string{"--read-only"}, [3]int{2, 2, 0}},
			{[]string{"--include", "a.b"}, [3]int{2, 2, 2}},
			{[]string{"--allow-dir", filepath.Join(home, "missing")}, [3]int{2, 2, 2}},
			{[]string{"--bogus", "value"}, [3]int{2, 2, 2}},
			{[]string{"--bogus=v"}, [3]int{2, 2, 2}},
			{[]string{"-x", "v"}, [3]int{2, 2, 2}},
			{[]string{"-o", "json"}, [3]int{2, 2, 2}},
		} {
			for i, want := range tc.wantExit {
				check(slices.Concat(path[:i], tc.flags, path[i:]), want)
			}
		}
		check([]string{"--debug-log", log, "--read-only", "--", "mcp", "serve"}, 0)
		for _, args := range []string{
			"--read-only --bogus value mcp serve",
			"mcp --read-only --bogus value serve",
			"--bogus value mcp --read-only serve",
			"mcp --bogus",
			"--read-only --bogus value mcp",
			"--read-only --include instance.list --bogus value mcp",
			"--include instance.list --bogus mcp serve",
			"--bogus --region foo mcp serve",
			"--bogus --region foo --bad=x mcp serve",
			"--bogus --region foo --bad= mcp serve",
			"--bogus --region foo --bad=false mcp serve",
			"--bogus --region foo --bad value mcp serve",
			"--bogus --region foo --bad value --extra=x mcp serve",
			"--bogus --bad value mcp serve",
			"--bogus --include instance.list mcp serve",
			"--read-only --allow-dir help mcp serve",
			"--read-only --bogus --region foo mcp serve",
			"--read-only --bogus --include instance.list mcp serve",
			"--bogus --profile help --read-only mcp serve",
			"--include instance.list --bogus mcp serve --bogus value",
			"--bogus --region foo mcp serve --bogus value",
			"--read-only --include instance.list -- mcp serve",
			"--read-only --region foo -- mcp serve",
			"-o json --read-only -- mcp serve",
		} {
			check(append([]string{"--debug-log", log}, strings.Fields(args)...), 2)
		}
		if _, err := os.Stat(filepath.Join(home, ".agr", "update-check.json")); !os.IsNotExist(err) {
			t.Errorf("unexpected update check: %v", err)
		}
		if files, err := filepath.Glob(filepath.Join(home, ".agr", "logs", "*.log")); err != nil || len(files) > 0 {
			t.Errorf("default debug logs: %v, %v", files, err)
		}
	}
}

func TestMCPHelpIsolation(t *testing.T) {
	for _, args := range []string{"mcp", "mcp --help", "mcp serve --help", "mcp --help -o json", "mcp serve --help -o json", "mcp -o json"} {
		home := t.TempDir()
		log := filepath.Join(home, "debug.log")
		res := runSchemaCLIWithEnv(t, home, []string{"AGR_UNSTABLE_PREVIEW=1", "AGR_OUTPUT=json"}, append([]string{"--debug-log", log}, strings.Fields(args)...)...)
		if res.exitCode != 0 || len(res.stderr) != 0 || len(res.stdout) == 0 || json.Valid(res.stdout) != strings.Contains(args, "-o json") {
			t.Errorf("%s: exit=%d stdout=%.200s stderr=%.200s", args, res.exitCode, res.stdout, res.stderr)
		}
		if _, err := os.Stat(log); !os.IsNotExist(err) {
			t.Errorf("%s: unexpected debug log, stat=%v", args, err)
		}
	}
}

func TestMCPFailureChannels(t *testing.T) {
	for args, code := range map[string]string{
		"mcp -o ndjson":                          "NDJSON_REQUIRES_STREAM",
		"mcp --bogus -o json --jq invalid[":      "INVALID_JQ_EXPRESSION",
		"mcp --help -o json --jq invalid[":       "INVALID_JQ_EXPRESSION",
		"mcp serve --help -o json --jq invalid[": "INVALID_JQ_EXPRESSION",
		"mcp serve -o json --jq invalid[":        "UNSUPPORTED_OUTPUT",
	} {
		res := runSchemaCLI(t, strings.Fields(args)...)
		if res.exitCode != 2 || len(res.stdout) != 0 || !strings.Contains(string(res.stderr), "Code: "+code) {
			t.Errorf("%s: exit=%d stdout=%.200s stderr=%.200s", args, res.exitCode, res.stdout, res.stderr)
		}
	}
}

func TestMCPJQErrorRedactedOnce(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		{`mcp -o json --jq error("REDA") --secret-key REDA`, "[REDACTED]"},
		{`mcp --help -o json --jq error("REDA") --secret-key REDA`, "[REDACTED]"},
		{`mcp serve --help -o json --jq error("REDA") --secret-key REDA`, "[REDACTED]"},
		{`mcp --help -o json --jq error("GetTools") --secret-id Get --secret-key Tools`, "Get[REDACTED]"},
		{`mcp --unknown -o json --jq error("REDA") --secret-key REDA`, "[REDACTED]"},
	} {
		res := runSchemaCLI(t, strings.Fields(tc.args)...)
		stderr := string(res.stderr)
		if res.exitCode != 2 || len(res.stdout) != 0 || !strings.Contains(stderr, "Code: INVALID_JQ_EXPRESSION\n") ||
			!strings.Contains(stderr, "error: "+tc.want+"\n") || strings.Contains(stderr, "[[REDACTED]CTED]") {
			t.Errorf("%s: exit=%d stdout=%q stderr=%q", tc.args, res.exitCode, res.stdout, stderr)
		}
	}
}

func TestMCPHelpTopicUsesJSONDefault(t *testing.T) {
	for _, args := range []string{"help mcp", "help mcp serve"} {
		res := runSchemaCLIWithEnv(t, t.TempDir(), []string{"AGR_OUTPUT=json"}, strings.Fields(args)...)
		var env struct{ Command, Status string }
		if res.exitCode != 0 || json.Unmarshal(res.stdout, &env) != nil || env.Command != "help" || env.Status != "succeeded" {
			t.Errorf("%s: exit=%d stdout=%.200s stderr=%.200s", args, res.exitCode, res.stdout, res.stderr)
		}
	}
}

func TestMCPExplicitFlagOverrides(t *testing.T) {
	for _, flags := range []string{"--generate-skeleton=false", "--generate-skeleton --generate-skeleton=false", "--read-only --read-only=false", "--read-only=false", "-o json -o text", "--read-only"} {
		t.Run(flags, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestSchemaCLIHelper$", "--", "mcp", "serve"}, strings.Fields(flags)...)...)
			cmd.Env = append(isolatedEnv(), schemaHelperEnv+"=1", "AGR_OUTPUT=json", "HOME="+t.TempDir(), "GORACE=atexit_sleep_ms=0")
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			_, writeErr := fmt.Fprintln(in, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
			var reply struct {
				ID     int
				Result struct{ Tools []json.RawMessage }
			}
			decodeErr := json.NewDecoder(out).Decode(&reply)
			_ = in.Close()
			err = cmd.Wait()
			want := 11
			if flags == "--read-only" {
				want = 5
			}
			if err != nil || cmd.ProcessState.ExitCode() != 0 || writeErr != nil || decodeErr != nil || reply.ID != 1 || len(reply.Result.Tools) != want || stderr.Len() != 0 {
				t.Fatalf("exit=%v write=%v decode=%v tools=%d stderr=%s", err, writeErr, decodeErr, len(reply.Result.Tools), stderr.String())
			}
		})
	}
}

func TestAmbiguousMCPFlagValue(t *testing.T) {
	for _, args := range []string{
		"--profile mcp serve -o json --jq invalid[",
		"--bogus mcp serve -o json --jq invalid[",
		"-x mcp serve -o json --jq invalid[",
		"mcp.serve -o json --jq invalid[",
		"--bogus mcp.serve -o json --jq invalid[",
	} {
		res := runSchemaCLI(t, strings.Fields(args)...)
		var env struct {
			Command string
			Failure struct{ Code string }
		}
		if res.exitCode != 2 || json.Unmarshal(res.stdout, &env) != nil || env.Command != "agr" || env.Failure.Code != "INVALID_JQ_EXPRESSION" || bytes.Contains(res.stderr, []byte("panic:")) {
			t.Errorf("%s: exit=%d stdout=%.300s stderr=%.200s", args, res.exitCode, res.stdout, res.stderr)
		}
	}
	for args, want := range map[string]string{
		"--bogus instance list -o json": "instance.list",
		"-x instance list -o json":      "instance.list",
		"--bogus tool list -o json":     "tool.list",
		"instance --bogus list -o json": "instance",
	} {
		res := runSchemaCLI(t, strings.Fields(args)...)
		var env struct{ Command string }
		if res.exitCode != 2 || json.Unmarshal(res.stdout, &env) != nil || env.Command != want {
			t.Errorf("%s: exit=%d command=%q want=%q stdout=%.300s stderr=%.200s", args, res.exitCode, env.Command, want, res.stdout, res.stderr)
		}
	}
}
