package apikey

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

func listDef() command.Def {
	api := apicli.BindingFor("apikey.list")
	spec := api.CommandSpec()
	spec.Output = command.OutputSpec{
		DataType:    "APIKeyListData",
		Description: "API key list with normalized items.",
		Effects:     []string{"read:apikey"},
	}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		apiReq, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, apiReq)
		if err != nil {
			return nil, err
		}
		response, decodeErr := apivalue.Decode(result.Data)
		if decodeErr != nil {
			return nil, decodeErr
		}
		keys, err := response.ReadObjects("APIKeySet")
		if err != nil {
			return nil, err
		}
		result.Data = apiKeyListData(response, keys)
		result.Text = func(w io.Writer) {
			renderAPIKeyList(w, keys)
		}
		return result, nil
	})
}

func apiKeyListData(response apivalue.Object, keys []apivalue.Object) map[string]any {
	items := make([]map[string]any, len(keys))
	for i, key := range keys {
		items[i] = map[string]any(key)
		for _, field := range []string{"KeyId", "Name", "Status", "MaskedKey", "CreatedAt"} {
			if key[field] == nil {
				items[i][field] = ""
			}
		}
	}
	return apivalue.ExtendResponse(map[string]any{"Items": items}, response, "APIKeySet", "RequestId")
}

func renderAPIKeyList(w io.Writer, keys []apivalue.Object) {
	if len(keys) == 0 {
		fmt.Fprintln(w, "No API keys found")
		return
	}
	headers := []string{"KEY ID", "NAME", "STATUS", "MASKED KEY", "CREATED"}
	rows := make([][]string, len(keys))
	for i, k := range keys {
		rows[i] = []string{k.String("KeyId"), k.String("Name"), k.String("Status"), k.String("MaskedKey"), k.String("CreatedAt")}
	}
	textview.PrintTable(w, headers, rows)
}
