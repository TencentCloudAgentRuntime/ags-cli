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
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// Cloud API Action: SetManagedSecret
func secretSetDef() command.Def {
	spec := command.Spec{
		ID:    "credential.secret.set",
		Path:  []string{"credential", "secret", "set"},
		Use:   "set",
		Short: "Store a managed secret",
		Long: `Store or update a per-user managed secret under a SecretMultiUser credential provider.

The secret value is accepted via --secret or --from-stdin (piped input).`,
		Examples: []string{
			"agr credential secret set --credential-provider-id agc-xxx --user-id user-1 --secret 'mysecret' --scope read:user",
			"agr credential secret set --credential-provider-id agc-xxx --user-id user-1 --secret 'new' --scope read:user --overwrite-allowed",
			"echo 'secret' | agr credential secret set --credential-provider-id agc-xxx --user-id user-1 --scope read:user --from-stdin",
		},
		Flags: []command.FlagSpec{
			{Name: "credential-provider-id", Usage: "SecretMultiUser provider ID", Type: command.FlagString, Required: true},
			{Name: "user-id", Usage: "User ID (max 128 bytes)", Type: command.FlagString, Required: true},
			{Name: "secret", Usage: "Secret value (max 65536 bytes, mutually exclusive with --from-stdin)", Type: command.FlagString},
			{Name: "from-stdin", Usage: "Read secret from stdin", Type: command.FlagBool},
			{Name: "scope", Usage: "Secret scope (max 128 bytes)", Type: command.FlagString, Required: true},
			{Name: "overwrite-allowed", Usage: "Allow overwriting existing secret with same scope", Type: command.FlagBool},
			{Name: "metadata", Usage: "Metadata as JSON array of {Name,Value} or @file (max 20 items)", Type: command.FlagString, Format: "json"},
		},
		SupportsJSON: true,
		Output:       command.OutputSpec{Effects: []string{"create:secret"}},
		Failures:     []string{"CONFLICTING_INPUTS", "INVALID_SECRET", "MISSING_SECRET", "INVALID_JSON_FLAG", "INVALID_REQUEST_INPUT"},
	}
	return apicli.Workflow(spec, secretGroups(), func(ctx context.Context, req command.Request, cp command.ControlPlane) (*command.Result, error) {
		scope := req.Flags["scope"].String
		if strings.TrimSpace(scope) == "" {
			return nil, output.NewError(failure.InvalidRequestInput, "--scope must not be empty", "Pass a scope such as --scope read:user.")
		}
		params := map[string]any{
			"CredentialProviderId": req.Flags["credential-provider-id"].String,
			"UserId":               req.Flags["user-id"].String,
			"Scope":                scope,
		}
		var secret string
		if s := req.Flags["secret"]; s.Changed {
			if req.Flags["from-stdin"].Bool {
				return nil, output.NewError(failure.ConflictingInputs, "--secret and --from-stdin are mutually exclusive", "Provide the secret via --secret OR --from-stdin, not both.")
			}
			secret = s.String
		} else if req.Flags["from-stdin"].Bool {
			if err := req.InputSource.RequireLocal(); err != nil {
				return nil, err
			}
			if req.Stdin == nil {
				return nil, output.NewError(failure.InvalidSecret, "stdin is unavailable", "Pipe the secret to stdin or provide it via --secret.")
			}
			// LimitReader+ReadAll: reads all of stdin, detects overflow beyond
			// the 65536-byte cap, and surfaces read errors instead of silently
			// truncating. A single Read() on a pipe can return a partial buffer,
			// so ReadAll is required for completeness.
			const maxSecretBytes = 65536
			buf, err := io.ReadAll(io.LimitReader(req.Stdin, maxSecretBytes+1))
			if err != nil {
				return nil, output.NewError(failure.InvalidSecret, fmt.Sprintf("failed to read secret from stdin: %v", err), "Check the piped input and retry.")
			}
			if len(buf) > maxSecretBytes {
				return nil, output.NewError(failure.InvalidSecret, fmt.Sprintf("secret exceeds the %d-byte limit", maxSecretBytes), "Provide a smaller secret value.")
			}
			secret = string(buf)
		} else {
			return nil, output.NewError(failure.MissingSecret, "must provide --secret or --from-stdin", "Provide the secret via --secret or pipe it with --from-stdin.")
		}
		redact.Register(ctx, secret)
		params["Secret"] = secret
		if req.Flags["overwrite-allowed"].Bool {
			params["OverwriteAllowed"] = true
		}
		if meta := req.Flags["metadata"]; meta.Changed {
			metadata, err := parseObjectArrayFlag("metadata", meta.String, "Name", req.Stdin, req.InputSource)
			if err != nil {
				return nil, err
			}
			params["Metadata"] = metadata
		}

		_, err := cp.Call(ctx, "SetManagedSecret", params)
		if err != nil {
			return nil, err
		}
		return &command.Result{
			Data:    map[string]any{"CredentialProviderId": params["CredentialProviderId"], "UserId": params["UserId"], "Set": true},
			Effects: []output.Effect{{Kind: "create", Resource: "secret"}},
			Text: func(w io.Writer) {
				fmt.Fprintf(w, "Secret stored for provider %s, user %s\n", params["CredentialProviderId"], params["UserId"])
			},
		}, nil
	})
}
