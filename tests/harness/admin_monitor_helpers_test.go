//go:build harness

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/jobs"
)

// Helpers of the admin monitoring, content and acting tests (Phase 7, C6). Every name starts with `amo` so that it cannot clash with the helpers of the other files of this package.
//
// The shape every test shares is the job-store tests': a migrated scratch database of its own (newJbsEnv), a SUPERUSER connection to it (e.admin: seeding and observing, never the code under test),
// and the stores under test over a pool of REAL logins as platform_app: the job store, the admin store and the acting half that joins them. The two administrators are the money fixtures' (mnyAdminA,
// mnyAdminB, both named in platform.admins); a third, DISABLED one is made by amoDisabledAdmin. Fixtures are committed for real (the stores run on other connections).

type amoEnv struct {
	*jbsEnv
	admins *admin.Store
	acting *admin.Acting
}

func newAmoEnv(t *testing.T) *amoEnv {
	t.Helper()
	e := newJbsEnv(t)
	st := admin.New(e.pool)
	act, err := admin.NewActing(st, e.jobs)
	if err != nil {
		t.Fatalf("admin.NewActing: %v", err)
	}
	return &amoEnv{jbsEnv: e, admins: st, acting: act}
}

// at returns the same environment reporting to t (a subtest must fail ITS OWN T).
func (e *amoEnv) at(t *testing.T) *amoEnv {
	c := *e
	c.jbsEnv = e.jbsEnv.at(t)
	return &c
}

// amoDisabledAdminID is an administrator that was switched off: a row of platform.admins with disabled_at set.
const amoDisabledAdminID = "ad000000-0000-4000-8000-0000000000dd"

// amoPlainUserID is a login that is no administrator at all.
const amoPlainUserID = "ad000000-0000-4000-8000-0000000000ee"

// disabledAdmin makes (once) an administrator who has been disabled, and returns the id.
func (e *amoEnv) disabledAdmin() string {
	e.t.Helper()
	if e.int("SELECT count(*) FROM platform.admins WHERE id = $1", amoDisabledAdminID) == 0 {
		e.exec("INSERT INTO auth.users (id, email) VALUES ($1, 'amo-disabled-admin@example.test')", amoDisabledAdminID)
		e.exec("INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, 'amo-disabled-admin@example.test')", amoDisabledAdminID)
		e.exec("INSERT INTO platform.admins (id, display_name) VALUES ($1, 'Disabled Admin')", amoDisabledAdminID)
		e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", amoDisabledAdminID)
	}
	return amoDisabledAdminID
}

// plainUser makes (once) a login that is a customer and no administrator.
func (e *amoEnv) plainUser() string {
	e.t.Helper()
	if e.int("SELECT count(*) FROM public.users WHERE id = $1", amoPlainUserID) == 0 {
		e.exec("INSERT INTO auth.users (id, email) VALUES ($1, 'amo-plain-user@example.test')", amoPlainUserID)
		e.exec("INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, 'amo-plain-user@example.test')", amoPlainUserID)
	}
	return amoPlainUserID
}

// ---- the audit log, observed ----

// amoAudit is a row of platform.admin_audit as the database holds it (the ids as text).
type amoAudit struct {
	ID         int64
	Admin      string
	EntryType  string
	Action     string
	TargetType string
	TargetID   string
	TargetUser string
	Reason     string
	Details    string // the jsonb as text
}

