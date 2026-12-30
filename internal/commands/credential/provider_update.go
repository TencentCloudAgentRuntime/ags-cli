package credential

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Cloud API Action: UpdateCredentialProvider
func providerUpdateDef() command.Def {
	spec := command.Spec{
		ID:    "credential.provider.update",
		Path:  []string{"credential", "provider", "update"},
		Use:   "update <provider-id>",
		Short: "Update a credential provider",
		Long: `Update a credential provider's name, description, config, tags, or status.

Only OAuth2 and SecretMultiUser types allow status changes (ACTIVE/DISABLED).
A provider must be DISABLED before deletion.`,
		Examples: []string{
			"agr credential provider update agc-xxxx --description 'new description'",
			"agr credential provider update agc-xxxx --status DISABLED",
			"agr credential provider update agc-xxxx --name new-name --tags env=prod -o json",
		},
		Args: []command.ArgSpec{{Name: "provider-id", Description: "Provider ID to update", Required: true}},
		Flags: []command.FlagSpec{
			{Name: "name", Shorthand: "n", Usage: "New provider name (max 128 chars)", Type: command.FlagString},
			{Name: "description", Usage: "New description (max 256 chars)", Type: command.FlagString},
			{Name: "provider-config", Usage: "Updated config as JSON array of {Key,Value} or @file", Type: command.FlagString, Format: "json"},
			apicli.TagFlag("Tags in key=value format (repeatable, replaces all tags)"),
			{Name: "status", Usage: "Provider status: ACTIVE or DISABLED (OAuth2/SecretMultiUser only)", Type: command.FlagString, Values: []string{"ACTIVE", "DISABLED"}},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{Effects: []string{"update:credential-provider"}},
		Failures:     append([]string{"NO_UPDATE_FIELDS", "INVALID_JSON_FLAG", "INVALID_REQUEST_INPUT"}, apicli.TagFailureCodes()...),
	}
	return apicli.Workflow(spec, providerGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		pid := req.Args[0]
		params := map[string]any{
			"ProviderId": pid,
		}

		// At least one field must be provided.
		hasUpdate := false
		if name := req.Flags["name"]; name.Changed {
			params["Name"] = name.String
			hasUpdate = true
		}
		if desc := req.Flags["description"]; desc.Changed {
			params["Description"] = desc.String
			hasUpdate = true
		}
		if cfg := req.Flags["provider-config"]; cfg.Changed {
			config, err := parseObjectArrayFlag("provider-config", cfg.String, "Key", req.Stdin, req.InputSource)
			if err != nil {
				return nil, err
			}
			params["Config"] = config
			hasUpdate = true
		}
		if tags, changed, err := apicli.ParseTagFlag(req); err != nil {
			return nil, err
		} else if changed {
			params["Tags"] = tags
			hasUpdate = true
		}
		if status := req.Flags["status"]; status.Changed {
			params["Status"] = status.String
			hasUpdate = true
		}

		if !hasUpdate {
			return nil, output.NewError(failure.NoUpdateFields, "at least one field must be specified to update", "Provide --name, --description, --provider-config, --tags, or --status.")
		}

		_, err := cp.Call(ctx, "UpdateCredentialProvider", params)
		if err != nil {
			return nil, err
		}

		return &command.Result{
			Data:    map[string]any{"ProviderId": pid, "Updated": true},
			Effects: []output.Effect{{Kind: "update", Resource: "credential-provider", Id: pid}},
			Text: func(w io.Writer) {
				fmt.Fprintf(w, "Provider updated: %s\n", pid)
			},
		}, nil
	})
}
