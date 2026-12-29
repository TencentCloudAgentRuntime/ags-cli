// Package cmdtree projects command.Registry metadata into Cobra commands and
// wires normalized command requests to module runtimes.
package cmdtree

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// NDJSONAnnotation marks Cobra commands whose Spec opts into -o ndjson.
const NDJSONAnnotation = "agr.command.ndjson"

func init() {
	cobra.AddTemplateFunc("formatFlagUsages", FormatFlagUsages)
}

// Options controls how a command registry is projected into Cobra commands.
type Options struct {
	RootUse   string
	RootShort string
	// AllowMissingGroupMetadata lets transitional callers synthesize group
	// commands when a module path references an undeclared parent.
	AllowMissingGroupMetadata bool
}

// Build creates a root Cobra command and attaches every registered command.
// Callers that already own a root command should use AddTo instead.
func Build(registry *command.Registry, deps command.Deps, opts Options) (*cobra.Command, error) {
	root := &cobra.Command{
		Use:           defaultString(opts.RootUse, "agr"),
		Short:         opts.RootShort,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	if err := AddTo(root, registry, deps, opts); err != nil {
		return nil, err
	}
	ApplyUsageTemplate(root)
	return root, nil
}

// AddTo attaches every registered group and module below an existing root
// command. Groups are attached before modules, and sibling names/aliases are
// tracked to catch collisions before Cobra's help output becomes ambiguous.
func AddTo(root *cobra.Command, registry *command.Registry, deps command.Deps, opts Options) error {
	if root == nil {
		return fmt.Errorf("cmdtree root is nil")
	}
	if registry == nil {
		return fmt.Errorf("cmdtree registry is nil")
	}
	nodes := map[string]*cobra.Command{"": root}
	siblings := map[string]map[string]string{}

	for _, group := range registry.Groups() {
		if err := addGroup(root, nodes, siblings, group, opts); err != nil {
			return err
		}
	}
	for module := range registry.All() {
		if err := addModule(root, nodes, siblings, module, deps, opts); err != nil {
			return err
		}
	}
	return nil
}

func groupCommand(group command.GroupSpec) *cobra.Command {
	return &cobra.Command{
		Use:     defaultString(group.Use, group.Path[len(group.Path)-1]),
		Short:   group.Short,
		Long:    group.Long,
		Example: formatExampleBlocks(group.Examples),
		Aliases: group.Aliases,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
}

// AddSkeletons attaches only the metadata Cobra needs for routing, suggestions
// and parent help. Build exercises the full collision checks in tree tests.
func AddSkeletons(root *cobra.Command, registry *command.Registry) error {
	if registry == nil {
		return fmt.Errorf("cmdtree registry is nil")
	}
	groups := map[string]*cobra.Command{"": root}
	for _, group := range registry.Groups() {
		parent := groups[key(group.Path[:len(group.Path)-1])]
		if parent == nil {
			return fmt.Errorf("missing parent group for %q", group.Path)
		}
		cmd := groupCommand(group)
		parent.AddCommand(cmd)
		groups[key(group.Path)] = cmd
	}
	for def := range registry.All() {
		path := def.Spec.Path
		parent := groups[key(path[:len(path)-1])]
		if parent == nil {
			return fmt.Errorf("missing parent group for %q", path)
		}
		parent.AddCommand(skeleton(def.Spec))
	}
	return nil
}

func skeleton(spec command.Spec) *cobra.Command {
	return &cobra.Command{
		Use:   defaultString(spec.Use, spec.Path[len(spec.Path)-1]),
		Short: spec.Short, Aliases: spec.Aliases, Hidden: spec.Hidden,
		// Cobra hides non-runnable leaves from help and suggestions. This shared
		// guard is replaced before parsing, without allocating a handler per leaf.
		Run: unmaterialized,
	}
}

func unmaterialized(cmd *cobra.Command, _ []string) {
	panic("unmaterialized command: " + cmd.CommandPath())
}

func addGroup(root *cobra.Command, nodes map[string]*cobra.Command, siblings map[string]map[string]string, group command.GroupSpec, opts Options) error {
	parent, err := ensureParent(root, nodes, siblings, group.Path[:len(group.Path)-1], nil, opts)
	if err != nil {
		return err
	}
	key := key(group.Path)
	if _, exists := nodes[key]; exists {
		return nil
	}
	cmd := groupCommand(group)
	if err := attachChild(parent, cmd, siblings, group.Path); err != nil {
		return err
	}
	nodes[key] = cmd
	return nil
}

func addModule(root *cobra.Command, nodes map[string]*cobra.Command, siblings map[string]map[string]string, module command.Def, deps command.Deps, opts Options) error {
	spec := module.Spec
	parentPath := spec.Path[:len(spec.Path)-1]
	parent, err := ensureParent(root, nodes, siblings, parentPath, module.Groups, opts)
	if err != nil {
		return err
	}
	cmd, err := buildLeaf(module, deps)
	if err != nil {
		return err
	}
	if err := attachChild(parent, cmd, siblings, spec.Path); err != nil {
		return err
	}
	nodes[key(spec.Path)] = cmd
	return nil
}

func ensureParent(root *cobra.Command, nodes map[string]*cobra.Command, siblings map[string]map[string]string, path []string, moduleGroups []command.GroupSpec, opts Options) (*cobra.Command, error) {
	if len(path) == 0 {
		return root, nil
	}
	current := root
	for i := range path {
		prefix := append([]string(nil), path[:i+1]...)
		prefixKey := key(prefix)
		if existing, ok := nodes[prefixKey]; ok {
			current = existing
			continue
		}
		group, ok := findGroup(moduleGroups, prefix)
		if !ok {
			if !opts.AllowMissingGroupMetadata {
				return nil, fmt.Errorf("missing group metadata for %q", prefixKey)
			}
			group = command.GroupSpec{
				Path:  prefix,
				Use:   prefix[len(prefix)-1],
				Short: fmt.Sprintf("%s commands", prefixKey),
			}
		}
		cmd := groupCommand(group)
		if err := attachChild(current, cmd, siblings, prefix); err != nil {
			return nil, err
		}
		nodes[prefixKey] = cmd
		current = cmd
	}
	return current, nil
}

func attachChild(parent *cobra.Command, child *cobra.Command, siblings map[string]map[string]string, childPath []string) error {
	parentKey := ""
	if parent.CommandPath() != "" {
		parentKey = parent.CommandPath()
	}
	if siblings[parentKey] == nil {
		siblings[parentKey] = map[string]string{}
	}
	names := append([]string{child.Name()}, child.Aliases...)
	for _, name := range names {
		if name == "" {
			continue
		}
		if owner, exists := siblings[parentKey][name]; exists {
			return fmt.Errorf("duplicate command alias/name %q under %q: %s and %s", name, parent.CommandPath(), owner, key(childPath))
		}
	}
	for _, name := range names {
		if name != "" {
			siblings[parentKey][name] = key(childPath)
		}
	}
	parent.AddCommand(child)
	return nil
}

func validateDef(desc command.Def) error {
	if err := validateSpec(desc.Spec); err != nil {
		return err
	}
	if desc.Source == command.SourceAPICli {
		// The generated request builder binds one value per positional field.
		for _, arg := range desc.Spec.Args {
			if arg.Repeatable {
				return fmt.Errorf("%s: generated API argument %q cannot be repeatable", desc.Spec.ID, arg.Name)
			}
		}
	}
	for _, flag := range desc.Spec.Flags {
		if flag.Required && flag.Hidden {
			return fmt.Errorf("%s: required flag --%s cannot be hidden", desc.Spec.ID, flag.Name)
		}
		if flag.Required && desc.API != nil && !desc.API.DisableRequestFlag {
			return fmt.Errorf("%s: required flag --%s conflicts with --request mode", desc.Spec.ID, flag.Name)
		}
	}
	out := desc.Spec.Output
	if len(out.Effects) > 0 && !command.ValidateEffects(out.Effects) {
		return fmt.Errorf("%s: invalid effects %q", desc.Spec.ID, out.Effects)
	}
	if len(out.ConditionalEffects) > 0 && !command.ValidateEffects(out.ConditionalEffects) {
		return fmt.Errorf("%s: invalid conditional effects %q", desc.Spec.ID, out.ConditionalEffects)
	}
	if err := validateGeneratedAPIMetadata(desc); err != nil {
		return err
	}
	if err := validateMixedOutput(desc); err != nil {
		return err
	}
	if err := validateFlagConflicts(desc.Spec); err != nil {
		return err
	}
	return nil
}

// BuildCommand projects a definition into a standalone Cobra leaf.
func BuildCommand(module command.Def, deps command.Deps) (*cobra.Command, error) {
	cmd, err := buildLeaf(module, deps)
	if err != nil {
		return nil, err
	}
	ApplyUsageTemplate(cmd)
	return cmd, nil
}

func buildLeaf(module command.Def, base command.Deps) (*cobra.Command, error) {
	spec := module.Spec
	if len(spec.Path) == 0 {
		return nil, validateSpec(spec)
	}
	cmd := skeleton(spec)
	if err := ConfigureLeaf(cmd, module); err != nil {
		return nil, err
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		deps := base
		if deps.IO == nil {
			deps.IO = &iostreams.IOStreams{Out: cmd.OutOrStdout(), ErrOut: cmd.ErrOrStderr()}
		}
		deps = deps.WithDefaults()
		result, err := invocation.ExecuteAndRender(cmd.Context(), module, invocation.FromDeps(deps), func() (command.Request, error) {
			return BuildRequest(cmd, spec, args)
		}, command.RendererFunc(func(_ context.Context, result *command.Result) error {
			return defaultRender(deps, result)
		}))
		if err != nil || result == nil {
			return err
		}
		if result.StreamDone {
			return exitError(result.ExitCode, result.Cause)
		}
		if result.Failure != nil {
			code := cmp.Or(result.ExitCode, output.ExitCodeForKind(result.Failure.Kind), output.ExitGenericError)
			return &output.CLIError{Failure: result.Failure, ExitCode: code, Cause: result.Cause}
		}
		return exitError(result.ExitCode, result.Cause)
	}
	return cmd, nil
}

// ConfigureLeaf installs the local flags and validation on a selected node.
// The caller supplies its execution handler.
func ConfigureLeaf(cmd *cobra.Command, module command.Def) error {
	if err := validateDef(module); err != nil {
		return err
	}
	spec := module.Spec
	cmd.Run = nil
	cmd.Long, cmd.Example = HelpText(spec)
	cmd.Args = argsValidator(spec)
	cmd.Annotations = map[string]string{"agr.command.id": spec.ID, "agr.command.source": module.Source}
	if spec.SupportsNDJSON {
		cmd.Annotations[NDJSONAnnotation] = "true"
	}
	return RegisterLeafFlags(cmd, spec)
}

// RegisterLeafFlags initializes a fresh flag set from read-only metadata.
func RegisterLeafFlags(cmd *cobra.Command, spec command.Spec) error {
	if spec.PreserveFlagOrder {
		cmd.Flags().SortFlags = false
	}
	return registerFlags(cmd.Flags(), spec.Flags)
}

// HelpText renders the same examples for schema and Cobra help.
func HelpText(spec command.Spec) (string, string) {
	long, examples := commandHelpText(spec)
	return long, formatExampleBlocks(examples)
}

func commandHelpText(spec command.Spec) (string, []string) {
	long, extracted := splitLongExamples(spec.Long)
	examples := append([]string(nil), spec.Examples...)
	examples = append(examples, extracted...)
	if len(examples) == 0 {
		examples = []string{defaultExample(spec)}
	}
	return long, examples
}

func splitLongExamples(long string) (string, []string) {
	const marker = "\n\nExamples:\n"
	idx := strings.Index(long, marker)
	if idx < 0 {
		return long, nil
	}
	prefix := strings.TrimRight(long[:idx], "\n")
	block := strings.TrimSpace(long[idx+len(marker):])
	if block == "" {
		return prefix, nil
	}
	var examples []string
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		examples = append(examples, line)
	}
	return prefix, examples
}

func formatExampleBlocks(examples []string) string {
	var blocks []string
	for i, example := range examples {
		example = strings.TrimSpace(example)
		if example == "" {
			continue
		}
		if strings.HasPrefix(example, "Example - ") {
			blocks = append(blocks, example)
			continue
		}
		blocks = append(blocks, fmt.Sprintf("Example - %s:\n%s", exampleTitle(i), indentExample(example)))
	}
	return strings.Join(blocks, "\n\n")
}

func exampleTitle(index int) string {
	switch index {
	case 0:
		return "Basic usage"
	case 1:
		return "Common option"
	case 2:
		return "JSON output"
	default:
		return "Advanced usage"
	}
}

func indentExample(example string) string {
	var lines []string
	for _, line := range strings.Split(example, "\n") {
		if strings.TrimSpace(line) == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, "  "+strings.TrimRight(line, " "))
	}
	return strings.Join(lines, "\n")
}

