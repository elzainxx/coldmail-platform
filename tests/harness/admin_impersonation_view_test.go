//go:build harness

package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/admin"
)

// WHAT A VIEW AS A USER READS IS AUDITED FIRST (Phase 7, the review of chunk C7: decision 11 applied to an impersonated read), against a real Postgres. A GET under a window that returns the user's content writes ONE
// `content_view` row, action `content.impersonated_view`, before the handler runs; the same look (window, route, target) is written at most once in five minutes by the DATABASE'S clock; a row that cannot be
// written means 503 `audit_unavailable` and no content in the answer; metadata writes nothing. The unit tests of internal/api hold the order of the middleware's steps and the classification against fakes; what only a
// database can show is held here. The clock is moved the way the other tests move one: the owner switches the append-only trigger off for one statement and ages the rows.

const impViewAction = "content.impersonated_view"

// impAge makes every row of the action `by` older (an interval such as '4 minutes'), as only the owner can: the log is append-only, so the trigger is switched off for the one statement.
func impAge(t *testing.T, e *mnyEnv, by string) {
	t.Helper()
	ctx := testCtx(t)
	tx, err := e.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, sql := range []string{
		"ALTER TABLE platform.admin_audit DISABLE TRIGGER admin_audit_append_only",
		"UPDATE platform.admin_audit SET created_at = created_at - interval '" + by + "' WHERE action = '" + impViewAction + "'",
		"ALTER TABLE platform.admin_audit ENABLE TRIGGER admin_audit_append_only",
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("ageing the rows by %s: %v\n  sql: %s", by, err, sql)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// impViews are the rows of the action, oldest first, as `admin|entry|type|target|user|reason|window|route`.
func impViews(e *mnyEnv) []string {
	return e.rows(`SELECT admin_id::text, entry_type, target_type, target_id, target_user_id::text, reason, details->>'impersonation_id', details->>'route'
		FROM platform.admin_audit WHERE action = 'content.impersonated_view' ORDER BY id`)
}

// impRecordResults writes a free result for every pending row of the job (the engine's part, which a later chunk of the platform plays in the tests), so that the results route has addresses to return.
func impRecordResults(e *impEnv, job string) {
	e.t.Helper()
	e.exec(`INSERT INTO platform.job_results (job_id, user_id, item_ref, ordinal, email, origin, module_state, reason, decision, unit, rule)
		SELECT r.job_id, r.user_id, r.id, r.ordinal, r.email_norm, 'module', 'valid', NULL, 'free', NULL, 'M1-15'
		FROM platform.job_rows r WHERE r.job_id = $1 AND r.state = 'pending'`, job)
}

func TestAdmin_AnImpersonatedContentViewIsAuditedOncePerFiveMinutesByTheDatabasesClock(t *testing.T) {
	e := newImpEnv(t)
	T, A := mnyUserA, mnyAdminA
	job, _ := e.confirmed(T, "m1", 2)
	impRecordResults(e, job.ID)
	other := e.create(T, "m1", 1) // a second job of the target
	e.suppressFor(T, "viewed-suppression@example.test")
	im := impStart(t, e.adm, A, T, time.Hour)
	tok := e.aal2(A)
	get := func(path string) japResp {
		t.Helper()
		return e.call(tok, im.ID, "GET", path, "", nil)
	}
	want := func(typ, target, route string) string {
		return fmt.Sprintf("%s|content_view|%s|%s|%s|impersonated view|%s|%s", A, typ, target, T, im.ID, route)
	}

	// the first look at a job's content: one row, naming the administrator, the viewed user, the window and the route's pattern (not the path), before anything is returned
	if r := get("/v1/jobs/" + job.ID); r.Status != 200 {
		t.Fatalf("GET the job under the window: %s", impWhy(r))
	}
	if got := impViews(e.mnyEnv); len(got) != 1 || got[0] != want("job", job.ID, "/v1/jobs/{id}") {
		t.Fatalf("the audit rows are %v, want [%s]", got, want("job", job.ID, "/v1/jobs/{id}"))
	}
	if got := e.str("SELECT (SELECT string_agg(k, ',' ORDER BY k) FROM jsonb_object_keys(details) k) FROM platform.admin_audit WHERE action = $1", impViewAction); got != "impersonation_id,route" {
		t.Fatalf("the row's details hold %q, want exactly impersonation_id and route", got)
	}
	// the same look again, and again with a query string: no second row
	get("/v1/jobs/" + job.ID)
	get("/v1/jobs/" + job.ID + "?x=1")
	if n := len(impViews(e.mnyEnv)); n != 1 {
		t.Fatalf("%d rows after the same look three times, want 1", n)
	}

	// the clock is the database's: four minutes later it is still the same look, six minutes later it is a new one
	impAge(t, e.mnyEnv, "4 minutes")
	get("/v1/jobs/" + job.ID)
	if n := len(impViews(e.mnyEnv)); n != 1 {
		t.Fatalf("%d rows when the first row is four minutes old, want 1", n)
	}
	impAge(t, e.mnyEnv, "2 minutes")
	get("/v1/jobs/" + job.ID)
	if n := len(impViews(e.mnyEnv)); n != 2 {
		t.Fatalf("%d rows when the first row is six minutes old, want 2", n)
	}
	// the control of the ageing: the second row is fresh, so a look at once is not a third
	get("/v1/jobs/" + job.ID)
	if n := len(impViews(e.mnyEnv)); n != 2 {
		t.Fatalf("%d rows after a look right after the second, want 2", n)
	}

	// every content route is its own look, with its own target type; a metadata route writes nothing
	before := len(impViews(e.mnyEnv))
	if r := get("/v1/jobs/" + job.ID + "/results"); r.Status != 200 || !bytes.Contains(r.Body, []byte("@example.test")) {
		t.Fatalf("GET the results under the window: %s", impWhy(r))
	}
	if r := get("/v1/jobs/" + job.ID + "/results.csv"); r.Status != 200 {
		t.Fatalf("GET the CSV under the window: %s", impWhy(r))
	}
	if r := get("/v1/suppressions"); r.Status != 200 || !bytes.Contains(r.Body, []byte("viewed-suppression@example.test")) {
		t.Fatalf("GET the suppression list under the window: %s", impWhy(r))
	}
	if r := get("/v1/m3/accounts"); r.Status != 503 { // module 3 is not wired in this harness: the handler says so, after the row
		t.Fatalf("GET module 3's accounts under the window: %s", impWhy(r))
	}
	if r := get("/v1/jobs/" + other.ID); r.Status != 200 {
		t.Fatalf("GET the other job: %s", impWhy(r))
	}
	got := impViews(e.mnyEnv)[before:]
	wantRows := []string{
		want("job", job.ID, "/v1/jobs/{id}/results"),
		want("job", job.ID, "/v1/jobs/{id}/results.csv"),
		want("suppressions", T, "/v1/suppressions"),
		want("m3_accounts", T, "/v1/m3/accounts"),
		want("job", other.ID, "/v1/jobs/{id}"),
	}
	if strings.Join(got, "\n") != strings.Join(wantRows, "\n") {
		t.Fatalf("the rows of the other routes are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantRows, "\n"))
	}
	before = len(impViews(e.mnyEnv))
	for _, path := range []string{"/v1/jobs", "/v1/jobs/" + job.ID + "/events", "/v1/settings"} {
		if r := get(path); r.Status != 200 {
			t.Fatalf("GET %s under the window: %s", path, impWhy(r))
		}
	}
	if n := len(impViews(e.mnyEnv)); n != before {
		t.Fatalf("the metadata routes wrote %d row(s), want none", n-before)
	}

	// requests that are refused before the audit step write no row: a write, a window that is not the caller's, a token at the first level, no header at all
	e.call(tok, im.ID, "POST", "/v1/jobs/"+job.ID+"/cancel", "application/json", []byte(`{}`)).refused(t, 403, "impersonation_read_only")
	e.call(e.aal2(mnyAdminB), im.ID, "GET", "/v1/jobs/"+job.ID+"/results", "", nil).refused(t, 403, "impersonation_invalid")
	e.call(e.aal1(A), im.ID, "GET", "/v1/jobs/"+job.ID+"/results", "", nil).refused(t, 403, "impersonation_invalid")
	e.call(e.mint.Token(T), "", "GET", "/v1/jobs/"+job.ID+"/results", "", nil)
	e.call(tok, im.ID, "GET", "/v1/jobs/not-a-job-id/results", "", nil).refused(t, 404, "not_found")
	if n := len(impViews(e.mnyEnv)); n != before {
		t.Fatalf("refused and ordinary requests wrote %d row(s), want none", n-before)
	}

	// a new window is a new look at the same route
	if err := e.adm.EndImpersonation(testCtx(t), A, im.ID); err != nil {
		t.Fatal(err)
	}
	im2 := impStart(t, e.adm, A, T, time.Hour)
	if r := e.call(tok, im2.ID, "GET", "/v1/jobs/"+job.ID, "", nil); r.Status != 200 {
		t.Fatalf("GET under the second window: %s", impWhy(r))
	}
	last := impViews(e.mnyEnv)
	if len(last) != before+1 || !strings.Contains(last[len(last)-1], "|"+im2.ID+"|") {
		t.Fatalf("a new window's first look wrote %v, want one more row naming %s", last[before:], im2.ID)
	}

	// no row holds an address or anything of the content: not in any column
	if n := e.int(`SELECT count(*) FROM platform.admin_audit a WHERE a.action = 'content.impersonated_view'
		AND (a::text LIKE '%@%' OR a::text ILIKE '%example.test%' OR a::text ILIKE '%Hello%' OR a::text ILIKE '%harness%')`); n != 0 {
		t.Fatalf("%d audit row(s) of the action hold an address or a piece of content", n)
	}
	impInvariant(t, e.mnyEnv, "after the audited reads")
}

func TestAdmin_AnImpersonatedContentViewFailsClosedWhenItsAuditRowCannotBeWritten(t *testing.T) {
	e := newImpEnv(t)
	T, A := mnyUserA, mnyAdminA
	e.fund(T, "m2", 100)
	send, _ := e.previewed(T, "m2", 2) // a send job: its template is content (subject "Hello from the harness")
	conf, _ := e.confirmed(T, "m1", 2)
	impRecordResults(e, conf.ID)
	e.suppressFor(T, "failclosed-suppression@example.test")
	im := impStart(t, e.adm, A, T, time.Hour)
	tok := e.aal2(A)
	const subject = "Hello from the harness"

	// the control, before anything fails: the very answers that must not appear do carry the content
	if r := e.call(tok, im.ID, "GET", "/v1/jobs/"+send.ID, "", nil); r.Status != 200 || !bytes.Contains(r.Body, []byte(subject)) {
		t.Fatalf("control: the send job under the window does not show its template: %s", impWhy(r))
	}
	if r := e.call(tok, im.ID, "GET", "/v1/jobs/"+conf.ID+"/results", "", nil); r.Status != 200 || !bytes.Contains(r.Body, []byte("@example.test")) {
		t.Fatalf("control: the results under the window do not show the addresses: %s", impWhy(r))
	}
	impAge(t, e.mnyEnv, "1 hour") // the rows of the controls are out of the window: every look below is a first look
	rows := len(impViews(e.mnyEnv))

	// the audit insert is made to fail (a trigger of the test, on the audit table, for this action only)
	e.exec(`CREATE FUNCTION platform.imp_test_fail() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'forced failure of the audit insert' USING ERRCODE = 'XX001'; END $f$`)
	e.exec(`CREATE TRIGGER imp_test_fail BEFORE INSERT ON platform.admin_audit FOR EACH ROW WHEN (NEW.action = 'content.impersonated_view') EXECUTE FUNCTION platform.imp_test_fail()`)
	for _, c := range []struct{ path, secret string }{
		{"/v1/jobs/" + send.ID, subject},
		{"/v1/jobs/" + conf.ID + "/results", "@example.test"},
		{"/v1/jobs/" + conf.ID + "/results.csv", "@example.test"},
		{"/v1/suppressions", "failclosed-suppression"},
		{"/v1/m3/accounts", "module_unavailable"}, // the handler's own answer here: it must not be the one given
	} {
		r := e.call(tok, im.ID, "GET", c.path, "", nil)
		r.refused(t, 503, "audit_unavailable")
		if bytes.Contains(r.Body, []byte(c.secret)) || bytes.Contains(r.Body, []byte("@")) || bytes.Contains(r.Body, []byte("forced failure")) {
			t.Errorf("GET %s with the audit failing: the answer carries content or the database's text: %s", c.path, r.Body)
		}
		if r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s: no Cache-Control: no-store on the refusal", c.path)
		}
	}
	if n := len(impViews(e.mnyEnv)); n != rows {
		t.Fatalf("%d row(s) of the action exist after the failures, want none new", n-rows)
	}
	// metadata is not audited, so the broken audit does not touch it
	if r := e.call(tok, im.ID, "GET", "/v1/jobs", "", nil); r.Status != 200 {
		t.Fatalf("a metadata route while the audit is failing: %s", impWhy(r))
	}
	// the control: the trigger gone, the same requests are served, each with its one row
	e.exec("DROP TRIGGER imp_test_fail ON platform.admin_audit")
	if r := e.call(tok, im.ID, "GET", "/v1/jobs/"+send.ID, "", nil); r.Status != 200 || !bytes.Contains(r.Body, []byte(subject)) {
		t.Fatalf("control: with the audit working the send job is not served with its template: %s", impWhy(r))
	}
	if r := e.call(tok, im.ID, "GET", "/v1/jobs/"+conf.ID+"/results", "", nil); r.Status != 200 {
		t.Fatalf("control: with the audit working the results are not served: %s", impWhy(r))
	}
	if n := len(impViews(e.mnyEnv)); n != rows+2 {
		t.Fatalf("%d new row(s) after the two served looks, want 2", n-rows)
	}
}

// TestAdmin_TheAuditStatementWritesOnePerLookAndOrdinaryRowsAreNeverDeduplicated is the writer itself (internal/admin AuditImpersonatedView over the one statement of WriteAuditIn): one row per window, route and
// target within five minutes of the database's clock, a new row for any change of those three, an ordinary audit row written twice is two rows, and a disabled administrator is refused. That concurrent first
// looks also write exactly one row is the next test.
func TestAdmin_TheAuditStatementWritesOnePerLookAndOrdinaryRowsAreNeverDeduplicated(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A := mnyAdminA
	im := impStart(t, adm, A, mnyUserA, time.Hour)
	look := admin.ImpersonatedView{ImpersonationID: im.ID, Route: "/v1/jobs/{id}/results", TargetType: "job", TargetID: "0b000000-0000-4000-8000-000000000001", TargetUserID: mnyUserA}
	count := func() int { return len(impViews(e)) }

	if err := adm.AuditImpersonatedView(ctx, A, look); err != nil || count() != 1 {
		t.Fatalf("the first look wrote %d row(s) (%v), want 1", count(), err)
	}
	if err := adm.AuditImpersonatedView(ctx, A, look); err != nil || count() != 1 {
		t.Fatalf("the same look again wrote %d row(s) in all (%v), want 1", count(), err)
	}
	for name, v := range map[string]admin.ImpersonatedView{
		"another route": func() admin.ImpersonatedView { v := look; v.Route = "/v1/jobs/{id}/results.csv"; return v }(),
		"another target": func() admin.ImpersonatedView {
			v := look
			v.TargetID = "0b000000-0000-4000-8000-000000000002"
			return v
		}(),
		"another type": func() admin.ImpersonatedView { v := look; v.TargetType = "suppressions"; return v }(),
		"another user": func() admin.ImpersonatedView { v := look; v.TargetUserID = mnyUserB; return v }(),
	} {
		before := count()
		if err := adm.AuditImpersonatedView(ctx, A, v); err != nil || count() != before+1 {
			t.Fatalf("%s: wrote %d row(s) (%v), want one more", name, count()-before, err)
		}
	}
	// another administrator's look at the same thing is theirs
	imB := impStart(t, adm, mnyAdminB, mnyUserA, time.Hour)
	vb := look
	vb.ImpersonationID = imB.ID
	before := count()
	if err := adm.AuditImpersonatedView(ctx, mnyAdminB, vb); err != nil || count() != before+1 {
		t.Fatalf("another administrator's look wrote %d row(s) (%v), want 1", count()-before, err)
	}
	// the window: 4 minutes is the same look, 6 is a new one (by created_at, which the database wrote)
	impAge(t, e, "4 minutes")
	before = count()
	if err := adm.AuditImpersonatedView(ctx, A, look); err != nil || count() != before {
		t.Fatalf("a look four minutes after the first wrote %d row(s) (%v), want none", count()-before, err)
	}
	impAge(t, e, "2 minutes")
	if err := adm.AuditImpersonatedView(ctx, A, look); err != nil || count() != before+1 {
		t.Fatalf("a look six minutes after the first wrote %d row(s) (%v), want 1", count()-before, err)
	}

	// an ordinary audit row is never deduplicated: the same row twice is two rows (the statement with no window is the unconditional insert it always was)
	twice := admin.Audit{Action: "unit_cost.update", TargetType: "unit_cost", TargetID: "m1_verify", TargetUserID: mnyUserA, Reason: "the same twice", Details: map[string]any{"k": "v"}}
	if err := adm.Tx(ctx, A, func(tx pgx.Tx, a admin.Admin) error {
		for i := 0; i < 2; i++ {
			if err := adm.WriteAuditIn(ctx, tx, A, twice); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'unit_cost.update'"); n != 2 {
		t.Fatalf("an ordinary row written twice left %d row(s), want 2", n)
	}

	// a disabled administrator cannot be named in the log: a NEW look is refused and writes nothing
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", A)
	fresh := look
	fresh.TargetID = "0b000000-0000-4000-8000-0000000000ee"
	before = count()
	if err := adm.AuditImpersonatedView(ctx, A, fresh); !errors.Is(err, admin.ErrNotAdmin) || count() != before {
		t.Fatalf("a disabled administrator's look = %v with %d new row(s), want ErrNotAdmin and none", err, count()-before)
	}
	e.exec("UPDATE platform.admins SET disabled_at = NULL WHERE id = $1", A)
	// a look that names no such user is not written (the foreign key), and says so
	ghost := look
	ghost.TargetUserID = mnyNobody
	ghost.TargetID = "0b000000-0000-4000-8000-0000000000dd"
	if err := adm.AuditImpersonatedView(ctx, A, ghost); !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("a look at a user that does not exist = %v, want ErrAuditUnavailable", err)
	}
	// and every row of the action is a content view that holds the window and the route and nothing else
	if n := e.int(`SELECT count(*) FROM platform.admin_audit WHERE action = 'content.impersonated_view'
		AND (entry_type <> 'content_view' OR reason <> 'impersonated view' OR (SELECT count(*) FROM jsonb_object_keys(details)) <> 2 OR NOT (details ? 'impersonation_id') OR NOT (details ? 'route'))`); n != 0 {
		t.Fatalf("%d row(s) of the action are not a content view with the window and the route", n)
	}
}

// TestAdmin_ConcurrentFirstLooksAreSerialisedByAnAdvisoryLockAndWriteExactlyOneRow: the ruling is EXACTLY ONE row per window, route and target in five minutes, even when the same GET is made twice at once (two components, React's
// StrictMode). The interleave is FORCED, as the money tests force theirs: a transaction of the test holds the very advisory lock the store takes (the key is the database's own hash of the look's identity, in the
// platform's band), N looks start, and the test waits until the SERVER says N platform_app backends are blocked on that lock (pg_stat_activity, and pg_locks naming the key) while the holder has not committed:
// nothing is written meanwhile. When the holder lets go the N looks run one after the other, and the rows are exactly one. The paired CONTROL: the very statement the store runs, WITHOUT the lock, run by two transactions
// that are open at once, writes two rows (neither sees the other's uncommitted row), which is what the lock is for.
func TestAdmin_ConcurrentFirstLooksAreSerialisedByAnAdvisoryLockAndWriteExactlyOneRow(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A := mnyAdminA
	im := impStart(t, adm, A, mnyUserA, time.Hour)
	look := func(target string) admin.ImpersonatedView {
		return admin.ImpersonatedView{ImpersonationID: im.ID, Route: "/v1/jobs/{id}/results", TargetType: "job", TargetID: target, TargetUserID: mnyUserA}
	}
	rowsOf := func(target string) int64 {
		return e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'content.impersonated_view' AND target_id = $1", target)
	}

	// THE CONTROL: the statement without the lock, two transactions open at once
	const unlocked = "0b000000-0000-4000-8000-0000000000c1"
	sql, args := admin.ImpersonatedViewStatement(A, look(unlocked))
	tx1, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx1.Rollback(context.Background()) }()
	tx2, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx2.Rollback(context.Background()) }()
	if _, err := tx1.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Exec(ctx, sql, args...); err != nil { // its snapshot cannot see the first transaction's uncommitted row
		t.Fatal(err)
	}
	if err := tx1.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if n := rowsOf(unlocked); n != 2 {
		t.Fatalf("control: the statement without the lock, in two transactions open at once, wrote %d row(s), want 2: the lock would prove nothing", n)
	}

	// THE LOCK: the key is in the platform's band and away from its constant keys
	const target = "0b000000-0000-4000-8000-0000000000c2"
	key := e.int(admin.OnceLockKeySQL, admin.ImpersonatedViewIdentity(A, look(target)))
	if key < 7_400_000_000 || key > 7_400_000_000+67_108_863 || key == 7_100_000_001 || key == 7_200_000_002 {
		t.Fatalf("the look's lock key is %d, want one of 7_400_000_000..7_467_108_863 (inside the platform's band 7_xxx_xxx_xxx)", key)
	}
	// the holder: a transaction that has the lock and does not let go
	holder, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(context.Background()) }()
	var holderPID int32
	if err := holder.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&holderPID); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", key); err != nil {
		t.Fatal(err)
	}
	const n = 6 // the holder and these fit the pool of eight connections: every one of them can reach the lock
	done := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() { done <- adm.AuditImpersonatedView(ctx, A, look(target)) }()
	}
	ws, ok := e.waitUntil(30*time.Second, func(ws []mnyWait) bool {
		blocked := 0
		for _, w := range ws {
			if w.Event == "advisory" && strings.Contains(w.Query, "pg_advisory_xact_lock") && mnyHasPID(w.Blockers, holderPID) {
				blocked++
			}
		}
		return blocked == n
	})
	if !ok {
		t.Fatalf("%d looks were not all blocked on the holder's advisory lock: %s", n, mnyDescribe(ws))
	}
	if got := e.int(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND objsubid = 1 AND ((classid::bigint << 32) | objid::bigint) = $1`, key); got != n {
		t.Fatalf("pg_locks shows %d backend(s) waiting on key %d, want %d", got, key, n)
	}
	if got := rowsOf(target); got != 0 {
		t.Fatalf("%d row(s) were written while every look was blocked behind the holder, want none", got)
	}
	if err := holder.Commit(ctx); err != nil { // the holder lets go
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("a look failed after the holder let go: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("a look did not finish after the holder let go")
		}
	}
	if got := rowsOf(target); got != 1 {
		t.Fatalf("%d row(s) after %d looks that were all queued on the lock, want EXACTLY 1", got, n)
	}

	// and with nobody holding the lock, whatever the schedule: round after round of identical first looks at once, one row each
	for round := 0; round < 5; round++ {
		tg := fmt.Sprintf("0b000000-0000-4000-8000-0000000000d%d", round)
		errs := impBarrier(n, func(int) error { return adm.AuditImpersonatedView(ctx, A, look(tg)) })
		for i, err := range errs {
			if err != nil {
				t.Errorf("round %d, look #%d failed: %v", round, i, err)
			}
		}
		if got := rowsOf(tg); got != 1 {
			t.Fatalf("round %d: %d row(s) after %d identical first looks at once, want EXACTLY 1", round, got, n)
		}
	}
	// a look after all of it is the deduplicated one, and the lock is gone with the transactions (no advisory lock outlives them)
	if err := adm.AuditImpersonatedView(ctx, A, look(target)); err != nil || rowsOf(target) != 1 {
		t.Fatalf("a look after the queue wrote a row or failed (%v)", err)
	}
	if got := e.int("SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 1 AND ((classid::bigint << 32) | objid::bigint) BETWEEN 7400000000 AND 7467108863"); got != 0 {
		t.Fatalf("%d advisory lock(s) of the look's family are still held: the lock must end with the transaction", got)
	}
}
