package admin

// THE PANIC SWITCH AND THE KILL SWITCHES (Phase 8, chunk B1; Docs/admin-api.md, "Panic switch and kill switches"; internal/switches). An administrator engages or releases one of four switches (`panic`, `kill_m1`,
// `kill_m2`, `kill_m3`). Every change is ONE transaction that begins with Tx (an active administrator with a live session), calls platform.switch_set (the only writer of the switch rows: it refuses an actor who is not an
// active administrator, an unknown switch and a repeat) and ends with its audit row (`switch.engage` or `switch.release`) through the one audit writer, so that a change with no record, and a record of a change that was
// not made, cannot both exist: if the audit row cannot be written the switch is not changed (503 audit_unavailable).
//
// A REPEAT IS A CONFLICT, NOT A SECOND ROW. Engaging an engaged switch and releasing a disengaged one are ErrConflict (reasons `already_engaged` and `not_engaged`); the database refuses them in the same function that
// changes the row, under the row's lock, so two administrators who throw the same switch at once get one change and one conflict, and exactly one audit row.
//
// WHAT THE ROW HOLDS: the administrator's reason (3 to 500 characters), target_type `switch`, target_id the switch's name, details `{"switch","engaged","module"}` (`module` is the module a kill switch halts, empty for
// the panic). Never a secret, never a module's value.
//
// WHAT THIS DOES NOT DO: it does not tell the owner and it does not touch a module. The alert (alerts.KindPanicSwitch) is raised by the caller AFTER this returns (the transaction has committed), and the modules' dials
// are driven by the reconcile loop of the leader (internal/switches), which reads the switches from the database.

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/switches"
)

// The audit actions of the switches (a closed list, with the rest of the admin actions in Docs/admin-api.md).
const (
	ActionSwitchEngage  = "switch.engage"
	ActionSwitchRelease = "switch.release"
)

// SwitchChange is what SetSwitch gives back: the switch as it is after the change.
type SwitchChange struct {
	Name          string
	Engaged       bool
	Reason        string
	ChangedBy     string
	ChangedByName string
	ChangedAt     time.Time // the database's clock
}

// SetSwitch engages (engaged true) or releases (false) a switch, in one transaction with its audit row. ErrNotFound for a name that is not one of the four, ErrReasonRequired for a reason that is not 3 to 500
// characters, ErrNotAdmin / ErrNoSession (Tx), a ConflictError (reason `already_engaged` or `not_engaged`) for a repeat, ErrAuditUnavailable when the audit row could not be written (nothing changed).
func (s *Store) SetSwitch(ctx context.Context, adminID, name string, engaged bool, reason string) (SwitchChange, error) {
	if err := actor.RequireWritable(ctx); err != nil {
		return SwitchChange{}, err
	}
	if !switches.ValidName(name) {
		return SwitchChange{}, ErrNotFound
	}
	why, err := CleanReason(reason)
	if err != nil {
		return SwitchChange{}, err
	}
	var out SwitchChange
	err = s.Tx(ctx, adminID, func(tx pgx.Tx, a Admin) error {
		if _, err := tx.Exec(ctx, `SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)`, a.ID, name, engaged, why); err != nil {
			return s.mapSwitchPG(err)
		}
		action := ActionSwitchRelease
		if engaged {
			action = ActionSwitchEngage
		}
		module, _ := switches.ModuleOf(name)
		if err := s.WriteAuditIn(ctx, tx, a.ID, Audit{
			Action: action, TargetType: "switch", TargetID: name, Reason: why,
			Details: map[string]any{"switch": name, "engaged": engaged, "module": module},
		}); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT s.engaged, COALESCE(s.reason, ''), COALESCE(s.changed_by::text, ''), COALESCE(a.display_name, ''), s.changed_at
			FROM platform.switches s LEFT JOIN platform.admins a ON a.id = s.changed_by WHERE s.name = $1`, name).
			Scan(&out.Engaged, &out.Reason, &out.ChangedBy, &out.ChangedByName, &out.ChangedAt); err != nil {
			return s.fail(err)
		}
		out.Name = name
		return nil
	})
	if err != nil {
		return SwitchChange{}, err
	}
	return out, nil
}

// Switches reads the four switches (who last changed each, why and when, and what each module held before it was halted), for an active administrator with a live session. It is a read and writes no audit row.
func (s *Store) Switches(ctx context.Context, adminID string) (switches.State, error) {
	var st switches.State
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		var err error
		st, err = switches.ReadState(ctx, tx)
		return s.fail(err)
	})
	if err != nil {
		return switches.State{}, err
	}
	return st, nil
}

// mapSwitchPG turns the database's refusals of platform.switch_set into the package's words.
func (s *Store) mapSwitchPG(err error) error {
	pe, ok := pgErr(err)
	if !ok {
		return s.fail(err)
	}
	switch {
	case pe.Code == "23514" && pe.ConstraintName == "admin_is_active":
		return ErrNotAdmin
	case pe.Code == "23514" && pe.ConstraintName == "switch_already_engaged":
		return conflict("already_engaged")
	case pe.Code == "23514" && pe.ConstraintName == "switch_not_engaged":
		return conflict("not_engaged")
	case pe.Code == "P0002":
		return ErrNotFound
	}
	return s.fail(err) // not a refusal the function knows: the transaction rolls back and nothing is changed
}