// auditRows reads the audit rows that satisfy the condition (SQL over the table's columns; "true" for every row), oldest first.
func (e *amoEnv) auditRows(where string, args ...any) []amoAudit {
	e.t.Helper()
	rows, err := e.admin.Query(testCtx(e.t), `SELECT id, admin_id::text, entry_type, action, target_type, target_id, COALESCE(target_user_id::text, ''), reason, details::text
		FROM platform.admin_audit WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		e.t.Fatalf("auditRows: %v", err)
	}
	defer rows.Close()
	var out []amoAudit
	for rows.Next() {
		var a amoAudit
		if err := rows.Scan(&a.ID, &a.Admin, &a.EntryType, &a.Action, &a.TargetType, &a.TargetID, &a.TargetUser, &a.Reason, &a.Details); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// auditCount is the number of rows of the whole audit log.
func (e *amoEnv) auditCount() int64 {
	e.t.Helper()
	return e.int("SELECT count(*) FROM platform.admin_audit")
}

// requireOneAudit asserts that exactly one audit row of the action exists for the job and returns it.
func (e *amoEnv) requireOneAudit(what, action, job string) amoAudit {
	e.t.Helper()
	rows := e.auditRows("action = $1 AND target_id = $2", action, job)
	if len(rows) != 1 {
		e.t.Fatalf("%s: %d audit rows of %s for job %s, want exactly 1: %+v", what, len(rows), action, job, rows)
	}
	return rows[0]
}

// refuseAudits makes the database refuse EVERY new audit row, with a trigger a superuser creates (the application role cannot): the forced failure of the audit-first property. allowAudits removes it.
func (e *amoEnv) refuseAudits() {
	e.t.Helper()
	e.exec(`CREATE FUNCTION platform.amo_refuse_audit() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'test: no audit row may be written' USING ERRCODE = 'P0001'; END $f$`)
	e.exec(`CREATE TRIGGER amo_refuse_audit BEFORE INSERT ON platform.admin_audit FOR EACH ROW EXECUTE FUNCTION platform.amo_refuse_audit()`)
}

func (e *amoEnv) allowAudits() {
	e.t.Helper()
	e.exec(`DROP TRIGGER amo_refuse_audit ON platform.admin_audit`)
	e.exec(`DROP FUNCTION platform.amo_refuse_audit()`)
}

// ---- the statements a pool ran, recorded ----

// amoTracer records the SQL text of every statement a pool runs, in order (pgx's QueryTracer). It is how the audit-first property is proved by what the database was ASKED, not by what the code says.
type amoTracer struct {
	mu    sync.Mutex
	stmts []string
}

func (t *amoTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	t.mu.Lock()
	t.stmts = append(t.stmts, d.SQL)
	t.mu.Unlock()
	return ctx
}

func (t *amoTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (t *amoTracer) reset() {
	t.mu.Lock()
	t.stmts = nil
	t.mu.Unlock()
}

func (t *amoTracer) all() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.stmts...)
}

// tracedStore is an admin store over a NEW pool of real logins as platform_app whose every statement the tracer records.
func (e *amoEnv) tracedStore(tr *amoTracer) *admin.Store {
	e.t.Helper()
	cfg, err := pgxpool.ParseConfig(e.s.DSN)
	if err != nil {
		e.t.Fatalf("cannot parse the scratch connection string: %s", scrubbed(err, e.s.DSN))
	}
	cfg.ConnConfig.User, cfg.ConnConfig.Password = "platform_app", requireEnv(e.t, envAppPassword)
	delete(cfg.ConnConfig.RuntimeParams, "timezone") // like mnyPool: nothing from the test process's environment may override the role's settings
	delete(cfg.ConnConfig.RuntimeParams, "options")
	cfg.MaxConns = 2
	cfg.ConnConfig.Tracer = tr
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		e.t.Fatalf("open the traced platform_app pool: %s", scrubbed(err, e.s.DSN))
	}
	e.t.Cleanup(pool.Close)
	return admin.New(pool)
}

// amoReadsContent says whether a statement reads anything of a user's content (the columns and tables that hold addresses, templates and rendered messages). The monitoring's own reads are metadata
// and do not match: the admin check names platform.admins, the owner lookup names platform.jobs and user_id.
func amoReadsContent(sql string) bool {
	l := strings.ToLower(sql)
	for _, w := range []string{"job_items", "rendered_", "frozen_settings", "job_rows", "job_results", "email"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// ---- jobs of the fixtures ----

// secretContent is a campaign whose every part carries a marker that no other test text contains, so that "no content byte" can be asserted by searching for it.
func amoSecretContent() *jobs.Content {
	return &jobs.Content{Subject: "AMO-SUBJECT-7c1d", HTML: "<p>AMO-HTML-7c1d</p>", Text: "AMO-TEXT-7c1d", ReplyTo: "reply@example.test"}
}

// amoMarkers are the strings of amoSecretContent a leak would contain.
var amoMarkers = []string{"AMO-SUBJECT-7c1d", "AMO-HTML-7c1d", "AMO-TEXT-7c1d"}

// sendJob makes a confirmed module 2 job of the user over the rows (each with the merge data given), with the secret campaign, starts it and writes its items (what modules 2 and 3 read), as the
// engine does. It returns the job.
func (e *amoEnv) sendJob(user string, rows []jobs.RowIn) jobs.Job {
	e.t.Helper()
	e.fund(user, "m2", 1000)
	j, err := e.jobs.CreateDraft(testCtx(e.t), user, jobs.CreateReq{Module: "m2", Rows: rows, Content: amoSecretContent()})
	if err != nil {
		e.t.Fatalf("CreateDraft: %v", err)
	}
	p := e.preview(user, j.ID)
	e.confirm(user, j.ID, p.Fingerprint)
	if _, err := e.jobs.Start(testCtx(e.t), j.ID, ""); err != nil {
		e.t.Fatalf("Start: %v", err)
	}
	if _, err := e.jobs.EnsureJobItems(testCtx(e.t), j.ID); err != nil {
		e.t.Fatalf("EnsureJobItems: %v", err)
	}
	return j
}

func amoNotAdmin(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("%s: got %v, want admin.ErrNotAdmin", what, err)
	}
}

func amoMarkerIn(s string) string {
	for _, m := range amoMarkers {
		if strings.Contains(s, m) {
			return m
		}
	}
	return ""
}

// amoDump is everything a value holds, as text: JSON follows the pointers (a %+v would print the address of a template, not its words), so a search for a marker sees the whole value.
func amoDump(v any) string {
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	return fmt.Sprintf("%+v", v)
}
