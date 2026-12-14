package cli

import (
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var mcpReadOnly bool

func init() {
	cmd := &cobra.Command{
		Use:     "mcp",
		Short:   "Serve AGR tools over MCP stdio",
		Long:    "Serve AGR commands over MCP stdio. By default mutations run without TTY confirmation prompts. Use --read-only to restrict execution.",
		Example: exampleBlocks("agr mcp --read-only", "agr mcp"),
		Args:    cobra.NoArgs,
		RunE:    runMCP,
	}
	const usage = "Restrict agr_run to read-only commands"
	cmd.Flags().BoolVar(&mcpReadOnly, "read-only", false, usage)
	rootCmd.AddCommand(cmd)
	registerBuiltinSchemaDef(command.Def{
		Source: command.SourceBuiltin,
		Spec: command.Spec{
			ID: "mcp", Path: []string{"mcp"}, Use: cmd.Use, Short: cmd.Short,
			Unattended: true,
			Flags:      []command.FlagSpec{{Name: "read-only", Type: command.FlagBool, Usage: usage}},
			Failures:   []string{"INVALID_USAGE", "UNSUPPORTED_OUTPUT"},
		},
	})
}

func runMCP(cmd *cobra.Command, _ []string) error {
	if hasExplicitJSONOutput(cmd) {
		return output.NewUsageError("UNSUPPORTED_OUTPUT", "this command does not support -o json or -o ndjson", "Use stdio transport without -o json or -o ndjson, or run 'agr schema -o json' for machine-readable command metadata.")
	}
	// Only the transport owns process stdin/stdout. Protect the protocol even
	// from helpers that bypass the per-call streams, preserving the debug tee.
	protoIn, protoOut := os.Stdin, os.Stdout
	origIOSIn, origIOSOut := ios.In, ios.Out
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer func() { _ = devNull.Close() }()
	os.Stdin, os.Stdout = devNull, os.Stderr
	ios.In, ios.Out = devNull, ios.ErrOut
	defer func() {
		os.Stdin, os.Stdout = protoIn, protoOut
		ios.In, ios.Out = origIOSIn, origIOSOut
	}()
	if err := MaterializeAll(); err != nil {
		return err
	}
	catalog := buildSchemaCatalog(rootCmd)
	return newMCPServer(catalog, mcpReadOnly).Run(cmd.Context(), &mcp.IOTransport{Reader: protoIn, Writer: protoOut})
}
