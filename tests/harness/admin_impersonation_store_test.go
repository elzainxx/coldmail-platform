//go:build harness

package harness

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// The admin store's read-only impersonation (internal/admin impersonation.go) against a real Postgres: a window is opened, shown, counted and ended with an audit row each way written in the same transaction as
// the change, the end is the database's clock, and EVERY window that ends ends with exactly one `impersonation.end` row whoever closes it. The administrators are mnyAdminA and mnyAdminB (users too), the customers
// mnyUserA, B and C. The tests are named TestAdmin_ so that db-tests runs them.

func TestAdmin_StartCurrentAndEndWriteTheirAuditRowsExactlyOnce(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A, B := mnyAdminA, mnyAdminB

	if cur, err := adm.CurrentImpersonation(ctx, A); err != nil || cur != nil {
		t.Fatalf("Current before any window = %v, %v; want none", cur, err)
	}
	im := impStart(t, adm, A, mnyUserA, 30*time.Minute)
	if im.ID == "" || im.UserID != mnyUserA || im.AdminID != A || im.UserEmail != "money-a@example.test" {
		t.Fatalf("Start returned %+v", im)
	}
	// the window is the DATABASE's: the stored end is the stored start plus the dial, to the second, and the answer carries the stored value
	if secs := e.int("SELECT EXTRACT(EPOCH FROM expires_at - started_at)::bigint FROM platform.impersonations WHERE id = $1", im.ID); secs != 1800 {
		t.Fatalf("the window is %d seconds, want 1800 (30 minutes)", secs)
	}
	if n := e.int("SELECT count(*) FROM platform.impersonations WHERE id = $1 AND expires_at = $2 AND started_at = $3 AND ended_at IS NULL AND requests = 0", im.ID, im.ExpiresAt, im.StartedAt); n != 1 {
		t.Fatalf("the stored row does not match what Start returned (%d row(s))", n)
	}
	// the start row: the admin, the user, the reason, the id and the end of the window, and nothing else in its details
	want := fmt.Sprintf("%s|action|impersonation.start|impersonation|%s|%s|support ticket 4711: the account does not show a job", A, im.ID, mnyUserA)
	if rows := e.rows("SELECT admin_id::text, entry_type, action, target_type, target_id, target_user_id::text, reason FROM platform.admin_audit WHERE action = 'impersonation.start'"); len(rows) != 1 || rows[0] != want {
		t.Fatalf("the start row is %v, want [%s]", rows, want)
	}
	if got := e.str("SELECT (SELECT string_agg(k, ',' ORDER BY k) FROM jsonb_object_keys(details) k) FROM platform.admin_audit WHERE action = 'impersonation.start'"); got != "expires_at,impersonation_id" {
		t.Fatalf("the start row's details hold %q, want exactly expires_at and impersonation_id", got)
	}
	if n := e.int(`SELECT count(*) FROM platform.admin_audit a JOIN platform.impersonations i ON i.id::text = a.target_id
		WHERE a.action = 'impersonation.start' AND a.details->>'impersonation_id' = i.id::text AND (a.details->>'expires_at')::timestamptz = i.expires_at`); n != 1 {
		t.Fatalf("the start row's details do not name the impersonation and its end")
	}
	cur, err := adm.CurrentImpersonation(ctx, A)
	if err != nil || cur == nil || cur.ID != im.ID || cur.UserID != mnyUserA || cur.UserEmail != "money-a@example.test" || !cur.ExpiresAt.Equal(im.ExpiresAt) {
		t.Fatalf("Current = %+v, %v; want the open window %s", cur, err, im.ID)
	}
	if cur, err := adm.CurrentImpersonation(ctx, B); err != nil || cur != nil {
		t.Fatalf("Current of the other administrator = %v, %v; want none (a window is its administrator's own)", cur, err)
	}

	// one at a time: a second start is refused and writes nothing at all (the row and the audit row stand or fall together)
	_, err = adm.StartImpersonation(ctx, A, mnyUserB, "a second look", time.Minute)
	if !errors.Is(err, admin.ErrImpersonationActive) {
		t.Fatalf("a second start by the same administrator = %v, want ErrImpersonationActive", err)
	}
	if n := e.int("SELECT count(*) FROM platform.impersonations"); n != 1 {
		t.Fatalf("a refused second start left %d row(s), want 1", n)
	}
	// the control: the other administrator has a window of their own at the same time, on the same user
	imB := impStart(t, adm, B, mnyUserA, time.Hour)

	// what may be viewed
	var ve *admin.ValidationError
	if err := adm.EndImpersonation(ctx, B, imB.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := adm.StartImpersonation(ctx, B, A, "an administrator as the target", time.Minute); !errors.As(err, &ve) || ve.Field != "user_id" || ve.Why != "is_an_administrator" {
		t.Fatalf("an administrator as the target = %v, want a validation error on user_id (is_an_administrator)", err)
	}
	if _, err := adm.StartImpersonation(ctx, B, mnyNobody, "nobody", time.Minute); !errors.Is(err, admin.ErrNotFound) {
		t.Fatalf("a user that does not exist = %v, want ErrNotFound", err)
	}
	if _, err := adm.StartImpersonation(ctx, B, "not-a-uuid", "nobody", time.Minute); !errors.As(err, &ve) || ve.Field != "user_id" {
		t.Fatalf("a user id that is not a uuid = %v, want a validation error on user_id", err)
	}
	e.exec("UPDATE public.users SET is_active = false WHERE id = $1", mnyUserC)
	if _, err := adm.StartImpersonation(ctx, B, mnyUserC, "an inactive user", time.Minute); !errors.Is(err, admin.ErrNotFound) {
		t.Fatalf("an inactive user = %v, want ErrNotFound (the same answer as one that does not exist)", err)
	}
	e.exec("UPDATE public.users SET is_active = true WHERE id = $1", mnyUserC)
	if _, err := adm.StartImpersonation(ctx, B, mnyUserC, "ab", time.Minute); !errors.Is(err, admin.ErrReasonRequired) {
		t.Fatalf("a reason of two characters = %v, want ErrReasonRequired", err)
	}
	if _, err := adm.StartImpersonation(ctx, mnyUserA, mnyUserB, "a customer is no administrator", time.Minute); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a customer opening a window = %v, want ErrNotAdmin", err)
	}
	if n := e.int("SELECT count(*) FROM platform.impersonations WHERE admin_id = $1", B); n != 1 {
		t.Fatalf("the refused starts of the second administrator left %d row(s) besides the one they ended, want 1 in all", n)
	}

	// three requests under the window are counted, by the statement that admits them
	for i := 1; i <= 3; i++ {
		target, ok, err := adm.ResolveImpersonation(ctx, A, im.ID)
		if err != nil || !ok || target != mnyUserA {
			t.Fatalf("Resolve #%d = %q, %v, %v; want the target %s", i, target, ok, err, mnyUserA)
		}
	}
	if st := impState(e, im.ID); st != "|false|3" {
		t.Fatalf("the open row is %q, want open with 3 requests", st)
	}

	// the end: only the owner's, with the count in its row, once
	if err := adm.EndImpersonation(ctx, B, im.ID); !errors.Is(err, admin.ErrNotFound) {
		t.Fatalf("another administrator ending it = %v, want ErrNotFound (the same answer as an id that does not exist)", err)
	}
	if st := impState(e, im.ID); st != "|false|3" {
		t.Fatalf("another administrator's end changed the row: %q", st)
	}
	if err := adm.EndImpersonation(ctx, A, "ffffffff-ffff-4fff-8fff-ffffffffffff"); !errors.Is(err, admin.ErrNotFound) {
		t.Fatalf("ending an id nobody has = %v, want ErrNotFound", err)
	}
	if err := adm.EndImpersonation(ctx, A, im.ID); err != nil {
		t.Fatalf("End: %v", err)
	}
	if st := impState(e, im.ID); st != "admin|true|3" {
		t.Fatalf("the ended row is %q, want ended by the admin with 3 requests", st)
	}
	if n := impEndRows(e, im.ID); n != 1 {
		t.Fatalf("%d end row(s) after the end, want 1", n)
	}
	endWant := fmt.Sprintf("%s|%s|impersonation ended by the administrator|3|admin", A, mnyUserA)
	if rows := e.rows("SELECT admin_id::text, target_user_id::text, reason, details->>'requests', details->>'ended_by' FROM platform.admin_audit WHERE action = 'impersonation.end' AND target_id = $1", im.ID); len(rows) != 1 || rows[0] != endWant {
		t.Fatalf("the end row is %v, want [%s]", rows, endWant)
	}
	if got := e.str("SELECT (SELECT string_agg(k, ',' ORDER BY k) FROM jsonb_object_keys(details) k) FROM platform.admin_audit WHERE action = 'impersonation.end' AND target_id = $1", im.ID); got != "ended_by,impersonation_id,requests" {
		t.Fatalf("the end row's details hold %q, want exactly ended_by, impersonation_id and requests", got)
	}
	// idempotent: a second end writes nothing, and the window no longer resolves, whatever the header says
	if err := adm.EndImpersonation(ctx, A, im.ID); err != nil {
		t.Fatalf("a second End = %v, want nil", err)
	}
	if n := impEndRows(e, im.ID); n != 1 {
		t.Fatalf("%d end rows after a second end, want still 1", n)
	}
	if _, ok, err := adm.ResolveImpersonation(ctx, A, im.ID); ok || err != nil {
		t.Fatalf("an ended window resolved: %v, %v", ok, err)
	}
	if st := impState(e, im.ID); st != "admin|true|3" {
		t.Fatalf("a refused request changed the closed row: %q", st)
	}
	if cur, err := adm.CurrentImpersonation(ctx, A); err != nil || cur != nil {
		t.Fatalf("Current after the end = %v, %v; want none", cur, err)
	}
	// and the slot is free: a new window opens
	im2 := impStart(t, adm, A, mnyUserB, time.Minute)
	if im2.ID == im.ID {
		t.Fatal("a new window reused an id")
	}
	if err := adm.EndImpersonation(ctx, A, im2.ID); err != nil {
		t.Fatal(err)
	}
	// a disabled administrator is refused everywhere in the store, and nothing is written for them
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", B)
	if _, err := adm.StartImpersonation(ctx, B, mnyUserA, "a disabled administrator", time.Minute); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a disabled administrator starting = %v, want ErrNotAdmin", err)
	}
	if _, err := adm.CurrentImpersonation(ctx, B); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a disabled administrator asking for the current window = %v, want ErrNotAdmin", err)
	}
	impInvariant(t, e, "after the start/current/end test")
}

