package precache

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// listDef lists image pre-cache resources with a human-readable table while
// preserving the complete API response for JSON consumers.
func listDef() command.Def {
	api := apicli.BindingFor("pre-cache-image-task.list")
	spec := api.CommandSpec()
	spec.Failures = []string{"INVALID_PAGINATION"}
	return apicli.Handle(api, spec, func(ctx context.Context, req command.Request, call apicli.Invocation) (*command.Result, error) {
		request, err := call.Builder.Build(req)
		if err != nil {
			return nil, err
		}
		if err := validatePaginationRequest(request); err != nil {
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

func validatePaginationRequest(request map[string]any) error {
	// Presence selects standard pagination even when Offset is zero.
	offset, hasOffset := request["Offset"]
	limit, hasLimit := request["Limit"]
	if !hasOffset && !hasLimit {
		return nil
	}
	if hasOffset {
		if n, ok := paginationInteger(offset); !ok || n < 0 {
			return output.NewError(failure.InvalidPagination, "Offset must be a non-negative integer", "Use --offset 0 for the first page.")
		}
	}
	if hasLimit {
		if n, ok := paginationInteger(limit); !ok || n < 1 || n > 100 {
			return output.NewError(failure.InvalidPagination, "Limit must be an integer between 1 and 100", "Use --limit 20 or omit Limit.")
		}
	}
	_, hasMaxResults := request["MaxResults"]
	next, hasNextToken := request["NextToken"]
	// The service accepts an empty NextToken alongside standard pagination.
	if hasMaxResults || (hasNextToken && next != "") {
		return output.NewError(failure.InvalidPagination, "standard and cursor pagination are mutually exclusive", "Choose --offset and --limit or --max-results and --next-token.")
	}
	return nil
}

func paginationInteger(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	default:
		return 0, false
	}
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