func defaultExample(spec command.Spec) string {
	parts := append([]string{"agr"}, spec.Path...)
	for _, arg := range spec.Args {
		// Forwarded arguments after "--" have no fixed placeholder.
		if arg.AfterDash {
			continue
		}
		if arg.Required {
			parts = append(parts, placeholderForArg(arg.Name))
		}
	}
	for _, flag := range spec.Flags {
		if flag.Hidden || !flag.Required {
			continue
		}
		parts = append(parts, "--"+flag.Name, placeholderForFlag(flag))
	}
	return strings.Join(parts, " ")
}

func placeholderForArg(name string) string {
	switch strings.ToLower(strings.ReplaceAll(name, "-", "")) {
	case "instanceid":
		return "ins-xxxx"
	case "toolid", "sourcetoolid":
		return "sdt-xxxx"
	case "keyid":
		return "key-xxxx"
	case "imagedigest":
		return "sha256:..."
	case "action":
		return "DescribeSandboxInstanceList"
	default:
		return "<" + strings.ToLower(name) + ">"
	}
}

func placeholderForFlag(flag command.FlagSpec) string {
	switch flag.Type {
	case command.FlagBool:
		return "true"
	case command.FlagInt:
		return "1"
	case command.FlagStringArray:
		return "<value>"
	default:
		return "<value>"
	}
}

