package cli_test

// Failure-code invariants for the published schema.
//
// Invariant B has two halves, both derived from the Go sources rather than a
// hand-maintained list, so a new failure code cannot silently escape the
// contract:
//
//  1. every shared helper package declares (in failurecodes.go) each code it
//     can emit, and each declared code is explainable;
//  2. every code a command package or framework file emits is declared in the
//     corresponding command schema (or is a genuinely global framework code)
//     and explainable through `agr explain`.
//
// The extraction is structural: only literals in failure-code positions are
// collected, so status words (RUNNING), protocol verbs (GET) and environment
// variables never enter the audit. Adding
// `output.NewUsageError("FAKE_UNDECLARED_CODE", ...)` to any command package
// therefore fails TestEmittedFailureCodesDeclaredAndExplained deterministically.

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
)

// failureCodePattern is the published shape of an AGR failure code. Shared
// helper packages and command packages both read it so a code that is only
// "almost" snake case is reported instead of silently skipped.
var failureCodePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)

// frameworkFailureCodes are emitted by shared framework code every command can
// reach, so no single command schema can own them. Every entry names the
// helper that emits it; codes that a command declares must NOT be listed here.
var frameworkFailureCodes = []string{
	// Command-tree assembly and positional parsing.
	"COMMAND_FAILED",         // internal/cmdtree exitError for non-zero handler exits.
	"INVALID_POSITIONAL_ARG", // internal/apicli/parsers rejects malformed positional input.
	// Global argument, config and output validation shared by every command.
	"CONFIG_INIT_FAILED",    // HOME / config path resolution before dispatch.
	"INVALID_CONFIG",        // config file loading before dispatch.
	"JQ_REQUIRES_JSON",      // --jq without a JSON output format.
	"SKELETON_UNSUPPORTED",  // --generate-skeleton for a command without a request body.
	"TTY_REQUIRED",          // requireTTY for interactive-only commands.
	"UNIMPLEMENTED_COMMAND", // generated command without a workflow hook.
	"UNSUPPORTED_OUTPUT",    // output format the command cannot render.
	"INVALID_ADDRESS",       // ValidateListenAddress for local tunnel binds.
}

// sharedHelperPackages are the packages with a failurecodes.go contract.
var sharedHelperPackages = []string{
	"internal/cli/overlay",
	"internal/commands/internal/resourcewait",
	"internal/commands/internal/acpclient",
	"internal/commands/internal/harnesscli",
	"internal/apicli",
	"internal/apicli/parsers",
	"internal/cli/request",
	"internal/cmdtree",
}

// builtinCommandFiles maps a hand-built command file in internal/cli to the
// command IDs whose schema must declare the codes that file emits.
var builtinCommandFiles = map[string][]string{
	"internal/cli/completion.go": {"completion"},
	"internal/cli/config_cmd.go": {"config.path", "config.show", "config.set"},
	"internal/cli/doctor.go":     {"doctor"},
	"internal/cli/init.go":       {"init"},
	"internal/cli/update.go":     {"update"},
}

// frameworkSources are the shared framework files and packages checked against
// frameworkFailureCodes.
var frameworkSources = []string{
	"internal/cli/root.go",
	"internal/cli/cmdutil.go",
	"internal/cli/skeleton.go",
	"internal/cli/diagnostics.go",
	"internal/cli/registry.go",
	"internal/cli/validate.go",
	"internal/cli/exports.go",
	"internal/cmdtree",
	"internal/apicli",
	"internal/apicli/parsers",
	"internal/cli/request",
}

// TestSharedHelperFailureCodesComplete asserts each shared helper package
// declares every failure code it emits and that every declared code is
// explainable. Packages whose failurecodes.go is inactive in this build
// channel (for example harnesscli in the stable channel) are skipped.
func TestSharedHelperFailureCodesComplete(t *testing.T) {
	root := auditModuleRoot(t)
	ctx := auditBuildContext()

	for _, dir := range sharedHelperPackages {
		t.Run(strings.ReplaceAll(strings.TrimPrefix(dir, "internal/"), "/", "_"), func(t *testing.T) {
			absolute := filepath.Join(root, filepath.FromSlash(dir))
			if !slices.Contains(activeGoFiles(t, ctx, absolute), "failurecodes.go") {
				t.Skipf("%s/failurecodes.go is inactive in the %s channel", dir, apimeta.BuildChannel)
			}

			declared := map[string]bool{}
			_, declarations := parseGoFiles(t, absolute, []string{"failurecodes.go"})
			for _, hit := range rawStringLiterals(declarations) {
				if failureCodePattern.MatchString(hit) {
					declared[hit] = true
				}
			}
			if len(declared) == 0 {
				t.Fatalf("%s/failurecodes.go declares no failure codes", dir)
			}

			var emitted []string
			for _, name := range activeGoFiles(t, ctx, absolute) {
				if name == "failurecodes.go" {
					continue
				}
				fset, files := parseGoFiles(t, absolute, []string{name})
				for _, hit := range emittedFailureCodes(fset, files) {
					if !declared[hit.Code] {
						t.Errorf("%s emits %s but failurecodes.go does not declare it", hit.Pos, hit.Code)
					}
					emitted = append(emitted, hit.Code)
				}
			}
			if len(emitted) == 0 {
				t.Errorf("%s emits no failure codes; the audit would be vacuous", dir)
			}

			for _, code := range sortedKeys(declared) {
				assertCodeExplained(t, code, dir+"/failurecodes.go")
			}
		})
	}
}

