//go:build harness

package harness

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/money"
)

// Unit costs of the admin store against a real PostgreSQL, as platform_app: the list, an edit that leaves its history row (by the database's trigger) and its audit row, the rule that the vendor unit stays above
// one credit (refused here before the database's CHECK, which is proved to be a wall of its own), and the rule that a change never touches a job that was already confirmed.

func (e *aduEnv) cost(unit string) int64 {
	e.t.Helper()
	return e.int("SELECT cost FROM platform.unit_costs WHERE unit = $1", unit)
}

func TestAdminUnitCosts_ListHasTheFiveUnitsAndAnEditLeavesItsHistoryAndItsAuditRow(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	units, err := e.st.UnitCosts(ctx, mnyAdminA)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, u := range units {
		names = append(names, u.Unit)
		if u.Description == "" || u.Cost < 1 || u.UpdatedAt.IsZero() || u.ChangedBy != nil || (u.Module != "m1" && u.Module != "m2") {
			t.Errorf("a seeded unit is %+v: it has a description, a cost of at least 1, a module and no editor", u)
		}
	}
	if want := []string{"m1_cache", "m1_own", "m1_vendor", "m2_accepted", "m2_bounced"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("the units are %v, want %v (by module and unit)", names, want)
	}

	mark := e.auditMark()
	u, err := e.st.UpdateUnitCost(ctx, mnyAdminB, "m1_own", 3, "  price review of November  ")
	if err != nil {
		t.Fatal(err)
	}
	if u.Unit != "m1_own" || u.Cost != 3 || u.ChangedBy == nil || *u.ChangedBy != (admin.NamedAdmin{ID: mnyAdminB, DisplayName: "Money Admin B"}) {
		t.Fatalf("the updated unit is %+v", u)
	}
	if got := e.str("SELECT cost::text || '|' || changed_by::text || '|' || change_reason FROM platform.unit_costs WHERE unit = 'm1_own'"); got != "3|"+mnyAdminB+"|price review of November" {
		t.Fatalf("the row is %q", got)
	}
	row := e.onlyAudit("the edit", mark)
	e.wantAudit(row, mnyAdminB, "unit_cost.update", "unit_cost", "m1_own", "", "price review of November")
	if d := aduDetails(t, row.Details); d["unit"] != "m1_own" || d["old"] != float64(1) || d["new"] != float64(3) || len(d) != 3 {
		t.Errorf("the audit details are %v, want the unit, the old and the new cost", d)
	}

	// the history: the seed and the change, newest first, with the admin who made the change; the seed names no one
	if _, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_own", 2, "second thoughts"); err != nil {
		t.Fatal(err)
	}
	h, err := e.st.UnitCostHistory(ctx, mnyAdminA, "m1_own")
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 3 {
		t.Fatalf("the history has %d rows %+v, want 3 (the seed and two changes)", len(h), h)
	}
	if h[0].NewCost != 2 || h[0].OldCost == nil || *h[0].OldCost != 3 || h[0].ChangedBy == nil || h[0].ChangedBy.DisplayName != "Money Admin A" || h[0].Reason != "second thoughts" || h[0].ChangedAt.IsZero() {
		t.Errorf("the newest row is %+v", h[0])
	}
	if h[1].NewCost != 3 || *h[1].OldCost != 1 || h[1].ChangedBy.ID != mnyAdminB || h[1].Reason != "price review of November" {
		t.Errorf("the middle row is %+v", h[1])
	}
	if h[2].OldCost != nil || h[2].NewCost != 1 || h[2].ChangedBy != nil || h[2].Reason != "seeded" {
		t.Errorf("the seed row is %+v", h[2])
	}
	// the other units' histories are their own
	if h, err := e.st.UnitCostHistory(ctx, mnyAdminA, "m2_accepted"); err != nil || len(h) != 1 || h[0].OldCost != nil {
		t.Errorf("another unit's history = %+v, %v; want its seed alone", h, err)
	}
	if units, _ = e.st.UnitCosts(ctx, mnyAdminA); units[1].Unit != "m1_own" || units[1].Cost != 2 {
		t.Errorf("the list after the edits: %+v", units)
	}
}

