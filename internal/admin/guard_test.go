package admin

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// THE SESSION GUARD, read from the SOURCE (Phase 8, A3). Docs/phase-8-spec.md, decision 2: every admin route needs a live platform.admin_sessions row for the token's session, checked in the store's transaction
// together with the active-administrator check, in ONE place. This file holds that to the code three ways, each with a paired control that fails when the property breaks:
//
//  1. every exported method of Store and Acting either reaches Tx (through the call graph of this package) or is named in the table below with the reason it need not;
//  2. Tx asks for the session: it calls run with needSession true, run refuses with ErrNoSession when the session is not live, and the statement it runs names platform.admin_sessions with the three conditions
//     of a live row (not revoked, not past its end by the database clock, the same administrator);
//  3. txNoSession (the check without the session) is called from enrolment.go alone, and the exported methods of Enrolment are the closed list below.
//
// NOT CHECKED, stated: that a method's SQL is right (the harness, against a real database, calls every method with no session, a revoked, an expired and another administrator's session and with a live one);
// that the call graph's name matching does not mistake a method of another package for one of this (a selector is resolved by its name alone, which can only make a method look guarded, never the reverse; the
// harness is the check of that).

// guardExempt names the exported methods of Store and Acting that do not reach Tx, each with its reason. A stale entry (a method that no longer exists or now reaches Tx) fails the test.
var guardExempt = map[string]string{
	"Store.Tx":                   "the guard itself",
	"Store.Authenticate":         "the middleware's question: it asks the same statement (sqlActiveAdmin) with the session, and answers ErrNoSession itself",
	"Store.Pool":                 "an accessor: no statement",
	"Store.Fail":                 "an accessor: scrubs an error",
	"Store.Enrolment":            "an accessor: returns the pre-session half, which the next test holds",
	"Store.WriteAuditIn":         "writes in the transaction its caller opened with Tx",
	"Store.CloseExpired":         "the periodic sweep of every administrator's expired windows: it acts for no administrator",
	"Store.ResolveImpersonation": "the user API's question: its one statement (sqlResolve) asks for the live session itself, and the test below holds that",
}

// enrolmentMethods is the closed list of the exported methods of Enrolment (the only callers of txNoSession).
var enrolmentMethods = []string{"Enrolment.CheckCode", "Enrolment.CompleteVerification", "Enrolment.FactorState", "Enrolment.RegisterFactor", "Enrolment.RevokeSession", "Enrolment.Standing"}

type decl struct {
	key   string // Recv.Name or Name
	base  string
	file  string
	calls map[string]bool // the names called (identifiers and selectors), whatever they are
	lits  []string        // the names of the constants and values it mentions (identifiers)
	exp   bool
	recv  string
}

func parsePackage(t *testing.T, sources map[string]string) []decl {
	t.Helper()
	var out []decl
	for file, src := range sources {
		f, err := parser.ParseFile(token.NewFileSet(), file, src, 0)
		if err != nil {
			t.Fatalf("cannot parse %s (a test that cannot run must fail): %v", file, err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			recv := ""
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				switch x := fn.Recv.List[0].Type.(type) {
				case *ast.StarExpr:
					if id, ok := x.X.(*ast.Ident); ok {
						recv = id.Name
					}
				case *ast.Ident:
					recv = x.Name
				}
			}
			key := fn.Name.Name
			if recv != "" {
				key = recv + "." + key
			}
			dd := decl{key: key, base: fn.Name.Name, file: filepath.Base(file), calls: map[string]bool{}, exp: fn.Name.IsExported(), recv: recv}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					switch fun := x.Fun.(type) {
					case *ast.Ident:
						dd.calls[fun.Name] = true
					case *ast.SelectorExpr:
						dd.calls[fun.Sel.Name] = true
					}
				case *ast.Ident:
					dd.lits = append(dd.lits, x.Name)
				}
				return true
			})
			out = append(out, dd)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

func readPackage(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	src := map[string]string{}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		src[n] = string(b)
	}
	if len(src) < 10 {
		t.Fatalf("found %d source files of internal/admin: the instrument matched too little", len(src))
	}
	return src
}

