//go:build preview

package create

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Module validates the derived volume name pattern and preserves explicit nulls in text output.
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
			pattern, ok := request["VolumeNamePattern"].(string)
			if !ok || strings.Count(pattern, "${reuse_key}") != 1 {
				return nil, output.NewUsageError("INVALID_REQUEST_JSON", "VolumeNamePattern must be a string containing exactly one ${reuse_key}",
					"Pass a pattern such as 'disk-${reuse_key}' with --volume-name-pattern or in the VolumeNamePattern request field.")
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
