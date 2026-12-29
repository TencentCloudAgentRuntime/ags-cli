// Package command defines the registry-facing command model used by both
// generated API commands and hand-written workflow commands.
package command

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
)

// Def describes one command. Cobra and schema use the same public Spec.
// Only execution calls Build. API is the original binding for API-backed commands.
type Def struct {
	Spec   Spec
	Groups []GroupSpec
	API    *APIBinding
	Source string
	Build  func(Deps) (Runtime, error)
}

// Spec describes the public Cobra surface for one leaf command.
type Spec struct {
	// ID is the stable dot-separated command identifier used in JSON envelopes,
	// schema lookup, tests, and generated API metadata.
	ID string
	// Path is the Cobra command path below the root command. It is also used to
	// detect duplicate command locations while building the tree.
	Path     []string
	Use      string
	Short    string
	Long     string
	Examples []string
	Aliases  []string
	Hidden   bool
	// PreserveFlagOrder renders local flags in their declared task order instead
	// of pflag's default alphabetical order.
	PreserveFlagOrder bool
	// Args and Flags describe the normalized command inputs before they are
	// materialized as Cobra validators and pflag definitions.
	Args           []ArgSpec
	Flags          []FlagSpec
	Output         OutputSpec
	SupportsJSON   bool
	SupportsNDJSON bool
	// Failures lists command-specific failure codes in schema order. Codes
	// derived from the surface (INVALID_USAGE, MISSING_REQUIRED_ARG, auth and
	// request codes) are appended automatically, so they are listed here only
	// when their position must precede a command-specific code.
	Failures []string
	// Idempotency overrides the derived retry semantics. Empty means derive:
	// "client_token" when the request accepts ClientToken, otherwise "none".
	Idempotency string
	// LocalMutation marks a command that changes local state, such as the CLI
	// configuration file, without cloud credentials. Cloud-backed mutations
	// declare Output.Effects instead, which also requires authentication.
	LocalMutation bool
	// LocalOnly marks a workflow that needs no cloud credentials.
	LocalOnly bool
	// SkipConfigPreflight lets local, diagnostic and config-management commands
	// bypass startup config validation. LocalOnly is independent: mcp.serve
	// and instance.mobile.* still validate config and output flags.
	SkipConfigPreflight bool
	// AggregatesCloudFailures marks workflows that report per-resource cloud
	// errors in a summary instead of returning them as the envelope failure.
	AggregatesCloudFailures bool
	// Unattended marks a command that runs without a terminal even though it
	// cannot emit JSON or NDJSON, such as `completion` writing a shell script.
	Unattended bool
	// RequestAnyOf lists alternative required-property sets for the --request
	// schema, mirroring JSON Schema anyOf requirements.
	RequestAnyOf [][]string
	// RequestPropertyEnums declares enum values for --request properties.
	RequestPropertyEnums map[string][]string
}

// These value types are shared with the static API bindings.
type GroupSpec = apimeta.GroupSpec
type ArgSpec = apimeta.ArgSpec
type FlagType = apimeta.FlagType

const (
	// FlagString represents a single string flag.
	FlagString FlagType = "string"
	// FlagBool represents a boolean flag.
	FlagBool FlagType = "bool"
	// FlagInt represents an integer flag.
	FlagInt FlagType = "int"
	// FlagStringArray represents a repeatable string-array flag.
	FlagStringArray FlagType = "stringArray"
)

// Source constants identify the module family for diagnostics and schema output.
const (
	SourceAPICli   = "apicli"
	SourceWorkflow = "workflow"
	SourceMixedAPI = "mixed-api"
	// SourceBuiltin identifies metadata-only descriptors for commands the CLI
	// package builds itself rather than loading from the registry.
	SourceBuiltin = "builtin"
)

// FlagSpec describes one CLI flag attached to a command.
type FlagSpec struct {
	Name      string
	Shorthand string
	Aliases   []string
	Usage     string
	Type      FlagType
	Default   any
	Required  bool
	// EmptyArrayError supplies the parser's usage error when a typed input
	// schema rejects an empty array before the command handler can run.
	EmptyArrayError func(flag string) error `json:"-"`
	// Hidden hides the flag from the Flags section of --help.
	Hidden bool
	// HideAliases also hides every alias from the Flags section, so a command
	// whose alias is only a compatibility spelling documents one block.
	HideAliases bool
	// RejectAliasConflicts fails the invocation when more than one spelling of
	// the flag is set, instead of silently keeping the first one.
	RejectAliasConflicts bool
	// Workflow marks hand-written workflow flags so cmdtree can produce a
	// clearer error when they collide with generated API flags.
	Workflow bool
	// Generated marks flags derived from API metadata rather than handwritten
	// command code. It is used for conflict diagnostics and schema reporting.
	Generated   bool
	Deprecated  string
	Annotations map[string][]string
	// Format describes the expected shape for complex flag values.
	Format string
	// Fields documents the members of a structured flag value.
	Fields []string
	// Examples lists concrete invocations for complex flag values.
	Examples []string
	// Values lists supported values for enum-like flags.
	Values []string
	// SchemaType overrides the value kind published in `agr schema`, for flags
	// whose Cobra value is a string but whose contract is an enum.
	SchemaType string
	// IncompatibleWith lists flags or output modes this flag cannot be combined
	// with, spelled as "name" or "output=value".
	IncompatibleWith []string
	// AllowsOutput lists the -o values this flag requires when it is set.
	AllowsOutput []string
}

