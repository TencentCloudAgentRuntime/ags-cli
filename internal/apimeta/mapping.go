// Package apimeta parses and validates the human-maintained mapping
// between TencentCloud AGS API actions (api.json) and AGR CLI resource
// commands. It is the anti-corruption layer that prevents stale mappings,
// missing fields, and alias / shorthand conflicts from silently shipping.
package apimeta

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// Status values for an action's mapping state.
const (
	StatusMapped       = "mapped"
	StatusRawOnly      = "raw_only"
	StatusDeferredOnly = "deferred_with_reason"
)

// Mapping is the parsed mapping.yaml document.
type Mapping struct {
	APIVersion string                    `yaml:"api_version" json:"api_version"`
	Groups     map[string]*GroupMapping  `yaml:"groups,omitempty" json:"groups,omitempty"`
	Actions    map[string]*ActionMapping `yaml:"actions" json:"actions"`
}

// GroupMapping overrides the defaults for an intermediate command group.
type GroupMapping struct {
	Aliases []string `yaml:"aliases,omitempty" json:"aliases,omitempty"`
}

// ActionMapping is a single action's mapping entry.
type ActionMapping struct {
	Name     string                   `yaml:"-" json:"-"`
	Command  string                   `yaml:"command" json:"command"`
	Use      string                   `yaml:"use,omitempty" json:"use,omitempty"`
	Aliases  []string                 `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Effects  []string                 `yaml:"effects,omitempty" json:"effects,omitempty"`
	Request  string                   `yaml:"request" json:"request"`
	Response string                   `yaml:"response" json:"response"`
	Status   string                   `yaml:"status" json:"status"`
	Reason   string                   `yaml:"reason" json:"reason"`
	Fields   map[string]*FieldMapping `yaml:"fields" json:"fields"`
}

// FieldMapping describes how one request member maps to a CLI flag.
//
// All fields are optional. By default the generator derives the long
// flag from the spec member name via kebab-case; a mapping entry only
// needs to appear when the field requires a non-default behavior
// (alias, shorthand, positional, custom flag name, or explicit
// exclusion from the cobra flag set).
type FieldMapping struct {
	// AllowEmpty permits an explicitly supplied empty string for this field.
	AllowEmpty bool           `yaml:"allow_empty" json:"allow_empty"`
	Flag       string         `yaml:"flag" json:"flag"`
	Shorthand  string         `yaml:"shorthand" json:"shorthand"`
	Aliases    []string       `yaml:"aliases" json:"aliases"`
	Parser     string         `yaml:"parser" json:"parser"`
	Inputs     []InputMapping `yaml:"inputs" json:"inputs"`
	Positional bool           `yaml:"positional" json:"positional"`
	// OptionalPositional relaxes only the CLI positional requirement, not the API field.
	OptionalPositional bool `yaml:"optional_positional" json:"optional_positional"`
	// Excluded marks a field as not exposed via cobra flags. The field
	// remains accepted via `--request` JSON; only the dedicated flag
	// is suppressed. Useful for internal or unstable fields.
	Excluded bool `yaml:"excluded" json:"excluded"`
}

// InputMapping describes one CLI input feeding an API request field.
type InputMapping struct {
	Flag      string   `yaml:"flag" json:"flag"`
	Type      string   `yaml:"type" json:"type"`
	Form      string   `yaml:"form" json:"form"`
	Default   string   `yaml:"default" json:"default"`
	Shorthand string   `yaml:"shorthand" json:"shorthand"`
	Aliases   []string `yaml:"aliases" json:"aliases"`
}

// SortedActionNames returns action names in deterministic order.
func (m *Mapping) SortedActionNames() []string {
	names := make([]string, 0, len(m.Actions))
	for n := range m.Actions {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// MappedActionNames returns only the mapped (resource command) actions.
func (m *Mapping) MappedActionNames() []string {
	var names []string
	for _, n := range m.SortedActionNames() {
		if m.Actions[n].Status == StatusMapped {
			names = append(names, n)
		}
	}
	return names
}

// MappedGroups returns the intermediate paths of mapped commands by dotted ID.
func (m *Mapping) MappedGroups() map[string][]string {
	groups := map[string][]string{}
	for _, a := range m.Actions {
		if a.Status != StatusMapped {
			continue
		}
		parts := strings.Split(a.Command, ".")
		for i := 1; i < len(parts); i++ {
			groups[strings.Join(parts[:i], ".")] = parts[:i:i]
		}
	}
	return groups
}

// Action returns the mapping for the given action name.
func (m *Mapping) Action(name string) (*ActionMapping, bool) {
	a, ok := m.Actions[name]
	return a, ok
}

// kebabCaseField mirrors KebabCase locally so mapping validation can compare
// generated flag names without depending on generator-only packages.
func kebabCaseField(name string) string {
	if name == "" {
		return ""
	}
	runes := []rune(name)
	var buf strings.Builder
	for i, r := range runes {
		isUpper := r >= 'A' && r <= 'Z'
		if isUpper && i > 0 {
			prev := runes[i-1]
			prevUpper := prev >= 'A' && prev <= 'Z'
			var next rune
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			nextLower := next >= 'a' && next <= 'z'
			if !prevUpper || nextLower {
				buf.WriteByte('-')
			}
		}
		if isUpper {
			buf.WriteRune(r - 'A' + 'a')
		} else {
			buf.WriteRune(r)
		}
	}
	out := buf.String()
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	return strings.Trim(out, "-")
}

// SeverityError is the default severity: a hard CI failure.
const SeverityError = "error"

// SeverityWarning is the soft severity: surfaced to maintainers but
// does not fail CI. Used for advisory invariants (e.g.
// OVERRIDE_FLAG_EQUALS_DEFAULT) that catch redundancy without
// blocking the pipeline.
const SeverityWarning = "warning"

// Issue describes a mapping validation problem.
type Issue struct {
	Action   string
	Field    string
	Code     string
	Detail   string
	Severity string // SeverityError (default) or SeverityWarning
}

// IsError reports whether the issue should fail CI. Issues with no
// severity recorded default to "error" for backwards compatibility
// with the legacy callers that pre-date the Severity field.
func (i Issue) IsError() bool {
	return i.Severity == "" || i.Severity == SeverityError
}

// String formats the issue for generator and CI diagnostics.
func (i Issue) String() string {
	prefix := i.Code
	if i.Severity == SeverityWarning {
		prefix = "WARN " + prefix
	}
	if i.Field != "" {
		return fmt.Sprintf("[%s] %s: field=%s: %s", prefix, i.Action, i.Field, i.Detail)
	}
	if i.Action != "" {
		return fmt.Sprintf("[%s] %s: %s", prefix, i.Action, i.Detail)
	}
	return fmt.Sprintf("[%s] %s", prefix, i.Detail)
}

// Cobra resolves each name or alias within its immediate parent.
type siblingName struct{ parent, name string }

func splitCommand(id string) siblingName {
	i := strings.LastIndexByte(id, '.') + 1
	return siblingName{id[:i], id[i:]}
}

func isControlOrLineBreak(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

func validateAliases(owners map[siblingName]string, id string, aliases []string, issue Issue) []Issue {
	path := splitCommand(id)
	seen := map[string]bool{path.name: true}
	var issues []Issue
	for _, alias := range aliases {
		if alias == "" || strings.HasPrefix(alias, "-") || seen[alias] ||
			strings.ContainsFunc(alias, func(r rune) bool { return unicode.IsSpace(r) || isControlOrLineBreak(r) }) {
			issue.Detail = fmt.Sprintf("%s: invalid or duplicate alias %q", id, alias)
			issues = append(issues, issue)
			continue
		}
		seen[alias] = true
		key := siblingName{path.parent, alias}
		if owner, exists := owners[key]; exists {
			conflict := issue
			conflict.Code = "ALIAS_CONFLICT"
			if issue.Code == "INVALID_GROUP_ALIAS" {
				conflict.Code = "GROUP_ALIAS_CONFLICT"
			}
			conflict.Detail = fmt.Sprintf("%s: alias %q conflicts with %s", id, alias, owner)
			issues = append(issues, conflict)
		} else {
			owners[key] = id
		}
	}
	return issues
}

func (a *ActionMapping) validateMetadata(name string) []Issue {
	var issues []Issue
	if len(a.Effects) == 0 {
		issues = append(issues, Issue{Action: name, Code: "MISSING_EFFECTS", Detail: "mapped action requires at least one effect"})
	}
	seen := map[string]bool{}
	for _, raw := range a.Effects {
		kind, resource, ok := ParseEffect(raw)
		if !ok {
			issues = append(issues, Issue{Action: name, Code: "INVALID_EFFECT", Detail: fmt.Sprintf("invalid effect %q", raw)})
			continue
		}
		effect := kind + ":" + resource
		if seen[effect] {
			issues = append(issues, Issue{Action: name, Code: "DUPLICATE_EFFECT", Detail: fmt.Sprintf("duplicate effect %q", raw)})
		}
		seen[effect] = true
	}
	if a.Use != "" {
		leaf := splitCommand(a.Command).name
		token, _, _ := strings.Cut(a.Use, " ")
		if token != leaf || strings.TrimSpace(a.Use) != a.Use ||
			strings.ContainsFunc(a.Use, isControlOrLineBreak) {
			issues = append(issues, Issue{Action: name, Code: "INVALID_USE", Detail: fmt.Sprintf("use must be trimmed, contain no control characters or line breaks and start with %q", leaf)})
		}
	}
	return issues
}

// Validate cross-checks the mapping against the api spec and reports any
// invariant violations. The CI mapping invariant check fails when this
// returns a non-empty list.
func (m *Mapping) Validate(spec *Spec) []Issue {
	var issues []Issue

	// Reserve all canonical names before checking aliases, including groups
	// without explicit overrides in the mapping.
	groups := m.MappedGroups()
	owners := make(map[siblingName]string)
	for id := range groups {
		owners[splitCommand(id)] = id
	}
	for _, name := range m.MappedActionNames() {
		id := m.Actions[name].Command
		key := splitCommand(id)
		if _, exists := owners[key]; exists {
			issues = append(issues, Issue{Action: name, Code: "ALIAS_CONFLICT", Detail: fmt.Sprintf("duplicate command or group path %q", id)})
		}
		owners[key] = id
	}
	for _, id := range slices.Sorted(maps.Keys(m.Groups)) {
		g := m.Groups[id]
		if _, ok := groups[id]; !ok {
			issues = append(issues, Issue{Code: "STALE_GROUP", Detail: fmt.Sprintf("group %s has no mapped commands", id)})
		}
		if g == nil || len(g.Aliases) == 0 {
			issues = append(issues, Issue{Code: "INVALID_GROUP_ALIAS", Detail: fmt.Sprintf("group %s requires at least one alias", id)})
			continue
		}
		issues = append(issues, validateAliases(owners, id, g.Aliases, Issue{Code: "INVALID_GROUP_ALIAS"})...)
	}

	// Every effective API action must appear in the mapping.
	for _, name := range spec.SortedActionNames() {
		if _, ok := m.Actions[name]; !ok {
			issues = append(issues, Issue{Action: name, Code: "MISSING_MAPPING", Detail: "action exists in api.json but not in mapping.yaml"})
		}
	}

	// Every mapping action must reference an effective API action and meet status invariants.
	for _, name := range m.SortedActionNames() {
		a := m.Actions[name]
		specAction, ok := spec.Actions[name]
		if !ok {
			issues = append(issues, Issue{Action: name, Code: "STALE_MAPPING", Detail: "action present in mapping.yaml but not in api.json"})
			continue
		}

		switch a.Status {
		case StatusMapped:
			issues = append(issues, a.validateMetadata(name)...)
			issues = append(issues, validateAliases(owners, a.Command, a.Aliases, Issue{Action: name, Code: "INVALID_ALIAS"})...)
			if a.Command == "" {
				issues = append(issues, Issue{Action: name, Code: "MAPPED_MISSING_COMMAND", Detail: "mapped action requires a command"})
			}
			if a.Request != specAction.Input {
				issues = append(issues, Issue{Action: name, Code: "REQUEST_MISMATCH", Detail: fmt.Sprintf("mapping request=%s does not match api.json input=%s", a.Request, specAction.Input)})
			}
			if a.Response != specAction.Output {
				issues = append(issues, Issue{Action: name, Code: "RESPONSE_MISMATCH", Detail: fmt.Sprintf("mapping response=%s does not match api.json output=%s", a.Response, specAction.Output)})
			}
			if a.Request != "" && spec.Object(a.Request) == nil {
				issues = append(issues, Issue{Action: name, Code: "MISSING_REQUEST_OBJECT", Detail: fmt.Sprintf("request object %s not found", a.Request)})
			}
			if a.Response != "" && spec.Object(a.Response) == nil {
				issues = append(issues, Issue{Action: name, Code: "MISSING_RESPONSE_OBJECT", Detail: fmt.Sprintf("response object %s not found", a.Response)})
			}

			reqObj := spec.Object(a.Request)
			if reqObj != nil {
				// every spec member must be present in fields (unless disabled),
				// every mapping field must correspond to a spec member.
				specMembers := map[string]Member{}
				for _, m := range reqObj.Members {
					if m.Disabled {
						continue
					}
					specMembers[m.Name] = m
				}
				// Mapping is by-need: a member missing from a.Fields is
				// NOT an error. The generator falls back to the
				// canonical kebab-case flag derived from the member
				// name. Only mapping entries that reference a field
				// the spec does not declare are stale (drift).
				for fieldName := range a.Fields {
					if _, ok := specMembers[fieldName]; !ok {
						issues = append(issues, Issue{Action: name, Field: fieldName, Code: "STALE_FIELD", Detail: "mapping field does not exist in request object"})
					}
				}

				// alias / shorthand conflicts inside the same command,
				// considering both hand-written flag names AND the
				// generator's canonical kebab-case flag for each member
				// (whether or not the member has an explicit mapping).
				flagSeen := map[string]string{} // flagOrAlias -> sourceField
				shortSeen := map[string]string{}
				addFlag := func(flagName, fieldName, kind string) {
					if flagName == "" {
						return
					}
					if other, ok := flagSeen[flagName]; ok && other != fieldName {
						issues = append(issues, Issue{Action: name, Field: fieldName, Code: "FLAG_CONFLICT", Detail: fmt.Sprintf("%s --%s conflicts with field %s", kind, flagName, other)})
						return
					}
					flagSeen[flagName] = fieldName
				}
				// Reserve every spec member's canonical kebab-case flag
				// first; an explicit override or alias that collides
				// with another member's canonical flag will then trip
				// FLAG_CONFLICT.
				for memberName := range specMembers {
					fm := a.Fields[memberName]
					if fm != nil && fm.Excluded {
						continue
					}
					addFlag(kebabCaseField(memberName), memberName, "generated flag")
				}
				for fieldName, fm := range a.Fields {
					if fm.OptionalPositional && (!fm.Positional || fm.Excluded) {
						issues = append(issues, Issue{Action: name, Field: fieldName, Code: "INVALID_OPTIONAL_POSITIONAL", Detail: "optional_positional requires an exposed positional field"})
					}
					if fm.Excluded {
						if fm.Flag != "" || fm.Shorthand != "" || len(fm.Aliases) > 0 || fm.Positional {
							issues = append(issues, Issue{Action: name, Field: fieldName, Code: "EXCLUDED_WITH_FLAG", Detail: "excluded fields cannot also declare flag/shorthand/aliases/positional"})
						}
						continue
					}
					for _, in := range fm.Inputs {
						if in.Flag == "" {
							issues = append(issues, Issue{Action: name, Field: fieldName, Code: "INPUT_MISSING_FLAG", Detail: "input requires flag"})
						}
						if in.Type != "" && !supportedInputType(in.Type) {
							issues = append(issues, Issue{Action: name, Field: fieldName, Code: "INVALID_INPUT_TYPE", Detail: fmt.Sprintf("unsupported input type %q", in.Type)})
						}
						addFlag(in.Flag, fieldName, "input")
						for _, al := range in.Aliases {
							addFlag(al, fieldName, "input alias")
						}
						shorthand := in.Shorthand
						if shorthand != "" {
							if other, ok := shortSeen[shorthand]; ok && other != fieldName {
								issues = append(issues, Issue{Action: name, Field: fieldName, Code: "SHORTHAND_CONFLICT", Detail: fmt.Sprintf("-%s conflicts with field %s", shorthand, other)})
							} else {
								shortSeen[shorthand] = fieldName
							}
						}
					}
					if fm.Flag != "" && fm.Flag != kebabCaseField(fieldName) {
						addFlag(fm.Flag, fieldName, "flag")
					}
					// Soft warning: a mapping entry that explicitly
					// declares the same flag the generator would derive
					// adds nothing but visual noise. Surface it so
					// maintainers can clean it up; do NOT fail CI.
					if fm.Flag != "" && fm.Flag == kebabCaseField(fieldName) {
						issues = append(issues, Issue{
							Action: name, Field: fieldName,
							Code:     "OVERRIDE_FLAG_EQUALS_DEFAULT",
							Detail:   fmt.Sprintf("explicit flag %q is identical to the generator default; remove the override", fm.Flag),
							Severity: SeverityWarning,
						})
					}
					for _, al := range fm.Aliases {
						addFlag(al, fieldName, "alias")
					}
					if fm.Shorthand != "" {
						if other, ok := shortSeen[fm.Shorthand]; ok && other != fieldName {
							issues = append(issues, Issue{Action: name, Field: fieldName, Code: "SHORTHAND_CONFLICT", Detail: fmt.Sprintf("-%s conflicts with field %s", fm.Shorthand, other)})
						} else {
							shortSeen[fm.Shorthand] = fieldName
						}
					}
				}
			}

		case StatusRawOnly, StatusDeferredOnly:
			if a.Effects != nil || a.Aliases != nil || a.Use != "" {
				issues = append(issues, Issue{Action: name, Code: "UNEXPECTED_METADATA", Detail: fmt.Sprintf("status=%s must not declare effects, aliases or use", a.Status)})
			}
			if strings.TrimSpace(a.Reason) == "" {
				issues = append(issues, Issue{Action: name, Code: "MISSING_REASON", Detail: fmt.Sprintf("status=%s requires a reason", a.Status)})
			}
			if a.Command != "" {
				issues = append(issues, Issue{Action: name, Code: "UNEXPECTED_COMMAND", Detail: fmt.Sprintf("status=%s must not have a command", a.Status)})
			}
			// raw_only / deferred entries that document a request/response
			// reference must still match api.json so a renamed object does
			// not silently break `agr api call` callers or future mapping.
			if a.Request != "" {
				if a.Request != specAction.Input {
					issues = append(issues, Issue{Action: name, Code: "REQUEST_MISMATCH", Detail: fmt.Sprintf("mapping request=%s does not match api.json input=%s", a.Request, specAction.Input)})
				}
				if spec.Object(a.Request) == nil {
					issues = append(issues, Issue{Action: name, Code: "MISSING_REQUEST_OBJECT", Detail: fmt.Sprintf("request object %s not found", a.Request)})
				}
			}
			if a.Response != "" {
				if a.Response != specAction.Output {
					issues = append(issues, Issue{Action: name, Code: "RESPONSE_MISMATCH", Detail: fmt.Sprintf("mapping response=%s does not match api.json output=%s", a.Response, specAction.Output)})
				}
				if spec.Object(a.Response) == nil {
					issues = append(issues, Issue{Action: name, Code: "MISSING_RESPONSE_OBJECT", Detail: fmt.Sprintf("response object %s not found", a.Response)})
				}
			}

		default:
			issues = append(issues, Issue{Action: name, Code: "INVALID_STATUS", Detail: fmt.Sprintf("unknown status: %q (allowed: mapped, raw_only, deferred_with_reason)", a.Status)})
		}
	}

	return issues
}

func supportedInputType(t string) bool {
	switch t {
	case "string", "bool", "int", "int64", "integer", "json", "string_array", "enum":
		return true
	}
	return false
}