func TestAdminUnitCosts_TheVendorUnitStaysAboveOneAndEveryOtherRefusalLeavesTheWorldAsItWas(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	before := e.world()
	for _, cost := range []int64{1, 0, -3} {
		_, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_vendor", cost, "vendor at "+fmt.Sprint(cost))
		e.requireInvalid(fmt.Sprintf("m1_vendor at %d", cost), err, "cost", before)
	}
	// the refusal is the store's: a ValidationError with the vendor word, decided before the database was asked (a database refusal would be a pg error)
	_, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_vendor", 1, "vendor at one")
	var ve *admin.ValidationError
	if !errors.As(err, &ve) || ve.Why != "vendor_must_exceed_one" {
		t.Fatalf("m1_vendor at 1 = %v, want the validation error that names the rule", err)
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		t.Fatalf("the refusal came from the database (%v): the store must refuse before it", pe)
	}
	// THE SECOND WALL, alone: platform_app writing the vendor cost to 1 directly is refused by the table's own CHECK
	_, err = e.pool.Exec(ctx, "UPDATE platform.unit_costs SET cost = 1, changed_by = $1, change_reason = 'second wall' WHERE unit = 'm1_vendor'", mnyAdminA)
	if !errors.As(err, &pe) || pe.Code != "23514" || pe.ConstraintName != "unit_costs_vendor_dearer" {
		t.Fatalf("a direct update of the vendor cost to 1 = %v, want the CHECK unit_costs_vendor_dearer", err)
	}
	if e.cost("m1_vendor") != 2 {
		t.Fatalf("the vendor cost moved to %d", e.cost("m1_vendor"))
	}
	// the same unit above one, and another unit at one, are fine (the controls of the rule)
	if _, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_vendor", 2+1, "vendor at three"); err != nil {
		t.Fatalf("control: m1_vendor at 3: %v", err)
	}
	if _, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_own", 2, "own at two"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_own", 1, "own back at one"); err != nil {
		t.Fatalf("control: another unit at 1: %v", err)
	}

	before = e.world()
	for name, c := range map[string]struct {
		unit string
		cost int64
	}{
		"a cost of zero":      {"m1_own", 0},
		"a negative cost":     {"m1_own", -1},
		"a cost over the cap": {"m1_own", admin.MaxUnitCost + 1},
	} {
		_, err := e.st.UpdateUnitCost(ctx, mnyAdminA, c.unit, c.cost, "a wrong number")
		e.requireInvalid(name, err, "cost", before)
	}
	_, err = e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_own", e.cost("m1_own"), "the same number")
	e.requireRefused("the cost a unit already has", err, admin.ErrConflict, before)
	for _, unit := range []string{"m9_nothing", "", "../x", "M1 OWN", strings.Repeat("a", 70)} {
		_, err = e.st.UpdateUnitCost(ctx, mnyAdminA, unit, 5, "a unit that is not there")
		e.requireRefused(fmt.Sprintf("the unit %q", unit), err, admin.ErrNotFound, before)
		_, err = e.st.UnitCostHistory(ctx, mnyAdminA, unit)
		e.requireRefused(fmt.Sprintf("the history of %q", unit), err, admin.ErrNotFound, before)
	}
	_, err = e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_own", 5, "no")
	e.requireRefused("a reason that is too short", err, admin.ErrReasonRequired, before)
	// the largest cost is accepted (the control of the cap)
	if _, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m1_own", admin.MaxUnitCost, "the largest price"); err != nil {
		t.Fatalf("control: the largest cost: %v", err)
	}
}

