package apimeta

// Binding holds the resolved public inputs and help for one mapped command.
type Binding struct {
	ID, Action, Use, Short, Long string
	Examples, Aliases            []string
	PreserveFlagOrder            bool
	Args                         []ArgSpec
	Output                       string
	Effects                      []string
	Fields                       []FieldSpec
	Excluded                     []string
}

// GroupSpec describes an intermediate command group in the command tree.
type GroupSpec struct {
	Path     []string
	Use      string
	Short    string
	Long     string
	Aliases  []string
	Examples []string
}

// ArgSpec describes one positional argument accepted by a command.
type ArgSpec struct {
	Name        string
	Description string
	Required    bool
	Repeatable  bool
	// AfterDash marks a positional forwarded after "--". Cobra's positional
	// validator only sees pre-dash slots; the command handler validates the
	// forwarded tail itself and reports a separator-specific failure code.
	AfterDash bool
}

// FlagType identifies the supported flag value kinds for generated wiring.
type FlagType string

// FieldSpec describes how one API request field is produced from CLI inputs.
type FieldSpec struct {
	AllowEmpty  bool
	Name        string
	Description string
	Required    bool
	// RequiredHint overrides the generic missing-input guidance when provided.
	RequiredHint string
	// Parser is the stable parser ID registered in parsers.FieldParsers. Empty
	// values are resolved from input types by RequestBuilder.
	Parser string
	Inputs []InputSpec
}

// InputSpec describes one flag or positional argument feeding an API field.
type InputSpec struct {
	Name        string
	Flag        string
	Shorthand   string
	Aliases     []string
	Usage       string
	SchemaUsage string
	SchemaType  string
	Format      string
	Fields      []string
	Examples    []string
	Values      []string
	Type        FlagType
	Default     any
	Positional  bool
	// SendDefault asks the request builder to send the Cobra default even when
	// the user did not explicitly set the flag. This preserves API-visible
	// defaults that are part of the generated descriptor.
	SendDefault bool
}
