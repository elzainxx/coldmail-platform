//go:build harness

package harness

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/api"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/suppress"
	"github.com/coldmail-platform/platform/internal/tenant"
	"github.com/coldmail-platform/platform/internal/usersettings"
)

// Helpers of the read-only impersonation tests (Phase 7, chunk C7: admin_impersonation_*_test.go). Every name starts with `imp` so that it cannot clash with the other files of this package. The tests are named
// TestAdmin_... so that the db-tests workflow runs them (they need a real Postgres and no module).
//
// The shape: a migrated scratch database of its own (newMnyEnv: three customers A, B, C and two administrators, who are users too), a SUPERUSER connection to it (e.admin: seeding, observing, and moving a
// window into the past, which no application role can do), the admin store and the job store over a pool of REAL logins as platform_app, and, for the API tests, the user API mounted over the real stores.

// impStore is the admin store of a fresh scratch database.
func impStore(t *testing.T) (*mnyEnv, *admin.Store) {
	t.Helper()
	e := newMnyEnv(t)
	return e, admin.New(e.pool)
}

// impStart opens an impersonation of the target by the administrator and fails the test on an error.
func impStart(t *testing.T, adm *admin.Store, adminID, userID string, ttl time.Duration) admin.Impersonation {
	t.Helper()
	im, err := adm.StartImpersonation(testCtx(t), adminID, userID, "support ticket 4711: the account does not show a job", ttl)
	if err != nil {
		t.Fatalf("StartImpersonation(%s as %s): %v", userID, adminID, err)
	}
	return im
}

// impPast moves the window of an OPEN impersonation into the past, as only the owner can: the guard trigger that refuses a change of the window is switched off for the one statement (the way the job tests move a
// deadline). started_at moves with expires_at so that the table's own CHECKs still hold.
func impPast(t *testing.T, e *mnyEnv, id string) {
	t.Helper()
	ctx := testCtx(t)
	tx, err := e.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, sql := range []string{
		"ALTER TABLE platform.impersonations DISABLE TRIGGER impersonations_guard_update",
		"UPDATE platform.impersonations SET started_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE id = '" + id + "' AND ended_at IS NULL",
		"ALTER TABLE platform.impersonations ENABLE TRIGGER impersonations_guard_update",
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("moving the window of %s into the past: %v\n  sql: %s", id, err, sql)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// impEndRows is how many `impersonation.end` rows the audit log holds for the impersonation.
func impEndRows(e *mnyEnv, id string) int64 {
	return e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'impersonation.end' AND target_id = $1", id)
}

// impState is the row as one line: ended_by (empty while open), whether it is closed, the count of requests.
func impState(e *mnyEnv, id string) string {
	return e.str("SELECT coalesce(ended_by, '') || '|' || (ended_at IS NOT NULL)::text || '|' || requests::text FROM platform.impersonations WHERE id = $1", id)
}

// impInvariant is the audit rule of the whole table, asked of the database: every row has exactly one `impersonation.start` row, every CLOSED row exactly one `impersonation.end` row and an open row none, and the
// log holds no end row that names no impersonation. It is called at the end of every test that opens or closes one.
func impInvariant(t *testing.T, e *mnyEnv, when string) {
	t.Helper()
	if n := e.int(`SELECT count(*) FROM platform.impersonations i WHERE (SELECT count(*) FROM platform.admin_audit a WHERE a.action = 'impersonation.start' AND a.target_id = i.id::text) <> 1`); n != 0 {
		t.Fatalf("%s: %d impersonation(s) have no start row or more than one", when, n)
	}
	if n := e.int(`SELECT count(*) FROM platform.impersonations i
		WHERE (SELECT count(*) FROM platform.admin_audit a WHERE a.action = 'impersonation.end' AND a.target_id = i.id::text) <> (CASE WHEN i.ended_at IS NULL THEN 0 ELSE 1 END)`); n != 0 {
		t.Fatalf("%s: %d impersonation(s) are closed without exactly one end row, or open with one", when, n)
	}
	if n := e.int(`SELECT count(*) FROM platform.admin_audit a WHERE a.action IN ('impersonation.start', 'impersonation.end') AND NOT EXISTS (SELECT 1 FROM platform.impersonations i WHERE i.id::text = a.target_id)`); n != 0 {
		t.Fatalf("%s: %d impersonation audit row(s) name no impersonation", when, n)
	}
}

// impNoRow asserts the table holds no row at all.
func impNoRow(t *testing.T, e *mnyEnv, when string) {
	t.Helper()
	if n := e.int("SELECT count(*) FROM platform.impersonations"); n != 0 {
		t.Fatalf("%s: the table holds %d row(s), want none", when, n)
	}
}

// impBarrier runs n goroutines that all start at once and returns what each returned.
func impBarrier[T any](n int, f func(i int) T) []T {
	var ready, done sync.WaitGroup
	gate := make(chan struct{})
	out := make([]T, n)
	ready.Add(n)
	done.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer done.Done()
			ready.Done()
			<-gate
			out[i] = f(i)
		}(i)
	}
	ready.Wait()
	close(gate)
	done.Wait()
	return out
}

// ---- the user API over the real stores -----------------------------------------------------------------------------

