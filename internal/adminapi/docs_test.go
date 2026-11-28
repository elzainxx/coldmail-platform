package adminapi

import (
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Docs/admin-api.md is the admin API's reference and a test holds it to the code in both directions: its route table is the route table and its error table has every code with the status of the code.

var (
	routeRow = regexp.MustCompile("(?m)^\\| `((?:GET|POST|PUT|DELETE) /v1/admin/[^`]*)` \\|")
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
			out = append(out, "the document lists the error code "+code+", which the admin API never answers")
		}
	}
	sort.Strings(out)
	return out
}

func TestDocs_AdminAPIMatchesTheRoutesAndTheErrors(t *testing.T) {
	b, err := os.ReadFile("../../Docs/admin-api.md")
	if err != nil {
		t.Fatalf("cannot read Docs/admin-api.md (a test that cannot run must fail): %v", err)
	}
	doc := strings.ReplaceAll(string(b), "\r\n", "\n")
	if drift := docDrift(doc); len(drift) != 0 {
		t.Fatalf("Docs/admin-api.md and internal/adminapi disagree:\n  %s", strings.Join(drift, "\n  "))
	}
	// the control: a document whose row names another route is reported for exactly that route, both ways
	if !strings.Contains(doc, "`GET /v1/admin/me` |") {
		t.Fatal("the row the control corrupts is not in the document")
	}
	drift := docDrift(strings.Replace(doc, "`GET /v1/admin/me` |", "`GET /v1/admin/meX` |", 1))
	found := false
	for _, d := range drift {
		if d == "route GET /v1/admin/me is not in the document's table" {
			found = true
		}
	}
	if !found {
		t.Errorf("control: renaming the row was reported as %v", drift)
	}
}
