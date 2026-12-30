package credential

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

// Cloud API Action: DescribeCredentialProviderList (with ProviderIds filter for single item)
// Note: There's no dedicated "Get" action; we use List with a single ID.
func providerGetDef() command.Def {
	spec := command.Spec{
		ID:           "credential.provider.get",
		Path:         []string{"credential", "provider", "get"},
		Use:          "get <provider-id>",
		Short:        "Get credential provider details",
		Examples:     []string{"agr credential provider get agc-xxxx", "agr credential provider get agc-xxxx -o json"},
		Args:         []command.ArgSpec{{Name: "provider-id", Description: "Provider ID", Required: true}},
		SupportsJSON: true,
		Output:       command.OutputSpec{DataType: "CredentialProvider", Effects: []string{"read:credential-provider"}},
		Failures:     []string{"PROVIDER_NOT_FOUND"},
	}
	return apicli.Workflow(spec, providerGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		providerID := req.Args[0]
		// Use DescribeCredentialProviderList with single ID to get details.
		data, err := cp.Call(ctx, "DescribeCredentialProviderList", map[string]any{
			"ProviderIds": []string{providerID},
			"Limit":       1,
		})
		if err != nil {
			return nil, err
		}

		// Extract single provider from ProviderSet.
		var provider map[string]any
		if set, ok := data["ProviderSet"].([]any); ok && len(set) > 0 {
			provider, _ = set[0].(map[string]any)
		}
		if provider == nil {
			return nil, output.NewError(failure.ProviderNotFound,
				fmt.Sprintf("provider %s not found", providerID),
				"Verify the provider ID with: agr credential provider list")
		}

		return &command.Result{
			Data: provider,
			Text: func(w io.Writer) {
				fmt.Fprintf(w, "Provider:    %s\n", textview.Field(provider, "ProviderId"))
				fmt.Fprintf(w, "Name:        %s\n", textview.Field(provider, "Name"))
				fmt.Fprintf(w, "Type:        %s\n", textview.Field(provider, "Type"))
				fmt.Fprintf(w, "Status:      %s\n", textview.Field(provider, "Status"))
				if desc := textview.Field(provider, "Description"); desc != "" {
					fmt.Fprintf(w, "Description: %s\n", desc)
				}
				fmt.Fprintf(w, "Created:     %s\n", textview.Field(provider, "CreateTime"))
				fmt.Fprintf(w, "Updated:     %s\n", textview.Field(provider, "UpdateTime"))
			},
		}, nil
	})
}
