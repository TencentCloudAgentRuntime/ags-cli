package cli

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestMCPStartupChecksFailureBeforeRendering(t *testing.T) {
	// TestMain enables strict checking. An undeclared startup failure must
	// trip the checker for mcp.serve before the text renderer sees it.
	oldIO, oldErr := ios, previewEnvErr
	t.Cleanup(func() { ios, previewEnvErr = oldIO, oldErr })
	var stderr bytes.Buffer
	ios = &iostreams.IOStreams{ErrOut: &stderr}
	previewEnvErr = output.NewError(failure.PortInUse, "unexpected startup error", "")
	defer func() {
		if got := fmt.Sprint(recover()); !strings.Contains(got, "mcp.serve emitted undeclared failure PORT_IN_USE") || stderr.Len() != 0 {
			t.Fatalf("strict check = %q, stderr = %q", got, stderr.String())
		}
	}()
	executeMCP(rawArgs{})
}

func TestMCPIntentBoundaries(t *testing.T) {
	withFreshCLI(t, func() {
		for _, argv := range []string{
			"-- mcp serve", "--profile mcp serve", "--config mcp serve", "--include mcp --read-only serve",
			"instance exec ins -- mcp serve", "--bogus mcp serve", "--read-only mcp instance list",
			"help mcp serve", "help mcp serve -o json", "schema mcp.serve -o json", "__complete mcp serve", "instance exec ins-1 -- mcp serve",
		} {
			args := strings.Fields(argv)
			if mcpIntent(args, parseRawArgs(args, true).target) {
				t.Errorf("%s mistaken for MCP startup", argv)
			}
		}
		for _, argv := range []string{
			"mcp", "mcp --include instance.list -- serve", "--bogus --config mcp serve", "--bogus -- mcp serve",
			"-h mcp serve", "--version mcp serve",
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
			"--read-only -- mcp serve",
			"-o json --read-only -- mcp serve",
		} {
			args := strings.Fields(argv)
			if !mcpIntent(args, parseRawArgs(args, true).target) {
				t.Errorf("%s missed MCP startup", argv)
			}
		}
	})
}

func TestMCPIntentPreservesOtherCommands(t *testing.T) {
	withFreshCLI(t, func() {
		rootCmd.InitDefaultHelpCmd()
		rootCmd.InitDefaultHelpFlag()
		alphabet := []string{"mcp", "serve", "instance", "list", "help", "--", "--read-only", "--include", "--bogus"}
		var visit func([]string)
		visit = func(args []string) {
			target, _, _ := rootCmd.Find(args)
			if target != rootCmd && target != mcpGroup && target != serveCmd && mcpIntent(args, target) {
				// Cobra can resolve a flag value or an argument following mcp
				// as a command. Protect all unambiguous earlier commands.
				cmd, group := slices.Index(args, target.Name()), slices.Index(args, "mcp")
				value := cmd > 0 && (args[cmd-1] == "--include" || args[cmd-1] == "--bogus")
				if group < 0 || cmd < group && !value {
					t.Fatalf("%q hijacked %s", args, target.CommandPath())
				}
			}
			if len(args) < 5 {
				for _, token := range alphabet {
					visit(append(args, token))
				}
			}
		}
		visit(nil)
	})
}
