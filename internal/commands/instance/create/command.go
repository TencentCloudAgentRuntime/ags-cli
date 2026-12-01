package create

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	instanceget "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/get"
	instanceview "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/internal/instanceview"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	ags "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ags/v20250920"
)

// Module returns this package's command module.
func Module() command.Module {
	api := APIDescriptor()
	spec := api.CommandSpec()
	spec.Flags = append(spec.Flags, resourcewait.Flag())
	for i := range spec.Flags {
		switch spec.Flags[i].Name {
		case "tool-name", "tool-id", "source-instance-id":
			spec.Flags[i].IncompatibleWith = []string{"snapshot-id"}
		case "snapshot-id":
			spec.Flags[i].IncompatibleWith = []string{"source-instance-id", "tool-id", "tool-name"}
		case "auth-mode":
			spec.Flags[i].SchemaType = "enum"
		}
	}
	spec.Output = command.OutputSpec{
		DataType:    "Instance",
		Description: "Instance create result with normalized instance data.",
		Effects:     []string{"create:instance"},
	}
	spec.Failures = append([]string{"INVALID_TOOL", "CLIENT_TOKEN_CONFLICT", "CONFLICTING_FLAGS", "MISSING_REQUIRED_FLAG", "INTERNAL_ERROR", "INSTANCE_NOT_FOUND"}, resourcewait.FailureCodes()...)
	spec.Idempotency = "client_token_cloud_only"
	spec.RequestAnyOf = [][]string{{"ToolName"}, {"ToolId"}, {"SourceInstanceId"}, {"SnapshotId"}}
	spec.RequestPropertyEnums = map[string][]string{"AuthMode": {"DEFAULT", "TOKEN", "NONE", "PUBLIC"}}
	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Generated: &command.Descriptor{
				Spec:   api.CommandSpec(),
				Groups: api.Groups,
				API:    api,
				Source: command.SourceAPICli,
			},
			Groups: api.Groups,
			API:    api,
			Source: command.SourceMixedAPI,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			builder := apicli.NewRequestBuilder(api)
			executor := apicli.NewExecutor(api, deps.ControlPlane)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				if !requestFlag(req) {
					if err := validateToolSelection(req); err != nil {
						return nil, err
					}
				}
				apiReq, err := builder.Build(req)
				if err != nil {
					return nil, err
				}
				sourceID, _ := apiReq["SourceInstanceId"].(string)
				snapshotID, _ := apiReq["SnapshotId"].(string)
				if sourceID != "" && snapshotID != "" {
					return nil, output.NewUsageError("CONFLICTING_FLAGS", "cannot specify both SourceInstanceId and SnapshotId", "Use --source-instance-id to clone an instance or --snapshot-id to restore a saved snapshot; choose one source in --request as well.")
				}
				toolID, _ := apiReq["ToolId"].(string)
				toolName, _ := apiReq["ToolName"].(string)
				if snapshotID != "" && (toolID != "" || toolName != "") {
					return nil, output.NewUsageError("CONFLICTING_FLAGS", "cannot specify ToolId or ToolName with SnapshotId", "Use --snapshot-id without --tool-id or --tool-name/-t; omit ToolId and ToolName from --request when restoring a saved snapshot.")
				}
				if mounts, _ := apiReq["StorageMounts"].([]any); sourceID != "" && len(mounts) > 0 {
					return nil, output.NewUsageError(
						"CONFLICTING_FLAGS",
						"cannot specify non-empty StorageMounts with SourceInstanceId",
						"Clones inherit the source instance's mounts. Omit --storage-mounts or omit StorageMounts from --request.",
					)
				}

				// Show spinner for interactive text mode only.
				sp := progress.NewForCLI(deps.IO.ErrOut, cli.IsJSONOutput(), cli.NonInteractive(), deps.IO.IsStderrTTY(), cli.NoColor())
				sp.Start("Creating instance...")

				result, err := executor.Execute(ctx, apiReq)
				if err != nil {
					sp.Stop("✗", "Failed to create instance")
					return nil, err
				}
				response, decodeErr := apivalue.Decode(result.Data)
				if decodeErr != nil {
					sp.Cleanup()
					return nil, decodeErr
				}
				if response.Object("Instance") == nil || response.Object("Instance").String("InstanceId") == "" {
					sp.Stop("✗", "Failed to create instance")
					return nil, output.NewCLIError(&output.Failure{
						Code:    "INTERNAL_ERROR",
						Kind:    output.KindGenericError,
						Message: "no instance returned from API",
						Hint:    "Rerun with --debug. If the issue persists, inspect the control-plane response.",
					})
				}
				sp.Stop("✓", "Instance created")
				mutationResult := instanceCreateResult(response, result)
				if !resourcewait.Requested(req) {
					return mutationResult, nil
				}
				getter, ok := deps.ControlPlane.(resourcewait.InstanceGetter)
				if !ok {
					return nil, fmt.Errorf("instance.create --wait requires GetInstance support")
				}
				instanceID := response.Object("Instance").String("InstanceId")
				if instanceID == "" {
					return nil, missingInstanceIDError()
				}
				finalInstance, err := resourcewait.WaitForInstanceWithPolicy(
					ctx,
					instanceID,
					getter.GetInstance,
					resourcewait.InstancePolicy(resourcewait.OperationCreate),
					resourcewait.OptionsFromDeps(deps),
				)
				if err != nil {
					return nil, err
				}
				return resourcewait.PreserveMutationMetadata(instanceget.Result(finalInstance), mutationResult), nil
			})}, nil
		},
	}
}

