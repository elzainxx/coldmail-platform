//go:build harness

package harness

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modops"
)

// Chunk C8, the audit rows around a call to a module, on a REAL database (internal/admin/modules.go; the order is proved over a fake writer by internal/admin/modules_test.go and these tests prove the
// real writer: one committed transaction per row, the database's refusals, the database's own rule about a disabled administrator). The module is a function the test passes in.
//
// Runs in db-tests (no module container): the runner is its first real run.

// TestAdmin_ModuleCall_TheRequestRowIsCommittedBeforeTheCallAndTheOutcomeRowFollows: at the moment the module is called, ANOTHER session (the superuser's) already sees exactly one committed row, the
// request; after the call there are two, the second says done, and both name the administrator, the account, its owner and the reason. The control is the next test, where the request row cannot be
// written and the call is never made.
func TestAdmin_ModuleCall_TheRequestRowIsCommittedBeforeTheCallAndTheOutcomeRowFollows(t *testing.T) {
	e := newAmodEnv(t)
	mark := e.mark()
	var seenMid []amodRow
	calls := 0
	run, err := e.st.RunModuleCall(testCtx(t), mnyAdminA, amodAccountCall("  complaints, ticket 4411  "), func(ctx context.Context) (admin.ModuleDone, error) {
		calls++
		seenMid = e.rowsAfter(mark)
		return admin.ModuleDone{Details: map[string]any{"to": map[string]any{"quarantined": true}, "already": false}}, nil
	})
	if err != nil || calls != 1 || !run.Called || !run.OutcomeRecorded {
		t.Fatalf("run %+v, err %v, calls %d", run, err, calls)
	}
	if len(seenMid) != 1 || seenMid[0].Outcome != "requested" {
		t.Fatalf("at the moment of the call another session saw %+v, want exactly the committed request row", seenMid)
	}
	rows := e.rowsAfter(mark)
	if got := amodOutcomes(rows); len(got) != 2 || got[0] != "requested" || got[1] != "done" {
		t.Fatalf("the rows are %v, want requested then done", got)
	}
	for _, r := range rows {
		if r.AdminID != mnyAdminA || r.EntryType != "action" || r.Action != "module.account.quarantine" || r.TargetType != "module" || r.TargetID != "m2/"+amodAccount ||
			r.User != mnyUserA || r.Reason != "complaints, ticket 4411" {
			t.Errorf("a row is %+v", r)
		}
	}
	for _, want := range []string{`"module": "m2"`, `"verb": "quarantine"`, `"id": "` + amodAccount + `"`} {
		if !strings.Contains(rows[0].Details, want) || !strings.Contains(rows[1].Details, want) {
			t.Errorf("a row's details lack %s: %s | %s", want, rows[0].Details, rows[1].Details)
		}
	}
	if !strings.Contains(rows[1].Details, `"to"`) || !strings.Contains(rows[1].Details, `"already": false`) || strings.Contains(rows[0].Details, `"to"`) {
		t.Errorf("the outcome row holds what the call came to and the request row does not: %s | %s", rows[0].Details, rows[1].Details)
	}
}

