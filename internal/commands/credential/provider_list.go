package credential

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

// Cloud API Action: DescribeCredentialProviderList
// Response: { ProviderSet: [...], TotalCount: N }
func providerListDef() command.Def {
	spec := command.Spec{
		ID:    "credential.provider.list",
		Path:  []string{"credential", "provider", "list"},
		Use:   "list",
		Short: "List credential providers",
		Long: `List credential providers with optional filtering.

Supports filtering by provider IDs, type (via --filter type=AKSK), and tags.`,
		Examples: []string{
			"agr credential provider list",
			"agr credential provider list --limit 10 --provider-ids agc-xxx,agc-yyy",
			"agr credential provider list --filter type=OAuth2 -o json",
		},
		Flags: []command.FlagSpec{
			{Name: "provider-ids", Usage: "Filter by provider IDs (comma-separated)", Type: command.FlagString},
			apicli.FilterFlag("Filter in name=value format (repeatable). Supported: type, tag-key, tag-value, tag:<key>"),
			{Name: "limit", Usage: "Maximum results [0-100] (default 20)", Type: command.FlagInt, Default: 20},
			{Name: "offset", Usage: "Pagination offset (default 0)", Type: command.FlagInt, Default: 0},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{DataType: "CredentialProviderList", Effects: []string{"read:credential-provider"}},
		Failures:     apicli.FilterFailureCodes(),
	}
	return apicli.Workflow(spec, providerGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		params := map[string]any{
			"Limit":  req.Flags["limit"].Int,
			"Offset": req.Flags["offset"].Int,
		}
		if ids := req.Flags["provider-ids"]; ids.Changed {
			params["ProviderIds"] = apicli.SplitIDs(ids.String)
		}
		if filters := req.Flags["filter"]; filters.Changed {
			parsed, err := apicli.ParseFilters("filter", filters.Strings)
			if err != nil {
				return nil, err
			}
			params["Filters"] = parsed
		}

		data, err := cp.Call(ctx, "DescribeCredentialProviderList", params)
		if err != nil {
			return nil, err
		}
		return &command.Result{
			Data: data,
			Text: func(w io.Writer) {
				items, _ := data["ProviderSet"].([]any)
				if len(items) == 0 {
					fmt.Fprintln(w, "No providers found.")
					return
				}
				fmt.Fprintf(w, "%-14s  %-20s  %-16s  %-8s  %s\n", "ID", "NAME", "TYPE", "STATUS", "CREATED")
				for _, item := range items {
					m, _ := item.(map[string]any)
					fmt.Fprintf(w, "%-14s  %-20s  %-16s  %-8s  %s\n",
						textview.Field(m, "ProviderId"), textview.Field(m, "Name"), textview.Field(m, "Type"), textview.Field(m, "Status"), textview.Field(m, "CreateTime"))
				}
				if total := data["TotalCount"]; total != nil {
					fmt.Fprintf(w, "\nTotal: %v\n", total)
				}
			},
		}, nil
	})
}
