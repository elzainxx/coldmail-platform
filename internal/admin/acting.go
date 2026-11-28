package admin

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/money"
)

// ACTING FOR A USER (Phase 7, C6; Docs/phase-7-spec.md, decision 13): an administrator cancels, pauses or resumes a user's job. It is its own action, not impersonation: the move is the job
// store's (internal/jobs: the ONE writer of job state), taken with the actor kind `admin` and the administrator's id, and the audit row is written by this package in the SAME transaction.
//
// THE SEAM. Acting.move opens the transaction with Store.Tx (the first statement is the active-administrator check), hands it to the job store's ...In method (which runs the move, and for a cancel
// the release of the reserve, in that transaction and neither commits nor rolls back), then writes the audit row with WriteAuditIn in the same transaction, then reads the job as it is, then
// commits. If the move is refused nothing is written; if the audit row cannot be written the whole transaction is rolled back, so the job is NOT moved, no credits are released and no event is
// recorded. The owner of the job is read from the job's row by the store: the administrator names a job, never a user.

// JobMover is what acting for a user asks of the job store. *jobs.Store satisfies it (internal/jobs/admin_moves.go). The methods run in the caller's transaction and never commit.
type JobMover interface {
	AdminCancelIn(ctx context.Context, tx pgx.Tx, adminID, jobID string) (jobs.AdminMoved, error)
	AdminPauseIn(ctx context.Context, tx pgx.Tx, adminID, jobID string) (jobs.AdminMoved, error)
	AdminResumeIn(ctx context.Context, tx pgx.Tx, adminID, jobID string) (jobs.AdminMoved, error)
}

var _ JobMover = (*jobs.Store)(nil)

// The actions of acting for a user (Docs/phase-7-spec.md, "Audit actions").
const (
	ActionJobCancel = "job.cancel"
	ActionJobPause  = "job.pause"
	ActionJobResume = "job.resume"
)

// MoveRefusedError is a move the job's lifecycle (or the module's capability) refuses: ErrConflict, with the word the store gives (the database's constraint name, such as
// job_transition_illegal or job_module_cannot_cancel, or a word of the store's such as not_paused). The word is a closed one: it never carries an address.
type MoveRefusedError struct{ Why string }

func (e *MoveRefusedError) Error() string        { return "admin: the job cannot be moved: " + e.Why }
func (e *MoveRefusedError) Is(target error) bool { return target == ErrConflict }

// Acting is the admin store's acting-for-a-user half.
type Acting struct {
	s    *Store
	jobs JobMover
}

// NewActing builds it over the admin store and the job store.
func NewActing(s *Store, m JobMover) (*Acting, error) {
	if s == nil {
		return nil, errors.New("admin.NewActing: no admin store")
	}
	if m == nil {
		return nil, errors.New("admin.NewActing: no job store")
	}
	return &Acting{s: s, jobs: m}, nil
}

// Cancel cancels the job as the administrator: the same cancel as the owner's (a job not started goes to cancelled with its whole reserve released and its slot free; a running job goes to
// cancelling and the engine finishes it), audited as `job.cancel` with the reason. It returns the job as it is afterwards.
func (a *Acting) Cancel(ctx context.Context, adminID, jobID, reason string) (JobSummary, error) {
	return a.move(ctx, adminID, jobID, reason, ActionJobCancel, a.jobs.AdminCancelIn)
}

// Pause pauses the job as the administrator (the database decides what may be paused), audited as `job.pause`.
func (a *Acting) Pause(ctx context.Context, adminID, jobID, reason string) (JobSummary, error) {
	return a.move(ctx, adminID, jobID, reason, ActionJobPause, a.jobs.AdminPauseIn)
}

// Resume resumes the job as the administrator (to the status it paused from), audited as `job.resume`.
func (a *Acting) Resume(ctx context.Context, adminID, jobID, reason string) (JobSummary, error) {
	return a.move(ctx, adminID, jobID, reason, ActionJobResume, a.jobs.AdminResumeIn)
}

// move is the one path of the three. The reason is checked first (no statement); the job id is checked inside the transaction, after the administrator.
func (a *Acting) move(ctx context.Context, adminID, jobID, reason, action string, do func(ctx context.Context, tx pgx.Tx, adminID, jobID string) (jobs.AdminMoved, error)) (JobSummary, error) {
	var out JobSummary
	err := a.s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		reason, err := CleanReason(reason)
		if err != nil {
			return err
		}
		if !isCanonicalUUID(jobID) {
			return ErrNotFound
		}
		m, err := do(ctx, tx, adminID, jobID)
		if err != nil {
			return moveError(err)
		}
		if err := a.s.WriteAuditIn(ctx, tx, adminID, Audit{
			Action: action, TargetType: "job", TargetID: jobID, TargetUserID: m.Owner, Reason: reason,
			Details: map[string]any{"from_status": m.From, "to_status": m.To},
		}); err != nil {
			return err // ErrAuditUnavailable (or ErrNotAdmin): the caller rolls the transaction back, and the move with it
		}
		out, err = a.s.jobSummaryIn(ctx, tx, jobID)
		return err
	})
	if err != nil {
		return JobSummary{}, err
	}
	return out, nil
}

// moveError turns the job store's refusals into this package's: an unknown job is ErrNotFound, a refused move is a MoveRefusedError (ErrConflict), a wait for another operation on the same
// credits that ran out is ErrConflict (`busy`), and anything else is returned as it is (the API logs it and sends a 500).
func moveError(err error) error {
	var na *jobs.NotAllowedError
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		return ErrNotFound
	case errors.As(err, &na):
		return &MoveRefusedError{Why: na.Reason}
	case errors.Is(err, money.ErrLockTimeout):
		return &MoveRefusedError{Why: "busy"}
	case errors.Is(err, jobs.ErrBadRequest):
		return Invalid("job", "refused")
	case errors.As(err, &pg) && pg.Code == "23514" && pg.ConstraintName == "admin_is_active": // the administrator was disabled after this call began: the event's trigger refused the move
		return ErrNotAdmin
	}
	return err
}
