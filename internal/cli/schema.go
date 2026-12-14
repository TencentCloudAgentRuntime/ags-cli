package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	requestio "github.com/TencentCloudAgentRuntime/ags-cli/internal/cli/request"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// clientTokenProperty is the request member that makes a mutation safely
// retryable; see requestAcceptsClientToken.
const clientTokenProperty = "ClientToken"

func init() {
	rootCatalog.root = rootCmd
	schemaCmd.RunE = Wrap("schema", schemaFn)
	rootCmd.AddCommand(schemaCmd)
	registerBuiltinSchemaDescriptor(command.Descriptor{
		Spec: command.Spec{
			ID:           "schema",
			Path:         []string{"schema"},
			Use:          "schema [command-name]",
			Short:        "Show command schema for machine consumption",
			Args:         []command.ArgSpec{{Name: "command-name"}},
			SupportsJSON: true,
		},
		Source: command.SourceBuiltin,
	})
}

// CommandSchema describes a command's interface for machine consumption.
type CommandSchema struct {
	Name            string         `json:"Name"`
	Kind            string         `json:"Kind,omitempty"`
	ResolvedFrom    string         `json:"ResolvedFrom,omitempty"`
	Summary         string         `json:"Summary"`
	Aliases         []string       `json:"Aliases,omitempty"`
	Subcommands     []string       `json:"Subcommands,omitempty"`
	Mutation        bool           `json:"Mutation"`
	CreatesResource bool           `json:"CreatesResource"`
	Idempotency     string         `json:"Idempotency"`
	SupportsDryRun  bool           `json:"SupportsDryRun"`
	Interactive     bool           `json:"Interactive"`
	RequiresAuth    bool           `json:"RequiresAuth"`
	SupportsJson    bool           `json:"SupportsJson"`
	SupportsNdjson  bool           `json:"SupportsNdjson"`
	SupportsJq      bool           `json:"SupportsJq"`
	SupportsRequest bool           `json:"SupportsRequest"`
	RequestSchema   *RequestSchema `json:"RequestSchema"`
	Args            []ArgSchema    `json:"Args,omitempty"`
	Flags           []FlagSchema   `json:"Flags,omitempty"`
	Examples        []string       `json:"Examples,omitempty"`
	Output          string         `json:"Output,omitempty"`
	Failures        []string       `json:"Failures,omitempty"`

	aggregatesCloudFailures bool
}

// RequestSchema describes the --request JSON schema.
type RequestSchema struct {
	Type                 string                    `json:"Type"`
	AdditionalProperties bool                      `json:"AdditionalProperties"`
	Required             []string                  `json:"Required,omitempty"`
	AnyOf                []RequirementSchema       `json:"AnyOf,omitempty"`
	Properties           map[string]PropertySchema `json:"Properties,omitempty"`
}

// RequirementSchema models a JSON-schema anyOf requirement entry for generated
// request schemas.
type RequirementSchema struct {
	Required []string `json:"Required,omitempty"`
}

// PropertySchema describes a property in a request schema.
type PropertySchema struct {
	Type    string   `json:"Type"`
	Minimum *int     `json:"Minimum,omitempty"`
	Values  []string `json:"Values,omitempty"`
	CliFlag *string  `json:"CliFlag"`
	Aliases []string `json:"Aliases,omitempty"`
}

// ArgSchema describes a positional argument.
type ArgSchema struct {
	Name      string `json:"Name"`
	Type      string `json:"Type"`
	Required  bool   `json:"Required"`
	Variadic  bool   `json:"Variadic,omitempty"`
	AfterDash bool   `json:"AfterDash,omitempty"`
}