// TestAdmin_AWindowEndsByTheDatabasesClockAndIsClosedWithOneEndRow: a window of two seconds really ends, by the database's now() (the store reads no clock: the end is written in SQL and judged in SQL); the request that
// finds it ended closes it, with its end row, and no later call writes another. The control is the same window a moment earlier, which resolves.
func TestAdmin_AWindowEndsByTheDatabasesClockAndIsClosedWithOneEndRow(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A := mnyAdminA
	im := impStart(t, adm, A, mnyUserA, 2*time.Second)
	if _, ok, err := adm.ResolveImpersonation(ctx, A, im.ID); err != nil || !ok {
		t.Fatalf("a window of two seconds did not resolve at once: %v, %v", ok, err)
	}
	time.Sleep(2500 * time.Millisecond)
	// a request after the end is refused, and the refusal closes the row (at its end instant, as expired) with its one end row
	if _, ok, err := adm.ResolveImpersonation(ctx, A, im.ID); err != nil || ok {
		t.Fatalf("a window past its end resolved: %v, %v", ok, err)
	}
	if st := impState(e, im.ID); st != "expired|true|1" {
		t.Fatalf("the row is %q after the first request past its end, want expired, closed, 1 request (the one inside the window)", st)
	}
	if n := e.int("SELECT count(*) FROM platform.impersonations WHERE id = $1 AND ended_at = expires_at", im.ID); n != 1 {
		t.Fatalf("an expired row does not end at its end instant")
	}
	if n := impEndRows(e, im.ID); n != 1 {
		t.Fatalf("%d end row(s) after the expiry, want 1", n)
	}
	for i := 0; i < 3; i++ { // none of these writes a second end row
		_, _, _ = adm.ResolveImpersonation(ctx, A, im.ID)
		_, _, _ = adm.CloseExpired(ctx)
		if err := adm.EndImpersonation(ctx, A, im.ID); err != nil {
			t.Fatalf("End of an expired window = %v, want nil (idempotent)", err)
		}
	}
	if n := impEndRows(e, im.ID); n != 1 {
		t.Fatalf("%d end rows after repeated calls, want 1", n)
	}
	if st := impState(e, im.ID); st != "expired|true|1" {
		t.Fatalf("the closed row changed: %q", st)
	}
	if cur, err := adm.CurrentImpersonation(ctx, A); err != nil || cur != nil {
		t.Fatalf("an expired window is current: %v, %v", cur, err)
	}
	// the end row says what happened: expired, and how many requests the window served
	if rows := e.rows("SELECT details->>'ended_by', details->>'requests', reason FROM platform.admin_audit WHERE action = 'impersonation.end' AND target_id = $1", im.ID); len(rows) != 1 || rows[0] != "expired|1|impersonation expired" {
		t.Fatalf("the end row is %v, want [expired|1|impersonation expired]", rows)
	}
	impInvariant(t, e, "after the clock test")
}

