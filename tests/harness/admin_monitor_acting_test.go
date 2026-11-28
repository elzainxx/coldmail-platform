//go:build harness

package harness

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/jobs"
)

// Phase 7 C6, acting for a user (decision 13): an administrator cancels, pauses or resumes a user's job. Real Postgres, the real stores. The properties:
//
//	CancelReleases...           an admin's cancel of a job leaves the same ledger, balance, results and free slot as the owner's cancel of a twin job, the job's event names the administrator, the audit row
//	                            (job.cancel) names the admin, the owner, the reason and the two statuses, and the reason is not in the job's own history (the customer reads that)
//	ADeniedAuditRow...          when the audit row cannot be written the job is NOT moved (status, reserve, balance, results, events: the whole database is as it was), for each of the three moves; the
//	                            control: the same call with the audit allowed again does the move
//	PauseAndResume...           a scheduled job and a running one, a module that cannot pause (refused, no audit row), a module 1 cancel of a running job (the request)
//	EveryRefusal...             for every status and every one of the three moves the admin's answer is the owner's answer (the same final status, the same refusal word, the same money), on twin jobs
//	TheUsersOwnRoutes...        another user still cannot see, or move, a job through the user's routes, before and after an admin acted on it; an administrator's token is no key to them either

func TestAdminActing_CancelReleasesTheReserveAndFreesTheSlotExactlyAsTheOwnersCancelDoes(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A, B := mnyUserA, mnyUserB
	e.fund(A, "m2", 100)
	e.fund(B, "m2", 100)
	jA, pA := e.previewed(A, "m2", 5)
	e.confirm(A, jA.ID, pA.Fingerprint)
	jB, pB := e.previewed(B, "m2", 5)
	e.confirm(B, jB.ID, pB.Fingerprint)
	e.requireBal("A after the confirm", A, "m2", 95, 5)
	e.requireBal("B after the confirm", B, "m2", 95, 5)
	nAudit := e.auditCount()

	gotA, err := e.jobs.Cancel(ctx, A, jA.ID) // the owner cancels A's job
	if err != nil {
		t.Fatalf("the owner's cancel: %v", err)
	}
	if e.auditCount() != nAudit {
		t.Fatal("a user's own cancel wrote an audit row: the audit log is the administrators'")
	}
	gotB, err := e.acting.Cancel(ctx, mnyAdminA, jB.ID, "  customer asked in ticket 7  ") // an administrator cancels B's job, naming only the job
	if err != nil {
		t.Fatalf("the administrator's cancel: %v", err)
	}
	if gotB.Status != gotA.Status || gotB.Status != "cancelled" || gotB.FinishedAt == nil || gotB.UserID != B || gotB.UserEmail != "money-b@example.test" || gotB.Counts.Results != 5 {
		t.Fatalf("the cancelled jobs are %s / %+v", gotA.Status, gotB)
	}

	// the same money, the same results, the same ledger rows of the job (kind and amounts), the same free slot
	e.requireBal("A after the owner's cancel", A, "m2", 100, 0)
	e.requireBal("B after the administrator's cancel", B, "m2", 100, 0)
	ledger := func(job string) []string {
		return e.rows("SELECT kind || ':' || available_delta || ':' || reserved_delta FROM platform.ledger WHERE job_id = $1 ORDER BY id", job)
	}
	if la, lb := ledger(jA.ID), ledger(jB.ID); !reflect.DeepEqual(la, lb) || len(la) != 2 {
		t.Errorf("the job's ledger rows: owner's cancel %v, administrator's cancel %v: want the same reserve and release", la, lb)
	}
	if ra, rb := e.ruleCounts(jA.ID), e.ruleCounts(jB.ID); !reflect.DeepEqual(ra, rb) || ra["P-01"] != 5 {
		t.Errorf("the results: owner's cancel %v, administrator's cancel %v: want five P-01 each", ra, rb)
	}
	if e.int("SELECT count(*) FROM platform.ledger WHERE job_id = $1 AND kind = 'release' AND available_delta = 5", jB.ID) != 1 {
		t.Error("the ledger does not hold exactly one release of the 5 credits")
	}
	e.requireBooks("after both cancels")
	j2, p2 := e.previewed(B, "m2", 2)
	if _, err := e.tryConfirm(B, j2.ID, p2.Fingerprint, e.key(), nil); err != nil {
		t.Errorf("the slot is not free after the administrator's cancel: %v", err)
	}

	// the event names the administrator (acting_admin_id), says so in words that hold no reason of theirs, and is the transition the database allowed for an admin
	var kind, actingUser, actingAdmin, reason string
	if err := e.admin.QueryRow(testCtx(t), `SELECT actor_kind, COALESCE(acting_user_id::text, ''), COALESCE(acting_admin_id::text, ''), reason FROM platform.job_events
		WHERE job_id = $1 AND kind = 'transition' AND to_status = 'cancelled'`, jB.ID).Scan(&kind, &actingUser, &actingAdmin, &reason); err != nil {
		t.Fatal(err)
	}
	if kind != "admin" || actingUser != "" || actingAdmin != mnyAdminA || reason != "cancelled by an administrator before it started" {
		t.Errorf("the transition event is %q user %q admin %q reason %q", kind, actingUser, actingAdmin, reason)
	}
	if n := e.int("SELECT count(*) FROM platform.job_events WHERE reason LIKE '%ticket 7%' OR detail::text LIKE '%ticket 7%'"); n != 0 {
		t.Errorf("the administrator's reason is in %d event(s) of the job's own history, which the customer reads", n)
	}
	// and the owner's own twin reads as it always did
	if lines := e.eventLines(jA.ID); lines[len(lines)-1] != "transition|confirmed>cancelled|user|"+A+"|cancelled by the user before it started" {
		t.Errorf("the owner's event changed: %q", lines[len(lines)-1])
	}

	// THE AUDIT ROW: one, in the same transaction, naming the administrator, the job, the OWNER (read from the job: the administrator named only the job), the trimmed reason and the two statuses
	a := e.requireOneAudit("the administrator's cancel", "job.cancel", jB.ID)
	if a.Admin != mnyAdminA || a.EntryType != "action" || a.TargetType != "job" || a.TargetUser != B || a.Reason != "customer asked in ticket 7" {
		t.Errorf("the audit row is %+v", a)
	}
	if !e.boolQ(`SELECT details = '{"from_status": "confirmed", "to_status": "cancelled"}'::jsonb FROM platform.admin_audit WHERE id = ` + fmt.Sprint(a.ID)) {
		t.Errorf("the audit details are %s", a.Details)
	}
	if e.auditCount() != nAudit+1 {
		t.Errorf("the audit log grew by %d rows, want 1", e.auditCount()-nAudit)
	}

	// a second cancel changes nothing (the job is cancelled and stays so), and is audited as what it was: a request that moved nothing
	money := func() string {
		return e.str(`SELECT (SELECT count(*) FROM platform.ledger)::text || '/' || (SELECT count(*) FROM platform.job_events)::text || '/' || (SELECT count(*) FROM platform.job_results)::text
			|| '/' || COALESCE((SELECT md5(string_agg(user_id::text || module_id || ':' || available::text || ':' || reserved::text, ',' ORDER BY user_id, module_id)) FROM platform.balances), '-')`)
	}
	before := money()
	again, err := e.acting.Cancel(ctx, mnyAdminB, jB.ID, "a second look")
	if err != nil || again.Status != "cancelled" {
		t.Fatalf("a second cancel: %v %s", err, again.Status)
	}
	if after := money(); after != before {
		t.Errorf("a second cancel changed the ledger, the events, the results or the balances: %s -> %s", before, after)
	}
	rows := e.auditRows("action = 'job.cancel' AND target_id = $1 AND admin_id = $2", jB.ID, mnyAdminB)
	if len(rows) != 1 || !e.boolQ(`SELECT details = '{"from_status": "cancelled", "to_status": "cancelled"}'::jsonb FROM platform.admin_audit WHERE id = `+fmt.Sprint(rows[0].ID)) {
		t.Errorf("the second cancel's audit: %+v", rows)
	}
	e.requireBal("a second cancel moved no money", B, "m2", 98, 2) // the slot job j2 holds its 2 credits; the cancelled job's 5 are still back
	e.requireBooks("after the second cancel")
}

