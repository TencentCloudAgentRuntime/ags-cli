package main

import (
	"fmt"
	"go/format"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
)

// Each table is keyed by its runtime search key. Maps exist only in cobragen.
type tables struct {
	actions    map[string]apimeta.CatalogAction
	objects    map[string]apimeta.Object
	commands   map[string]apimeta.Binding
	groups     map[string]apimeta.Group
	migrations map[string]apimeta.Migration
}

func project(contract *patch.Contract) (*tables, error) {
	t := &tables{
		actions:    map[string]apimeta.CatalogAction{},
		objects:    map[string]apimeta.Object{},
		commands:   map[string]apimeta.Binding{},
		groups:     map[string]apimeta.Group{},
		migrations: map[string]apimeta.Migration{},
	}
	if contract.Help == nil {
		return nil, fmt.Errorf("missing %s help", contract.Channel)
	}
	for id, hint := range contract.Help.MigrationHints {
		t.migrations[id] = apimeta.Migration{ID: id, Hint: hint}
	}
	// Mark before descending so recursive object definitions terminate. Keep
	// member order, including request-only members with no dedicated CLI flag.
	var visit func(string)
	visit = func(name string) {
		obj := contract.Spec.Object(name)
		if _, seen := t.objects[name]; seen || obj == nil {
			return
		}
		out := apimeta.Object{Name: name}
		t.objects[name] = out
		for _, m := range obj.Members {
			if m.Disabled {
				continue
			}
			out.Members = append(out.Members, apimeta.Member{Name: m.Name, Type: m.Type, Member: m.Member, Required: m.Required})
			visit(m.Member)
		}
		t.objects[name] = out
	}
	for _, name := range contract.Mapping.SortedActionNames() {
		a := contract.Mapping.Actions[name]
		if _, ok := apimeta.WorkflowSpec().Action(name); ok {
			return nil, fmt.Errorf("official action %s overlaps workflow contract", name)
		}
		t.actions[name] = apimeta.CatalogAction{Action: name, Status: a.Status, Command: a.Command, Request: a.Request, Response: a.Response, Reason: a.Reason}
		visit(a.Request)
		if a.Status != apimeta.StatusMapped {
			continue
		}
		cmd, err := bindingFor(contract.Spec, a, contract.Help)
		if err != nil {
			return nil, err
		}
		if _, exists := t.commands[cmd.ID]; exists {
			return nil, fmt.Errorf("duplicate command %s", cmd.ID)
		}
		t.commands[cmd.ID] = cmd
	}
	for id, path := range contract.Mapping.MappedGroups() {
		h := contract.Help.Groups[id]
		g := apimeta.GroupSpec{Path: path, Use: path[len(path)-1], Short: h.Short, Long: h.Long, Examples: h.Examples}
		if g.Short == "" {
			g.Short = "Manage " + g.Use
		}
		if mapping := contract.Mapping.Groups[id]; mapping != nil {
			g.Aliases = mapping.Aliases
		}
		t.groups[id] = apimeta.Group{ID: id, Spec: g}
	}
	return t, nil
}

type sources struct{ shared, stable, preview strings.Builder }

func renderTables(stable, preview *patch.Contract) (map[string][]byte, error) {
	a, err := project(stable)
	if err != nil {
		return nil, err
	}
	b, err := project(preview)
	if err != nil {
		return nil, err
	}
	// ValidateCommandRetention guards command paths. The indexes can represent
	// a removed request object or hint without leaking it into the other channel.
	var out sources
	writeTable(&out, "actions", a.actions, b.actions)
	writeTable(&out, "objects", a.objects, b.objects)
	writeTable(&out, "commands", a.commands, b.commands)
	writeTable(&out, "groups", a.groups, b.groups)
	writeTable(&out, "migrations", a.migrations, b.migrations)
	files := map[string][]byte{}
	write := func(suffix, src string) error {
		path := "internal/apimeta/generated_model" + suffix + ".go"
		data, err := format.Source([]byte(generatedMarker + "\n\npackage apimeta\n\n" + src))
		if err != nil {
			return fmt.Errorf("format %s: %w", path, err)
		}
		files[path] = data
		return nil
	}
	catalog := func(name, body string) string { return "var " + name + "Catalog = Catalog{\n" + body + "}\n" }
	if err := write("", out.shared.String()); err != nil {
		return nil, err
	}
	if err := write("_stable", catalog("stable", out.stable.String())); err != nil {
		return nil, err
	}
	return files, write("_preview", catalog("preview", out.preview.String()))
}

// Identical records have one backing array. Each channel contains only a
// sorted pointer index and its own whole records for additions or changes.
func writeTable[T any](out *sources, field string, a, b map[string]T) {
	typ := reflect.TypeFor[T]().Name()
	shared := map[string]int{}
	for _, key := range slices.Sorted(maps.Keys(a)) {
		if other, ok := b[key]; ok && reflect.DeepEqual(a[key], other) {
			if len(shared) == 0 {
				fmt.Fprintf(&out.shared, "var shared%s = [...]%s{\n", typ, typ)
			}
			shared[key] = len(shared)
			literal(&out.shared, reflect.ValueOf(a[key]))
			out.shared.WriteString(",\n")
		}
	}
	if len(shared) > 0 {
		out.shared.WriteString("}\n\n")
	}
	index := func(dst *strings.Builder, rows map[string]T) {
		if len(rows) == 0 {
			return
		}
		fmt.Fprintf(dst, "%s: []*%s{\n", field, typ)
		for _, key := range slices.Sorted(maps.Keys(rows)) {
			if i, ok := shared[key]; ok {
				fmt.Fprintf(dst, "&shared%s[%d]", typ, i)
			} else {
				literal(dst, reflect.ValueOf(rows[key]))
			}
			dst.WriteString(",\n")
		}
		dst.WriteString("},\n")
	}
	index(&out.stable, a)
	index(&out.preview, b)
}

// Emit only data literals. Omit zero fields and put nested records on their
// own lines, keeping generated diffs local to the changed inputs.
func literal(dst *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Struct:
		dst.WriteString("{")
		for i := range v.NumField() {
			f := v.Field(i)
			if f.IsZero() {
				continue
			}
			name := v.Type().Field(i).Name
			// Give prose and example lists their own lines for review.
			if name == "Long" || (f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.String && f.Len() > 0 && f.Index(0).Len() > 50) {
				dst.WriteString("\n")
			}
			fmt.Fprintf(dst, "%s:", name)
			if f.Kind() == reflect.Struct {
				dst.WriteString(f.Type().Name())
			}
			literal(dst, f)
			dst.WriteString(",")
		}
		dst.WriteString("}")
	case reflect.Slice:
		typ := v.Type().Elem()
		fmt.Fprintf(dst, "[]%s{", typ.Name())
		multiline := typ.Kind() == reflect.Struct || (typ.Kind() == reflect.String && v.Len() > 1 && (v.Len() > 3 || v.Index(0).Len() > 40))
		if multiline {
			dst.WriteString("\n")
		}
		for i := range v.Len() {
			literal(dst, v.Index(i))
			dst.WriteString(",")
			if multiline {
				dst.WriteString("\n")
			}
		}
		dst.WriteString("}")
	case reflect.Interface:
		literal(dst, v.Elem())
	case reflect.String:
		fmt.Fprintf(dst, "%q", v.String())
	case reflect.Int, reflect.Bool:
		fmt.Fprint(dst, v.Interface())
	default:
		panic("unsupported static metadata type: " + v.Type().String())
	}
}