// TestAdmin_EveryExpiredWindowEndsWithExactlyOneEndRowWhoeverClosesIt: for each way a window can come to be closed (the admin's end, a new start, a look at the current window, a request with the stale header, the
// periodic sweep, and all of them at once) a window whose end has passed ends as expired, at its end instant, with exactly one end row; and the table-wide rule of impInvariant holds after every one.
func TestAdmin_EveryExpiredWindowEndsWithExactlyOneEndRowWhoeverClosesIt(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A := mnyAdminA
	closers := []struct {
		name string
		do   func(t *testing.T, id string)
	}{
		{"the administrator ends it", func(t *testing.T, id string) {
			if err := adm.EndImpersonation(ctx, A, id); err != nil {
				t.Fatal(err)
			}
		}},
		{"the administrator opens another", func(t *testing.T, id string) {
			im, err := adm.StartImpersonation(ctx, A, mnyUserB, "looking at another account", time.Hour)
			if err != nil {
				t.Fatalf("a new start while the old window had passed: %v", err)
			}
			if err := adm.EndImpersonation(ctx, A, im.ID); err != nil { // clear the slot for the next path
				t.Fatal(err)
			}
		}},
		{"the administrator asks for the current window", func(t *testing.T, id string) {
			if cur, err := adm.CurrentImpersonation(ctx, A); err != nil || cur != nil {
				t.Fatalf("an expired window was current: %v, %v", cur, err)
			}
		}},
		{"a request carries the stale header", func(t *testing.T, id string) {
			if _, ok, err := adm.ResolveImpersonation(ctx, A, id); err != nil || ok {
				t.Fatalf("an expired window resolved: %v, %v", ok, err)
			}
		}},
		{"the periodic sweep", func(t *testing.T, id string) {
			closed, skipped, err := adm.CloseExpired(ctx)
			if err != nil || closed != 1 || skipped != 0 {
				t.Fatalf("the sweep closed %d and skipped %d (%v), want 1 and 0", closed, skipped, err)
			}
		}},
		{"all of them at once", func(t *testing.T, id string) {
			errs := impBarrier(12, func(i int) error {
				switch i % 4 {
				case 0:
					_, _, err := adm.CloseExpired(ctx)
					return err
				case 1:
					_, _, err := adm.ResolveImpersonation(ctx, A, id)
					return err
				case 2:
					return adm.EndImpersonation(ctx, A, id)
				}
				_, err := adm.CurrentImpersonation(ctx, A)
				return err
			})
			for i, err := range errs {
				if err != nil {
					t.Errorf("closer #%d failed: %v", i, err)
				}
			}
		}},
	}
	for _, c := range closers {
		im := impStart(t, adm, A, mnyUserA, time.Hour)
		if _, ok, _ := adm.ResolveImpersonation(ctx, A, im.ID); !ok { // one request inside the window, so that the end row says 1
			t.Fatalf("%s: the window did not resolve while it was open", c.name)
		}
		impPast(t, e, im.ID)
		if endRowsNow := impEndRows(e, im.ID); endRowsNow != 0 {
			t.Fatalf("%s: an end row exists before anyone closed the window", c.name)
		}
		c.do(t, im.ID)
		if st := impState(e, im.ID); st != "expired|true|1" {
			t.Errorf("%s: the row is %q, want expired, closed, 1 request", c.name, st)
		}
		if n := e.int("SELECT count(*) FROM platform.impersonations WHERE id = $1 AND ended_at = expires_at", im.ID); n != 1 {
			t.Errorf("%s: the row does not end at its end instant", c.name)
		}
		if n := impEndRows(e, im.ID); n != 1 {
			t.Errorf("%s: %d end row(s), want exactly 1", c.name, n)
		}
		impInvariant(t, e, c.name)
	}
	// the control: a window that has NOT passed is closed by none of these (a sweep and a stale-header check leave it alone)
	live := impStart(t, adm, A, mnyUserB, time.Hour)
	if closed, _, err := adm.CloseExpired(ctx); err != nil || closed != 0 {
		t.Fatalf("the sweep closed %d window(s) that had not passed (%v)", closed, err)
	}
	if st := impState(e, live.ID); st != "|false|0" {
		t.Fatalf("a window inside its end is %q after a sweep, want open", st)
	}
	impInvariant(t, e, "after the control")
}

