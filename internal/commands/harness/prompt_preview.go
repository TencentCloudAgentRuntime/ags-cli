package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/acpclient"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/harnesscli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const defaultCwd = "/workspace"

// promptDef returns the prompt workflow.
func promptDef() command.Def {
	spec := command.Spec{
		ID:    "harness.prompt",
		Path:  []string{"harness", "prompt"},
		Use:   "prompt <harness-id> [text]",
		Short: "Send one prompt to a harness and stream the reply",
		Long: "Connect to the harness over ACP, send one prompt turn, and stream the agent's reply. Use it to smoke-test a published harness without another client.\n\n" +
			"Pass the prompt as an argument or '-' to read stdin. Text output streams the reply to stdout and tool progress to stderr; -o json returns one envelope with the reply, StopReason, SessionId and AffinityId; -o ndjson streams ACP session updates.\n\n" +
			"Each run is a new ACP connection. To continue a conversation, pass the returned --session-id and --affinity-id; without the affinity value the request may reach another instance, and without a session space an earlier session may not exist there. Tool permission requests are answered 'cancelled'. Ctrl+C or timeout requests cancellation; the remote turn may still finish. An unfinished turn is never resent. Available in preview mode (AGR_UNSTABLE_PREVIEW=1).",
		Examples: []string{
			"Example - Ask one question:\n  agr harness prompt hns-a1b2c3d4 'List the files in /workspace'",
			"Example - Continue the same conversation:\n  agr harness prompt hns-a1b2c3d4 'Remember cedar' -o json --jq '.Data | {SessionId, AffinityId}'\n  agr harness prompt hns-a1b2c3d4 'What did I ask you to remember?' --session-id <session-id> --affinity-id <affinity-id>",
			"Example - Prompt from a file and stream events:\n  agr harness prompt hns-a1b2c3d4 - -o ndjson < task.md",
		},
		SupportsJSON:   true,
		SupportsNDJSON: true,
		Args: []command.ArgSpec{
			{Name: "harness-id", Required: true, Description: "Harness ID, such as hns-a1b2c3d4."},
			{Name: "text", Description: "Prompt text, or - to read stdin."},
		},
		Flags: []command.FlagSpec{
			harnesscli.StringFlag("cwd", "Working directory inside the instance (default /workspace); must exist there"),
			harnesscli.StringFlag("session-id", "Continue an existing ACP session instead of creating one; do not send concurrent turns to the same session"),
			harnesscli.StringFlag("affinity-id", "Affinity value from an earlier run, to reach the same instance"),
			{Name: "timeout", Usage: "Maximum time for endpoint/token preparation, session setup and the turn, such as 5m (default 10m)", Type: command.FlagString, Workflow: true},
		},
		Output: command.OutputSpec{DataType: "HarnessPromptData", Description: "Reply text, stop reason, session and affinity identifiers.", Effects: []string{"read:harness", "read:deployment-token", "create:acp-session", "update:acp-session"}},
		// The surface codes are listed first so their published order stays
		// stable: schema derivation would otherwise append them after the
		// prompt and data-plane codes below.
		Failures: append([]string{
			"INVALID_USAGE", "MISSING_REQUIRED_ARG", "MISSING_CLOUD_CREDENTIALS",
			"INVALID_PROMPT_INPUT", "INVALID_TIMEOUT", "PROMPT_FAILED", "PROMPT_TIMEOUT",
			"SESSION_CREATE_FAILED", "SESSION_RESTORE_FAILED",
		}, append(harnesscli.DeploymentFailureCodes(), acpclient.FailureCodes()...)...),
	}
	return command.Def{
		Spec: spec, Groups: harnesscli.Groups("harness"), Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			client, err := harnesscli.NewClient(deps, spec.ID)
			if err != nil {
				return command.Runtime{}, err
			}
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				return runPrompt(ctx, req, deps, client)
			})}, nil
		},
	}
}