// TestAdmin_ModuleCall_IfTheRequestRowCannotBeWrittenTheModuleIsNeverCalled: the database refuses the audit insert (a trigger), the call is not made, nothing is written, and the error is the closed
// audit_unavailable, not the database's words. The paired control removes the fault and the same call goes through with its two rows.
func TestAdmin_ModuleCall_IfTheRequestRowCannotBeWrittenTheModuleIsNeverCalled(t *testing.T) {
	e := newAmodEnv(t)
	restore := e.refuseAudit()
	mark, calls := e.mark(), 0
	run, err := e.st.RunModuleCall(testCtx(t), mnyAdminA, amodAccountCall("quarantine for complaints"), func(context.Context) (admin.ModuleDone, error) {
		calls++
		return admin.ModuleDone{}, nil
	})
	if !errors.Is(err, admin.ErrAuditUnavailable) || calls != 0 || run.Called {
		t.Fatalf("err %v, calls %d, run %+v: the module must not be called when the request row cannot be written", err, calls, run)
	}
	if strings.Contains(err.Error(), "test: the audit row is refused") {
		t.Errorf("the database's text is in the error: %v", err)
	}
	if n := len(e.rowsAfter(mark)); n != 0 {
		t.Fatalf("%d audit rows were written although the insert was refused", n)
	}

	// the control: the fault removed, the same call is made and both rows are written
	restore()
	if _, err := e.st.RunModuleCall(testCtx(t), mnyAdminA, amodAccountCall("quarantine for complaints"), func(context.Context) (admin.ModuleDone, error) {
		calls++
		return admin.ModuleDone{}, nil
	}); err != nil || calls != 1 {
		t.Fatalf("control: err %v, calls %d", err, calls)
	}
	if got := amodOutcomes(e.rowsAfter(mark)); len(got) != 2 {
		t.Fatalf("control: rows %v", got)
	}
}

// TestAdmin_ModuleCall_IfOnlyTheOutcomeRowIsRefusedTheCallHappenedAndItsAnswerIsGiven: the second row cannot be written; the call's result is returned, the run says the outcome is missing and the request
// row stands.
func TestAdmin_ModuleCall_IfOnlyTheOutcomeRowIsRefusedTheCallHappenedAndItsAnswerIsGiven(t *testing.T) {
	e := newAmodEnv(t)
	e.refuseAudit("done", "failed")
	mark, calls := e.mark(), 0
	run, err := e.st.RunModuleCall(testCtx(t), mnyAdminA, amodAccountCall("quarantine for complaints"), func(context.Context) (admin.ModuleDone, error) {
		calls++
		return admin.ModuleDone{}, nil
	})
	if err != nil || calls != 1 || !run.Called || run.OutcomeRecorded {
		t.Fatalf("err %v, calls %d, run %+v, want the call made, its success returned and the outcome unrecorded", err, calls, run)
	}
	if got := amodOutcomes(e.rowsAfter(mark)); len(got) != 1 || got[0] != "requested" {
		t.Fatalf("rows %v, want only the request row", got)
	}
}

// TestAdmin_ModuleCall_ADisabledAdministratorCallsNothingAndAnAdministratorDisabledMidCallIsStillAnswered: before the first row the store refuses (not an active administrator) and nothing is called;
// when the administrator is disabled DURING the call, the call's answer is given and the outcome row is refused (the database's rule: a disabled admin can no longer act), the request row stands.
// The control is the other administrator, who is not disabled and gets both rows.
func TestAdmin_ModuleCall_ADisabledAdministratorCallsNothingAndAnAdministratorDisabledMidCallIsStillAnswered(t *testing.T) {
	e := newAmodEnv(t)
	mark, calls := e.mark(), 0
	count := func(context.Context) (admin.ModuleDone, error) { calls++; return admin.ModuleDone{}, nil }

	// before: disabled
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminB)
	if run, err := e.st.RunModuleCall(testCtx(t), mnyAdminB, amodAccountCall("quarantine for complaints"), count); !errors.Is(err, admin.ErrNotAdmin) || calls != 0 || run.Called {
		t.Fatalf("a disabled administrator: err %v, calls %d, run %+v, want ErrNotAdmin and no call", err, calls, run)
	}
	if n := len(e.rowsAfter(mark)); n != 0 {
		t.Fatalf("a disabled administrator wrote %d rows", n)
	}

	// during: the other administrator is active when the call starts and disabled while it runs
	run, err := e.st.RunModuleCall(testCtx(t), mnyAdminA, amodAccountCall("quarantine for complaints"), func(context.Context) (admin.ModuleDone, error) {
		calls++
		e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminA)
		return admin.ModuleDone{}, nil
	})
	if err != nil || calls != 1 || !run.Called || run.OutcomeRecorded {
		t.Fatalf("an administrator disabled mid-call: err %v, calls %d, run %+v, want the answer given and the outcome unrecorded", err, calls, run)
	}
	if got := amodOutcomes(e.rowsAfter(mark)); len(got) != 1 || got[0] != "requested" {
		t.Fatalf("rows %v, want only the request row", got)
	}

	// the control: an administrator who stays active gets both rows
	e.exec("INSERT INTO auth.users (id, email) VALUES ('ad000000-0000-4000-8000-0000000000cc', 'money-admin-c@example.test')")
	e.exec("INSERT INTO public.users (id, auth_user_id, email) VALUES ('ad000000-0000-4000-8000-0000000000cc', 'ad000000-0000-4000-8000-0000000000cc', 'money-admin-c@example.test')")
	e.exec("INSERT INTO platform.admins (id, display_name) VALUES ('ad000000-0000-4000-8000-0000000000cc', 'Money Admin C')")
	e.exec(adminSessionSQL("ad000000-0000-4000-8000-0000000000cc"))
	mark2 := e.mark()
	if run, err := e.st.RunModuleCall(testCtx(t), "ad000000-0000-4000-8000-0000000000cc", amodAccountCall("quarantine for complaints"), count); err != nil || !run.OutcomeRecorded {
		t.Fatalf("control: err %v, run %+v", err, run)
	}
	if got := amodOutcomes(e.rowsAfter(mark2)); len(got) != 2 {
		t.Fatalf("control: rows %v", got)
	}
}

