package failure

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeConstantsMatchRegistry(t *testing.T) {
	for _, problem := range codeRegistryProblems(t, ".", registry) {
		t.Error(problem)
	}
}

func codeRegistryProblems(t *testing.T, dir string, definitions map[Code]Definition) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	// Check declarations together so inferred types and cross-file aliases count.
	config := types.Config{Importer: importer.Default()}
	info := &types.Info{Defs: make(map[*ast.Ident]types.Object)}
	pkg, err := config.Check("failure", fset, files, info)
	if err != nil {
		t.Fatal(err)
	}
	codeType := pkg.Scope().Lookup("Code").Type()
	var problems []string
	names := make(map[Code]string)
	for _, obj := range info.Defs {
		c, ok := obj.(*types.Const)
		if !ok || !types.Identical(c.Type(), codeType) {
			continue
		}
		name := c.Name()
		code := Code(constant.StringVal(c.Val()))
		if _, registered := definitions[code]; !c.Exported() || !registered {
			problems = append(problems, fmt.Sprintf("%s = %q must be exported and registered", name, code))
		}
		if prev, ok := names[code]; ok {
			problems = append(problems, fmt.Sprintf("%s and %s both declare %q", prev, name, code))
		}
		names[code] = name
	}
	for code := range definitions {
		if _, ok := names[code]; !ok {
			problems = append(problems, fmt.Sprintf("registered code %q has no Code constant", code))
		}
	}
	return problems
}

func TestCodeRegistryChecksOtherFiles(t *testing.T) {
	dir := t.TempDir()
	for name, source := range map[string]string{
		"codes.go":      "type Code string\nconst First Code = \"FIRST\"",
		"extra.go":      "const Duplicate = First\nconst Missing Code = \"MISSING\"",
		"extra_test.go": "const TestOnly Code = \"TEST_ONLY\"",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package failure\n"+source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	problems := codeRegistryProblems(t, dir, map[Code]Definition{"FIRST": {}, "EXTRA": {}})
	got := strings.Join(problems, "\n")
	for _, want := range []string{`both declare "FIRST"`, `Missing = "MISSING" must be exported and registered`, `registered code "EXTRA" has no Code constant`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing diagnostic %q in %s", want, got)
		}
	}
	if len(problems) != 3 {
		t.Errorf("expected exactly three diagnostics, got %v", problems)
	}
}

func TestRegistryDefinitions(t *testing.T) {
	for code := range registry {
		def, ok := Lookup(code)
		if !ok || strings.TrimSpace(def.Meaning) == "" {
			t.Errorf("%s: missing explanation", code)
		}
		if def.Kind != KindSuccess && !IsFailureKind(def.Kind) {
			t.Errorf("%s: invalid kind %q", code, def.Kind)
		}
		seen := map[string]bool{def.Kind: true}
		for _, kind := range def.AlternateKinds {
			if !def.ExitCodeVaries || !IsFailureKind(kind) || seen[kind] {
				t.Errorf("%s: invalid or duplicate alternate kind %q", code, kind)
			}
			seen[kind] = true
		}
		if def.ExitCode != ExitCodeForKind(def.Kind) || (code == Success) != (def.ExitCode == 0) {
			t.Errorf("%s: unexpected exit %d for kind %q", code, def.ExitCode, def.Kind)
		}
		if _, emittable := LookupEmittable(code); emittable == def.ExplainOnly {
			t.Errorf("%s: emittable=%v, explain-only=%v", code, emittable, def.ExplainOnly)
		}
		if !def.ExplainOnly && strings.TrimSpace(strings.Join(def.Fix, " ")) == "" {
			t.Errorf("%s: missing fix", code)
		}
		for _, syntax := range []string{"--", "agr ", "-o "} {
			if strings.Contains(def.ToolHint, syntax) {
				t.Errorf("%s: CLI syntax in tool hint %q", code, def.ToolHint)
			}
		}
	}
}

func TestFailureKinds(t *testing.T) {
	for _, kind := range []string{"", KindSuccess, "bogus"} {
		if IsFailureKind(kind) || (Definition{Kind: kind}).AllowsKind(kind) {
			t.Errorf("accepted invalid failure kind %q", kind)
		}
	}
	doctor, _ := Lookup(DoctorChecksFailed)
	for _, kind := range []string{KindUsage, KindAuthOrPermission, KindNetwork, KindGenericError, KindNotFound, KindConflict, KindRateLimit, KindTimeout} {
		if !doctor.AllowsKind(kind) {
			t.Errorf("doctor must preserve check kind %q", kind)
		}
	}
}

func TestLookupClonesSlices(t *testing.T) {
	// Current definitions all use the default Related list.
	const code Code = "TEST_LOOKUP_CLONE"
	registry[code] = Definition{Fix: []string{"fix"}, Related: []string{"related"}, AlternateKinds: []string{KindUsage}}
	defer delete(registry, code)
	for _, lookup := range []func(Code) (Definition, bool){Lookup, LookupEmittable} {
		def, ok := lookup(code)
		if !ok || len(def.Fix) != 1 || len(def.Related) != 1 || len(def.AlternateKinds) != 1 {
			t.Fatalf("missing definition or slices: %+v", def)
		}
		def.Fix[0], def.Related[0], def.AlternateKinds[0] = "changed", "changed", "changed"
		got, _ := Lookup(code)
		if got.Fix[0] != "fix" || got.Related[0] != "related" || got.AlternateKinds[0] != KindUsage {
			t.Fatalf("lookup exposed registry slices: %+v", got)
		}
	}
}

func TestNormalizeExplainCode(t *testing.T) {
	for input, want := range map[string]Code{
		"0": Success, "1": Error, "2": Usage, "4": Auth, "255": RemoteExecutionFailed,
		"INVALID_USAGE": InvalidUsage, "unknown": "unknown",
	} {
		if got := NormalizeExplainCode(input); got != want {
			t.Errorf("NormalizeExplainCode(%q) = %q, want %q", input, got, want)
		}
	}
}
