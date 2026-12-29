package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdschema"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

func init() {
	rootCatalog.root = rootCmd
	schemaCmd.RunE = Wrap("schema", schemaFn)
	rootCmd.AddCommand(schemaCmd)
	registerBuiltinSchemaDef(command.Def{
		Spec: command.Spec{
			ID:                  "schema",
			SkipConfigPreflight: true,
			Path:                []string{"schema"},
			Use:                 "schema [command-name]",
			Short:               "Show command schema for machine consumption",
			Args:                []command.ArgSpec{{Name: "command-name"}},
			SupportsJSON:        true,
		},
		Source: command.SourceBuiltin,
	})
}

type CommandSchema = cmdschema.CommandSchema
type ArgSchema = cmdschema.ArgSchema
type FlagSchema = cmdschema.FlagSchema
type RequestSchema = cmdschema.RequestSchema
type RequirementSchema = cmdschema.RequirementSchema
type PropertySchema = cmdschema.PropertySchema

var schemaCmd = &cobra.Command{
	Use:   "schema [command-name]",
	Short: "Show command schema for machine consumption",
	Long: `Show the schema of commands for machine consumption.

Without arguments, shows all command schemas.
With a command name (dot-separated), shows that command's schema.`,
	Example: exampleBlocks(
		"agr schema -o json",
		"agr schema instance.code.run -o json",
		"agr schema instance.create -o json",
	),
	Args: cobra.MaximumNArgs(1),
}

