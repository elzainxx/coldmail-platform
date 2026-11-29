package jobs

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ACTING FOR A USER (Phase 7, decision 13). An administrator cancels, pauses or resumes a user's job. It is NOT impersonation and it is not a user's request, so the three methods below do
// NOT call actor.RequireWritable: that guard exists to refuse a WRITE made while an admin is viewing as a user (read-only impersonation), and these are the admin's own, named, audited writes.
// They are the same moves as the user's Cancel, Pause and Resume (moves.go): the SAME bodies (cancelMove, pauseMove, resumeMove, which the user's methods run too), so a cancel by an admin
// releases the reserve, writes the platform's own `cancelled` results and frees the slot exactly as the owner's cancel does, and every refusal (the lifecycle's, the module's capability, a
// resume past its start deadline) is the owner's refusal. What differs is who: the move is `platform.job_transition(job, to, 'admin', <admin id>, reason)`, so the event row names the admin
// (acting_admin_id) and the database's guard judges the pair for the actor kind `admin`, and the OWNER of the job is read from the row (an admin names a job, never a user).
//
// THE SEAM WITH internal/admin. This package owns every write of a job; internal/admin owns the one audit writer (admin.Store.WriteAuditIn) and the active-admin check (admin.Store.Tx). The two
// meet in ONE transaction: internal/admin opens it (its first statement is the admin check), hands the transaction to the method below, and, when the method returns, writes the audit row in the
// same transaction and commits. The methods therefore run in a transaction the CALLER owns (the ...In twin of this package's moves) and never commit or roll back: when the audit row cannot be
// written the caller rolls the transaction back and the job is not moved, nor are credits released. They take the lock first, as every move does: the (user, module) advisory lock of the OWNER,
// then the job row.
//
// The reason the administrator gave is NOT written to platform.job_events: that table is shown to the customer (the job's history), and an admin's reason is an internal note that lives in the audit
// row. The event says only that an administrator took the move.

// AdminMoved is what an administrator's move did: the job as it is afterwards, its owner (read from the row) and the status it was in before the move. From equals To when the move changed nothing (a
// pause of a job that is already paused: the database writes no event for a status written back to itself); the caller still audits the request.
type AdminMoved struct {
	Job   Job
	Owner string
	From  string
	To    string
}

// AdminCancelIn is the user's Cancel taken by an administrator, inside the caller's transaction (see the header): confirmed, scheduled and paused-from-scheduled jobs go to cancelled with the release of
// the whole reserve; a running job, or one paused while running, goes to cancelling (the engine finishes it); every other status is refused as Cancel refuses it (ErrNotAllowed with the constraint's
// name, ErrNotFound for an unknown job).
func (s *Store) AdminCancelIn(ctx context.Context, tx pgx.Tx, adminID, jobID string) (AdminMoved, error) {
	return s.adminMoveIn(ctx, tx, "admin cancel", adminID, jobID, true, s.cancelMove(ctx, adminMover(adminID)))
}

// AdminPauseIn is the user's Pause taken by an administrator, inside the caller's transaction: the database decides (a scheduled job, or a running job of a module that can pause one).
func (s *Store) AdminPauseIn(ctx context.Context, tx pgx.Tx, adminID, jobID string) (AdminMoved, error) {
	return s.adminMoveIn(ctx, tx, "admin pause", adminID, jobID, false, s.pauseMove(ctx, adminMover(adminID)))
}

// AdminResumeIn is the user's Resume taken by an administrator, inside the caller's transaction: a paused job goes back to the status it paused from, and the same refusals apply (not_paused,
// start_deadline_passed).
func (s *Store) AdminResumeIn(ctx context.Context, tx pgx.Tx, adminID, jobID string) (AdminMoved, error) {
	return s.adminMoveIn(ctx, tx, "admin resume", adminID, jobID, false, s.resumeMove(ctx, adminMover(adminID)))
}

