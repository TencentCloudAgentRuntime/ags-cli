// Package mcpserver owns the dedicated stdio process and its tool sessions.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/clouderror"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/adapter"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/fsguard"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/policy"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/progress"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

const perRequestVersion = "2026-07-28"

type Options struct {
	Config             *config.Config
	Version            string
	Include, AllowDirs []string
	ReadOnly           bool
}

func plans(reg *command.Registry, o Options) ([]adapter.Plan, error) {
	defs, err := policy.Select(reg, o.Include, o.ReadOnly)
	if err != nil {
		return nil, err
	}
	var out []adapter.Plan
	seen := map[string]bool{}
	for _, d := range defs {
		p, err := adapter.Project(d)
		if err != nil {
			return nil, fmt.Errorf("project %s: %w", d.Spec.ID, err)
		}
		if seen[p.Tool.Name] || len(p.Tool.Name) > 64 || p.Tool.Name == "agr_search" {
			return nil, fmt.Errorf("invalid tool name %q", p.Tool.Name)
		}
		seen[p.Tool.Name] = true
		out = append(out, p)
	}
	if len(o.Include) == 0 {
		p, err := adapter.Search(policy.Searchable(reg, o.ReadOnly))
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	for i := range out {
		out[i].HasList = seen["agr_instance_list"]
		out[i].HasGet = seen["agr_instance_get"]
		out[i].HasToolGet = seen["agr_tool_get"]
	}
	return out, nil
}

// ServeStdio is called once, before starting any background services.
func ServeStdio(ctx context.Context, reg *command.Registry, o Options) error {
	tools, err := plans(reg, o)
	if err != nil {
		return startupError(err)
	}
	guard, err := fsguard.Open(o.AllowDirs)
	if err != nil {
		return startupError(err)
	}
	defer guard.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	opts := invocation.Options{
		Config:         config.Resolve(o.Config),
		TokenSource:    sandbox.NewMemoryTokens(ctx),
		WatchSignals:   context.WithCancel,
		Globals:        command.Globals{IsJSON: true, Output: "json", NonInteractive: true, NoColor: true},
		MaxOutputBytes: outputLimit,
	}
	info := &mcp.Implementation{Name: "agr", Version: o.Version}
	server := mcp.NewServer(info, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
		Logger:       slog.New(slog.DiscardHandler),
	})
	for _, p := range tools {
		server.AddTool(p.Tool, toolHandler(ctx, info, p, opts, guard))
	}
	installDataTransport()
	return runStdio(ctx, server)
}

func startupError(err error) error {
	return output.NewUsageError("INVALID_USAGE", err.Error(), "Run agr mcp serve --help for supported options.")
}

