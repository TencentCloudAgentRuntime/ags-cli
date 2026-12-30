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

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
)

const cliModule = "github.com/TencentCloudAgentRuntime/ags-cli"

// The only dynamic code source is the original SDK code. ClassifyCloudErrorWithConfig
// records its provenance for strict checks. Its translations are still audited.
var sdkPassthrough = codeSource{
	cliModule + "/internal/client.ClassifyCloudErrorWithConfig",
	"(*github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors.TencentCloudSDKError).GetCode",
}

type codeSource struct{ caller, callee string }

func TestFailureLiteralsRegistered(t *testing.T) {
	// The complementary build covers strict startup and offline update checks.
	// A new build constraint must never silently remove a file from this guard.
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	covered := map[string]bool{}
	var ignored []string
	for _, target := range []string{"", other} {
		audit := auditFailureCodes(t, "../..", target, []codeSource{sdkPassthrough}, true)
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

func TestCloudCodesRequireSDKProvenance(t *testing.T) {
	for _, code := range []string{"FailedOperation.ContainerStart", "LimitExceeded.CPU", "ResourceInsufficient.SubnetIP"} {
		if err := checkFailureLiteral(code); err == nil {
			t.Errorf("accepted %s as a CLI failure literal", code)
		}
	}
}

func checkFailureLiteral(code string) error {
	if _, ok := failure.LookupEmittable(failure.Code(code)); !ok {
		return fmt.Errorf("unregistered CLI failure %q", code)
	}
	data := explainCodeData(code)
	if data.Kind == "" || data.ExitCode == 0 || data.Meaning == "" || len(data.Fix) == 0 || strings.Contains(data.Meaning, "not registered") {
		return fmt.Errorf("incomplete explanation for %q", code)
	}
	return nil
}

// Use one type universe for the entire module. In particular, imports and
// methods in different packages must refer to the same objects.
func auditFailureCodes(t *testing.T, dir, target string, allow []codeSource, forbidLegacy bool) *failureAudit {
	t.Helper()
	// Load dependency source too, so the guard does not depend on x/tools
	// decoding export data from a newer Go compiler.
	cfg := &packages.Config{Dir: dir, Mode: packages.LoadAllSyntax, Fset: token.NewFileSet(), Env: append(os.Environ(), "GOWORK=off")}
	if target != "" {
		cfg.Env = append(cfg.Env, "GOOS="+target, "GOARCH=amd64", "CGO_ENABLED=0")
		cfg.BuildFlags = []string{"-tags=agr_strict_failures,agr_update_test"}
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		t.Fatal(err)
	}
	a := &failureAudit{
		forbidLegacy: forbidLegacy,
		fset:         cfg.Fset, counts: map[string]int{}, allowed: map[codeSource]bool{},
		writes: map[*types.Var][]codeExpr{}, unsafe: map[*types.Var]bool{},
		params: map[*types.Var]codeParam{}, uses: map[types.Object][]funcUse{},
		seenTypes:          map[types.Type]bool{},
		concreteTypes:      map[types.Type]bool{},
		instantiatedIfaces: map[*types.TypeName][]*types.Interface{},
		instances:          map[types.Object][][]types.Type{},
		genericUses:        map[types.Object][]genericUse{},
		visited:            map[traceKey[codeParam]]bool{},
		resolved:           map[traceKey[*types.Var]]bool{},
	}
	for _, src := range allow {
		a.allowed[src] = false
	}
	for _, p := range pkgs {
		if len(p.Errors) > 0 || p.IllTyped {
			t.Fatalf("load %s: %v", p.PkgPath, p.Errors)
		}
		if p.PkgPath == cliModule+"/internal/failure" {
			a.codeType = p.Types.Scope().Lookup("Code").Type()
		}
		if p.PkgPath == cliModule+"/internal/output" {
			scope := p.Types.Scope()
			a.typedConstructors = map[*types.Func]bool{
				scope.Lookup("NewFailure").(*types.Func):       true,
				scope.Lookup("NewError").(*types.Func):         true,
				scope.Lookup("NewErrorWithKind").(*types.Func): true,
			}
			a.failure = scope.Lookup("Failure").Type()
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
		a.collectDispatchTypes(p)
		a.files = append(a.files, p.GoFiles...)
		a.ignored = append(a.ignored, p.IgnoredFiles...)
		for _, file := range p.Syntax {
			a.indexFile(p.TypesInfo, file)
		}
	}
	a.propagateInstances()
	// Starting at the field itself discovers every constructor (including new
	// ones), then follows only parameters that actually feed that field.
	for _, expr := range a.sinks {
		a.resolve(expr, true)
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

// A raw Failure and a typed constructor may share the same upstream value.
// Auditing one path must never suppress the other.
type traceKey[T comparable] struct {
	target   T
	allowSDK bool
}

type funcUse struct {
	codeExpr
	followed map[traceKey[int]]bool // several implementations can reach the same interface call
	parent   ast.Node
	offset   int // explicit receiver in a method expression
}

type failureAudit struct {
	forbidLegacy       bool
	fset               *token.FileSet
	failure            types.Type
	codeType           types.Type
	typedConstructors  map[*types.Func]bool
	field              *types.Var
	index              int
	files, ignored     []string
	seenTypes          map[types.Type]bool
	concreteTypes      map[types.Type]bool
	instantiatedIfaces map[*types.TypeName][]*types.Interface
	instances          map[types.Object][][]types.Type
	genericUses        map[types.Object][]genericUse
	pending            []genericUse
	sinks              []codeExpr
	writes             map[*types.Var][]codeExpr
	unsafe             map[*types.Var]bool
	params             map[*types.Var]codeParam
	uses               map[types.Object][]funcUse
	visited            map[traceKey[codeParam]]bool
	resolved           map[traceKey[*types.Var]]bool
	allowed            map[codeSource]bool
	counts             map[string]int
	errors             []error
}

// Visit the types that make up t. Named types are defined by their arguments
// for substitution purposes. Dispatch collection also visits their definitions.
func visitTypeParts(t types.Type, visit func(types.Type)) {
	switch t := t.(type) {
	case *types.Named:
		for arg := range t.TypeArgs().Types() {
			visit(arg)
		}
	case *types.Pointer:
		visit(t.Elem())
	case *types.Slice:
		visit(t.Elem())
	case *types.Array:
		visit(t.Elem())
	case *types.Chan:
		visit(t.Elem())
	case *types.Map:
		visit(t.Key())
		visit(t.Elem())
	case *types.Struct:
		for field := range t.Fields() {
			visit(field.Type())
		}
	case *types.Signature:
		if recv := t.Recv(); recv != nil {
			visit(recv.Type())
		}
		for param := range t.Params().Variables() {
			visit(param.Type())
		}
		for result := range t.Results().Variables() {
			visit(result.Type())
		}
	case *types.Interface:
		for embedded := range t.EmbeddedTypes() {
			visit(embedded)
		}
		for method := range t.ExplicitMethods() {
			visit(method.Signature())
		}
	}
}

func hasTypeParam(t types.Type) bool {
	seen := make(map[types.Type]bool)
	found := false
	var visit func(types.Type)
	visit = func(t types.Type) {
		t = types.Unalias(t)
		if found || seen[t] {
			return
		}
		seen[t] = true
		if _, ok := t.(*types.TypeParam); ok {
			found = true
			return
		}
		visitTypeParts(t, visit)
	}
	visit(t)
	return found
}

// Named types stop recursion at their type arguments. Interface methods omit
// their implicit receiver, which points back to the containing interface.
func substituteType(t types.Type, bindings map[*types.TypeParam]types.Type) types.Type {
	sub := func(t types.Type) types.Type { return substituteType(t, bindings) }
	switch x := types.Unalias(t).(type) {
	case *types.TypeParam:
		if bound := bindings[x]; bound != nil {
			return bound
		}
	case *types.Pointer:
		return types.NewPointer(sub(x.Elem()))
	case *types.Slice:
		return types.NewSlice(sub(x.Elem()))
	case *types.Array:
		return types.NewArray(sub(x.Elem()), x.Len())
	case *types.Map:
		return types.NewMap(sub(x.Key()), sub(x.Elem()))
	case *types.Chan:
		return types.NewChan(x.Dir(), sub(x.Elem()))
	case *types.Named:
		if x.TypeArgs().Len() > 0 {
			args := slices.Collect(x.TypeArgs().Types())
			for i, arg := range args {
				args[i] = sub(arg)
			}
			if inst, err := types.Instantiate(nil, x.Origin(), args, false); err == nil {
				return inst
			}
		}
	case *types.Tuple:
		var vars []*types.Var
		for v := range x.Variables() {
			vars = append(vars, types.NewVar(v.Pos(), v.Pkg(), v.Name(), sub(v.Type())))
		}
		return types.NewTuple(vars...)
	case *types.Signature:
		return types.NewSignatureType(nil, nil, nil, sub(x.Params()).(*types.Tuple), sub(x.Results()).(*types.Tuple), x.Variadic())
	case *types.Struct:
		var fields []*types.Var
		var tags []string
		for i := range x.NumFields() {
			f := x.Field(i)
			fields = append(fields, types.NewField(f.Pos(), f.Pkg(), f.Name(), sub(f.Type()), f.Embedded()))
			tags = append(tags, x.Tag(i))
		}
		return types.NewStruct(fields, tags)
	case *types.Interface:
		var methods []*types.Func
		var embedded []types.Type
		for m := range x.ExplicitMethods() {
			methods = append(methods, types.NewFunc(m.Pos(), m.Pkg(), m.Name(), sub(m.Signature()).(*types.Signature)))
		}
		for e := range x.EmbeddedTypes() {
			embedded = append(embedded, sub(e))
		}
		return types.NewInterfaceType(methods, embedded).Complete()
	}
	return types.Unalias(t)
}

// Methods declare fresh receiver parameters. Share instances by named type,
// then bind arguments by position to the parameters of the particular method.
func genericOwner(fn *types.Func) (types.Object, *types.TypeParamList) {
	if fn == nil {
		return nil, nil
	}
	sig := fn.Signature()
	if sig.RecvTypeParams().Len() > 0 {
		t := types.Unalias(sig.Recv().Type())
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		return t.(*types.Named).Origin().Obj(), sig.RecvTypeParams()
	}
	return fn, sig.TypeParams()
}

func enclosingGeneric(info *types.Info, stack []ast.Node) (types.Object, *types.TypeParamList) {
	for _, parent := range slices.Backward(stack) {
		switch x := parent.(type) {
		case *ast.TypeSpec:
			if x.TypeParams != nil {
				name := info.Defs[x.Name].(*types.TypeName)
				return name, name.Type().(interface{ TypeParams() *types.TypeParamList }).TypeParams()
			}
		case *ast.FuncDecl:
			return genericOwner(info.Defs[x.Name].(*types.Func))
		}
	}
	return nil, nil
}

type genericUse struct {
	params    *types.TypeParamList
	target    types.Object
	args      []types.Type
	structure *types.Struct // anonymous struct with no named instance to queue
}

func typeBindings(params *types.TypeParamList, args []types.Type) map[*types.TypeParam]types.Type {
	b := make(map[*types.TypeParam]types.Type, len(args))
	for i, arg := range args {
		b[params.At(i)] = arg
	}
	return b
}

func (a *failureAudit) recordInstance(target types.Object, args []types.Type) {
	if len(args) == 0 || slices.ContainsFunc(args, hasTypeParam) {
		return
	}
	for _, prev := range a.instances[target] {
		if slices.EqualFunc(prev, args, types.Identical) {
			return
		}
	}
	a.instances[target] = append(a.instances[target], args)
	a.pending = append(a.pending, genericUse{target: target, args: args})
}

// Process each distinct concrete instance once, including recursive calls.
func (a *failureAudit) propagateInstances() {
	for len(a.pending) > 0 {
		inst := a.pending[0]
		a.pending = a.pending[1:]
		if name, ok := inst.target.(*types.TypeName); ok {
			a.propagateTypeInstance(name, inst.args)
		}
		for _, use := range a.genericUses[inst.target] {
			b := typeBindings(use.params, inst.args)
			if use.structure != nil {
				a.addDispatchType(substituteType(use.structure, b))
				continue
			}
			args := slices.Clone(use.args)
			for i, arg := range args {
				args[i] = substituteType(arg, b)
			}
			a.recordInstance(use.target, args)
		}
	}
}

// Types used only inside generic bodies need the same dispatch walk as
// instances reported directly by the type checker, including through aliases.
func (a *failureAudit) propagateTypeInstance(name *types.TypeName, args []types.Type) {
	t, err := types.Instantiate(nil, name.Type(), args, false)
	if err != nil {
		return
	}
	a.addDispatchType(t)
	if iface, ok := t.Underlying().(*types.Interface); ok && !name.IsAlias() {
		a.instantiatedIfaces[name] = append(a.instantiatedIfaces[name], iface)
	}
}

// A method can be promoted by a named wrapper or by an anonymous struct
// used only in an expression. Keep instantiations, and test both method sets
// of each base type when resolving interface calls.
func (a *failureAudit) addDispatchType(t types.Type) {
	t = types.Unalias(t)
	if a.seenTypes[t] {
		return
	}
	a.seenTypes[t] = true
	visitTypeParts(t, a.addDispatchType)
	switch t := t.(type) {
	case *types.Struct:
		a.concreteTypes[t] = true
	case *types.Named:
		a.addDispatchType(t.Underlying())
		if !types.IsInterface(t) {
			a.concreteTypes[t] = true
		}
		if t.TypeArgs().Len() > 0 {
			a.recordInstance(t.Origin().Obj(), slices.Collect(t.TypeArgs().Types()))
			for method := range t.Methods() {
				a.addDispatchType(method.Signature())
			}
		}
	}
}

func (a *failureAudit) collectDispatchTypes(pkg *packages.Package) {
	add := a.addDispatchType
	for _, inst := range pkg.TypesInfo.Instances {
		add(inst.Type)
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
		case *ast.StructType:
			// A generic type's own definition is already walked by propagateTypeInstance.
			if spec, ok := stack[len(stack)-1].(*ast.TypeSpec); ok && spec.TypeParams != nil {
				break
			}
			if owner, params := enclosingGeneric(info, stack); params.Len() > 0 && hasTypeParam(info.TypeOf(x)) {
				st := info.TypeOf(x).(*types.Struct)
				a.genericUses[owner] = append(a.genericUses[owner], genericUse{params: params, structure: st})
			}
		case *ast.FuncDecl:
			a.parameters(info.Defs[x.Name].(*types.Func))
		case *ast.FuncLit:
			fn := types.NewFunc(x.Pos(), nil, "closure", info.TypeOf(x).(*types.Signature))
			a.parameters(fn)
			a.reference(fn, at(x), stack)
		case *ast.Ident:
			if inst, ok := info.Instances[x]; ok {
				target := info.ObjectOf(x)
				args := slices.Collect(inst.TypeArgs.Types())
				owner, params := enclosingGeneric(info, stack)
				if params.Len() > 0 && slices.ContainsFunc(args, hasTypeParam) {
					a.genericUses[owner] = append(a.genericUses[owner], genericUse{params: params, target: target, args: args})
				} else {
					a.recordInstance(target, args)
				}
			}
			switch obj := info.Uses[x].(type) {
			case *types.Func:
				// Preserve interface type arguments, but bind concrete calls to their declarations.
				if recv := obj.Signature().Recv(); recv == nil || !types.IsInterface(recv.Type()) {
					obj = obj.Origin()
				}
				a.reference(obj, at(x), stack)
			case *types.Var:
				if _, ok := obj.Type().Underlying().(*types.Signature); ok {
					a.reference(obj, at(x), stack)
				}
			}
		case *ast.CompositeLit:
			typ := types.Unalias(info.TypeOf(x))
			if ptr, ok := typ.Underlying().(*types.Pointer); ok {
				typ = types.Unalias(ptr.Elem())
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
	// Named results start at the zero value, even when later writes are constant.
	for result := range fn.Signature().Results().Variables() {
		if result.Name() != "" {
			a.unsafe[result] = true
		}
	}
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
		a.uses[obj] = append(a.uses[obj], funcUse{codeExpr: e, parent: n, offset: offset})
		return
	}
}

func (a *failureAudit) implements(fn, method *types.Func, u funcUse) bool {
	recv := method.Signature().Recv().Type()
	owner, params := genericOwner(u.caller)
	var instances []*types.Interface
	if hasTypeParam(recv) {
		ownerInsts := a.instances[owner]
		// Only use global interface instances when the caller gives no concrete bindings.
		if named, ok := types.Unalias(recv).(*types.Named); ok && len(ownerInsts) == 0 {
			instances = a.instantiatedIfaces[named.Origin().Obj()]
		}
		for _, args := range ownerInsts {
			concrete := substituteType(recv, typeBindings(params, args))
			instances = append(instances, concrete.Underlying().(*types.Interface))
		}
	}
	if len(instances) == 0 {
		instances = append(instances, recv.Underlying().(*types.Interface))
	}
	matches := func(t types.Type) bool {
		impl, _, _ := types.LookupFieldOrMethod(t, true, method.Pkg(), method.Name())
		// An instantiated method has its own object, just as at a direct call.
		f, ok := impl.(*types.Func)
		if !ok || f.Origin() != fn {
			return false
		}
		ptr := types.NewPointer(t)
		implements := func(candidate *types.Interface) bool {
			return types.Implements(t, candidate) || types.Implements(ptr, candidate)
		}
		return slices.ContainsFunc(instances, implements)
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

func (a *failureAudit) follow(p codeParam, allowSDK bool) {
	key := traceKey[codeParam]{p, allowSDK}
	if a.visited[key] {
		return
	}
	a.visited[key] = true
	// An interface call selects a different *types.Func. Follow the matching
	// interface slot for direct and promoted implementations.
	if fn, ok := p.fn.(*types.Func); ok && fn.Signature().Recv() != nil {
		slot := traceKey[int]{p.index, allowSDK}
		for obj, uses := range a.uses {
			method, ok := obj.(*types.Func)
			if !ok || method.Name() != fn.Name() || method.Signature().Recv() == nil {
				continue
			}
			if types.IsInterface(method.Signature().Recv().Type()) {
				for i := range uses {
					u := &uses[i]
					if !u.followed[slot] && a.implements(fn, method, *u) {
						if u.followed == nil {
							u.followed = make(map[traceKey[int]]bool)
						}
						u.followed[slot] = true
						a.followUse(p.index, *u, allowSDK)
					}
				}
			}
		}
	}
	for _, u := range a.uses[p.fn] {
		a.followUse(p.index, u, allowSDK)
	}
}

func (a *failureAudit) followUse(index int, u funcUse, allowSDK bool) {
	i := index + u.offset
	var alias ast.Expr
	switch x := u.parent.(type) {
	case *ast.CallExpr:
		if x.Fun == u.Expr && i < len(x.Args) {
			a.resolve(codeExpr{x.Args[i], u.info, u.caller}, allowSDK)
			return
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
			a.follow(codeParam{v, i}, allowSDK)
			return
		}
	}
	a.reject(u)
}

func local(v *types.Var) bool { return v.Pkg() != nil && v.Parent() != v.Pkg().Scope() }

// go/types assigns the destination type to untyped literals and constants
// in conversions and calls. Check the declaration too, so Code("...") and
// NewError("...", ...) cannot masquerade as constants declared in internal/failure.
func (a *failureAudit) isCodeConstant(e codeExpr) bool {
	if !types.Identical(e.info.TypeOf(e.Expr), a.codeType) {
		return false
	}
	id, _ := e.Expr.(*ast.Ident)
	if sel, ok := e.Expr.(*ast.SelectorExpr); ok {
		id = sel.Sel
	}
	if id == nil {
		return false
	}
	c, ok := e.info.ObjectOf(id).(*types.Const)
	return ok && c.Pkg() != nil && c.Pkg().Path() == cliModule+"/internal/failure" && types.Identical(c.Type(), a.codeType)
}

func (a *failureAudit) resolve(e codeExpr, allowSDK bool) {
	e.Expr = ast.Unparen(e.Expr)
	if a.typedConstructors[e.caller] || types.Identical(e.info.TypeOf(e.Expr), a.codeType) {
		allowSDK = false
	}
	// Follow string-preserving conversions in typed constructors in both
	// directions. Other conversions (for example from []byte) can change
	// the value and must remain unresolved.
	if call, ok := e.Expr.(*ast.CallExpr); ok && len(call.Args) == 1 && e.info.Types[call.Fun].IsType() &&
		types.Identical(e.info.TypeOf(call).Underlying(), types.Typ[types.String]) &&
		types.Identical(e.info.TypeOf(call.Args[0]).Underlying(), types.Typ[types.String]) {
		a.resolve(codeExpr{call.Args[0], e.info, e.caller}, allowSDK)
		return
	}
	if v := e.info.Types[e.Expr].Value; v != nil && v.Kind() == constant.String {
		code := constant.StringVal(v)
		a.counts[code]++
		if a.forbidLegacy && !a.isCodeConstant(e) {
			a.errors = append(a.errors, fmt.Errorf("%s: bare string failure code %q; use a failure.Code constant from internal/failure", a.fset.Position(e.Pos()), code))
		}
		if err := checkFailureLiteral(code); err != nil {
			a.errors = append(a.errors, fmt.Errorf("%s: %w", a.fset.Position(e.Pos()), err))
		}
		return
	}
	if id, ok := e.Expr.(*ast.Ident); ok {
		if v, ok := e.info.ObjectOf(id).(*types.Var); ok && local(v) && !a.unsafe[v] {
			key := traceKey[*types.Var]{v, allowSDK}
			if done, seen := a.resolved[key]; seen {
				if !done {
					a.reject(e)
				}
				return
			}
			a.resolved[key] = false
			param, isParam := a.params[v]
			if isParam {
				a.follow(param, allowSDK)
			}
			if !isParam && len(a.writes[v]) == 0 {
				a.reject(e)
			}
			for _, w := range a.writes[v] {
				a.resolve(w, allowSDK)
			}
			a.resolved[key] = true
			return
		}
	}
	if call, ok := e.Expr.(*ast.CallExpr); ok && allowSDK && e.caller != nil {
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
	return fixtureAuditWithLegacyGuard(t, sources, false, allow...)
}

func fixtureAuditWithLegacyGuard(t *testing.T, sources map[string]string, forbidLegacy bool, allow ...codeSource) *failureAudit {
	t.Helper()
	dir := t.TempDir()
	sources["go.mod"] = "module " + cliModule + "\n\ngo 1.25.0\n"
	sources["internal/failure/code.go"] = `package failure
 type Code string
 const InvalidUsage Code = "INVALID_USAGE"
 `
	sources["internal/output/output.go"] = `package output
 import "` + cliModule + `/internal/failure"
 type Failure struct{ sdkCode string; Code string }
 type CLIError struct{}
 func (*CLIError) Error() string { return "" }
 func NewCLIError(f *Failure) *CLIError { return &CLIError{} }
 type Code = failure.Code
 const BadCode Code = "UNREGISTERED"
 func NewFailure(code Code, msg, hint string) *Failure { return &Failure{Code:string(code)} }
 func NewError(code Code, msg, hint string) *CLIError { return NewCLIError(NewFailure(code, msg, hint)) }
 func NewErrorWithKind(code Code, kind string) *CLIError { return NewError(code, "", "") }
 func NewUsageError(code,msg,hint string) *CLIError { return NewCLIError(&Failure{Code:code}) }
 func NewAuthError(code,msg,hint string) *CLIError { return NewCLIError(&Failure{Code:code}) }
 func NewNotFoundError(code,msg,hint string) *CLIError { return NewCLIError(&Failure{Code:code}) }
 func NewConflictError(code,msg,hint string) *CLIError { return NewCLIError(&Failure{Code:code}) }
 func NewRemoteExecutionError(code,msg,hint string) *CLIError { return NewCLIError(&Failure{Code:code}) }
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
	return auditFailureCodes(t, dir, "", allow, forbidLegacy)
}

func TestFailureCodeAuditRejectsBareCodesThroughAliases(t *testing.T) {
	for _, tc := range []struct{ name, alias, body string }{
		{"direct", "", `output.NewUsageError("INVALID_USAGE", "", "")`},
		{"import alias", "out", `out.NewUsageError("INVALID_USAGE", "", "")`},
		{"dot import", ".", `NewUsageError("INVALID_USAGE", "", "")`},
		{"function value", "", `fn := output.NewUsageError; fn("INVALID_USAGE", "", "")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := fmt.Sprintf(`package sample
import %s "%s/internal/output"
func emit() { %s }
`, tc.alias, cliModule, tc.body)
			a := fixtureAuditWithLegacyGuard(t, map[string]string{"sample.go": src}, true)
			if len(a.errors) != 1 || !strings.Contains(a.errors[0].Error(), `bare string failure code "INVALID_USAGE"`) {
				t.Fatalf("audit errors: %v", a.errors)
			}
		})
	}
}

func TestFailureCodeAuditRequiresCodeConstants(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		reject     bool
	}{
		{"literal", `_ = &output.Failure{Code: "INVALID_USAGE"}`, true},
		{"string conversion", `_ = &output.Failure{Code: string("INVALID_USAGE")}`, true},
		{"nested conversion", `_ = &output.Failure{Code: string(failure.Code("INVALID_USAGE"))}`, true},
		{"converted constructor argument", `_ = output.NewError(failure.Code("INVALID_USAGE"), "", "")`, true},
		{"implicit conversion", `_ = output.NewError("INVALID_USAGE", "", "")`, true},
		{"untyped constant", `const c = "INVALID_USAGE"; _ = output.NewError(c, "", "")`, true},
		{"typed local constant", `const local failure.Code = "INVALID_USAGE"; _ = output.NewError(local, "", "")`, true},
		{"converted local constant", `const local = failure.Code("INVALID_USAGE"); _ = output.NewError(local, "", "")`, true},
		{"helper", `emit("INVALID_USAGE")`, true},
		{"typed field", `_ = &output.Failure{Code: string(failure.InvalidUsage)}`, false},
		{"local constant in field", `const local failure.Code = "INVALID_USAGE"; _ = &output.Failure{Code: string(local)}`, true},
		{"typed failure", `_ = output.NewFailure(failure.InvalidUsage, "", "")`, false},
		{"typed constructor", `_ = output.NewError(failure.InvalidUsage, "", "")`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := `package sample
import "` + cliModule + `/internal/output"
import "` + cliModule + `/internal/failure"
var _ = failure.InvalidUsage
func emit(c string) { _ = &output.Failure{Code: c} }
func probe() { ` + tc.body + ` }
`
			a := fixtureAuditWithLegacyGuard(t, map[string]string{"sample.go": src}, true)
			if a.counts["INVALID_USAGE"] != 1 {
				t.Fatalf("expected one emitter, got %v", a.counts)
			}
			if tc.reject {
				if len(a.errors) != 1 || !strings.Contains(a.errors[0].Error(), `bare string failure code "INVALID_USAGE"; use a failure.Code constant from internal/failure`) {
					t.Fatalf("expected bare string rejection, got %v", a.errors)
				}
			} else if len(a.errors) != 0 {
				t.Fatalf("typed constant rejected: %v", a.errors)
			}
		})
	}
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
		{"typed constructor constant", `out.NewError(out.BadCode, "", "")`, unregistered},
		{"typed constructor dynamic", `code:=out.Code(dynamic()); out.NewError(code, "", "")`, unresolved},
		{"typed constructor forwarded", `s:=out.ProbeCode; out.NewErrorWithKind(out.Code(s),"usage")`, unregistered},
		{"typed constructor valid", `s:="INVALID_USAGE"; out.NewError(out.Code(s), "", "")`, ""},
		{"typed constructor bytes", `b:=[]byte("INVALID_USAGE"); b[0]='Z'; out.NewError(out.Code(b), "", "")`, unresolved},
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
		{"conditional named result", `func() (code string) { if ok { code="INVALID_USAGE" }; out.NewUsageError(code,"",""); return }()`, unresolved},
		{"pointer alias", `type FP = *out.Failure; _=[]FP{{Code:out.ProbeCode}}`, unregistered},
		{"defined pointer", `type DP *out.Failure; _=[]DP{{Code:out.ProbeCode}}`, unregistered},
		{"defined pointer alias", `type defined out.Failure; type F = defined; type FP = *F; _=[]FP{{Code:out.ProbeCode}}`, unregistered},
		{"valid pointer alias", `type FP = *out.Failure; _=[]FP{{Code:"INVALID_USAGE"}}`, ""},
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

func TestFailureCodeAuditSDKPassthrough(t *testing.T) {
	allow := codeSource{sdkPassthrough.caller, "(*" + cliModule + "/internal/client.sdkError).GetCode"}
	for _, tc := range []struct {
		name, body string
		reject     bool
	}{
		{"raw", ``, false},
		{"failure", `output.NewFailure(failure.Code(sdkErr.GetCode()), "", "")`, true},
		{"direct", `output.NewError(failure.Code(sdkErr.GetCode()), "", "")`, true},
		{"helper", `forward(sdkErr.GetCode())`, true},
		{"closure", `emit := func(s string) { output.NewErrorWithKind(failure.Code(s), "usage") }; emit(sdkErr.GetCode())`, true},
		{"shared variable", `s := sdkErr.GetCode(); _ = &output.Failure{Code:s}; output.NewError(failure.Code(s), "", "")`, true},
		{"shared interface call", `var e interface{ emit(string) } = emitter{}; e.emit(sdkErr.GetCode())`, true},
		{"conversion only", `_ = &output.Failure{Code:string(failure.Code(sdkErr.GetCode()))}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := `package client
import "` + cliModule + `/internal/output"
import "` + cliModule + `/internal/failure"
type sdkError struct{}
func (*sdkError) GetCode() string { return "" }
func forward(s string) { output.NewError(failure.Code(s), "", "") }
type emitter struct{}
func (emitter) emit(s string) {
	_ = &output.Failure{Code:s}
	_ = &output.Failure{Code:string(failure.Code(s))}
}
func ClassifyCloudErrorWithConfig(sdkErr *sdkError) {
	_ = &output.Failure{Code:sdkErr.GetCode()}
	` + tc.body + `
}`
			a := fixtureAudit(t, map[string]string{"internal/client/errors.go": src}, allow)
			if tc.reject {
				if len(a.errors) != 1 || !strings.Contains(a.errors[0].Error(), "failure code not statically resolvable") {
					t.Fatalf("expected rejection of typed SDK code, got %v", a.errors)
				}
			} else if len(a.errors) != 0 {
				t.Fatalf("raw SDK code rejected: %v", a.errors)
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

func TestFailureCodeAuditGenericInterfaces(t *testing.T) {
	const concrete = `type impl struct{}
func (impl) Emit(code string) error { return output.NewUsageError(code, "", "") }
func (impl) Other(int) {}`
	const sliceImpl = `type implSliceInt struct{}
func (implSliceInt) Emit(code string) error { return output.NewUsageError(code, "", "") }
func (implSliceInt) Other([]int) {}`
	const service = sliceImpl + `
type svcF[U any] struct{}
func (svcF[U]) Run(e emitter[U]) error { return e.Emit(%q) }
func probe() error { return g[int](implSliceInt{}) }
`
	for _, tc := range []struct{ code, declarations string }{
		{"PR211_UNKNOWN_OWNER", concrete + `
var _ emitter[int] = impl{}
func run[T any](e emitter[T]) error { return e.Emit(%q) }`},
		{"PR211_SERVICE_FIELD", service + `
type holdF[T any] struct{ s svcF[[]T] }
func g[T any](e emitter[[]T]) error { var o holdF[T]; return o.s.Run(e) }`},
		{"PR211_SERVICE_PROMOTED", service + `
type holdE[T any] struct{ svcF[[]T] }
func g[T any](e emitter[[]T]) error { var o holdE[T]; return o.Run(e) }`},
		{"PR211_SERVICE_ALIAS", service + `
type aliasA[T any] = svcF[[]T]
func g[T any](e emitter[[]T]) error { var a aliasA[T]; return a.Run(e) }`},
		{"PR211_NESTED_CONSTRAINT", sliceImpl + `
func run[T any, E emitter[[]T]](e E) error { return e.Emit(%q) }
func probe() error { return run[int](implSliceInt{}) }`},
		{"PR211_GENERIC_ASSERT", concrete + `
func run[T any](v any) error { return v.(emitter[T]).Emit(%q) }
func probe() error { return run[int](impl{}) }`},
		{"PR211_CHAINED_GENERIC", sliceImpl + `
func outer[T any](e emitter[[]T]) error { return inner[[]T](e) }
func inner[U any](e emitter[U]) error { return e.Emit(%q) }
func probe() error { return outer[int](implSliceInt{}) }`},
		{"PR211_CHAINED_ASSERT", sliceImpl + `
func outer[T any](v any) error { return inner[[]T](v) }
func inner[U any](v any) error { return v.(emitter[U]).Emit(%q) }
func probe() error { return outer[int](implSliceInt{}) }`},
		{"PR211_METHOD_CLOSURE", concrete + `
type svc[T any] struct{}
func (*svc[U]) Run(v any) error {
	return func() error { return v.(emitter[U]).Emit(%q) }()
}
func probe() error { return new(svc[int]).Run(impl{}) }`},
		{"PR211_GENERIC_IFACE", concrete + `
func probe() error { var e emitter[int] = impl{}; return e.Emit(%q) }`},
		{"PR211_GENERIC_PROMOTED", `type base struct{}
func (base) Emit(code string) error { return output.NewUsageError(code, "", "") }
type wrapper struct{ base }
func (wrapper) Other(int) {}
func probe() error { var e emitter[int] = wrapper{}; return e.Emit(%q) }`},
		{"PR211_GENERIC_PARAM", concrete + `
func run[T any](e emitter[T]) error { return e.Emit(%q) }
func probe() error { return run(impl{}) }`},
		{"PR211_VARIADIC", concrete + `
func run[T any](es ...emitter[T]) error { return es[0].Emit(%q) }
func probe() error { return run(impl{}) }`},
		{"PR211_METH_PARAM", concrete + `
type svc[T any] struct{}
func (svc[T]) Run(e emitter[T]) error { return e.Emit(%q) }
func probe() error { return svc[int]{}.Run(impl{}) }`},
		{"PR211_METH_RESULT", concrete + `
type factory[T any] struct{}
func (factory[T]) Get() emitter[T] { return nil }
func probe() error { return factory[int]{}.Get().Emit(%q) }`},
		{"PR211_STRUCT_FIELD", concrete + `
type holder[T any] struct{ e emitter[T] }
func (h holder[T]) Fire() error { return h.e.Emit(%q) }
func probe() error { return holder[int]{e: impl{}}.Fire() }`},
		{"PR211_CONSTRAINT", concrete + `
func run[T any, E emitter[T]](e E) error { return e.Emit(%q) }
func probe() error { return run[int](impl{}) }`},
		{"PR211_GENERIC_EMBEDDED", concrete + `
func (impl) Extra() {}
type subEmitter[T any] interface { emitter[T]; Extra() }
func run[T any](e subEmitter[T]) error { return e.Emit(%q) }
func probe() error { return run[int](impl{}) }`},
		{"PR211_GENERIC_BOTH", `type box[T any] struct{}
func (box[T]) Emit(code string) error { return output.NewUsageError(code, "", "") }
func (box[T]) Other(T) {}
func probe() error { var e emitter[int] = box[int]{}; return e.Emit(%q) }`},
	} {
		t.Run(tc.code, func(t *testing.T) {
			src := `package sample
import "` + cliModule + `/internal/output"
type emitter[T any] interface { Emit(string) error; Other(T) }
` + fmt.Sprintf(tc.declarations, tc.code)
			a := fixtureAudit(t, map[string]string{"sample.go": src})
			if len(a.errors) != 1 || !strings.Contains(a.errors[0].Error(), fmt.Sprintf("unregistered CLI failure %q", tc.code)) {
				t.Fatalf("audit errors: %v", a.errors)
			}
		})
	}
}

func TestFailureCodeAuditDistinctGenericInterfaces(t *testing.T) {
	const src = `package sample
import "` + cliModule + `/internal/output"
type emitter[T any] interface { Emit(string) error; Other(T) }
type implInt struct{}
func (implInt) Emit(code string) error { return output.NewUsageError(code, "", "") }
func (implInt) Other(int) {}
var _ emitter[int] = implInt{}
type implStr struct{}
func (implStr) Emit(string) error { return nil }
func (implStr) Other(string) {}
var dynamicMsg string
func run[T any](e emitter[T]) error { return e.Emit(dynamicMsg) }
func genericProbe() error { return run[string](implStr{}) }
func probe() error { var e emitter[string] = implStr{}; return e.Emit(dynamicMsg) }`
	a := fixtureAudit(t, map[string]string{"sample.go": src})
	if len(a.errors) != 0 {
		t.Fatalf("audit errors: %v", a.errors)
	}
}

func TestFailureCodeAuditGenericDispatchTypes(t *testing.T) {
	// Each fixture has exactly one type that can implement emitter[int].
	const src = `package sample
import "` + cliModule + `/internal/output"
type emitter[T any] interface { Emit(string) error; Other(T) }
type box[T any] struct{}
func (box[T]) Emit(code string) error { return output.NewUsageError(code, "", "") }
type extra[T any] struct{}
func (extra[T]) Other(T) {}
%s
func probe() error { return run[int]().Emit(%q) }
`
	for _, tc := range []struct{ name, decl string }{
		{"named", `func (box[T]) Other(T) {}
func run[T any]() emitter[T] { return box[T]{} }`},
		{"anonymous alias", `type wrap[T any] = struct{ box[T]; extra[T] }
func run[T any]() emitter[T] { return wrap[T]{} }`},
		{"composite alias", `type wrappers[T any] = []struct{ box[T]; extra[T] }
func run[T any]() emitter[T] { return wrappers[T]{{}}[0] }`},
		{"anonymous local", `func run[T any]() emitter[T] {
	var s struct{ box[T]; extra[T] }
	return s
}`},
		{"anonymous receiver", `type factory[T any] struct{}
func (factory[U]) make() emitter[U] { return struct{ box[U]; extra[U] }{} }
func run[T any]() emitter[T] { return factory[T]{}.make() }`},
		{"recursive", `type node[T any] struct{ next *node[T]; value struct{ box[T]; extra[T] } }
func run[T any]() emitter[T] { var n node[T]; if n.next != nil { return run[T]() }; return n.value }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, code := range []string{"UNREGISTERED", "INVALID_USAGE"} {
				a := fixtureAudit(t, map[string]string{"sample.go": fmt.Sprintf(src, tc.decl, code)})
				if a.counts[code] != 1 {
					t.Fatalf("expected one dispatch for %q, got %v", code, a.counts)
				}
				if code == "INVALID_USAGE" {
					if len(a.errors) != 0 {
						t.Fatalf("valid dispatch rejected: %v", a.errors)
					}
				} else if len(a.errors) != 1 || !strings.Contains(a.errors[0].Error(), `unregistered CLI failure "UNREGISTERED"`) {
					t.Fatalf("audit errors: %v", a.errors)
				}
			}
		})
	}
}
