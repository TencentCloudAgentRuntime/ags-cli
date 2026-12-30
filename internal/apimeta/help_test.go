package apimeta

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateMetadataValueReportsFirstNullInKeyOrder(t *testing.T) {
	value := map[string]any{
		"z": nil,
		"a": []any{map[string]any{"y": nil, "b": nil}},
	}
	const want = "help.a[0].b must not be null"
	for range 32 {
		if err := ValidateMetadataValue("help", value); err == nil || err.Error() != want {
			t.Fatalf("ValidateMetadataValue() = %v, want %q", err, want)
		}
	}
}

func checkSorted[T any](t *testing.T, rows []*T, key func(*T) string) {
	t.Helper()
	previous := ""
	for _, r := range rows {
		if key(r) <= previous {
			t.Fatalf("unordered or duplicate key %q after %q", key(r), previous)
		}
		previous = key(r)
	}
}

func TestStaticIndexesAndRequestReachability(t *testing.T) {
	for _, ch := range []Channel{Stable, Preview} {
		t.Run(string(ch), func(t *testing.T) {
			UseChannel(t, ch)
			testStaticIndexesAndRequestReachability(t)
		})
	}
}

func testStaticIndexesAndRequestReachability(t *testing.T) {
	for _, c := range []*Catalog{Get(), WorkflowSpec()} {
		checkSorted(t, c.actions, func(a *CatalogAction) string { return a.Action })
		checkSorted(t, c.commands, func(b *Binding) string { return b.ID })
		checkSorted(t, c.objects, func(o *Object) string { return o.Name })
		checkSorted(t, c.groups, func(g *Group) string { return g.ID })
		checkSorted(t, c.migrations, func(m *Migration) string { return m.ID })
		seen := map[string]bool{}
		var walk func(string)
		walk = func(name string) {
			if seen[name] {
				return
			}
			obj := c.object(name)
			if obj == nil {
				t.Fatalf("missing object %s", name)
			}
			seen[name] = true
			if obj.Document != "" {
				t.Errorf("raw document on %s", name)
			}
			for m := range c.Members(name) {
				if m.Document != "" || m.Disabled {
					t.Errorf("unprojected member %s.%s", name, m.Name)
				}
				if m.Type == "object" || c.HasObject(m.Member) {
					walk(m.Member)
				}
			}
		}
		for a := range c.Actions() {
			walk(a.Request)
			if a.Status == StatusMapped {
				if action, ok := ActionForCommand(a.Command); !ok || action != a.Action {
					t.Errorf("broken command mapping for %s", a.Action)
				}
			}
		}
		if len(seen) != len(c.objects) {
			t.Errorf("%d request-reachable objects, %d stored", len(seen), len(c.objects))
		}
		t.Logf("%d actions, %d commands, %d request objects", len(c.actions), len(c.commands), len(c.objects))
	}
}

func TestStaticMetadataInitialization(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok {
				if fn.Name.Name == "init" {
					t.Errorf("explicit init in %s", path)
				}
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					t.Errorf("runtime call during initialization in %s: %v", path, x.Fun)
				case *ast.CompositeLit:
					if _, ok := x.Type.(*ast.MapType); ok {
						t.Errorf("static map in %s", path)
					}
				}
				return true
			})
		}
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if Get() != ForChannel(ActiveChannel()) {
			t.Fatal("not static")
		}
	}); allocs != 0 {
		t.Errorf("Get: %v allocations", allocs)
	}
}

func TestLinkedCatalogHasNoInit(t *testing.T) {
	if testing.Short() {
		t.Skip("links CLI")
	}
	binary := filepath.Join(t.TempDir(), "agr")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-ldflags=", "-o", binary, "../../cmd/agr")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	symbols, err := exec.CommandContext(t.Context(), "go", "tool", "nm", binary).CombinedOutput()
	if err != nil {
		t.Fatalf("nm: %v\n%s", err, symbols)
	}
	if !bytes.Contains(symbols, []byte("/internal/apimeta.")) || bytes.Contains(symbols, []byte("/internal/apimeta.init")) {
		t.Fatal("missing metadata symbols or runtime metadata initialization")
	}
}

func TestGeneratedHelpLookupsAreIsolated(t *testing.T) {
	for _, ch := range []Channel{Stable, Preview} {
		t.Run(string(ch), func(t *testing.T) {
			UseChannel(t, ch)
			testGeneratedHelpLookupsAreIsolated(t)
		})
	}
}

func testGeneratedHelpLookupsAreIsolated(t *testing.T) {
	snapshot := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	mutate := func(ss ...[]string) {
		for _, s := range ss {
			clear(s)
		}
	}
	c := Get()
	for id := range c.CommandIDs() {
		before := snapshot(c.binding(id))
		b, _ := c.Binding(id)
		mutate(b.Aliases, b.Examples, b.Effects, b.Excluded)
		clear(b.Args)
		for _, field := range b.Fields {
			for _, in := range field.Inputs {
				mutate(in.Fields, in.Aliases, in.Examples, in.Values)
			}
			clear(field.Inputs)
		}
		clear(b.Fields)
		if after, ok := c.Binding(id); !ok || before != snapshot(after) {
			t.Fatalf("%s leaked mutable metadata", id)
		}
	}
	for _, row := range c.groups {
		before := snapshot(row.Spec)
		g, _ := c.Group(row.ID)
		mutate(g.Path, g.Examples, g.Aliases)
		if after, ok := c.Group(row.ID); !ok || before != snapshot(after) {
			t.Fatalf("%s leaked mutable group metadata", row.ID)
		}
	}
}
