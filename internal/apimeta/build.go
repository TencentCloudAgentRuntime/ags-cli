// Package apimeta turns the parsed Spec + Mapping into generated Go metadata
// models and on-demand maintainer reports.
package apimeta

import (
	"sort"
	"strings"
)

// CoverageReport is the structured coverage info the CI gate consumes.
type CoverageReport struct {
	Channel          string                  `json:"Channel,omitempty"`
	APIVersion       string                  `json:"ApiVersion"`
	TotalActions     int                     `json:"TotalActions"`
	MappedActions    int                     `json:"MappedActions"`
	RawOnlyActions   int                     `json:"RawOnlyActions"`
	DeferredActions  int                     `json:"DeferredActions"`
	Actions          []CoverageActionEntry   `json:"Actions"`
	UnmappedActions  []string                `json:"UnmappedActions"`
	StaleMappings    []string                `json:"StaleMappings"`
	GeneratedFlagsBy map[string]int          `json:"GeneratedFlagsBy"`
	UnknownFields    []CoverageFieldDeficit  `json:"UnknownFields"`
	MissingFields    []CoverageFieldDeficit  `json:"MissingFields"`
	ConflictHints    []CoverageConflictEntry `json:"ConflictHints"`
}

// CoverageActionEntry is one row of the coverage report.
type CoverageActionEntry struct {
	Action   string `json:"Action"`
	Status   string `json:"Status"`
	Command  string `json:"Command,omitempty"`
	Request  string `json:"Request,omitempty"`
	Response string `json:"Response,omitempty"`
	Reason   string `json:"Reason,omitempty"`
}

// CoverageFieldDeficit describes a member that is in api.json but not in
// mapping (or vice versa).
type CoverageFieldDeficit struct {
	Action string `json:"Action"`
	Field  string `json:"Field"`
}

// CoverageConflictEntry describes an alias / shorthand conflict.
type CoverageConflictEntry struct {
	Action string `json:"Action"`
	Field  string `json:"Field"`
	Detail string `json:"Detail"`
}

// BuildCoverage assembles the coverage report (exported so the api
// command can render it without writing to disk).
func BuildCoverage(spec *Spec, mapping *Mapping) *CoverageReport {
	return buildCoverage(spec, mapping)
}

func buildCoverage(spec *Spec, mapping *Mapping) *CoverageReport {
	rep := &CoverageReport{
		APIVersion:       mapping.APIVersion,
		TotalActions:     len(spec.Actions),
		GeneratedFlagsBy: map[string]int{},
	}
	for _, n := range spec.SortedActionNames() {
		entry := CoverageActionEntry{Action: n}
		if a, ok := mapping.Action(n); ok {
			entry.Status = a.Status
			entry.Command = a.Command
			entry.Request = a.Request
			entry.Response = a.Response
			entry.Reason = a.Reason
			switch a.Status {
			case StatusMapped:
				rep.MappedActions++
				rep.GeneratedFlagsBy[a.Command] = len(a.Fields)
			case StatusRawOnly:
				rep.RawOnlyActions++
			case StatusDeferredOnly:
				rep.DeferredActions++
			}
		} else {
			entry.Status = "unknown"
			rep.UnmappedActions = append(rep.UnmappedActions, n)
		}
		rep.Actions = append(rep.Actions, entry)
	}
	for _, n := range mapping.SortedActionNames() {
		if _, ok := spec.Actions[n]; !ok {
			rep.StaleMappings = append(rep.StaleMappings, n)
		}
	}
	for _, issue := range mapping.Validate(spec) {
		switch issue.Code {
		case "MISSING_FIELD":
			rep.MissingFields = append(rep.MissingFields, CoverageFieldDeficit{Action: issue.Action, Field: issue.Field})
		case "STALE_FIELD":
			rep.UnknownFields = append(rep.UnknownFields, CoverageFieldDeficit{Action: issue.Action, Field: issue.Field})
		case "FLAG_CONFLICT", "SHORTHAND_CONFLICT":
			rep.ConflictHints = append(rep.ConflictHints, CoverageConflictEntry{Action: issue.Action, Field: issue.Field, Detail: issue.Detail})
		}
	}
	return rep
}