// TestAdmin_ADisabledAdministratorsWindowIsNeverUsableAndTheSweepSkipsItWithoutBlockingOthers: the database refuses to name a disabled administrator in the audit log, so the end row of their window cannot be written; the
// sweep skips that row (counted, left open) and closes every other, the middleware's question refuses the window whatever its row says, and when the administrator is enabled again the next sweep closes it with its one end row.
func TestAdmin_ADisabledAdministratorsWindowIsNeverUsableAndTheSweepSkipsItWithoutBlockingOthers(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A, B := mnyAdminA, mnyAdminB
	imA := impStart(t, adm, A, mnyUserA, time.Hour)
	imB := impStart(t, adm, B, mnyUserB, time.Hour)
	// an OPEN window of an administrator who is disabled does not resolve, before it has expired
	if _, ok, err := adm.ResolveImpersonation(ctx, A, imA.ID); err != nil || !ok {
		t.Fatalf("control: A's window did not resolve: %v, %v", ok, err)
	}
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", A)
	if _, ok, err := adm.ResolveImpersonation(ctx, A, imA.ID); err != nil || ok {
		t.Fatalf("the window of a disabled administrator resolved: %v, %v", ok, err)
	}
	if _, ok, err := adm.ResolveImpersonation(ctx, B, imB.ID); err != nil || !ok {
		t.Fatalf("control: the other administrator's window stopped resolving: %v, %v", ok, err)
	}
	impPast(t, e, imA.ID)
	impPast(t, e, imB.ID)
	closed, skipped, err := adm.CloseExpired(ctx)
	if err != nil || closed != 1 || skipped != 1 {
		t.Fatalf("the sweep closed %d and skipped %d (%v), want 1 and 1", closed, skipped, err)
	}
	if st := impState(e, imB.ID); st != "expired|true|1" || impEndRows(e, imB.ID) != 1 {
		t.Fatalf("B's window is %q with %d end row(s), want closed with one", st, impEndRows(e, imB.ID))
	}
	if st := impState(e, imA.ID); st != "|false|1" || impEndRows(e, imA.ID) != 0 {
		t.Fatalf("the disabled administrator's window is %q with %d end row(s), want left open with none (nothing half-written)", st, impEndRows(e, imA.ID))
	}
	if _, err := adm.CurrentImpersonation(ctx, A); !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a disabled administrator asking = %v, want ErrNotAdmin", err)
	}
	// the sweep is repeatable: the skipped row is skipped again, and nothing else changes
	if closed, skipped, err := adm.CloseExpired(ctx); err != nil || closed != 0 || skipped != 1 {
		t.Fatalf("the second sweep closed %d and skipped %d (%v), want 0 and 1", closed, skipped, err)
	}
	// enabled again, the window is closed with its one end row, naming the administrator
	e.exec("UPDATE platform.admins SET disabled_at = NULL WHERE id = $1", A)
	if closed, skipped, err := adm.CloseExpired(ctx); err != nil || closed != 1 || skipped != 0 {
		t.Fatalf("the sweep after the administrator was enabled closed %d and skipped %d (%v), want 1 and 0", closed, skipped, err)
	}
	if st := impState(e, imA.ID); st != "expired|true|1" || impEndRows(e, imA.ID) != 1 {
		t.Fatalf("A's window is %q with %d end row(s), want closed with one", st, impEndRows(e, imA.ID))
	}
	if n := e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'impersonation.end' AND target_id = $1 AND admin_id = $2", imA.ID, A); n != 1 {
		t.Fatalf("the end row does not name the administrator")
	}
	impInvariant(t, e, "after the disabled administrator")
}

