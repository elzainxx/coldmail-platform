package securityreview

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// SQL INJECTION (Docs/security-review.md, section 2.8). Every statement the platform sends is a constant with bind parameters; the one way a caller's text could reach a statement is Go code that BUILDS SQL
// from a string at run time. This test finds every such place syntactically and holds the list to the review:
//
//   - a call of fmt.Sprintf whose format (a literal, or a constant of the same package) looks like SQL, and
//   - a concatenation (+) with a literal that looks like SQL and an operand that is neither a literal nor a constant of the package.
//
// Each place found must be listed in sqlBuilders below with the reason it is safe (every value a bind parameter, only constant fragments concatenated); a place that is not listed fails, and a listed place
// that is no longer found fails too (an entry that matches nothing). The roots are internal/, cmd/ and tests/ (the harness tools), every non-test .go file.
//
// NOT CHECKED (printed by the test): SQL built through strings.Builder, strings.Join or append (the places that do are read by hand in the review: internal/admin/auditlog.go is the one, and it is the first entry
// below), SQL held in a variable the analysis cannot see a literal for, and files outside these roots.

var sqlWord = regexp.MustCompile(`(?is)(\bselect\b.+\bfrom\b|\binsert\s+into\b|\bupdate\b\s+\S+\s+\bset\b|\bdelete\s+from\b|\border\s+by\b|\bwhere\b[^"]*[=<>$]|\blimit\s+\$)`)

// sqlBuilders is the allowlist: the file, how many places it holds, and why each is safe.
var sqlBuilders = map[string]struct {
	n      int
	reason string
}{
	"internal/admin/auditlog.go":               {1, "auditQuery: only constant fragments are concatenated (the WHERE conditions with a `?` that becomes a numbered `$n`, joined by AND, then a constant ORDER BY and `LIMIT $n` with n the number of bind parameters); every value is a bind parameter in args"},
	"internal/jobs/retention.go":               {4, "the retention queries concatenate fmt.Sprintf(retentionDue, N): the format is a constant of this file whose only verb is the NUMBER of a bind parameter (`$%d`) and N is the literal 1 or 2; no value is formatted into the statement"},
	"tests/harness/jobscenario/send.go":        {1, "a test tool of the harness, never in the service: the verb is a schema name from schemaOf, which returns one of two constants"},
	"tests/harness/jobscenario/send_verify.go": {1, "a test tool of the harness, never in the service: the verb is a schema name from schemaOf, which returns one of two constants"},
}

type site struct{ file, what string }

// scan finds the SQL-building places of one Go source.
func scan(file string, src []byte, consts map[string]string) ([]site, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out []site
	lit := func(e ast.Expr) (string, bool) {
		switch v := e.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				return strings.Trim(v.Value, "`\""), true
			}
		case *ast.Ident:
			s, ok := consts[v.Name]
			return s, ok
		}
		return "", false
	}
	var flatten func(e ast.Expr) []ast.Expr
	flatten = func(e ast.Expr) []ast.Expr {
		if b, ok := e.(*ast.BinaryExpr); ok && b.Op == token.ADD {
			return append(flatten(b.X), flatten(b.Y)...)
		}
		if p, ok := e.(*ast.ParenExpr); ok {
			return flatten(p.X)
		}
		return []ast.Expr{e}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CallExpr:
			if sel, ok := v.Fun.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "fmt" && sel.Sel.Name == "Sprintf" && len(v.Args) > 0 {
					if s, ok := lit(v.Args[0]); ok && sqlWord.MatchString(s) {
						out = append(out, site{file, fmt.Sprintf("%s: fmt.Sprintf of an SQL format", fset.Position(v.Pos()))})
					}
				}
			}
		case *ast.BinaryExpr:
			if v.Op != token.ADD {
				return true
			}
			parts := flatten(v)
			var sqlLit, dynamic bool
			for _, p := range parts {
				if s, ok := lit(p); ok {
					if sqlWord.MatchString(s) {
						sqlLit = true
					}
					continue
				}
				dynamic = true
			}
			if sqlLit && dynamic {
				out = append(out, site{file, fmt.Sprintf("%s: a concatenation of SQL with a value that is not a literal or a constant", fset.Position(v.Pos()))})
			}
			return false // the whole chain was judged once; its sub-chains are not new places
		}
		return true
	})
	return out, nil
}

