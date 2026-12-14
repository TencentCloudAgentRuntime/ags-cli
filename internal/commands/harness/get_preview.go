package harness

import (
	"context"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
)

// getDef renders DescribeHarness as a readable draft summary.
func getDef() command.Def {
	return harnesscli.Mixed(harnesscli.Binding("harness.get"), nil, func(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
		request, err := env.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, response, err := env.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		harness := response.Object("Harness")
		result.Text = func(w io.Writer) { harnesscli.RenderHarness(w, harness) }
		return result, nil
	})
}
