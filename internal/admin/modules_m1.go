package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// MODULE 1'S OPERATOR OPERATIONS (Phase 8, chunk A5): every call an administrator makes that CHANGES module 1 (a drain, undrain, quarantine, unquarantine or re-audit of a node, its warm-up cap, a live dial) is
// audited here, in the order of modules.go (the row of the REQUEST first, in its own committed transaction; only then the module is called; a SECOND row says what came of it) with three differences that the
// operator API of module 1 makes both possible and necessary:
//
//  1. THE REQUEST ROW HAS AN ID THE CALL USES. Module 1 deduplicates a write by an Idempotency-Key header (ADR-0026): the same key answers the FIRST answer and changes nothing, so a retry after a lost answer
//     replays and never doubles. The key is derived from the request row, "plat-<the row's id>-<a random nonce the row records>": unique per attempt (a restored database that reissues an id still cannot repeat a
//     key, because of the nonce), the same on every retry of that attempt, and findable from the audit log (the outcome row records it). The id is the database's (platform.admin_audit.id is an identity column
//     the application role cannot call currval on), so WriteIntent reads it back by the nonce, in the transaction that wrote the row.
//  2. THE OUTCOME ROW CARRIES MODULE 1'S OWN RECORD. `operation_id` is the id of module 1's audit row, `before` and `after` its governed state, so the two records join on one value.
//  3. A THIRD OUTCOME. A move that is a repeat of one already made (module 1 answers 422, nothing written) and a dial set to the value already in force leave the module unchanged: the row says `unchanged`,
//     not `failed` and not `done`.
//
// WHAT A ROW HOLDS. Ids, the verb, flags and dial values (a sensitive dial's value is shown as "[set]": RedactConfigValue), never a word the module wrote: internal/modops reduces every failure to one closed
// word. The operator key is not in a row, an error or a log line: it never leaves internal/modops.

// The audit actions of module 1's operator operations (the closed list of Docs/admin-api.md, "Module 1: nodes and dials").
const (
	ActionM1NodeDrain          = "module.m1.node.drain"
	ActionM1NodeUndrain        = "module.m1.node.undrain"
	ActionM1NodeQuarantine     = "module.m1.node.quarantine"
	ActionM1NodeUnquarantine   = "module.m1.node.unquarantine"
	ActionM1NodeReaudit        = "module.m1.node.reaudit"
	ActionM1NodeWarmupCapSet   = "module.m1.node.warmup_cap.set"
	ActionM1NodeWarmupCapClear = "module.m1.node.warmup_cap.clear"
	ActionM1ConfigUpdate       = "module.m1.config.update"
	ActionM1ConfigClear        = "module.m1.config.clear"
)

// M1Actions lists the nine actions, in the order the console shows them.
func M1Actions() []string {
	return []string{ActionM1NodeDrain, ActionM1NodeUndrain, ActionM1NodeQuarantine, ActionM1NodeUnquarantine, ActionM1NodeReaudit,
		ActionM1NodeWarmupCapSet, ActionM1NodeWarmupCapClear, ActionM1ConfigUpdate, ActionM1ConfigClear}
}

// M1NodeVerbAction is the audit action of one node move (`drain`, `undrain`, `quarantine`, `unquarantine`, `reaudit`); "" for any other word.
func M1NodeVerbAction(verb string) string {
	switch verb {
	case "drain":
		return ActionM1NodeDrain
	case "undrain":
		return ActionM1NodeUndrain
	case "quarantine":
		return ActionM1NodeQuarantine
	case "unquarantine":
		return ActionM1NodeUnquarantine
	case "reaudit":
		return ActionM1NodeReaudit
	}
	return ""
}

// OutcomeUnchanged is the third outcome of a module 1 operation (details.outcome): the module changed nothing because the thing was already as asked.
const OutcomeUnchanged = "unchanged"

// NoChange is implemented by the error of a call that changed nothing because the node or dial was already as asked (internal/modops.M1Error with the code already_in_state): the outcome row says
// `unchanged`, not `failed`.
type NoChange interface{ NoChange() bool }

