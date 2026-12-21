package deployment

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// detailsDef renders the Deployment returned by create, get and update.
func detailsDef(id, effect string) command.Def {
	api := apicli.BindingFor(id)
	return apicli.Handle(api, api.CommandSpec(), func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		apiRequest, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, apiRequest)
		if err != nil {
			return nil, err
		}
		response, decodeErr := apivalue.Decode(result.Data)
		if decodeErr != nil {
			return nil, decodeErr
		}
		deployment := response.Object("Deployment")
		if deployment == nil || deployment.String("DeploymentId") == "" {
			return nil, fmt.Errorf("deployment response is missing DeploymentId")
		}
		if effect != "" {
			result.Effects = append(result.Effects, output.Effect{Kind: effect, Resource: "deployment", Id: deployment.String("DeploymentId")})
		}
		result.Text = func(w io.Writer) { renderDetails(w, deployment) }
		return result, nil
	})
}