func validateSpec(spec command.Spec) error {
	if spec.ID == "" {
		return fmt.Errorf("command spec missing id")
	}
	if len(spec.Path) == 0 {
		return fmt.Errorf("command %q missing path", spec.ID)
	}
	seenAliases := map[string]bool{}
	for _, alias := range spec.Aliases {
		if alias == "" {
			continue
		}
		if seenAliases[alias] {
			return fmt.Errorf("command %q has duplicate alias %q", spec.ID, alias)
		}
		seenAliases[alias] = true
	}
	return nil
}

func validateGeneratedAPIMetadata(desc command.Def) error {
	if desc.Source != command.SourceMixedAPI {
		return nil
	}
	if desc.API == nil {
		return fmt.Errorf("mixed API command %q missing generated API binding", desc.Spec.ID)
	}
	generated := desc.API.Spec
	final := desc.Spec
	// Mixed modules are allowed to replace runtime behavior, but should not
	// silently drift away from the generated API identity they claim to wrap.
	if generated.ID != "" && final.ID != generated.ID {
		return fmt.Errorf("mixed API command changed generated command id from %q to %q", generated.ID, final.ID)
	}
	if len(generated.Path) > 0 && key(final.Path) != key(generated.Path) {
		return fmt.Errorf("mixed API command %q changed generated path from %q to %q", final.ID, key(generated.Path), key(final.Path))
	}
	if action, ok := apimeta.ActionForCommand(generated.ID); ok && action != desc.API.Action {
		return fmt.Errorf("mixed API command %q changed generated API action from %q to %q", final.ID, action, desc.API.Action)
	}
	return nil
}