// TestEmittedFailureCodesDeclaredAndExplained walks every command package, the
// hand-built command files and the framework sources, and asserts the published
// schema declares (or, for framework globals, explains) every emitted code.
func TestEmittedFailureCodesDeclaredAndExplained(t *testing.T) {
	root := auditModuleRoot(t)
	ctx := auditBuildContext()
	catalog := schemaCatalog(t)

	declaredAnywhere := map[string]bool{}
	for _, schema := range catalog {
		for _, code := range schema.Failures {
			declaredAnywhere[code] = true
		}
	}

	t.Run("command packages", func(t *testing.T) {
		packages := commandPackages(t, ctx, filepath.Join(root, "internal", "commands"), catalog)
		if len(packages) < 100 {
			t.Fatalf("audited only %d command packages, want at least 100", len(packages))
		}
		checked := 0
		for _, pkg := range packages {
			fset, files := parseGoFiles(t, pkg.dir, pkg.files)
			for _, hit := range emittedFailureCodes(fset, files) {
				checked++
				switch {
				case len(pkg.commands) == 0:
					// Hidden command or shared module helper: no schema entry
					// exists, so only explainability can be enforced.
					assertCodeExplained(t, hit.Code, hit.Pos.String())
				case pkg.declares(hit.Code, catalog):
					// Declared by the command that emits it.
				default:
					t.Errorf("%s emits %s but none of %v declare it", hit.Pos, hit.Code, pkg.commands)
				}
			}
		}
		t.Logf("audited %d command packages and %d emitted codes", len(packages), checked)
	})

	t.Run("built-in command files", func(t *testing.T) {
		for file, commands := range builtinCommandFiles {
			fset, files := parseGoFiles(t, root, []string{file})
			for _, hit := range emittedFailureCodes(fset, files) {
				if !declaredByAny(commands, hit.Code, catalog) {
					t.Errorf("%s emits %s but none of %v declare it", hit.Pos, hit.Code, commands)
				}
			}
		}
	})

	t.Run("framework sources", func(t *testing.T) {
		globals := map[string]bool{}
		for _, code := range frameworkFailureCodes {
			globals[code] = true
		}
		for _, source := range frameworkSources {
			absolute := filepath.Join(root, filepath.FromSlash(source))
			for _, hit := range emittedFailureCodesFor(t, ctx, absolute) {
				assertCodeExplained(t, hit.Code, hit.Pos.String())
				if declaredAnywhere[hit.Code] || globals[hit.Code] {
					continue
				}
				t.Errorf("%s emits %s which is neither declared by a command nor listed in frameworkFailureCodes", hit.Pos, hit.Code)
			}
		}
	})

	// The audit is only as good as its extraction: prove that a brand new
	// emission in a command package is picked up instead of ignored.
	t.Run("new emissions are detected", func(t *testing.T) {
		const source = `package sample

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/output"

func fail() error {
	return output.NewUsageError("FAKE_UNDECLARED_CODE", "boom", "fix it")
}
`
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "sample.go", source, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse sample source: %v", err)
		}
		var codes []string
		for _, hit := range emittedFailureCodes(fset, []*ast.File{file}) {
			codes = append(codes, hit.Code)
		}
		if !slices.Contains(codes, "FAKE_UNDECLARED_CODE") {
			t.Fatalf("extractor missed a fresh emission: %v", codes)
		}
		if declaredAnywhere["FAKE_UNDECLARED_CODE"] {
			t.Fatal("FAKE_UNDECLARED_CODE must not be declared by any command")
		}
	})
}

// commandPackage is one directory of registry command modules.
type commandPackage struct {
	dir      string
	files    []string
	commands []string
}

// declares reports whether any of the package's commands declare code.
func (p commandPackage) declares(code string, catalog map[string]commandSchema) bool {
	return declaredByAny(p.commands, code, catalog)
}

