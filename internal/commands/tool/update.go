package tool

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func updateDef() command.Def {
	api := apicli.BindingFor("tool.update")
	spec := api.CommandSpec()
	waitFlag := resourcewait.Flag()
	waitFlag.Usage = "Wait for tool status ACTIVE or ISOLATED. Read back updated fields to verify the update."
	spec.Flags = append(spec.Flags, waitFlag)
	spec.Output = command.OutputSpec{
		DataType:    "UpdateSandboxToolResponse",
		Description: "Sandbox tool update response.",
		Effects:     []string{"update:tool"},
	}
	spec.Failures = append([]string{"MISSING_REQUIRED_FLAG", "TOOL_NOT_FOUND"}, resourcewait.StatusFailureCodes()...)
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		deps := call.Deps
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		rawRequest := req.HasRequest()
		if err := validateStorageMounts(apiReq, rawRequest); err != nil {
			return nil, err
		}
		if !rawRequest && len(apiReq) <= 1 {
			return nil, output.NewUsageError("MISSING_REQUIRED_FLAG", toolUpdateRequiredFlagMessage(api), "Provide at least one field to update.")
		}
		wait := resourcewait.Requested(req)
		getter := deps.Tools
		if wait && getter == nil {
			return nil, fmt.Errorf("tool.update --wait requires GetTool support")
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			return nil, err
		}
		toolID, _ := apiReq["ToolId"].(string)
		result.Effects = append(result.Effects, output.Effect{Kind: "update", Resource: "tool", Id: toolID})
		applyUpdateResultText(result, toolID)
		if wait {
			tool, err := resourcewait.WaitForToolWithPolicy(
				ctx,
				toolID,
				getter.GetTool,
				resourcewait.ToolPolicy(resourcewait.OperationUpdate),
				resourcewait.OptionsFromDeps(deps),
			)
			if err != nil {
				return result, err
			}
			return resourcewait.PreserveMutationMetadata(getResult(tool), result), nil
		}
		return result, nil
	})
}

func applyUpdateResultText(result *command.Result, toolID string) {
	if result == nil {
		return
	}
	if _, err := apivalue.Decode(result.Data); err != nil {
		return
	}
	result.Text = func(w io.Writer) {
		fmt.Fprintf(w, "Tool updated: %s\n", toolID)
	}
}

// validateStorageMounts preserves the tool's mount settings when users update
// an image, including when they copy an image mount from tool get into a raw request.
func validateStorageMounts(request map[string]any, rawRequest bool) error {
	value, ok := request["StorageMounts"]
	if !ok || value == nil {
		return nil
	}
	mounts, ok := value.([]any)
	if !ok {
		// Shape validation against the API contract reports non-array values.
		return nil
	}
	mountInput := "each --storage-mounts entry"
	if rawRequest {
		mountInput = "the non-Image StorageMounts entry in --request"
	}
	for index, item := range mounts {
		mount, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if rawRequest {
			source, _ := mount["StorageSource"].(map[string]any)
			if image, _ := source["Image"].(map[string]any); image != nil {
				if _, ok := mount["MountPath"].(string); ok {
					delete(mount, "MountPath")
				}
				if _, ok := mount["ReadOnly"].(bool); ok {
					delete(mount, "ReadOnly")
				}
				continue
			}
		}
		for _, field := range []string{"MountPath", "ReadOnly"} {
			if fieldValue, present := mount[field]; present && fieldValue != nil {
				return output.NewUsageError(
					"INVALID_REQUEST_JSON",
					fmt.Sprintf("StorageMounts[%d].%s cannot be changed by tool update", index, field),
					fmt.Sprintf("Omit %s from %s to keep the tool's mount configuration.", field, mountInput),
				)
			}
		}
	}
	return nil
}

func toolUpdateRequiredFlagMessage(api command.APIBinding) string {
	var flags []string
	for _, field := range api.Fields {
		if field.Required {
			continue
		}
		for _, input := range field.Inputs {
			if input.Positional || input.Flag == "" {
				continue
			}
			flags = append(flags, "--"+input.Flag)
			break
		}
	}
	return fmt.Sprintf("at least one of %s or --request must be specified", strings.Join(flags, ", "))
}