func validateMixedOutput(desc command.Def) error {
	if desc.API == nil {
		return nil
	}
	if desc.Source == command.SourceAPICli {
		return nil
	}
	if desc.Spec.Output.DataType == "" {
		return fmt.Errorf("mixed API command %q must declare output data type", desc.Spec.ID)
	}
	return nil
}

func validateFlagConflicts(spec command.Spec) error {
	shorthands := map[string]command.FlagSpec{}
	names := map[string]command.FlagSpec{}
	for _, flag := range spec.Flags {
		if flag.Name == "" {
			return fmt.Errorf("command %q has flag with empty name", spec.ID)
		}
		if flag.Shorthand != "" {
			if existing, exists := shorthands[flag.Shorthand]; exists {
				if isWorkflowGeneratedConflict(flag, existing) {
					return fmt.Errorf("command %q workflow flag --%s conflicts with generated/API shorthand -%s for --%s", spec.ID, workflowFlagName(flag, existing), flag.Shorthand, generatedFlagName(flag, existing))
				}
				return fmt.Errorf("command %q has duplicate shorthand -%s for --%s and --%s", spec.ID, flag.Shorthand, existing.Name, flag.Name)
			}
			shorthands[flag.Shorthand] = flag
		}
		for _, name := range append([]string{flag.Name}, flag.Aliases...) {
			if existing, exists := names[name]; exists {
				if isWorkflowGeneratedConflict(flag, existing) {
					return fmt.Errorf("command %q workflow flag --%s conflicts with generated/API flag --%s", spec.ID, flag.Name, existing.Name)
				}
				return fmt.Errorf("command %q has duplicate flag name/alias --%s", spec.ID, name)
			}
			names[name] = flag
		}
	}
	return nil
}