func TestAdminActing_ADeniedAuditRowMeansTheJobIsNotMoved(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A := mnyUserA
	e.fund(A, "m2", 100)

	// ---- cancel: a confirmed job holds a reserve, which a cancel would release ----
	j, p := e.previewed(A, "m2", 5)
	e.confirm(A, j.ID, p.Fingerprint)
	before := e.writes()
	e.refuseAudits()
	_, err := e.acting.Cancel(ctx, mnyAdminA, j.ID, "the audit row will be refused")
	jbsIs(t, "a cancel whose audit row is refused", err, admin.ErrAuditUnavailable)
	e.requireWrites("a cancel whose audit row was refused (the move, its results, its release and its event are all rolled back)", before)
	if e.jobStatus(j.ID) != "confirmed" || e.reserveRows(j.ID) != 1 || e.int("SELECT count(*) FROM platform.ledger WHERE job_id = $1 AND kind = 'release'", j.ID) != 0 {
		t.Fatalf("the job is %s with %d reserve row(s) after a refused audit", e.jobStatus(j.ID), e.reserveRows(j.ID))
	}
	e.requireBal("the reserve is still held", A, "m2", 95, 5)
	if e.int("SELECT count(*) FROM platform.job_results WHERE job_id = $1", j.ID) != 0 {
		t.Error("a refused cancel left results behind")
	}
	if e.auditCount() != 0 {
		t.Fatalf("%d audit rows exist although every insert was refused", e.auditCount())
	}
	// the control: with the audit allowed the SAME call moves the job
	e.allowAudits()
	got, err := e.acting.Cancel(ctx, mnyAdminA, j.ID, "the audit row is allowed now")
	if err != nil || got.Status != "cancelled" {
		t.Fatalf("the control cancel: %v %s", err, got.Status)
	}
	e.requireBal("the control cancel released the reserve", A, "m2", 100, 0)
	e.requireOneAudit("the control cancel", "job.cancel", j.ID)
	e.requireBooks("after the control cancel")

	// ---- pause and resume: a scheduled job ----
	j2, p2 := e.previewed(A, "m2", 3)
	start := time.Now().Add(2 * time.Hour)
	if _, err := e.tryConfirm(A, j2.ID, p2.Fingerprint, e.key(), &start); err != nil {
		t.Fatal(err)
	}
	n := e.auditCount()
	before = e.writes()
	e.refuseAudits()
	_, err = e.acting.Pause(ctx, mnyAdminA, j2.ID, "the audit row will be refused")
	jbsIs(t, "a pause whose audit row is refused", err, admin.ErrAuditUnavailable)
	e.requireWrites("a pause whose audit row was refused", before)
	if e.jobStatus(j2.ID) != "scheduled" || e.auditCount() != n {
		t.Fatalf("the job is %s after a refused pause (audit rows %d -> %d)", e.jobStatus(j2.ID), n, e.auditCount())
	}
	e.allowAudits()
	if g, err := e.acting.Pause(ctx, mnyAdminA, j2.ID, "the audit row is allowed now"); err != nil || g.Status != "paused" {
		t.Fatalf("the control pause: %v %s", err, g.Status)
	}
	e.requireOneAudit("the control pause", "job.pause", j2.ID)

	before = e.writes()
	e.refuseAudits()
	_, err = e.acting.Resume(ctx, mnyAdminA, j2.ID, "the audit row will be refused")
	jbsIs(t, "a resume whose audit row is refused", err, admin.ErrAuditUnavailable)
	e.requireWrites("a resume whose audit row was refused", before)
	if e.jobStatus(j2.ID) != "paused" {
		t.Fatalf("the job is %s after a refused resume", e.jobStatus(j2.ID))
	}
	e.allowAudits()
	if g, err := e.acting.Resume(ctx, mnyAdminA, j2.ID, "the audit row is allowed now"); err != nil || g.Status != "scheduled" {
		t.Fatalf("the control resume: %v %s", err, g.Status)
	}
	e.requireOneAudit("the control resume", "job.resume", j2.ID)
	e.requireBooks("after the pause and the resume")
}