// M1Call describes one mutating call to module 1, for the audit rows around it.
type M1Call struct {
	// Action is one of M1Actions.
	Action string
	// Subject is the node id or the dial key. The row's target_id is "m1/" + Subject.
	Subject string
	// Reason is the administrator's reason, already cleaned (CleanReason).
	Reason string
	// Details are the ids and values of the call. They must hold no text a module wrote; the keys outcome, intent, intent_id, idempotency_key, operation_id and module_reason are the store's and are overwritten.
	Details map[string]any
}

// M1Done is what a successful call adds to the second row.
type M1Done struct {
	// Outcome is OutcomeDone (the default) or OutcomeUnchanged.
	Outcome string
	// Details are what the call came to: module 1's operation id, its before and after, whether the change was verified.
	Details map[string]any
}

// M1CallFunc makes the call to module 1. It runs between the two rows and is given the Idempotency-Key the request row decides. Its error is returned to the caller after the second row is written; if it
// implements ClosedReason the row carries that word, and if it implements NoChange (and says so) the row's outcome is `unchanged`.
type M1CallFunc func(ctx context.Context, idempotencyKey string) (M1Done, error)

// M1Run is what RunM1Call reports besides the call's own error.
type M1Run struct {
	ModuleRun
	// RequestID is the id of the request row (platform.admin_audit.id); 0 when it was not written.
	RequestID int64
	// IdempotencyKey is the key the call was given; "" when the call was not made.
	IdempotencyKey string
}

// M1RowWriter writes the rows. *Store is the real one; a test supplies a fake to prove the order without a database.
type M1RowWriter interface {
	RowWriter
	// WriteIntent writes the request row in its own committed transaction and returns its id. nonce is the random text in the row's details under `intent`, by which the id is found again.
	WriteIntent(ctx context.Context, adminID string, e Audit, nonce string) (int64, error)
}

// sqlIntentID finds the id of the request row just written, in the same transaction: by the administrator, the action and the nonce the row carries. The index (admin_id, id DESC) reads the newest rows of
// the administrator first, and the row is the newest or among the newest, so the scan ends at once.
const sqlIntentID = `SELECT id FROM platform.admin_audit WHERE admin_id = $1::uuid AND action = $2 AND details->>'intent' = $3 ORDER BY id DESC LIMIT 1`

