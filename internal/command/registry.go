// Package command defines the registry-facing command model used by both
// generated API commands and hand-written workflow commands.
package command

import (
	"fmt"
	"iter"
	"slices"
	"sort"
	"strings"
)

// Registry stores command definitions and group metadata keyed by stable command ID.
// It is deliberately metadata-first: callers can enumerate definitions to build
// help, schemas, and diagnostics without constructing runtime clients.
type Registry struct {
	byID           map[string]int
	defs           []Def
	pathsByKey     map[string]string
	groupsByPath   map[string]GroupSpec
	groupPathOrder []string
}

// NewRegistry creates an empty command registry.
func NewRegistry() *Registry {
	return &Registry{
		byID:         map[string]int{},
		pathsByKey:   map[string]string{},
		groupsByPath: map[string]GroupSpec{},
	}
}

// Register adds a command after validating its ID, path, build hook, and
// path uniqueness. Group metadata embedded in the definition is registered before
// the command so cmdtree can later attach it deterministically.
func (r *Registry) Register(def Def) error {
	if r == nil {
		return fmt.Errorf("command registry is nil")
	}
	spec := def.Spec
	if spec.ID == "" {
		return fmt.Errorf("command missing spec id")
	}
	if len(spec.Path) == 0 {
		return fmt.Errorf("command %q missing spec path", spec.ID)
	}
	if def.Build == nil {
		return fmt.Errorf("command %q missing Build", spec.ID)
	}
	if _, exists := r.byID[spec.ID]; exists {
		return fmt.Errorf("duplicate command id %q", spec.ID)
	}
	pathKey := pathKey(spec.Path)
	if existingID, exists := r.pathsByKey[pathKey]; exists {
		return fmt.Errorf("duplicate command path %q for %q and %q", pathKey, existingID, spec.ID)
	}
	for _, g := range def.Groups {
		if err := r.RegisterGroup(g); err != nil {
			return err
		}
	}
	r.byID[spec.ID] = len(r.defs)
	r.defs = append(r.defs, def)
	r.pathsByKey[pathKey] = spec.ID
	return nil
}

// MustRegister adds a definition and panics if it is invalid.
func (r *Registry) MustRegister(def Def) {
	if err := r.Register(def); err != nil {
		panic(err)
	}
}

// RegisterGroup adds metadata for an intermediate command group. Re-registering
// identical group metadata is allowed because many leaf definitions declare the same
// parent path; conflicting metadata is rejected to avoid unstable help output.
func (r *Registry) RegisterGroup(group GroupSpec) error {
	if r == nil {
		return fmt.Errorf("command registry is nil")
	}
	if len(group.Path) == 0 {
		return fmt.Errorf("group metadata missing path")
	}
	key := pathKey(group.Path)
	if existing, ok := r.groupsByPath[key]; ok {
		if !sameGroup(existing, group) {
			return fmt.Errorf("conflicting group metadata for %q", key)
		}
		return nil
	}
	r.groupsByPath[key] = group
	r.groupPathOrder = append(r.groupPathOrder, key)
	return nil
}

// Lookup returns the definition registered for id.
func (r *Registry) Lookup(id string) (Def, bool) {
	if r == nil {
		return Def{}, false
	}
	index, ok := r.byID[id]
	if !ok {
		return Def{}, false
	}
	return r.defs[index], true
}

// All iterates the registry in registration order without copying the table.
// Definitions and their nested metadata are read-only.
func (r *Registry) All() iter.Seq[Def] {
	return slices.Values(r.defs)
}

// Defs returns definitions in registration order. Like Lookup, it shares
// read-only metadata with the registry. It never builds runtime clients.
func (r *Registry) Defs() []Def {
	if r == nil {
		return nil
	}
	defs := slices.Clone(r.defs)
	// Paths are registry keys. Keep them independent of edits to the returned definitions.
	for i := range defs {
		defs[i].Spec.Path = slices.Clone(defs[i].Spec.Path)
	}
	return defs
}

// Groups returns group metadata sorted from shallow paths to deeper paths. The
// tree builder depends on parents being available before children.
func (r *Registry) Groups() []GroupSpec {
	if r == nil {
		return nil
	}
	keys := append([]string(nil), r.groupPathOrder...)
	sort.SliceStable(keys, func(i, j int) bool {
		ai := strings.Count(keys[i], ".")
		aj := strings.Count(keys[j], ".")
		if ai == aj {
			return keys[i] < keys[j]
		}
		return ai < aj
	})
	out := make([]GroupSpec, 0, len(keys))
	for _, key := range keys {
		out = append(out, r.groupsByPath[key])
	}
	return out
}

// Group returns metadata for the group at path.
func (r *Registry) Group(path []string) (GroupSpec, bool) {
	if r == nil {
		return GroupSpec{}, false
	}
	g, ok := r.groupsByPath[pathKey(path)]
	return g, ok
}

func pathKey(path []string) string {
	return strings.Join(path, ".")
}

func sameGroup(a, b GroupSpec) bool {
	return pathKey(a.Path) == pathKey(b.Path) &&
		a.Use == b.Use &&
		a.Short == b.Short &&
		a.Long == b.Long &&
		strings.Join(a.Aliases, "\x00") == strings.Join(b.Aliases, "\x00")
}
