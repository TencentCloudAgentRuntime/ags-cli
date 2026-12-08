package get

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Cloud API Action: GetManagedSecret
// Note: Requires WorkloadIdentityToken (not direct user credentials).
func Module() command.Module {
	spec := command.Spec{
		ID:    "credential.secret.get",
		Path:  []string{"credential", "secret", "get"},
		Use:   "get",
		Short: "Get a managed secret (requires WorkloadIdentityToken)",
		Long: `Retrieve a managed secret from a SecretMultiUser provider.

This action requires a WorkloadIdentityToken which encodes the workload identity
and user context. The token determines which user's secret is returned.

Use --workload-identity-token for the business WorkloadIdentityToken.
For cloud authentication, use the global --token flag for the STS session token,
TENCENTCLOUD_TOKEN, or auth.token in the configuration file.`,
		Examples: []string{
			"agr credential secret get --credential-provider-id agc-xxx --workload-identity-token eyJ... --scope read:user",
			"agr credential secret get --credential-provider-id agc-xxx --workload-identity-token eyJ... --scope read:user -o json",
		},
		Flags: []command.FlagSpec{
			{Name: "credential-provider-id", Usage: "SecretMultiUser provider ID (required)", Type: command.FlagString, Required: true},
			{Name: "workload-identity-token", Usage: "WorkloadIdentityToken (required)", Type: command.FlagString, Required: true},
			{Name: "scope", Usage: "Secret scope (required, max 128 bytes)", Type: command.FlagString, Required: true},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{DataType: "ManagedSecret"},
		Failures:     []string{"INVALID_REQUEST_INPUT"},
	}
	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Groups: []command.GroupSpec{
				{Path: []string{"credential"}, Use: "credential", Short: "Manage credentials and providers"},
				{Path: []string{"credential", "secret"}, Use: "secret", Short: "Manage per-user managed secrets"},
			},
			Source: command.SourceWorkflow,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			cp := deps.ControlPlane.(credential.ControlPlane)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				scope := req.Flags["scope"].String
				if strings.TrimSpace(scope) == "" {
					return nil, output.NewUsageError("INVALID_REQUEST_INPUT", "--scope must not be empty", "Pass the scope used to store the secret.")
				}
				token := req.Flags["workload-identity-token"].String
				cli.MaskSecret(token)
				params := map[string]any{
					"CredentialProviderId":  req.Flags["credential-provider-id"].String,
					"WorkloadIdentityToken": token,
					"Scope":                 scope,
				}
				resp, err := cp.Call(ctx, "GetManagedSecret", params)
				if err != nil {
					return nil, err
				}
				data, _ := resp.(map[string]any)
				if data == nil {
					data = map[string]any{"raw": resp}
				}
				return &command.Result{Data: data, Text: func(w io.Writer) {
					// Mask secret in text mode for security.
					if secret, ok := data["Secret"].(string); ok && secret != "" {
						if len(secret) > 8 {
							fmt.Fprintf(w, "Secret: %s****%s\n", secret[:2], secret[len(secret)-2:])
						} else {
							fmt.Fprintf(w, "Secret: ****\n")
						}
						fmt.Fprintln(w, "Use -o json to retrieve the full secret value.")
					} else {
						// Distinguish a known-empty secret from a silent failure so the
						// user never sees a blank result for a get command.
						fmt.Fprintln(w, "Secret: (empty or not found)")
						fmt.Fprintln(w, "Use -o json to inspect the full response.")
					}
					if meta, ok := data["Metadata"].([]any); ok && len(meta) > 0 {
						fmt.Fprintf(w, "Metadata: %v\n", meta)
					}
				}}, nil
			})}, nil
		},
	}
}
