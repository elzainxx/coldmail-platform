package admin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// MODULE OPERATIONS (Phase 7, chunk C8): every call an administrator makes that CHANGES a module (a lifecycle move of an account, a pool switch, a config dial) is audited here, in this order and no
// other:
//
//  1. the audit row of the REQUEST (outcome "requested") is written in its OWN transaction and committed;
//  2. only then is the module called;
//  3. a SECOND row says what came of it (outcome "done" or "failed", and for a failure the closed reason, never the module's words), written in a transaction of its own as well.
//
// WHY THIS ORDER. The platform cannot make a call to another service and a database write atomic, so one of them must come first and the choice is which failure to live with. With the row
// first, an action that was ATTEMPTED is on record even when the process dies in the middle of the call (a "requested" row with no "done" or "failed" after it is exactly that, and the module's own
// account history says whether it happened); with the call first, a crash would leave a module changed and no trace of who changed it, which is the one thing this log exists to prevent. If the
// FIRST row cannot be written the module is NOT called and the administrator is told the record could not be made. The second row is a note on the first: if IT cannot be written (the database went away
// in the meantime, the administrator was disabled mid-call) the call has already happened and its answer is still given, with ModuleRun.OutcomeRecorded false so that the caller logs it.
//
// WHAT A ROW HOLDS. Ids, the verb, flags and dial values, never anything a module said: the module's text does not reach this package (internal/modops reduces every failure to one closed word), and
// a dial whose NAME says it is a credential is shown as "[set]" (RedactConfigValue).

// The audit actions of module operations (the closed list of Docs/phase-7-spec.md).
const (
	ActionModulePoolUpdate   = "module.pool.update"
	ActionModuleConfigUpdate = "module.config.update"
	actionModuleAccount      = "module.account."
)

// ModuleAccountVerbs are the lifecycle moves an administrator may make on a module's sending account.
var ModuleAccountVerbs = []string{"quarantine", "unquarantine", "pause", "unpause", "disable", "enable"}

// ModuleAccountAction is the audit action of one lifecycle move: module.account.quarantine, module.account.pause, and so on.
func ModuleAccountAction(verb string) string { return actionModuleAccount + verb }

// The three outcomes a module operation's rows carry in details.outcome.
const (
	OutcomeRequested = "requested"
	OutcomeDone      = "done"
	OutcomeFailed    = "failed"
)

// ModuleCall describes one mutating call to a module, for the audit rows around it.
type ModuleCall struct {
	// Module is "m2" or "m3".
	Module string
	// Action is one of the module actions above.
	Action string
	// Subject is what the call is about: the account's or pool's id, or the dial's key. The row's target_id is Module + "/" + Subject.
	Subject string
	// TargetUserID is the platform user the call concerns (the account's owner), or "" when it concerns none (a pool, a dial, an account of the shared pool).
	TargetUserID string
	// Reason is the administrator's reason, already cleaned (CleanReason).
	Reason string
	// Details are the ids and values of the call (module, id or key, verb, old and new). They must hold no text a module wrote; the keys "outcome" and "module_reason" are the store's and are overwritten.
	Details map[string]any
}

// ModuleDone is what a successful call adds to the second row's details (the state it left, whether it was already so, whether the change was verified).
type ModuleDone struct {
	Details map[string]any
}

// ModuleCallFunc makes the call to the module. It runs between the two rows. Its error is returned to the caller after the "failed" row is written; if it implements ClosedReason the row carries
// that word.
type ModuleCallFunc func(ctx context.Context) (ModuleDone, error)

// ClosedReason is implemented by the error of a failed module call (internal/modops.Error): one word from a closed set, safe to store.
type ClosedReason interface{ ModuleReason() string }

// ModuleRun is what RunModuleCall reports besides the call's own error.
type ModuleRun struct {
	// Called is true once the module call was made (the request row was written). False means the call was NOT made.
	Called bool
	// OutcomeRecorded is true when the second row was written. False means the call happened (or failed) and the record of its outcome is missing: only the "requested" row stands.
	OutcomeRecorded bool
}