// TestAdminUnitCosts_AChangeNeverTouchesAJobThatWasAlreadyConfirmed: a job freezes its module's prices when credits are reserved for it, and the change of a cost afterwards leaves the job's snapshot rows, its
// reserve row and the credits it holds exactly as they were. The control is a job confirmed AFTER the change, which is priced at the new cost: the change did happen.
func TestAdminUnitCosts_AChangeNeverTouchesAJobThatWasAlreadyConfirmed(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	e.fund(mnyUserA, "m2", 1000)
	oldJob := e.newJob(mnyUserA, "m2")
	res, err := e.store.Reserve(ctx, money.ReserveReq{JobID: oldJob, Units: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res.UnitCost != 1 || res.Prices["m2_accepted"] != 1 || res.Prices["m2_bounced"] != 1 {
		t.Fatalf("fixture: the first job froze %+v, want every m2 unit at 1", res)
	}
	snapshot := func(job string) string {
		return strings.Join(e.rows("SELECT unit, cost::text FROM platform.job_unit_prices WHERE job_id = $1 ORDER BY unit", job), ";")
	}
	reserveRow := func(job string) string {
		return strings.Join(e.rows("SELECT id::text, unit, unit_cost::text, available_delta::text, reserved_delta::text FROM platform.ledger WHERE job_id = $1 AND kind = 'reserve'", job), ";")
	}
	snapBefore, reserveBefore := snapshot(oldJob), reserveRow(oldJob)
	if snapBefore != "m2_accepted|1;m2_bounced|1" || reserveBefore == "" {
		t.Fatalf("fixture: the snapshot is %q and the reserve row %q", snapBefore, reserveBefore)
	}

	if _, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m2_accepted", 5, "price review"); err != nil {
		t.Fatal(err)
	}
	if e.cost("m2_accepted") != 5 {
		t.Fatalf("the unit's cost is %d, the change did not happen", e.cost("m2_accepted"))
	}
	if got := snapshot(oldJob); got != snapBefore {
		t.Fatalf("the confirmed job's price snapshot changed with the unit's cost: %q -> %q", snapBefore, got)
	}
	if got := reserveRow(oldJob); got != reserveBefore {
		t.Fatalf("the confirmed job's reserve row changed: %q -> %q", reserveBefore, got)
	}
	e.requireBal("the credits the old job holds", mnyUserA, "m2", 990, 10)

	// the control: a job reserved AFTER the change is priced at the new cost
	newJob := e.newJob(mnyUserA, "m2")
	res2, err := e.store.Reserve(ctx, money.ReserveReq{JobID: newJob, Units: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res2.UnitCost != 5 || res2.Prices["m2_accepted"] != 5 || snapshot(newJob) != "m2_accepted|5;m2_bounced|1" {
		t.Fatalf("the job reserved after the change froze %+v / %q, want the new price", res2, snapshot(newJob))
	}
	if got := snapshot(oldJob); got != snapBefore {
		t.Fatalf("the old job's snapshot changed when a new job was priced: %q", got)
	}
}

// TestAdminUnitCosts_AnEditWaitsForAReserveThatHoldsThePriceRows: a reserve holds its module's price rows while it freezes them, so an edit queued behind it cannot slip a price in between the read and the
// copy; the edit runs after the reserve has ended and the reserve froze the price it read.
func TestAdminUnitCosts_AnEditWaitsForAReserveThatHoldsThePriceRows(t *testing.T) {
	e := newAduEnv(t)
	ctx := testCtx(t)
	// the test plays the reserve: it holds the module's price rows FOR SHARE in an open transaction, as the money store does while it freezes the snapshot
	holder := dial(t, e.s.DSN, nil)
	tx, err := holder.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM (SELECT 1 FROM platform.unit_costs WHERE module_id = 'm2' FOR SHARE) s").Scan(&n); err != nil || n != 2 {
		t.Fatalf("the test cannot hold the price rows: %d, %v", n, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.st.UpdateUnitCost(ctx, mnyAdminA, "m2_accepted", 4, "price review while a reserve is in flight")
		done <- err
	}()
	ws, blocked := e.waitUntil(20*time.Second, func(ws []mnyWait) bool { return len(ws) >= 1 })
	select {
	case err := <-done:
		t.Fatalf("the edit returned (%v) while a reserve held the price row: it must wait (%s)", err, mnyDescribe(ws))
	default:
	}
	if !blocked {
		t.Fatalf("the edit is not waiting on a lock: %s", mnyDescribe(ws))
	}
	if e.cost("m2_accepted") != 1 {
		t.Fatalf("the cost moved to %d while the row was held", e.cost("m2_accepted"))
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the edit after the reserve ended: %v", err)
	}
	if e.cost("m2_accepted") != 4 {
		t.Fatalf("the cost is %d after the edit", e.cost("m2_accepted"))
	}
}
