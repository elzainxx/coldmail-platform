//go:build harness

package harness

import (
	"fmt"
	"sync"
	"testing"

	"github.com/coldmail-platform/platform/internal/admin"
)

// Helpers of the database tests of the module operations (admin_modules_*_test.go, chunk C8): the audit rows around a call to a module, and the stuck-jobs read. Every name starts with `amod` so that it
// cannot clash with the helpers of the other files of this package.
//
// The shape every test shares is the money fixtures (newMnyEnv: a migrated scratch database of its own, a SUPERUSER connection that only seeds and observes, a pool of REAL logins as platform_app, three
// customers and two administrators) with the admin store under test over that pool, so it runs with exactly the privileges the service has. There is NO module here: a module call is a function the test
// passes in, because what is proved is the store's order of rows around it (the module-dependent proofs are the browser suite's).

const (
	amodAccount = "11111111-1111-4111-8111-111111111111"
	amodCanary  = "CANARY-MODULE-TEXT-7734 sk-live-ABCDEF"
)

type amodEnv struct {
	*mnyEnv
	st *admin.Store
}

func newAmodEnv(t *testing.T) *amodEnv {
	t.Helper()
	e := &amodEnv{mnyEnv: newMnyEnv(t)}
	e.st = admin.New(e.pool)
	return e
}

// amodRow is one row of platform.admin_audit as the database holds it.
type amodRow struct {
	ID                                                             int64
	AdminID, EntryType, Action, TargetType, TargetID, User, Reason string
	Details                                                        string
	Outcome, ModuleReason                                          string
}

func (e *amodEnv) mark() int64 {
	e.t.Helper()
	return e.int("SELECT COALESCE(max(id), 0) FROM platform.admin_audit")
}

// rowsAfter lists the audit rows after the mark, oldest first, through the SUPERUSER connection: another session than the store's, so it sees COMMITTED rows only.
func (e *amodEnv) rowsAfter(mark int64) []amodRow {
	e.t.Helper()
	rows, err := e.admin.Query(testCtx(e.t), `SELECT id, admin_id::text, entry_type, action, target_type, target_id, COALESCE(target_user_id::text, ''), reason, details::text,
			COALESCE(details->>'outcome', ''), COALESCE(details->>'module_reason', '')
		FROM platform.admin_audit WHERE id > $1 ORDER BY id`, mark)
	if err != nil {
		e.t.Fatalf("cannot read the audit log: %v", err)
	}
	defer rows.Close()
	var out []amodRow
	for rows.Next() {
		var r amodRow
		if err := rows.Scan(&r.ID, &r.AdminID, &r.EntryType, &r.Action, &r.TargetType, &r.TargetID, &r.User, &r.Reason, &r.Details, &r.Outcome, &r.ModuleReason); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func amodOutcomes(rows []amodRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Outcome
	}
	return out
}

// amodAccountCall is the audited call of the tests: a quarantine of a module 2 account owned by the first customer.
func amodAccountCall(reason string) admin.ModuleCall {
	return admin.ModuleCall{
		Module: "m2", Action: admin.ModuleAccountAction("quarantine"), Subject: amodAccount, TargetUserID: mnyUserA, Reason: reason,
		Details: map[string]any{"module": "m2", "id": amodAccount, "verb": "quarantine", "from": map[string]any{"quarantined": false}},
	}
}

// refuseAudit makes the database refuse an INSERT into platform.admin_audit whose details.outcome is in the list (an empty list refuses every insert): a trigger the superuser creates, removed when the
// test ends or when the returned function is called. It checks the fault bites, so a test that relies on it is not passing for another reason.
func (e *amodEnv) refuseAudit(outcomes ...string) (restore func()) {
	e.t.Helper()
	when := ""
	if len(outcomes) > 0 {
		quoted := ""
		for i, o := range outcomes {
			if i > 0 {
				quoted += ", "
			}
			quoted += "'" + o + "'"
		}
		when = " WHEN (NEW.details->>'outcome' IN (" + quoted + "))"
	}
	e.exec(`CREATE FUNCTION platform.amod_refuse_audit() RETURNS trigger LANGUAGE plpgsql AS $fn$
		BEGIN RAISE EXCEPTION 'test: the audit row is refused' USING ERRCODE = 'P0001'; END $fn$`)
	e.exec(`CREATE TRIGGER amod_refuse_audit BEFORE INSERT ON platform.admin_audit FOR EACH ROW` + when + ` EXECUTE FUNCTION platform.amod_refuse_audit()`)
	var once sync.Once
	restore = func() {
		once.Do(func() {
			e.exec("DROP TRIGGER amod_refuse_audit ON platform.admin_audit")
			e.exec("DROP FUNCTION platform.amod_refuse_audit()")
		})
	}
	e.t.Cleanup(restore)
	probe := "requested"
	if len(outcomes) > 0 {
		probe = outcomes[0]
	}
	if _, err := e.admin.Exec(testCtx(e.t), `INSERT INTO platform.admin_audit (admin_id, entry_type, action, target_type, target_id, reason, details) VALUES ($1, 'action', 'test.probe', 'x', 'x', 'probe', jsonb_build_object('outcome', $2::text))`, mnyAdminA, probe); err == nil {
		e.t.Fatal("the fault trigger did not refuse an audit insert: the test would prove nothing")
	}
	return restore
}

// amodModuleError is an error of a failed module call with a closed reason, as internal/modops.Error is, and with the module's text in its message.
type amodModuleError struct{ reason string }

func (e amodModuleError) Error() string        { return fmt.Sprintf("the module said: %s", amodCanary) }
func (e amodModuleError) ModuleReason() string { return e.reason }