// impEnv is the user API mounted over the real job store, settings, suppression list and admin store of a scratch database, with tokens minted by authtest. It is the in-process twin of the web app's calls.
type impEnv struct {
	*jbsEnv
	adm  *admin.Store
	mint *authtest.Minter
	srv  *httptest.Server
}

func newImpEnv(t *testing.T) *impEnv {
	t.Helper()
	e := &impEnv{jbsEnv: newJbsEnv(t)}
	e.adm = admin.New(e.pool)
	e.mint = authtest.NewHS256(t)
	res, err := tenant.NewResolver(e.pool, "")
	if err != nil {
		t.Fatalf("tenant.NewResolver: %v", err)
	}
	set, err := usersettings.New(e.pool)
	if err != nil {
		t.Fatalf("usersettings.New: %v", err)
	}
	sup, err := suppress.NewStore(e.pool)
	if err != nil {
		t.Fatalf("suppress.NewStore: %v", err)
	}
	a, err := api.New(api.Deps{Service: e.jobs, Verifier: e.mint.Verifier(t), Resolver: res, Settings: set, Suppressions: sup, Impersonation: e.adm})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	e.srv = httptest.NewServer(httpapi.NewHandler(httpapi.Deps{Pinger: e.pool, ReadyTimeout: 5 * time.Second, Mount: a.Mount}))
	t.Cleanup(e.srv.Close)
	return e
}

// aal2 is a token of the login at the second-factor assurance level; aal1 one at the first.
func (e *impEnv) aal2(login string) string {
	return e.mint.Mint(e.mint.Good(login).With("aal", "aal2", "session_id", adminTestSession))
}
func (e *impEnv) aal1(login string) string {
	return e.mint.Mint(e.mint.Good(login).With("aal", "aal1"))
}

// call sends one request with the token (as is: "" sends none); imp "" sends no X-Impersonation header; more is pairs of extra headers.
func (e *impEnv) call(token, imp, method, path, ctype string, body []byte, more ...string) japResp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	q, err := http.NewRequest(method, e.srv.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if token != "" {
		q.Header.Set("Authorization", "Bearer "+token)
	}
	if imp != "" {
		q.Header.Set("X-Impersonation", imp)
	}
	if ctype != "" {
		q.Header.Set("Content-Type", ctype)
	}
	for i := 0; i+1 < len(more); i += 2 {
		q.Header.Add(more[i], more[i+1])
	}
	resp, err := (&http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(q)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("%s %s: reading the answer: %v", method, path, err)
	}
	return japResp{resp.StatusCode, resp.Header, b}
}

// ---- the snapshot of everything a user's write could change ----------------------------------------------------

// impTables are the tables a write of the user API reaches or could reach: the jobs and their rows, results and events, the items the modules read, the suppression list and its history of removals, the settings and
// their history, and the money (the ledger and what it derives), plus the audit log (a user's request writes none). The impersonations table is NOT here: the one thing a request under a window must change is its
// own counter.
var impTables = []string{
	"platform.jobs", "platform.job_rows", "platform.job_results", "platform.job_events", "public.job_items",
	"platform.suppressions", "platform.suppression_removals", "platform.user_settings", "platform.user_settings_history",
	"platform.ledger", "platform.balances", "platform.reserves", "platform.m3_entitlements", "platform.admin_audit",
}

// impSnapshot is, per table, the count of rows and a checksum of every column of every row (the row's own text, in a fixed order).
func impSnapshot(e *mnyEnv) map[string]string {
	out := make(map[string]string, len(impTables))
	for _, tbl := range impTables {
		out[tbl] = e.str("SELECT count(*)::text || '|' || md5(coalesce(string_agg(t::text, E'\\n' ORDER BY t::text), '')) FROM " + tbl + " t")
	}
	return out
}

// impDiff names the tables whose snapshot differs.
func impDiff(before, after map[string]string) []string {
	var out []string
	for _, tbl := range impTables {
		if before[tbl] != after[tbl] {
			out = append(out, fmt.Sprintf("%s (%s -> %s)", tbl, strings.SplitN(before[tbl], "|", 2)[0], strings.SplitN(after[tbl], "|", 2)[0]))
		}
	}
	return out
}

// impDiffExcept is impDiff without the tables named (a read under a window changes the audit log, and nothing else).
func impDiffExcept(before, after map[string]string, skip ...string) []string {
	b, a := map[string]string{}, map[string]string{}
	for k, v := range before {
		b[k] = v
	}
	for k, v := range after {
		a[k] = v
	}
	for _, s := range skip {
		delete(b, s)
		delete(a, s)
	}
	var out []string
	for _, tbl := range impTables {
		if b[tbl] != a[tbl] {
			out = append(out, fmt.Sprintf("%s (%s -> %s)", tbl, strings.SplitN(b[tbl], "|", 2)[0], strings.SplitN(a[tbl], "|", 2)[0]))
		}
	}
	return out
}

// impWhy is a short, readable body for a failure.
func impWhy(r japResp) string {
	s := string(r.Body)
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return fmt.Sprintf("%d %s", r.Status, s)
}

// impCtx is a context that outlives the test's own for helpers that run after it.
func impCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), time.Minute)
}
