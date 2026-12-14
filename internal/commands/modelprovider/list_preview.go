//go:build preview

package modelprovider

import (
	"context"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
)

var filters = []harnesscli.FilterFlag{
	{Flag: "name", Filter: "model-provider-name", Usage: "Exact model provider name"},
	{Flag: "name-like", Filter: "model-provider-name-like", Usage: "Literal substring of the model provider name"},
	{Flag: "type", Filter: "type", Usage: "Source type", Values: []string{"OPENAI_COMPATIBLE", "TOKENHUB"}},
}

// listDef wraps DescribeModelProviderList with filter shortcuts and --all.
func listDef() command.Def {
	return harnesscli.Mixed(apicli.BindingFor("model-provider.list"), func(spec *command.Spec) {
		spec.Flags = append(spec.Flags, harnesscli.FilterFlags(filters)...)
		spec.Failures = harnesscli.ListFailureCodes()
	}, func(ctx context.Context, req command.Request, env harnesscli.Env) (*command.Result, error) {
		return harnesscli.List(ctx, req, env, harnesscli.ListOptions{
			Filters:       filters,
			SetField:      "ModelProviderSet",
			IDField:       "ModelProviderId",
			ResourceLabel: "model providers",
			Exclusive:     [2]string{"name", "name-like"},
			Render:        func(w io.Writer, items []harnesscli.Item, total int) { harnesscli.RenderProviderList(w, items, total) },
		})
	})
}
