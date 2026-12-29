package identity

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

// Cloud API Action: CreateWorkloadIdentity
func createDef() command.Def {
	spec := command.Spec{
		ID:    "identity.create",
		Path:  []string{"identity", "create"},
		Use:   "create",
		Short: "Create a workload identity",
		Long: `Create a new Workload Identity for an Agent or workload.

A Workload Identity represents the identity of an Agent product and is used
to obtain WorkloadAccessTokens and associate with CredentialProviders.`,
		Examples: []string{
			"agr identity create --name my-agent",
			"agr identity create --name my-agent --allowed-oauth2-return-urls https://example.com/callback",
			"agr identity create --name my-agent --tags env=prod -o json",
		},
		Flags: []command.FlagSpec{
			{Name: "name", Shorthand: "n", Usage: "Identity name (max 128 chars)", Type: command.FlagString},
			{Name: "allowed-oauth2-return-urls", Usage: "Allowed OAuth2 return URLs (repeatable)", Type: command.FlagStringArray},
			apicli.TagFlag("Tags in key=value format (repeatable)"),
		},
		SupportsJSON: true,
		Output: command.OutputSpec{
			DataType: "CreateWorkloadIdentityResult",
			Effects:  []string{"create:identity"},
		},
		Failures: apicli.TagFailureCodes(),
	}
	return apicli.Workflow(spec, identityGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		params := map[string]any{}
		if name := req.Flags["name"]; name.Changed {
			params["Name"] = name.String
		}
		if urls := req.Flags["allowed-oauth2-return-urls"]; urls.Changed {
			params["AllowedOAuth2ReturnUrls"] = urls.Strings
		}
		if tags := req.Flags["tags"]; tags.Changed {
			parsed, err := apicli.ParseTags("tags", tags.Strings)
			if err != nil {
				return nil, err
			}
			params["Tags"] = parsed
		}

		data, err := cp.Call(ctx, "CreateWorkloadIdentity", params)
		if err != nil {
			return nil, err
		}
		wid := textview.Field(data, "WorkloadIdentityId")

		return &command.Result{
			Data:    data,
			Effects: []output.Effect{{Kind: "create", Resource: "identity", Id: wid}},
			Text: func(w io.Writer) {
				fmt.Fprintf(w, "Identity created: %s\n", wid)
			},
		}, nil
	})
}
