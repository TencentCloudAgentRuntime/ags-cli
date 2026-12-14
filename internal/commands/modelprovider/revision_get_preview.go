//go:build preview

package modelprovider

import (
	"context"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
)

// revisionGetDef renders one model provider revision.
func revisionGetDef() command.Def {
	return harnesscli.Mixed(apicli.BindingFor("model-provider.revision.get"), func(spec *command.Spec) {
		spec.Failures = append(harnesscli.RevisionFailureCodes(), "INVALID_POSITIONAL_ARG")
	}, func(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
		request, err := env.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		if err := harnesscli.ValidateRevisionNumber(request["Revision"], "model-provider"); err != nil {
			return nil, err
		}
		result, response, err := env.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		revision := response.Object("ModelProviderRevision")
		result.Text = func(w io.Writer) { harnesscli.RenderModelProvider(w, revision) }
		return result, nil
	})
}
