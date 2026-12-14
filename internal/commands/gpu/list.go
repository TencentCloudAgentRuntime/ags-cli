// Package gpu provides the shared table output for GPU list commands.
package gpu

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

// listDef keeps the generated API response intact for JSON and adds a table
// for text output. validate can check relationships among assembled request fields.
func listDef(api command.APIBinding, collection, empty string, headers []string, row func(apivalue.Object) []string, validate func(map[string]any) error) command.Def {
	spec := api.CommandSpec()
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		request, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		if validate != nil {
			if err := validate(request); err != nil {
				return nil, err
			}
		}
		result, err := call.Executor.Execute(ctx, request)
		if err != nil {
			return nil, err
		}
		response, err := apivalue.Decode(result.Data)
		if err != nil {
			return nil, err
		}
		items, err := response.ReadObjects(collection)
		if err != nil {
			return nil, err
		}
		result.Text = func(w io.Writer) {
			if len(items) == 0 {
				fmt.Fprintln(w, empty)
			} else {
				table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(table, strings.Join(headers, "\t"))
				for _, item := range items {
					fmt.Fprintln(table, strings.Join(row(item), "\t"))
				}
				_ = table.Flush()
			}
			if total := response.Display("TotalCount"); total != "" {
				fmt.Fprintf(w, "Total: %s\n", total)
			}
		}
		return result, nil
	})
}
