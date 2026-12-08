package complete

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/credential"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Cloud API Action: CompleteOAuth2AccessTokenAuth
func Module() command.Module {
	spec := command.Spec{
		ID:    "credential.oauth2.complete",
		Path:  []string{"credential", "oauth2", "complete"},
		Use:   "complete",
		Short: "Complete an OAuth2 authorization session",
		Long: `Confirm completion of an OAuth2 authorization session.

Called after the user has authorized via the browser and the return URL callback
has been received. This finalizes the session so AccessToken can be obtained.`,
		Examples: []string{
			"agr credential oauth2 complete --session-uri 'urn:ietf:params:oauth:request_uri:xxx' --user-id user-1",
		},
		Flags: []command.FlagSpec{
			{Name: "session-uri", Usage: "OAuth2 session URI (required)", Type: command.FlagString, Required: true},
			{Name: "user-id", Usage: "Current logged-in user ID (required)", Type: command.FlagString, Required: true},
		},
		SupportsJSON: true,
		Failures:     []string{"INVALID_REQUEST_INPUT"},
	}
	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Groups: []command.GroupSpec{
				{Path: []string{"credential"}, Use: "credential", Short: "Manage credentials and providers"},
				{Path: []string{"credential", "oauth2"}, Use: "oauth2", Short: "OAuth2 authorization workflows"},
			},
			Source: command.SourceWorkflow,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			cp := deps.ControlPlane.(credential.ControlPlane)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				sessionURI := req.Flags["session-uri"].String
				if strings.TrimSpace(sessionURI) == "" {
					return nil, output.NewUsageError("INVALID_REQUEST_INPUT", "--session-uri must not be empty", "Pass the session URI returned by agr credential oauth2 acquire.")
				}
				userID := req.Flags["user-id"].String
				if strings.TrimSpace(userID) == "" {
					return nil, output.NewUsageError("INVALID_REQUEST_INPUT", "--user-id must not be empty", "Pass the current logged-in user ID.")
				}
				params := map[string]any{
					"SessionUri": sessionURI,
					"UserId":     userID,
				}
				_, err := cp.Call(ctx, "CompleteOAuth2AccessTokenAuth", params)
				if err != nil {
					return nil, err
				}
				return &command.Result{
					Data: map[string]any{"SessionUri": sessionURI, "Completed": true},
					Text: func(w io.Writer) {
						fmt.Fprintln(w, "OAuth2 session completed.")
						fmt.Fprintln(w, "To acquire the access token, run agr credential oauth2 acquire with --session-uri and the same --workload-identity-token, --credential-provider-id, and --flow.")
					},
				}, nil
			})}, nil
		},
	}
}