func schemaFn(cmd *cobra.Command, args []string) (*CmdResult, error) {
	if len(args) == 1 {
		if schema, ok := lookupSchema(cmd.Root(), args[0]); ok {
			return OK(schema, func(w io.Writer) { renderSchemaText(w, schema) }), nil
		}
		return nil, fmt.Errorf("unknown command: %s", args[0])
	}

	catalog := buildSchemaCatalog(cmd.Root())
	data := map[string]any{
		"Commands": catalog.Ordered, "ExitCodes": exitCodeTable(),
		"GlobalFlags":   globalFlagSchemas(cmd.Root()),
		"FailuresScope": "Commands[].Failures lists command-specific CLI-owned codes. Global runtime and startup/config codes (such as CANCELED, INTERNAL_ERROR, NETWORK_ERROR, TIMEOUT, and INVALID_CONFIG) and pass-through Tencent Cloud SDK codes (such as AuthFailure.*, ClientError.*, and ResourceNotFound.*) are not repeated on every command. Run 'agr explain <CODE> -o json' for affected commands and guidance.",
		"FailureDetails": map[string]any{
			"InstanceId": map[string]string{"Type": "string", "Description": "Sandbox instance involved in a failed remote connection or invocation."},
			"Operation":  map[string]string{"Type": "string", "Description": "Observed operation or API action, without command arguments or payloads."},
			"Program":    map[string]string{"Type": "string", "Description": "Local subprocess executable; arguments and environment are omitted."},
			"Path":       map[string]string{"Type": "string", "Description": "Necessary local file path, or stdin/stdout for stream input/output."},
			"Field":      map[string]string{"Type": "string", "Description": "Configuration or request field name, never its value."},
			"Line":       map[string]string{"Type": "integer", "Description": "Configuration parser line when available."},
			"Column":     map[string]string{"Type": "integer", "Description": "Configuration parser column when available."},

			"LogPath":     map[string]string{"Type": "string", "Description": "Tunnel log path on startup failure, only when the log file was successfully created."},
			"TimeoutMs":   map[string]string{"Type": "integer", "Description": "Known request, WebSocket handshake or readiness budget in milliseconds, captured before the operation (not elapsed time). Omitted when no budget is available."},
			"Endpoint":    map[string]string{"Type": "string", "Description": "HTTP/WebSocket destination without user information, query or fragment."},
			"RequestId":   map[string]string{"Type": "string", "Description": "Server request identifier when available. HTTP/WebSocket response headers accept X-TC-RequestId, then X-Request-Id; only nonempty printable ASCII values without spaces, at most 256 bytes, are retained. Other response headers and bodies are omitted."},
			"ConnectCode": map[string]string{"Type": "string", "Description": "Uppercase Connect error code printed on the ConnectCode: stderr line for a failed instance login session, when available."},
			"ExitCode":    map[string]string{"Type": "integer", "Description": "Observed local subprocess exit code. Remote program exits remain business results."},
			"Stage":       map[string]string{"Type": "string", "Description": "Observed boundary, such as http_request, websocket_handshake, subprocess_start, subprocess_exit, config_read, config_parse, config_decode, config_validate, request_input, request_parse, local_file, file_transfer, remote_connect, remote_execute, local_terminal, remote_start, remote_ready or remote_stream. Tunnel readiness retains start, exit, readiness_protocol and readiness_wait. Proxy logs use http_request, http_response and ws_handshake. No inferred DNS/TCP/TLS stage."},
			"HTTPStatus":  map[string]string{"Type": "integer", "Description": "Observed HTTP response status; absent when no response was received or the SDK does not expose it. Mobile handshake HTTP 401/403 uses TUNNEL_AUTH_FAILED. Proxy metadata appears in diagnostics, not a CLI response envelope."},

			"PagesFetched": map[string]string{"Type": "integer", "Description": "Number of pages or ID batches fetched successfully before pagination failed."},
			"ItemsFetched": map[string]string{"Type": "integer", "Description": "Number of items fetched before pagination failed, counted before deduplication."},
			"TotalPages":   map[string]string{"Type": "integer", "Description": "Estimated page count based on a reported item total and the requested page size, or planned batch count for a chunked ID query."},
			"FailedOffset": map[string]string{"Type": "integer", "Description": "Zero-based item offset of the failed page request."},
			"FailedBatch":  map[string]string{"Type": "integer", "Description": "One-based batch number of the failed chunked ID query."},
			"MaxPages":     map[string]string{"Type": "integer", "Description": "Maximum number of pages allowed for an --all query."},
			"TotalCount":   map[string]string{"Type": "integer", "Description": "Reported total number of matching items, when available for a page-limit error."},
			"FilterHint":   map[string]string{"Type": "string", "Description": "Guidance for narrowing a paginated query with filters."},
		},
	}
	return OK(data, func(w io.Writer) {
		fmt.Fprintf(w, "%-35s %s\n", "COMMAND", "SUMMARY")
		for _, s := range catalog.Ordered {
			fmt.Fprintf(w, "%-35s %s\n", s.Name, s.Summary)
		}
	}), nil
}

func globalFlagSchemas(root *cobra.Command) []FlagSchema {
	var flags []FlagSchema
	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if !flag.Hidden {
			flags = append(flags, FlagSchema{Name: flag.Name, Shorthand: flag.Shorthand, Type: flag.Value.Type(), Description: flag.Usage, Default: flag.DefValue})
		}
	})
	return flags
}

