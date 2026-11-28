package session

import (
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Docs/session-api.md is the session API's reference and a test holds it to the code in both directions: its route table is the route table and its error table has every code with the status of the
// code (the same instrument as internal/adminapi/docs_test.go).

var (
	routeRow = regexp.MustCompile("(?m)^\\| `((?:GET|POST|PUT|DELETE) /session/[^`]*)` \\|")
	errorRow = regexp.MustCompile("(?m)^\\| (\\d{3}) \\| `([a-z_]+)` \\|")
)

func docDrift(doc string) []string {
	var out []string
	docRoutes := map[string]bool{}
	for _, m := range routeRow.FindAllStringSubmatch(doc, -1) {
		docRoutes[m[1]] = true
	}
	if len(docRoutes) == 0 {
		return []string{"the document's route table has no rows"}
	}
	for _, r := range Routes() {
		if !docRoutes[r] {
			out = append(out, "route "+r+" is not in the document's table")
		}
		delete(docRoutes, r)
	}
	for r := range docRoutes {
		out = append(out, "the document lists "+r+", which is not a route")
	}
	got := map[string]string{}
	for _, m := range errorRow.FindAllStringSubmatch(doc, -1) {
		got[m[2]] = m[1]
	}
	if len(got) == 0 {
		return append(out, "the document's error table has no rows")
	}
	for code, status := range codeStatus {
		switch g, ok := got[code]; {
		case !ok:
			out = append(out, "error code "+code+" is not in the document's table")
		case g != strconv.Itoa(status):
			out = append(out, "error code "+code+": the document says "+g+", the code says "+strconv.Itoa(status))
		}
	}
	for code := range got {
		if _, ok := codeStatus[code]; !ok {
			out = append(out, "the document lists the error code "+code+", which the session API never answers")
		}
	}
	sort.Strings(out)
	return out
}

func TestDocs_SessionAPIMatchesTheRoutesAndTheErrors(t *testing.T) {
	b, err := os.ReadFile("../../Docs/session-api.md")
	if err != nil {
		t.Fatalf("cannot read Docs/session-api.md (a test that cannot run must fail): %v", err)
	}
	doc := strings.ReplaceAll(string(b), "\r\n", "\n")
	if drift := docDrift(doc); len(drift) != 0 {
		t.Fatalf("Docs/session-api.md and internal/session disagree:\n  %s", strings.Join(drift, "\n  "))
	}
	// floors: the instrument matched what it should
	if n := len(routeRow.FindAllString(doc, -1)); n != len(Routes()) {
		t.Fatalf("the document has %d route rows for %d routes", n, len(Routes()))
	}
	if n := len(errorRow.FindAllString(doc, -1)); n != len(codeStatus) {
		t.Fatalf("the document has %d error rows for %d codes", n, len(codeStatus))
	}

	// the controls: each kind of drift is reported, for exactly that thing
	has := func(drift []string, want string) bool {
		for _, d := range drift {
			if d == want {
				return true
			}
		}
		return false
	}
	mutate := func(old, new string) []string {
		t.Helper()
		if !strings.Contains(doc, old) {
			t.Fatalf("the text the control corrupts is not in the document: %q", old)
		}
		return docDrift(strings.Replace(doc, old, new, 1))
	}
	if d := mutate("| `POST /session/login` |", "| `POST /session/loginX` |"); !has(d, "route POST /session/login is not in the document's table") || !has(d, "the document lists POST /session/loginX, which is not a route") {
		t.Errorf("control: renaming a route row was reported as %v", d)
	}
	if d := mutate("| 403 | `csrf_refused` |", "| 401 | `csrf_refused` |"); !has(d, "error code csrf_refused: the document says 401, the code says 403") {
		t.Errorf("control: a changed status was reported as %v", d)
	}
	if d := mutate("| 403 | `csrf_refused` |", "| 403 | `csrf_refusedx` |"); !has(d, "error code csrf_refused is not in the document's table") || !has(d, "the document lists the error code csrf_refusedx, which the session API never answers") {
		t.Errorf("control: a renamed code was reported as %v", d)
	}
	if d := docDrift("# nothing here\n"); len(d) != 1 || !strings.Contains(d[0], "no rows") {
		t.Errorf("control: an empty document was reported as %v", d)
	}
}
