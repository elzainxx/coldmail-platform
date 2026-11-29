//go:build harness

package harness

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// Phase 8, chunk A5: the audit rows around a call to MODULE 1's operator API, on a REAL database (internal/admin/modules_m1.go; the order is proved over a fake writer by internal/admin/modules_m1_test.go and these
// tests prove the real writer). What only a database can show: the request row is committed (another session sees it) before module 1 is called; its id, which the database assigns and the application role cannot
// read from the sequence, is read back by the nonce the row carries, so that the Idempotency-Key the call is given is "plat-<that id>-<that nonce>" even when the same administrator writes other rows at the
// same moment; the refusals (a disabled administrator, a session that is not live, an audit insert the database refuses) call nothing. The module is a function the test passes in.
//
// Runs in db-tests (no module container): the runner is its first real run.

const amodM1Node = "node-a"

func amodM1Call(reason string) admin.M1Call {
	return admin.M1Call{
		Action: admin.ActionM1NodeDrain, Subject: amodM1Node, Reason: reason,
		Details: map[string]any{"module": "m1", "node": amodM1Node, "verb": "drain"},
	}
}

// intentOf reads what the request row says of itself, through the superuser (another session than the store's).
func (e *amodEnv) intentOf(id int64) (nonce, action string) {
	e.t.Helper()
	if err := e.admin.QueryRow(testCtx(e.t), "SELECT COALESCE(details->>'intent', ''), action FROM platform.admin_audit WHERE id = $1", id).Scan(&nonce, &action); err != nil {
		e.t.Fatalf("the request row %d is not in the audit log: %v", id, err)
	}
	return nonce, action
}

var amodKeyRe = regexp.MustCompile(`^plat-([0-9]+)-([0-9a-f]{32})$`)

// TestAdmin_M1Call_TheRequestRowIsCommittedBeforeTheCallAndItsIdAndNonceDecideTheKey: at the moment module 1 is called, ANOTHER session already sees exactly one committed row, the request, and the key the call was
// given is plat-<that row's id>-<the nonce in that row>; the outcome row, written after, names the same id and key and carries what the call came to. The control is the next test, where the request row cannot be
// written and the call is never made.
func TestAdmin_M1Call_TheRequestRowIsCommittedBeforeTheCallAndItsIdAndNonceDecideTheKey(t *testing.T) {
	e := newAmodEnv(t)
	mark := e.mark()
	var seenMid []amodRow
	var key string
	run, err := e.st.RunM1Call(testCtx(t), mnyAdminA, amodM1Call("  the node is being re-racked  "), func(_ context.Context, k string) (admin.M1Done, error) {
		seenMid, key = e.rowsAfter(mark), k
		return admin.M1Done{Details: map[string]any{"operation_id": "op-1", "verified": true, "before": map[string]any{"drained": false}, "after": map[string]any{"drained": true}}}, nil
	})
	if err != nil || !run.Called || !run.OutcomeRecorded {
		t.Fatalf("run %+v, err %v", run, err)
	}
	if len(seenMid) != 1 || seenMid[0].Outcome != "requested" {
		t.Fatalf("at the moment of the call another session saw %+v, want exactly the committed request row", seenMid)
	}
	m := amodKeyRe.FindStringSubmatch(key)
	if m == nil || m[1] != fmt.Sprint(seenMid[0].ID) || run.RequestID != seenMid[0].ID || run.IdempotencyKey != key {
		t.Fatalf("the key is %q for the request row %d (the run says %d and %q), want plat-<the row's id>-<a 128-bit nonce>", key, seenMid[0].ID, run.RequestID, run.IdempotencyKey)
	}
	if nonce, action := e.intentOf(seenMid[0].ID); nonce != m[2] || action != "module.m1.node.drain" {
		t.Fatalf("the request row records the nonce %q and the action %q; the key's nonce is %q", nonce, action, m[2])
	}
	rows := e.rowsAfter(mark)
	if got := amodOutcomes(rows); len(got) != 2 || got[0] != "requested" || got[1] != "done" {
		t.Fatalf("the rows are %v, want requested then done", got)
	}
	for _, r := range rows {
		if r.AdminID != mnyAdminA || r.EntryType != "action" || r.Action != "module.m1.node.drain" || r.TargetType != "module" || r.TargetID != "m1/"+amodM1Node || r.User != "" || r.Reason != "the node is being re-racked" {
			t.Errorf("a row is %+v", r)
		}
	}
	for _, want := range []string{`"intent_id": ` + fmt.Sprint(seenMid[0].ID), `"idempotency_key": "` + key + `"`, `"operation_id": "op-1"`, `"verified": true`, `"module": "m1"`, `"node": "node-a"`} {
		if !strings.Contains(rows[1].Details, want) {
			t.Errorf("the outcome row lacks %s: %s", want, rows[1].Details)
		}
	}
	if strings.Contains(rows[0].Details, "idempotency_key") || strings.Contains(rows[0].Details, "operation_id") {
		t.Errorf("the request row already holds what only the outcome knows: %s", rows[0].Details)
	}
}

