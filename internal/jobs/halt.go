package jobs

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// THE PANIC SWITCH AND THE KILL SWITCHES IN THE JOB STORE (Phase 8, chunk B1; internal/switches). While the panic or a module's kill switch is engaged, the store REFUSES the two moves that start work in the module:
//
//   - Confirm: the job stays previewed (nothing is held: no reserve, no slot, no preparation of the rows) and the answer is ErrHalted. The refusal is made twice: early, before the module is asked anything (module 3's
//     pre-check, module 1's vendor reachability), so that a halted platform does not call the modules for a confirm it will refuse; and again inside the transaction that decides, after the replay check, so that
//     whichever way a confirm reaches the store it is judged where every writer passes. A REPLAY of a confirm that already happened is answered whatever the switches say: nothing is started by it.
//   - Resume of a paused job (the user's, and an administrator's through the same body): the job stays paused and the answer is ErrHalted.
//
// WHAT IS NEVER REFUSED: drafts, previews, discards, a cancel (a user who wants out is let out during a panic), a pause, and every read. A job that was confirmed or scheduled BEFORE the switch was thrown is
// not touched by the store at all: the job engine does not start it while the module is halted (it stays confirmed or scheduled; its start deadline still runs and expires it, free, as for any job the
// engine could not start in time).
//
// A store with no halter (a test, or a service built without the switches) halts nothing.

// Halter says whether a module ("m1", "m2", "m3") is halted and by which switch. internal/switches.Store satisfies it: it never errors, a read failure leaves the last known state in force.
type Halter interface {
	Halted(module string) (halted bool, by string)
}

// WithHalter gives the store the switches' state. A nil halter halts nothing.
func WithHalter(h Halter) Option { return func(s *Store) { s.halt = h } }

// halted says whether the store's halter halts the module.
func (s *Store) halted(module string) bool {
	if s.halt == nil {
		return false
	}
	h, _ := s.halt.Halted(module)
	return h
}

// refuseIfHalted is the early refusal of Confirm: it reads the job's module (one primary-key statement, scoped by the user) and answers ErrHalted when that module is halted. A job that is not the user's, or does
// not exist, is not judged here: the caller's own path answers ErrNotFound as it always did.
func (s *Store) refuseIfHalted(ctx context.Context, userID, jobID string) error {
	if s.halt == nil {
		return nil
	}
	var module string
	switch err := s.pool.QueryRow(ctx, `SELECT module_id FROM platform.jobs WHERE id = $1::uuid AND user_id = $2::uuid`, jobID, userID).Scan(&module); {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return s.fail(err)
	}
	if s.halted(module) {
		return ErrHalted
	}
	return nil
}
