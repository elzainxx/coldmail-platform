package jobs

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// THE STATEMENTS THAT JOIN A JOB'S ROWS TO ITS RESULTS (plan_guard.go). These tests are the gate of the rule: a statement of this package that joins rows to results is written as a set operation, or
// passes through the guard, or is on the list below with the reason it is neither. A new statement of that shape that is none of these fails here, and so does a listed one that is no longer there.
// What the database does with the statements is proven on the runner (tests/harness/jobs_plan_stats_test.go): this file reads the code, that one reads the plans and the clock.

// rowsToResults finds the shapes that join (or anti join, or semi join) a job's rows with its results in the text of a statement.
var rowsToResults = regexp.MustCompile(`(?is)(not\s+exists\s*\(\s*select\s+1\s+from\s+platform\.job_results|join\s+platform\.job_results|join\s+platform\.job_rows|\bin\s*\(\s*select\s+\w+\.item_ref\s+from\s+platform\.job_results)`)

// The two statements of the engine as they were when a 30,000-row job took 40 s to end: the control of the first test (the shape is found) and the text the harness replays.
const (
	oldMissingResults = `SELECT count(*) FROM platform.job_rows w WHERE w.job_id = $1::uuid AND w.state = 'pending'
		AND NOT EXISTS (SELECT 1 FROM platform.job_results r WHERE r.job_id = w.job_id AND r.item_ref = w.id)`
	oldCountsFrom = `CROSS JOIN LATERAL (SELECT count(*)::bigint AS n_rows, count(r.item_ref)::bigint AS n_results
		FROM platform.job_rows w LEFT JOIN platform.job_results r ON r.job_id = w.job_id AND r.item_ref = w.id WHERE w.job_id = j.id) c`
)

// The statements that count a whole job hold no join between its rows and its results and say EXCEPT instead; the control is that the shapes of the old statements are found by the same expression.
func TestWholeJobCountsHoldNoJoinBetweenRowsAndResults(t *testing.T) {
	for name, sql := range map[string]string{"missingResultsSQL": missingResultsSQL, "engineJobFrom": engineJobFrom, "engineJobByIDSQL": engineJobByIDSQL} {
		if m := rowsToResults.FindString(sql); m != "" {
			t.Errorf("%s joins the job's rows to its results (%q): a count of a whole job is a set difference (plan_guard.go, form 1)", name, m)
		}
		if !strings.Contains(sql, "EXCEPT") {
			t.Errorf("%s does not count the rows without a result as a set difference (no EXCEPT)", name)
		}
	}
	for name, sql := range map[string]string{"the old missingResults": oldMissingResults, "the old counts": oldCountsFrom} {
		if !rowsToResults.MatchString(sql) {
			t.Errorf("control: %s is a join of the rows to the results and the expression does not see it: the test above cannot fail", name)
		}
	}
}

// wholeJobJoins is every statement of this package, by the function or constant that holds it, that joins a job's rows to its results and is NOT a set operation: how it is kept from the nested loop that
// re-reads the results for every row, or why it cannot be one. "guarded" means the function passes the statement through guardedExec or readGuarded (checked below).
var wholeJobJoins = map[string]string{
	"PendingRows":             "guarded",
	"markNeverSubmittedItems": "guarded",
	"writePlatformEnd":        "guarded",
	"cancelMove":              "guarded",
	"recordResults":           "a PAGE of reported items (an array of at most money.MaxSettleItems) joined to the job's rows by their key, so the worst a plan does is page x job, never job x job; it runs in the transaction that settles the ledger, whose statements are the nested loops of primary-key probes that a guard would take away. Measured by the harness (jobs_plan_stats_test.go)",
	"applyUnknownChoice":      "the rows of a DRAFT job against the results of its SOURCE job, which ended before the draft was made (its statistics have had the minutes they need), on the user's own request; no step of the engine",
	"chainSource":             "the results of a SUCCEEDED source job read to chain a send from it, on the user's own request; the source ended before the chain was made and is read once, not by the engine",
}

