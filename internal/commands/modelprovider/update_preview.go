//go:build preview

package modelprovider

import (
	"context"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
)

// updateDef wraps ModifyModelProvider with source and model shortcuts.
func updateDef() command.Def {
	return harnesscli.Mixed(apicli.BindingFor("model-provider.update"), func(spec *command.Spec) {
		spec.Flags = append(spec.Flags, harnesscli.ProviderFlags(true)...)
		spec.Flags = append(spec.Flags, harnesscli.DryRunFlag())
		// The surface codes are listed first so their published order stays
		// stable: schema derivation would otherwise append them after the
		// shortcut codes below.
		spec.Failures = harnesscli.MergeFailureCodes(
			[]string{"INVALID_USAGE", "MISSING_REQUIRED_ARG", "MISSING_CLOUD_CREDENTIALS", "REQUEST_FLAG_CONFLICT", "REQUEST_ARG_CONFLICT", "INVALID_REQUEST_JSON"},
			harnesscli.ProviderFailureCodes(), harnesscli.ProviderUpdateFailureCodes(),
			harnesscli.ModelInputFailureCodes(), harnesscli.TagFailureCodes(),
		)
	}, func(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
		request, err := harnesscli.BuildProviderRequest(req, env, true)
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
		onlyTags := len(request) == 2 && request["Tags"] != nil
		result.Text = func(w io.Writer) {
			harnesscli.RenderModelProvider(w, provider)
			if !onlyTags {
				env.Next("harnesses use this change only after 'agr harness revision create <harness-id> --publish'")
			}
		}
		return result, nil
	})
}