// unguarded lists the exported methods of Store and Acting that neither reach Tx nor are in the exempt table, and the table's stale entries.
func unguarded(decls []decl, exempt map[string]string) (missing, stale []string) {
	byBase := map[string][]int{}
	for i, d := range decls {
		byBase[d.base] = append(byBase[d.base], i)
	}
	reaches := func(start int) bool {
		seen := map[int]bool{start: true}
		queue := []int{start}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for name := range decls[cur].calls {
				for _, j := range byBase[name] {
					if decls[j].key == "Store.Tx" {
						return true
					}
					if !seen[j] {
						seen[j] = true
						queue = append(queue, j)
					}
				}
			}
		}
		return false
	}
	exists := map[string]bool{}
	for i, d := range decls {
		if !d.exp || (d.recv != "Store" && d.recv != "Acting") {
			continue
		}
		exists[d.key] = true
		_, isExempt := exempt[d.key]
		switch r := reaches(i); {
		case !r && !isExempt:
			missing = append(missing, d.key)
		case r && isExempt && d.key != "Store.Tx" && d.key != "Store.WriteAuditIn" && d.key != "Store.Authenticate" && d.key != "Store.ResolveImpersonation":
			stale = append(stale, d.key+" (reaches Tx now)")
		}
	}
	for k := range exempt {
		if !exists[k] {
			stale = append(stale, k+" (no such method)")
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	return missing, stale
}

func TestGuard_EveryExportedMethodOfTheStoreReachesTxOrIsNamedWithItsReason(t *testing.T) {
	decls := parsePackage(t, readPackage(t))
	n := 0
	for _, d := range decls {
		if d.exp && (d.recv == "Store" || d.recv == "Acting") {
			n++
		}
	}
	if n < 40 {
		t.Fatalf("found %d exported methods of Store and Acting: the instrument matched too little", n)
	}
	missing, stale := unguarded(decls, guardExempt)
	if len(missing) != 0 || len(stale) != 0 {
		t.Fatalf("methods that skip the session guard (they neither reach Store.Tx nor are named in guardExempt): %v; stale entries of guardExempt: %v", missing, stale)
	}

	// THE CONTROL: a method that does its own transaction and never calls Tx is found, and so is a stale entry
	src := readPackage(t)
	src["control.go"] = "package admin\nimport \"context\"\nfunc (s *Store) SkipsTheGuard(ctx context.Context, adminID string) error {\n\t_, err := s.pool.Begin(ctx)\n\treturn err\n}\n"
	missing, _ = unguarded(parsePackage(t, src), guardExempt)
	if len(missing) != 1 || missing[0] != "Store.SkipsTheGuard" {
		t.Fatalf("control: a method that never calls Tx was reported as %v", missing)
	}
	src["control.go"] = "package admin\nimport \"context\"\nfunc (s *Store) GoesThroughTx(ctx context.Context, adminID string) error {\n\treturn s.Tx(ctx, adminID, nil)\n}\n"
	if missing, _ = unguarded(parsePackage(t, src), guardExempt); len(missing) != 0 {
		t.Fatalf("control: a method that calls Tx was reported as %v", missing)
	}
	exempt := map[string]string{}
	for k, v := range guardExempt {
		exempt[k] = v
	}
	exempt["Store.GhostMethod"] = "x"
	if _, stale = unguarded(decls, exempt); len(stale) != 1 {
		t.Fatalf("control: a stale exemption was reported as %v", stale)
	}
}

// txProblems reads admin.go and session.go (as text) and says what is wrong with how Tx asks for the session.
func txProblems(t *testing.T, src map[string]string) []string {
	t.Helper()
	var problems []string
	decls := parsePackage(t, map[string]string{"admin.go": src["admin.go"]})
	find := func(key string) *decl {
		for i := range decls {
			if decls[i].key == key {
				return &decls[i]
			}
		}
		return nil
	}
	tx, run := find("Store.Tx"), find("Store.run")
	if tx == nil || run == nil {
		return []string{"Store.Tx or Store.run is missing"}
	}
	if !tx.calls["run"] {
		problems = append(problems, "Tx does not call run")
	}
	// Tx passes needSession TRUE: read the call's third argument from the syntax tree
	f, err := parser.ParseFile(token.NewFileSet(), "admin.go", src["admin.go"], 0)
	if err != nil {
		return []string{"cannot parse admin.go"}
	}
	passesTrue := false
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Tx" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "run" && len(c.Args) >= 3 {
					if id, ok := c.Args[2].(*ast.Ident); ok && id.Name == "true" {
						passesTrue = true
					}
				}
			}
			return true
		})
	}
	if !passesTrue {
		problems = append(problems, "Tx does not call run(ctx, adminID, true, fn)")
	}
	mentions := func(d *decl, name string) bool {
		for _, l := range d.lits {
			if l == name {
				return true
			}
		}
		return false
	}
	if !mentions(run, "ErrNoSession") || !mentions(run, "needSession") || !mentions(run, "sqlActiveAdmin") || !mentions(run, "sessionArg") {
		problems = append(problems, "run does not refuse with ErrNoSession on needSession, or does not ask sqlActiveAdmin with the session")
	}
	// the statement: the three conditions of a live row, in the one SELECT that reads the administrator
	i := strings.Index(src["admin.go"], "const sqlActiveAdmin = `")
	if i < 0 {
		return append(problems, "sqlActiveAdmin is missing")
	}
	stmt := src["admin.go"][i:]
	if j := strings.Index(stmt[len("const sqlActiveAdmin = `"):], "`"); j >= 0 {
		stmt = stmt[:j+len("const sqlActiveAdmin = `")]
	}
	for _, want := range []string{"platform.admin_sessions", "s.session_id = $2::uuid", "s.admin_id = a.id", "s.revoked_at IS NULL", "s.expires_at > now()", "a.disabled_at IS NULL"} {
		if !strings.Contains(stmt, want) {
			problems = append(problems, "sqlActiveAdmin does not say "+want)
		}
	}
	return problems
}