// TestAdmin_ResolveRefusesWhatTheMiddlewareMustRefuse: the one statement behind the header of the user API. For each way the row can stop being valid (another administrator's id, an id nobody has, a target switched
// off, a target who became an administrator, an administrator switched off, an ended window) it answers "no" and counts nothing; for the legal request it answers with the target and counts one. Each refusal has the
// legal twin right after it, which is accepted, so the refusal is for its own reason.
func TestAdmin_ResolveRefusesWhatTheMiddlewareMustRefuse(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A, B := mnyAdminA, mnyAdminB
	im := impStart(t, adm, A, mnyUserA, time.Hour)
	served := int64(0)
	good := func(what string) {
		t.Helper()
		target, ok, err := adm.ResolveImpersonation(ctx, A, im.ID)
		if err != nil || !ok || target != mnyUserA {
			t.Fatalf("%s: the legal request was refused: %q, %v, %v", what, target, ok, err)
		}
		served++
		if got := e.int("SELECT requests FROM platform.impersonations WHERE id = $1", im.ID); got != served {
			t.Fatalf("%s: the count is %d, want %d", what, got, served)
		}
	}
	refused := func(what, adminID, id string) {
		t.Helper()
		if target, ok, err := adm.ResolveImpersonation(ctx, adminID, id); err != nil || ok || target != "" {
			t.Fatalf("%s: resolved to %q, %v, %v; want a plain no", what, target, ok, err)
		}
		if got := e.int("SELECT requests FROM platform.impersonations WHERE id = $1", im.ID); got != served {
			t.Fatalf("%s: a refused request changed the count to %d, want %d", what, got, served)
		}
	}
	good("the window as opened")
	refused("another administrator's header", B, im.ID)
	refused("an id nobody has", A, "ffffffff-ffff-4fff-8fff-ffffffffffff")
	refused("a header that is not an id", A, "../../etc/passwd")
	good("after the refusals above")

	e.exec("UPDATE public.users SET is_active = false WHERE id = $1", mnyUserA)
	refused("the target switched off", A, im.ID)
	e.exec("UPDATE public.users SET is_active = true WHERE id = $1", mnyUserA)
	good("the target switched on again")

	e.exec("INSERT INTO platform.admins (id, display_name) VALUES ($1, 'Promoted')", mnyUserA)
	refused("the target became an administrator", A, im.ID)
	e.exec("DELETE FROM platform.admins WHERE id = $1", mnyUserA)
	good("the target is a customer again")

	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", A)
	refused("the administrator switched off", A, im.ID)
	e.exec("UPDATE platform.admins SET disabled_at = NULL WHERE id = $1", A)
	good("the administrator switched on again")

	if err := adm.EndImpersonation(ctx, A, im.ID); err != nil {
		t.Fatal(err)
	}
	refused("an ended window", A, im.ID)
	impInvariant(t, e, "after the refusals")
}