func TestAdminActing_PauseAndResumeAScheduledJobAndARunningOneAndWhatAModuleCannotDo(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	A, B, C := mnyUserA, mnyUserB, mnyUserC

	// a scheduled job: pause defers its start, the slot and the reserve are held; resume goes back to scheduled
	e.fund(A, "m2", 100)
	j, p := e.previewed(A, "m2", 3)
	start := time.Now().Add(2 * time.Hour)
	if _, err := e.tryConfirm(A, j.ID, p.Fingerprint, e.key(), &start); err != nil {
		t.Fatal(err)
	}
	paused, err := e.acting.Pause(ctx, mnyAdminA, j.ID, "holding the start for the owner")
	if err != nil || paused.Status != "paused" || paused.PausedFrom != "scheduled" || paused.UserID != A {
		t.Fatalf("Pause: %v %+v", err, paused)
	}
	e.requireBal("a paused job holds its reserve", A, "m2", 97, 3)
	pa := e.requireOneAudit("the pause", "job.pause", j.ID)
	if pa.Admin != mnyAdminA || pa.TargetUser != A || pa.Reason != "holding the start for the owner" || !e.boolQ(`SELECT details = '{"from_status": "scheduled", "to_status": "paused"}'::jsonb FROM platform.admin_audit WHERE id = `+fmt.Sprint(pa.ID)) {
		t.Errorf("the pause's audit row: %+v", pa)
	}
	if e.int("SELECT count(*) FROM platform.job_events WHERE job_id = $1 AND actor_kind = 'admin' AND acting_admin_id = $2 AND to_status = 'paused'", j.ID, mnyAdminA) != 1 {
		t.Error("the pause event does not name the administrator")
	}
	// a resume of a job that is not paused is the owner's refusal, and leaves no audit row
	other, po := e.previewed(B, "m2", 1)
	_ = po
	n, w := e.auditCount(), e.writes()
	_, err = e.acting.Resume(ctx, mnyAdminA, other.ID, "this job was never paused")
	var mr *admin.MoveRefusedError
	if !errors.As(err, &mr) || mr.Why != "not_paused" || !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("resuming a job that is not paused: %v, want a refused move (not_paused)", err)
	}
	e.requireWrites("a refused resume", w)
	if e.auditCount() != n {
		t.Error("a refused move wrote an audit row")
	}
	resumed, err := e.acting.Resume(ctx, mnyAdminB, j.ID, "the owner may start now")
	if err != nil || resumed.Status != "scheduled" || resumed.PausedFrom != "" {
		t.Fatalf("Resume: %v %+v", err, resumed)
	}
	if ra := e.requireOneAudit("the resume", "job.resume", j.ID); ra.Admin != mnyAdminB {
		t.Errorf("the resume's audit row names %s, want the administrator who resumed", ra.Admin)
	}

	// a RUNNING module 2 job is paused while running and resumes to running (its module can pause one)
	e.fund(B, "m2", 100)
	jr, pr := e.previewed(B, "m2", 4)
	e.confirm(B, jr.ID, pr.Fingerprint)
	jobWalkTo(t, e.admin, jr.ID, "running")
	pj, err := e.acting.Pause(ctx, mnyAdminA, jr.ID, "pausing a running send")
	if err != nil || pj.Status != "paused" || e.str("SELECT paused_from FROM platform.jobs WHERE id = $1", jr.ID) != "running" {
		t.Fatalf("pausing a running module 2 job: %v %+v", err, pj)
	}
	rj, err := e.acting.Resume(ctx, mnyAdminA, jr.ID, "resuming the send")
	if err != nil || rj.Status != "running" {
		t.Fatalf("resuming it: %v %+v", err, rj)
	}

	// a RUNNING module 1 job cannot be paused (the capability is a row): the owner's refusal, nothing written, no audit row
	e.fund(C, "m1", 100)
	j1, p1 := e.previewed(C, "m1", 3)
	e.confirm(C, j1.ID, p1.Fingerprint)
	jobWalkTo(t, e.admin, j1.ID, "running")
	n, w = e.auditCount(), e.writes()
	_, err = e.acting.Pause(ctx, mnyAdminA, j1.ID, "module 1 has no per-job pause")
	if !errors.As(err, &mr) || mr.Why != "job_module_cannot_pause" {
		t.Fatalf("pausing a running module 1 job: %v", err)
	}
	e.requireWrites("the refused pause of a running module 1 job", w)
	if e.auditCount() != n {
		t.Error("a refused pause wrote an audit row")
	}
	// ... but it can be cancelled: the REQUEST is recorded (cancelling), nothing is released until the engine ends it
	cj, err := e.acting.Cancel(ctx, mnyAdminA, j1.ID, "cancelling a running verification")
	if err != nil || cj.Status != "cancelling" || cj.CancelRequestedAt == nil {
		t.Fatalf("cancelling a running module 1 job: %v %+v", err, cj)
	}
	e.requireBal("the reserve of a cancelling job is still held", C, "m1", 97, 3)
	if e.int("SELECT count(*) FROM platform.ledger WHERE job_id = $1 AND kind = 'release'", j1.ID) != 0 {
		t.Error("a cancel request released credits: that is the engine's, after the module has answered")
	}
	ca := e.requireOneAudit("the cancel request", "job.cancel", j1.ID)
	if !e.boolQ(`SELECT details = '{"from_status": "running", "to_status": "cancelling"}'::jsonb FROM platform.admin_audit WHERE id = ` + fmt.Sprint(ca.ID)) {
		t.Errorf("the cancel request's details are %s", ca.Details)
	}
	e.requireBooks("after the moves")

	// an unknown job, a malformed id and a job id of nobody: not found, and no audit row
	n = e.auditCount()
	for _, id := range []string{mnyNobody, "x", "", strings.ToUpper(mnyNobody)} {
		if _, err := e.acting.Cancel(ctx, mnyAdminA, id, "there is no such job"); !errors.Is(err, admin.ErrNotFound) {
			t.Errorf("Cancel(%q): %v, want ErrNotFound", id, err)
		}
	}
	// and a reason that is not one is refused before anything is written
	for _, r := range []string{"", "  ", "ab", strings.Repeat("x", 501), "a\x00b is not text"} {
		if _, err := e.acting.Pause(ctx, mnyAdminA, j.ID, r); !errors.Is(err, admin.ErrReasonRequired) {
			t.Errorf("Pause with reason %q: %v, want ErrReasonRequired", r, err)
		}
	}
	if e.auditCount() != n {
		t.Error("a refused call wrote an audit row")
	}
}

