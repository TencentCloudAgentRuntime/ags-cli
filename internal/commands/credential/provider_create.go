package credential

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

// Cloud API Action: CreateCredentialProvider
// Fields aligned with api schema: Name, Type, Config, Description, Tags.
func providerCreateDef() command.Def {
	spec := command.Spec{
		ID:    "credential.provider.create",
		Path:  []string{"credential", "provider", "create"},
		Use:   "create",
		Short: "Create a credential provider",
		Long: `Create a CredentialProvider configuration for managing third-party credentials.

Supported types: AKSK, SecretMultiUser, OAuth2.

Config is a JSON array of {Key, Value} pairs. Required config keys depend on type:
  - AKSK: secret_id, secret_key
  - OAuth2: client_id, client_secret, token_endpoint, authorization_endpoint
  - SecretMultiUser: (none required)`,
		Examples: []string{
			"agr credential provider create --name my-oauth --type OAuth2 --provider-config '[{\"Key\":\"client_id\",\"Value\":\"xxx\"}]'",
			"agr credential provider create --name static-cred --type SecretMultiUser",
			"agr credential provider create --name my-aksk --type AKSK --provider-config @config.json -o json",
		},
		Flags: []command.FlagSpec{
			{Name: "name", Shorthand: "n", Usage: "Provider name (required, max 128 chars)", Type: command.FlagString, Required: true},
			{Name: "type", Shorthand: "t", Usage: "Provider type (required): AKSK, SecretMultiUser, OAuth2", Type: command.FlagString, Required: true, Values: []string{"AKSK", "SecretMultiUser", "OAuth2"}},
			{Name: "description", Usage: "Description (max 256 chars)", Type: command.FlagString},
			{Name: "provider-config", Usage: "Provider config as JSON array of {Key,Value} or @file", Type: command.FlagString, Format: "json", Examples: []string{`[{"Key":"client_id","Value":"xxx"},{"Key":"client_secret","Value":"yyy"}]`}},
			apicli.TagFlag("Tags in key=value format (repeatable)"),
		},
		SupportsJSON: true,
		Output: command.OutputSpec{
			DataType: "CreateCredentialProviderResult",
			Effects:  []string{"create:credential-provider"},
		},
		Failures: append([]string{"INVALID_JSON_FLAG", "INVALID_REQUEST_INPUT"}, apicli.TagFailureCodes()...),
	}
	return apicli.Workflow(spec, providerGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		params := map[string]any{
			"Name": req.Flags["name"].String,
			"Type": req.Flags["type"].String,
		}
		if desc := req.Flags["description"]; desc.Changed {
			params["Description"] = desc.String
		}
		if cfg := req.Flags["provider-config"]; cfg.Changed {
			config, err := parseObjectArrayFlag("provider-config", cfg.String, "Key", req.Stdin, req.InputSource)
			if err != nil {
				return nil, err
			}
			params["Config"] = config
		}
		if tags := req.Flags["tags"]; tags.Changed {
			parsed, err := apicli.ParseTags("tags", tags.Strings)
			if err != nil {
				return nil, err
			}
			params["Tags"] = parsed
		}

		data, err := cp.Call(ctx, "CreateCredentialProvider", params)
		if err != nil {
			return nil, err
		}
		providerID := textview.Field(data, "ProviderId")

		return &command.Result{
			Data:    data,
			Effects: []output.Effect{{Kind: "create", Resource: "credential-provider", Id: providerID}},
			Text: func(w io.Writer) {
				fmt.Fprintf(w, "Provider created: %s\n", providerID)
				fmt.Fprintf(w, "Name: %s\n", req.Flags["name"].String)
				fmt.Fprintf(w, "Type: %s\n", req.Flags["type"].String)
			},
		}, nil
	})
}
