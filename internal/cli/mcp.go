package cli

import (
	"errors"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var serveSpec = command.Spec{
	ID: "mcp.serve", Path: []string{"mcp", "serve"}, Use: "serve", Short: "Serve AGR tools over MCP stdio",
	LocalOnly: true, Unattended: true,
	Flags: []command.FlagSpec{
		{Name: "read-only", Type: command.FlagBool, Usage: "Only expose audited read-only tools"},
		{Name: "include", Type: command.FlagStringArray, Usage: "Expose only the listed canonical command IDs (repeatable, replaces the default set)"},
		{Name: "allow-dir", Type: command.FlagStringArray, Usage: "Trust a local directory for uploads and downloads (repeatable, disabled by default)"},
	},
	Failures: []string{"CONFIRMATION_REQUIRED", "LOCAL_FILE_ACCESS_DISABLED", "OUTPUT_TOO_LARGE", "INVALID_REQUEST_INPUT", "INVALID_LOCAL_PATH"},
}

var mcpGroup, serveCmd *cobra.Command

func init() {
	mcpGroup = &cobra.Command{Use: "mcp", Short: "Connect an MCP host to AGR", Long: `Configure Claude Desktop or an IDE MCP host to launch AGR on demand.

Claude Desktop configuration
  {"mcpServers":{"agr":{"command":"agr","args":["mcp","serve","--read-only"]}}}

Use the returned instance ID to execute code, transfer files or delete the
instance. Require host approval for each destructive tool. Deletion also
requires confirm=true unless dry_run=true.`, Example: exampleBlocks("agr mcp serve --read-only", "agr mcp serve --include instance.list --include instance.get")}
	serveCmd = &cobra.Command{Use: serveSpec.Use, Short: serveSpec.Short, Args: cobra.NoArgs, RunE: serveMCP,
		Long: `Start a stdio MCP server with instance and tool queries, instance creation,
execution, file transfers, deletion and agr_search. No credentials are needed
to list tools. Repeat --include once per command ID to replace the default set.

The server reserves stdout for JSON-RPC. Startup errors go to stderr.
--debug-log is ignored and no debug log file is created.
Prefer string progressToken values. Send calls with large output as standalone
requests outside legacy batches.

Only authorize trusted directories. Supply an absolute local_path under an
authorized directory. Inline transfers support 2 MiB, local uploads 32 MiB and local
downloads 64 MiB. Downloads refuse to overwrite by default. Remote execution
has a two-minute timeout and a 4 MiB response limit. A timeout or cancellation
does not guarantee that a remote operation was rolled back.`,
		Example: exampleBlocks("agr mcp serve", "agr mcp serve --read-only", "Example - Select specific tools:\n  agr mcp serve --include instance.list --include tool.get", "agr mcp serve --allow-dir /workspace")}
	if err := cmdtree.RegisterLeafFlags(serveCmd, serveSpec); err != nil {
		panic(err)
	}
	mcpGroup.Args = cobra.NoArgs
	mcpGroup.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	mcpGroup.AddCommand(serveCmd)
	rootCmd.AddCommand(mcpGroup)
	registerBuiltinSchemaDef(command.Def{Spec: serveSpec, Source: command.SourceBuiltin})
}

func serveMCP(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	flags := cmd.Flags()
	readOnly, _ := flags.GetBool("read-only")
	// GetStringArray converts through CSV, collapsing [""] into []. An
	// explicitly empty allowlist must never enable the default tools.
	include := flags.Lookup("include").Value.(pflag.SliceValue).GetSlice()
	dirs := flags.Lookup("allow-dir").Value.(pflag.SliceValue).GetSlice()
	return mcpserver.ServeStdio(ctx, commandRegistry, mcpserver.Options{Config: config.Snapshot(), Version: Version, ReadOnly: readOnly, Include: include, AllowDirs: dirs})
}

type probeValue struct{}

func (probeValue) String() string   { return "" }
func (probeValue) Type() string     { return "string" }
func (probeValue) Set(string) error { return nil }

// Give serve flags their real arity at every level for discovery only.
// Cobra still validates the original argv against the real command tree.
var mcpProbe = sync.OnceValue(func() *cobra.Command {
	root := &cobra.Command{Use: rootCmd.Name(), Args: cobra.ArbitraryArgs}
	group := &cobra.Command{Use: mcpGroup.Name(), Args: cobra.ArbitraryArgs}
	group.AddCommand(&cobra.Command{Use: serveCmd.Name(), Args: cobra.ArbitraryArgs})
	root.AddCommand(group)
	rootCmd.InitDefaultHelpFlag()
	flags := root.PersistentFlags()
	add := func(f *pflag.Flag) {
		if flags.Lookup(f.Name) == nil {
			flags.AddFlag(&pflag.Flag{Name: f.Name, Shorthand: f.Shorthand, NoOptDefVal: f.NoOptDefVal, Value: probeValue{}})
		}
	}
	rootCmd.PersistentFlags().VisitAll(add)
	rootCmd.LocalNonPersistentFlags().VisitAll(add)
	serveCmd.LocalNonPersistentFlags().VisitAll(add)
	return root
})

func mcpIntent(args []string, target *cobra.Command) bool {
	if target == mcpGroup || target == serveCmd {
		return true
	}
	if len(args) == 0 || !strings.HasPrefix(args[0], "-") || !slices.Contains(args, "mcp") {
		return false
	}
	// The real tree can mistake a serve flag's value for another command.
	// Probe with the correct arities, then also try unknown flags without
	// values (Cobra otherwise consumes the following flag as a value).
	probe := mcpProbe()
	found, _, _ := probe.Find(args)
	if found.Name() == "serve" || found.Name() == "mcp" && target == rootCmd {
		return true
	}
	flags := pflag.NewFlagSet("mcp-intent", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	probe.PersistentFlags().VisitAll(func(f *pflag.Flag) {
		copy := *f
		flags.AddFlag(&copy)
	})
	var raw rawArgs
	ambiguous := raw.recoverFlagArgs(flags, args)
	serveFlags := flags.Changed("include") || flags.Changed("allow-dir") || flags.Changed("read-only")
	servePath := func(pos []string) bool {
		return len(pos) >= 2 && pos[0] == "mcp" && pos[1] == "serve"
	}
	if (!ambiguous || serveFlags) && (servePath(raw.positionals) || slices.Equal(raw.positionals, []string{"mcp"})) {
		return true
	}
	// Also try pflag's recovery: it consumes an unknown flag's value only if
	// the next token does not start with '-'. Preserve ordinary CLI errors such
	// as "--profile mcp serve" and only inspect positionals after '--' when
	// explicit serve flags are present.
	flags.ParseErrorsAllowlist.UnknownFlags = true
	if flags.Parse(args) != nil {
		return false
	}
	pos := flags.Args()
	if dash := flags.ArgsLenAtDash(); dash >= 0 && !serveFlags {
		pos = pos[:dash]
	}
	return servePath(pos)
}

func writeMCPFailure(id string, err error) int {
	var writeErr *stdoutWriteError
	if errors.As(err, &writeErr) {
		return reportStdoutFailure(id, writeErr.effects, nil)
	}
	cliErr := sanitizedOrClassifyCLIError(err)
	if id == serveSpec.ID && cliErr.Failure.Code == "INTERNAL_ERROR" {
		cliErr.Failure.Hint = "Check the MCP client protocol version and stdio messages."
	}
	// The group supports JSON help and jq. Preserve the CLI's filter errors
	// without ever sending a failed envelope to the protocol stream.
	if id == "mcp" && isJSON() && jqExpr != "" && cliErr.Failure.Code != "INVALID_JQ_EXPRESSION" {
		env := output.NewFailedEnvelope(id, cliErr.Failure, config.GetBackend(), 0)
		if renderErr := renderEnvelope(io.Discard, env, jqExpr); renderErr != nil {
			cliErr = sanitizedOrClassifyCLIError(classifyEnvelopeRenderError(renderErr))
		}
	}
	output.CheckFailure(id, cliErr.Failure)
	writeFailureText(ios.ErrOut, cliErr.Failure)
	return cliErr.ExitCode
}

// Run before debug logging, preview notices, update checks and error rendering.
// A configured JSON default belongs to the CLI renderer, never the transport.
func executeMCP(raw rawArgs) int {
	id := serveSpec.ID
	if raw.target == mcpGroup {
		id = mcpGroup.Name()
	}
	if previewEnvErr != nil {
		return writeMCPFailure(id, previewEnvErr)
	}
	if raw.target == serveCmd && !raw.hasEnabledHelpFlag() {
		skeleton, _ := strconv.ParseBool(raw.flagValue("generate-skeleton"))
		if skeleton || raw.hasFlag("jq") || raw.hasFlag("output") && raw.flagValue("output") != "text" {
			return writeMCPFailure(id, output.NewError(failure.UnsupportedOutput, "mcp serve reserves stdout for JSON-RPC", "Omit -o, --jq and --generate-skeleton."))
		}
	}
	cmd, err := rootCmd.ExecuteC()
	previousCommand = cmd
	if err != nil {
		return writeMCPFailure(id, err)
	}
	return 0
}
