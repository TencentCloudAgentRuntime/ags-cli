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
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func createDef() command.Def {
	api := apicli.BindingFor("tool.create")
	spec := api.CommandSpec()
	spec.Flags = append(spec.Flags, resourcewait.Flag())
	spec.Output.DataType = "Tool"
	spec.Output.Description = "Sandbox tool create result."
	spec.Failures = append([]string{"CLIENT_TOKEN_CONFLICT", "MISSING_REQUIRED_FLAG", "INTERNAL_ERROR", "TOOL_NOT_FOUND"}, resourcewait.FailureCodes()...)
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		deps := call.Deps
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		if !req.HasRequest() {
			if err := validateConvenienceRequest(apiReq); err != nil {
				return nil, err
			}
		}

		wait := resourcewait.Requested(req)
		getter := deps.Tools
		if wait && getter == nil {
			return nil, fmt.Errorf("tool.create --wait requires GetTool support")
		}
		// Show spinner for interactive text mode only.
		sp := deps.Spinner()
		sp.Start("Creating tool...")

		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			sp.Stop("✗", "Failed to create tool")
			return nil, err
		}

		if applyCreateResultText(result, req) {
			sp.Stop("✓", "Tool created")
		} else {
			// Response type mismatch or missing ToolId — cannot confirm success.
			sp.Cleanup()
			return nil, missingToolIDError()
		}
		if wait {
			response, decodeErr := apivalue.Decode(result.Data)
			if decodeErr != nil || response.String("ToolId") == "" {
				return nil, missingToolIDError()
			}
			tool, err := resourcewait.WaitForToolWithPolicy(
				ctx,
				response.String("ToolId"),
				getter.GetTool,
				resourcewait.ToolPolicy(resourcewait.OperationCreate),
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

func missingToolIDError() error {
	return output.NewCLIError(&output.Failure{
		Code:    string(failure.InternalError),
		Kind:    output.KindGenericError,
		Message: "the create response did not include a tool id",
		Hint:    "Rerun with --debug. If the issue persists, inspect the control-plane response.",
	})
}

// applyCreateResultText enriches the command result with text rendering and
// effects when the response is a valid CreateSandboxToolResponseParams with a
// non-empty ToolId. Returns true if the response was confirmed valid.
func applyCreateResultText(result *command.Result, req command.Request) bool {
	if result == nil {
		return false
	}
	response, decodeErr := apivalue.Decode(result.Data)
	if decodeErr != nil {
		return false
	}
	toolID := response.String("ToolId")
	if toolID == "" {
		return false
	}
	result.Effects = append(result.Effects, output.Effect{Kind: "create", Resource: "tool", Id: toolID})
	result.Text = func(w io.Writer) {
		fmt.Fprintf(w, "Tool created: %s\n", toolID)
		if req.HasRequest() {
			return
		}
		printCreationDetails(w, []kv{
			{key: "ID", value: toolID},
			{key: "Name", value: req.Flags["tool-name"].String},
			{key: "Type", value: req.Flags["tool-type"].String},
			{key: "Description", value: req.Flags["description"].String},
		})
	}
	return true
}

type kv struct {
	key   string
	value string
}

func printCreationDetails(w io.Writer, pairs []kv) {
	for _, pair := range pairs {
		if pair.value == "" {
			continue
		}
		fmt.Fprintf(w, "%-14s %s\n", pair.key+":", pair.value)
	}
}

func validateConvenienceRequest(req map[string]any) error {
	if strings.TrimSpace(stringValue(req["ToolName"])) == "" {
		return output.NewError(failure.MissingRequiredFlag, "tool name (-n/--tool-name) is required", "Provide a non-empty value for --tool-name.")
	}
	if strings.TrimSpace(stringValue(req["ToolType"])) == "" {
		return output.NewError(failure.MissingRequiredFlag, "tool type (-t/--tool-type) is required", "Provide a non-empty value for --tool-type.")
	}
	if mounts, ok := req["StorageMounts"]; ok && collectionLen(mounts) > 0 && strings.TrimSpace(stringValue(req["RoleArn"])) == "" {
		return output.NewError(failure.MissingRequiredFlag, "--role-arn is required when --storage-mounts is specified", "Provide --role-arn when using --storage-mounts.")
	}
	return nil
}

func collectionLen(value any) int {
	switch v := value.(type) {
	case []any:
		return len(v)
	case []map[string]any:
		return len(v)
	default:
		rv := fmt.Sprintf("%v", value)
		if rv == "[]" || rv == "<nil>" {
			return 0
		}
		return 1
	}
}

func stringValue(value any) string {
	s, _ := value.(string)
	return s
}
