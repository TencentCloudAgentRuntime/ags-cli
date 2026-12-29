package cli

import (
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/spf13/cobra"
)

func init() {
	completionCmd := &cobra.Command{
		Use:   "completion [bash|zsh|fish|powershell]",
		Short: "Generate shell completion script",
		Long:  "Generate shell completion scripts for agr.",
		Example: exampleBlocks(
			"agr completion bash > /etc/bash_completion.d/agr",
			`agr completion zsh > "${fpath[1]}/_agr"`,
			"agr completion fish > ~/.config/fish/completions/agr.fish",
			"agr completion powershell > agr.ps1",
		),
		Args:      requireOnePositional("shell", "Run 'agr completion bash' (supported shells: bash, zsh, fish, powershell)."),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
	}
	completionCmd.RunE = WrapNoJSON(func(cmd *cobra.Command, args []string) error {
		if err := MaterializeAll(); err != nil {
			return err
		}
		switch args[0] {
		case "bash":
			return rootCmd.GenBashCompletion(ios.Out)
		case "zsh":
			return rootCmd.GenZshCompletion(ios.Out)
		case "fish":
			return rootCmd.GenFishCompletion(ios.Out, true)
		case "powershell":
			return rootCmd.GenPowerShellCompletionWithDesc(ios.Out)
		default:
			supported := strings.Join(cmd.ValidArgs, ", ")
			return output.NewError(failure.InvalidShell, "unsupported shell: "+args[0]+" (supported: "+supported+")", "Supported shells: "+supported+".")
		}
	})
	rootCmd.AddCommand(completionCmd)
	registerBuiltinSchemaDef(command.Def{
		Spec: command.Spec{
			ID:                  "completion",
			SkipConfigPreflight: true,
			Path:                []string{"completion"},
			Use:                 "completion [bash|zsh|fish|powershell]",
			Short:               "Generate shell completion script",
			Args:                []command.ArgSpec{{Name: "shell", Required: true}},
			SupportsJSON:        false,
			Unattended:          true,
			Failures:            []string{"INVALID_SHELL"},
		},
		Source: command.SourceBuiltin,
	})
}