func declaredByAny(commands []string, code string, catalog map[string]commandSchema) bool {
	for _, command := range commands {
		if slices.Contains(catalog[command].Failures, code) {
			return true
		}
	}
	return false
}

// commandPackages discovers every registry command package by walking
// internal/commands. The shared helper subtree is skipped: it is covered by
// TestSharedHelperFailureCodesComplete.
func commandPackages(t *testing.T, ctx build.Context, commandsRoot string, catalog map[string]commandSchema) []commandPackage {
	t.Helper()
	var out []commandPackage
	err := filepath.WalkDir(commandsRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(commandsRoot, path)
		if err != nil {
			return err
		}
		if rel == "internal" || strings.HasPrefix(rel, "internal"+string(filepath.Separator)) {
			return filepath.SkipDir
		}
		files := activeGoFiles(t, ctx, path)
		if len(files) == 0 {
			return nil
		}
		ids := commandIDsIn(t, path, files)
		commands := make([]string, 0, len(ids))
		for _, id := range ids {
			if _, ok := catalog[id]; ok {
				commands = append(commands, id)
			}
		}
		if len(commands) == 0 {
			// Module helper directories (for example
			// precacheimagecleanuppolicy) own no ID of their own; their codes
			// belong to the commands in the subdirectories they serve.
			commands = descendantCommandIDs(t, ctx, path, catalog)
		}
		out = append(out, commandPackage{dir: path, files: files, commands: commands})
		return nil
	})
	if err != nil {
		t.Fatalf("walk command packages: %v", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].dir < out[j].dir })
	return out
}

// descendantCommandIDs collects the catalog command IDs declared below dir.
func descendantCommandIDs(t *testing.T, ctx build.Context, dir string, catalog map[string]commandSchema) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.IsDir() || path == dir {
			return err
		}
		for _, id := range commandIDsIn(t, path, activeGoFiles(t, ctx, path)) {
			if _, ok := catalog[id]; ok && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	sort.Strings(out)
	return out
}

// commandIDsIn extracts the command IDs a package declares, either through
// `Spec{ID: "..."}` composite literals or `spec.ID = "..."` assignments.
func commandIDsIn(t *testing.T, dir string, names []string) []string {
	t.Helper()
	_, files := parseGoFiles(t, dir, names)
	var ids []string
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.KeyValueExpr:
				if !isIdent(n.Key, "ID") {
					return true
				}
				if lit, ok := stringLiteral(n.Value); ok && !slices.Contains(ids, lit) {
					ids = append(ids, lit)
				}
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "ID" || i >= len(n.Rhs) {
						continue
					}
					if lit, ok := stringLiteral(n.Rhs[i]); ok && !slices.Contains(ids, lit) {
						ids = append(ids, lit)
					}
				}
			}
			return true
		})
	}
	sort.Strings(ids)
	return ids
}

// failureCodeHit is one emitted failure code and where it was found.
type failureCodeHit struct {
	Code string
	Pos  token.Position
}

// emittedFailureCodes extracts failure-code literals from failure-code
// positions: failure constructors, helper calls whose parameter is a code,
// `Code:` fields and `code` assignments.
func emittedFailureCodes(fset *token.FileSet, files []*ast.File) []failureCodeHit {
	codeParams := codeParamIndexes(files)
	var hits []failureCodeHit
	add := func(pos token.Pos, code string) {
		if !failureCodePattern.MatchString(code) {
			return
		}
		hits = append(hits, failureCodeHit{Code: code, Pos: fset.Position(pos)})
	}
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.CallExpr:
				name, pkg, ok := calleeInfo(n.Fun)
				if !ok {
					return true
				}
				if isFailureFactory(name, pkg) {
					for _, arg := range n.Args {
						if lit, ok := stringLiteral(arg); ok {
							add(arg.Pos(), lit)
						}
					}
					return true
				}
				if pkg != "" {
					return true
				}
				for _, index := range codeParams[name] {
					if index >= len(n.Args) {
						continue
					}
					if lit, ok := stringLiteral(n.Args[index]); ok {
						add(n.Args[index].Pos(), lit)
					}
				}
			case *ast.KeyValueExpr:
				if !isFailureCodeName(n.Key) {
					return true
				}
				if lit, ok := stringLiteral(n.Value); ok {
					add(n.Value.Pos(), lit)
				}
			case *ast.AssignStmt:
				for i, rhs := range n.Rhs {
					if i >= len(n.Lhs) || !assignsFailureCode(n.Lhs[i]) {
						continue
					}
					if lit, ok := stringLiteral(rhs); ok {
						add(rhs.Pos(), lit)
					}
				}
			}
			return true
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Pos.String() == hits[j].Pos.String() {
			return hits[i].Code < hits[j].Code
		}
		return hits[i].Pos.String() < hits[j].Pos.String()
	})
	return hits
}

