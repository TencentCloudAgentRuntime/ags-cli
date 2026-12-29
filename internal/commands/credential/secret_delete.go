package credential

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Cloud API Action: DeleteManagedSecret
func secretDeleteDef() command.Def {
	spec := command.Spec{
		ID:    "credential.secret.delete",
		Path:  []string{"credential", "secret", "delete"},
		Use:   "delete",
		Short: "Delete a managed secret",
		Long: `Delete managed secrets from a SecretMultiUser provider.

If --scope is provided, only the secret with that scope is deleted.
If omitted, all secrets for the user are deleted.`,
		Examples: []string{
			"agr credential secret delete --credential-provider-id agc-xxx --user-id user-1",
			"agr credential secret delete --credential-provider-id agc-xxx --user-id user-1 --scope read:user",
		},
		Flags: []command.FlagSpec{
			{Name: "credential-provider-id", Usage: "SecretMultiUser provider ID", Type: command.FlagString, Required: true},
			{Name: "user-id", Usage: "User ID", Type: command.FlagString, Required: true},
			{Name: "scope", Usage: "Scope to delete (omit to delete all scopes)", Type: command.FlagString},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{Effects: []string{"delete:secret"}},
		Failures:     []string{"INVALID_REQUEST_INPUT"},
	}
	return apicli.Workflow(spec, secretGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		params := map[string]any{
			"CredentialProviderId": req.Flags["credential-provider-id"].String,
			"UserId":               req.Flags["user-id"].String,
		}
		if scope := req.Flags["scope"]; scope.Changed {
			if strings.TrimSpace(scope.String) == "" {
				return nil, output.NewError(failure.InvalidRequestInput, "--scope must not be empty", "Pass the scope to delete, or omit --scope to delete all scopes for this user.")
			}
			params["Scope"] = scope.String
		}
		_, err := cp.Call(ctx, "DeleteManagedSecret", params)
		if err != nil {
			return nil, err
		}
		return &command.Result{
			Data:    map[string]any{"CredentialProviderId": params["CredentialProviderId"], "UserId": params["UserId"], "Deleted": true},
			Effects: []output.Effect{{Kind: "delete", Resource: "secret"}},
			Text:    func(w io.Writer) { fmt.Fprintf(w, "Secret deleted for user %s\n", params["UserId"]) },
		}, nil
	})
}
