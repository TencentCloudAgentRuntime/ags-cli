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

// Cloud API Action: CompleteOAuth2AccessTokenAuth
func oauth2CompleteDef() command.Def {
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
			{Name: "session-uri", Usage: "OAuth2 session URI", Type: command.FlagString, Required: true},
			{Name: "user-id", Usage: "Current logged-in user ID", Type: command.FlagString, Required: true},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{Effects: []string{"update:oauth2-auth"}},
		Failures:     []string{"INVALID_REQUEST_INPUT"},
	}
	return apicli.Workflow(spec, oauth2Groups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		sessionURI := req.Flags["session-uri"].String
		if strings.TrimSpace(sessionURI) == "" {
			return nil, output.NewError(failure.InvalidRequestInput, "--session-uri must not be empty", "Pass the session URI returned by agr credential oauth2 acquire.")
		}
		userID := req.Flags["user-id"].String
		if strings.TrimSpace(userID) == "" {
			return nil, output.NewError(failure.InvalidRequestInput, "--user-id must not be empty", "Pass the current logged-in user ID.")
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
	})
}
