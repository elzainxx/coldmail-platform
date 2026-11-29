//go:build harness

package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// Helpers of the admin tests of the users, credits, module 3, unit cost and audit slice (admin_users_*_test.go, admin_audit_*_test.go). Every name starts with `adu` so that it cannot clash with the helpers of
// the other files of this package.
//
// The shape every test shares: the money fixtures (newMnyEnv: a migrated scratch database of its own, a SUPERUSER connection that only seeds and observes, a pool of REAL logins as platform_app, three customers
// and two admins) with the admin store under test (internal/admin) built over that pool, so it runs with exactly the privileges the service has. Fixtures are committed for real: the store runs on other
// connections and could not see an open transaction.

type aduEnv struct {
	*mnyEnv
	st  *admin.Store
	seq *atomic.Int64
}

func newAduEnv(t *testing.T) *aduEnv {
	t.Helper()
	e := &aduEnv{mnyEnv: newMnyEnv(t), seq: new(atomic.Int64)}
	e.st = admin.New(e.pool)
	return e
}

// at returns the same environment reporting to t (a subtest must fail ITS OWN T).
func (e *aduEnv) at(t *testing.T) *aduEnv {
	return &aduEnv{mnyEnv: e.mnyEnv.at(t), st: e.st, seq: e.seq}
}

// nextID is a fresh uuid for a fixture (users, logins).
func (e *aduEnv) nextID(prefix string) string {
	return fmt.Sprintf("%s-0000-4000-8000-%012d", prefix, e.seq.Add(1))
}

// user seeds a customer: a login and its platform user (id = login id), active, and returns the id.
func (e *aduEnv) user(email string) string {
	e.t.Helper()
	id := e.nextID("e0000000")
	e.exec("INSERT INTO auth.users (id, email) VALUES ($1, $2)", id, email)
	e.exec("INSERT INTO public.users (id, auth_user_id, email) VALUES ($1, $1, $2)", id, email)
	return id
}

// newAdmin seeds a user that is an active administrator under the display name.
func (e *aduEnv) newAdmin(name string) string {
	e.t.Helper()
	id := e.user(strings.ToLower(strings.ReplaceAll(name, " ", "-")) + "@admin.example.test")
	e.exec("INSERT INTO platform.admins (id, display_name) VALUES ($1, $2)", id, name)
	e.exec(adminSessionSQL(id))
	return id
}

// disableAdmin ends an administrator the way the owner does (out of band): the row stays, disabled_at is set.
func (e *aduEnv) disableAdmin(id string) {
	e.t.Helper()
	if n := e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", id).RowsAffected(); n != 1 {
		e.t.Fatalf("fixture: %d admin rows were disabled for %s, want 1", n, id)
	}
}

// setCreated moves a user's created_at (the sort key of the user list), as the superuser.
func (e *aduEnv) setCreated(id string, at time.Time) {
	e.t.Helper()
	e.exec("UPDATE public.users SET created_at = $2 WHERE id = $1", id, at)
}

// ---- the audit log ----

// aduAuditRow is one row of platform.admin_audit as the database holds it.
type aduAuditRow struct {
	ID                                                     int64
	AdminID, EntryType, Action, TargetType, TargetID, User string // User is "" for a row about no user
	Reason, Details                                        string
}

func (e *aduEnv) auditMark() int64 {
	e.t.Helper()
	return e.int("SELECT COALESCE(max(id), 0) FROM platform.admin_audit")
}

