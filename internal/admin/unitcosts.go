package admin

// UNIT COSTS (Phase 7): the price of each billable unit in credits, edited by an admin, with its history.
//
// A COST CHANGE NEVER TOUCHES A RUNNING JOB. A job freezes a copy of its module's prices (platform.job_unit_prices) when it is confirmed and settles against THAT snapshot, never against this table, and the ledger's
// foreign key to the snapshot makes a charge at any other price impossible. So changing a cost here only prices jobs confirmed afterwards; the jobs in flight, and the reserves they hold, keep the price they were
// confirmed at. A harness test proves the snapshot rows and the ledger rows of a job are unchanged by an update.
//
// WHO WRITES. The only writer is the UPDATE of UpdateUnitCost (platform_app may update cost, changed_by and change_reason only). Two database triggers stand behind it: the guard (a change of cost needs a named active
// admin and a reason) and the history (an append-only row per change, written by trigger so no writer can skip it). The CHECKs (cost at least 1; m1_vendor above 1) are the second wall of the validation made here.

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

// ActionUnitCostUpdate is the audit action of a change of a unit's cost.
const ActionUnitCostUpdate = "unit_cost.update"

// MaxUnitCost is the dearest a unit may be set to, in credits: a typing slip (an extra zero or five) must not be able to price every job out of reach. The column holds more; this is the console's bound.
const MaxUnitCost int64 = 1_000_000

// maxUnitHistory bounds one answer of UnitCostHistory.
const maxUnitHistory = 500

// vendorUnit is module 1's fallback-vendor unit, which must stay dearer than one credit (the premium rule of platform_0002).
const vendorUnit = "m1_vendor"

var unitShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// UnitCost is one unit and its current price.
type UnitCost struct {
	Unit        string      `json:"unit"`
	Module      string      `json:"module"`
	Description string      `json:"description"`
	Cost        int64       `json:"cost"`
	UpdatedAt   time.Time   `json:"updated_at"`
	ChangedBy   *NamedAdmin `json:"changed_by"`
}

// UnitCostChange is one row of a unit's price history. OldCost is null for the seed.
type UnitCostChange struct {
	OldCost   *int64      `json:"old_cost"`
	NewCost   int64       `json:"new_cost"`
	ChangedBy *NamedAdmin `json:"changed_by"`
	Reason    string      `json:"reason"`
	ChangedAt time.Time   `json:"changed_at"`
}

const sqlUnitCosts = `SELECT uc.unit, uc.module_id, uc.description, uc.cost, uc.updated_at, uc.changed_by::text, ad.display_name
	FROM platform.unit_costs uc
	LEFT JOIN platform.admins ad ON ad.id = uc.changed_by`

func scanUnitCost(row pgx.Row) (UnitCost, error) {
	var (
		u    UnitCost
		cost int32
		by   *string
		name *string
	)
	if err := row.Scan(&u.Unit, &u.Module, &u.Description, &cost, &u.UpdatedAt, &by, &name); err != nil {
		return UnitCost{}, err
	}
	u.Cost, u.UpdatedAt = int64(cost), u.UpdatedAt.UTC()
	if by != nil && name != nil {
		u.ChangedBy = &NamedAdmin{ID: *by, DisplayName: *name}
	}
	return u, nil
}

