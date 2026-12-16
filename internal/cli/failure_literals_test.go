package cli

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

const cliModule = "github.com/TencentCloudAgentRuntime/ags-cli"

// The only dynamic code source is the original SDK code. ClassifyCloudError
// records its provenance for strict checks. Its translations are still audited.
var sdkPassthrough = codeSource{
	cliModule + "/internal/client.ClassifyCloudError",
	"(*github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors.TencentCloudSDKError).GetCode",
}

type codeSource struct{ caller, callee string }

func TestFailureLiteralsRegistered(t *testing.T) {
	// Type-check a complementary build, including the strict-only startup code.
	// A new build constraint must never silently remove a file from this guard.
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	covered := map[string]bool{}
	var ignored []string
	for _, target := range []string{"", other} {
		audit := auditFailureCodes(t, "../..", target, []codeSource{sdkPassthrough})
		for _, err := range audit.errors {
			t.Error(err)
		}
		for _, code := range []string{"INVALID_USAGE", "TUNNEL_START_FAILED", "WAIT_TIMEOUT", "ACP_UNAVAILABLE"} {
			if audit.counts[code] == 0 {
				t.Errorf("no production emitter found for %s", code)
			}
		}
		ignored = append(ignored, audit.ignored...)
		for _, file := range audit.files {
			covered[file] = true
		}
	}
	for _, file := range ignored {
		if !covered[file] && strings.HasSuffix(file, ".go") && !strings.HasSuffix(file, "_test.go") {
			t.Errorf("failure code audit missed build-constrained file %s", file)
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

// Use one type universe for the entire module. In particular, imports and
// methods in different packages must refer to the same objects.
func auditFailureCodes(t *testing.T, dir, target string, allow []codeSource) *failureAudit {
	t.Helper()
	// Load dependency source too, so the guard does not depend on x/tools
	// decoding export data from a newer Go compiler.
	cfg := &packages.Config{Dir: dir, Mode: packages.LoadAllSyntax, Fset: token.NewFileSet(), Env: append(os.Environ(), "GOWORK=off")}
	if target != "" {
		cfg.Env = append(cfg.Env, "GOOS="+target, "GOARCH=amd64", "CGO_ENABLED=0")
		cfg.BuildFlags = []string{"-tags=agr_strict_failures"}
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		t.Fatal(err)
	}
	a := &failureAudit{
		fset: cfg.Fset, counts: map[string]int{}, allowed: map[codeSource]bool{},
		writes: map[*types.Var][]codeExpr{}, unsafe: map[*types.Var]bool{},
		params: map[*types.Var]codeParam{}, uses: map[types.Object][]funcUse{},
		concreteTypes: map[types.Type]bool{},
		visited:       map[codeParam]bool{}, resolved: map[*types.Var]bool{},
	}
	for _, src := range allow {
		a.allowed[src] = false
	}
	for _, p := range pkgs {
		if len(p.Errors) > 0 || p.IllTyped {
			t.Fatalf("load %s: %v", p.PkgPath, p.Errors)
		}
		if p.PkgPath == cliModule+"/internal/output" {
			a.failure = p.Types.Scope().Lookup("Failure").Type()
			st := a.failure.Underlying().(*types.Struct)
			for i := 0; i < st.NumFields(); i++ {
				f := st.Field(i)
				if f.Name() == "Code" {
					a.field = f
					a.index = i
				}
			}
		}
	}
	if a.field == nil {
		t.Fatal("missing output.Failure.Code")
	}
	for _, p := range pkgs {
		a.collectConcreteTypes(p)
		a.files = append(a.files, p.GoFiles...)
		a.ignored = append(a.ignored, p.IgnoredFiles...)
		for _, file := range p.Syntax {
			a.indexFile(p.TypesInfo, file)
		}
	}
	// Starting at the field itself discovers every constructor (including new
	// ones), then follows only parameters that actually feed that field.
	for _, expr := range a.sinks {
		a.resolve(expr)
	}
	for src, used := range a.allowed {
		if !used {
			a.errors = append(a.errors, fmt.Errorf("stale failure code exception: %v", src))
		}
	}
	return a
}

type codeExpr struct {
	ast.Expr
	info   *types.Info
	caller *types.Func
}

type codeParam struct {
	fn    types.Object // function, synthetic closure, or local function alias
	index int
}

type funcUse struct {
	codeExpr
	parent ast.Node
	offset int // explicit receiver in a method expression
}

type failureAudit struct {
	fset           *token.FileSet
	failure        types.Type
	field          *types.Var
	index          int
	files, ignored []string
	concreteTypes  map[types.Type]bool
	sinks          []codeExpr
	writes         map[*types.Var][]codeExpr
	unsafe         map[*types.Var]bool
	params         map[*types.Var]codeParam
	uses           map[types.Object][]funcUse
	visited        map[codeParam]bool
	resolved       map[*types.Var]bool
	allowed        map[codeSource]bool
	counts         map[string]int
	errors         []error
}

// A method can be promoted by a named wrapper or by an anonymous struct
// used only in an expression. Keep instantiations, and test both method sets
// of each base type when resolving interface calls.
func (a *failureAudit) collectConcreteTypes(pkg *packages.Package) {
	add := func(t types.Type) {
		t = types.Unalias(t)
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		switch t.(type) {
		case *types.Named, *types.Struct:
			if !types.IsInterface(t) {
				a.concreteTypes[t] = true
			}
		}
	}
	scope := pkg.Types.Scope()
	for _, name := range scope.Names() {
		add(scope.Lookup(name).Type())
	}
	for _, obj := range pkg.TypesInfo.Defs {
		if obj != nil {
			add(obj.Type())
		}
	}
	for _, tv := range pkg.TypesInfo.Types {
		add(tv.Type)
	}
}

func (a *failureAudit) reject(n ast.Node) {
	a.errors = append(a.errors, fmt.Errorf("%s: failure code not statically resolvable", a.fset.Position(n.Pos())))
}

func (a *failureAudit) indexFile(info *types.Info, file *ast.File) {
	ast.PreorderStack(file, nil, func(n ast.Node, stack []ast.Node) bool {
		at := func(e ast.Expr) codeExpr {
			var caller *types.Func
			if len(stack) > 1 {
				if decl, ok := stack[1].(*ast.FuncDecl); ok {
					caller, _ = info.Defs[decl.Name].(*types.Func)
				}
			}
			return codeExpr{e, info, caller}
		}
		switch x := n.(type) {
		case *ast.FuncDecl:
			a.parameters(info.Defs[x.Name].(*types.Func))
		case *ast.FuncLit:
			fn := types.NewFunc(x.Pos(), nil, "closure", info.TypeOf(x).(*types.Signature))
			a.parameters(fn)
			a.reference(fn, at(x), stack)
		case *ast.Ident:
			switch obj := info.Uses[x].(type) {
			case *types.Func:
				a.reference(obj.Origin(), at(x), stack)
			case *types.Var:
				if _, ok := obj.Type().Underlying().(*types.Signature); ok {
					a.reference(obj, at(x), stack)
				}
			}
		case *ast.CompositeLit:
			typ := info.TypeOf(x)
			if ptr, ok := typ.(*types.Pointer); ok {
				typ = ptr.Elem()
			}
			if types.Identical(typ, a.failure) || types.Identical(typ.Underlying(), a.failure.Underlying()) {
				for i, e := range x.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if kv.Key.(*ast.Ident).Name == a.field.Name() {
							a.sinks = append(a.sinks, at(kv.Value))
						}
					} else if i == a.index {
						a.sinks = append(a.sinks, at(e))
					}
				}
			}
		case *ast.ValueSpec:
			for i, id := range x.Names {
				if _, ok := info.Defs[id].(*types.Var); ok {
					a.write(at(id), i, len(x.Names), x.Values)
				}
			}
		case *ast.AssignStmt:
			for i, lhs := range x.Lhs {
				rhs := x.Rhs
				if x.Tok != token.ASSIGN && x.Tok != token.DEFINE {
					rhs = nil
				}
				a.write(at(ast.Unparen(lhs)), i, len(x.Lhs), rhs)
			}
		case *ast.RangeStmt:
			for _, e := range []ast.Expr{x.Key, x.Value} {
				if e != nil {
					a.write(at(ast.Unparen(e)), 0, 1, nil)
				}
			}
		case *ast.UnaryExpr:
			if x.Op == token.AND {
				a.write(at(ast.Unparen(x.X)), 0, 1, nil)
			}
		}
		return true
	})
}

func (a *failureAudit) write(lhs codeExpr, i, n int, rhs []ast.Expr) {
	value := lhs
	if len(rhs) == n {
		value.Expr = rhs[i]
	}
	switch x := lhs.Expr.(type) {
	case *ast.Ident:
		if v, ok := lhs.info.ObjectOf(x).(*types.Var); ok {
			if len(rhs) != n {
				a.unsafe[v] = true
			} else {
				a.writes[v] = append(a.writes[v], value)
			}
		}
	case *ast.SelectorExpr:
		if s := lhs.info.Selections[x]; s != nil && s.Obj() == a.field {
			if len(rhs) != n {
				a.reject(x)
			} else {
				a.sinks = append(a.sinks, value)
			}
		}
	}
}

func (a *failureAudit) parameters(fn *types.Func) {
	params := fn.Signature().Params()
	for i := 0; i < params.Len(); i++ {
		v := params.At(i)
		a.params[v] = codeParam{fn, i}
	}
}

// Record how each function value is consumed. Reject escapes of code-taking
// functions instead of losing the connection to an indirect call.
func (a *failureAudit) reference(obj types.Object, e codeExpr, stack []ast.Node) {
	offset := 0
	for _, n := range slices.Backward(stack) {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if x.Sel == e.Expr {
				if s := e.info.Selections[x]; s != nil && s.Kind() == types.MethodExpr {
					offset = 1
				}
				e.Expr = x
				continue
			}
		case *ast.ParenExpr:
			e.Expr = x
			continue
		case *ast.IndexExpr:
			if x.X == e.Expr {
				e.Expr = x
				continue
			}
		case *ast.IndexListExpr:
			if x.X == e.Expr {
				e.Expr = x
				continue
			}
		}
		a.uses[obj] = append(a.uses[obj], funcUse{e, n, offset})
		return
	}
}