func TestGuard_TxAsksForTheLiveSessionInTheStatementThatReadsTheAdministrator(t *testing.T) {
	src := readPackage(t)
	if p := txProblems(t, src); len(p) != 0 {
		t.Fatalf("Tx and the session check: %v", p)
	}
	// THE CONTROLS: each way of dropping the check is seen
	for name, mutate := range map[string]func(string) string{
		"Tx passes needSession false": func(s string) string {
			return strings.Replace(s, "return s.run(ctx, adminID, true, fn)", "return s.run(ctx, adminID, false, fn)", 1)
		},
		"run stops refusing": func(s string) string { return strings.Replace(s, "if needSession && !live {", "if false {", 1) },
		"the statement forgets revoked_at": func(s string) string {
			return strings.Replace(s, "AND s.revoked_at IS NULL AND s.expires_at > now())\n\tFROM platform.admins a", "AND s.expires_at > now())\n\tFROM platform.admins a", 1)
		},
		"the statement forgets the end": func(s string) string {
			return strings.Replace(s, "s.revoked_at IS NULL AND s.expires_at > now())\n\tFROM platform.admins a", "s.revoked_at IS NULL)\n\tFROM platform.admins a", 1)
		},
		"the statement forgets whose session it is": func(s string) string {
			return strings.Replace(s, "AND s.admin_id = a.id AND s.revoked_at IS NULL AND s.expires_at > now())\n\tFROM platform.admins a", "AND s.revoked_at IS NULL AND s.expires_at > now())\n\tFROM platform.admins a", 1)
		},
	} {
		mutated := map[string]string{}
		for k, v := range src {
			mutated[k] = v
		}
		mutated["admin.go"] = mutate(src["admin.go"])
		if mutated["admin.go"] == src["admin.go"] {
			t.Fatalf("control %q: the mutation changed nothing, so it proves nothing", name)
		}
		if len(txProblems(t, mutated)) == 0 {
			t.Errorf("control %q: the check did not notice", name)
		}
	}
}

func TestGuard_TxNoSessionIsCalledFromTheEnrolmentFileAloneAndTheEnrolmentMethodsAreTheClosedList(t *testing.T) {
	src := readPackage(t)
	decls := parsePackage(t, src)
	callers := func(decls []decl) []string {
		var out []string
		for _, d := range decls {
			if d.calls["txNoSession"] && d.file != "enrolment.go" {
				out = append(out, d.key+" in "+d.file)
			}
		}
		return out
	}
	if c := callers(decls); len(c) != 0 {
		t.Fatalf("txNoSession (the administrator check WITHOUT the session) is called from outside enrolment.go: %v", c)
	}
	used := false
	for _, d := range decls {
		if d.calls["txNoSession"] && d.file == "enrolment.go" {
			used = true
		}
	}
	if !used {
		t.Fatal("nothing in enrolment.go calls txNoSession: the instrument matched nothing")
	}
	var methods []string
	for _, d := range decls {
		if d.recv == "Enrolment" && d.exp {
			methods = append(methods, d.key)
		}
	}
	sort.Strings(methods)
	if strings.Join(methods, ",") != strings.Join(enrolmentMethods, ",") {
		t.Fatalf("the exported methods of Enrolment are %v, the closed list is %v: a method added to the pre-session half must be named here, with a reason it needs no session", methods, enrolmentMethods)
	}
	// THE CONTROL: a store method that reaches for txNoSession from another file is found
	src["control.go"] = "package admin\nimport (\"context\"\n\"github.com/jackc/pgx/v5\")\nfunc (s *Store) Sneaky(ctx context.Context, adminID string) error {\n\treturn s.txNoSession(ctx, adminID, func(tx pgx.Tx, a Admin) error { return nil })\n}\n"
	if c := callers(parsePackage(t, src)); len(c) != 1 {
		t.Fatalf("control: a call of txNoSession from another file was reported as %v", c)
	}
}

func TestSessionContext_CarriesOnlyACanonicalUUIDAndAnythingElseIsNoSession(t *testing.T) {
	const id = "5e55e550-0000-4000-8000-0000000000a1"
	if got := SessionFrom(WithSession(context.Background(), id)); got != id {
		t.Fatalf("the session came back as %q", got)
	}
	if got := SessionFrom(WithSession(context.Background(), "  5E55E550-0000-4000-8000-0000000000A1 ")); got != id {
		t.Fatalf("a spelling with upper case and spaces came back as %q, want the canonical one", got)
	}
	for _, bad := range []string{"", "x", "5e55e550-0000-4000-8000-0000000000a", "5e55e550-0000-4000-8000-0000000000a1; DROP", "'5e55e550-0000-4000-8000-0000000000a1'", "{5e55e550-0000-4000-8000-0000000000a1}"} {
		if got := SessionFrom(WithSession(context.Background(), bad)); got != "" {
			t.Errorf("%q was carried as the session %q", bad, got)
		}
	}
	if SessionFrom(context.Background()) != "" || sessionArg(context.Background()) != nil {
		t.Error("a context with no session must carry none (and ask the database with NULL)")
	}
	if sessionArg(WithSession(context.Background(), id)) != id {
		t.Error("a session must be handed to the statement as its id")
	}
}
