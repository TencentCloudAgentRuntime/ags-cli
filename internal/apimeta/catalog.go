// Package apimeta exposes the active channel's immutable request contracts and
// command bindings. The complete disk contracts are loaded by apimeta/patch.
package apimeta

import (
	"cmp"
	"iter"
	"slices"
	"sync/atomic"
	"testing"
)

type CatalogAction struct {
	Action, Status, Command, Request, Response, Reason string
}

type Group struct {
	ID   string
	Spec GroupSpec
}

type Migration struct{ ID, Hint string }

// Catalog indexes point directly at shared or channel-specific static records.
// No maps or secondary views are constructed when the catalog is first used.
type Catalog struct {
	actions    []*CatalogAction
	objects    []*Object
	commands   []*Binding
	groups     []*Group
	migrations []*Migration
}

func ForChannel(ch Channel) *Catalog {
	if ch == Preview {
		return &previewCatalog
	}
	return &stableCatalog
}

var active atomic.Pointer[Catalog]

func ActiveChannel() Channel {
	switch active.Load() {
	case &previewCatalog:
		return Preview
	case &stableCatalog:
		return Stable
	default:
		return BuildChannel
	}
}

func SetActiveChannel(ch Channel) { active.Store(ForChannel(ch)) }

// UseChannel temporarily changes the process channel for a non-parallel test.
func UseChannel(t testing.TB, ch Channel) {
	t.Helper()
	prev := ActiveChannel()
	SetActiveChannel(ch)
	t.Cleanup(func() { SetActiveChannel(prev) })
}

func Get() *Catalog { return ForChannel(ActiveChannel()) }

func (c *Catalog) HasMember(object, name string) bool {
	for m := range c.Members(object) {
		if m.Name == name {
			return true
		}
	}
	return false
}

func lookup[T any](rows []*T, name string, key func(*T) string) *T {
	i, ok := slices.BinarySearchFunc(rows, name, func(row *T, name string) int { return cmp.Compare(key(row), name) })
	if !ok {
		return nil
	}
	return rows[i]
}

func (c *Catalog) Action(name string) (CatalogAction, bool) {
	row := lookup(c.actions, name, func(a *CatalogAction) string { return a.Action })
	if row == nil {
		return CatalogAction{}, false
	}
	return *row, true
}

func (c *Catalog) Actions() iter.Seq[CatalogAction] {
	return func(yield func(CatalogAction) bool) {
		for _, a := range c.actions {
			if !yield(*a) {
				return
			}
		}
	}
}

func (c *Catalog) object(name string) *Object {
	return lookup(c.objects, name, func(o *Object) string { return o.Name })
}

// Members yields request members in wire contract order without exposing storage.
func (c *Catalog) Members(name string) iter.Seq[Member] {
	return func(yield func(Member) bool) {
		if obj := c.object(name); obj != nil {
			for _, m := range obj.Members {
				if !yield(m) {
					return
				}
			}
		}
	}
}

func (c *Catalog) HasObject(name string) bool { return c.object(name) != nil }

func (c *Catalog) ValidateRequest(action string, payload map[string]any) error {
	a, ok := c.Action(action)
	return validateRequest(c.object, action, a.Request, ok, payload)
}

func (c *Catalog) CommandIDs() iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, cmd := range c.commands {
			if !yield(cmd.ID) {
				return
			}
		}
	}
}

func (c *Catalog) binding(id string) *Binding {
	return lookup(c.commands, id, func(b *Binding) string { return b.ID })
}

func ActionForCommand(id string) (string, bool) {
	b := Get().binding(id)
	if b == nil {
		return "", false
	}
	return b.Action, true
}

func (c *Catalog) requestObject(id string) *Object {
	b := c.binding(id)
	if b == nil {
		return nil
	}
	a, _ := c.Action(b.Action)
	return c.object(a.Request)
}

// SupportsSkeleton distinguishes an unmapped command from an empty request.
func (c *Catalog) SupportsSkeleton(id string) (hasFields, mapped bool) {
	obj := c.requestObject(id)
	return obj != nil && len(obj.Members) > 0, obj != nil
}

// FlagNames yields all accepted flag spellings without copying the binding.
func (c *Catalog) FlagNames(id string) iter.Seq[string] {
	return func(yield func(string) bool) {
		b := c.binding(id)
		if b == nil {
			return
		}
		for _, field := range b.Fields {
			for _, in := range field.Inputs {
				if in.Positional {
					continue
				}
				if !yield(in.Flag) {
					return
				}
				for _, alias := range in.Aliases {
					if !yield(alias) {
						return
					}
				}
			}
		}
	}
}

func (c *Catalog) Skeleton(id string) (map[string]any, bool) {
	obj := c.requestObject(id)
	if obj == nil {
		return nil, false
	}
	return skeletonForObject(c.object, obj, 0), true
}

// Binding returns a private copy for callers that customize command metadata.
func (c *Catalog) Binding(id string) (Binding, bool) {
	row := c.binding(id)
	if row == nil {
		return Binding{}, false
	}
	b := *row
	b.Examples = slices.Clone(b.Examples)
	b.Aliases = slices.Clone(b.Aliases)
	b.Args = slices.Clone(b.Args)
	b.Effects = slices.Clone(b.Effects)
	b.Excluded = slices.Clone(b.Excluded)
	b.Fields = slices.Clone(b.Fields)
	for i := range b.Fields {
		f := &b.Fields[i]
		f.Inputs = slices.Clone(f.Inputs)
		for j := range f.Inputs {
			in := &f.Inputs[j]
			in.Aliases = slices.Clone(in.Aliases)
			in.Fields = slices.Clone(in.Fields)
			in.Examples = slices.Clone(in.Examples)
			in.Values = slices.Clone(in.Values)
		}
	}
	return b, true
}

func (c *Catalog) Group(id string) (GroupSpec, bool) {
	row := lookup(c.groups, id, func(g *Group) string { return g.ID })
	if row == nil {
		return GroupSpec{}, false
	}
	g := row.Spec
	g.Path = slices.Clone(g.Path)
	g.Aliases = slices.Clone(g.Aliases)
	g.Examples = slices.Clone(g.Examples)
	return g, true
}

func MigrationHintFor(id string) string {
	row := lookup(Get().migrations, id, func(m *Migration) string { return m.ID })
	if row == nil {
		return ""
	}
	return row.Hint
}