func isWorkflowGeneratedConflict(a, b command.FlagSpec) bool {
	return (a.Workflow && b.Generated) || (b.Workflow && a.Generated)
}

func workflowFlagName(a, b command.FlagSpec) string {
	if a.Workflow {
		return a.Name
	}
	return b.Name
}

func generatedFlagName(a, b command.FlagSpec) string {
	if a.Generated {
		return a.Name
	}
	return b.Name
}

func registerFlags(flags *pflag.FlagSet, specs []command.FlagSpec) error {
	for i := range specs {
		spec := specs[i]
		if spec.Type == "" {
			spec.Type = command.FlagString
		}
		usage := flagUsage(spec)
		names := append([]string{spec.Name}, spec.Aliases...)
		switch spec.Type {
		case command.FlagString:
			value := stringDefault(spec.Default)
			for _, name := range names {
				flags.StringP(name, shorthandFor(name, spec), value, usage)
			}
		case command.FlagBool:
			value := boolDefault(spec.Default)
			for _, name := range names {
				flags.BoolP(name, shorthandFor(name, spec), value, usage)
			}
		case command.FlagInt:
			value := intDefault(spec.Default)
			for _, name := range names {
				flags.IntP(name, shorthandFor(name, spec), value, usage)
			}
		case command.FlagStringArray:
			value := stringArrayDefault(spec.Default)
			for _, name := range names {
				flags.StringArrayP(name, shorthandFor(name, spec), value, usage)
			}
		default:
			return fmt.Errorf("flag --%s has unsupported type %q", spec.Name, spec.Type)
		}
		for _, name := range names {
			f := flags.Lookup(name)
			if f == nil {
				continue
			}
			f.Hidden = spec.Hidden || (spec.HideAliases && name != spec.Name)
			f.Deprecated = spec.Deprecated
			f.Annotations = spec.Annotations
		}
	}
	return nil
}