func toolHandler(lifetime context.Context, info *mcp.Implementation, p adapter.Plan, base invocation.Options, g *fsguard.Guard) mcp.ToolHandler {
	return func(parent context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		timeout := 11 * time.Minute
		if p.Def.Spec.ID == "instance.exec" || p.Def.Spec.ID == "instance.code.run" {
			timeout = 2 * time.Minute
		}
		ctx, stop := context.WithTimeout(parent, timeout)
		defer stop()
		detach := context.AfterFunc(lifetime, stop)
		defer detach()
		ctx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		var target struct {
			ID          string `json:"instance_id"`
			ClientToken string `json:"client_token"`
		}
		_ = json.Unmarshal(req.Params.Arguments, &target)
		ctx = context.WithValue(ctx, callKey{}, transfer{sandbox.Key(base.Config, target.ID), base.TokenSource, cancel})
		opts := base
		opts.RedactScope = &redact.SecretScope{}
		defer opts.RedactScope.Close()
		deps := command.Deps{Config: opts.Config, RedactScope: opts.RedactScope}
		r := deps.Redactor()
		observer, finish := progress.Start(ctx, req.Params.GetProgressToken(), r, req.Session.NotifyProgress)
		defer finish()
		opts.Observer = observer
		env, err := p.Run(ctx, req.Params.Arguments, opts, g)
		// Cancellation can race with a completed side effect or interrupt a
		// batch. Keep the command's summary, warnings and effects in that case.
		hasResult := env != nil && (env.Status == "partial" || env.Data != nil || env.Meta != nil && len(env.Meta.Effects) > 0)
		var canceledDetails map[string]any
		ctxErr := ctx.Err()
		if errors.Is(context.Cause(ctx), errBudget) {
			err = fsguard.TooLarge()
		} else if ctxErr != nil && !hasResult && (err == nil || client.IsContextOrTransportError(err) || interruptedRemoteExecution(err)) {
			// Carry the original details into the fresh cancellation failure.
			if err != nil {
				canceledDetails = toolFailure(deps, err).Details
			}
			err = ctxErr
		}
		if err != nil {
			failure := toolFailure(deps, err)
			if canceledDetails != nil {
				failure.Details = canceledDetails
			}
			id := p.Def.Spec.ID
			// Protocol-only rejections are declared by mcp.serve. Keep the
			// target visible without changing the CLI's business failure sets.
			switch failure.Code {
			case "CONFIRMATION_REQUIRED", "INVALID_REQUEST_INPUT", "INVALID_LOCAL_PATH", "LOCAL_FILE_ACCESS_DISABLED", "OUTPUT_TOO_LARGE":
				id = "mcp.serve"
			}
			env = output.NewFailedEnvelope(id, failure, config.GetBackend(), 0)
			if id == "mcp.serve" {
				env.Meta.Extra = map[string]any{"Tool": p.Tool.Name}
			}
			output.FinalizeEnvelope(env)
		}
		// Both returned errors and command results can carry CLI diagnostics.
		if f := env.Failure; f != nil {
			toolAdvice(p, target.ClientToken, f)
			if !hasResult {
				adjustRetry(p, target.ClientToken, f)
			}
		}
		// File content is a byte transport, even when it happens to look like
		// credentials. Sanitize metadata and all other data, including remote logs.
		var content any
		if p.Def.Spec.ID == "instance.file.download" {
			if data, ok := env.Data.(map[string]any); ok {
				content = data["Content"]
				delete(data, "Content")
			}
		}
		env.Data, err = r.SanitizeData(env.Data)
		if err != nil {
			return nil, errors.New("cannot encode tool data")
		}
		if data, ok := env.Data.(map[string]any); ok && content != nil {
			data["Content"] = content
		}
		result, err := toolResult(env)
		if err != nil {
			return nil, err
		}
		size, err := frameSize(info, req, result)
		if err != nil {
			return nil, errors.New("cannot encode tool response")
		}
		if size > mcp.DefaultMaxLineLength {
			failure := deps.Classify(fsguard.TooLarge()).Failure
			summary := oversizedResponse(p, env, failure, r)
			fallback, err := toolResult(summary)
			if err != nil {
				return nil, err
			}
			size, err := frameSize(info, req, fallback)
			if err != nil {
				return nil, errors.New("cannot encode tool response")
			}
			if size > mcp.DefaultMaxLineLength {
				return nil, errors.New("response exceeds frame limit")
			}
			return fallback, nil
		}
		return result, nil
	}
}

// toolFailure returns a private failure for toolAdvice and adjustRetry.
// Invocation errors are already redacted, and redaction is not idempotent.
func toolFailure(deps command.Deps, err error) *output.Failure {
	if adapter.IsSanitizedError(err) {
		f := *deps.ClassifyRaw(err).Failure
		return &f
	}
	return deps.Classify(err).Failure
}

// A sandbox transport can close after submission without returning a typed
// network error. Preserve the cancellation and the warning against retrying.
func interruptedRemoteExecution(err error) bool {
	var e *output.CLIError
	return errors.As(err, &e) && e.Failure != nil && e.Failure.SDKCode() == "" &&
		e.Failure.Code == "INTERNAL_ERROR" && e.Failure.Details["Stage"] == "remote_execute"
}