// FieldFlag represents a generated long flag for one request member.
//
// Source records whether the canonical long flag came from the spec
// kebab-case default (`spec-default`) or a mapping override
// (`mapping-override`). Excluded == true means the field intentionally
// has no cobra flag; it is still accepted via `--request` JSON.
type FieldFlag struct {
	Action      string   `json:"Action"`
	Command     string   `json:"Command"`
	Field       string   `json:"Field"`
	Flag        string   `json:"Flag"`
	Shorthand   string   `json:"Shorthand,omitempty"`
	Aliases     []string `json:"Aliases,omitempty"`
	Type        string   `json:"Type"`
	Form        string   `json:"Form,omitempty"`
	Default     string   `json:"Default,omitempty"`
	Format      string   `json:"Format,omitempty"`
	Fields      []string `json:"Fields,omitempty"`
	Examples    []string `json:"Examples,omitempty"`
	Values      []string `json:"Values,omitempty"`
	NestedType  string   `json:"NestedType,omitempty"`
	Required    bool     `json:"Required"`
	Description string   `json:"Description"`
	Positional  bool     `json:"Positional,omitempty"`
	Source      string   `json:"Source"`
	Excluded    bool     `json:"Excluded,omitempty"`
}

// FlagsReport is the aggregate report of generated long flags.
type FlagsReport struct {
	APIVersion string      `json:"ApiVersion"`
	Flags      []FieldFlag `json:"Flags"`
}

// BuildFlags reports the flags of a disk contract for maintainer checks.
func BuildFlags(spec *Spec, mapping *Mapping, help *Help) *FlagsReport {
	return buildRequestFlags(spec, mapping, help)
}

func buildRequestFlags(spec *Spec, mapping *Mapping, help *Help) *FlagsReport {
	rep := &FlagsReport{APIVersion: mapping.APIVersion}
	for _, n := range mapping.MappedActionNames() {
		a := mapping.Actions[n]
		obj := spec.Object(a.Request)
		if obj == nil {
			continue
		}
		// Iterate the spec member list (not the mapping fields) so
		// every API member is represented, even when mapping does not
		// list it. mapping.fields acts as a sparse override.
		for _, m := range obj.Members {
			if m.Disabled {
				continue
			}
			fm := a.Fields[m.Name]
			inputs := FieldInputs(m, fm)
			for _, in := range inputs {
				if in.Flag == "" {
					continue
				}
				source := "spec-default"
				if fm != nil {
					source = "mapping-override"
				}
				inputHelp := help.Input(a.Command, m, in.Flag)
				rep.Flags = append(rep.Flags, FieldFlag{
					Action:      n,
					Command:     a.Command,
					Field:       m.Name,
					Flag:        in.Flag,
					Shorthand:   in.Shorthand,
					Aliases:     append([]string(nil), in.Aliases...),
					Type:        schemaInputType(m, in),
					Form:        in.Form,
					Default:     in.Default,
					Format:      inputHelp.Format,
					Fields:      append([]string(nil), inputHelp.Fields...),
					Examples:    append([]string(nil), inputHelp.Examples...),
					Values:      append([]string(nil), inputHelp.Values...),
					NestedType:  m.Member,
					Required:    m.Required,
					Description: inputHelp.Usage,
					Positional:  fm != nil && fm.Positional && in.Flag == KebabCase(m.Name),
					Source:      source,
					Excluded:    fm != nil && fm.Excluded,
				})
			}
		}
	}
	sort.Slice(rep.Flags, func(i, j int) bool {
		if rep.Flags[i].Command != rep.Flags[j].Command {
			return rep.Flags[i].Command < rep.Flags[j].Command
		}
		return rep.Flags[i].Field < rep.Flags[j].Field
	})
	return rep
}

// FieldInputs is the shared mapping projection for generators and runtime metadata.
func FieldInputs(m Member, fm *FieldMapping) []InputMapping {
	canonical := KebabCase(m.Name)
	if fm != nil && len(fm.Inputs) > 0 {
		out := make([]InputMapping, 0, len(fm.Inputs))
		for _, in := range fm.Inputs {
			if in.Flag == "" {
				in.Flag = canonical
			}
			if in.Type == "" {
				in.Type = ScalarFlagType(m)
			}
			out = append(out, in)
		}
		return out
	}
	in := InputMapping{Flag: canonical, Type: ScalarFlagType(m)}
	if fm != nil {
		if fm.Flag != "" && fm.Flag != canonical {
			in.Flag = fm.Flag
			in.Aliases = append(in.Aliases, canonical)
		}
		in.Shorthand = fm.Shorthand
		seen := map[string]bool{in.Flag: true}
		for _, al := range in.Aliases {
			seen[al] = true
		}
		for _, al := range fm.Aliases {
			if al == "" || seen[al] {
				continue
			}
			in.Aliases = append(in.Aliases, al)
			seen[al] = true
		}
	}
	return []InputMapping{in}
}

func schemaInputType(m Member, in InputMapping) string {
	switch in.Type {
	case "string_array":
		return "string_array"
	case "enum":
		return "enum"
	case "json":
		return "json"
	case "bool":
		return "bool"
	case "int", "integer":
		return "integer"
	case "int64":
		return "integer"
	case "string":
		return "string"
	}
	return ScalarFlagType(m)
}