func flagUsage(spec command.FlagSpec) string {
	usage := strings.TrimSpace(spec.Usage)
	if spec.Required && !strings.Contains(strings.ToLower(usage), "(required") {
		first, rest, _ := strings.Cut(usage, "\n\n")
		usage = strings.TrimSpace(first + " (required)")
		if rest != "" {
			usage += "\n\n" + rest
		}
	}
	var sections []string
	if spec.Format != "" {
		sections = append(sections, "Format:\n  "+strings.TrimSpace(spec.Format))
	}
	if len(spec.Fields) > 0 {
		sections = append(sections, "Fields:\n  "+strings.Join(spec.Fields, "\n  "))
	}
	if len(spec.Values) > 0 {
		sections = append(sections, "Values:\n  "+strings.Join(spec.Values, "\n  "))
	}
	if len(spec.Examples) > 0 {
		sections = append(sections, "Examples:\n  "+strings.Join(spec.Examples, "\n  "))
	}
	if len(sections) == 0 {
		return usage
	}
	if usage == "" {
		return strings.Join(sections, "\n\n")
	}
	return usage + "\n\n" + strings.Join(sections, "\n\n")
}

// ApplyUsageTemplate points a command's usage template at FormatFlagUsages so
// --help keeps "(default ...)" on the flag's description line. Child commands
// inherit the template from their parent.
func ApplyUsageTemplate(cmd *cobra.Command) {
	if cmd == nil {
		return
	}
	tmpl := cmd.UsageTemplate()
	tmpl = strings.ReplaceAll(tmpl, ".LocalFlags.FlagUsages", "formatFlagUsages .LocalFlags")
	tmpl = strings.ReplaceAll(tmpl, ".InheritedFlags.FlagUsages", "formatFlagUsages .InheritedFlags")
	cmd.SetUsageTemplate(tmpl)
}

// FormatFlagUsages renders flag usages like pflag, except that a flag whose
// usage carries multi-line sections reports its default on the description
// line. pflag appends the default after the whole usage string, which would
// otherwise land below the last example. It renders from a copy of the flag
// set, so the command's flags keep their original DefValue and Usage.
func FormatFlagUsages(fs *pflag.FlagSet) string {
	if fs == nil {
		return ""
	}
	clone := pflag.NewFlagSet(fs.Name(), pflag.ContinueOnError)
	clone.SortFlags = fs.SortFlags
	fs.VisitAll(func(f *pflag.Flag) {
		cp := *f
		if idx := strings.IndexByte(cp.Usage, '\n'); idx >= 0 {
			if suffix, zero, ok := flagDefaultForHelp(f); ok {
				cp.Usage = cp.Usage[:idx] + suffix + cp.Usage[idx:]
				cp.DefValue = zero
			}
		}
		clone.AddFlag(&cp)
	})
	return clone.FlagUsages()
}

// flagDefaultForHelp mirrors pflag's defaultIsZeroValue so the default suffix
// is exactly what pflag would have appended, plus the zero value that keeps
// pflag from appending it a second time below the flag usage.
func flagDefaultForHelp(f *pflag.Flag) (suffix, zero string, ok bool) {
	if f == nil || f.Value == nil {
		return "", "", false
	}
	switch f.Value.Type() {
	case "string":
		if f.DefValue != "" {
			return fmt.Sprintf(" (default %q)", f.DefValue), "", true
		}
	case "bool":
		if f.DefValue != "false" && f.DefValue != "" {
			return fmt.Sprintf(" (default %s)", f.DefValue), "false", true
		}
	case "duration":
		if f.DefValue != "0" && f.DefValue != "0s" {
			return fmt.Sprintf(" (default %s)", f.DefValue), "0s", true
		}
	case "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "count",
		"float32", "float64":
		if f.DefValue != "0" {
			return fmt.Sprintf(" (default %s)", f.DefValue), "0", true
		}
	case "ip", "ipMask", "ipNet":
		if f.DefValue != "<nil>" {
			return fmt.Sprintf(" (default %s)", f.DefValue), "<nil>", true
		}
	case "intSlice", "int32Slice", "int64Slice", "uintSlice", "stringSlice",
		"stringArray", "boolSlice", "float32Slice", "float64Slice",
		"durationSlice", "ipSlice":
		if f.DefValue != "[]" {
			return fmt.Sprintf(" (default %s)", f.DefValue), "[]", true
		}
	default:
		if f.DefValue != "false" && f.DefValue != "<nil>" && f.DefValue != "" && f.DefValue != "0" {
			return fmt.Sprintf(" (default %s)", f.DefValue), "", true
		}
	}
	return "", "", false
}