// OutputSpec describes the canonical data shape and effects a command returns.
type OutputSpec struct {
	DataType    string
	Description string
	// Effects lists unconditional effects as "<kind>:<resource>", e.g.
	// "read:tool" or "create:instance". It drives Mutation, CreatesResource
	// and RequiresAuth in the command schema.
	Effects []string
	// ConditionalEffects uses the same grammar for argument-dependent effects.
	// This metadata contributes to Mutation, ConditionalCreatesResource and
	// RequiresAuth, never CreatesResource. It does not record runtime effects.
	ConditionalEffects []string
}

// FlagValue is the runtime value captured from one parsed Cobra flag.
type FlagValue struct {
	Name    string
	Type    FlagType
	Changed bool
	String  string
	Strings []string
	Bool    bool
	Int     int
	Raw     any
}

// Request is the normalized command invocation passed to command handlers.
type Request struct {
	InputSource request.InputSource

	CommandID    string
	Path         []string
	Args         []string
	ArgValues    map[string]string
	Flags        map[string]FlagValue
	ChangedFlags map[string]bool
	// RawRequest preserves the original --request payload after Cobra parsing.
	// Generated API request builders use it to choose raw JSON mode.
	RawRequest []byte
	// RawArgs and DashPos expose Cobra's post-flag argument view for commands
	// such as exec/adb that forward arguments after "--".
	RawArgs []string
	DashPos int
	Stdin   io.Reader
}

// Result is the normalized command outcome consumed by renderers.
type Result struct {
	Data     any
	Text     func(io.Writer)
	TextErr  func(io.Writer) error // Preferred over Text so render failures reach the caller.
	Warnings []string
	Effects  []output.Effect
	Failure  *output.Failure
	ExitCode int
	// ConfirmedEffectError marks a failure normalized by invocation after
	// an accepted mutation. Its recovery guidance supersedes generic fixes.
	ConfirmedEffectError bool `json:"-"`
	// Cause carries a local failure to diagnostics even when output was streamed.
	// Remote program exit codes alone do not have a cause.
	Cause error `json:"-"`
	// StreamDone means the handler already streamed output and only the exit
	// code should be propagated by the wrapper.
	StreamDone bool
	// MetaExtra is merged into the JSON envelope's Meta object for
	// command-specific metadata such as API action or request mode.
	MetaExtra map[string]any
}

// Handler executes a normalized command request.
type Handler interface {
	Run(context.Context, Request) (*Result, error)
}

// HandlerFunc adapts a function to the Handler interface.
type HandlerFunc func(context.Context, Request) (*Result, error)

// Run calls f with ctx and req.
func (f HandlerFunc) Run(ctx context.Context, req Request) (*Result, error) {
	return f(ctx, req)
}

// Renderer writes a command result to the configured output streams.
type Renderer interface {
	Render(context.Context, *Result) error
}

// RendererFunc adapts a function to the Renderer interface.
type RendererFunc func(context.Context, *Result) error

// Render calls f with ctx and result.
func (f RendererFunc) Render(ctx context.Context, result *Result) error {
	return f(ctx, result)
}

// Runtime bundles the executable handler and optional custom renderer.
type Runtime struct {
	Handler  Handler
	Renderer Renderer
}

// Spinner returns a spinner from the runtime factory, or a no-op spinner.
func (d Deps) Spinner() *progress.Spinner {
	if d.NewSpinner != nil {
		if spinner := d.NewSpinner(); spinner != nil {
			return spinner
		}
	}
	return progress.Nop()
}

// WithDefaults fills missing services without implicitly opening process stdin.
// Only the CLI adapter supplies system streams.
func (d Deps) WithDefaults() Deps {
	if d.IO == nil || d.IO.Out == nil || d.IO.ErrOut == nil {
		d.IO = d.IO.Isolated()
	}
	if d.Stdin == nil {
		d.Stdin = d.IO.In
	}
	if d.Config == nil {
		d.Config = config.Snapshot()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return d
}

// Input resolves explicit input without reading the process terminal.
func (r Request) Input(d Deps) io.Reader {
	if r.Stdin != nil {
		return r.Stdin
	}
	if d.Stdin != nil {
		return d.Stdin
	}
	if d.IO != nil {
		return d.IO.In
	}
	return nil
}

// NeedsDeleteConfirmation preserves the non-interactive behavior of instance,
// tool and snapshot deletion for pipes. Missing stdin still requires consent.
func (d Deps) NeedsDeleteConfirmation() bool {
	return !d.Globals.NonInteractive && (d.IO == nil || d.IO.In == nil || d.IO.IsStdinTTY())
}

// ReadConfirmation accepts only y or Y. Missing or unreadable input declines.
func (r Request) ReadConfirmation(d Deps) bool {
	in := r.Input(d)
	if in == nil {
		return false
	}
	var answer string
	_, err := fmt.Fscanln(in, &answer)
	return err == nil && (answer == "y" || answer == "Y")
}

// HasRequest reports whether the caller supplied a non-empty raw request.
func (r Request) HasRequest() bool {
	flag := r.Flags["request"]
	return flag.Changed && strings.TrimSpace(flag.String) != ""
}