func renderSchemaText(w io.Writer, s CommandSchema) {
	fmt.Fprintf(w, "Command:         %s\n", s.Name)
	fmt.Fprintf(w, "Summary:         %s\n", s.Summary)
	if len(s.Aliases) > 0 {
		fmt.Fprintf(w, "Aliases:         %s\n", strings.Join(s.Aliases, ", "))
	}
	if s.Kind != "" {
		fmt.Fprintf(w, "Kind:            %s\n", s.Kind)
	}
	if s.ResolvedFrom != "" {
		fmt.Fprintf(w, "ResolvedFrom:    %s\n", s.ResolvedFrom)
	}
	fmt.Fprintf(w, "Mutation:        %v\n", s.Mutation)
	fmt.Fprintf(w, "CreatesResource: %v\n", s.CreatesResource)
	if s.ConditionalCreatesResource {
		fmt.Fprintln(w, "ConditionalCreatesResource: true")
	}
	fmt.Fprintf(w, "Idempotency:     %s\n", s.Idempotency)
	fmt.Fprintf(w, "Interactive:     %v\n", s.Interactive)
	fmt.Fprintf(w, "RequiresAuth:    %v\n", s.RequiresAuth)
	fmt.Fprintf(w, "SupportsJson:    %v\n", s.SupportsJson)
	fmt.Fprintf(w, "SupportsNdjson:  %v\n", s.SupportsNdjson)
	fmt.Fprintf(w, "SupportsJq:      %v\n", s.SupportsJq)
	fmt.Fprintf(w, "SupportsRequest: %v\n", s.SupportsRequest)
	if len(s.Subcommands) > 0 {
		fmt.Fprintln(w, "\nSubcommands:")
		for _, subcommand := range s.Subcommands {
			fmt.Fprintf(w, "  %s\n", subcommand)
		}
	}
	if len(s.Args) > 0 {
		fmt.Fprintln(w, "\nArgs:")
		for _, a := range s.Args {
			req := ""
			if a.Required {
				req = " (required)"
			}
			fmt.Fprintf(w, "  %-20s %s%s\n", a.Name, a.Type, req)
		}
	}
	if len(s.Flags) > 0 {
		fmt.Fprintln(w, "\nFlags:")
		for _, f := range s.Flags {
			sh := ""
			if f.Shorthand != "" {
				sh = fmt.Sprintf(" (-%s)", f.Shorthand)
			}
			req := ""
			if f.Required {
				req = " (required)"
			}
			fmt.Fprintf(w, "  --%s%s  %s%s\n", f.Name, sh, f.Type, req)
			if f.Description != "" {
				fmt.Fprintf(w, "      %s\n", f.Description)
			}
			if f.Format != "" {
				fmt.Fprintf(w, "      Format: %s\n", f.Format)
			}
			if f.Default != "" {
				fmt.Fprintf(w, "      Default: %s\n", f.Default)
			}
			for _, ex := range f.Examples {
				fmt.Fprintf(w, "      Example: %s\n", ex)
			}
		}
	}
}

type schemaCatalog struct {
	Ordered                  []CommandSchema
	byName                   map[string]CommandSchema
	byFailure                map[string][]string
	allCommands, withoutJSON []string
}

// Cobra removes and reattaches help on every InitDefaultHelpCmd call.
// Once the tree is assembled, simultaneous schema lookups must only read it.
func ensureDefaultHelpCmd(root *cobra.Command) {
	for _, child := range root.Commands() {
		if child.Name() == "help" {
			return
		}
	}
	root.InitDefaultHelpCmd()
}

// lookupSchema resolves aliases against the lightweight tree without building
// the catalog or loading any command's Cobra flags.
func lookupSchema(root *cobra.Command, name string) (CommandSchema, bool) {
	ensureDefaultHelpCmd(root)
	cmd, ok := findPublicCommandByID(root, name)
	if !ok && name == "help" {
		cmd, _, _ = root.Find([]string{"help"})
		ok = cmd != root
	}
	if !ok {
		return CommandSchema{}, false
	}
	schema := schemaForCommand(cmd)
	if name != schema.Name {
		schema.ResolvedFrom = name
	}
	return schema, true
}

func deriveCommandSchema(cmd *cobra.Command, commandID string) CommandSchema {
	schema := CommandSchema{
		Name:            commandID,
		Kind:            "command",
		Summary:         cmd.Short,
		Mutation:        false,
		CreatesResource: false,
		Idempotency:     "none",
		SupportsDryRun:  false,
		Interactive:     false,
		RequiresAuth:    false,
		SupportsJson:    true,
		SupportsNdjson:  false,
		SupportsJq:      true,
		SupportsRequest: false,
		Args:            []ArgSchema{},
		Flags:           []FlagSchema{},
	}
	if cmd.HasAvailableSubCommands() {
		schema.Kind = "group"
		schema.Output = "CommandGroup"
	} else if !cmd.Runnable() {
		schema.Kind = "command"
		schema.Output = "Help"
	}
	return schema
}

