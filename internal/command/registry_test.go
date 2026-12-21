package command

import (
	"context"
	"strings"
	"testing"
)

func TestRegistryRejectsDuplicateCommandPath(t *testing.T) {
	registry := NewRegistry()
	first := testDef("one", []string{"tool", "list"})
	second := testDef("two", []string{"tool", "list"})
	if err := registry.Register(first); err != nil {
		t.Fatalf("register first: %v", err)
	}
	err := registry.Register(second)
	if err == nil || !strings.Contains(err.Error(), "duplicate command path") {
		t.Fatalf("expected duplicate command path error, got %v", err)
	}
}

func TestRegistryRejectsMissingBuild(t *testing.T) {
	registry := NewRegistry()
	err := registry.Register(Def{Spec: Spec{ID: "x", Path: []string{"x"}}})
	if err == nil || !strings.Contains(err.Error(), "missing Build") {
		t.Fatalf("expected missing Build error, got %v", err)
	}
}

func TestRegistryDefsDoesNotBuild(t *testing.T) {
	registry := NewRegistry()
	module := testDef("x", []string{"x"})
	module.Build = func(Deps) (Runtime, error) {
		t.Fatal("Defs must not call Build")
		return Runtime{}, nil
	}
	if err := registry.Register(module); err != nil {
		t.Fatalf("register module: %v", err)
	}
	descriptors := registry.Defs()
	if len(descriptors) != 1 {
		t.Fatalf("len(Defs) = %d, want 1", len(descriptors))
	}
	if descriptors[0].Spec.ID != "x" {
		t.Fatalf("descriptor id = %q, want x", descriptors[0].Spec.ID)
	}
}

func TestRegistryDefsPreserveOrderAndIsolatePaths(t *testing.T) {
	registry := NewRegistry()
	if err := registry.Register(testDef("b", []string{"b"})); err != nil {
		t.Fatalf("register b: %v", err)
	}
	if err := registry.Register(testDef("a", []string{"a"})); err != nil {
		t.Fatalf("register a: %v", err)
	}
	first := registry.Defs()
	second := registry.Defs()
	if got := []string{first[0].Spec.ID, first[1].Spec.ID}; strings.Join(got, ",") != "b,a" {
		t.Fatalf("descriptor order = %v, want [b a]", got)
	}
	if got := []string{second[0].Spec.ID, second[1].Spec.ID}; strings.Join(got, ",") != "b,a" {
		t.Fatalf("second descriptor order = %v, want [b a]", got)
	}
	first[0].Spec.Path[0] = "mutated"
	if got := registry.Defs()[0].Spec.Path[0]; got != "b" {
		t.Fatalf("descriptor path was mutated through returned slice: %q", got)
	}
}

func testDef(id string, path []string) Def {
	return Def{
		Spec: Spec{ID: id, Path: path},
		Build: func(Deps) (Runtime, error) {
			return Runtime{Handler: HandlerFunc(func(context.Context, Request) (*Result, error) { return &Result{}, nil })}, nil
		},
	}
}