// BuildRequest converts Cobra args and flags into the normalized command
// request consumed by command handlers. It records canonical flag values under
// their declared names while also tracking changed aliases for conflict checks.
func BuildRequest(cmd *cobra.Command, spec command.Spec, args []string) (command.Request, error) {
	req := command.Request{
		CommandID:    spec.ID,
		Path:         append([]string(nil), spec.Path...),
		Args:         append([]string(nil), args...),
		ArgValues:    map[string]string{},
		Flags:        map[string]command.FlagValue{},
		ChangedFlags: map[string]bool{},
		RawArgs:      cmd.Flags().Args(),
		DashPos:      cmd.ArgsLenAtDash(),
	}
	positional := args
	if hasAfterDashArg(spec) {
		if dash := cmd.ArgsLenAtDash(); dash >= 0 && dash <= len(args) {
			positional = args[:dash]
		}
	}
	slot := 0
	for _, arg := range spec.Args {
		// Passed after "--" means the value is part of the forwarded tail, which
		// the command handler validates itself.
		if arg.AfterDash {
			continue
		}
		if slot < len(positional) {
			req.ArgValues[arg.Name] = positional[slot]
		}
		slot++
	}
	for _, flag := range spec.Flags {
		value, err := readFlagValue(cmd.Flags(), flag)
		if err != nil {
			return req, err
		}
		if flag.Required && !value.Changed {
			return req, output.NewError(failure.MissingRequiredFlag,
				fmt.Sprintf("required flag --%s not set", flag.Name),
				fmt.Sprintf("Run 'agr %s --help' to see the required flags.", strings.Join(spec.Path, " ")))
		}
		req.Flags[flag.Name] = value
		if value.Changed {
			req.ChangedFlags[flag.Name] = true
		}
		for _, alias := range flag.Aliases {
			if cmd.Flags().Changed(alias) {
				req.ChangedFlags[alias] = true
			}
		}
		if flag.Name == "request" && value.Changed && value.String != "" {
			// Preserve the original request payload text so higher layers can
			// distinguish "request mode" from parsed per-flag request assembly.
			req.RawRequest = []byte(value.String)
		}
	}
	return req, nil
}

func readFlagValue(flags *pflag.FlagSet, spec command.FlagSpec) (command.FlagValue, error) {
	out := command.FlagValue{Name: spec.Name, Type: spec.Type}
	names := append([]string{spec.Name}, spec.Aliases...)
	readName := spec.Name
	setName := ""
	for _, name := range names {
		if !flags.Changed(name) {
			continue
		}
		if setName == "" {
			setName, readName, out.Changed = name, name, true
			continue
		}
		// A second spelling only conflicts when the command asks for it; by
		// default the first set spelling wins.
		if spec.RejectAliasConflicts {
			return out, output.NewError(failure.ConflictingFlags,
				fmt.Sprintf("cannot combine --%s with --%s", setName, name),
				fmt.Sprintf("Use either --%s or --%s.", setName, name),
			)
		}
	}
	switch spec.Type {
	case "", command.FlagString:
		v, err := flags.GetString(readName)
		out.String, out.Raw = v, v
		return out, err
	case command.FlagBool:
		v, err := flags.GetBool(readName)
		out.Bool, out.Raw = v, v
		return out, err
	case command.FlagInt:
		v, err := flags.GetInt(readName)
		out.Int, out.Raw = v, v
		return out, err
	case command.FlagStringArray:
		// GetStringArray round-trips through CSV, normalizing CRLF and
		// losing a single empty item. GetSlice returns a copy of the inputs.
		flag := flags.Lookup(readName)
		if flag == nil || flag.Value.Type() != string(command.FlagStringArray) {
			return out, fmt.Errorf("expected a string array flag --%s", readName)
		}
		value, ok := flag.Value.(pflag.SliceValue)
		if !ok {
			return out, fmt.Errorf("cannot read string array flag --%s", readName)
		}
		out.Strings = value.GetSlice()
		out.Raw = out.Strings
		return out, nil
	default:
		return out, fmt.Errorf("flag --%s has unsupported type %q", spec.Name, spec.Type)
	}
}