func promptText(req command.Request) (string, error) {
	text, ok := req.ArgValues["text"]
	if !ok || strings.TrimSpace(text) == "" {
		return "", output.NewError(failure.MissingRequiredArg, "missing prompt text",
			"Pass the prompt as an argument, or '-' to read it from stdin: agr harness prompt <harness-id> 'Say hello'")
	}
	if text != "-" {
		return text, nil
	}
	if err := req.InputSource.RequireLocal(); err != nil {
		return "", err
	}
	if req.Stdin == nil {
		return "", output.NewError(failure.InvalidPromptInput, "stdin is not available", "Pass the prompt as an argument instead.")
	}
	const maxPromptBytes = 4 << 20
	data, err := io.ReadAll(io.LimitReader(req.Stdin, maxPromptBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxPromptBytes {
		return "", output.NewError(failure.InvalidPromptInput, "stdin prompt exceeds 4 MiB", "Reduce the size of the prompt and retry.")
	}
	if strings.TrimSpace(string(data)) == "" {
		return "", output.NewError(failure.InvalidPromptInput, "stdin was empty", "Pipe the prompt text into the command.")
	}
	return string(data), nil
}

func watchSignals(ctx context.Context, deps command.Deps) (context.Context, context.CancelFunc) {
	if deps.WatchSignals != nil {
		return deps.WatchSignals(ctx)
	}
	return signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
}

func runPrompt(ctx context.Context, req command.Request, deps command.Deps, client harnesscli.Client) (*command.Result, error) {
	text, err := promptText(req)
	if err != nil {
		return nil, err
	}
	timeout := 10 * time.Minute
	if raw := harnesscli.String(req, "timeout"); raw != "" {
		if timeout, err = time.ParseDuration(raw); err != nil || timeout <= 0 {
			return nil, output.NewError(failure.InvalidTimeout, fmt.Sprintf("invalid --timeout %q", raw), "Use a positive Go duration such as 30s or 5m.")
		}
	}
	cwd := harnesscli.String(req, "cwd")
	if cwd == "" {
		cwd = defaultCwd
	}
	harnessID := req.ArgValues["harness-id"]
	turnCtx, cancelTurn := context.WithTimeout(ctx, timeout)
	defer cancelTurn()
	signalCtx, stop := watchSignals(turnCtx, deps)
	defer stop()
	endpoint, _, err := harnesscli.PrepareEndpoint(signalCtx, deps, client, harnessID, harnesscli.String(req, "affinity-id"))
	if err != nil {
		return nil, err
	}
	mode := renderText
	switch {
	case deps.Globals.IsNDJSON:
		mode = renderNDJSON
	case deps.Globals.IsJSON:
		mode = renderNone
	}
	sink := &updates{ctx: ctx, mode: mode, out: deps.IO.Out, errOut: deps.IO.ErrOut, events: output.NewNDJSONWriter(deps.IO.Out, "harness.prompt")}
	session, err := acpclient.Connect(signalCtx, endpoint, sink)
	if err != nil {
		return nil, connectFailure(err, harnessID)
	}
	defer session.Close()

	sessionID := harnesscli.String(req, "session-id")
	if sessionID == "" {
		created, err := session.Conn.NewSession(signalCtx, acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}})
		if err != nil {
			return nil, rpcFailure(failure.SessionCreateFailed, session.Err(err), "Check that --cwd exists inside the instance; the default image provides /workspace.")
		}
		sessionID = string(created.SessionId)
	} else if err := restore(signalCtx, session, sessionID, cwd); err != nil {
		return nil, err
	}
	if mode == renderNDJSON {
		_ = sink.events.WriteStarted(map[string]any{"HarnessId": harnessID, "SessionId": sessionID})
	}
	sink.reset()
	started := time.Now()
	response, promptErr := session.Conn.Prompt(signalCtx, acp.PromptRequest{SessionId: acp.SessionId(sessionID), Prompt: []acp.ContentBlock{acp.TextBlock(text)}})
	cancelNote := "session/cancel was not confirmed"
	if promptErr != nil && signalCtx.Err() != nil {
		// Interrupted or timed out: ask the agent to stop, but report the
		// outcome as unknown because the turn may still finish remotely.
		if session.CancelAndClose(ctx, sessionID) == nil {
			cancelNote = "session/cancel was accepted"
		}
	}
	reply, calls := sink.freeze()
	data := map[string]any{
		"HarnessId":  harnessID,
		"SessionId":  sessionID,
		"AffinityId": session.Bridge.Affinity(),
		"Reply":      reply,
		"ToolCalls":  calls,
		"DurationMs": time.Since(started).Milliseconds(),
	}
	if promptErr != nil {
		cliErr := rpcFailure(failure.PromptFailed, session.Err(promptErr), "The turn outcome is unknown and was not resent. Inspect the session or send the next prompt explicitly.")
		if errors.Is(signalCtx.Err(), context.DeadlineExceeded) {
			cliErr = output.NewCLIError(&output.Failure{Code: string(failure.PromptTimeout), Kind: output.KindTimeout, Message: fmt.Sprintf("no reply within %s; %s; the turn outcome is unknown", timeout, cancelNote), Hint: "Raise --timeout, or continue with --session-id and --affinity-id."})
		}
		cliErr.Failure.Details = data
		if mode == renderNDJSON {
			_ = sink.events.WriteFailed(data, deps.Redactor().SanitizeFailure(cliErr.Failure))
			return &command.Result{StreamDone: true, ExitCode: cliErr.ExitCode, Failure: cliErr.Failure, Cause: cliErr}, nil
		}
		return nil, cliErr
	}
	data["StopReason"] = string(response.StopReason)
	return finish(mode, sink, data), nil
}

func restore(ctx context.Context, session *acpclient.Session, sessionID, cwd string) error {
	id := acp.SessionId(sessionID)
	var err error
	if session.Info.LoadSession {
		_, err = session.Conn.LoadSession(ctx, acp.LoadSessionRequest{SessionId: id, Cwd: cwd, McpServers: []acp.McpServer{}})
	} else {
		_, err = session.Conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: id, Cwd: cwd, McpServers: []acp.McpServer{}})
	}
	if err != nil {
		return rpcFailure(failure.SessionRestoreFailed, session.Err(err),
			"Pass the --affinity-id from the run that created the session, and the same --cwd. Without a session space, history exists only on the original instance.")
	}
	return nil
}