// joinSites finds, in the source of one file, the owner (the function, or the constant or variable) of every string literal that joins rows to results, and for a function whether it calls the guard.
func joinSites(file, src string) (owners map[string]bool, guarded map[string]bool, err error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}
	owners, guarded = map[string]bool{}, map[string]bool{}
	visit := func(owner string, root ast.Node) {
		ast.Inspect(root, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.BasicLit:
				if v.Kind == token.STRING && rowsToResults.MatchString(v.Value) {
					owners[owner] = true
				}
			case *ast.SelectorExpr:
				if v.Sel.Name == "guardedExec" || v.Sel.Name == "readGuarded" {
					guarded[owner] = true
				}
			}
			return true
		})
	}
	for _, d := range f.Decls {
		switch v := d.(type) {
		case *ast.FuncDecl:
			visit(v.Name.Name, v)
		case *ast.GenDecl:
			if v.Tok != token.CONST && v.Tok != token.VAR {
				continue
			}
			for _, sp := range v.Specs {
				visit(sp.(*ast.ValueSpec).Names[0].Name, sp)
			}
		}
	}
	return owners, guarded, nil
}

// joinProblems is the whole check over a set of sources (file name to text) and a list: what it finds that is not listed, what is listed and not found, and what is listed as guarded and is not.
func joinProblems(sources map[string]string, list map[string]string) []string {
	var problems []string
	found, guarded := map[string]bool{}, map[string]bool{}
	names := make([]string, 0, len(sources))
	for n := range sources {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		o, g, err := joinSites(n, sources[n])
		if err != nil {
			problems = append(problems, n+": "+err.Error())
			continue
		}
		for k := range o {
			found[k] = true
		}
		for k := range g {
			guarded[k] = true
		}
	}
	for k := range found {
		why, listed := list[k]
		switch {
		case !listed:
			problems = append(problems, k+" joins a job's rows to its results and is neither a set operation, guarded nor listed with its reason (plan_guard.go)")
		case why == "guarded" && !guarded[k]:
			problems = append(problems, k+" is listed as guarded and calls neither guardedExec nor readGuarded")
		}
	}
	for k := range list {
		if !found[k] {
			problems = append(problems, k+" is listed and no statement of it joins rows to results any more: an entry that matches nothing")
		}
	}
	sort.Strings(problems)
	return problems
}

func TestEveryJoinOfRowsToResultsIsGuardedOrListedWithItsReason(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(".", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		sources[e.Name()] = string(b)
	}
	if len(sources) < 10 {
		t.Fatalf("read %d source files of the package: the instrument matched nothing", len(sources))
	}
	for _, p := range joinProblems(sources, wholeJobJoins) {
		t.Error(p)
	}
	// what the test did not look at, printed so that a green is not read as more than it is
	t.Logf("NOT CHECKED: statements built in another package (internal/admin reads a page of a job's items with its results; it is a page, not a job), SQL held in a variable the analysis cannot see a literal for, and whether a plan is good: only the runner's database says that")
}

// The control of the test above: the same check, fed sources that break each of its three rules, finds each one for its own reason, and finds nothing in a source that keeps them.
func TestJoinCheckFindsTheStatementsItIsMeantToFind(t *testing.T) {
	const join = "`INSERT INTO t SELECT 1 FROM platform.job_rows r WHERE NOT EXISTS (SELECT 1 FROM platform.job_results x WHERE x.item_ref = r.id)`"
	unlisted := "package p\nfunc newOne() { _ = " + join + " }\n"
	guardedOK := "package p\nfunc one(s *S) { s.guardedExec(" + join + ") }\n"
	guardedNot := "package p\nfunc one(s *S) { _ = " + join + " }\n"
	clean := "package p\nfunc one() { _ = `SELECT 1 FROM platform.job_rows` }\n"
	cases := []struct {
		name    string
		source  string
		list    map[string]string
		wantAny string // a fragment of the problem the check must report ("" : none)
	}{
		{"a join nobody listed", unlisted, map[string]string{}, "newOne joins a job's rows"},
		{"a listed join that is not guarded", guardedNot, map[string]string{"one": "guarded"}, "one is listed as guarded"},
		{"a listed entry that matches nothing", clean, map[string]string{"one": "a reason"}, "an entry that matches nothing"},
		{"a guarded join", guardedOK, map[string]string{"one": "guarded"}, ""},
		{"a join listed with its reason", unlisted, map[string]string{"newOne": "a reason"}, ""},
	}
	for _, c := range cases {
		got := joinProblems(map[string]string{"x.go": c.source}, c.list)
		switch {
		case c.wantAny == "" && len(got) != 0:
			t.Errorf("%s: reported %v, want nothing", c.name, got)
		case c.wantAny != "" && !strings.Contains(strings.Join(got, "\n"), c.wantAny):
			t.Errorf("%s: reported %v, want a problem naming %q", c.name, got, c.wantAny)
		}
	}
}