// adminMoveIn is lockedMove's twin for an administrator: the same locking and the same body, in the caller's transaction, with the owner read from the job.
func (s *Store) adminMoveIn(ctx context.Context, tx pgx.Tx, op, adminID, jobID string, withMoney bool, fn func(tx pgx.Tx, j Job) error) (AdminMoved, error) {
	if !isUUID(adminID) {
		return AdminMoved{}, opErr(op, badRequest("the admin id is not a canonical uuid"))
	}
	if !isUUID(jobID) {
		return AdminMoved{}, opErr(op, ErrNotFound)
	}
	if err := s.mny.BoundIn(ctx, tx); err != nil { // the first statement of every money transaction: a wait for a row ends with an error, not never
		return AdminMoved{}, opErr(op, err)
	}
	before, after, err := s.moveIn(ctx, tx, adminMover(adminID), jobID, withMoney, fn)
	if err != nil {
		s.log.InfoContext(ctx, "job move by an administrator refused", "op", op, "job", jobID, "reason", refusalWord(err))
		return AdminMoved{}, opErr(op, err)
	}
	s.log.InfoContext(ctx, "job moved by an administrator", "op", op, "job", after.ID, "status", after.Status)
	return AdminMoved{Job: after, Owner: after.UserID, From: before.Status, To: after.Status}, nil
}

// The two kinds of actor of a move the lifecycle accepts from a person (platform.job_events.actor_kind).
const (
	moveByUser  = "user"
	moveByAdmin = "admin"
)

// mover says who takes a move. owner is the user the job belongs to: the user's own id for the user's move, "" for an administrator's until the job has been read. who is how a reason names
// the actor ("the user", "an administrator"): the user's reasons are the words they always were, and an administrator's say so.
type mover struct {
	kind  string
	id    string
	owner string
	who   string
}

func userMover(userID string) mover {
	return mover{kind: moveByUser, id: userID, owner: userID, who: "the user"}
}

func adminMover(adminID string) mover {
	return mover{kind: moveByAdmin, id: adminID, who: "an administrator"}
}

// say writes a reason: format holds one %s, where the actor is named.
func (m mover) say(format string) string { return fmt.Sprintf(format, m.who) }

// moveBy is the store's plain move for either kind of actor: `SELECT platform.job_transition(job, to, kind, actor id, reason)`. A refusal of the lifecycle is ErrNotAllowed carrying the constraint's name.
func (s *Store) moveBy(ctx context.Context, tx pgx.Tx, mv mover, jobID, to, reason string) error {
	if _, err := tx.Exec(ctx, `SELECT platform.job_transition($1::uuid, $2, $3, $4::uuid, $5)`, jobID, to, mv.kind, mv.id, reason); err != nil {
		return s.fail(err)
	}
	return nil
}

// moveIn is the body of every move of a job taken by a PERSON, in a transaction the caller owns: for a metered move the (user, module) advisory lock of the job's owner first, then the job row FOR
// UPDATE (ErrNotFound when the job is not the user's, or, for an administrator, does not exist), then fn, then the job as it is afterwards. It returns the job as it was when fn began and as it is
// after. For a user the job is scoped by the user's id; for an administrator the owner is whoever the row says.
func (s *Store) moveIn(ctx context.Context, tx pgx.Tx, mv mover, jobID string, withMoney bool, fn func(tx pgx.Tx, j Job) error) (before, after Job, err error) {
	owner := mv.owner
	if mv.kind == moveByAdmin || withMoney {
		var scope any // the user's own id scopes the read for a user's move; an administrator is not scoped (a NULL parameter keeps every owner)
		if mv.kind == moveByUser {
			scope = mv.owner
		}
		var module string
		if err := tx.QueryRow(ctx, `SELECT module_id, user_id::text FROM platform.jobs WHERE id = $1::uuid AND ($2::uuid IS NULL OR user_id = $2::uuid)`, jobID, scope).Scan(&module, &owner); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Job{}, Job{}, ErrNotFound
			}
			return Job{}, Job{}, s.fail(err)
		}
		if withMoney {
			if err := s.mny.LockIn(ctx, tx, owner, module); err != nil {
				return Job{}, Job{}, err
			}
		}
	}
	before, err = s.getJob(ctx, tx, owner, jobID, true)
	if err != nil {
		return Job{}, Job{}, err
	}
	if err := fn(tx, before); err != nil {
		return Job{}, Job{}, err
	}
	after, err = s.getJob(ctx, tx, owner, jobID, false)
	if err != nil {
		return Job{}, Job{}, err
	}
	return before, after, nil
}
