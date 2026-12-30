package instance

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

// lookupDef returns the generated lookup contract with variadic IDs and text output.
func lookupDef() command.Def {
	api := apicli.BindingFor("instance.lookup")
	spec := api.CommandSpec()
	spec.Use = "lookup <instance-id> [instance-id...]"
	spec.Args = []command.ArgSpec{{
		Name: "instance-ids", Required: true, Repeatable: true,
		Description: "Sandbox instance IDs to look up (1 to 100).",
	}}
	// INVALID_USAGE and MISSING_REQUIRED_ARG are derived, but they precede the
	// lookup-specific codes in the published failure list.
	spec.Failures = []string{"INVALID_USAGE", "MISSING_REQUIRED_ARG", "INVALID_REQUEST_INPUT", "INTERNAL_ERROR"}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		if req.Flags["request"].Changed && len(req.Args) > 0 {
			return nil, output.NewError(failure.RequestArgConflict, "--request cannot be combined with positional instance IDs", "Pass instance IDs as positional arguments, or include InstanceIds in --request.")
		}
		if len(req.Args) > 0 {
			if err := validateIDs(req.Args, failure.InvalidUsage); err != nil {
				return nil, err
			}
		}
		request, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		if len(req.Args) > 0 {
			request["InstanceIds"] = slices.Clone(req.Args)
		} else if err := validateIDs(request["InstanceIds"], failure.InvalidRequestJSON); err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		response, err := apivalue.Decode(result.Data)
		if err != nil {
			return nil, err
		}
		if response["InstanceSet"] == nil {
			return nil, fmt.Errorf("lookup response is missing InstanceSet")
		}
		instances, err := response.ReadObjects("InstanceSet")
		if err != nil {
			return nil, err
		}
		for index, instance := range instances {
			if instance.String("InstanceId") == "" {
				return nil, fmt.Errorf("lookup response InstanceSet[%d] is missing a valid InstanceId", index)
			}
		}
		result.Text = func(w io.Writer) { renderInstances(w, instances) }
		return result, nil
	})
}

func validateIDs(value any, failureCode failure.Code) error {
	invalid := func(message string) error {
		return output.NewError(failureCode, message, "Provide 1 to 100 instance IDs, each non-empty, at most 64 bytes, and without surrounding whitespace.")
	}
	var ids []string
	if err := apivalue.Project(value, &ids); err != nil {
		return invalid("InstanceIds must be an array of strings")
	}
	if len(ids) < 1 || len(ids) > 100 {
		return invalid(fmt.Sprintf("InstanceIds must contain 1 to 100 elements, got %d", len(ids)))
	}
	for index, id := range ids {
		if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) || len(id) > 64 {
			return invalid(fmt.Sprintf("InstanceIds[%d] must be non-empty, at most 64 bytes, and without surrounding whitespace", index))
		}
	}
	return nil
}

func renderInstances(w io.Writer, instances []apivalue.Object) {
	if len(instances) == 0 {
		fmt.Fprintln(w, "No instances found")
		return
	}
	rows := make([][]string, 0, len(instances))
	for _, instance := range instances {
		rows = append(rows, []string{instance.String("InstanceId"), instance.String("ToolId"), instance.String("Status")})
	}
	textview.PrintTable(w, []string{"ID", "TOOL", "STATUS"}, rows)
}
