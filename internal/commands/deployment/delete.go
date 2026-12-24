package deployment

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// deleteDef returns the generated delete operation with its asynchronous wait workflow.
func deleteDef() command.Def {
	api := apicli.BindingFor("deployment.delete")
	spec := api.CommandSpec()
	spec.Flags = append(spec.Flags, resourcewait.Flag())
	spec.Output = command.OutputSpec{
		DataType:    "DeleteDeploymentResponse",
		Description: "Deployment delete response.",
		Effects:     []string{"delete:deployment"},
	}
	spec.Failures = resourcewait.StatusFailureCodes()

	return apicli.Mixed(api, spec, func(deps command.Deps) (command.Runtime, error) {
		deps = deps.WithDefaults()
		cp := deps.DeploymentWait
		if cp == nil || deps.ControlPlane == nil {
			return command.Runtime{}, fmt.Errorf("deployment.delete requires Deployment control-plane support")
		}
		builder := apicli.NewRequestBuilder(api)
		executor := apicli.NewExecutor(api, deps.ControlPlane)
		waitOptions := resourcewait.OptionsFromDeps(deps)
		waitOptions.IsNotFound = cp.IsDeploymentNotFound
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
			apiRequest, err := builder.Build(req)
			if err != nil {
				return nil, err
			}
			deploymentID, _ := apiRequest["DeploymentId"].(string)
			if strings.TrimSpace(deploymentID) == "" {
				return nil, output.NewUsageError("MISSING_REQUIRED_ARG", "missing deployment id", "Provide <deployment-id>.")
			}
			result, err := executor.Execute(ctx, apiRequest)
			if err != nil {
				return nil, err
			}
			result.Effects = append(result.Effects, output.Effect{Kind: "delete", Resource: "deployment", Id: deploymentID})
			if !resourcewait.Requested(req) {
				result.Text = func(w io.Writer) { fmt.Fprintf(w, "Deployment deletion requested: %s\n", deploymentID) }
				return result, nil
			}
			if _, err := resourcewait.WaitForDeploymentDeletion(
				ctx,
				deploymentID,
				cp.GetDeployment,
				waitOptions,
			); err != nil {
				return result, err
			}
			result.Text = func(w io.Writer) { fmt.Fprintf(w, "Deployment deleted: %s\n", deploymentID) }
			return result, nil
		})}, nil
	})
}