func (a *failureAudit) implements(fn, method *types.Func, iface *types.Interface) bool {
	matches := func(t types.Type) bool {
		impl, _, _ := types.LookupFieldOrMethod(t, true, method.Pkg(), method.Name())
		// An instantiated method has its own object, just as at a direct call.
		f, ok := impl.(*types.Func)
		return ok && f.Origin() == fn && (types.Implements(t, iface) || types.Implements(types.NewPointer(t), iface))
	}
	if matches(fn.Signature().Recv().Type()) {
		return true
	}
	for t := range a.concreteTypes {
		if matches(t) {
			return true
		}
	}
	return false
}

func (a *failureAudit) follow(p codeParam) {
	if a.visited[p] {
		return
	}
	a.visited[p] = true
	// An interface call selects a different *types.Func. Follow the matching
	// interface slot for direct and promoted implementations.
	if fn, ok := p.fn.(*types.Func); ok && fn.Signature().Recv() != nil {
		for obj := range a.uses {
			method, ok := obj.(*types.Func)
			if !ok || method.Name() != fn.Name() || method.Signature().Recv() == nil {
				continue
			}
			iface, ok := method.Signature().Recv().Type().Underlying().(*types.Interface)
			if ok && a.implements(fn, method, iface) {
				a.follow(codeParam{method, p.index})
			}
		}
	}
	for _, u := range a.uses[p.fn] {
		i := p.index + u.offset
		var alias ast.Expr
		switch x := u.parent.(type) {
		case *ast.CallExpr:
			if x.Fun == u.Expr && i < len(x.Args) {
				a.resolve(codeExpr{x.Args[i], u.info, u.caller})
				continue
			}
		case *ast.AssignStmt:
			if j := slices.Index(x.Rhs, u.Expr); j >= 0 && len(x.Lhs) == len(x.Rhs) {
				alias = x.Lhs[j]
			}
		case *ast.ValueSpec:
			if j := slices.Index(x.Values, u.Expr); j >= 0 && len(x.Names) == len(x.Values) {
				alias = x.Names[j]
			}
		}
		if id, ok := alias.(*ast.Ident); ok {
			if v, ok := u.info.ObjectOf(id).(*types.Var); ok && local(v) && !a.unsafe[v] && len(a.writes[v]) == 1 {
				a.follow(codeParam{v, i})
				continue
			}
		}
		a.reject(u)
	}
}

