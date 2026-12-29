package identity

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

// Cloud API Action: DescribeWorkloadIdentityList
func listDef() command.Def {
	spec := command.Spec{
		ID:    "identity.list",
		Path:  []string{"identity", "list"},
		Use:   "list",
		Short: "List workload identities",
		Examples: []string{
			"agr identity list",
			"agr identity list --identity-ids wi-xxx,wi-yyy --limit 10",
			"agr identity list --filter tag-key=env -o json",
		},
		Flags: []command.FlagSpec{
			{Name: "identity-ids", Usage: "Filter by identity IDs (comma-separated)", Type: command.FlagString},
			apicli.FilterFlag("Filter in name=value format (repeatable). Supported: tag-key, tag-value, tag:<key>"),
			{Name: "limit", Usage: "Maximum results [0-100] (default 20)", Type: command.FlagInt, Default: 20},
			{Name: "offset", Usage: "Pagination offset (default 0)", Type: command.FlagInt, Default: 0},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{DataType: "WorkloadIdentityList", Effects: []string{"read:identity"}},
		Failures:     apicli.FilterFailureCodes(),
	}
	return apicli.Workflow(spec, identityGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		params := map[string]any{
			"Limit":  req.Flags["limit"].Int,
			"Offset": req.Flags["offset"].Int,
		}
		if ids := req.Flags["identity-ids"]; ids.Changed {
			params["WorkloadIdentityIds"] = apicli.SplitIDs(ids.String)
		}
		if filters := req.Flags["filter"]; filters.Changed {
			parsed, err := apicli.ParseFilters("filter", filters.Strings)
			if err != nil {
				return nil, err
			}
			params["Filters"] = parsed
		}

		data, err := cp.Call(ctx, "DescribeWorkloadIdentityList", params)
		if err != nil {
			return nil, err
		}
		return &command.Result{
			Data: data,
			Text: func(w io.Writer) {
				items, _ := data["WorkloadIdentitySet"].([]any)
				if len(items) == 0 {
					fmt.Fprintln(w, "No identities found.")
					return
				}
				fmt.Fprintf(w, "%-14s  %s\n", "ID", "NAME")
				for _, item := range items {
					m, _ := item.(map[string]any)
					fmt.Fprintf(w, "%-14s  %s\n", textview.Field(m, "WorkloadIdentityId"), textview.Field(m, "Name"))
				}
				if total := data["TotalCount"]; total != nil {
					fmt.Fprintf(w, "\nTotal: %v\n", total)
				}
			},
		}, nil
	})
}