// amoState is a job in a state of its lifecycle, made for a user the test names: build returns the job id.
type amoState struct {
	name  string
	build func(e *amoEnv, user string) string
}

func amoStates() []amoState {
	return []amoState{
		{"draft", func(e *amoEnv, u string) string { return e.create(u, "m2", 2).ID }},
		{"previewed", func(e *amoEnv, u string) string { j, _ := e.previewed(u, "m2", 2); return j.ID }},
		{"confirmed", func(e *amoEnv, u string) string { j, _ := e.confirmed(u, "m2", 2); return j.ID }},
		{"scheduled", func(e *amoEnv, u string) string {
			e.fund(u, "m2", 1000)
			j, p := e.previewed(u, "m2", 2)
			start := time.Now().Add(2 * time.Hour)
			if _, err := e.tryConfirm(u, j.ID, p.Fingerprint, e.key(), &start); err != nil {
				e.t.Fatalf("scheduled fixture: %v", err)
			}
			return j.ID
		}},
		{"paused from scheduled", func(e *amoEnv, u string) string {
			e.fund(u, "m2", 1000)
			j, p := e.previewed(u, "m2", 2)
			start := time.Now().Add(2 * time.Hour)
			if _, err := e.tryConfirm(u, j.ID, p.Fingerprint, e.key(), &start); err != nil {
				e.t.Fatalf("paused fixture: %v", err)
			}
			if _, err := e.jobs.Pause(testCtx(e.t), u, j.ID); err != nil {
				e.t.Fatalf("paused fixture: %v", err)
			}
			return j.ID
		}},
		{"running", func(e *amoEnv, u string) string {
			j, _ := e.confirmed(u, "m2", 2)
			jobWalkTo(e.t, e.admin, j.ID, "running")
			return j.ID
		}},
		{"paused from running", func(e *amoEnv, u string) string {
			j, _ := e.confirmed(u, "m2", 2)
			jobPauseWhileRunning(e.t, e.admin, j.ID)
			return j.ID
		}},
		{"cancelling", func(e *amoEnv, u string) string {
			j, _ := e.confirmed(u, "m2", 2)
			jobWalkTo(e.t, e.admin, j.ID, "running")
			if _, err := e.jobs.Cancel(testCtx(e.t), u, j.ID); err != nil {
				e.t.Fatalf("cancelling fixture: %v", err)
			}
			return j.ID
		}},
		{"cancelled", func(e *amoEnv, u string) string {
			j, _ := e.confirmed(u, "m2", 2)
			if _, err := e.jobs.Cancel(testCtx(e.t), u, j.ID); err != nil {
				e.t.Fatalf("cancelled fixture: %v", err)
			}
			return j.ID
		}},
	}
}