func local(v *types.Var) bool { return v.Pkg() != nil && v.Parent() != v.Pkg().Scope() }

func (a *failureAudit) resolve(e codeExpr) {
	e.Expr = ast.Unparen(e.Expr)
	if v := e.info.Types[e.Expr].Value; v != nil && v.Kind() == constant.String {
		code := constant.StringVal(v)
		a.counts[code]++
		if err := checkFailureLiteral(code); err != nil {
			a.errors = append(a.errors, fmt.Errorf("%s: %w", a.fset.Position(e.Pos()), err))
		}
		return
	}
	if id, ok := e.Expr.(*ast.Ident); ok {
		if v, ok := e.info.ObjectOf(id).(*types.Var); ok && local(v) && !a.unsafe[v] {
			if done, seen := a.resolved[v]; seen {
				if !done {
					a.reject(e)
				}
				return
			}
			a.resolved[v] = false
			param, isParam := a.params[v]
			if isParam {
				a.follow(param)
			}
			if !isParam && len(a.writes[v]) == 0 {
				a.reject(e)
			}
			for _, w := range a.writes[v] {
				a.resolve(w)
			}
			a.resolved[v] = true
			return
		}
	}
	if call, ok := e.Expr.(*ast.CallExpr); ok && e.caller != nil {
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if fn, ok := e.info.ObjectOf(sel.Sel).(*types.Func); ok {
				src := codeSource{e.caller.FullName(), fn.FullName()}
				if _, allowed := a.allowed[src]; allowed {
					a.allowed[src] = true
					return
				}
			}
		}
	}
	a.reject(e)
}