// TestAdmin_ImpersonationStartAndEndAreOneTransactionWithTheirAuditRow: the audit insert is forced to fail (a trigger of the test, on the audit table only) and the answer is ErrAuditUnavailable with NOTHING changed: no row
// from a start, an open row from an end, an open row from the closing of an expired window. The control: with the trigger gone the same calls succeed, each with its one row.
func TestAdmin_ImpersonationStartAndEndAreOneTransactionWithTheirAuditRow(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A := mnyAdminA
	e.exec(`CREATE FUNCTION platform.imp_test_fail() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'forced failure of the audit insert' USING ERRCODE = 'XX001'; END $f$`)
	e.exec(`CREATE TRIGGER imp_test_fail BEFORE INSERT ON platform.admin_audit FOR EACH ROW WHEN (NEW.action IN ('impersonation.start', 'impersonation.end')) EXECUTE FUNCTION platform.imp_test_fail()`)
	if _, err := adm.StartImpersonation(ctx, A, mnyUserA, "a start whose audit row fails", time.Hour); !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("a start whose audit row fails = %v, want ErrAuditUnavailable", err)
	}
	impNoRow(t, e, "after a start whose audit row failed")

	e.exec("DROP TRIGGER imp_test_fail ON platform.admin_audit")
	im := impStart(t, adm, A, mnyUserA, time.Hour)
	e.exec(`CREATE TRIGGER imp_test_fail BEFORE INSERT ON platform.admin_audit FOR EACH ROW WHEN (NEW.action IN ('impersonation.start', 'impersonation.end')) EXECUTE FUNCTION platform.imp_test_fail()`)
	if _, _, err := adm.ResolveImpersonation(ctx, A, im.ID); err != nil {
		t.Fatal(err)
	}
	if err := adm.EndImpersonation(ctx, A, im.ID); !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("an end whose audit row fails = %v, want ErrAuditUnavailable", err)
	}
	if st := impState(e, im.ID); st != "|false|1" {
		t.Fatalf("an end whose audit row failed left the row %q, want still open with its request", st)
	}
	// an expired window whose end row cannot be written stays open (nothing half-closed), and the sweep says it failed
	impPast(t, e, im.ID)
	if _, _, err := adm.CloseExpired(ctx); err == nil {
		t.Fatal("the sweep did not fail although the end row could not be written")
	}
	if st := impState(e, im.ID); st != "|false|1" {
		t.Fatalf("a sweep whose end row failed left the row %q, want still open", st)
	}
	if n := impEndRows(e, im.ID); n != 0 {
		t.Fatalf("%d end row(s) after failures, want none", n)
	}
	// the control: the trigger gone, the same sweep closes it with its one row
	e.exec("DROP TRIGGER imp_test_fail ON platform.admin_audit")
	if closed, skipped, err := adm.CloseExpired(ctx); err != nil || closed != 1 || skipped != 0 {
		t.Fatalf("the sweep without the trigger closed %d and skipped %d (%v), want 1 and 0", closed, skipped, err)
	}
	impInvariant(t, e, "after the audit failures")
}

