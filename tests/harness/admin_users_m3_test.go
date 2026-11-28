//go:build harness

package harness

import (
	"encoding/base64"
	"errors"

	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/entitlements"
)

// Module 3 entitlements of the admin store against a real PostgreSQL, as platform_app: the entitlement is written by the LEDGER (a trigger derives it from the m3_enable and m3_disable rows), and the store writes
// the ledger row and its audit row in one transaction. The end date is judged by the database's clock. "Converged" is the entitlement package's definition and the SQL of the list holds to it.

func TestAdminM3_EnableAndDisableWriteTheLedgerRowTheEntitlementAndOneAuditRowEach(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	U := e.user("m3user@x.example.test")
	until := time.Now().Add(10 * 24 * time.Hour)

	mark := e.auditMark()
	d, err := e.st.EnableM3(ctx, mnyAdminA, U, &until, "  contract signed 2026-11  ")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Enabled || d.Until == nil || d.Until.Sub(until).Abs() > time.Millisecond || d.Wanted != "active" || d.Observed != "unknown" || d.Converged {
		t.Fatalf("after the enabling: %+v, want enabled until %v, wanted active, observed unknown (module 3 has not been seen), not converged", d, until)
	}
	if got := e.str("SELECT enabled::text || '|' || changed_by::text FROM platform.m3_entitlements WHERE user_id = $1", U); got != "true|"+mnyAdminA {
		t.Fatalf("the entitlement row is %q", got)
	}
	if n := e.int("SELECT count(*) FROM platform.ledger WHERE user_id = $1 AND module_id = 'm3' AND kind = 'm3_enable' AND acting_admin_id = $2 AND reason = 'contract signed 2026-11' AND until_at IS NOT NULL", U, mnyAdminA); n != 1 {
		t.Fatalf("the ledger holds %d m3_enable rows of this action, want 1", n)
	}
	row := e.onlyAudit("the enabling", mark)
	e.wantAudit(row, mnyAdminA, "m3.enable", "user", U, U, "contract signed 2026-11")
	if det := aduDetails(t, row.Details); det["until"] == nil || det["ledger_id"] == nil {
		t.Errorf("the details are %v, want the end date and the ledger row", det)
	}

	// a user is enabled again: the entitlement is re-dated, with an audit row of its own and no end date this time
	mark = e.auditMark()
	d, err = e.st.EnableM3(ctx, mnyAdminB, U, nil, "no end date after all")
	if err != nil || !d.Enabled || d.Until != nil {
		t.Fatalf("re-dating = %+v, %v", d, err)
	}
	row = e.onlyAudit("the second enabling", mark)
	e.wantAudit(row, mnyAdminB, "m3.enable", "user", U, U, "no end date after all")
	if aduDetails(t, row.Details)["until"] != nil {
		t.Errorf("no end date was asked and the details say %s", row.Details)
	}
	if got := e.str("SELECT COALESCE(enabled_until::text, 'none') FROM platform.m3_entitlements WHERE user_id = $1", U); got != "none" {
		t.Fatalf("the entitlement still ends at %s", got)
	}

	// the delivery state follows: wanted active at version 1; module 3 seen active; then the disabling wants suspended, and the old observation no longer counts
	e.exec(`UPDATE platform.m3_sync SET observed = 'active', observed_version = want_version, converged_version = want_version WHERE user_id = $1`, U)
	if d, _ := e.st.GetUser(ctx, mnyAdminA, U); !d.M3.Converged || d.M3.Wanted != "active" || d.M3.Observed != "active" {
		t.Fatalf("module 3 was seen active: %+v", d.M3)
	}
	mark = e.auditMark()
	d, err = e.st.DisableM3(ctx, mnyAdminA, U, "  contract ended  ")
	if err != nil {
		t.Fatal(err)
	}
	if d.Enabled || d.Until != nil || d.Wanted != "suspended" || d.Observed != "active" || d.Converged {
		t.Fatalf("after the disabling: %+v, want disabled, wanted suspended, still seen active, NOT converged", d)
	}
	if got := e.str("SELECT enabled::text || '|' || COALESCE(enabled_until::text, 'none') FROM platform.m3_entitlements WHERE user_id = $1", U); got != "false|none" {
		t.Fatalf("the entitlement row is %q", got)
	}
	if n := e.int("SELECT count(*) FROM platform.ledger WHERE user_id = $1 AND kind = 'm3_disable' AND acting_admin_id = $2 AND reason = 'contract ended'", U, mnyAdminA); n != 1 {
		t.Fatalf("the ledger holds %d m3_disable rows of this action", n)
	}
	row = e.onlyAudit("the disabling", mark)
	e.wantAudit(row, mnyAdminA, "m3.disable", "user", U, U, "contract ended")
	if v := e.int("SELECT want_version FROM platform.m3_sync WHERE user_id = $1", U); v != 2 {
		t.Errorf("want_version = %d after enable and disable, want 2", v)
	}

	// there is nothing to disable twice, or for a user who never had an entitlement: no ledger row, no audit row, no bookkeeping for a user module 3 may not know
	before := e.world()
	_, err = e.st.DisableM3(ctx, mnyAdminA, U, "disabling a disabled one")
	e.requireRefused("disabling a disabled entitlement", err, admin.ErrConflict, before)
	V := e.user("never@x.example.test")
	before = e.world()
	_, err = e.st.DisableM3(ctx, mnyAdminA, V, "never had one")
	e.requireRefused("disabling the entitlement of a user who never had one", err, admin.ErrConflict, before)
	if n := e.int("SELECT count(*) FROM platform.m3_sync WHERE user_id = $1", V); n != 0 {
		t.Fatalf("a bookkeeping row was made for a user who never had an entitlement")
	}
	// the control of those two: a user that IS enabled can be disabled
	if _, err := e.st.EnableM3(ctx, mnyAdminA, V, nil, "now enabled"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DisableM3(ctx, mnyAdminA, V, "now disabled"); err != nil {
		t.Fatalf("control: %v", err)
	}
}

func TestAdminM3_TheEndDateIsJudgedByTheDatabaseClockAndBoundedTo365Days(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	U := e.user("dates@x.example.test")
	before := e.world()
	now := time.Now()
	for name, c := range map[string]struct {
		until time.Time
		why   string
	}{
		"in the past":            {now.Add(-time.Hour), "not_in_the_future"},
		"a minute ago":           {now.Add(-time.Minute), "not_in_the_future"},
		"now":                    {now, "not_in_the_future"},
		"half a second from now": {now.Add(500 * time.Millisecond), "not_in_the_future"},
		"366 days from now":      {now.Add(366 * 24 * time.Hour), "too_far"},
		"ten years from now":     {now.Add(3650 * 24 * time.Hour), "too_far"},
	} {
		_, err := e.st.EnableM3(ctx, mnyAdminA, U, &c.until, "a date that is wrong")
		var ve *admin.ValidationError
		if !errors.As(err, &ve) || ve.Field != "until" || ve.Why != c.why {
			t.Errorf("an end date %s: err = %v, want a ValidationError for until (%s)", name, err, c.why)
		}
		if e.world() != before {
			t.Fatalf("an end date %s was refused but left something behind", name)
		}
	}
	// THE CONTROLS: a date a minute ahead (one second is the database's own minimum) and one 364 days ahead are accepted, and no date at all
	for name, until := range map[string]*time.Time{"a minute ahead": aduPtrTime(now.Add(time.Minute)), "364 days ahead": aduPtrTime(now.Add(364 * 24 * time.Hour)), "none": nil} {
		if _, err := e.st.EnableM3(ctx, mnyAdminA, U, until, "a date that is right"); err != nil {
			t.Fatalf("control: an end date %s: %v", name, err)
		}
	}
	// the other refusals
	before = e.world()
	_, err := e.st.EnableM3(ctx, mnyAdminA, U, nil, "no")
	e.requireRefused("a reason that is too short", err, admin.ErrReasonRequired, before)
	for name, uid := range map[string]string{"an unknown user": mnyNobody, "the system user": "00000000-0000-0000-0000-000000000000", "no uuid": "x"} {
		_, err = e.st.EnableM3(ctx, mnyAdminA, uid, nil, "who is this")
		e.requireRefused("enabling "+name, err, admin.ErrNotFound, before)
		_, err = e.st.DisableM3(ctx, mnyAdminA, uid, "who is this")
		e.requireRefused("disabling "+name, err, admin.ErrNotFound, before)
	}
	_, err = e.st.EnableM3(ctx, mnyAdminA, U, nil, strings.Repeat("é", 300)) // 300 characters, 600 bytes: within both limits
	if err != nil {
		t.Fatalf("a reason of 300 characters: %v", err)
	}
	before = e.world()
	_, err = e.st.EnableM3(ctx, mnyAdminA, U, nil, strings.Repeat("€", 400)) // 400 characters, 1200 bytes: over the entitlement store's limit
	e.requireInvalid("a reason of 1200 bytes", err, "reason", before)
}

func aduPtrTime(t time.Time) *time.Time { return &t }

func TestAdminM3_TheSyncListHoldsTheEntitlementPackagesDefinitionOfConverged(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	var (
		never     = e.user("sync-never@x.example.test")     // no bookkeeping: not in the list
		converged = e.user("sync-converged@x.example.test") // wanted active, seen active at the version
		unseen    = e.user("sync-unseen@x.example.test")    // wanted active, never observed (observed_version is NULL: the NULL trap of a NOT)
		wrong     = e.user("sync-wrong@x.example.test")     // wanted suspended, seen active
		stale     = e.user("sync-stale@x.example.test")     // seen active at version 1, wanted suspended at 2, seen suspended at 1 only
		suspended = e.user("sync-suspended@x.example.test") // wanted suspended, seen suspended at the version
		lagging   = e.user("sync-lagging@x.example.test")   // seen right at version 1, then a new wanted version nobody has delivered
	)
	_ = never
	enable := func(u string) {
		t.Helper()
		if _, err := e.st.EnableM3(ctx, mnyAdminA, u, nil, "sync fixture"); err != nil {
			t.Fatal(err)
		}
	}
	disable := func(u string) {
		t.Helper()
		if _, err := e.st.DisableM3(ctx, mnyAdminA, u, "sync fixture"); err != nil {
			t.Fatal(err)
		}
	}
	seen := func(u, state string, at string) { // module 3 was seen in `state` at the version (`want_version` or a number)
		t.Helper()
		e.exec(`UPDATE platform.m3_sync SET observed = $2, observed_version = `+at+` WHERE user_id = $1`, u, state)
	}
	converge := func(u string) {
		t.Helper()
		e.exec(`UPDATE platform.m3_sync SET converged_version = want_version WHERE user_id = $1`, u)
	}
	enable(converged)
	seen(converged, "active", "want_version")
	converge(converged)
	enable(unseen)
	enable(wrong)
	disable(wrong)
	seen(wrong, "active", "1")
	enable(stale)
	seen(stale, "active", "1")
	converge(stale) // converged at version 1
	disable(stale)  // wanted suspended at version 2
	seen(stale, "suspended", "1")
	enable(suspended)
	disable(suspended)
	seen(suspended, "suspended", "want_version")
	converge(suspended)
	enable(lagging)
	seen(lagging, "active", "want_version")
	converge(lagging)
	disable(lagging)
	enable(lagging) // version 3 wants active again; the observation of version 1 is not an observation of version 3

	all := func(only bool, limit int) []admin.M3SyncRow {
		t.Helper()
		var out []admin.M3SyncRow
		cursor := ""
		for n := 0; n < 30; n++ {
			rows, next, err := e.st.M3Sync(ctx, mnyAdminA, only, cursor, limit)
			if err != nil {
				t.Fatalf("M3Sync(only=%v, %d): %v", only, limit, err)
			}
			out = append(out, rows...)
			if next == "" {
				return out
			}
			if len(rows) != limit {
				t.Fatalf("a page of %d rows has a next cursor (limit %d)", len(rows), limit)
			}
			cursor = next
		}
		t.Fatal("the walk does not end")
		return nil
	}
	ids := func(rows []admin.M3SyncRow) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	full := all(false, 200)
	wantAll := []string{converged, unseen, wrong, stale, suspended, lagging}
	sort.Strings(wantAll)
	if !reflect.DeepEqual(ids(full), wantAll) {
		t.Fatalf("the list holds %v, want the six users that have bookkeeping, by id (%v)", ids(full), wantAll)
	}
	wantConverged := map[string]bool{converged: true, suspended: true}
	for _, r := range full {
		if r.Converged != wantConverged[r.ID] {
			t.Errorf("%s (%s): converged = %v, want %v (wanted %s, observed %s)", r.Email, r.ID, r.Converged, wantConverged[r.ID], r.Wanted, r.Observed)
		}
		// the row says the same as the detail of the user, which uses the entitlement package's own Converged()
		d, err := e.st.GetUser(ctx, mnyAdminA, r.ID)
		if err != nil || d.M3.Converged != r.Converged || d.M3.Wanted != r.Wanted || d.M3.Observed != r.Observed {
			t.Errorf("%s: the list says %+v and the detail %+v (%v)", r.Email, r, d.M3, err)
		}
		// and the entitlement package's own judgement of the stored columns
		st, err := entitlements.NewStore(e.pool).Sync(ctx, r.ID)
		if err != nil || st.Converged() != r.Converged {
			t.Errorf("%s: entitlements.SyncState.Converged() = %v (%v), the list says %v", r.Email, st.Converged(), err, r.Converged)
		}
	}
	wantDiverged := []string{unseen, wrong, stale, lagging}
	sort.Strings(wantDiverged)
	for _, limit := range []int{1, 2, 3, 200} {
		got := ids(all(true, limit))
		if !reflect.DeepEqual(got, wantDiverged) {
			t.Errorf("only=diverged with limit %d lists %v, want %v (an unobserved row, a wrong observation, a stale one and a lagging one: not the two converged)", limit, got, wantDiverged)
		}
		if !reflect.DeepEqual(ids(all(false, limit)), wantAll) {
			t.Errorf("limit %d walks the whole list differently", limit)
		}
	}
	for _, r := range all(true, 200) {
		if r.Converged {
			t.Errorf("a converged row (%s) is in the diverged list", r.Email)
		}
	}
	// the control of the filter: the database itself forbids the one shape a NULL could hide in (converged at a version that was never observed), so the SQL predicate and the Go definition cannot disagree on it
	_, err := e.admin.Exec(ctx, "UPDATE platform.m3_sync SET converged_version = want_version, observed_version = NULL WHERE user_id = $1", unseen)
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "23514" || pe.ConstraintName != "m3_sync_converged_only_when_observed_at_version" {
		t.Errorf("control: a row converged with no observed version = %v, want the database's CHECK m3_sync_converged_only_when_observed_at_version", err)
	}

	// a cursor that is forged is a validation error
	before := e.world()
	for _, cur := range []string{"!!!", base64.RawURLEncoding.EncodeToString([]byte("not-a-uuid")), base64.RawURLEncoding.EncodeToString([]byte("a|b"))} {
		_, _, err := e.st.M3Sync(ctx, mnyAdminA, false, cur, 10)
		e.requireInvalid("the cursor "+cur, err, "cursor", before)
	}
	_, _, err = e.st.M3Sync(ctx, mnyAdminA, false, "", 201)
	e.requireInvalid("a limit of 201", err, "limit", before)
	// the system user's rows can never be there; every row names a listed user
	if n := e.int("SELECT count(*) FROM platform.m3_sync s WHERE NOT EXISTS (SELECT 1 FROM platform.listable_users u WHERE u.id = s.user_id)"); n != 0 {
		t.Fatalf("%d bookkeeping rows belong to a user that is not listed", n)
	}

}

// TestAdminM3_TheInTwinsRunInsideTheCallersTransactionAndNeverCommitOrEndIt: EnableIn and DisableIn write the ledger row (and, by the database's trigger, the entitlement) in a transaction the CALLER owns. Nothing is
// visible to another connection until the caller commits, a rollback takes everything back, a replay and a mismatch inside the transaction are judged as Enable and Disable judge them, and a refusal by the
// database (a disabled administrator) leaves the caller's transaction usable (the insert runs in a savepoint).
func TestAdminM3_TheInTwinsRunInsideTheCallersTransactionAndNeverCommitOrEndIt(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	U := e.user("intwin@x.example.test")
	ents := entitlements.NewStore(e.pool)
	ledgerRows := func() int64 {
		return e.int("SELECT count(*) FROM platform.ledger WHERE user_id = $1 AND module_id = 'm3'", U)
	}
	req := entitlements.EnableReq{UserID: U, AdminID: mnyAdminA, Reason: "in twin", Key: "intwin-1"}

	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	first, err := ents.EnableIn(ctx, tx, req)
	if err != nil || first.Replayed || first.LedgerID == 0 {
		t.Fatalf("EnableIn = %+v, %v", first, err)
	}
	again, err := ents.EnableIn(ctx, tx, req)
	if err != nil || !again.Replayed || again.LedgerID != first.LedgerID {
		t.Fatalf("the replay inside the transaction = %+v, %v", again, err)
	}
	other := req
	other.Reason = "another reason"
	if _, err := ents.EnableIn(ctx, tx, other); !errors.Is(err, entitlements.ErrIdempotencyMismatch) {
		t.Fatalf("the same key for another request = %v", err)
	}
	var enabled bool
	if err := tx.QueryRow(ctx, "SELECT enabled FROM platform.m3_entitlements WHERE user_id = $1", U).Scan(&enabled); err != nil || !enabled {
		t.Fatalf("the caller's own transaction does not see the entitlement the ledger row made: %v, %v", enabled, err)
	}
	if n := ledgerRows(); n != 0 {
		t.Fatalf("another connection sees %d ledger rows before the caller committed", n)
	}
	// a refusal of the DATABASE (the administrator was disabled) is mapped, and the caller's transaction is still usable afterwards
	gone := e.newAdmin("Gone Admin")
	e.disableAdmin(gone)
	if _, err := ents.EnableIn(ctx, tx, entitlements.EnableReq{UserID: U, AdminID: gone, Key: "intwin-2"}); !errors.Is(err, entitlements.ErrAdminDisabled) {
		t.Fatalf("a disabled administrator = %v, want ErrAdminDisabled", err)
	}
	var one int
	if err := tx.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("the caller's transaction is not usable after the database refused a request: %v", err)
	}
	if _, err := ents.DisableIn(ctx, tx, entitlements.DisableReq{UserID: U, AdminID: mnyAdminA, Reason: "in twin", Key: "intwin-3"}); err != nil {
		t.Fatalf("DisableIn after a refused request in the same transaction: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if n := ledgerRows(); n != 0 {
		t.Fatalf("%d ledger rows survived the caller's rollback", n)
	}
	if n := e.int("SELECT count(*) FROM platform.m3_entitlements WHERE user_id = $1", U); n != 0 {
		t.Fatalf("the entitlement survived the caller's rollback")
	}

	// the control: the same calls, committed by the caller, are there
	tx2, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx2.Rollback(ctx) })
	if _, err := ents.EnableIn(ctx, tx2, req); err != nil {
		t.Fatal(err)
	}
	if _, err := ents.DisableIn(ctx, tx2, entitlements.DisableReq{UserID: U, AdminID: mnyAdminA, Reason: "in twin", Key: "intwin-3"}); err != nil {
		t.Fatal(err)
	}
	if n := ledgerRows(); n != 0 {
		t.Fatalf("the twins committed the caller's transaction: %d rows visible before the caller's commit", n)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if n := ledgerRows(); n != 2 {
		t.Fatalf("%d ledger rows after the caller's commit, want 2", n)
	}
	if got := e.str("SELECT enabled::text FROM platform.m3_entitlements WHERE user_id = $1", U); got != "false" {
		t.Fatalf("the entitlement after enable and disable is %q", got)
	}
}