func fixtureAudit(t *testing.T, sources map[string]string, allow ...codeSource) *failureAudit {
	t.Helper()
	dir := t.TempDir()
	sources["go.mod"] = "module " + cliModule + "\n\ngo 1.25.0\n"
	sources["internal/output/output.go"] = `package output
 type Failure struct{ sdkCode string; Code string }
 type CLIError struct{}
 func (*CLIError) Error() string { return "" }
 func NewCLIError(f *Failure) *CLIError { return &CLIError{} }
 func NewUsageError(code,msg,hint string) *CLIError { return NewCLIError(&Failure{Code:code}) }
 func NewAuthError(code,msg,hint string) *CLIError { return NewUsageError(code,msg,hint) }
 const ProbeCode = "UNREGISTERED"
 const Suffix = "REGISTERED"
 `
	for name, src := range sources {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return auditFailureCodes(t, dir, "", allow)
}

func TestFailureCodeAudit(t *testing.T) {
	const outputPath = cliModule + "/internal/output"
	const helper = `package helper
 import out "` + outputPath + `"
 func Forward(msg,code string) { out.NewUsageError(code,msg,"") }
 type Service struct{}
 func (*Service) Send(msg,code string) { Forward(msg,code) }
 `
	const unregistered = `unregistered CLI failure "UNREGISTERED"`
	const unresolved = "failure code not statically resolvable"
	for _, tc := range []struct{ name, body, want string }{
		{"literal", `out.NewUsageError("UNREGISTERED","","")`, unregistered},
		{"cross package", `output.NewUsageError(output.ProbeCode,"","")`, unregistered},
		{"import alias", `out.NewUsageError(out.ProbeCode,"","")`, unregistered},
		{"local constant", `const c=out.ProbeCode; out.NewUsageError(c,"","")`, unregistered},
		{"dot import", `NewUsageError(ProbeCode,"","")`, unregistered},
		{"typed conversion", `type Code string; const c Code=out.ProbeCode; out.NewUsageError(string(c),"","")`, unregistered},
		{"concatenation", `out.NewUsageError("UN"+out.ProbeCode[2:],"","")`, unresolved},
		{"constant concatenation", `out.NewUsageError("UN"+out.Suffix,"","")`, unregistered},
		{"cross package forwarding", `helper.Forward("message",out.ProbeCode)`, unregistered},
		{"closure", `fail:=func(msg,reason string){ c:=reason;helper.Forward(msg,c) };fail("message",out.ProbeCode)`, unregistered},
		{"captured variable", `code:="INVALID_USAGE";func(){code=out.ProbeCode}(); _=out.Failure{Code:code}`, unregistered},
		{"constructor alias", `fail:=out.NewUsageError;fail(out.ProbeCode,"","")`, unregistered},
		{"helper alias", `fail:=helper.Forward;fail("message",out.ProbeCode)`, unregistered},
		{"method", `s:=new(helper.Service);s.Send("message",out.ProbeCode)`, unregistered},
		{"method alias", `fail:=new(helper.Service).Send;fail("message",out.ProbeCode)`, unregistered},
		{"interface dispatch", `var s interface{Send(string,string)}=new(helper.Service);s.Send("message",out.ProbeCode)`, unregistered},
		{"method expression", `(*helper.Service).Send(nil,"message",out.ProbeCode)`, unregistered},
		{"package var", `out.NewUsageError(global,"","")`, unresolved},
		{"struct field", `out.NewUsageError(data.Code,"","")`, unresolved},
		{"function return", `out.NewUsageError(dynamic(),"","")`, unresolved},
		{"map lookup", `out.NewUsageError(m["code"],"","")`, unresolved},
		{"implicit zero", `var c string; if ok {c="INVALID_USAGE"}; out.NewUsageError(c,"","")`, unresolved},
		{"address taken", `code:="INVALID_USAGE"; _=&code;out.NewUsageError(code,"","")`, unresolved},
		{"dynamic assignment", `code:="INVALID_USAGE"; if ok {code=dynamic()}; var f out.Failure; f.Code=code`, unresolved},
		{"escaped constructor", `f:=[]func(string,string,string)*out.CLIError{out.NewUsageError};f[0](global,"","")`, unresolved},
		{"defined failure", `type F out.Failure; _=out.Failure(F{Code:"PR211_DEFINED"})`, `unregistered CLI failure "PR211_DEFINED"`},
		{"unrelated field", `data.Code=dynamic(); _=struct{Code string}{Code:global}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			alias := "out"
			switch tc.name {
			case "dot import":
				alias = "."
			case "cross package":
				alias = ""
			case "unrelated field":
				alias = "_"
			}
			src := fmt.Sprintf(`package sample
 import %s "%s"
 import "%s/helper"
 var global="INVALID_USAGE"
 func dynamic()string{return global}
 func emit(ok bool,data struct{Code string},m map[string]string){
 _=helper.Service{}
 %s
 }
 `, alias, outputPath, cliModule, tc.body)
			audit := fixtureAudit(t, map[string]string{"sample.go": src, "helper/helper.go": helper})
			if tc.want == "" && len(audit.errors) == 0 {
				return
			}
			if tc.want == "" || len(audit.errors) != 1 || !strings.Contains(audit.errors[0].Error(), tc.want) {
				t.Fatalf("got %v, want %q", audit.errors, tc.want)
			}
		})
	}
}

func TestFailureCodeAuditPositionalLiteralAndStaleException(t *testing.T) {
	a := fixtureAudit(t, map[string]string{"internal/output/extra.go": `package output
 var f=Failure{"ignored",ProbeCode}`}, sdkPassthrough)
	if len(a.errors) != 2 || a.counts["UNREGISTERED"] != 1 || !strings.Contains(a.errors[1].Error(), "stale failure code exception") {
		t.Fatalf("audit errors: %v", a.errors)
	}
}

func TestFailureCodeAuditPromotedMethods(t *testing.T) {
	// Isolate each implementer. A second wrapper in the same package could
	// otherwise make the interface reachable and mask a missed promotion.
	for _, tc := range []struct{ name, declarations, value string }{
		{"embedded", `type wrapper struct{ base }
func (wrapper) Other() {}`, "wrapper{}"},
		{"embedded pointer", `type ptrWrapper struct{ *base }
func (ptrWrapper) Other() {}`, "ptrWrapper{}"},
		{"pointer receiver", `type wrapper struct{ base }
func (*wrapper) Other() {}`, "&wrapper{}"},
		{"multiple levels", `type wrapper struct{ base }
type outer struct{ wrapper }
func (outer) Other() {}`, "outer{}"},
		{"anonymous", `type extra struct{}
func (extra) Other() {}`, "struct{ base; extra }{}"},
		{"instantiated", `type extra[T any] struct{}
func (extra[T]) Other() {}`, "struct{ base; extra[int] }{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := fmt.Sprintf(`package sample
import "%s/internal/output"
type base struct{}
func (base) Emit(code string) error { return output.NewUsageError(code, "", "") }
%s
type emitter interface { Emit(string) error; Other() }
func probe() error { var e emitter = %s; return e.Emit("PR211_EMBEDDED") }
`, cliModule, tc.declarations, tc.value)
			a := fixtureAudit(t, map[string]string{"sample.go": src})
			if len(a.errors) != 1 || !strings.Contains(a.errors[0].Error(), `unregistered CLI failure "PR211_EMBEDDED"`) {
				t.Fatalf("audit errors: %v", a.errors)
			}
		})
	}
}

func TestFailureCodeAuditInstantiatedMethod(t *testing.T) {
	src := `package sample
import "` + cliModule + `/internal/output"
type base[T any] struct{}
func (base[T]) Emit(code string) error { return output.NewUsageError(code, "", "") }
type wrapper[T any] struct{ base[T] }
func (wrapper[T]) Other(T) {}
type emitter interface { Emit(string) error; Other(int) }
func probe() error { return emitter(wrapper[int]{}).Emit("PR211_GENERIC") }
`
	a := fixtureAudit(t, map[string]string{"sample.go": src})
	if len(a.errors) != 1 || !strings.Contains(a.errors[0].Error(), `unregistered CLI failure "PR211_GENERIC"`) {
		t.Fatalf("audit errors: %v", a.errors)
	}
}