func oversizedResponse(p adapter.Plan, env *output.Envelope, failure *output.Failure, r redact.Redactor) *output.Envelope {
	failure.Retryable = false
	if p.Def.Spec.ID == "instance.file.download" {
		failure.Hint = `Use encoding: "base64" or download to an authorized local_path.`
	} else {
		failure.Hint = "The operation completed before its output exceeded the MCP frame limit. Inspect the remote state or reduce output size before retrying."
	}
	summary := output.NewFailedEnvelope("mcp.serve", failure, config.GetBackend(), 0)
	summary.Meta.Extra = map[string]any{
		"Tool":            p.Tool.Name,
		"OriginalCommand": env.Command,
		"OriginalStatus":  env.Status,
	}
	if env.Failure != nil && env.Failure.Code != "" {
		summary.Meta.Extra["OriginalFailureCode"] = r.RedactString(env.Failure.Code)
	}
	if env.Meta != nil && len(env.Meta.Effects) > 0 {
		// Invocation already sanitized the effects. Redaction is not idempotent.
		summary.Meta.Effects = slices.Clone(env.Meta.Effects)
	}
	output.FinalizeEnvelope(summary)
	return summary
}

func cliAdvice(s string) bool {
	return strings.Contains(s, "--") || strings.Contains(s, "agr ") || strings.Contains(s, "-o ")
}

// Preserve the action when the catalog names a CLI command as the way to do it.
var cliClauses = strings.NewReplacer(
	"Run agr instance list to verify ", "Verify ",
	"Run agr tool list to verify ", "Verify ",
	" from agr instance list", "",
	" from agr tool list", "",
	" with agr pre-cache-image-task get", "",
)

const genericToolHint = "Check the tool input schema and server configuration."

func withoutCLI(code, hint string) string {
	var kept strings.Builder
	for sentence := range strings.SplitAfterSeq(cliClauses.Replace(hint), ". ") {
		if !cliAdvice(sentence) {
			kept.WriteString(sentence)
		}
	}
	if text := strings.TrimSpace(kept.String()); text != "" {
		return text
	}
	if entry, ok := clouderror.LookupKnown(code); ok {
		return entry.Meaning
	}
	return genericToolHint
}

func forkSourceLookup(p adapter.Plan, f *output.Failure) bool {
	return p.Def.Spec.ID == "tool.fork" && f.Details["Operation"] == "DescribeSandboxToolList"
}

func toolAdvice(p adapter.Plan, clientToken string, f *output.Failure) {
	if cliAdvice(f.Fix) {
		f.Hint = strings.TrimSuffix(f.Hint, " Run '"+f.Fix+"'.")
		f.Fix = ""
	}
	if f.Code == "FILE_AUTH_FAILED" && f.Fix == "" && (strings.TrimSpace(f.Hint) == "" || cliAdvice(f.Hint)) {
		f.Hint = "Pass an existing sandbox account in the user parameter, or verify the sandbox access token."
	} else if cliAdvice(f.Hint) {
		switch f.Code {
		case "WAIT_TIMEOUT":
			f.Hint = "The operation may still be running. Check the current resource status before retrying."
		case "WAIT_FAILED":
			f.Hint = "Inspect Failure.Details.LastStatus and StatusReason before retrying."
		case "WAIT_PREEMPTED":
			f.Hint = "Another operation changed the resource state. Check its current status before retrying."
		case "ResourceInUse":
			f.Hint = "Check which resources still reference this resource and remove those references before retrying."
		case "LOCAL_FILE_ACCESS_DISABLED":
			f.Hint = "Use inline transfer or ask the server operator to authorize a local directory."
		case "CLIENT_TOKEN_CONFLICT":
			f.Hint = "Use a different client_token only for a new operation."
		case "REMOTE_CODE_FAILED":
			f.Hint = "Inspect Data.Error in the tool result."
		case "REMOTE_COMMAND_FAILED":
			f.Hint = "Inspect Data.ExitCode, Data.Stdout, and Data.Stderr in the tool result."
		default:
			f.Hint = withoutCLI(f.Code, f.Hint)
		}
	}
	if f.Code == "PARTIAL_DELETE_FAILED" {
		f.Fix = ""
		f.Retryable = false
		f.Hint = "Some deletions may already have been accepted before waiting failed. Inspect Warnings and check remote resource status for Data.FailedIds before retrying."
	}
	if !p.ClientTokenIdempotent || !f.Retryable || forkSourceLookup(p, f) {
		return
	}
	retry := "Retry with the same client_token to prevent duplicate creation."
	if strings.TrimSpace(clientToken) == "" {
		retry = "Check whether creation succeeded before retrying. Set a stable client_token to protect subsequent retries."
	}
	// Replace boilerplate retry advice, but keep service-specific recovery steps.
	const genericRetry = "Retry with exponential backoff up to three times. If the failure persists, contact support with the RequestId."
	hint := strings.TrimSpace(f.Hint)
	if entry, ok := clouderror.LookupKnown(f.Code); ok && hint != "" && hint != genericToolHint && hint != genericRetry && hint != entry.Meaning {
		retry = hint + " " + retry
	}
	f.Hint = retry
}

