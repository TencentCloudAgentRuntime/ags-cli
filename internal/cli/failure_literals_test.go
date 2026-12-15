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
		bindings emissionBindings
	}
	packages := map[string]*packageInfo{}
	files := make(map[string]*ast.File, len(sources))

	for path, content := range sources {
		file, err := parser.ParseFile(token.NewFileSet(), path, content, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files[path] = file
		dir := filepath.Dir(path)
		if packages[dir] == nil {
			packages[dir] = &packageInfo{
				bindings: emissionBindings{
					values:    map[emissionSymbol][]ast.Expr{},
					constants: map[string]emissionSymbol{},
					funcs:     map[string]*ast.FuncDecl{},
					methods:   map[string][]*ast.FuncDecl{},
					visiting:  map[emissionSymbol]bool{},
				},
			}
		}
		pkg := packages[dir]
		pkg.bindings.collect(file)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if fn.Recv == nil {
				pkg.bindings.funcs[fn.Name.Name] = fn
			} else {
				methods := pkg.bindings.methods
				methods[fn.Name.Name] = append(methods[fn.Name.Name], fn)
			}
		}
		for name, object := range file.Scope.Objects {
			if object.Kind == ast.Con {
				pkg.bindings.constants[name] = emissionSymbol{object.Decl.(*ast.ValueSpec), name}
			}
		}
	}
	for _, pkg := range packages {
		pkg.bindings.bindCalls()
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
			for _, code := range pkg.bindings.codes(expr) {
				counts[code]++
			}
		}
		for n := range ast.Preorder(file) {
			switch node := n.(type) {
			case *ast.CallExpr:
				pkg.bindings.each(node.Fun, func(fun ast.Expr) {
					name := emissionOutputMember(fun, outputName, unqualifiedOutput)
					if strings.HasPrefix(name, "New") && strings.HasSuffix(name, "Error") && len(node.Args) > 0 {
						count(node.Args[0])
					}
				})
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

// A single declaration can introduce several names. Its node also distinguishes
// shadowed locals and files parsed with independent token positions.
type emissionSymbol struct {
	decl ast.Node
	name string
}

func (b *emissionBindings) symbol(id *ast.Ident) emissionSymbol {
	if id.Obj == nil {
		return b.constants[id.Name]
	}
	decl, _ := id.Obj.Decl.(ast.Node)
	return emissionSymbol{decl, id.Name}
}

// Follow every possible assignment to a declaration, including conditional
// writes. Only values that reach a failure code position are checked.
type emissionBindings struct {
	values    map[emissionSymbol][]ast.Expr
	constants map[string]emissionSymbol
	funcs     map[string]*ast.FuncDecl
	methods   map[string][]*ast.FuncDecl
	calls     []*ast.CallExpr
	visiting  map[emissionSymbol]bool
}

func (b *emissionBindings) bind(id *ast.Ident, value ast.Expr) {
	if id != nil && id.Obj != nil {
		symbol := b.symbol(id)
		b.values[symbol] = append(b.values[symbol], value)
	}
}

func (b *emissionBindings) collect(file *ast.File) {
	for node := range ast.Preorder(file) {
		switch n := node.(type) {
		case *ast.GenDecl:
			if n.Tok != token.CONST && n.Tok != token.VAR {
				continue
			}
			var values []ast.Expr
			for _, spec := range n.Specs {
				v := spec.(*ast.ValueSpec)
				// Grouped constants can inherit the preceding initializer.
				if n.Tok != token.CONST || len(v.Values) > 0 {
					values = v.Values
				}
				if len(v.Names) == len(values) {
					for i, id := range v.Names {
						b.bind(id, values[i])
					}
				}
			}
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i, lhs := range n.Lhs {
					id, _ := ast.Unparen(lhs).(*ast.Ident)
					b.bind(id, n.Rhs[i])
				}
			}
		case *ast.CallExpr:
			b.calls = append(b.calls, n)
		}
	}
}

// bindCalls resolves arguments passed to closures and same-package named
// helpers after every file in the package has been collected. Parameter names
// do not matter: only values that actually reach a failure-code position are
// counted later.
func (b *emissionBindings) bindCalls() {
	bindParams := func(params *ast.FieldList, args []ast.Expr) {
		if params == nil {
			return
		}
		pos := 0
		for _, field := range params.List {
			if len(field.Names) == 0 {
				pos++
				continue
			}
			for _, id := range field.Names {
				if pos < len(args) {
					b.bind(id, args[pos])
				}
				pos++
			}
		}
	}
	for _, call := range b.calls {
		b.each(call.Fun, func(fun ast.Expr) {
			switch target := fun.(type) {
			case *ast.FuncLit:
				bindParams(target.Type.Params, call.Args)
			case *ast.SelectorExpr:
				// The syntax-only scan covers all build tags. Conservatively
				// follow each same-package method with this selector name.
				for _, method := range b.methods[target.Sel.Name] {
					bindParams(method.Type.Params, call.Args)
				}
			case *ast.Ident:
				if fn := b.funcs[target.Name]; fn != nil {
					bindParams(fn.Type.Params, call.Args)
				}
			}
		})
	}
}

func (b *emissionBindings) each(expr ast.Expr, visit func(ast.Expr)) {
	expr = ast.Unparen(expr)
	if id, ok := expr.(*ast.Ident); ok {
		obj := b.symbol(id)
		if b.visiting[obj] {
			return
		}
		if values := b.values[obj]; len(values) > 0 {
			b.visiting[obj] = true
			for _, value := range values {
				b.each(value, visit)
			}
			delete(b.visiting, obj)
			return
		}
	}
	visit(expr)
}

func (b *emissionBindings) codes(expr ast.Expr) []string {
	var codes []string
	b.each(expr, func(value ast.Expr) {
		switch v := value.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				code, _ := strconv.Unquote(v.Value)
				codes = append(codes, code)
			}
		case *ast.BinaryExpr:
			if v.Op == token.ADD {
				left, right := b.codes(v.X), b.codes(v.Y)
				for _, prefix := range left {
					for _, suffix := range right {
						codes = append(codes, prefix+suffix)
					}
				}
			}
		}
	})
	return codes
}

