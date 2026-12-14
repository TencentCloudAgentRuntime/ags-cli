//go:build preview

package harness

import (
	"context"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
)

// revisionListDef renders the revision history as a table.
func revisionListDef() command.Def {
	return harnesscli.Mixed(apicli.BindingFor("harness.revision.list"), nil, func(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
		request, err := env.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, response, err := env.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		revisions, err := response.ReadObjects("HarnessRevisionSet")
		if err != nil {
			return nil, err
		}
		total := int(response.Int64("TotalCount"))
		result.Text = func(w io.Writer) { harnesscli.RenderRevisionList(w, revisions, total) }
		return result, nil
	})
}
