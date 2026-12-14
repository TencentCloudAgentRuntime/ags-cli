//go:build preview

package modelprovider

import (
	"context"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
)

// getDef renders one model provider.
func getDef() command.Def {
	return harnesscli.Mixed(apicli.BindingFor("model-provider.get"), nil, func(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
		request, err := env.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, response, err := env.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		provider := response.Object("ModelProvider")
		result.Text = func(w io.Writer) { harnesscli.RenderModelProvider(w, provider) }
		return result, nil
	})
}
