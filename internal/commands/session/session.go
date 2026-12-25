// Package session owns the presentation of session spaces, conversations, and events.
package session

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// sessionDef adds session presentation to a generated API command.
func sessionDef(api command.APIBinding) command.Def {
	spec := api.CommandSpec()
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil || result == nil {
			return result, err
		}
		result.Text, err = sessionTextRenderer(api.Spec.ID, result.Data)
		return result, err
	})
}
