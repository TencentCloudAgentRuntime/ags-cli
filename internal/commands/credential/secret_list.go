package credential

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// Cloud API Action: DescribeManagedSecretList
func secretListDef() command.Def {
	spec := command.Spec{
		ID:    "credential.secret.list",
		Path:  []string{"credential", "secret", "list"},
		Use:   "list",
		Short: "List managed secrets for a provider",
		Examples: []string{
			"agr credential secret list --credential-provider-id agc-xxx",
			"agr credential secret list --credential-provider-id agc-xxx --user-ids user-1,user-2",
			"agr credential secret list --credential-provider-id agc-xxx --filter scope=read:user",
		},
		Flags: []command.FlagSpec{
			{Name: "credential-provider-id", Usage: "SecretMultiUser provider ID (required)", Type: command.FlagString, Required: true},
			{Name: "user-ids", Usage: "Filter by user IDs (comma-separated)", Type: command.FlagString},
			apicli.FilterFlag("Filter in name=value format (repeatable). Supported: scope"),
			{Name: "limit", Usage: "Max results [0-100] (default 20)", Type: command.FlagInt, Default: 20},
			{Name: "offset", Usage: "Pagination offset", Type: command.FlagInt, Default: 0},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{Effects: []string{"read:secret"}},
		Failures:     apicli.FilterFailureCodes(),
	}
	return apicli.Workflow(spec, secretGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		params := map[string]any{
			"CredentialProviderId": req.Flags["credential-provider-id"].String,
			"Limit":                req.Flags["limit"].Int,
			"Offset":               req.Flags["offset"].Int,
		}
		if ids := req.Flags["user-ids"]; ids.Changed {
			params["UserIds"] = apicli.SplitIDs(ids.String)
		}
		if filters := req.Flags["filter"]; filters.Changed {
			parsed, err := apicli.ParseFilters("filter", filters.Strings)
			if err != nil {
				return nil, err
			}
			params["Filters"] = parsed
		}
		data, err := cp.Call(ctx, "DescribeManagedSecretList", params)
		if err != nil {
			return nil, err
		}
		return &command.Result{Data: data, Text: func(w io.Writer) {
			items, _ := data["ManagedSecretSet"].([]any)
			if len(items) == 0 {
				fmt.Fprintln(w, "No secrets found.")
				return
			}
			fmt.Fprintf(w, "%-20s  %-14s  %-12s  %s\n", "USER_ID", "MASKED_SECRET", "SCOPE", "CREATED")
			for _, item := range items {
				m, _ := item.(map[string]any)
				fmt.Fprintf(w, "%-20v  %-14v  %-12v  %v\n", m["UserId"], m["MaskedSecret"], m["Scope"], m["CreatedAt"])
			}
			if total := data["TotalCount"]; total != nil {
				fmt.Fprintf(w, "\nTotal: %v\n", total)
			}
		}}, nil
	})
}
