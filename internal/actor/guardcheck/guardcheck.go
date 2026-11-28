// Package guardcheck is the instrument behind the rule of internal/actor: every exported method of a store that writes begins with `if err := actor.RequireWritable(ctx); err != nil { return ..., err }`.
// A test in each store package (internal/jobs, internal/suppress, internal/usersettings) scans its own source with Scan, and Check holds the result to a table that classes EVERY exported method (and function) whose
// first parameter is a context.Context as read, write, engine or admin. It is stdlib only (go/parser, go/ast) and is linked by no binary: only test files import it (a test of this package proves it).
//
// WHAT IS CHECKED. (1) Every exported method of the named receiver types, and, when asked, every exported top-level function, whose first parameter is a context.Context must be named in the table, and every name in
// the table must still exist (an unclassified method is how a new writer would slip past the guard; a stale entry is a table that no longer describes the code). (2) A method classed `write` must have the guard as its
// FIRST STATEMENT, read from the syntax tree, not grepped: an `if` whose init is `err := actor.RequireWritable(<the context parameter>)`, whose condition is `err != nil` and whose body ends in `return ..., err`.
// (3) A method classed `read` or `engine` must NOT begin with it (a read refused inside a read-only view would break the view; the engine never carries an actor). `admin` methods are not constrained: they
// are the administrator's own moves, judged by the admin store's rules.
//
// NOT CHECKED (stated, not hidden): that a write method's body does not write BEFORE a later guard of its own (the guard is the first statement, so nothing runs before it); that a method classed `read` does not
// write (the class is a human's claim, held by review and by the behavioural test of each store, which drives every write method with a read-only context against a real database); a write reached through
// an unexported helper that an exported read method calls; methods on types that are not named.
package guardcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Class is what a store method does.
type Class string

// The four classes. Write is the only one the guard is required on.
const (
	Read   Class = "read"
	Write  Class = "write"
	Engine Class = "engine"
	Admin  Class = "admin"
)

// Method is one exported method (or function) whose first parameter is a context.Context.
type Method struct {
	Key     string // "Store.Confirm" for a method, "Add" for a top-level function
	File    string
	Guarded bool // the guard is the first statement of the body
}

// Scan reads the non-test Go files of dir and returns every qualifying method of the named receiver types and, when funcs is true, every qualifying top-level function.
func Scan(dir string, receivers []string, funcs bool) ([]Method, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Method
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return nil, err
		}
		ms, err := ScanSource(n, string(b), receivers, funcs)
		if err != nil {
			return nil, err
		}
		out = append(out, ms...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// ScanSource is Scan over one source text (the paired control feeds it a fixture).
func ScanSource(filename, src string, receivers []string, funcs bool) ([]Method, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, r := range receivers {
		want[r] = true
	}
	var out []Method
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil || !fd.Name.IsExported() {
			continue
		}
		var key string
		if fd.Recv != nil {
			if len(fd.Recv.List) != 1 || !want[recvName(fd.Recv.List[0].Type)] {
				continue
			}
			key = recvName(fd.Recv.List[0].Type) + "." + fd.Name.Name
		} else {
			if !funcs {
				continue
			}
			key = fd.Name.Name
		}
		ctxName, ok := contextParam(fd.Type.Params)
		if !ok {
			continue
		}
		out = append(out, Method{Key: key, File: filename, Guarded: guardFirst(fd.Body, ctxName)})
	}
	return out, nil
}

// recvName is the name of a receiver's type: T for T, *T, T[P] and *T[P].
func recvName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return recvName(x.X)
	case *ast.IndexExpr:
		return recvName(x.X)
	case *ast.IndexListExpr:
		return recvName(x.X)
	case *ast.Ident:
		return x.Name
	}
	return ""
}

// contextParam reports whether the first parameter is a context.Context and gives its name ("" when it is unnamed or `_`, which no guard can use).
func contextParam(params *ast.FieldList) (string, bool) {
	if params == nil || len(params.List) == 0 {
		return "", false
	}
	first := params.List[0]
	sel, ok := first.Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Context" {
		return "", false
	}
	if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "context" {
		return "", false
	}
	if len(first.Names) == 0 || first.Names[0].Name == "_" {
		return "", true
	}
	return first.Names[0].Name, true
}

// guardFirst is true when the first statement of body is exactly
//
//	if err := actor.RequireWritable(ctx); err != nil { ...; return ..., err }
//
// with ctx the function's own context parameter and err the variable the init declared.
func guardFirst(body *ast.BlockStmt, ctxName string) bool {
	if ctxName == "" || len(body.List) == 0 {
		return false
	}
	ifs, ok := body.List[0].(*ast.IfStmt)
	if !ok || ifs.Else != nil {
		return false
	}
	as, ok := ifs.Init.(*ast.AssignStmt)
	if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 || as.Tok != token.DEFINE {
		return false
	}
	errVar, ok := as.Lhs[0].(*ast.Ident)
	if !ok || errVar.Name == "_" {
		return false
	}
	call, ok := as.Rhs[0].(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	fn, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || fn.Sel.Name != "RequireWritable" {
		return false
	}
	if pkg, ok := fn.X.(*ast.Ident); !ok || pkg.Name != "actor" {
		return false
	}
	if arg, ok := call.Args[0].(*ast.Ident); !ok || arg.Name != ctxName {
		return false
	}
	cond, ok := ifs.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.NEQ {
		return false
	}
	if x, ok := cond.X.(*ast.Ident); !ok || x.Name != errVar.Name {
		return false
	}
	if y, ok := cond.Y.(*ast.Ident); !ok || y.Name != "nil" {
		return false
	}
	if len(ifs.Body.List) == 0 {
		return false
	}
	ret, ok := ifs.Body.List[len(ifs.Body.List)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) == 0 {
		return false
	}
	last, ok := ret.Results[len(ret.Results)-1].(*ast.Ident)
	return ok && last.Name == errVar.Name
}

// Check holds a scan to a table and returns one line per disagreement (none when they agree). A scan that found nothing is itself a problem: the instrument matched nothing.
func Check(methods []Method, table map[string]Class) []string {
	var problems []string
	if len(methods) == 0 {
		return []string{"the scan found no method whose first parameter is a context.Context: the instrument matched nothing"}
	}
	seen := map[string]bool{}
	for _, m := range methods {
		seen[m.Key] = true
		class, ok := table[m.Key]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("%s (%s) is not classified: say whether it is read, write, engine or admin", m.Key, m.File))
		case class != Read && class != Write && class != Engine && class != Admin:
			problems = append(problems, fmt.Sprintf("%s is classed %q, which is none of read, write, engine, admin", m.Key, class))
		case class == Write && !m.Guarded:
			problems = append(problems, fmt.Sprintf("%s is a write and does not begin with `if err := actor.RequireWritable(ctx); err != nil { return ..., err }`", m.Key))
		case (class == Read || class == Engine) && m.Guarded:
			problems = append(problems, fmt.Sprintf("%s is classed %s but begins with the write guard: a read-only view would be refused it", m.Key, class))
		}
	}
	var stale []string
	for k := range table {
		if !seen[k] {
			stale = append(stale, k)
		}
	}
	sort.Strings(stale)
	for _, k := range stale {
		problems = append(problems, fmt.Sprintf("%s is in the table but no such method or function exists (stale entry)", k))
	}
	return problems
}

// Writes lists the keys the table classes as write, sorted (for the behavioural tests, which drive each of them).
func Writes(table map[string]Class) []string {
	var out []string
	for k, c := range table {
		if c == Write {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
