//go:build preview

package modelprovider

import (
	"context"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
)

// createDef wraps CreateModelProvider with source and model shortcuts.
func createDef() command.Def {
	return harnesscli.Mixed(apicli.BindingFor("model-provider.create"), func(spec *command.Spec) {
		spec.Flags = append(spec.Flags, harnesscli.ProviderFlags(false)...)
		spec.Flags = append(spec.Flags, harnesscli.DryRunFlag())
		// The surface codes are listed first so their published order stays
		// stable: schema derivation would otherwise append them after the
		// shortcut codes below.
		spec.Failures = harnesscli.MergeFailureCodes(
			[]string{"INVALID_USAGE", "MISSING_CLOUD_CREDENTIALS", "REQUEST_FLAG_CONFLICT", "INVALID_REQUEST_JSON"},
			harnesscli.ProviderFailureCodes(), harnesscli.ModelInputFailureCodes(),
			harnesscli.TagFailureCodes(),
		)
	}, func(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
		request, err := harnesscli.BuildProviderRequest(req, env, false)
		if err != nil {
			return nil, err
		}
		if harnesscli.Bool(req, "dry-run") {
			return env.DryRun(request), nil
		}
		result, response, err := env.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		provider := response.Object("ModelProvider")
		result.Text = func(w io.Writer) {
			harnesscli.RenderModelProvider(w, provider)
			env.Next("agr harness create --model %s:<model-id> ...", provider.String("ModelProviderId"))
		}
		return result, nil
	})
}
