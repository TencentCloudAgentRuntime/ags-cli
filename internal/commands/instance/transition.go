package instance

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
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
		wait := resourcewait.Requested(req)
		getter := deps.Instances
		if wait && getter == nil {
			return nil, fmt.Errorf("%s --wait requires GetInstance support", id)
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			return nil, err
		}
		instanceID := instanceID(req, apiReq)
		result.Effects = append(result.Effects, output.Effect{Kind: "update", Resource: "instance", Id: instanceID})
		var text string
		switch op {
		case resourcewait.OperationPause:
			text, err = pauseResultText(result.Data, instanceID)
			if err != nil {
				return nil, err
			}
		case resourcewait.OperationResume:
			text = fmt.Sprintf("Instance resumed: %s", instanceID)
		case resourcewait.OperationUpdate:
			text = fmt.Sprintf("Instance updated: %s", instanceID)
		}
		result.Text = func(w io.Writer) { fmt.Fprintln(w, text) }
		if wait {
			instance, err := resourcewait.WaitForInstanceWithPolicy(
				ctx,
				instanceID,
				getter.GetInstance,
				resourcewait.InstancePolicy(op),
				resourcewait.OptionsFromDeps(deps),
			)
			if err != nil {
				return result, err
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
