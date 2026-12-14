package list

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Module lists image pre-cache resources with a human-readable table while
// preserving the complete API response for JSON consumers.
func Module() command.Module {
	api := APIDescriptor()
	spec := api.CommandSpec()
	spec.Failures = []string{"INVALID_PAGINATION"}
	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Generated: &command.Descriptor{
				Spec: spec, Groups: api.Groups, API: api, Source: command.SourceAPICli,
			},
			Groups: api.Groups, API: api, Source: command.SourceMixedAPI,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			builder := apicli.NewRequestBuilder(api)
			executor := apicli.NewExecutor(api, deps.ControlPlane)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				request, err := builder.Build(req)
				if err != nil {
					return nil, err
				}
				if err := validatePaginationRequest(request); err != nil {
					return nil, err
				}
				result, err := executor.Execute(ctx, request)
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
			})}, nil
		},
	}
}

func validatePaginationRequest(request map[string]any) error {
	offset, hasOffset := request["Offset"]
	limit, hasLimit := request["Limit"]
	maxResults, hasMaxResults := request["MaxResults"]
	nextToken, hasNextToken := request["NextToken"]
	// Cloud API accepts an empty cursor with standard pagination, but rejects null.
	if nextToken == "" {
		hasNextToken = false
	}

	const omitUnused = "Omit unused pagination fields instead of setting them to null."
	if hasOffset {
		if n, ok := paginationInteger(offset); !ok || n < 0 {
			return output.NewUsageError("INVALID_PAGINATION", "--offset/Offset must be a non-negative integer", "Use --offset 0 for the first page. "+omitUnused)
		}
	}
	if hasLimit {
		if n, ok := paginationInteger(limit); !ok || n < 1 || n > 100 {
			return output.NewUsageError("INVALID_PAGINATION", "--limit/Limit must be an integer between 1 and 100", "Use --limit 20 for the default page size. "+omitUnused)
		}
	}
	if (hasOffset || hasLimit) && (hasMaxResults || hasNextToken) {
		return output.NewUsageError("INVALID_PAGINATION", "standard pagination cannot be combined with cursor pagination", "Choose either --offset/--limit or --max-results/--next-token. "+omitUnused)
	}
	if (hasMaxResults && maxResults == nil) || (hasNextToken && nextToken == nil) {
		return output.NewUsageError("INVALID_PAGINATION", "MaxResults and NextToken cannot be null", omitUnused)
	}
	return nil
}

func paginationInteger(value any) (int64, bool) {
	switch value := value.(type) {
	case int:
		return int64(value), true
	case int64:
		return value, true
	case json.Number:
		n, err := value.Int64()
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