// WriteIntent writes the request row of a module 1 operation and returns its id, after checking that adminID is an active administrator with a live session (Tx). ErrNotAdmin, ErrNoSession, or
// ErrAuditUnavailable (the row could not be written, or its id could not be read back: nothing is on record, the module must not be called).
func (s *Store) WriteIntent(ctx context.Context, adminID string, e Audit, nonce string) (int64, error) {
	var id int64
	err := s.Tx(ctx, adminID, func(tx pgx.Tx, _ Admin) error {
		if err := s.WriteAuditIn(ctx, tx, adminID, e); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, sqlIntentID, adminID, e.Action, nonce).Scan(&id); err != nil {
			return ErrAuditUnavailable
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

var _ M1RowWriter = (*Store)(nil)

// RunM1Call is RunM1Call over the store's own database.
func (s *Store) RunM1Call(ctx context.Context, adminID string, c M1Call, call M1CallFunc) (M1Run, error) {
	return RunM1Call(ctx, s, adminID, c, call)
}

var m1SubjectRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,100}$`)

func (c M1Call) validate() error {
	known := false
	for _, a := range M1Actions() {
		known = known || a == c.Action
	}
	switch {
	case !known:
		return Invalid("action", "forbidden_value")
	case !m1SubjectRe.MatchString(c.Subject):
		return Invalid("subject", "malformed")
	}
	if _, err := CleanReason(c.Reason); err != nil {
		return err
	}
	return nil
}

// m1Reserved are the details keys the store writes itself.
var m1Reserved = []string{"outcome", "intent", "intent_id", "idempotency_key", "operation_id", "module_reason"}

func (c M1Call) row(outcome string, extra map[string]any, reason string) (Audit, error) {
	d := make(map[string]any, len(c.Details)+len(extra)+6)
	for k, v := range c.Details {
		d[k] = v
	}
	for k, v := range extra {
		d[k] = v
	}
	d["outcome"] = outcome
	if reason != "" {
		d["module_reason"] = reason
	}
	if b, err := json.Marshal(d); err != nil || len(b) > maxRowDetailsBytes {
		return Audit{}, ErrAuditUnavailable
	}
	return Audit{
		Action: c.Action, TargetType: "module", TargetID: "m1/" + c.Subject,
		Reason: strings.TrimSpace(c.Reason), Details: d,
	}, nil
}

// M1IdempotencyKey is the Idempotency-Key of the attempt whose request row has this id and nonce: "plat-<id>-<nonce>", at most 128 characters of letters, digits and hyphens (module 1's alphabet).
func M1IdempotencyKey(requestID int64, nonce string) string {
	return "plat-" + strconv.FormatInt(requestID, 10) + "-" + nonce
}

func newNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// RunM1Call audits a mutating module 1 call in the order of the comment at the top of this file and makes it. The errors:
//
//   - ErrNotAdmin: the administrator is disabled (the call was NOT made); ErrNoSession: the session was revoked (the call was NOT made).
//   - ErrReasonRequired / a ValidationError: the arguments are wrong (the call was NOT made).
//   - ErrAuditUnavailable: the request row could not be written (the call was NOT made).
//   - otherwise the call's own error, after the second row was written (when it could be).
//
// The context of the second row outlives the caller's cancellation (a client that hangs up mid-call must not leave the call unrecorded), bounded by ten seconds.
func RunM1Call(ctx context.Context, w M1RowWriter, adminID string, c M1Call, call M1CallFunc) (M1Run, error) {
	if call == nil {
		return M1Run{}, errors.New("admin: RunM1Call needs a call")
	}
	if err := c.validate(); err != nil {
		return M1Run{}, err
	}
	c.Details = cloneDetails(c.Details) // both rows are built from one copy: what the caller does to its own map afterwards changes neither
	for _, k := range m1Reserved {
		delete(c.Details, k)
	}
	nonce, err := newNonce()
	if err != nil {
		return M1Run{}, ErrAuditUnavailable
	}
	requested, err := c.row(OutcomeRequested, map[string]any{"intent": nonce}, "")
	if err != nil {
		return M1Run{}, ErrAuditUnavailable
	}
	id, err := w.WriteIntent(ctx, adminID, requested, nonce)
	switch {
	case errors.Is(err, ErrNotAdmin), errors.Is(err, ErrNoSession):
		return M1Run{}, err
	case err != nil || id <= 0:
		return M1Run{}, fmt.Errorf("%w: the request row was not written", ErrAuditUnavailable)
	}
	key := M1IdempotencyKey(id, nonce)
	run := M1Run{RequestID: id, IdempotencyKey: key}
	run.Called = true // the call is about to be made: from here on the "requested" row stands for it, whatever happens

	octx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	finished := false
	defer func() {
		if !finished { // the call panicked: say so, then let the panic go on
			if failed, err := c.row(OutcomeFailed, map[string]any{"intent": nonce, "intent_id": id, "idempotency_key": key}, "failed"); err == nil {
				_ = w.WriteRow(octx, adminID, failed)
			}
		}
	}()
	done, callErr := call(ctx, key)
	finished = true

	outcome, reason := done.Outcome, ""
	if outcome != OutcomeUnchanged {
		outcome = OutcomeDone
	}
	if callErr != nil {
		outcome, reason = OutcomeFailed, closedReasonOf(callErr)
		var nc NoChange
		if errors.As(callErr, &nc) && nc.NoChange() {
			outcome = OutcomeUnchanged
		}
	}
	extra := map[string]any{}
	for k, v := range done.Details {
		extra[k] = v
	}
	extra["intent"], extra["intent_id"], extra["idempotency_key"] = nonce, id, key
	second, err := c.row(outcome, extra, reason)
	if err != nil { // the details do not fit: say so with the bare facts, so the outcome is not lost
		second, err = c.row(outcome, map[string]any{"intent": nonce, "intent_id": id, "idempotency_key": key, "details_dropped": true}, reason)
	}
	if err != nil {
		return run, callErr
	}
	if werr := w.WriteRow(octx, adminID, second); werr == nil {
		run.OutcomeRecorded = true
	}
	return run, callErr
}