// A lost reply does not imply that a mutation was rolled back. Only a
// token sent on the original create can protect a retry from duplication.
func adjustRetry(p adapter.Plan, clientToken string, failure *output.Failure) {
	switch failure.Code {
	case "WAIT_TIMEOUT":
		if !policy.ReadOnly(p.Def) {
			failure.Retryable = false
			failure.Fix = ""
			if p.CreatesResource {
				failure.Hint = "Creation succeeded. Inspect the remote state before retrying."
			} else {
				failure.Hint = "The operation was accepted. Inspect the remote state by resource ID before retrying."
			}
		}
		return
	case "TIMEOUT", "CANCELED", "NETWORK_ERROR", "ClientError.NetworkError":
	default:
		return
	}
	id := p.Def.Spec.ID
	switch id {
	case "instance.exec", "instance.code.run", "instance.file.upload":
		failure.Fix = ""
		subject := "Execution"
		if id == "instance.file.upload" {
			subject = "Operation"
		}
		switch failure.Details["Stage"] {
		case "http_request", "remote_connect":
			failure.Retryable = true
			failure.Hint = subject + " was not submitted. Check the connection before retrying."
		default:
			// Missing or unfamiliar stages cannot rule out submission.
			failure.Retryable = false
			failure.Hint = subject + " may still be running. Inspect the remote state on the instance before retrying."
		}
	default:
		if forkSourceLookup(p, failure) {
			if failure.Code != "CANCELED" {
				failure.Retryable = true
				if failure.Code == "ClientError.NetworkError" {
					failure.Hint = "Source tool lookup failed before creation was submitted. Check network connectivity, then retry."
				}
			}
			return
		}
		if !p.CreatesResource && !p.ClientTokenIdempotent {
			return
		}
		failure.Fix = ""
		if !p.ClientTokenIdempotent {
			failure.Retryable = false
			failure.Hint = "Creation may have succeeded. Inspect the remote state before retrying."
			return
		}
		failure.Retryable = strings.TrimSpace(clientToken) != ""
		if failure.Retryable {
			failure.Hint = "Creation may have succeeded. Retry with the same client_token."
		} else if id != "instance.create" {
			failure.Hint = "Creation may have succeeded. Check the remote state before retrying. Set a stable client_token for future requests."
		} else if p.HasList {
			failure.Hint = "The instance may have been created. Check existing instances with agr_instance_list before retrying."
		} else {
			failure.Hint = "The instance may have been created. Check existing instances via the CLI or console before retrying."
		}
	}
}

func toolResult(env *output.Envelope) (*mcp.CallToolResult, error) {
	b, err := json.Marshal(env)
	if err != nil {
		return nil, errors.New("cannot encode tool result")
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}, StructuredContent: json.RawMessage(b), IsError: env.Status != "succeeded"}, nil
}

// Count both the escaped text and structured result. Encode the actual
// request ID, with a single-byte placeholder accounting for the final LF.
func frameSize(info *mcp.Implementation, req *mcp.CallToolRequest, result *mcp.CallToolResult) (int, error) {
	header, err := jsonrpc.EncodeMessage(&jsonrpc.Response{ID: req.ID, Result: json.RawMessage("0")})
	if err != nil {
		return 0, err
	}
	size := len(header)
	// v1.9.1 annotates completed per-request results after the handler.
	probe := *result
	if v, _ := req.Params.GetMeta()[mcp.MetaKeyProtocolVersion].(string); v == perRequestVersion {
		probe.SetMeta(mcp.Meta{mcp.MetaKeyServerInfo: info})
		size += len(`,"resultType":"complete"`)
	}
	encoded, err := json.Marshal(&probe)
	return size + len(encoded), err
}
