package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
)

// AttachCommandRegistry attaches generated and workflow command modules to the
// process root command and registers their descriptors for schema lookup.
func AttachCommandRegistry(registry *command.Registry) error {
	registerRegistrySchemaDescriptors(registry.Descriptors())
	return cmdtree.AddTo(rootCmd, registry, command.Deps{}, cmdtree.Options{
		ModuleCommandBuilder: buildCLIRegistryCommand,
	})
}

func buildCLIRegistryCommand(module command.Module, _ command.Deps) (*cobra.Command, error) {
	cmd, err := cmdtree.BuildModuleCommand(module, command.Deps{})
	if err != nil {
		return nil, err
	}
	spec := module.Descriptor.Spec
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
		return cmd, nil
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
	return cmd, nil
}

func runRegistryModule(cmd *cobra.Command, module command.Module, spec command.Spec, args []string) (*command.Result, error) {
	deps := registryRuntimeDeps(spec.ID)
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
	format := effectiveOutput()
	globals := command.Globals{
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
	streams := IO()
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