// packageConsts reads the string constants of every non-test file of a directory (name -> value; a constant built from literals and other constants is resolved when it can be).
func packageConsts(dir string) map[string]string {
	consts := map[string]string{}
	entries, _ := os.ReadDir(dir)
	var files []*ast.File
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err == nil {
			files = append(files, f)
		}
	}
	var eval func(e ast.Expr) (string, bool)
	eval = func(e ast.Expr) (string, bool) {
		switch v := e.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				return strings.Trim(v.Value, "`\""), true
			}
		case *ast.Ident:
			s, ok := consts[v.Name]
			return s, ok
		case *ast.BinaryExpr:
			if v.Op == token.ADD {
				x, ok1 := eval(v.X)
				y, ok2 := eval(v.Y)
				return x + y, ok1 && ok2
			}
		case *ast.ParenExpr:
			return eval(v.X)
		}
		return "", false
	}
	for pass := 0; pass < 4; pass++ { // a constant may be built from one declared later
		for _, f := range files {
			for _, d := range f.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.CONST && gd.Tok != token.VAR {
					continue
				}
				for _, sp := range gd.Specs {
					vs := sp.(*ast.ValueSpec)
					for i, name := range vs.Names {
						if i < len(vs.Values) {
							if s, ok := eval(vs.Values[i]); ok {
								consts[name.Name] = s
							}
						}
					}
				}
			}
		}
	}
	// A NAME that is declared at package level (a constant, or a variable set once at start-up from constants: engineJobColumns), or a constant declared inside a function, is not a caller's value: it is
	// recorded with an empty value so that a concatenation with it is not an injection shape. A parameter, a local variable and a field are NOT recorded: those are where a caller's text comes from.
	for _, f := range files {
		for _, d := range f.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && (gd.Tok == token.CONST || gd.Tok == token.VAR) {
				for _, sp := range gd.Specs {
					for _, name := range sp.(*ast.ValueSpec).Names {
						if _, known := consts[name.Name]; !known {
							consts[name.Name] = ""
						}
					}
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if gd, ok := n.(*ast.GenDecl); ok && gd.Tok == token.CONST {
				for _, sp := range gd.Specs {
					for _, name := range sp.(*ast.ValueSpec).Names {
						if _, known := consts[name.Name]; !known {
							consts[name.Name] = ""
						}
					}
				}
			}
			return true
		})
	}
	return consts
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// scanTree scans every non-test Go file of the roots and returns the sites by file (slash-separated path from the repository root).
func scanTree(t *testing.T, root string, dirs ...string) (map[string][]site, int) {
	t.Helper()
	found := map[string][]site{}
	files := 0
	constCache := map[string]map[string]string{}
	for _, d := range dirs {
		err := filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				if e.Name() == "node_modules" || e.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			dir := filepath.Dir(p)
			if constCache[dir] == nil {
				constCache[dir] = packageConsts(dir)
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			ss, err := scan(rel, src, constCache[dir])
			if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			files++
			if len(ss) > 0 {
				found[rel] = ss
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found, files
}

func TestSQLBuild_EveryPlaceThatBuildsSQLAtRunTimeIsListedWithItsReason(t *testing.T) {
	found, files := scanTree(t, repoRoot(t), "internal", "cmd", "tests")
	if files < 300 {
		t.Fatalf("the scan read %d Go files: the instrument matched too little", files)
	}
	var problems []string
	for file, sites := range found {
		want, ok := sqlBuilders[file]
		switch {
		case !ok:
			for _, s := range sites {
				problems = append(problems, "NOT LISTED: "+s.what)
			}
		case len(sites) != want.n:
			problems = append(problems, fmt.Sprintf("%s holds %d places, the list says %d:\n      %s", file, len(sites), want.n, strings.Join(func() []string {
				var w []string
				for _, s := range sites {
					w = append(w, s.what)
				}
				return w
			}(), "\n      ")))
		}
	}
	for file := range sqlBuilders {
		if _, ok := found[file]; !ok {
			problems = append(problems, file+" is listed and builds no SQL any more: remove the entry")
		}
	}
	sort.Strings(problems)
	if len(problems) != 0 {
		t.Fatalf("places that build SQL at run time and the list disagree (%d files read):\n  %s", files, strings.Join(problems, "\n  "))
	}
	t.Logf("%d Go files read; %d files build SQL at run time, all listed. NOT CHECKED: SQL built through strings.Builder, strings.Join or append (read by hand: internal/admin/auditlog.go), SQL in a variable the analysis sees no literal for", files, len(found))
}

// THE CONTROLS: the detector flags the three shapes of an injection and passes the constant ones.
func TestSQLBuild_TheDetectorFlagsAnInjectionAndPassesAConstant(t *testing.T) {
	consts := map[string]string{"stmt": "SELECT id FROM platform.jobs WHERE id = $%d"}
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"a value formatted into a statement", `package p
import "fmt"
func f(user string) string { return fmt.Sprintf("SELECT id FROM platform.jobs WHERE owner = '%s'", user) }`, 1},
		{"a value concatenated into a statement", `package p
func f(user string) string { return "SELECT id FROM platform.jobs WHERE owner = '" + user + "'" }`, 1},
		{"a constant statement formatted with a parameter number", `package p
import "fmt"
func f() string { return fmt.Sprintf(stmt, 1) }`, 1}, // flagged: it is the retention shape, which is why it is LISTED with its reason
		{"constants concatenated", `package p
const a = "SELECT 1 FROM x"
const b = " WHERE y = $1"
func f() string { return a + b }`, 0},
		{"a log message that is not SQL", `package p
func f(who string) string { return "updated from " + who }`, 0},
		{"a statement that is one literal", `package p
func f() string { return "SELECT id FROM platform.jobs WHERE id = $1" }`, 0},
	}
	for _, c := range cases {
		got, err := scan("x.go", []byte(c.src), consts)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(got) != c.want {
			t.Errorf("%s: %d places found, want %d: %v", c.name, len(got), c.want, got)
		}
	}
}