// UnitCosts lists every unit and its current cost, by module and unit.
func (s *Store) UnitCosts(ctx context.Context, adminID string) ([]UnitCost, error) {
	var out []UnitCost
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		rows, err := tx.Query(ctx, sqlUnitCosts+` ORDER BY uc.module_id, uc.unit`)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		out = []UnitCost{}
		for rows.Next() {
			u, err := scanUnitCost(rows)
			if err != nil {
				return s.fail(err)
			}
			out = append(out, u)
		}
		return s.fail(rows.Err())
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateUnitCost sets a unit's cost (integer credits, 1 to MaxUnitCost; module 1's vendor unit must stay above 1). A unit that does not exist is ErrNotFound; the cost it already has is ErrConflict (a
// "change" to the same number would change the unit's last editor and leave no history row). The audit row names the unit, the old and the new cost.
func (s *Store) UpdateUnitCost(ctx context.Context, adminID, unit string, cost int64, reason string) (UnitCost, error) {
	var out UnitCost
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		why, err := CleanReason(reason)
		if err != nil {
			return err
		}
		if !unitShape.MatchString(unit) {
			return ErrNotFound
		}
		if cost < 1 || cost > MaxUnitCost {
			return Invalid("cost", "out_of_range")
		}
		if unit == vendorUnit && cost <= 1 {
			return Invalid("cost", "vendor_must_exceed_one") // the database's CHECK unit_costs_vendor_dearer is the second wall
		}
		if err := s.boundWait(ctx, tx); err != nil {
			return err
		}
		var old int32
		switch err := tx.QueryRow(ctx, `SELECT cost FROM platform.unit_costs WHERE unit = $1`, unit).Scan(&old); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return s.fail(err)
		}
		if int64(old) == cost {
			return ErrConflict
		}
		// A compare-and-set on the cost just read: a reserve holds its module's price rows FOR SHARE while it freezes them, so this UPDATE waits for it (at most the wait above, then ErrConflict), and if somebody
		// else changed the cost meanwhile the row no longer matches and nothing is written (ErrConflict), so the `old` of the audit row is always the cost this update replaced.
		tag, err := tx.Exec(ctx, `UPDATE platform.unit_costs SET cost = $2, changed_by = $3::uuid, change_reason = $4 WHERE unit = $1 AND cost = $5`, unit, int32(cost), a.ID, why, old)
		if err != nil {
			return lockFailure(s.fail(err))
		}
		if tag.RowsAffected() != 1 {
			return ErrConflict
		}
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{Action: ActionUnitCostUpdate, TargetType: "unit_cost", TargetID: unit, Reason: why,
			Details: map[string]any{"unit": unit, "old": int64(old), "new": cost}}); err != nil {
			return err
		}
		out, err = scanUnitCost(tx.QueryRow(ctx, sqlUnitCosts+` WHERE uc.unit = $1`, unit))
		return s.fail(err)
	})
	if err != nil {
		return UnitCost{}, err
	}
	return out, nil
}

// UnitCostHistory is the price history of one unit, newest first (at most the latest 500 changes), with the admin who made each change; the first row is the seed (old cost null).
func (s *Store) UnitCostHistory(ctx context.Context, adminID, unit string) ([]UnitCostChange, error) {
	var out []UnitCostChange
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		if !unitShape.MatchString(unit) {
			return ErrNotFound
		}
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM platform.unit_costs WHERE unit = $1`, unit).Scan(&one); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return s.fail(err)
		}
		rows, err := tx.Query(ctx, `SELECT h.old_cost, h.new_cost, h.changed_by::text, ad.display_name, COALESCE(h.change_reason, ''), h.changed_at
			FROM platform.unit_cost_history h
			LEFT JOIN platform.admins ad ON ad.id = h.changed_by
			WHERE h.unit = $1
			ORDER BY h.id DESC LIMIT $2`, unit, maxUnitHistory)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		out = []UnitCostChange{}
		for rows.Next() {
			var (
				c        UnitCostChange
				oldCost  *int32
				newCost  int32
				by, name *string
			)
			if err := rows.Scan(&oldCost, &newCost, &by, &name, &c.Reason, &c.ChangedAt); err != nil {
				return s.fail(err)
			}
			if oldCost != nil {
				o := int64(*oldCost)
				c.OldCost = &o
			}
			c.NewCost, c.ChangedAt = int64(newCost), c.ChangedAt.UTC()
			if by != nil && name != nil {
				c.ChangedBy = &NamedAdmin{ID: *by, DisplayName: *name}
			}
			out = append(out, c)
		}
		return s.fail(rows.Err())
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