func hasAfterDashArg(spec command.Spec) bool {
	for _, arg := range spec.Args {
		if arg.AfterDash {
			return true
		}
	}
	return false
}

func argsValidator(spec command.Spec) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		// Commands with an AfterDash tail (instance.exec, instance.mobile.adb)
		// validate "--" placement and pre/post-dash splitting themselves, so
		// Cobra must not cap positional count (which would turn a forgotten "--"
		// into INVALID_USAGE instead of MISSING_COMMAND_SEPARATOR / MISSING_SEPARATOR)
		// or reject "-- <tail>" before the handler can report the separator error.
		afterDash := hasAfterDashArg(spec)
		maxPositional := 0
		required := 0
		repeatable := afterDash
		var missing []string
		slot := 0
		for _, arg := range spec.Args {
			if arg.AfterDash {
				continue
			}
			maxPositional++
			if arg.Required {
				required++
				if slot >= len(args) {
					missing = append(missing, arg.Name)
				}
			}
			if arg.Repeatable {
				repeatable = true
			}
			slot++
		}
		// --request may supply required values, but cannot add positional slots.
		if len(args) < required && !cmd.Flags().Changed("request") {
			return missingRequiredArgsError(spec, missing, required, len(args))
		}
		if !repeatable && len(args) > maxPositional {
			return fmt.Errorf("%s accepts at most %d arg(s), got %d", spec.ID, maxPositional, len(args))
		}
		return nil
	}
}

// missingRequiredArgsError reports absent positional arguments as
// MISSING_REQUIRED_ARG so agents can tell "you forgot an argument" apart from
// "your arguments are malformed" (INVALID_USAGE).
func missingRequiredArgsError(spec command.Spec, names []string, required, got int) error {
	display := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		// "args" is the placeholder used by commands whose positionals are
		// documented in Use; naming it adds no information.
		if name == "" || strings.EqualFold(name, "args") {
			continue
		}
		display = append(display, "<"+strings.ToLower(name)+">")
	}
	hint := fmt.Sprintf("Run 'agr %s --help' to see the required arguments.", strings.Join(spec.Path, " "))
	if len(display) == 0 {
		return output.NewError(failure.MissingRequiredArg,
			fmt.Sprintf("%s requires at least %d arg(s), got %d", spec.ID, required, got), hint)
	}
	label := "argument"
	if len(display) > 1 {
		label = "arguments"
	}
	return output.NewError(failure.MissingRequiredArg,
		fmt.Sprintf("missing required %s %s", label, strings.Join(display, ", ")), hint)
}

func defaultRender(deps command.Deps, result *command.Result) error {
	if result.TextErr != nil {
		return result.TextErr(deps.IO.Out)
	}
	if result.Text != nil {
		result.Text(deps.IO.Out)
		return nil
	}
	if result.Data != nil && result.Failure == nil {
		enc := json.NewEncoder(deps.IO.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(result.Data)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintln(deps.IO.ErrOut, warning)
	}
	return nil
}

func exitError(code int, cause error) error {
	if code == 0 {
		return nil
	}
	return &output.CLIError{
		Failure:  &output.Failure{Code: string(failure.CommandFailed), Kind: output.KindGenericError, Message: "command failed"},
		ExitCode: code,
		Cause:    cause,
	}
}

func findGroup(groups []command.GroupSpec, path []string) (command.GroupSpec, bool) {
	want := key(path)
	for _, group := range groups {
		if key(group.Path) == want {
			return group, true
		}
	}
	return command.GroupSpec{}, false
}

func key(path []string) string {
	return strings.Join(path, ".")
}

func defaultString(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func shorthandFor(name string, spec command.FlagSpec) string {
	if name == spec.Name {
		return spec.Shorthand
	}
	return ""
}

func stringDefault(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func boolDefault(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func intDefault(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func stringArrayDefault(v any) []string {
	if values, ok := v.([]string); ok {
		return values
	}
	return nil
}
