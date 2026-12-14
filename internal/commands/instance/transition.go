package instance

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
)

// transitionDef sends a single mutation before optionally waiting for its outcome.
func transitionDef(op resourcewait.Operation) command.Def {
	id := "instance." + string(op)
	api := apicli.BindingFor(id)
	spec := api.CommandSpec()
	spec.Flags = append(spec.Flags, resourcewait.Flag())
	spec.Output.Effects = []string{"update:instance"}
	// MISSING_REQUIRED_ARG is derived, but it precedes INVALID_USAGE in the
	// published failure list, so the order is pinned here.
	failures := resourcewait.FailureCodes()
	if op == resourcewait.OperationUpdate {
		failures = resourcewait.StatusFailureCodes()
	}
	spec.Failures = append([]string{"MISSING_REQUIRED_ARG", "INSTANCE_NOT_FOUND"}, failures...)
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		deps := call.Deps
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			return nil, err
		}
		instanceID := instanceID(req, apiReq)
		result.Text = func(w io.Writer) {
			switch op {
			case resourcewait.OperationPause:
				fmt.Fprintln(w, pauseResultText(result.Data, instanceID))
			case resourcewait.OperationResume:
				fmt.Fprintf(w, "Instance resumed: %s\n", instanceID)
			case resourcewait.OperationUpdate:
				fmt.Fprintf(w, "Instance updated: %s\n", instanceID)
			}
		}
		if resourcewait.Requested(req) {
			getter := deps.Instances
			if getter == nil {
				return nil, fmt.Errorf("%s --wait requires GetInstance support", id)
			}
			instance, err := resourcewait.WaitForInstanceWithPolicy(
				ctx,
				instanceID,
				getter.GetInstance,
				resourcewait.InstancePolicy(op),
				resourcewait.OptionsFromDeps(deps),
			)
			if err != nil {
				return nil, err
			}
			return resourcewait.PreserveMutationMetadata(getResult(instance), result), nil
		}
		return result, nil
	})
}

func instanceID(req command.Request, apiReq map[string]any) string {
	if id, _ := apiReq["InstanceId"].(string); id != "" {
		return id
	}
	if id := req.ArgValues["instance-id"]; id != "" {
		return id
	}
	if len(req.Args) > 0 {
		return req.Args[0]
	}
	return ""
}
