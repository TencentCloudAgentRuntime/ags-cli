package list

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// Module returns this package's command module.
func Module() command.Module {
	api := apicli.DescriptorFor("apikey.list")
	spec := api.CommandSpec()
	spec.Output = command.OutputSpec{
		DataType:    "APIKeyListData",
		Description: "API key list with normalized items.",
	}
	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Generated: &command.Descriptor{
				Spec:   api.CommandSpec(),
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
			})}, nil
		},
	}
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
	printTable(w, headers, rows)
}

func printTable(w io.Writer, headers []string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, row := range rows {
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	_ = tw.Flush()
}
