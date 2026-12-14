package apikey

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func deleteDef() command.Def {
	api := apicli.BindingFor("apikey.delete")
	spec := api.CommandSpec()
	spec.Output = command.OutputSpec{
		DataType:    "APIKeyDeleteData",
		Description: "API key delete result.",
		Effects:     []string{"delete:apikey"},
	}
	spec.Failures = []string{"MISSING_REQUIRED_ARG"}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			return nil, err
		}
		keyID := keyID(req, apiReq)
		result.Data = map[string]any{"KeyId": keyID}
		result.Effects = append(result.Effects, output.Effect{Kind: "delete", Resource: "apikey", Id: keyID})
		result.Text = func(w io.Writer) {
			fmt.Fprintf(w, "API key deleted: %s\n", keyID)
		}
		return result, nil
	})
}

func keyID(req command.Request, apiReq map[string]any) string {
	if id, _ := apiReq["KeyId"].(string); id != "" {
		return id
	}
	if id := req.ArgValues["key-id"]; id != "" {
		return id
	}
	if len(req.Args) > 0 {
		return req.Args[0]
	}
	return ""
}
