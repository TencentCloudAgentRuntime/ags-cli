package precache

import (
	"context"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// listDef lists image pre-cache resources with a human-readable table while
// preserving the complete API response for JSON consumers.
func listDef() command.Def {
	api := apicli.BindingFor("pre-cache-image-task.list")
	spec := api.CommandSpec()
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		request, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		result, err := call.Executor.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		response, err := apivalue.Decode(result.Data)
		if err != nil {
			return nil, err
		}
		items, err := response.ReadObjects("PreCacheImageList")
		if err != nil {
			return nil, err
		}
		result.Text = func(w io.Writer) { renderList(w, response, items) }
		return result, nil
	})
}

func renderList(w io.Writer, response apivalue.Object, items []apivalue.Object) {
	if len(items) == 0 {
		fmt.Fprintln(w, "No image pre-cache tasks found")
	} else {
		table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(table, "ID\tIMAGE\tSTATUS\tREADY TIME")
		for _, item := range items {
			readyTime := item.String("ReadyTime")
			if readyTime == "" {
				readyTime = "-"
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", item.String("PreCacheImageId"), item.String("Image"), item.String("Status"), readyTime)
		}
		_ = table.Flush()
	}
	if total := response.Display("TotalCount"); total != "" {
		fmt.Fprintf(w, "Total: %s\n", total)
	}
	if next := response.String("NextToken"); next != "" {
		fmt.Fprintf(w, "Next token: %s\n", next)
	}
}