// amoOutcome is what a move came to, as one comparable word: the refusal's reason, or "ok".
func amoOutcome(err error) string {
	var na *jobs.NotAllowedError
	var mr *admin.MoveRefusedError
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &na):
		return "refused:" + na.Reason
	case errors.As(err, &mr):
		return "refused:" + mr.Why
	case errors.Is(err, jobs.ErrNotFound), errors.Is(err, admin.ErrNotFound):
		return "not_found"
	}
	return "other:" + err.Error()
}

// The admin's answer is the owner's answer: the table of every status against the three moves, on twin jobs of two users, one moved by the owner and one by an administrator. The twins must end in the same
// status (and the same place they paused from), hold the same credits, have recorded the same results and have been refused for the same word; an administrator's move is audited exactly when it was done.
func TestAdminActing_EveryRefusalAndEveryResultIsTheOwnersOnTwinJobs(t *testing.T) {
	e := newAmoEnv(t)
	ctx := testCtx(t)
	type op struct {
		name  string
		owner func(user, job string) error
		admin func(job string) error
	}
	ops := []op{
		{"cancel", func(u, j string) error { _, err := e.jobs.Cancel(ctx, u, j); return err }, func(j string) error { _, err := e.acting.Cancel(ctx, mnyAdminA, j, "parity check"); return err }},
		{"pause", func(u, j string) error { _, err := e.jobs.Pause(ctx, u, j); return err }, func(j string) error { _, err := e.acting.Pause(ctx, mnyAdminA, j, "parity check"); return err }},
		{"resume", func(u, j string) error { _, err := e.jobs.Resume(ctx, u, j); return err }, func(j string) error { _, err := e.acting.Resume(ctx, mnyAdminA, j, "parity check"); return err }},
	}
	digest := func(user, job string) string {
		return e.str(`SELECT j.status || '/' || COALESCE(j.paused_from, '-') || '/' || (SELECT count(*) FROM platform.job_results WHERE job_id = j.id)::text || '/' ||
			COALESCE((SELECT string_agg(kind || ':' || available_delta || ':' || reserved_delta, ',' ORDER BY id) FROM platform.ledger WHERE job_id = j.id), '-') || '/' ||
			COALESCE((SELECT available::text || ':' || reserved::text FROM platform.balances WHERE user_id = j.user_id AND module_id = j.module_id), '-')
			FROM platform.jobs j WHERE j.id = $1`, job)
	}
	var ok, refused, cases int
	for _, st := range amoStates() {
		for _, o := range ops {
			cases++
			uOwn, uAdm := e.newUser(), e.newUser()
			jOwn, jAdm := st.build(e, uOwn), st.build(e, uAdm)
			if d1, d2 := digest(uOwn, jOwn), digest(uAdm, jAdm); d1 != d2 {
				t.Fatalf("%s / %s: the twin fixtures differ before the move: %s against %s", st.name, o.name, d1, d2)
			}
			nBefore := e.auditCount()
			errOwn, errAdm := o.owner(uOwn, jOwn), o.admin(jAdm)
			wOwn, wAdm := amoOutcome(errOwn), amoOutcome(errAdm)
			if wOwn != wAdm {
				t.Errorf("%s / %s: the owner's answer is %q, the administrator's %q (%v / %v)", st.name, o.name, wOwn, wAdm, errOwn, errAdm)
			}
			if d1, d2 := digest(uOwn, jOwn), digest(uAdm, jAdm); d1 != d2 {
				t.Errorf("%s / %s: the twins ended differently: owner %s, administrator %s", st.name, o.name, d1, d2)
			}
			wantAudit := int64(0)
			if wAdm == "ok" {
				ok++
				wantAudit = 1
			} else {
				refused++
			}
			if got := e.auditCount() - nBefore; got != wantAudit {
				t.Errorf("%s / %s: the administrator's %s wrote %d audit row(s), want %d (one exactly when the move was done)", st.name, o.name, wAdm, got, wantAudit)
			}
		}
	}
	// the matrix is not vacuous: it holds moves that were done AND moves that were refused
	if cases != 27 || ok < 6 || refused < 6 {
		t.Fatalf("the matrix ran %d cases: %d done, %d refused: it must cover both kinds", cases, ok, refused)
	}
	e.requireBooks("after the parity matrix")
}

