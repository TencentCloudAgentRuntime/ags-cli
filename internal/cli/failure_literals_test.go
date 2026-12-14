package cli

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// This guard checks registration even in unexecuted branches of either
// channel. Command ownership is checked at emission and by the trigger ledger.
func TestFailureLiteralsRegistered(t *testing.T) {
	counts := countEmissionSites(t, loadProductionSources(t))
	for _, code := range []string{"INVALID_USAGE", "TUNNEL_START_FAILED", "WAIT_TIMEOUT", "ACP_UNAVAILABLE"} {
		if counts[code] == 0 {
			t.Errorf("no production emitter found for %s", code)
		}
	}
	for code := range counts {
		if err := checkFailureLiteral(code); err != nil {
			t.Error(err)
		}
	}
}

func checkFailureLiteral(code string) error {
	if def, ok := errorDefinitions[code]; !ok || def.ExplainOnly {
		return fmt.Errorf("unregistered CLI failure %q", code)
	}
	data, _ := explainCodeData(code)
	if data.Kind == "" || data.ExitCode == 0 || data.Meaning == "" || len(data.Fix) == 0 || strings.Contains(data.Meaning, "not registered") {
		return fmt.Errorf("incomplete explanation for %q", code)
	}
	return nil
}

// Scan both channels, independent of the current build tags and package layout.
func loadProductionSources(t *testing.T) map[string]string {
	t.Helper()
	sources := map[string]string{}
	err := filepath.WalkDir("../..", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "testdata" || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !entry.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sources[path] = string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sources
}

// countEmissionSites counts failure constructions, code assignments, and calls
// that pass a code to an error constructor. The AST keeps declaration lists,
// comments, and comparisons outside those positions.
func countEmissionSites(t *testing.T, sources map[string]string) map[string]int {
	t.Helper()
	type packageInfo struct {
		helpers   map[string]int
		constants map[string]*ast.ValueSpec
	}
	packages := map[string]*packageInfo{}
	files := make(map[string]*ast.File, len(sources))

	consts := map[*ast.ValueSpec][]ast.Expr{}
	for path, content := range sources {
		file, err := parser.ParseFile(token.NewFileSet(), path, content, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files[path] = file
		collectEmissionConstValues(file, consts)
		dir := filepath.Dir(path)
		if packages[dir] == nil {
			packages[dir] = &packageInfo{map[string]int{}, map[string]*ast.ValueSpec{}}
		}
		pkg := packages[dir]
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Type.Results == nil || len(fn.Type.Results.List) == 0 {
				continue
			}
			// Ignore consumers such as affectedCommands(code) in explain.
			last := fn.Type.Results.List[len(fn.Type.Results.List)-1].Type
			if _, pointer := last.(*ast.StarExpr); !pointer && fmt.Sprint(last) != "error" {
				continue
			}
			pos := 0
			for _, field := range fn.Type.Params.List {
				typ, _ := field.Type.(*ast.Ident)
				for _, id := range field.Names {
					if typ != nil && typ.Name == "string" && (id.Name == "code" || id.Name == "failureCode") {
						pkg.helpers[fn.Name.Name] = pos
					}
					pos++
				}
			}
		}
		for name, object := range file.Scope.Objects {
			if object.Kind == ast.Con {
				pkg.constants[name] = object.Decl.(*ast.ValueSpec)
			}
		}
	}

	counts := map[string]int{}
	for path, file := range files {
		dir := filepath.Dir(path)
		pkg := packages[dir]
		outputName := ""
		for _, imp := range file.Imports {
			if strings.Trim(imp.Path.Value, "\"`") == "github.com/TencentCloudAgentRuntime/ags-cli/internal/output" {
				outputName = "output"
				if imp.Name != nil {
					outputName = imp.Name.Name
				}
				break
			}
		}
		unqualifiedOutput := strings.HasSuffix(filepath.ToSlash(dir), "internal/output") || outputName == "."
		count := func(expr ast.Expr) {
			if code := resolveEmissionCode(expr, consts, pkg.constants); code != "" {
				counts[code]++
			}
		}
		for n := range ast.Preorder(file) {
			switch node := n.(type) {
			case *ast.CallExpr:
				name := emissionOutputMember(node.Fun, outputName, unqualifiedOutput)
				if strings.HasPrefix(name, "New") && strings.HasSuffix(name, "Error") && len(node.Args) > 0 {
					count(node.Args[0])
				} else if id, ok := ast.Unparen(node.Fun).(*ast.Ident); ok {
					if pos, ok := pkg.helpers[id.Name]; ok && pos < len(node.Args) {
						count(node.Args[pos])
					}
				}
			case *ast.CompositeLit:
				if emissionOutputMember(node.Type, outputName, unqualifiedOutput) != "Failure" {
					break
				}
				for i, element := range node.Elts {
					field, keyed := element.(*ast.KeyValueExpr)
					if !keyed && i == 0 {
						count(element)
					}
					if keyed && fmt.Sprint(field.Key) == "Code" {
						count(field.Value)
					}
				}
			case *ast.AssignStmt:
				if len(node.Lhs) != len(node.Rhs) {
					break
				}
				for i, lhs := range node.Lhs {
					// Some classifiers select the code in a local variable.
					if id, ok := lhs.(*ast.Ident); ok && (id.Name == "code" || id.Name == "failureCode") {
						if code := resolveEmissionCode(node.Rhs[i], consts, pkg.constants); code != "" && strings.ToUpper(code) == code {
							counts[code]++
						}
					}
					if field, ok := lhs.(*ast.SelectorExpr); ok && field.Sel.Name == "Code" {
						count(node.Rhs[i])
					}
				}
			}
		}
	}
	return counts
}

// emissionOutputMember recognizes qualified output members and members used
// without a qualifier inside the output package.
func emissionOutputMember(expr ast.Expr, outputName string, unqualified bool) string {
	switch node := ast.Unparen(expr).(type) {
	case *ast.SelectorExpr:
		if qualifier, ok := node.X.(*ast.Ident); ok && qualifier.Obj == nil && qualifier.Name == outputName {
			return node.Sel.Name
		}
	case *ast.Ident:
		if unqualified {
			return node.Name
		}
	}
	return ""
}

// collectEmissionConstValues records explicit and inherited initializers for each
// const spec. Identifier references are resolved to the declaring spec, so a
// later local shadow cannot change an earlier alias's value.
func collectEmissionConstValues(file *ast.File, values map[*ast.ValueSpec][]ast.Expr) {
	for node := range ast.Preorder(file) {
		decl, ok := node.(*ast.GenDecl)
		if !ok || decl.Tok != token.CONST {
			continue
		}
		var initializers []ast.Expr
		for _, spec := range decl.Specs {
			value := spec.(*ast.ValueSpec)
			if len(value.Values) > 0 {
				initializers = value.Values
			}
			values[value] = initializers
		}
	}
}

func resolveEmissionCode(expr ast.Expr, consts map[*ast.ValueSpec][]ast.Expr, packageConsts map[string]*ast.ValueSpec) string {
	seen := map[*ast.Ident]bool{}
	for {
		switch value := ast.Unparen(expr).(type) {
		case *ast.BinaryExpr:
			if value.Op == token.ADD {
				a, b := resolveEmissionCode(value.X, consts, packageConsts), resolveEmissionCode(value.Y, consts, packageConsts)
				if a != "" && b != "" {
					return a + b
				}
			}
		case *ast.BasicLit:
			if value.Kind == token.STRING {
				code, _ := strconv.Unquote(value.Value)
				return code
			}
		case *ast.Ident:
			if seen[value] {
				return ""
			}
			seen[value] = true
			var spec *ast.ValueSpec
			if value.Obj == nil {
				spec = packageConsts[value.Name]
			} else {
				spec, _ = value.Obj.Decl.(*ast.ValueSpec)
			}
			expr = nil
			for i, initializer := range consts[spec] {
				if i < len(spec.Names) && spec.Names[i].Name == value.Name {
					expr = initializer
					break
				}
			}
			continue
		}
		return ""
	}
}