// emittedFailureCodesFor accepts either a package directory or a single file.
func emittedFailureCodesFor(t *testing.T, ctx build.Context, path string) []failureCodeHit {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.IsDir() {
		dir := path
		return emittedFailureCodes(parseGoFiles(t, dir, activeGoFiles(t, ctx, dir)))
	}
	dir := filepath.Dir(path)
	return emittedFailureCodes(parseGoFiles(t, dir, []string{filepath.Base(path)}))
}

// codeParamIndexes maps local functions to the argument positions whose
// parameter is a failure code, so `daemonFailure(code, ...)` and
// `validateIDs(value, failureCode)` are followed without a hard-coded list.
func codeParamIndexes(files []*ast.File) map[string][]int {
	out := map[string][]int{}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Type.Params == nil {
				continue
			}
			var indexes []int
			position := 0
			for _, field := range fn.Type.Params.List {
				if len(field.Names) == 0 {
					position++
					continue
				}
				for _, name := range field.Names {
					if isFailureCodeName(name) {
						indexes = append(indexes, position)
					}
					position++
				}
			}
			if len(indexes) > 0 {
				out[fn.Name.Name] = indexes
			}
		}
	}
	return out
}

// isFailureFactory reports whether a call constructs a failure payload. The
// stdlib string constructors are excluded: their literal is a message, not a
// failure code.
func isFailureFactory(name, pkg string) bool {
	if (pkg == "fmt" && name == "Errorf") || (pkg == "errors" && name == "New") {
		return false
	}
	lower := strings.ToLower(name)
	return strings.Contains(lower, "error") || strings.Contains(lower, "failure")
}

// isFailureCodeName reports whether an identifier names a failure code.
func isFailureCodeName(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	if !ok {
		return false
	}
	lower := strings.ToLower(id.Name)
	return lower == "code" || strings.HasSuffix(lower, "code")
}

// assignsFailureCode reports whether an assignment target holds a failure code.
func assignsFailureCode(expr ast.Expr) bool {
	switch target := expr.(type) {
	case *ast.Ident:
		return isFailureCodeName(target)
	case *ast.SelectorExpr:
		return isFailureCodeName(target.Sel)
	}
	return false
}

func calleeInfo(fun ast.Expr) (name, pkg string, ok bool) {
	switch callee := fun.(type) {
	case *ast.Ident:
		return callee.Name, "", true
	case *ast.SelectorExpr:
		receiver, isIdent := callee.X.(*ast.Ident)
		if !isIdent {
			return "", "", false
		}
		return callee.Sel.Name, receiver.Name, true
	}
	return "", "", false
}

func isIdent(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}

func stringLiteral(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	if strings.HasPrefix(lit.Value, "`") {
		return strings.Trim(lit.Value, "`"), true
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return value, true
}

// rawStringLiterals returns every string literal in the files, used to read
// the declared code lists in failurecodes.go.
func rawStringLiterals(files []*ast.File) []string {
	var out []string
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			expr, ok := node.(ast.Expr)
			if !ok {
				return true
			}
			if lit, ok := stringLiteral(expr); ok {
				out = append(out, lit)
			}
			return true
		})
	}
	return out
}

func parseGoFiles(t *testing.T, dir string, names []string) (*token.FileSet, []*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, filepath.FromSlash(name))
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files = append(files, file)
	}
	return fset, files
}

// activeGoFiles lists the non-test files this build channel compiles in dir.
func activeGoFiles(t *testing.T, ctx build.Context, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			continue
		}
		matches, err := ctx.MatchFile(dir, name)
		if err != nil {
			t.Fatalf("match %s: %v", filepath.Join(dir, name), err)
		}
		if matches {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// auditBuildContext mirrors the build tags of this test binary.
func auditBuildContext() build.Context {
	ctx := build.Default
	ctx.BuildTags = append([]string(nil), ctx.BuildTags...)
	if apimeta.BuildChannel == apimeta.Preview && !slices.Contains(ctx.BuildTags, "preview") {
		ctx.BuildTags = append(ctx.BuildTags, "preview")
	}
	return ctx
}

// auditModuleRoot resolves the repository root from internal/cli.
func auditModuleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("%s is not the module root: %v", root, err)
	}
	return root
}

// assertCodeExplained fails when `agr explain` has no metadata for code.
func assertCodeExplained(t *testing.T, code, where string) {
	t.Helper()
	meaning, kind, exitCode := cli.ExplainCodeForTest(code)
	if strings.Contains(meaning, "not registered") || kind == "" || exitCode == 0 {
		t.Errorf("%s: %s is not explainable (meaning=%q kind=%q exit=%d)", where, code, meaning, kind, exitCode)
	}
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
