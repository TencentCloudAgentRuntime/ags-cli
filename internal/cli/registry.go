package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
)

var commandRegistry *command.Registry
var attachedChannel apimeta.Channel

// AttachCommandRegistry attaches the routing tree. The same definitions back
// schema queries and the selected command's flags and execution wrappers.
func AttachCommandRegistry(registry *command.Registry) error {
	ch := apimeta.ActiveChannel()
	if attachedChannel != "" && attachedChannel != ch {
		return fmt.Errorf("command registry already attached for %s, cannot attach %s", attachedChannel, ch)
	}
	if err := cmdtree.AddSkeletons(rootCmd, registry); err != nil {
		return err
	}
	attachedChannel = ch
	commandRegistry = registry
	invalidateSchemaCatalog()
	return nil
}

func materialize(cmd *cobra.Command) error {
	if cmd.RunE != nil || cmd.HasSubCommands() {
		return nil
	}
	def, ok := commandRegistry.Lookup(canonicalCommandID(cmd))
	if !ok {
		return nil
	}
	return configureRegistryCommand(cmd, def)
}

// MaterializeAll is for consumers of the complete Cobra surface, including
// completion and offline documentation generators.
func MaterializeAll() error {
	var walk func(*cobra.Command) error
	walk = func(parent *cobra.Command) error {
		// Bash completion enumerates each node's help flag explicitly.
		parent.InitDefaultHelpFlag()
		for _, cmd := range parent.Commands() {
			if err := materialize(cmd); err != nil {
				return err
			}
			if err := walk(cmd); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(rootCmd)
}

func configureRegistryCommand(cmd *cobra.Command, module command.Def) error {
	if err := cmdtree.ConfigureLeaf(cmd, module); err != nil {
		return err
	}
	spec := module.Spec
	baseArgs := cmd.Args
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if generateSkeleton && supportsSkeleton(spec.ID) {
			return nil
		}
		if baseArgs != nil {
			return baseArgs(cmd, args)
		}
		return nil
	}
	if !spec.SupportsJSON && !spec.SupportsNDJSON {
		cmd.RunE = WrapNoJSON(func(cmd *cobra.Command, args []string) error {
			result, err := runRegistryModule(cmd, module, spec, args)
			if err != nil || result == nil {
				return err
			}
			output.CheckFailure(spec.ID, result.Failure)
			if result.StreamDone {
				if result.ExitCode != 0 {
					return &envelopeAlreadyWritten{code: result.ExitCode, cause: result.Cause}
				}
				return nil
			}
			if result.Text != nil {
				result.Text(ios.Out)
			}
			if result.ExitCode != 0 {
				return &envelopeAlreadyWritten{code: result.ExitCode, cause: resultDiagnosticCause(FromCommandResult(result))}
			}
			return nil
		})
		return nil
	}
	cmd.RunE = Wrap(spec.ID, func(cmd *cobra.Command, args []string) (*CmdResult, error) {
		if generateSkeleton {
			if requestValue, _ := cmd.Flags().GetString("request"); requestValue != "" {
				return nil, output.NewUsageError("REQUEST_FLAG_CONFLICT", "--generate-skeleton cannot be used with --request", "Use one input mode.")
			}
			return skeletonResult(spec.ID)
		}
		result, err := runRegistryModule(cmd, module, spec, args)
		if err != nil {
			return nil, err
		}
		return FromCommandResult(result), nil
	})
	return nil
}

func runRegistryModule(cmd *cobra.Command, module command.Def, spec command.Spec, args []string) (*command.Result, error) {
	return runRegistryModuleWithDeps(cmd, module, spec, args, registryRuntimeDeps(spec.ID))
}

func runRegistryModuleWithDeps(cmd *cobra.Command, module command.Def, spec command.Spec, args []string, deps command.Deps) (*command.Result, error) {
	runtime, err := module.Build(deps)
	if err != nil {
		return nil, err
	}
	if runtime.Handler == nil {
		return nil, fmt.Errorf("command %q runtime missing handler", spec.ID)
	}
	req, err := cmdtree.BuildRequest(cmd, spec, args, deps)
	if err != nil {
		return nil, err
	}
	return runtime.Handler.Run(cmd.Context(), req)
}

func registryRuntimeDeps(commandID string) command.Deps {
	return newRuntimeDeps(commandID, IO(), runtimeGlobals())
}

func runtimeGlobals() command.Globals {
	format := effectiveOutput()
	return command.Globals{
		Output:               format,
		IsJSON:               format == "json",
		IsNDJSON:             format == "ndjson",
		NonInteractive:       nonInteractive,
		NoColor:              noColor,
		Debug:                debugFlag,
		DebugExplicit:        debugFlagExplicit,
		ConfigFile:           cfgFile,
		Region:               region,
		Domain:               domain,
		CloudEndpoint:        cloudEndpoint,
		CloudEndpointChanged: rootCmd.PersistentFlags().Changed("cloud-endpoint"),
		SecretID:             secretID,
		SecretKey:            secretKey,
		Token:                config.GetToken(),
		GenerateSkeleton:     generateSkeleton,
	}
}

func newRuntimeDeps(commandID string, streams *iostreams.IOStreams, globals command.Globals) command.Deps {
	cfg := *config.Get()
	deps := command.Deps{
		Globals:                 globals,
		Config:                  &cfg,
		IO:                      streams,
		ClassifyError:           ClassifyCLIError,
		DiagnosticWriter:        DiagnosticWriter,
		Sandbox:                 sandbox.ConnectWithCache,
		AcquireInstanceToken:    sandbox.AcquireInstanceToken,
		GetCachedTokenOrAcquire: sandbox.GetCachedTokenOrAcquire,
		OverlayCreate:           overlay.CloudCreate,
		OverlayDelete:           overlay.CloudDelete,
	}
	if commandID == "api.call" {
		deps.RawAPI = controlplane.RawAPIClient{}
	} else {
		sdk := &controlplane.SDK{Warnf: deps.Stderr}
		deps.ControlPlane = sdk
		deps.Instances, deps.Tools = sdk, sdk
		deps.InstanceDeletion, deps.ToolDeletion, deps.NotFound = sdk, sdk, sdk
		deps.Deployments, deps.DeploymentWait = sdk, sdk
	}
	if streams != nil {
		deps.Stdin = streams.In
	}
	deps.NewSpinner = func() *progress.Spinner {
		if streams == nil {
			return progress.Nop()
		}
		return progress.NewForCLI(streams.ErrOut, globals.IsJSON || globals.IsNDJSON, globals.NonInteractive, streams.IsStderrTTY(), globals.NoColor)
	}
	return deps
}