func missingInstanceIDError() error {
	return output.NewCLIError(&output.Failure{
		Code:    "INTERNAL_ERROR",
		Kind:    output.KindGenericError,
		Message: "the create response did not include an instance id",
		Hint:    "Rerun with --debug. If the issue persists, inspect the control-plane response.",
	})
}

func validateToolSelection(req command.Request) error {
	toolName := stringFlag(req, "tool-name")
	toolID := stringFlag(req, "tool-id")
	if toolName != "" && toolID != "" {
		return output.NewUsageError("CONFLICTING_FLAGS", "cannot specify both --tool-name and --tool-id", "Provide either --tool-name or --tool-id.")
	}
	if toolName == "" && toolID == "" && stringFlag(req, "source-instance-id") == "" && stringFlag(req, "snapshot-id") == "" {
		return output.NewUsageError("MISSING_REQUIRED_FLAG", "must specify --tool-name/-t, --tool-id, --source-instance-id, or --snapshot-id", "Provide a tool name or ID, --source-instance-id to clone an instance, or --snapshot-id to restore a saved snapshot.")
	}
	return nil
}

func instanceCreateResult(value any, base *command.Result) *command.Result {
	response, _ := apivalue.Decode(value)
	instance := response.Object("Instance")
	data := instanceview.CanonicalData(instance)
	data["Instance"] = instance
	data["RequestId"] = response.String("RequestId")
	apivalue.ExtendResponse(data, response, "Instance", "RequestId")
	instanceID := instance.String("InstanceId")
	return &command.Result{
		Data:      data,
		Warnings:  base.Warnings,
		Effects:   append(base.Effects, output.Effect{Kind: "create", Resource: "instance", Id: instanceID}),
		ExitCode:  base.ExitCode,
		Failure:   base.Failure,
		MetaExtra: base.MetaExtra,
		Text: func(w io.Writer) {
			renderCreatedInstance(w, instance)
		},
	}
}

func renderCreatedInstance(w io.Writer, value any) {
	var instance ags.SandboxInstance
	if err := apivalue.Project(value, &instance); err != nil {
		fmt.Fprintln(w, value)
		return
	}
	instanceID := instanceview.DerefString(instance.InstanceId)
	fmt.Fprintf(w, "Instance created: %s\n", instanceID)
	kvs := []instanceview.KeyValue{
		{Key: "ID", Value: instanceID},
		{Key: "Tool", Value: instanceview.DerefString(instance.ToolName)},
		{Key: "Status", Value: instanceview.DerefString(instance.Status)},
		{Key: "Created", Value: instanceview.DerefString(instance.CreateTime)},
	}
	if len(instance.MountOptions) > 0 {
		kvs = append(kvs, instanceview.KeyValue{Key: "MountOptions", Value: instanceview.MountOptionsSummary(instance.MountOptions)})
	}
	instanceview.PrintKV(w, kvs)
}

func requestFlag(req command.Request) bool {
	flag, ok := req.Flags["request"]
	return ok && flag.Changed && strings.TrimSpace(flag.String) != ""
}

func stringFlag(req command.Request, name string) string {
	flag, ok := req.Flags[name]
	if !ok {
		return ""
	}
	return flag.String
}
