package create

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// Module returns this package's command module.
func Module() command.Module {
	api := apicli.DescriptorFor("pre-cache-image-task.create")
	spec := api.CommandSpec()
	spec.Output.Effects = []string{"create:pre-cache-image-task"}
	spec.RequestPropertyEnums = map[string][]string{"ImageRegistryType": {"enterprise", "personal", "custom"}}
	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Generated: &command.Descriptor{
				Spec:   spec,
				Groups: api.Groups,
				API:    api,
				Source: command.SourceAPICli,
			},
			Groups: api.Groups,
			API:    api,
			Source: command.SourceMixedAPI,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			builder := apicli.NewRequestBuilder(api)
			executor := apicli.NewExecutor(api, deps.ControlPlane)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				apiReq, err := builder.Build(req)
				if err != nil {
					return nil, err
				}
				result, err := executor.Execute(ctx, apiReq)
				if err != nil {
					return nil, err
				}
				result.Text = func(w io.Writer) { fmt.Fprintln(w, "OK") }
				return result, nil
			})}, nil
		},
	}
}