func finish(mode renderMode, sink *updates, data map[string]any) *command.Result {
	switch mode {
	case renderNDJSON:
		_ = sink.events.WriteCompleted(data)
		return &command.Result{StreamDone: true}
	case renderText:
		sink.endText()
		fmt.Fprintf(sink.errOut, "\n[%s] session %s", data["StopReason"], data["SessionId"])
		if affinity, _ := data["AffinityId"].(string); affinity != "" {
			fmt.Fprintf(sink.errOut, " affinity %s", affinity)
		}
		fmt.Fprintln(sink.errOut)
		return &command.Result{Data: data, Text: func(io.Writer) {}}
	}
	return &command.Result{Data: data}
}

func connectFailure(err error, harnessID string) error {
	return acpclient.Classify(err, fmt.Sprintf("The Deployment may still be starting an instance. Check 'agr harness endpoint %s --check'.", harnessID))
}

func rpcFailure(code failure.Code, err error, hint string) *output.CLIError {
	return output.NewCLIError(&output.Failure{Code: string(code), Kind: output.KindGenericError, Message: err.Error(), Hint: hint})
}

type renderMode int

const (
	renderText renderMode = iota
	renderNDJSON
	renderNone
)

// updates collects streamed reply text and tool activity from session/update.
type updates struct {
	ctx    context.Context
	mode   renderMode
	out    io.Writer
	errOut io.Writer
	events *output.NDJSONWriter

	mu      sync.Mutex
	text    strings.Builder
	tools   map[string]map[string]any
	order   []string
	pending bool
}

func (u *updates) reset() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.text.Reset()
	u.tools = map[string]map[string]any{}
	u.order = nil
}

// freeze stops queued notifications before diagnostics or terminal output.
// The caller now owns the tool maps, so they can be encoded without the lock.
func (u *updates) freeze() (string, []map[string]any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	calls := make([]map[string]any, 0, len(u.order))
	for _, id := range u.order {
		calls = append(calls, u.tools[id])
	}
	u.tools = nil
	u.order = nil
	return u.text.String(), calls
}

func (u *updates) SessionUpdate(_ context.Context, notification acp.SessionNotification) error {
	u.mu.Lock()
	if u.tools == nil {
		u.mu.Unlock()
		// Ignore replayed history before reset and late updates after finishing.
		return nil
	}
	defer observe.Emit(u.ctx, observe.ExecProgress, 0)
	defer u.mu.Unlock()
	if u.mode == renderNDJSON {
		_ = u.events.WriteEvent("update", acpclient.Raw(notification.Update))
	}
	update := notification.Update
	switch {
	case update.AgentMessageChunk != nil:
		chunk := acpclient.TextOf(update.AgentMessageChunk.Content)
		u.text.WriteString(chunk)
		if u.mode == renderText {
			fmt.Fprint(u.out, chunk)
			u.pending = !strings.HasSuffix(chunk, "\n")
		}
	case update.ToolCall != nil:
		call := update.ToolCall
		u.track(string(call.ToolCallId), map[string]any{"Title": call.Title, "Kind": string(call.Kind), "Status": string(call.Status)})
		u.progress(acpclient.ToolTitle(call.Title, call.Kind, &call.Status))
	case update.ToolCallUpdate != nil:
		call := update.ToolCallUpdate
		fields := map[string]any{}
		if call.Status != nil {
			fields["Status"] = string(*call.Status)
		}
		if call.Title != nil {
			fields["Title"] = *call.Title
		}
		u.track(string(call.ToolCallId), fields)
		if call.Status != nil && (*call.Status == acp.ToolCallStatusCompleted || *call.Status == acp.ToolCallStatusFailed) {
			title := ""
			if tool := u.tools[string(call.ToolCallId)]; tool != nil {
				title, _ = tool["Title"].(string)
			}
			u.progress(acpclient.ToolTitle(title, "", call.Status))
		}
	}
	return nil
}

func (u *updates) RequestPermission(_ context.Context, request acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if u.mode != renderNDJSON {
		fmt.Fprintf(u.errOut, "agr: declined a tool permission request (%s); prompt cannot approve tools\n", request.ToolCall.ToolCallId)
	}
	return acpclient.Cancelled(), nil
}

func (u *updates) track(id string, fields map[string]any) {
	tool, ok := u.tools[id]
	if !ok {
		tool = map[string]any{"ToolCallId": id}
		u.tools[id] = tool
		u.order = append(u.order, id)
	}
	for key, value := range fields {
		if value != "" {
			tool[key] = value
		}
	}
}

func (u *updates) progress(line string) {
	if u.mode != renderText {
		return
	}
	if u.pending {
		fmt.Fprintln(u.out)
		u.pending = false
	}
	fmt.Fprintf(u.errOut, "  ⋯ %s\n", line)
}

func (u *updates) endText() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.pending {
		fmt.Fprintln(u.out)
	}
}
