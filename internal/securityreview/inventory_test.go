package securityreview

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/api"
	"github.com/coldmail-platform/platform/internal/ratelimit"
	"github.com/coldmail-platform/platform/internal/session"
	"github.com/coldmail-platform/platform/internal/unsubscribe/endpoint"
)

// THE INVENTORY OF PUBLIC ROUTES (Docs/security-review.md, section 1). The routers are the truth: api.Routes, adminapi.Routes, session.Routes, endpoint.Routes, plus the three things no router lists (the
// two probes and the web app's catch-all). The review must hold exactly those rows, and for each of them the columns that the code decides (who may call it, the body cap, the rate-limit class and the
// header class) must be what this file says, so that a route moved into another class, or a new route, is a failure of THIS test until the review says so.

const reviewPath = "../../Docs/security-review.md"

// docRow is one row of the inventory: | Route | Caller | Body | Timeout | Rate limit | Headers | Logs |
type docRow struct {
	Route, Caller, Body, Timeout, Limit, Headers, Logs string
}

// inventoryRow matches a row of the inventory table: its first cell is a backticked "METHOD /path".
var inventoryRow = regexp.MustCompile("^\\| `((?:GET|POST|PUT|PATCH|DELETE|HEAD|ANY) [^`]+)` \\|")

func readReview(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.FromSlash(reviewPath))
	if err != nil {
		t.Fatalf("cannot read the security review (a test that cannot run must fail): %v", err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func splitCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(strings.Trim(strings.TrimSpace(cells[i]), "`"))
	}
	return cells
}

// parseInventory reads the rows of the inventory table out of the document: duplicates and malformed rows are errors, never skipped.
func parseInventory(md string) (map[string]docRow, []string) {
	var problems []string
	rows := map[string]docRow{}
	for _, l := range strings.Split(md, "\n") {
		if !inventoryRow.MatchString(l) {
			continue
		}
		c := splitCells(l)
		if len(c) != 7 {
			problems = append(problems, fmt.Sprintf("the row %q has %d cells, want 7", l, len(c)))
			continue
		}
		r := docRow{Route: c[0], Caller: c[1], Body: c[2], Timeout: c[3], Limit: c[4], Headers: c[5], Logs: c[6]}
		if _, dup := rows[r.Route]; dup {
			problems = append(problems, r.Route+" is in the inventory twice")
		}
		rows[r.Route] = r
	}
	return rows, problems
}

// route is one public route as the code lists it.
type route struct{ Method, Pattern string }

func (r route) String() string { return r.Method + " " + r.Pattern }

// the routes no router lists: the two probes (they answer every verb) and the web app (GET and HEAD of every other path)
var unrouted = []route{{"ANY", "/healthz"}, {"ANY", "/readyz"}, {"GET", "/"}}

// codeRoutes is every public route of the service, from the routers.
func codeRoutes() []route {
	var out []route
	add := func(list []string) {
		for _, s := range list {
			m, p, _ := strings.Cut(s, " ")
			out = append(out, route{m, p})
		}
	}
	add(api.Routes())
	add(adminapi.Routes())
	add(session.Routes())
	add(endpoint.Routes())
	return append(out, unrouted...)
}

// The values of the columns the code decides. They are the review's own claims, written once here and checked against the document, and each is held to the code by a test of its own package (named in the
// review's "How each column is held"): the route sweeps of internal/api and internal/adminapi (every route behind the gate), internal/session's limits tests, the endpoint's, and this package's header table.
func expected(r route) (caller, body, limit, headers string) {
	p := r.Pattern
	switch {
	case strings.HasPrefix(p, "/v1/admin/"):
		caller, limit, headers = "admin", "admin+api_anon", "api"
	case strings.HasPrefix(p, "/v1/"):
		caller, limit, headers = "user", "api_user+api_anon", "api"
	case strings.HasPrefix(p, "/u/"):
		caller, limit, headers = "recipient", "unsubscribe_ip", "unsubscribe-page"
	case strings.HasPrefix(p, "/session/"):
		headers = "api"
		switch p {
		case "/session/login":
			caller, limit = "anonymous", "login_ip+login_account"
		case "/session/forgot":
			caller, limit = "anonymous", "session_ip+forgot_account"
		case "/session/set-password":
			caller, limit = "anonymous", "session_ip"
		case "/session/refresh":
			caller, limit = "cookie", "refresh_ip"
		case "/session/logout":
			caller, limit = "cookie", "session_ip"
		case "/session/mfa/verify":
			caller, limit = "user", "session_ip+mfa_user"
		default: // /session/password, /session/mfa/enroll, /session/me
			caller, limit = "user", "session_ip"
		}
	case p == "/healthz" || p == "/readyz":
		caller, limit, headers = "anonymous", "none", "api"
	default: // the web app
		caller, limit, headers = "anonymous", "none", "app"
	}
	switch {
	case r.Method == "GET" || r.Method == "HEAD" || r.Method == "ANY":
		body = "none"
	case r.Method == "POST" && p == "/v1/jobs", p == "/v1/suppressions/import":
		body = "64 MiB"
	case p == "/v1/templates/check":
		body = "8 MiB"
	case p == "/v1/m3/accounts/bulk":
		body = "1 MiB"
	case strings.HasPrefix(p, "/u/"):
		body = "1 KiB"
	default:
		body = "64 KiB"
	}
	return
}

