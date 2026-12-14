package deployment

import (
	"context"
	"io"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// listDef returns the generated API command with Deployment table rendering.
func listDef() command.Def {
	api := apicli.BindingFor("deployment.list")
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
		deployments, err := response.ReadObjects("DeploymentSet")
		if err != nil {
			return nil, err
		}
		total := len(deployments)
		if response["TotalCount"] != nil {
			total = int(response.Int64("TotalCount"))
		}
		result.Text = func(w io.Writer) { renderList(w, deployments, total, time.Now()) }
		return result, nil
	})
}