// TestAdmin_TheStartsAndEndsOfManyCallersAtOnceLeaveOneWindowAndOneEndRow: eight starts at once by one administrator leave exactly one row and one start row (the other seven are told ErrImpersonationActive: the
// partial unique index decides, whatever the interleaving), and eight ends at once of that window answer nil for every caller and write exactly one end row. These are properties of the outcome under every
// schedule; the test does not claim to force one interleaving.
func TestAdmin_TheStartsAndEndsOfManyCallersAtOnceLeaveOneWindowAndOneEndRow(t *testing.T) {
	e, adm := impStore(t)
	ctx := testCtx(t)
	A := mnyAdminA
	type res struct {
		id  string
		err error
	}
	starts := impBarrier(8, func(i int) res {
		im, err := adm.StartImpersonation(ctx, A, mnyUserA, "a start among eight at once", time.Hour)
		return res{im.ID, err}
	})
	ok, active, other := 0, 0, 0
	var id string
	for _, r := range starts {
		switch {
		case r.err == nil:
			ok++
			id = r.id
		case errors.Is(r.err, admin.ErrImpersonationActive):
			active++
		default:
			other++
			t.Errorf("a start failed for another reason: %v", r.err)
		}
	}
	if ok != 1 || active != 7 || other != 0 {
		t.Fatalf("eight starts at once: %d won, %d were told a window is open, %d failed otherwise; want 1, 7, 0", ok, active, other)
	}
	if n := e.int("SELECT count(*) FROM platform.impersonations"); n != 1 {
		t.Fatalf("%d row(s) after eight starts, want 1", n)
	}
	if n := e.int("SELECT count(*) FROM platform.admin_audit WHERE action = 'impersonation.start'"); n != 1 {
		t.Fatalf("%d start row(s) after eight starts, want 1 (the seven refused starts wrote none)", n)
	}
	ends := impBarrier(8, func(i int) error { return adm.EndImpersonation(ctx, A, id) })
	for i, err := range ends {
		if err != nil {
			t.Errorf("end #%d = %v, want nil (idempotent)", i, err)
		}
	}
	if st := impState(e, id); st != "admin|true|0" {
		t.Fatalf("the row is %q after eight ends, want ended by the admin", st)
	}
	if n := impEndRows(e, id); n != 1 {
		t.Fatalf("%d end row(s) after eight ends at once, want exactly 1", n)
	}
	impInvariant(t, e, "after the concurrent starts and ends")
}
