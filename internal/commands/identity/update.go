package identity

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Cloud API Action: UpdateWorkloadIdentity
func updateDef() command.Def {
	spec := command.Spec{
		ID:    "identity.update",
		Path:  []string{"identity", "update"},
		Use:   "update <workload-identity-id>",
		Short: "Update a workload identity",
		Examples: []string{
			"agr identity update wi-xxxx --name new-name",
			"agr identity update wi-xxxx --allowed-oauth2-return-urls https://new.example.com/cb",
		},
		Args: []command.ArgSpec{{Name: "workload-identity-id", Description: "Workload Identity ID", Required: true}},
		Flags: []command.FlagSpec{
			{Name: "name", Shorthand: "n", Usage: "New name (max 128 chars)", Type: command.FlagString},
			{Name: "allowed-oauth2-return-urls", Usage: "Allowed OAuth2 return URLs (replaces all)", Type: command.FlagStringArray},
			apicli.TagFlag("Tags in key=value format (replaces all)"),
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{Effects: []string{"update:identity"}},
		Failures:     append([]string{"NO_UPDATE_FIELDS"}, apicli.TagFailureCodes()...),
	}
	return apicli.Workflow(spec, identityGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		wid := req.Args[0]
		params := map[string]any{"WorkloadIdentityId": wid}
		hasUpdate := false
		if name := req.Flags["name"]; name.Changed {
			params["Name"] = name.String
			hasUpdate = true
		}
		if urls := req.Flags["allowed-oauth2-return-urls"]; urls.Changed {
			params["AllowedOAuth2ReturnUrls"] = apicli.OptionalStringList(urls.Strings)
			hasUpdate = true
		}
		if tags, changed, err := apicli.ParseTagFlag(req); err != nil {
			return nil, err
		} else if changed {
			params["Tags"] = tags
			hasUpdate = true
		}
		if !hasUpdate {
			return nil, output.NewError(failure.NoUpdateFields, "at least one field must be specified", "Provide --name, --allowed-oauth2-return-urls, or --tags.")
		}
		_, err := cp.Call(ctx, "UpdateWorkloadIdentity", params)
		if err != nil {
			return nil, err
		}
		return &command.Result{
			Data:    map[string]any{"WorkloadIdentityId": wid, "Updated": true},
			Effects: []output.Effect{{Kind: "update", Resource: "identity", Id: wid}},
			Text:    func(w io.Writer) { fmt.Fprintf(w, "Identity updated: %s\n", wid) },
		}, nil
	})
}
