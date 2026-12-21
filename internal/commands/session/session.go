// Package session owns the presentation of session spaces, conversations, and events.
package session

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// sessionDef adds session presentation to a generated API command.
func sessionDef(api command.APIBinding) command.Def {
	module := apicli.NewDef(api)
	module.Source = command.SourceMixedAPI
	build := module.Build
	module.Build = func(deps command.Deps) (command.Runtime, error) {
		runtime, err := build(deps)
		if err != nil {
			return runtime, err
		}
		handler := runtime.Handler
		runtime.Handler = command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
			result, err := handler.Run(ctx, req)
			if err != nil || result == nil {
				return result, err
			}
			if result.Text == nil {
				result.Text, err = sessionTextRenderer(api.Spec.ID, result.Data)
			}
			return result, err
		})
		return runtime, nil
	}
	return module
}