// TestAdmin_ModuleCall_AFailedCallLeavesTwoRowsAndNoWordOfTheModule: the call fails with an error whose message is the module's text; the rows are requested and failed, the second carries the closed reason,
// and the module's text is in neither (and not in the error the caller gets back from the store's own words either: the call's own error is returned as it is, for the caller's mapper).
func TestAdmin_ModuleCall_AFailedCallLeavesTwoRowsAndNoWordOfTheModule(t *testing.T) {
	e := newAmodEnv(t)
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"the real error type of internal/modops": {&modops.Error{Module: "m2", Reason: modops.ReasonUnavailable}, "unavailable"},
		"a module's text with a closed reason":   {amodModuleError{"timeout"}, "timeout"},
		"a reason that is a sentence":            {amodModuleError{"the module said " + amodCanary}, "failed"},
		"an error with no reason":                {errors.New("pq: " + amodCanary), "failed"},
	} {
		mark := e.mark()
		run, err := e.st.RunModuleCall(testCtx(t), mnyAdminA, amodAccountCall("quarantine for complaints"), func(context.Context) (admin.ModuleDone, error) {
			return admin.ModuleDone{Details: map[string]any{"verified": false}}, c.err
		})
		if err != c.err || !run.Called || !run.OutcomeRecorded {
			t.Errorf("%s: err %v, run %+v, want the call's own error and the outcome recorded", name, err, run)
		}
		rows := e.rowsAfter(mark)
		if got := amodOutcomes(rows); len(got) != 2 || got[0] != "requested" || got[1] != "failed" {
			t.Errorf("%s: rows %v, want requested then failed", name, got)
			continue
		}
		if rows[1].ModuleReason != c.want || rows[0].ModuleReason != "" {
			t.Errorf("%s: module_reason %q on the failed row and %q on the request row, want %q and none", name, rows[1].ModuleReason, rows[0].ModuleReason, c.want)
		}
		for _, r := range rows {
			if strings.Contains(r.Details, "CANARY") || strings.Contains(r.Details, "sk-live") || strings.Contains(r.Reason, "CANARY") {
				t.Errorf("%s: a row holds the module's text: %+v", name, r)
			}
		}
		if !strings.Contains(rows[1].Details, `"verified": false`) {
			t.Errorf("%s: the details the call gave with its failure are lost: %s", name, rows[1].Details)
		}
	}
}