// auditAfter lists the audit rows written after the mark, oldest first, read as the superuser.
func (e *aduEnv) auditAfter(mark int64) []aduAuditRow {
	e.t.Helper()
	rows, err := e.admin.Query(testCtx(e.t), `SELECT id, admin_id::text, entry_type, action, target_type, target_id, COALESCE(target_user_id::text, ''), reason, details::text
		FROM platform.admin_audit WHERE id > $1 ORDER BY id`, mark)
	if err != nil {
		e.t.Fatalf("cannot read the audit log: %v", err)
	}
	defer rows.Close()
	var out []aduAuditRow
	for rows.Next() {
		var r aduAuditRow
		if err := rows.Scan(&r.ID, &r.AdminID, &r.EntryType, &r.Action, &r.TargetType, &r.TargetID, &r.User, &r.Reason, &r.Details); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// onlyAudit requires that exactly ONE audit row was written since the mark and returns it: "every action leaves exactly its audit row".
func (e *aduEnv) onlyAudit(what string, mark int64) aduAuditRow {
	e.t.Helper()
	rows := e.auditAfter(mark)
	if len(rows) != 1 {
		e.t.Fatalf("%s wrote %d audit rows %+v, want exactly one", what, len(rows), rows)
	}
	return rows[0]
}

// wantAudit checks the row names the admin, the action, the target and the user it is about, and carries the reason.
func (e *aduEnv) wantAudit(r aduAuditRow, adminID, action, targetType, targetID, user, reason string) {
	e.t.Helper()
	if r.AdminID != adminID || r.Action != action || r.TargetType != targetType || r.TargetID != targetID || r.User != user || r.Reason != reason || r.EntryType != "action" {
		e.t.Fatalf("the audit row is %+v, want admin %s, action %s, target %s %s, user %q, reason %q (an action row)", r, adminID, action, targetType, targetID, user, reason)
	}
}

// failAuditInserts makes every INSERT into platform.admin_audit fail (a trigger the superuser creates), and returns the function that removes it. It is also removed when the test ends.
func (e *aduEnv) failAuditInserts() (restore func()) {
	e.t.Helper()
	e.exec(`CREATE FUNCTION platform.adu_refuse_audit() RETURNS trigger LANGUAGE plpgsql AS $fn$
		BEGIN RAISE EXCEPTION 'test: the audit row is refused' USING ERRCODE = 'P0001'; END $fn$`)
	e.exec(`CREATE TRIGGER adu_refuse_audit BEFORE INSERT ON platform.admin_audit FOR EACH ROW EXECUTE FUNCTION platform.adu_refuse_audit()`)
	var once sync.Once
	restore = func() {
		once.Do(func() {
			e.exec("DROP TRIGGER adu_refuse_audit ON platform.admin_audit")
			e.exec("DROP FUNCTION platform.adu_refuse_audit()")
		})
	}
	e.t.Cleanup(restore)
	// the control: the fault bites (the database refuses a plain audit insert now), so a test that relies on it is not passing for another reason
	_, err := e.admin.Exec(testCtx(e.t), `INSERT INTO platform.admin_audit (admin_id, entry_type, action, target_type, target_id, reason) VALUES ($1, 'action', 'test.probe', 'x', 'x', 'probe')`, mnyAdminA)
	if err == nil {
		e.t.Fatal("the fault trigger did not refuse an audit insert: the test would prove nothing")
	}
	return restore
}

// world is a fingerprint of everything the actions of this slice could change: the ledger, the balances, the module 3 entitlements, the unit costs and their history, the users and the audit log.
// Two equal fingerprints mean nothing was written between them.
func (e *aduEnv) world() string {
	e.t.Helper()
	return e.str(`SELECT concat_ws('/',
		(SELECT count(*) FROM platform.ledger)::text,
		(SELECT count(*) FROM platform.admin_audit)::text,
		(SELECT count(*) FROM platform.unit_cost_history)::text,
		(SELECT count(*) FROM platform.m3_sync)::text,
		COALESCE((SELECT md5(string_agg(user_id::text || module_id || ':' || available::text || ':' || reserved::text, ',' ORDER BY user_id, module_id)) FROM platform.balances), '-'),
		COALESCE((SELECT md5(string_agg(user_id::text || ':' || enabled::text || ':' || COALESCE(enabled_until::text, '-') || ':' || COALESCE(changed_by::text, '-'), ',' ORDER BY user_id)) FROM platform.m3_entitlements), '-'),
		COALESCE((SELECT md5(string_agg(unit || ':' || cost::text || ':' || COALESCE(changed_by::text, '-') || ':' || updated_at::text, ',' ORDER BY unit)) FROM platform.unit_costs), '-'),
		COALESCE((SELECT md5(string_agg(id::text || ':' || is_active::text || ':' || email, ',' ORDER BY id)) FROM public.users), '-'))`)
}

// requireRefused fails unless err is (or wraps) want and the world is exactly as before.
func (e *aduEnv) requireRefused(what string, err, want error, before string) {
	e.t.Helper()
	if !errors.Is(err, want) {
		e.t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
	if after := e.world(); after != before {
		e.t.Fatalf("%s was refused with %v but left something behind: the world was %s and is %s", what, err, before, after)
	}
}

// requireInvalid fails unless err is a ValidationError for the field and the world is as before.
func (e *aduEnv) requireInvalid(what string, err error, field, before string) {
	e.t.Helper()
	var ve *admin.ValidationError
	if !errors.As(err, &ve) {
		e.t.Fatalf("%s: err = %v, want a ValidationError for %q", what, err, field)
	}
	if ve.Field != field {
		e.t.Fatalf("%s: the ValidationError names %q (%s), want %q", what, ve.Field, ve.Why, field)
	}
	if after := e.world(); after != before {
		e.t.Fatalf("%s was refused (%v) but left something behind: the world was %s and is %s", what, err, before, after)
	}
}

// ---- the login service's invitation, as a fake that behaves like it ----

// aduInviteCall is what one call of the fake inviter saw.
type aduInviteCall struct {
	Email, Redirect string
	// OpenTransactions is how many platform_app backends were idle IN A TRANSACTION while the call ran: a call to another service must hold none.
	OpenTransactions int64
}

// aduInviter is the invitation of the login service: it creates the login (a row of auth.users, by the superuser) and answers its id, or answers what it is told to.
type aduInviter struct {
	e     *aduEnv
	mu    sync.Mutex
	calls []aduInviteCall
	err   error  // answered instead of a login
	fixed string // when set, the id answered (no login is created)
	id    string // the login the last successful call created
}

func (e *aduEnv) inviter() *aduInviter { return &aduInviter{e: e} }

func (f *aduInviter) Invite(ctx context.Context, email, redirect string) (string, error) {
	var open int64
	if err := f.e.admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND usename = 'platform_app' AND state LIKE 'idle in transaction%'`).Scan(&open); err != nil {
		return "", err
	}
	f.mu.Lock()
	f.calls = append(f.calls, aduInviteCall{Email: email, Redirect: redirect, OpenTransactions: open})
	f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	if f.fixed != "" {
		return f.fixed, nil
	}
	id := f.e.nextID("e1000000")
	if _, err := f.e.admin.Exec(ctx, "INSERT INTO auth.users (id, email) VALUES ($1, $2)", id, email); err != nil {
		return "", err
	}
	f.id = id
	return id, nil
}

func (f *aduInviter) seen() []aduInviteCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]aduInviteCall(nil), f.calls...)
}