func findPublicCommandByID(root *cobra.Command, commandID string) (*cobra.Command, bool) {
	current := root
	for _, part := range strings.Split(commandID, ".") {
		found := false
		for _, child := range current.Commands() {
			if !isPublicCommand(child) {
				continue
			}
			if child.Name() == part || containsString(child.Aliases, part) {
				current = child
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	return current, true
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

// Registration and tree assembly happen before execution. Cache only the
// process root, keeping the catalog and its inverse index in one snapshot.
var rootCatalog struct {
	root *cobra.Command
	sync.Mutex
	snapshot *schemaCatalog
}

func invalidateSchemaCatalog() {
	rootCatalog.Lock()
	defer rootCatalog.Unlock()
	rootCatalog.snapshot = nil
}

func buildSchemaCatalog(root *cobra.Command) schemaCatalog {
	if root != rootCatalog.root {
		return newSchemaCatalog(root)
	}
	rootCatalog.Lock()
	defer rootCatalog.Unlock()
	if rootCatalog.snapshot == nil {
		catalog := newSchemaCatalog(root)
		rootCatalog.snapshot = &catalog
	}
	return *rootCatalog.snapshot
}

func newSchemaCatalog(root *cobra.Command) schemaCatalog {
	ensureDefaultHelpCmd(root)
	catalog := schemaCatalog{byName: map[string]CommandSchema{}}
	addCommand := func(cmd *cobra.Command) {
		schema := schemaForCommand(cmd)
		catalog.Ordered = append(catalog.Ordered, schema)
		catalog.byName[schema.Name] = schema
	}
	walkPublicCommands(root, addCommand)
	if helpCmd, _, err := root.Find([]string{"help"}); err == nil && helpCmd != root {
		addCommand(helpCmd)
	}

	catalog.byFailure = make(map[string][]string)
	for _, s := range catalog.Ordered {
		if s.Kind == "command" {
			catalog.allCommands = append(catalog.allCommands, s.Name)
			if !s.SupportsJson {
				catalog.withoutJSON = append(catalog.withoutJSON, s.Name)
			}
		}
		for _, code := range s.Failures {
			catalog.byFailure[code] = append(catalog.byFailure[code], s.Name)
		}
		// Compatibility attribution for explain only. These aliases must not
		// become declarations for strict envelope checks.
		if s.RequiresAuth {
			catalog.byFailure["AUTH_FAILED"] = append(catalog.byFailure["AUTH_FAILED"], s.Name)
		}
		if slices.Contains(s.Failures, "MISSING_INSTANCE") {
			catalog.byFailure["INSTANCE_NOT_FOUND"] = append(catalog.byFailure["INSTANCE_NOT_FOUND"], s.Name)
		}
	}
	catalog.allCommands = uniqueSorted(catalog.allCommands)
	catalog.withoutJSON = uniqueSorted(catalog.withoutJSON)
	for code, names := range catalog.byFailure {
		catalog.byFailure[code] = uniqueSorted(names)
	}
	return catalog
}

func finalizeSchema(schema CommandSchema) CommandSchema {
	if schema.Kind == "" {
		if len(schema.Subcommands) > 0 || schema.Output == "CommandGroup" {
			schema.Kind = "group"
		} else {
			schema.Kind = "command"
		}
	}
	// A command that declared no idempotency contract is not idempotent, and
	// derivation from the request properties has already run by now.
	if schema.Idempotency == "" {
		schema.Idempotency = "none"
	}
	// --dry-run exists only to preview a mutation, so its presence defines the
	// capability; a hand-written SupportsDryRun=true without the flag would be
	// just as wrong as the reverse.
	schema.SupportsDryRun = hasFlagName(schema.Flags, "dry-run")
	schema.Failures = appendUniqueStrings(schema.Failures, "INVALID_USAGE")
	if hasValidatedRequiredArg(schema.Args) {
		schema.Failures = appendUniqueStrings(schema.Failures, "MISSING_REQUIRED_ARG")
	}
	if slices.ContainsFunc(schema.Flags, func(f FlagSchema) bool { return f.Required }) {
		schema.Failures = appendUniqueStrings(schema.Failures, "MISSING_REQUIRED_FLAG")
	}
	if schema.RequiresAuth && !schema.AggregatesCloudFailures {
		schema.Failures = appendUniqueStrings(schema.Failures, "MISSING_CLOUD_CREDENTIALS")
	}
	if schema.SupportsRequest {
		if hasFlagName(schema.Flags, "generate-skeleton") || requestHasMappedFlag(schema) {
			schema.Failures = appendUniqueStrings(schema.Failures, "REQUEST_FLAG_CONFLICT")
		}
		if requestBindsPositional(schema) {
			schema.Failures = appendUniqueStrings(schema.Failures, "REQUEST_ARG_CONFLICT")
		}
		schema.Failures = appendUniqueStrings(schema.Failures, "INVALID_REQUEST_JSON")
	}
	if schema.SupportsRequest && requestRequiresFlag(schema) {
		// A required request member without a positional argument is supplied
		// by a flag (or --request), so omitting it reports MISSING_REQUIRED_FLAG.
		schema.Failures = appendUniqueStrings(schema.Failures, "MISSING_REQUIRED_FLAG")
	}
	if hasFlagType(schema.Flags, "json") {
		schema.Failures = appendUniqueStrings(schema.Failures, "INVALID_JSON_FLAG")
	}
	if schema.SupportsRequest || hasFlagType(schema.Flags, "json") {
		// --request and JSON flags all read through the shared reader that
		// reports INVALID_REQUEST_INPUT for unreadable stdin or @file input.
		schema.Failures = appendUniqueStrings(schema.Failures, "INVALID_REQUEST_INPUT")
	}
	// Even text-only commands can render JSON error envelopes for invalid
	// invocations, and the shared renderer applies explicit --jq to those.
	if schema.Name != "mcp.serve" { // stdio rejects --jq before rendering anything.
		schema.Failures = appendUniqueStrings(schema.Failures, "INVALID_JQ_EXPRESSION")
	}
	if schema.Kind == "command" && !schema.SupportsJson {
		schema.Failures = appendUniqueStrings(schema.Failures, "UNSUPPORTED_OUTPUT")
	}
	if schema.SupportsJson && !schema.SupportsNdjson {
		schema.Failures = appendUniqueStrings(schema.Failures, "NDJSON_REQUIRES_STREAM")
	}
	return schema
}

func walkPublicCommands(root *cobra.Command, visit func(*cobra.Command)) {
	var walk func(*cobra.Command)
	walk = func(parent *cobra.Command) {
		for _, child := range parent.Commands() {
			if !isPublicCommand(child) {
				continue
			}
			visit(child)
			walk(child)
		}
	}
	walk(root)
}

func publicSubcommandIDs(cmd *cobra.Command) []string {
	var ids []string
	for _, child := range cmd.Commands() {
		if !isPublicCommand(child) {
			continue
		}
		ids = append(ids, canonicalCommandID(child))
	}
	return ids
}

func isPublicCommand(cmd *cobra.Command) bool {
	return cmd != nil && cmd.IsAvailableCommand() && !cmd.Hidden
}

var builtinSchemaDefs []command.Def

func lookupDef(id string) (command.Def, bool) {
	def, ok := lookupDefIncludingHidden(id)
	return def, ok && !def.Spec.Hidden
}

func lookupDefIncludingHidden(id string) (command.Def, bool) {
	if def, ok := commandRegistry.Lookup(id); ok {
		return def, true
	}
	for _, def := range builtinSchemaDefs {
		if def.Spec.ID == id {
			return def, true
		}
	}
	return command.Def{}, false
}

func schemaForCommand(cmd *cobra.Command) CommandSchema {
	id := canonicalCommandID(cmd)
	def, ok := lookupDef(id)
	var schema CommandSchema
	examples := cmd.Example
	if ok {
		schema = schemaFromDef(def)
		if examples == "" && def.Source != command.SourceBuiltin {
			_, examples = cmdtree.HelpText(def.Spec)
		}
	} else {
		schema = deriveCommandSchema(cmd, id)
	}
	if cmd.Short != "" {
		schema.Summary = cmd.Short
	}
	schema.Aliases = slices.Clone(cmd.Aliases)
	if rendered := exampleCommands(examples); len(rendered) > 0 {
		schema.Examples = rendered
	}
	schema.Subcommands = publicSubcommandIDs(cmd)
	if len(schema.Subcommands) > 0 {
		schema.Kind = "group"
		schema.Output = "CommandGroup"
	}
	return finalizeSchema(schema)
}

// registerBuiltinSchemaDef registers schema metadata for a command that
// internal/cli builds by hand, so built-in commands and registry commands flow
// through the same schemaFromDef derivation.
func registerBuiltinSchemaDef(desc command.Def) {
	defer invalidateSchemaCatalog()
	builtinSchemaDefs = append(builtinSchemaDefs, desc)
}

func schemaFromDef(def command.Def) CommandSchema { return cmdschema.FromDef(def) }
func hasFlagType(flags []FlagSchema, typ string) bool {
	for _, flag := range flags {
		if flag.Type == typ {
			return true
		}
	}
	return false
}

func requestHasMappedFlag(schema CommandSchema) bool {
	if schema.RequestSchema != nil {
		for _, property := range schema.RequestSchema.Properties {
			if property.CliFlag != nil && hasFlagName(schema.Flags, *property.CliFlag) {
				return true
			}
		}
	}
	return false
}

func requestBindsPositional(schema CommandSchema) bool {
	if schema.RequestSchema == nil {
		return false
	}
	if def, ok := commandRegistry.Lookup(schema.Name); ok && def.API != nil {
		for _, field := range def.API.Fields {
			for _, input := range field.Inputs {
				if input.Positional && hasArgName(schema.Args, cmdschema.ArgName(input.Name)) {
					return true
				}
			}
		}
		return false
	}
	return slices.ContainsFunc(schema.Args, func(arg ArgSchema) bool {
		_, bound := schema.RequestSchema.Properties[arg.Name]
		return bound && !arg.AfterDash
	})
}

// requestRequiresFlag reports whether every valid request needs a required
// member that cannot be supplied positionally.
func requestRequiresFlag(schema CommandSchema) bool {
	if schema.RequestSchema == nil {
		return false
	}
	for _, name := range schema.RequestSchema.Required {
		if hasArgName(schema.Args, name) {
			continue
		}
		return true
	}
	for _, branch := range schema.RequestSchema.AnyOf {
		if !slices.ContainsFunc(branch.Required, func(name string) bool { return !hasArgName(schema.Args, name) }) {
			return false
		}
	}
	return len(schema.RequestSchema.AnyOf) > 0
}

func hasArgName(args []ArgSchema, name string) bool {
	for _, arg := range args {
		if arg.Name == name && !arg.AfterDash {
			return true
		}
	}
	return false
}

func hasFlagName(flags []FlagSchema, name string) bool {
	for _, flag := range flags {
		if flag.Name == name {
			return true
		}
	}
	return false
}

// hasValidatedRequiredArg reports whether a required positional can fail with
// MISSING_REQUIRED_ARG. Arguments after `--` are validated by the remote
// execution commands themselves, which report a separator-specific code
// (MISSING_COMMAND_SEPARATOR for instance.exec, MISSING_SEPARATOR for
// instance.mobile.adb) instead.
func hasValidatedRequiredArg(args []ArgSchema) bool {
	for _, arg := range args {
		if arg.Required && !arg.AfterDash {
			return true
		}
	}
	return false
}

func appendUniqueStrings(items []string, values ...string) []string {
	for _, value := range values {
		if !containsString(items, value) {
			items = append(items, value)
		}
	}
	return items
}