// RowWriter writes one audit row in a transaction of its own and commits it. *Store is the real one; a test supplies a fake to prove the order without a database.
type RowWriter interface {
	WriteRow(ctx context.Context, adminID string, e Audit) error
}

// WriteRow writes one audit row in its own committed transaction, after checking that adminID is an active administrator (Tx). ErrNotAdmin for a disabled one; any other failure to write is
// ErrAuditUnavailable or the (scrubbed) database error.
func (s *Store) WriteRow(ctx context.Context, adminID string, e Audit) error {
	return s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error { return s.WriteAuditIn(ctx, tx, adminID, e) })
}

var _ RowWriter = (*Store)(nil)

// RunModuleCall is RunModuleCall over the store's own database.
func (s *Store) RunModuleCall(ctx context.Context, adminID string, c ModuleCall, call ModuleCallFunc) (ModuleRun, error) {
	return RunModuleCall(ctx, s, adminID, c, call)
}

func cloneDetails(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

var closedWord = regexp.MustCompile(`^[a-z_]{1,32}$`)

// maxRowDetailsBytes bounds the details of one row: ids and a couple of values, never a document.
const maxRowDetailsBytes = 16 << 10

// RunModuleCall audits a mutating module call in the order of the comment at the top of this file and makes it. The errors:
//
//   - ErrNotAdmin: the administrator is disabled (the call was NOT made).
//   - ErrReasonRequired / a ValidationError: the arguments are wrong (the call was NOT made).
//   - ErrAuditUnavailable: the first row could not be written (the call was NOT made).
//   - otherwise the call's own error, after the "failed" row was written (when it could be).
//
// The context of the second row outlives the caller's cancellation (a client that hangs up mid-call must not leave the call unrecorded), bounded by ten seconds.
func RunModuleCall(ctx context.Context, w RowWriter, adminID string, c ModuleCall, call ModuleCallFunc) (ModuleRun, error) {
	if call == nil {
		return ModuleRun{}, errors.New("admin: RunModuleCall needs a call")
	}
	if err := c.validate(); err != nil {
		return ModuleRun{}, err
	}
	c.Details = cloneDetails(c.Details) // both rows are built from one copy: what the caller does to its own map afterwards changes neither
	requested, err := c.row(OutcomeRequested, nil, "")
	if err != nil {
		return ModuleRun{}, ErrAuditUnavailable
	}
	if err := w.WriteRow(ctx, adminID, requested); err != nil {
		if errors.Is(err, ErrNotAdmin) {
			return ModuleRun{}, ErrNotAdmin
		}
		if errors.Is(err, ErrNoSession) { // a caller with no live session is refused as such (the call was NOT made), never as an audit fault
			return ModuleRun{}, ErrNoSession
		}
		return ModuleRun{}, fmt.Errorf("%w: the request row was not written", ErrAuditUnavailable)
	}

	octx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	finished := false
	defer func() {
		if !finished { // the call panicked: say so, then let the panic go on
			if failed, err := c.row(OutcomeFailed, nil, "failed"); err == nil {
				_ = w.WriteRow(octx, adminID, failed)
			}
		}
	}()
	done, callErr := call(ctx)
	finished = true

	outcome, reason := OutcomeDone, ""
	if callErr != nil {
		outcome, reason = OutcomeFailed, closedReasonOf(callErr)
	}
	second, err := c.row(outcome, done.Details, reason)
	if err != nil { // cannot happen once the first row was built from the same call; the call's own answer is still the answer
		return ModuleRun{Called: true}, callErr
	}
	run := ModuleRun{Called: true}
	if werr := w.WriteRow(octx, adminID, second); werr == nil {
		run.OutcomeRecorded = true
	}
	return run, callErr
}

// closedReasonOf is the closed word a failure is recorded as: the error's own when it offers one in the right alphabet, else "failed". Nothing else of the error is read.
func closedReasonOf(err error) string {
	var cr ClosedReason
	if errors.As(err, &cr) {
		if w := cr.ModuleReason(); closedWord.MatchString(w) {
			return w
		}
	}
	return "failed"
}

var (
	moduleNames = map[string]bool{"m2": true, "m3": true}
	subjectRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	uuidRe      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func validModuleAction(action string) bool {
	if action == ActionModulePoolUpdate || action == ActionModuleConfigUpdate {
		return true
	}
	if v, ok := strings.CutPrefix(action, actionModuleAccount); ok {
		for _, known := range ModuleAccountVerbs {
			if v == known {
				return true
			}
		}
	}
	return false
}

func (c ModuleCall) validate() error {
	switch {
	case !moduleNames[c.Module]:
		return Invalid("module", "forbidden_value")
	case !validModuleAction(c.Action):
		return Invalid("action", "forbidden_value")
	case !subjectRe.MatchString(c.Subject):
		return Invalid("subject", "malformed")
	case c.TargetUserID != "" && !uuidRe.MatchString(c.TargetUserID):
		return Invalid("target_user_id", "malformed")
	}
	if _, err := CleanReason(c.Reason); err != nil {
		return err
	}
	return nil
}

// row builds one audit row of the call: the call's details plus what the row is (outcome, and for a failure the closed reason).
func (c ModuleCall) row(outcome string, extra map[string]any, reason string) (Audit, error) {
	d := make(map[string]any, len(c.Details)+len(extra)+2)
	for k, v := range c.Details {
		d[k] = v
	}
	for k, v := range extra {
		d[k] = v
	}
	d["outcome"] = outcome
	delete(d, "module_reason")
	if reason != "" {
		d["module_reason"] = reason
	}
	if b, err := json.Marshal(d); err != nil || len(b) > maxRowDetailsBytes {
		return Audit{}, ErrAuditUnavailable
	}
	return Audit{
		Action: c.Action, TargetType: "module", TargetID: c.Module + "/" + c.Subject, TargetUserID: c.TargetUserID,
		Reason: strings.TrimSpace(c.Reason), Details: d,
	}, nil
}

// ---- what an audit row or a response may show of a config dial -------------------------------------------------------------------------------------------------------------

// secretWords are the parts of a dial's NAME that say its value is a credential or carries one. A module marks none of its dials secret, so the platform decides from the name, and decides wide: a
// dial wrongly hidden costs an administrator one extra look at the module, a credential wrongly shown is in the audit log for ever. "url" is on the list because a webhook address carries its
// token in its path or its query.
var secretWords = []string{"token", "secret", "password", "passwd", "credential", "key", "url"}

// SensitiveConfigKey reports whether the dial's name says its value must not be shown.
func SensitiveConfigKey(key string) bool {
	k := strings.ToLower(key)
	for _, w := range secretWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// maxShownValueBytes is the largest dial value an audit row or a response shows whole.
const maxShownValueBytes = 4096

// RedactConfigValue is what an audit row or a response shows of a dial's value: the value itself (compact JSON) for an ordinary dial; for a dial whose name says it is a credential only whether it
// is set ("[set]" or "[unset]" for an empty value); and a note instead of a value too large to show.
func RedactConfigValue(key string, raw json.RawMessage) any {
	if SensitiveConfigKey(key) {
		switch strings.TrimSpace(string(raw)) {
		case "", "null", `""`, "[]", "{}":
			return "[unset]"
		}
		return "[set]"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return "[unreadable]"
	}
	if buf.Len() > maxShownValueBytes {
		return fmt.Sprintf("[too large to show: %d bytes]", buf.Len())
	}
	return json.RawMessage(buf.Bytes())
}

// ---- stuck jobs ---------------------------------------------------------------------------------------------------------------------------------------------------------

// StuckJob is one job that is being executed and has made no progress for longer than the limit. Metadata only: no recipient, no template, no message.
type StuckJob struct {
	ID        string
	UserID    string
	UserEmail string
	Module    string
	Status    string
	// Since is when progress was last seen: the job's last progress, else its start, else its confirm (the engine's own order), else its last update.
	Since time.Time
	// LastProgressAt is the job's recorded last progress (nil when none was ever recorded).
	LastProgressAt *time.Time
	// IdleMinutes is how long it has been, by the database's clock.
	IdleMinutes int64
	// IdlePolls is how many steps of the engine in a row made no progress on the job.
	IdlePolls int
	// EngineFlaggedAt is when the engine itself last raised a `stale` event for the job (nil when it never did).
	EngineFlaggedAt *time.Time
}

const sqlStuckJobs = `
SELECT j.id::text, j.user_id::text, COALESCE(u.email, ''), j.module_id, j.status, j.since, j.last_progress_at, j.stale_alerted_at, j.idle_polls,
       (EXTRACT(EPOCH FROM (now() - j.since)) / 60)::bigint
  FROM (SELECT id, user_id, module_id, status, last_progress_at, stale_alerted_at, idle_polls,
               COALESCE(last_progress_at, started_at, confirmed_at, updated_at) AS since
          FROM platform.jobs
         WHERE status IN ('running', 'cancelling', 'completing')) j
  LEFT JOIN platform.listable_users u ON u.id = j.user_id
 WHERE j.since < now() - make_interval(secs => $1::double precision)
   AND ($2::timestamptz IS NULL OR (j.since, j.id) > ($2::timestamptz, $3::uuid))
 ORDER BY j.since, j.id
 LIMIT $4`

// StuckJobs lists the jobs that are executing (running, cancelling or completing: a PAUSED job is the user's and is never stuck) and whose last progress is older than after, oldest first, one page
// at a time. The signal is the one the job engine keeps itself (platform.jobs.last_progress_at, which the engine writes whenever a row is handed over or a result recorded and the guard sets
// when the job starts running), read with the engine's own fallback to the start and the confirm, and measured by the database's clock on both ends. next is "" on the last page.
func (s *Store) StuckJobs(ctx context.Context, adminID string, after time.Duration, cursor string, limit int) (jobs []StuckJob, next string, err error) {
	if after <= 0 {
		return nil, "", Invalid("after", "out_of_range")
	}
	if limit < 1 || limit > 200 {
		return nil, "", Invalid("limit", "out_of_range")
	}
	var curAt *time.Time
	var curID *string
	if cursor != "" {
		at, id, ok := parseStuckCursor(cursor)
		if !ok {
			return nil, "", Invalid("cursor", "malformed")
		}
		curAt, curID = &at, &id
	}
	err = s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		rows, err := tx.Query(ctx, sqlStuckJobs, after.Seconds(), curAt, curID, limit+1)
		if err != nil {
			return s.fail(err)
		}
		defer rows.Close()
		for rows.Next() {
			var j StuckJob
			if err := rows.Scan(&j.ID, &j.UserID, &j.UserEmail, &j.Module, &j.Status, &j.Since, &j.LastProgressAt, &j.EngineFlaggedAt, &j.IdlePolls, &j.IdleMinutes); err != nil {
				return s.fail(err)
			}
			jobs = append(jobs, j)
		}
		return s.fail(rows.Err())
	})
	if err != nil {
		return nil, "", err
	}
	if len(jobs) > limit {
		jobs = jobs[:limit]
		last := jobs[limit-1]
		next = encodeStuckCursor(last.Since, last.ID)
	}
	return jobs, next, nil
}

// encodeStuckCursor is the position after a job: its moment and its id, which is the sort key of the list (microsecond precision survives the round trip).
func encodeStuckCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func parseStuckCursor(c string) (time.Time, string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, "", false
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok || !uuidRe.MatchString(id) {
		return time.Time{}, "", false
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, "", false
	}
	return t, id, true
}
