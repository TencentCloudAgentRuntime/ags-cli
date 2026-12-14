package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// Exercise Execute's pre-parser and Cobra together, including the distinction
// between global flags and arguments passed through to a remote process.
func TestCLIParsingCharacterization(t *testing.T) {
	const rootHelp = "agr [command]"
	for _, tc := range []struct {
		args, output   string
		exit           int
		stdout, stderr string
	}{
		{"--region version", "", 0, rootHelp, ""},
		{"--version --help", "", 0, rootHelp, ""},
		{"--version=false", "", 0, rootHelp, ""},
		{"--version -- --help", "", 0, "agr version ", ""},
		{"-- --version", "", 0, rootHelp, ""},
		{"-vojson", "", 0, `"Command":"version"`, ""},
		{"-hvojson", "", 0, `"Command":"help"`, ""},
		{"--version -o bad", "", 0, "agr version ", ""},
		{"--version -o ndjson", "", 2, "", "NDJSON_REQUIRES_STREAM"},
		{"--version", "json", 0, `"Command":"version"`, ""},
		{"--version", "ndjson", 2, "", "INVALID_CONFIG"},
		{"--version --jq .Data", "", 2, "", "JQ_REQUIRES_JSON"},
		{"--version --jq= -o json", "", 0, `"Command":"version"`, ""},
		{"--version --unknown -o json", "", 2, `"Command":"agr","Status":"failed"`, ""},
		{"instance list --help=false --bogus -o json", "", 2, `"Message":"unknown flag: --bogus"`, ""},
		{"session-space -o json", "", 2, `"Command":"session-space","Status":"failed"`, ""},
		{"help session-space -o json", "", 2, "Unknown help topic [session-space]", ""},
		{"instance exec i -- echo --version -o json", "", 4, "", "MISSING_CLOUD_CREDENTIALS"},
		{"instance exec i -o json -- echo --version", "", 4, `"Command":"instance.exec","Status":"failed"`, ""},
		{"__complete instance li", "", 0, "list\tList instances\n:4\n", "ShellCompDirectiveNoFileComp"},
		{"__completeNoDesc instance li", "", 0, "list\n:4\n", "ShellCompDirectiveNoFileComp"},
		{"i -o json ls --help", "", 0, `"Name":"instance.list"`, ""},
		{"--region ap-test i ls --limit 2 -o json --dry-run", "", 2, `"Message":"unknown flag: --dry-run"`, ""},
		{"i --region ap-test ls -o json --bogus", "", 2, `"Command":"instance.list","Status":"failed"`, ""},
		{"--version", "", 0, "agr version ", ""},
		{"--version=false -o json", "", 0, `"Command":"schema"`, ""},
		{"version --help", "", 0, "agr version [flags]", ""},
		{"--version -o json --jq .Data", "", 0, `{"BuildTime":`, ""},
	} {
		t.Run(strings.TrimSpace(tc.output+" "+tc.args), func(t *testing.T) {
			cmd := characterizationCommand(t, "execute", strings.Fields(tc.args)...)
			if tc.output != "" {
				cmd.Env = append(cmd.Env, "AGR_OUTPUT="+tc.output)
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.exit {
				t.Fatalf("want exit %d, got %v, stderr %s", tc.exit, err, &stderr)
			}
			for _, stream := range []struct{ name, got, want string }{{"stdout", stdout.String(), tc.stdout}, {"stderr", stderr.String(), tc.stderr}} {
				if (stream.want == "" && stream.got != "") || !strings.Contains(stream.got, stream.want) {
					t.Errorf("%s = %.400q, want %q", stream.name, stream.got, stream.want)
				}
			}
			if tc.output == "json" || (tc.stdout != "" && strings.Contains(tc.args, "json")) {
				if !json.Valid(stdout.Bytes()) {
					t.Errorf("invalid JSON stdout: %.400q", stdout.String())
				}
			}
		})
	}
}