// TestAdmin_M1Call_IfTheRequestRowCannotBeWrittenTheModuleIsNeverCalled: the database refuses the audit insert (a trigger), the call is not made, nothing is written and the error is the closed audit_unavailable, not
// the database's words. The control removes the fault and the same call goes through.
func TestAdmin_M1Call_IfTheRequestRowCannotBeWrittenTheModuleIsNeverCalled(t *testing.T) {
	e := newAmodEnv(t)
	restore := e.refuseAudit()
	mark, calls := e.mark(), 0
	run, err := e.st.RunM1Call(testCtx(t), mnyAdminA, amodM1Call("drain for maintenance"), func(context.Context, string) (admin.M1Done, error) { calls++; return admin.M1Done{}, nil })
	if !errors.Is(err, admin.ErrAuditUnavailable) || calls != 0 || run.Called {
		t.Fatalf("err %v, calls %d, run %+v: module 1 must not be called when the request row cannot be written", err, calls, run)
	}
	if strings.Contains(err.Error(), "test: the audit row is refused") {
		t.Errorf("the database's text is in the error: %v", err)
	}
	if n := len(e.rowsAfter(mark)); n != 0 {
		t.Fatalf("%d audit rows were written although the insert was refused", n)
	}
	restore()
	if _, err := e.st.RunM1Call(testCtx(t), mnyAdminA, amodM1Call("drain for maintenance"), func(context.Context, string) (admin.M1Done, error) { calls++; return admin.M1Done{}, nil }); err != nil || calls != 1 {
		t.Fatalf("control: err %v, calls %d", err, calls)
	}
	if got := amodOutcomes(e.rowsAfter(mark)); len(got) != 2 {
		t.Fatalf("control: rows %v", got)
	}
}

// TestAdmin_M1Call_TheIdIsTheRowsOwnWhenTheSameAdministratorWritesOtherRowsAtTheSameTime: six calls of one administrator, the same action and the same node, each blocked INSIDE its call until all six request rows are
// committed (so the newest row of the administrator is never the caller's own). Every call must still be given the id and nonce of ITS row: six distinct keys, each plat-<id>-<nonce> naming a row that
// carries exactly that nonce. The id read back by "the newest row" would give most of them another's key and a replay of another's answer.
func TestAdmin_M1Call_TheIdIsTheRowsOwnWhenTheSameAdministratorWritesOtherRowsAtTheSameTime(t *testing.T) {
	e := newAmodEnv(t)
	const n = 6
	var started sync.WaitGroup
	started.Add(n)
	release := make(chan struct{})
	go func() { started.Wait(); close(release) }()
	keys := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.st.RunM1Call(testCtx(t), mnyAdminA, amodM1Call("drain for maintenance"), func(_ context.Context, k string) (admin.M1Done, error) {
				keys[i] = k
				started.Done()
				select { // the other five request rows are committed by now: the proof that the calls overlapped (a call that never started must not hang the rest for ever)
				case <-release:
				case <-time.After(30 * time.Second):
				}
				return admin.M1Done{}, nil
			})
		}()
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, k := range keys {
		if errs[i] != nil {
			t.Fatalf("call %d: %v", i, errs[i])
		}
		m := amodKeyRe.FindStringSubmatch(k)
		if m == nil || seen[k] {
			t.Fatalf("call %d was given the key %q (a repeat, or not plat-<id>-<nonce>): %v", i, k, keys)
		}
		seen[k] = true
		var id int64
		_, _ = fmt.Sscan(m[1], &id)
		if nonce, _ := e.intentOf(id); nonce != m[2] {
			t.Errorf("call %d: the key names row %d, whose nonce is %q, not the key's %q: it was given another call's row", i, id, nonce, m[2])
		}
	}
	// the control: the proof above could fail: a key built from the NEWEST row of the administrator names a row whose nonce is not the key's, for at least five of the six
	wrong := 0
	for _, k := range keys {
		m := amodKeyRe.FindStringSubmatch(k)
		var newest int64
		if err := e.admin.QueryRow(testCtx(t), "SELECT max(id) FROM platform.admin_audit WHERE admin_id = $1 AND action = 'module.m1.node.drain' AND details->>'outcome' = 'requested'", mnyAdminA).Scan(&newest); err != nil {
			t.Fatal(err)
		}
		if nonce, _ := e.intentOf(newest); nonce != m[2] {
			wrong++
		}
	}
	if wrong < n-1 {
		t.Fatalf("control: only %d of %d keys would have been wrong with the newest row's id: the calls did not overlap, so the test above proved nothing", wrong, n)
	}
}

