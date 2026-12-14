package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type mcpRouter struct {
	catalog  schemaCatalog
	readOnly bool
	globals  command.Globals
}

func newMCPServer(catalog schemaCatalog, readOnly bool) *mcp.Server {
	globals := runtimeGlobals()
	globals.ReadOnly = readOnly
	globals.Output, globals.IsJSON, globals.IsNDJSON = "json", true, false
	globals.NonInteractive, globals.NoColor, globals.GenerateSkeleton = true, true, false
	r := &mcpRouter{catalog: catalog, readOnly: readOnly, globals: globals}
	instructions := fmt.Sprintf("AGR %s channel. Use agr_discover to find commands, agr_schema to inspect inputs, agr_run to execute, and agr_explain for failure codes. ", apimeta.ActiveChannel())
	if readOnly {
		instructions += "Server started with --read-only. Only audited read-only commands are allowed."
	} else {
		instructions += "Mutations run without TTY confirmation prompts. Confirm intent before changing resources."
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "agr", Version: Version}, &mcp.ServerOptions{Instructions: instructions})
	closed, open, destructive := false, true, !readOnly
	local := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closed}
	mcp.AddTool(server, &mcp.Tool{Name: "agr_discover", Description: "Search runnable AGR commands. Filter by group prefix or read_only. Limit defaults to 50 (max 200).", Annotations: local}, r.discover)
	mcp.AddTool(server, &mcp.Tool{Name: "agr_schema", Description: "Inspect arguments, flags, request schema, examples and MCP permissions for a command.", Annotations: local}, r.schema)
	mcp.AddTool(server, &mcp.Tool{Name: "agr_run", Description: "Run an AGR command non-interactively. Use long flag names and pass positional args separately.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive, OpenWorldHint: &open}}, r.run)
	mcp.AddTool(server, &mcp.Tool{Name: "agr_explain", Description: "Explain an AGR failure code or list exit-codes.", Annotations: local}, mcpExplain)
	return server
}

func mcpRunnable(s CommandSchema) bool {
	switch s.Name {
	case "mcp", "help", "completion", "init", "update", "config.set", "schema", "explain":
		return false
	}
	return s.Kind != "group" && s.SupportsJson && !s.Interactive
}

// Some commands with no declared resource mutation can still execute
// arbitrary actions, write files, manage tunnels or disclose credentials.
var mcpReadOnlyDeny = map[string]bool{
	"api.call":                   true,
	"instance.code.run":          true,
	"instance.exec":              true,
	"instance.file.download":     true,
	"instance.mobile.adb":        true,
	"instance.mobile.connect":    true,
	"instance.mobile.disconnect": true,
	"credential.oauth2.acquire":  true,
	"credential.oauth2.complete": true,
	"credential.secret.get":      true,
	"instance.browser.vnc":       true,
	"harness.endpoint":           true,
}

func mcpReadOnlyAllowed(s CommandSchema) bool {
	return mcpRunnable(s) && !s.Mutation && !mcpReadOnlyDeny[s.Name]
}

type mcpDiscoverInput struct {
	Query    string `json:"query,omitempty"`
	Group    string `json:"group,omitempty"`
	ReadOnly bool   `json:"read_only,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

type mcpCommand struct {
	Name            string
	Summary         string
	Mutation        bool
	ReadOnlyAllowed bool
	SupportsDryRun  bool
	SupportsRequest bool
}

func (r *mcpRouter) discover(_ context.Context, _ *mcp.CallToolRequest, in mcpDiscoverInput) (*mcp.CallToolResult, any, error) {
	limit := min(in.Limit, 200)
	if limit <= 0 {
		limit = 50
	}
	group := strings.TrimSuffix(normalizeMCPCommand(in.Group), ".")
	query := strings.ToLower(strings.TrimSpace(in.Query))
	commands := make([]mcpCommand, 0, limit)
	total := 0
	for _, s := range r.catalog.Ordered {
		if !mcpRunnable(s) || (group != "" && !strings.HasPrefix(s.Name, group+".")) {
			continue
		}
		allowed := mcpReadOnlyAllowed(s)
		if (r.readOnly || in.ReadOnly) && !allowed {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(s.Name+" "+strings.Join(s.Aliases, " ")+" "+s.Summary), query) {
			continue
		}
		total++
		if len(commands) < limit {
			commands = append(commands, mcpCommand{
				Name: s.Name, Summary: s.Summary, Mutation: s.Mutation, ReadOnlyAllowed: allowed,
				SupportsDryRun: s.SupportsDryRun, SupportsRequest: s.SupportsRequest,
			})
		}
	}
	channel := apimeta.ActiveChannel()
	data := map[string]any{"Channel": channel, "ReadOnlyMode": r.readOnly, "TotalMatched": total, "Returned": len(commands), "Commands": commands}
	if channel == apimeta.Preview {
		data["Meta"] = map[string]any{"Channel": channel}
		data["Warnings"] = []string{output.PreviewNotice}
	}
	// With Out=any the SDK supplies both text and structured content without
	// advertising a large output schema in tools/list.
	return nil, data, nil
}

func normalizeMCPCommand(name string) string {
	parts := strings.Fields(name)
	if len(parts) > 1 && parts[0] == "agr" {
		parts = parts[1:]
	}
	return strings.Join(parts, ".")
}

func (r *mcpRouter) lookup(name string) (CommandSchema, error) {
	name = normalizeMCPCommand(name)
	if s, ok := r.catalog.byName[name]; ok {
		return s, nil
	}
	// Resolve aliases at every path component against the public Cobra tree.
	if s, ok := lookupSchema(rootCmd, name); ok {
		if _, public := r.catalog.byName[s.Name]; public {
			return s, nil
		}
	}
	return CommandSchema{}, output.NewUsageError("INVALID_USAGE", "unknown command: "+name, "Use agr_discover to find commands.")
}

type mcpSchemaInput struct {
	Command string `json:"command"`
}

func (r *mcpRouter) schema(ctx context.Context, _ *mcp.CallToolRequest, in mcpSchemaInput) (*mcp.CallToolResult, any, error) {
	start := time.Now()
	s, err := r.lookup(in.Command)
	if err != nil {
		return mcpFailure(ctx, "schema", err, start, "")
	}
	result := &CmdResult{Data: s, MetaExtra: map[string]any{"McpRunnable": mcpRunnable(s), "McpReadOnlyAllowed": mcpReadOnlyAllowed(s)}}
	return mcpRender(ctx, buildEnvelope("schema", result, time.Since(start).Milliseconds()), "")
}

type mcpExplainInput struct {
	Code string `json:"code"`
}

func mcpExplain(ctx context.Context, _ *mcp.CallToolRequest, in mcpExplainInput) (*mcp.CallToolResult, any, error) {
	start := time.Now()
	result, err := explainFn(nil, []string{strings.TrimSpace(in.Code)})
	if err != nil {
		return mcpFailure(ctx, "explain", err, start, "")
	}
	return mcpRender(ctx, buildEnvelope("explain", result, time.Since(start).Milliseconds()), "")
}

type mcpRunInput struct {
	Command string         `json:"command" jsonschema:"Command name such as instance.list or agr instance list"`
	Args    []string       `json:"args,omitempty" jsonschema:"Positional arguments including -- before remote command arguments"`
	Flags   map[string]any `json:"flags,omitempty" jsonschema:"Long flag names without dashes mapped to values or arrays for repeated flags"`
	Request map[string]any `json:"request,omitempty" jsonschema:"Structured --request body when SupportsRequest is true"`
	JQ      string         `json:"jq,omitempty" jsonschema:"Optional jq expression on the agr.v1 envelope. Returns text only."`
	Stdin   string         `json:"stdin,omitempty" jsonschema:"UTF-8 input for commands that read stdin"`
}

// Preserve integer precision throughout nested requests and flag values.
func (in *mcpRunInput) UnmarshalJSON(data []byte) error {
	type input mcpRunInput
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode((*input)(in))
}

func (r *mcpRouter) run(ctx context.Context, _ *mcp.CallToolRequest, in mcpRunInput) (res *mcp.CallToolResult, out any, err error) {
	start := time.Now()
	ctx = output.WithSecretScope(ctx)
	id := normalizeMCPCommand(in.Command)
	defer func() {
		if v := recover(); v != nil {
			if output.FailureCheckForTest != nil {
				panic(v)
			}
			res, out, err = mcpFailure(ctx, id, fmt.Errorf("internal error running AGR command"), start, "")
		}
	}()
	if err := output.ValidateJQ(in.JQ); err != nil {
		return mcpFailure(ctx, id, output.NewUsageError("INVALID_JQ_EXPRESSION", err.Error(), "Check your jq expression before running the command."), start, "")
	}
	s, err := r.lookup(in.Command)
	if err != nil {
		return mcpFailure(ctx, id, err, start, in.JQ)
	}
	id = s.Name
	if !mcpRunnable(s) {
		hint := "Use agr_discover to find runnable commands."
		switch id {
		case "schema", "help":
			hint = "Use the agr_schema tool."
		case "explain":
			hint = "Use the agr_explain tool."
		}
		return mcpFailure(ctx, id, output.NewUsageError("MCP_COMMAND_BLOCKED", id+" cannot run through agr_run", hint), start, in.JQ)
	}
	if r.readOnly && !mcpReadOnlyAllowed(s) {
		return mcpFailure(ctx, id, mcpReadOnlyError(id), start, in.JQ)
	}
	var stdout bytes.Buffer
	result, err := r.execute(ctx, s, in, &stdout)
	if err != nil {
		return mcpFailure(ctx, id, err, start, in.JQ)
	}
	if result == nil {
		result = &CmdResult{}
	}
	if result.Handled {
		return mcpText(stdout.String(), resultStatus(result) != "succeeded"), nil, nil
	}
	for i, warning := range result.Warnings {
		result.Warnings[i] = redactSensitiveContext(ctx, warning)
	}
	return mcpRender(ctx, buildEnvelopeContext(ctx, id, result, time.Since(start).Milliseconds()), in.JQ)
}

func mcpReadOnlyError(input string) error {
	return output.NewUsageError("MCP_COMMAND_BLOCKED", input+" is blocked by --read-only", "Use agr_discover to find commands allowed by this read-only server.")
}

var mcpBuiltins = map[string]CmdFunc{
	"version": versionFn, "status": statusFn, "doctor": doctorFn, "config.path": configPathFn, "config.show": configShowFn,
}

func (r *mcpRouter) execute(ctx context.Context, s CommandSchema, in mcpRunInput, stdout *bytes.Buffer) (*CmdResult, error) {
	if fn := mcpBuiltins[s.Name]; fn != nil {
		for key, val := range in.Flags {
			if err := checkMCPFlag(strings.TrimPrefix(key, "--"), val); err != nil {
				return nil, err
			}
		}
		if len(in.Args) > 0 || len(in.Flags) > 0 || in.Request != nil || in.Stdin != "" {
			return nil, output.NewUsageError("INVALID_USAGE", s.Name+" accepts no args, flags, request or stdin", "Pass only command and optionally jq.")
		}
		cmd := &cobra.Command{}
		cmd.SetContext(ctx)
		return fn(cmd, nil)
	}
	def, ok := commandRegistry.Lookup(s.Name)
	if !ok {
		return nil, output.NewUsageError("MCP_COMMAND_BLOCKED", "no MCP handler for "+s.Name, "Use agr_discover to find runnable commands.")
	}
	var stderr bytes.Buffer
	streams := &iostreams.IOStreams{In: strings.NewReader(in.Stdin), Out: stdout, ErrOut: &stderr}
	defer func() {
		if stderr.Len() > 0 {
			fmt.Fprint(ios.ErrOut, redactDiagnosticContext(ctx, stderr.String()))
		}
	}()
	deps := newRuntimeDeps(s.Name, streams, r.globals)
	deps.ClassifyError = func(err error) *output.CLIError { return classifyCLIErrorContext(ctx, err) }
	leaf, err := cmdtree.BuildCommand(def, deps)
	if err != nil {
		return nil, err
	}
	leaf.SetOut(&stderr)
	leaf.SetErr(&stderr)
	leaf.SetContext(ctx)
	argv, err := mcpArgv(s, leaf, in, r.readOnly)
	if err != nil {
		return nil, err
	}
	if err := leaf.ParseFlags(argv); err != nil {
		return nil, output.NewUsageError("INVALID_USAGE", err.Error(), "Use agr_schema to check flag types.")
	}
	args := leaf.Flags().Args()
	if err := leaf.ValidateArgs(args); err != nil {
		return nil, err
	}
	result, err := runRegistryModuleWithDeps(leaf, def, def.Spec, args, deps)
	return FromCommandResult(result), err
}

func mcpFailure(ctx context.Context, id string, err error, start time.Time, jq string) (*mcp.CallToolResult, any, error) {
	failure := withIdempotencyHint(id, classifyCLIErrorContext(ctx, err).Failure)
	return mcpRender(ctx, output.NewFailedEnvelope(id, failure, config.GetBackend(), time.Since(start).Milliseconds()), jq)
}

func mcpText(text string, failed bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: failed}
}

func mcpRender(ctx context.Context, env *output.Envelope, jq string) (*mcp.CallToolResult, any, error) {
	failed := env.Status != "succeeded"
	var rendered bytes.Buffer
	// RenderEnvelope checks the original failure even when jq filters it out.
	if err := output.RenderEnvelope(&rendered, env, jq); err != nil {
		if jq == "" {
			return nil, nil, err
		}
		// Filtering happens after execution. Keep the unfiltered result so
		// callers can reconcile mutations even when jq evaluation fails.
		hint := "Inspect the original failure in Details before retrying."
		if env.Status != "failed" {
			hint = "The command already ran. Inspect Data and Meta.Effects before retrying any mutation."
		}
		failure := classifyCLIErrorContext(ctx, output.NewUsageError("INVALID_JQ_EXPRESSION", err.Error(), hint)).Failure
		failure.Details = map[string]any{"OriginalStatus": env.Status}
		if env.Failure != nil {
			failure.Details["OriginalFailure"] = env.Failure
		}
		env.Status, env.Failure = "failed", failure
		return mcpRender(ctx, env, "")
	}
	res := mcpText(rendered.String(), failed)
	if jq == "" {
		// The SDK skips typed output on IsError. Set both representations here
		// so clients can inspect structured failures as well as successes.
		var data map[string]any
		dec := json.NewDecoder(&rendered)
		dec.UseNumber()
		if err := dec.Decode(&data); err != nil {
			return nil, nil, err
		}
		res.StructuredContent = data
	}
	return res, nil, nil
}