func TestAdminActing_TheUsersOwnRoutesStillCannotSeeAnotherUsersJobBeforeOrAfterAnAdminActed(t *testing.T) {
	e := newJapEnv(t)
	ctx := testCtx(t)
	st := admin.New(e.pool)
	act, err := admin.NewActing(st, e.jobs)
	if err != nil {
		t.Fatal(err)
	}
	A, B := mnyUserA, mnyUserB
	j, _ := e.confirmed(A, "m2", 3)
	id := j.ID

	probe := func(when string) {
		t.Helper()
		before := e.writes()
		for _, c := range []struct{ method, path string }{
			{"GET", "/v1/jobs/" + id}, {"GET", "/v1/jobs/" + id + "/events"}, {"GET", "/v1/jobs/" + id + "/results"}, {"GET", "/v1/jobs/" + id + "/results.csv"},
			{"POST", "/v1/jobs/" + id + "/cancel"}, {"POST", "/v1/jobs/" + id + "/pause"}, {"POST", "/v1/jobs/" + id + "/resume"},
		} {
			for _, user := range []string{B, mnyAdminA} { // another user, and an administrator's own login: neither is the owner
				e.json(user, c.method, c.path, nil).refused(t, 404, "not_found")
			}
		}
		e.requireWrites(when+": the other user's attempts wrote nothing", before)
		// the store's own wall, under the routes
		if _, err := e.jobs.Get(ctx, B, id); !errors.Is(err, jobs.ErrNotFound) {
			t.Errorf("%s: another user's Get: %v", when, err)
		}
		if _, err := e.jobs.Cancel(ctx, B, id); !errors.Is(err, jobs.ErrNotFound) {
			t.Errorf("%s: another user's Cancel: %v", when, err)
		}
		e.requireWrites(when+": the store's refusals wrote nothing", before)
	}
	probe("before an administrator acted")
	// the control: the owner sees it
	if got := e.json(A, "GET", "/v1/jobs/"+id, nil).obj(t, 200); dig(got, "job", "id") != id {
		t.Fatalf("the owner cannot read the job: %v", got)
	}
	if _, err := act.Pause(ctx, mnyAdminA, id, "a pause by an administrator"); !errors.Is(err, admin.ErrConflict) { // a confirmed job cannot be paused: the lifecycle refuses, as it would the owner
		t.Fatalf("the administrator's pause of a confirmed job: %v, want a refused move", err)
	}
	if _, err := act.Cancel(ctx, mnyAdminA, id, "a cancel by an administrator"); err != nil {
		t.Fatalf("the administrator's cancel: %v", err)
	}
	probe("after an administrator cancelled it")
	// the owner now reads the job cancelled, and sees in its history that someone took it (the kind of actor, not the name)
	got := e.json(A, "GET", "/v1/jobs/"+id, nil).obj(t, 200)
	if dig(got, "job", "status") != "cancelled" {
		t.Errorf("the owner's view of the job: %v", got)
	}
	if body := string(e.json(A, "GET", "/v1/jobs/"+id+"/events", nil).Body); strings.Contains(body, "a cancel by an administrator") || strings.Contains(body, mnyAdminA) {
		t.Errorf("the owner's history carries the administrator's reason or id: %s", body)
	}
}
