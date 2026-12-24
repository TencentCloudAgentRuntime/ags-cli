package instance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"connectrpc.com/connect"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type sandboxUser struct {
	name     string
	implicit bool
}

func resolveSandboxUser(req command.Request, cfg *config.Config) sandboxUser {
	flag := req.Flags["user"]
	defaults := config.Resolve(cfg).Sandbox
	return sandboxUser{
		name:     sandbox.ResolveUser(flag.String, defaults.DefaultUser),
		implicit: !flag.Changed && flag.String == "" && !defaults.HasDefaultUser(),
	}
}

const missingDefaultUser = "invalid username: 'user'"

func (u sandboxUser) retryAsRoot(ctx context.Context, err error) bool {
	if !u.implicit || err == nil || ctx.Err() != nil {
		return false
	}
	var rpc *connect.Error
	if errors.As(err, &rpc) {
		return rpc.Code() == connect.CodeUnauthenticated && rpc.Message() == missingDefaultUser
	}
	return err.Error() == missingDefaultUser || err.Error() == "unauthenticated: "+missingDefaultUser
}

// The filesystem SDK returns "<status>: <body>" for HTTP errors. Only a
// missing account permits a retry. Token and signature failures are terminal.
func classifyFileError(err error) error {
	if err == nil {
		return nil
	}
	body, unauthorized := strings.CutPrefix(err.Error(), "401:")
	if !unauthorized {
		return err
	}
	message := strings.TrimSpace(body)
	var response struct{ Message string }
	if json.Unmarshal([]byte(message), &response) == nil {
		message = response.Message
	}
	failure := &output.Failure{
		Code: "FILE_AUTH_FAILED", Kind: output.KindAuthOrPermission,
		Message: "Sandbox file authentication failed (HTTP 401).",
		Fix:     "Check the sandbox access token and the selected user.",
		Details: map[string]any{"HTTPStatus": http.StatusUnauthorized},
	}
	if message == missingDefaultUser || message == "error looking up user 'user': user: unknown user user" {
		failure.Message = missingDefaultUser
		failure.Fix = "Select an existing sandbox account with --user."
	}
	return output.NewCLIError(failure).WithCause(err)
}