func TestFailureLiteralGuardRejectsIndirectCodes(t *testing.T) {
	const source = `package sample
import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
func emit(bad bool) { %s }`
	for _, tc := range []struct{ code, body string }{
		{"VARIABLE_PORT", `errCode := "VARIABLE_PORT"; _ = output.NewUsageError(errCode, "", "")`},
		{"DECLARED_PORT", `var errCode = "DECLARED_PORT"; _ = output.Failure{Code: errCode}`},
		{"ASSIGNED_PORT", `errCode := "INVALID_USAGE"; if bad { errCode = "ASSIGNED_PORT" }; _ = output.Failure{Code: errCode}`},
		{"ALIAS_PORT", `fail := output.NewUsageError; _ = fail("ALIAS_PORT", "", "")`},
		{"CLOSURE_PORT", `fail := func(code string) error { return output.NewUsageError(code, "", "") }; _ = fail("CLOSURE_PORT")`},
		{"FORWARDED_PORT", `fail := func(msg, reason string) error { return output.NewUsageError(reason, msg, "") }; _ = fail("message", "FORWARDED_PORT")`},
	} {
		t.Run(tc.code, func(t *testing.T) {
			counts := countEmissionSites(t, map[string]string{"sample.go": fmt.Sprintf(source, tc.body)})
			if counts[tc.code] == 0 || checkFailureLiteral(tc.code) == nil {
				t.Fatalf("guard missed unregistered %s: %v", tc.code, counts)
			}
			if counts["message"] != 0 {
				t.Fatalf("counted a message as a code: %v", counts)
			}
		})
	}
	t.Run("NAMED_HELPER_ARBITRARY_PARAM", func(t *testing.T) {
		counts := countEmissionSites(t, map[string]string{
			"dir/helper.go": `package sample
import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
func validateIDs(ids []string, errCode, msg string) error {
	return output.NewUsageError(errCode, msg, "")
}`,
			"dir/caller.go": `package sample
func emit() {
	_ = validateIDs(nil, "EMPTY_INSTANCE_IN_BATCH", "message")
	alias := validateIDs
	_ = alias(nil, "ALIASED_HELPER_CODE", "message")
}`,
		})
		for _, code := range []string{"EMPTY_INSTANCE_IN_BATCH", "ALIASED_HELPER_CODE"} {
			if counts[code] == 0 || checkFailureLiteral(code) == nil {
				t.Fatalf("guard missed unregistered %s: %v", code, counts)
			}
		}
		if counts["message"] != 0 {
			t.Fatalf("counted a message as a code: %v", counts)
		}
	})
}

func TestFailureLiteralGuardRejectsMethodCodes(t *testing.T) {
	counts := countEmissionSites(t, map[string]string{
		"dir/helper.go": `package sample
import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
type service struct{}
func (s *service) helper(code string) error {
	return output.NewNotFoundError(code, "missing", "")
}`,
		"dir/caller.go": `package sample
func emit(s *service) {
	_ = s.helper("UNREGISTERED_CODE")
	alias := s.helper
	_ = alias("ALIASED_METHOD_CODE")
}`,
	})
	for _, code := range []string{"UNREGISTERED_CODE", "ALIASED_METHOD_CODE"} {
		if counts[code] == 0 || checkFailureLiteral(code) == nil {
			t.Fatalf("guard missed unregistered %s: %v", code, counts)
		}
	}
}