func TestInventory_EveryRouteOfEveryRouterIsInTheReviewAndNothingElseIs(t *testing.T) {
	rows, problems := parseInventory(readReview(t))
	routes := codeRoutes()
	// the floors: an instrument that matched nothing is red
	if len(routes) < 60 {
		t.Fatalf("the routers list only %d routes: the instrument matched too little", len(routes))
	}
	if len(rows) < len(routes) {
		problems = append(problems, fmt.Sprintf("the inventory has %d rows for %d routes", len(rows), len(routes)))
	}
	seen := map[string]bool{}
	for _, r := range routes {
		key := r.String()
		if seen[key] {
			t.Fatalf("%s is in the routers twice", key)
		}
		seen[key] = true
		row, ok := rows[key]
		if !ok {
			caller, body, limit, headers := expected(r)
			problems = append(problems, fmt.Sprintf("the route %s is not in the review's inventory (a row would start: | `%s` | %s | %s | ... | %s | %s | ... |)", key, key, caller, body, limit, headers))
			continue
		}
		caller, body, limit, headers := expected(r)
		for _, c := range []struct{ what, got, want string }{{"caller", row.Caller, caller}, {"body", row.Body, body}, {"rate limit", row.Limit, limit}, {"headers", row.Headers, headers}} {
			if c.got != c.want {
				problems = append(problems, fmt.Sprintf("%s: the review says %s %q, the code says %q", key, c.what, c.got, c.want))
			}
		}
		if row.Timeout == "" || row.Logs == "" {
			problems = append(problems, key+": the timeout or the logs column is empty")
		}
	}
	for key := range rows {
		if !seen[key] {
			problems = append(problems, "the review lists "+key+", which is not a route of any router")
		}
	}
	sort.Strings(problems)
	if len(problems) != 0 {
		t.Fatalf("Docs/security-review.md and the routers disagree (%d problems):\n  %s", len(problems), strings.Join(problems, "\n  "))
	}
	t.Logf("the inventory holds %d routes: %d of the job API, %d of the admin API, %d of the session, %d of the unsubscribe endpoint and %d unrouted",
		len(routes), len(api.Routes()), len(adminapi.Routes()), len(session.Routes()), len(endpoint.Routes()), len(unrouted))
}

func TestInventory_EveryRateLimitClassIsUsedAndOnlyClassesAreNamed(t *testing.T) {
	rows, _ := parseInventory(readReview(t))
	if len(rows) == 0 {
		t.Fatal("found no inventory rows: the instrument matched nothing")
	}
	valid := map[string]bool{"none": true}
	for _, c := range ratelimit.Classes() {
		valid[string(c)] = true
	}
	used := map[string]bool{}
	for _, r := range rows {
		for _, c := range strings.Split(r.Limit, "+") {
			if !valid[c] {
				t.Errorf("%s names the rate limit class %q, which is not one of ratelimit.Classes()", r.Route, c)
			}
			used[c] = true
		}
	}
	for _, c := range ratelimit.Classes() {
		if !used[string(c)] {
			t.Errorf("the rate limit class %s is in no row of the inventory: a class nobody documented", c)
		}
	}
}

// The controls of the instrument: a document with a route missing, an extra route, a wrong cell and a duplicate is reported for exactly that, so the test above can fail.
func TestInventory_TheInstrumentGoesRedOnEveryKindOfDrift(t *testing.T) {
	md := readReview(t)
	rows, problems := parseInventory(md)
	if len(problems) != 0 || len(rows) == 0 {
		t.Fatalf("the control needs a good document: %v (%d rows)", problems, len(rows))
	}
	const target = "POST /v1/jobs"
	var line string
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "| `"+target+"` |") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("the control row %s is not in the review", target)
	}
	check := func(doc string) []string {
		r, p := parseInventory(doc)
		for _, rt := range codeRoutes() {
			row, ok := r[rt.String()]
			if !ok {
				p = append(p, "missing "+rt.String())
				continue
			}
			caller, body, limit, headers := expected(rt)
			if row.Caller != caller || row.Body != body || row.Limit != limit || row.Headers != headers {
				p = append(p, "differs "+rt.String())
			}
		}
		for k := range r {
			found := false
			for _, rt := range codeRoutes() {
				found = found || rt.String() == k
			}
			if !found {
				p = append(p, "extra "+k)
			}
		}
		return p
	}
	if got := check(md); len(got) != 0 {
		t.Fatalf("the control document is not clean: %v", got)
	}
	for name, c := range map[string]struct{ doc, want string }{
		"a route missing":     {strings.Replace(md, line+"\n", "", 1), "missing " + target},
		"a route that is not": {strings.Replace(md, line+"\n", line+"\n"+strings.Replace(line, "`"+target+"`", "`GET /v1/not-a-route`", 1)+"\n", 1), "extra GET /v1/not-a-route"},
		"a wrong body cap":    {strings.Replace(md, line, strings.Replace(line, "64 MiB", "64 KiB", 1), 1), "differs " + target},
		"a wrong class":       {strings.Replace(md, line, strings.Replace(line, "api_user+api_anon", "none", 1), 1), "differs " + target},
		"a duplicate row":     {strings.Replace(md, line+"\n", line+"\n"+line+"\n", 1), "in the inventory twice"},
	} {
		got := check(c.doc)
		found := false
		for _, g := range got {
			found = found || strings.Contains(g, c.want)
		}
		if name == "a duplicate row" { // the duplicate is a parse problem, reported by parseInventory itself
			_, pp := parseInventory(c.doc)
			found = len(pp) == 1 && strings.Contains(pp[0], c.want)
		}
		if !found {
			t.Errorf("%s: the report is %v, want it to say %q", name, got, c.want)
		}
	}
}