// FlagSchema describes a flag.
type FlagSchema struct {
	Name             string   `json:"Name"`
	Shorthand        string   `json:"Shorthand,omitempty"`
	Type             string   `json:"Type"`
	Description      string   `json:"Description,omitempty"`
	Format           string   `json:"Format,omitempty"`
	Fields           []string `json:"Fields,omitempty"`
	Default          string   `json:"Default,omitempty"`
	Examples         []string `json:"Examples,omitempty"`
	Values           []string `json:"Values,omitempty"`
	IncompatibleWith []string `json:"IncompatibleWith,omitempty"`
	AllowsOutput     []string `json:"AllowsOutput,omitempty"`
}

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
	catalog := buildSchemaCatalog(cmd.Root())

	if len(args) == 1 {
		if schema, ok := catalog.Lookup(cmd.Root(), args[0]); ok {
			return OK(schema, func(w io.Writer) { renderSchemaText(w, schema) }), nil
		}
		return nil, fmt.Errorf("unknown command: %s", args[0])
	}

	data := map[string]any{
		"Commands": catalog.Ordered, "ExitCodes": exitCodeTable(),
		"GlobalFlags":   globalFlagSchemas(cmd.Root()),
		"FailuresScope": "Commands[].Failures lists CLI-owned codes. The CLI classifies pass-through Tencent Cloud SDK codes (such as AuthFailure.*, ClientError.*, and ResourceNotFound.*) at runtime. Run 'agr explain' for guidance by code prefix.",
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
			fmt.Fprintf(w, "  --%s%s  %s\n", f.Name, sh, f.Type)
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

// Lookup resolves a command schema by canonical command ID or visible command
// path, recording ResolvedFrom when the input was an alias.
func (c schemaCatalog) Lookup(root *cobra.Command, name string) (CommandSchema, bool) {
	if schema, ok := c.byName[name]; ok {
		return schema, true
	}
	cmd, ok := findPublicCommandByID(root, name)
	if !ok {
		return CommandSchema{}, false
	}
	schema, ok := c.byName[canonicalCommandID(cmd)]
	if ok && name != "" && name != schema.Name {
		schema.ResolvedFrom = name
	}
	return schema, ok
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

func cliFlag(name string) *string { return &name }

func getAllSchemas() []CommandSchema {
	schemas := registeredSchemaSeeds()
	schemas = append(schemas, builtinSchemaSeeds()...)
	enrichAPISchemas(schemas)
	for i := range schemas {
		schemas[i] = finalizeSchema(schemas[i])
	}
	return schemas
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
	root.InitDefaultHelpCmd()
	schemas := getAllSchemas()
	seededByName := map[string]CommandSchema{}
	for _, schema := range schemas {
		seededByName[schema.Name] = schema
	}

	catalog := schemaCatalog{byName: map[string]CommandSchema{}}
	seen := map[string]bool{}
	addCommand := func(cmd *cobra.Command) {
		commandID := canonicalCommandID(cmd)
		if commandID == "" || seen[commandID] {
			return
		}
		seen[commandID] = true

		schema, ok := seededByName[commandID]
		if !ok {
			schema = deriveCommandSchema(cmd, commandID)
		}
		schema.Name = commandID
		if cmd.Short != "" {
			schema.Summary = cmd.Short
		}
		schema.Aliases = append([]string(nil), cmd.Aliases...)
		if examples := exampleCommands(cmd.Example); len(examples) > 0 {
			schema.Examples = examples
		}
		schema.Subcommands = publicSubcommandIDs(cmd)
		if len(schema.Subcommands) > 0 {
			schema.Kind = "group"
			schema.Output = "CommandGroup"
		} else if schema.Kind == "" {
			schema.Kind = "command"
		}
		schema = finalizeSchema(schema)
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
	if schema.RequiresAuth && !schema.aggregatesCloudFailures {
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
	schema.Failures = appendUniqueStrings(schema.Failures, "INVALID_JQ_EXPRESSION")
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

var (
	registrySchemaSeedOrder  []string
	registryAPIDescriptors   = map[string]apicli.APIDescriptor{}
	registrySchemaSeedsByID  = map[string]CommandSchema{}
	builtinSchemaDescriptors []command.Descriptor
)

func registerRegistrySchemaDescriptors(descriptors []command.Descriptor) {
	defer invalidateSchemaCatalog()
	registrySchemaSeedOrder = registrySchemaSeedOrder[:0]
	registrySchemaSeedsByID = map[string]CommandSchema{}
	registryAPIDescriptors = map[string]apicli.APIDescriptor{}
	for _, desc := range descriptors {
		if desc.Spec.Hidden {
			continue
		}
		if api, ok := desc.API.(apicli.APIDescriptor); ok {
			registryAPIDescriptors[desc.Spec.ID] = api
		}
		schema := schemaFromDescriptor(desc)
		registrySchemaSeedOrder = append(registrySchemaSeedOrder, schema.Name)
		registrySchemaSeedsByID[schema.Name] = schema
	}
}

func registeredSchemaSeeds() []CommandSchema {
	out := make([]CommandSchema, 0, len(registrySchemaSeedOrder))
	for _, id := range registrySchemaSeedOrder {
		out = append(out, cloneCommandSchema(registrySchemaSeedsByID[id]))
	}
	return out
}

// registerBuiltinSchemaDescriptor registers schema metadata for a command that
// internal/cli builds by hand, so built-in commands and registry commands flow
// through the same schemaFromDescriptor derivation.
func registerBuiltinSchemaDescriptor(desc command.Descriptor) {
	defer invalidateSchemaCatalog()
	builtinSchemaDescriptors = append(builtinSchemaDescriptors, desc)
}

func builtinSchemaSeeds() []CommandSchema {
	out := make([]CommandSchema, 0, len(builtinSchemaDescriptors))
	for _, desc := range builtinSchemaDescriptors {
		out = append(out, schemaFromDescriptor(desc))
	}
	return out
}

func schemaFromDescriptor(desc command.Descriptor) CommandSchema {
	spec := desc.Spec
	mutation, createsResource, requiresAuth := schemaEffects(spec.Output.Effects)
	// Workflow and API-backed commands call the authenticated cloud control
	// plane, even if they have no declared side-effects.
	if desc.Source == command.SourceWorkflow || desc.API != nil {
		requiresAuth = true
	}
	return CommandSchema{
		Name:            spec.ID,
		Kind:            "command",
		Summary:         spec.Short,
		Aliases:         append([]string(nil), spec.Aliases...),
		Mutation:        mutation || spec.LocalMutation,
		CreatesResource: createsResource,
		Idempotency:     spec.Idempotency,
		SupportsDryRun:  false,
		Interactive:     schemaInteractive(spec),
		RequiresAuth:    requiresAuth && !spec.LocalOnly,
		SupportsJson:    spec.SupportsJSON,
		SupportsNdjson:  spec.SupportsNDJSON,
		SupportsJq:      spec.SupportsJSON || spec.SupportsNDJSON,
		SupportsRequest: false,
		RequestSchema:   descriptorRequestSchema(spec),
		Args:            commandArgsToSchema(spec.Args),
		Flags:           commandFlagsToSchema(spec.Flags),
		Examples:        append([]string(nil), spec.Examples...),
		Output:          spec.Output.DataType,
		Failures:        append([]string(nil), spec.Failures...),

		aggregatesCloudFailures: spec.AggregatesCloudFailures,
	}
}

// schemaInteractive mirrors the output contract: a command that cannot emit
// JSON or NDJSON normally needs a terminal, unless it is declared unattended.
func schemaInteractive(spec command.Spec) bool {
	return !spec.SupportsJSON && !spec.SupportsNDJSON && !spec.Unattended
}

// descriptorRequestSchema carries the --request members a descriptor declares
// on its own. Generator- and API-owned properties are filled in later by
// enrichAPISchemas.
func descriptorRequestSchema(spec command.Spec) *RequestSchema {
	if len(spec.RequestAnyOf) == 0 && len(spec.RequestPropertyEnums) == 0 {
		return nil
	}
	schema := &RequestSchema{Type: "object", AdditionalProperties: false}
	for _, required := range spec.RequestAnyOf {
		schema.AnyOf = append(schema.AnyOf, RequirementSchema{Required: append([]string(nil), required...)})
	}
	if len(spec.RequestPropertyEnums) > 0 {
		schema.Properties = map[string]PropertySchema{}
		for name, values := range spec.RequestPropertyEnums {
			schema.Properties[name] = PropertySchema{Type: "enum", Values: append([]string(nil), values...)}
		}
	}
	return schema
}

func schemaEffects(effects []string) (mutation, createsResource, requiresAuth bool) {
	if len(effects) > 0 {
		requiresAuth = true
	}
	for _, effect := range effects {
		kind, _, _ := strings.Cut(effect, ":")
		switch kind {
		case "create":
			mutation = true
			createsResource = true
		case "update":
			mutation = true
		case "delete":
			mutation = true
		}
	}
	return mutation, createsResource, requiresAuth
}

func commandArgsToSchema(args []command.ArgSpec) []ArgSchema {
	out := make([]ArgSchema, 0, len(args))
	for _, arg := range args {
		out = append(out, ArgSchema{
			Name:      commandArgSchemaName(arg.Name),
			Type:      "string",
			Required:  arg.Required,
			Variadic:  arg.Repeatable,
			AfterDash: arg.AfterDash,
		})
	}
	return out
}

func commandArgSchemaName(name string) string {
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return r == '-' || r == '_' || r == ' ' || r == '.'
	})
	if len(parts) == 0 {
		return ""
	}
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, "")
}

func commandFlagsToSchema(flags []command.FlagSpec) []FlagSchema {
	out := make([]FlagSchema, 0, len(flags))
	for _, flag := range flags {
		if flag.Hidden {
			continue
		}
		typ := flag.SchemaType
		if typ == "" {
			typ = schemaFlagType(flag.Type)
		}
		schema := FlagSchema{
			Name:             flag.Name,
			Shorthand:        flag.Shorthand,
			Type:             typ,
			Description:      flag.Usage,
			Format:           flag.Format,
			Fields:           append([]string(nil), flag.Fields...),
			Examples:         append([]string(nil), flag.Examples...),
			Values:           append([]string(nil), flag.Values...),
			IncompatibleWith: append([]string(nil), flag.IncompatibleWith...),
			AllowsOutput:     append([]string(nil), flag.AllowsOutput...),
		}
		if flag.Default != nil {
			schema.Default = fmt.Sprint(flag.Default)
		}
		out = append(out, schema)
	}
	return out
}

func schemaFlagType(flagType command.FlagType) string {
	switch flagType {
	case command.FlagInt:
		return "integer"
	case command.FlagStringArray:
		return "string_array"
	default:
		return string(flagType)
	}
}

func cloneCommandSchema(in CommandSchema) CommandSchema {
	out := in
	out.Aliases = append([]string(nil), in.Aliases...)
	out.Subcommands = append([]string(nil), in.Subcommands...)
	out.Args = cloneArgSchemas(in.Args)
	out.Flags = append([]FlagSchema(nil), in.Flags...)
	for i := range out.Flags {
		out.Flags[i].Fields = append([]string(nil), in.Flags[i].Fields...)
		out.Flags[i].Examples = append([]string(nil), in.Flags[i].Examples...)
		out.Flags[i].Values = append([]string(nil), in.Flags[i].Values...)
		out.Flags[i].IncompatibleWith = append([]string(nil), in.Flags[i].IncompatibleWith...)
		out.Flags[i].AllowsOutput = append([]string(nil), in.Flags[i].AllowsOutput...)
	}
	out.Examples = append([]string(nil), in.Examples...)
	out.Failures = append([]string(nil), in.Failures...)
	out.RequestSchema = cloneRequestSchema(in.RequestSchema)
	return out
}

func cloneArgSchemas(in []ArgSchema) []ArgSchema {
	out := make([]ArgSchema, len(in))
	copy(out, in)
	return out
}

func cloneRequestSchema(in *RequestSchema) *RequestSchema {
	if in == nil {
		return nil
	}
	out := *in
	out.Required = append([]string(nil), in.Required...)
	if in.AnyOf != nil {
		out.AnyOf = make([]RequirementSchema, len(in.AnyOf))
		for i, req := range in.AnyOf {
			out.AnyOf[i] = RequirementSchema{Required: append([]string(nil), req.Required...)}
		}
	}
	if in.Properties != nil {
		out.Properties = map[string]PropertySchema{}
		for key, prop := range in.Properties {
			copied := prop
			copied.Values = append([]string(nil), prop.Values...)
			copied.Aliases = append([]string(nil), prop.Aliases...)
			out.Properties[key] = copied
		}
	}
	return &out
}

// enrichAPISchemas overlays the API-derived half of every seeded schema: the
// flags mapping.yaml generates plus the --request contract of the active API
// descriptor. Descriptor declarations stay authoritative for summaries,
// failures, enums, anyOf and idempotency, while the generator owns flag
// names, documentation and required members, so `agr schema` cannot drift
// from mapping.yaml + api.json.
func enrichAPISchemas(schemas []CommandSchema) {
	cat, err := apimeta.Get()
	if err != nil {
		return
	}
	flags := apimeta.BuildFlags(cat.Spec, cat.Mapping)
	flagsByCommand := map[string][]apimeta.FieldFlag{}
	for _, f := range flags.Flags {
		flagsByCommand[f.Command] = append(flagsByCommand[f.Command], f)
	}
	requiredByCommand := map[string][]string{}
	for _, action := range cat.Mapping.MappedActionNames() {
		a := cat.Mapping.Actions[action]
		obj := cat.Spec.Object(a.Request)
		if obj == nil {
			continue
		}
		var req []string
		for _, m := range obj.Members {
			if m.Disabled {
				continue
			}
			if m.Required {
				req = append(req, m.Name)
			}
		}
		requiredByCommand[a.Command] = req
	}
	for i := range schemas {
		schema := &schemas[i]

		// Mapped commands get the generator's flag surface and request
		// members so a newly generated field shows up without an edit here.
		generated, ok := flagsByCommand[schema.Name]
		if ok {
			existing := map[string]int{}
			for j, fl := range schema.Flags {
				existing[fl.Name] = j
			}
			for _, gf := range generated {
				// Excluded fields per NextPlan §8: still accepted via
				// --request, but not registered as a cobra flag and not
				// surfaced in `agr schema`.
				if gf.Excluded || gf.Positional {
					continue
				}
				idx, found := existing[gf.Flag]
				fl := FlagSchema{
					Name:        gf.Flag,
					Shorthand:   gf.Shorthand,
					Type:        gf.Type,
					Description: gf.Description,
					Format:      gf.Format,
					Fields:      append([]string(nil), gf.Fields...),
					Examples:    append([]string(nil), gf.Examples...),
					Values:      append([]string(nil), gf.Values...),
				}
				if found {
					prev := schema.Flags[idx]
					if fl.Description == "" {
						fl.Description = prev.Description
					}
					if fl.Shorthand == "" {
						fl.Shorthand = prev.Shorthand
					}
					fl.Default = prev.Default
					if len(fl.Examples) == 0 {
						fl.Examples = prev.Examples
					}
					if len(fl.Values) == 0 {
						fl.Values = prev.Values
					}
					fl.IncompatibleWith = prev.IncompatibleWith
					fl.AllowsOutput = prev.AllowsOutput
					if fl.Format == "" {
						fl.Format = prev.Format
					}
					schema.Flags[idx] = fl
					continue
				}
				schema.Flags = append(schema.Flags, fl)
			}
		}
		// Mark every mapped command with a non-empty request object as
		// `SupportsRequest=true` and synthesise a RequestSchema from
		// the apimeta. Declared properties still win when present.
		for _, action := range cat.Mapping.MappedActionNames() {
			a := cat.Mapping.Actions[action]
			if a.Command != schema.Name {
				continue
			}
			obj := cat.Spec.Object(a.Request)
			if obj == nil {
				continue
			}
			hasField := false
			for _, m := range obj.Members {
				if !m.Disabled {
					hasField = true
					break
				}
			}
			if !hasField {
				continue
			}
			schema.SupportsRequest = true
			if schema.RequestSchema == nil {
				schema.RequestSchema = &RequestSchema{Type: "object", AdditionalProperties: false}
			}
			if schema.RequestSchema.Properties == nil {
				schema.RequestSchema.Properties = map[string]PropertySchema{}
			}
			for _, m := range obj.Members {
				if m.Disabled {
					continue
				}
				prop, exists := schema.RequestSchema.Properties[m.Name]
				if !exists {
					prop = PropertySchema{Type: requestPropertyType(m.Type)}
				}
				if prop.Type == "" {
					prop.Type = requestPropertyType(m.Type)
				}
				flagName := propertyCLIFlag(m.Name, a.Fields[m.Name])
				if flagName != "" {
					prop.CliFlag = cliFlag(flagName)
				}
				if fm, ok := a.Fields[m.Name]; ok {
					prop.Aliases = append([]string(nil), fm.Aliases...)
					if fm.Flag != "" && fm.Flag != flagName && !containsString(prop.Aliases, fm.Flag) {
						prop.Aliases = append(prop.Aliases, fm.Flag)
					}
				}
				schema.RequestSchema.Properties[m.Name] = prop
			}
		}
		if req, ok := requiredByCommand[schema.Name]; ok && schema.RequestSchema != nil {
			schema.RequestSchema.Required = req
		}
		if schema.SupportsRequest {
			ensureSchemaFlag(schema, FlagSchema{Name: "request", Type: "string"})
			if supports, ok := requestio.SupportsGeneratedSkeleton(schema.Name); !ok || supports {
				ensureSchemaFlag(schema, FlagSchema{Name: "generate-skeleton", Type: "bool"})
			}
		}

		// API-backed wrappers are refreshed from their own descriptor last, so
		// wrapper flags, channel exclusions and the request contract all match
		// the API this binary was generated against.
		if api, isAPICommand := registryAPIDescriptors[schema.Name]; isAPICommand {
			if object := cat.Spec.Object(api.API.RequestType); object != nil {
				// Channel exclusions cannot be resurrected by wrapper or editor flags.
				if seed, ok := registrySchemaSeedsByID[schema.Name]; ok {
					flags := make([]FlagSchema, 0, len(seed.Flags))
					for _, current := range seed.Flags {
						for _, editorial := range schema.Flags {
							if editorial.Name == current.Name {
								typ := current.Type
								if editorial.Type == "enum" && typ == "string" {
									typ = "enum"
								}
								editorial.Type = typ
								editorial.Shorthand = current.Shorthand
								editorial.Default = current.Default
								current = editorial
								break
							}
						}
						flags = append(flags, current)
					}
					schema.Flags = flags
					if !api.DisableRequestFlag {
						if supports, ok := requestio.SupportsGeneratedSkeleton(schema.Name); !ok || supports {
							ensureSchemaFlag(schema, FlagSchema{Name: "generate-skeleton", Type: "bool"})
						}
					}
				}
				schema.SupportsRequest = !api.DisableRequestFlag
				fields := map[string]apicli.FieldSpec{}
				for _, field := range api.Fields {
					fields[field.Name] = field
				}
				if schema.RequestSchema == nil {
					schema.RequestSchema = &RequestSchema{Type: "object"}
				}
				properties := map[string]PropertySchema{}
				required := []string{}
				for _, member := range object.Members {
					field, hasField := fields[member.Name]
					if member.Disabled || (api.DisableRequestFlag && !hasField) {
						continue
					}
					// JSON is carried by string Cobra flags, including inherited wrapper inputs.
					if field.Parser == "common.default_json" {
						for _, input := range field.Inputs {
							for j := range schema.Flags {
								if !input.Positional && schema.Flags[j].Name == input.Flag {
									schema.Flags[j].Type = "json"
								}
							}
						}
					}
					property := schema.RequestSchema.Properties[member.Name]
					kind := requestPropertyType(member.Type)
					if property.Type != "enum" || kind != "string" {
						property.Type = kind
					}
					property.CliFlag = nil
					property.Aliases = nil
					for _, input := range field.Inputs {
						if !input.Positional && input.Flag != "" {
							property.CliFlag = cliFlag(input.Flag)
							property.Aliases = append([]string(nil), input.Aliases...)
							break
						}
					}
					properties[member.Name] = property
					isRequired := member.Required
					if api.DisableRequestFlag {
						isRequired = field.Required
					}
					if isRequired {
						required = append(required, member.Name)
					}
				}
				schema.RequestSchema.Properties = properties
				schema.RequestSchema.Required = required
			}
		}

		// Derive default client-token idempotency only for commands that did not
		// declare one, after the final request properties are settled, so even
		// unmapped API-backed wrappers inherit it. An explicit declaration wins.
		if schema.Idempotency == "" && requestAcceptsClientToken(schema.RequestSchema) {
			schema.Idempotency = "client_token"
		}
	}
}

// requestAcceptsClientToken keeps the reported idempotency derived from the
// request contract. Retry hints in withIdempotencyHint depend on it, so a new
// ClientToken command must not stay at "none" until someone edits a list.
func requestAcceptsClientToken(request *RequestSchema) bool {
	if request == nil {
		return false
	}
	_, ok := request.Properties[clientTokenProperty]
	return ok
}

func requestPropertyType(apiType string) string {
	switch apiType {
	case "list":
		return "array"
	case "int":
		return "integer"
	default:
		return apiType
	}
}

func ensureSchemaFlag(schema *CommandSchema, flag FlagSchema) {
	for i := range schema.Flags {
		if schema.Flags[i].Name == flag.Name {
			existing := schema.Flags[i]
			if existing.Type == "" {
				existing.Type = flag.Type
			}
			if existing.Description == "" {
				existing.Description = flag.Description
			}
			if existing.Shorthand == "" {
				existing.Shorthand = flag.Shorthand
			}
			if existing.Format == "" {
				existing.Format = flag.Format
			}
			if existing.Default == "" {
				existing.Default = flag.Default
			}
			if len(existing.Examples) == 0 {
				existing.Examples = flag.Examples
			}
			if len(existing.Values) == 0 {
				existing.Values = flag.Values
			}
			if len(existing.IncompatibleWith) == 0 {
				existing.IncompatibleWith = flag.IncompatibleWith
			}
			if len(existing.AllowsOutput) == 0 {
				existing.AllowsOutput = flag.AllowsOutput
			}
			schema.Flags[i] = existing
			return
		}
	}
	schema.Flags = append(schema.Flags, flag)
}

func propertyCLIFlag(memberName string, fm *apimeta.FieldMapping) string {
	if fm != nil {
		if fm.Positional || fm.Excluded {
			return ""
		}
		if fm.Flag != "" {
			return fm.Flag
		}
	}
	return apimeta.KebabCase(memberName)
}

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
	if api, ok := registryAPIDescriptors[schema.Name]; ok {
		for _, field := range api.Fields {
			for _, input := range field.Inputs {
				if input.Positional && hasArgName(schema.Args, commandArgSchemaName(input.Name)) {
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