// TestAdmin_M1Call_ARepeatIsAnUnchangedOutcomeAndAFailureHoldsOnlyAClosedWord: a call whose error says it changed nothing writes an outcome row `unchanged`; one that failed writes `failed` and its closed word, and
// the module's own words (in the error's text) are in no row.
func TestAdmin_M1Call_ARepeatIsAnUnchangedOutcomeAndAFailureHoldsOnlyAClosedWord(t *testing.T) {
	e := newAmodEnv(t)
	mark := e.mark()
	if _, err := e.st.RunM1Call(testCtx(t), mnyAdminA, amodM1Call("drain for maintenance"), func(context.Context, string) (admin.M1Done, error) {
		return admin.M1Done{}, m1NoChange{amodM1Error{"already_in_state"}}
	}); err == nil {
		t.Fatal("the call's own error was not returned")
	}
	if _, err := e.st.RunM1Call(testCtx(t), mnyAdminA, amodM1Call("drain for maintenance"), func(context.Context, string) (admin.M1Done, error) {
		return admin.M1Done{Details: map[string]any{"verified": false, "acknowledged": true}}, amodModuleError{"module_unavailable"}
	}); err == nil {
		t.Fatal("the call's own error was not returned")
	}
	if _, err := e.st.RunM1Call(testCtx(t), mnyAdminA, amodM1Call("drain for maintenance"), func(context.Context, string) (admin.M1Done, error) {
		return admin.M1Done{Outcome: admin.OutcomeUnchanged}, nil
	}); err != nil {
		t.Fatal(err)
	}
	rows := e.rowsAfter(mark)
	if got := amodOutcomes(rows); fmt.Sprint(got) != "[requested unchanged requested failed requested unchanged]" {
		t.Fatalf("the outcomes are %v, want a repeat and a dial already as asked to be `unchanged` and a failure `failed`", got)
	}
	if rows[1].ModuleReason != "already_in_state" || rows[3].ModuleReason != "module_unavailable" || rows[5].ModuleReason != "" {
		t.Errorf("the closed words are %q, %q, %q", rows[1].ModuleReason, rows[3].ModuleReason, rows[5].ModuleReason)
	}
	if !strings.Contains(rows[3].Details, `"acknowledged": true`) {
		t.Errorf("the failed row lacks what the call said of itself: %s", rows[3].Details)
	}
	for _, r := range rows {
		if strings.Contains(r.Details, amodCanary) {
			t.Errorf("a row holds the module's words: %s", r.Details)
		}
	}
}

type amodM1Error struct{ code string }

func (e amodM1Error) Error() string        { return fmt.Sprintf("the module said: %s", amodCanary) }
func (e amodM1Error) ModuleReason() string { return e.code }

type m1NoChange struct{ amodM1Error }

func (m1NoChange) NoChange() bool { return true }

// TestAdmin_M1Call_ADisabledAdministratorAndASessionThatIsNotLiveCallNothing: before the first row the store refuses a disabled administrator (ErrNotAdmin) and a session the platform has no live row for
// (ErrNoSession), the call is not made and nothing is written; the paired control is the same administrator with the harness's live session.
func TestAdmin_M1Call_ADisabledAdministratorAndASessionThatIsNotLiveCallNothing(t *testing.T) {
	e := newAmodEnv(t)
	mark, calls := e.mark(), 0
	count := func(context.Context, string) (admin.M1Done, error) { calls++; return admin.M1Done{}, nil }

	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminB)
	if run, err := e.st.RunM1Call(testCtx(t), mnyAdminB, amodM1Call("drain for maintenance"), count); !errors.Is(err, admin.ErrNotAdmin) || calls != 0 || run.Called {
		t.Fatalf("a disabled administrator: err %v, calls %d, run %+v", err, calls, run)
	}
	other := admin.WithSession(testCtx(t), "5e55e550-0000-4000-8000-0000000000ff")
	if run, err := e.st.RunM1Call(other, mnyAdminA, amodM1Call("drain for maintenance"), count); !errors.Is(err, admin.ErrNoSession) || err != admin.ErrNoSession || calls != 0 || run.Called {
		t.Fatalf("a session with no live row: err %v, calls %d, run %+v, want ErrNoSession itself (the API maps it to the second factor)", err, calls, run)
	}
	if n := len(e.rowsAfter(mark)); n != 0 {
		t.Fatalf("a refused call wrote %d rows", n)
	}
	if _, err := e.st.RunM1Call(testCtx(t), mnyAdminA, amodM1Call("drain for maintenance"), count); err != nil || calls != 1 {
		t.Fatalf("control: err %v, calls %d", err, calls)
	}
}
