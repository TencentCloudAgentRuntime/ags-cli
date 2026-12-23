package instance

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

func createDef() command.Def {
	api := apicli.BindingFor("instance.create")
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
	spec.Failures = append([]string{"CLIENT_TOKEN_CONFLICT", "CONFLICTING_FLAGS", "INTERNAL_ERROR", "INSTANCE_NOT_FOUND"}, resourcewait.FailureCodes()...)
	spec.Idempotency = "client_token_cloud_only"
	spec.RequestAnyOf = [][]string{{"ToolName"}, {"ToolId"}, {"SourceInstanceId"}, {"SnapshotId"}}
	spec.RequestPropertyEnums = map[string][]string{"AuthMode": {"DEFAULT", "TOKEN", "NONE", "PUBLIC"}}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		deps := call.Deps
		if !req.HasRequest() {
			if err := validateToolSelection(req); err != nil {
				return nil, err
			}
		}
		apiReq, err := call.Builder.Build(req)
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
		sp := deps.Spinner()
		sp.Start("Creating instance...")

		result, err := call.Executor.Execute(ctx, apiReq)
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
		getter := deps.Instances
		if getter == nil {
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
			// The CLI renders the wait error alone. Embedded callers can also
			// report the confirmed creation without issuing another mutation.
			return mutationResult, err
		}
		return resourcewait.PreserveMutationMetadata(getResult(finalInstance), mutationResult), nil
	})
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
	toolName := req.Flags["tool-name"].String
	toolID := req.Flags["tool-id"].String
	if toolName != "" && toolID != "" {
		return output.NewUsageError("CONFLICTING_FLAGS", "cannot specify both --tool-name and --tool-id", "Provide either --tool-name or --tool-id.")
	}
	if toolName == "" && toolID == "" && req.Flags["source-instance-id"].String == "" && req.Flags["snapshot-id"].String == "" {
		return output.NewUsageError("MISSING_REQUIRED_FLAG", "must specify --tool-name/-t, --tool-id, --source-instance-id, or --snapshot-id", "Provide a tool name or ID, --source-instance-id to clone an instance, or --snapshot-id to restore a saved snapshot.")
	}
	return nil
}

func instanceCreateResult(response apivalue.Object, base *command.Result) *command.Result {
	instance := response.Object("Instance")
	data := canonicalData(instance)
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

func renderCreatedInstance(w io.Writer, instance apivalue.Object) {
	instanceID := instance.String("InstanceId")
	fmt.Fprintf(w, "Instance created: %s\n", instanceID)
	kvs := []textview.KeyValue{
		{Key: "ID", Value: instanceID},
		{Key: "Tool", Value: instance.String("ToolName")},
		{Key: "Status", Value: instance.String("Status")},
		{Key: "Created", Value: instance.String("CreateTime")},
	}
	if mounts := instance.Objects("MountOptions"); len(mounts) > 0 {
		kvs = append(kvs, textview.KeyValue{Key: "MountOptions", Value: mountOptionsSummary(mounts)})
	}
	textview.PrintKV(w, kvs)
}