// TestAdmin_ModuleCall_TheOutcomeRowIsWrittenEvenWhenTheCallersContextEndedDuringTheCall: an administrator who hangs up mid-call must not leave the call unrecorded. The control is a caller that is already gone
// before the first row: nothing is written and nothing is called.
func TestAdmin_ModuleCall_TheOutcomeRowIsWrittenEvenWhenTheCallersContextEndedDuringTheCall(t *testing.T) {
	e := newAmodEnv(t)
	mark := e.mark()
	ctx, cancel := context.WithCancel(testCtx(t))
	run, err := e.st.RunModuleCall(ctx, mnyAdminA, amodAccountCall("quarantine for complaints"), func(context.Context) (admin.ModuleDone, error) {
		cancel()
		return admin.ModuleDone{}, nil
	})
	if err != nil || !run.OutcomeRecorded {
		t.Fatalf("err %v, run %+v", err, run)
	}
	if got := amodOutcomes(e.rowsAfter(mark)); len(got) != 2 || got[1] != "done" {
		t.Fatalf("rows %v, want requested then done although the caller's context ended", got)
	}

	gone, cancel2 := context.WithCancel(testCtx(t))
	cancel2()
	mark2, calls := e.mark(), 0
	if _, err := e.st.RunModuleCall(gone, mnyAdminA, amodAccountCall("quarantine for complaints"), func(context.Context) (admin.ModuleDone, error) { calls++; return admin.ModuleDone{}, nil }); err == nil || calls != 0 {
		t.Fatalf("a caller that had gone: err %v, calls %d, want a refusal and no call", err, calls)
	}
	if n := len(e.rowsAfter(mark2)); n != 0 {
		t.Fatalf("a caller that had gone wrote %d rows", n)
	}
}

// TestAdmin_ModuleCall_EveryActionOfTheListIsWrittenAsItIsNamed writes one call per action of the closed list and reads the rows back: the names, and the shape of the target.
func TestAdmin_ModuleCall_EveryActionOfTheListIsWrittenAsItIsNamed(t *testing.T) {
	e := newAmodEnv(t)
	actions := []string{admin.ActionModulePoolUpdate, admin.ActionModuleConfigUpdate}
	for _, v := range admin.ModuleAccountVerbs {
		actions = append(actions, admin.ModuleAccountAction(v))
	}
	if len(actions) != 8 {
		t.Fatalf("%d actions, want 8", len(actions))
	}
	for _, action := range actions {
		mark := e.mark()
		c := admin.ModuleCall{Module: "m3", Action: action, Subject: "daily_limit_default", Reason: "exercise every action", Details: map[string]any{"module": "m3"}}
		if _, err := e.st.RunModuleCall(testCtx(t), mnyAdminA, c, func(context.Context) (admin.ModuleDone, error) { return admin.ModuleDone{}, nil }); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		rows := e.rowsAfter(mark)
		if len(rows) != 2 || rows[0].Action != action || rows[0].TargetType != "module" || rows[0].TargetID != "m3/daily_limit_default" || rows[0].User != "" {
			t.Errorf("%s: rows %+v", action, rows)
		}
	}
	// an action that is not on the list is refused before anything is written
	mark := e.mark()
	bad := admin.ModuleCall{Module: "m3", Action: "module.account.delete", Subject: "x", Reason: "not on the list", Details: map[string]any{}}
	if _, err := e.st.RunModuleCall(testCtx(t), mnyAdminA, bad, func(context.Context) (admin.ModuleDone, error) { return admin.ModuleDone{}, nil }); !errors.Is(err, admin.ErrInvalid) {
		t.Errorf("an action not on the list: %v, want a validation error", err)
	}
	if n := len(e.rowsAfter(mark)); n != 0 {
		t.Errorf("an action not on the list wrote %d rows", n)
	}
}