// SkeletonReport stores per-command request skeletons.
type SkeletonReport struct {
	APIVersion string                    `json:"ApiVersion"`
	Skeletons  map[string]map[string]any `json:"Skeletons"` // command -> example payload
}

// BuildSkeletons exposes skeleton generation.
func BuildSkeletons(spec *Spec, mapping *Mapping) *SkeletonReport {
	return buildRequestSkeletons(spec, mapping)
}

func buildRequestSkeletons(spec *Spec, mapping *Mapping) *SkeletonReport {
	rep := &SkeletonReport{APIVersion: mapping.APIVersion, Skeletons: map[string]map[string]any{}}
	for _, n := range mapping.MappedActionNames() {
		a := mapping.Actions[n]
		obj := spec.Object(a.Request)
		if obj == nil {
			continue
		}
		rep.Skeletons[a.Command] = skeletonForObject(spec.Object, obj, 0)
	}
	return rep
}

func skeletonForObject(spec objectLookup, obj *Object, depth int) map[string]any {
	out := map[string]any{}
	if depth > 4 {
		return out
	}
	for _, m := range obj.Members {
		if m.Disabled {
			continue
		}
		out[m.Name] = skeletonValue(spec, m, depth)
	}
	return out
}

func skeletonValue(spec objectLookup, m Member, depth int) any {
	switch strings.ToLower(m.Type) {
	case "string":
		return ""
	case "bool":
		return false
	case "int", "int64", "uint", "uint64":
		return 0
	case "float", "double":
		return 0.0
	case "list":
		if IsScalar(m.Member) {
			return []any{}
		}
		nested := spec(m.Member)
		if nested == nil {
			return []any{}
		}
		return []any{skeletonForObject(spec, nested, depth+1)}
	case "object":
		nested := spec(m.Member)
		if nested == nil {
			return map[string]any{}
		}
		return skeletonForObject(spec, nested, depth+1)
	}
	return nil
}

// CommandSchemaReport is the machine-readable command metadata.
type CommandSchemaReport struct {
	APIVersion string                 `json:"ApiVersion"`
	Commands   []CommandSchemaEntry   `json:"Commands"`
	Actions    []CommandSchemaActions `json:"Actions"`
}

// CommandSchemaEntry describes one command (mapped action).
type CommandSchemaEntry struct {
	Command  string      `json:"Command"`
	Action   string      `json:"Action"`
	Request  string      `json:"Request"`
	Response string      `json:"Response"`
	Flags    []FieldFlag `json:"Flags"`
}

// CommandSchemaActions surfaces every effective API action and its mapping
// status (so the schema command can show raw_only and deferred entries).
type CommandSchemaActions struct {
	Action  string `json:"Action"`
	Status  string `json:"Status"`
	Command string `json:"Command,omitempty"`
	Reason  string `json:"Reason,omitempty"`
}

// BuildCommandSchemas exposes command schema generation.
func BuildCommandSchemas(spec *Spec, mapping *Mapping, help *Help) *CommandSchemaReport {
	return buildCommandSchemas(spec, mapping, help)
}

func buildCommandSchemas(spec *Spec, mapping *Mapping, help *Help) *CommandSchemaReport {
	flags := buildRequestFlags(spec, mapping, help).Flags
	flagsByCmd := map[string][]FieldFlag{}
	for _, f := range flags {
		flagsByCmd[f.Command] = append(flagsByCmd[f.Command], f)
	}

	rep := &CommandSchemaReport{APIVersion: mapping.APIVersion}
	for _, n := range mapping.MappedActionNames() {
		a := mapping.Actions[n]
		rep.Commands = append(rep.Commands, CommandSchemaEntry{
			Command:  a.Command,
			Action:   n,
			Request:  a.Request,
			Response: a.Response,
			Flags:    flagsByCmd[a.Command],
		})
	}
	for _, n := range spec.SortedActionNames() {
		a, ok := mapping.Action(n)
		if !ok {
			rep.Actions = append(rep.Actions, CommandSchemaActions{Action: n, Status: "unknown"})
			continue
		}
		rep.Actions = append(rep.Actions, CommandSchemaActions{
			Action:  n,
			Status:  a.Status,
			Command: a.Command,
			Reason:  a.Reason,
		})
	}
	return rep
}

func stripTags(s string) string {
	out := s
	for {
		i := strings.IndexByte(out, '<')
		if i < 0 {
			break
		}
		j := strings.IndexByte(out[i:], '>')
		if j < 0 {
			break
		}
		out = out[:i] + out[i+j+1:]
	}
	out = strings.ReplaceAll(out, "\u00a0", " ")
	out = strings.TrimSpace(out)
	return out
}
