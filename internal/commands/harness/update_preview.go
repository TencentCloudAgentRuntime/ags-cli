//go:build preview

package harness

import (
	"context"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
)

// updateDef wraps ModifyHarness with the shared spec shortcuts. It edits only the
// draft and points to the revision step that makes the change live.
func updateDef() command.Def {
	return harnesscli.Mixed(apicli.BindingFor("harness.update"), func(spec *command.Spec) {
		spec.Flags = append(spec.Flags, harnesscli.SpecFlags(true)...)
		spec.Flags = append(spec.Flags, harnesscli.DryRunFlag())
		// The surface codes are listed first so their published order stays
		// stable: schema derivation would otherwise append them after the
		// shortcut codes below.
		spec.Failures = harnesscli.MergeFailureCodes(
			[]string{"INVALID_USAGE", "MISSING_REQUIRED_ARG", "MISSING_CLOUD_CREDENTIALS", "REQUEST_FLAG_CONFLICT", "REQUEST_ARG_CONFLICT", "INVALID_REQUEST_JSON", "INVALID_JSON_FLAG"},
			harnesscli.SpecFailureCodes(), harnesscli.SpecUpdateFailureCodes(),
			harnesscli.ModelRefFailureCodes(), harnesscli.TagFailureCodes(),
			harnesscli.FileInputFailureCodes(), harnesscli.StdinFailureCodes(),
			harnesscli.MCPFailureCodes(),
		)
	}, runUpdate)
}

func runUpdate(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
	request, err := harnesscli.BuildUpdateRequest(req, env)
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
	harness := response.Object("Harness")
	harnessID := harness.String("HarnessId")
	onlyTags := len(request) == 2 && request["Tags"] != nil
	result.Text = func(w io.Writer) {
		harnesscli.RenderHarness(w, harness)
		if !onlyTags {
			env.Next("draft updated but not live; run 'agr harness revision create %s --publish --wait'", harnessID)
		}
	}
	return result, nil
}
