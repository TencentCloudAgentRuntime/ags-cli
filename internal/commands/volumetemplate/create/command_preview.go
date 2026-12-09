//go:build preview

package create

import (
	"context"
	"encoding/json"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// Module renders the full API response in text mode, preserving explicit nulls.
func Module() command.Module {
	api := APIDescriptor()
	module := apicli.NewModule(api)
	module.Build = func(deps command.Deps) (command.Runtime, error) {
		builder := apicli.NewRequestBuilder(api)
		executor := apicli.NewExecutor(api, deps.ControlPlane)
		return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
			request, err := builder.Build(req)
			if err != nil {
				return nil, err
			}
			result, err := executor.Execute(ctx, request)
			if err != nil {
				return nil, err
			}
			result.Text = func(w io.Writer) {
				encoder := json.NewEncoder(w)
				encoder.SetIndent("", "  ")
				_ = encoder.Encode(result.Data)
			}
			return result, nil
		})}, nil
	}
	return module
}
