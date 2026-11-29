package adminapi

// modules_m1_ops.go: module 1's operator API in the console (Phase 8, chunk A5; the rows are routes_modules_m1.go, the reference is Docs/admin-api.md, the client is internal/modops M1Ops, the audit order is
// internal/admin RunM1Call). The nodes: the list and one node, the five moves, and the node's own warm-up cap. The dials and module 1's own audit are modules_m1_config.go.
//
// EVERY WRITE, IN THIS ORDER, and why each step is where it is:
//
//  1. module 1 is configured here (an operator key and an address), else 503 `module_unconfigured` (`details.module` `m1`), before anything is read;
//  2. the route's own words are right (the node id, the verb), else 404, and the body is one JSON object of the route's own members, else 400/413/415;
//  3. the administrator's reason is 3 to 500 characters with no control character, and the administrator is someone module 1 can be told about, else 400 `reason_required` / `validation_failed`: nothing is written;
//  4. admin.RunM1Call writes the REQUEST row (so a module that is down still leaves a record), makes the call with the Idempotency-Key that row decides, and writes the OUTCOME row with module 1's own operation id;
//  5. a failure is ONE closed code (internal/modops M1Error): restart_required, invalid_value, already_in_state, module_unavailable, rate_limited, not_found or module_error. Nothing of module 1's words reaches the
//     answer, the log or a row: only its stable `code` (and only in `module_error`).
//
// THE OPERATOR KEY is in internal/modops and nowhere else: this file never sees it, so it cannot print it.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
)

// M1Source is what the module 1 routes ask of the module clients, beside ModuleOps: *modops.Admin satisfies it (a nil pointer answers "unconfigured").
type M1Source interface {
	M1() (*modops.M1Ops, error)
}

var _ M1Source = (*modops.Admin)(nil)

// M1CallStore is what the module 1 write routes ask of the admin store: the audited call. *admin.Store satisfies it.
type M1CallStore interface {
	RunM1Call(ctx context.Context, adminID string, c admin.M1Call, call admin.M1CallFunc) (admin.M1Run, error)
}

var _ M1CallStore = (*admin.Store)(nil)

func (a *API) m1store() M1CallStore {
	if a.deps.M1Store != nil {
		return a.deps.M1Store
	}
	return a.store
}

func init() { registerMapper(mapM1Error) }

// mapM1Error is the ONE place a module 1 operator failure becomes an answer. internal/modops has already reduced whatever module 1 said to one closed code, so nothing of its text is here to leak:
//
//	restart_required     422 restart_required
//	invalid_value        400 invalid_value        (details.field and details.why of the first field module 1 named, plain identifiers)
//	already_in_state     409 already_in_state     (details.field and details.why: the flag, and `conflict`)
//	module_unavailable   503 module_unavailable
//	rate_limited         429 rate_limited
//	not_found            404 not_found
//	module_error         502 module_error         (details.module `m1`; details.module_code, module 1's own stable code, when it sent one; details.reason `unverified` for a write that was
//	                                              acknowledged and not shown to have happened)
func mapM1Error(err error) (Mapped, bool) {
	var e *modops.M1Error
	if !errors.As(err, &e) {
		return Mapped{}, false
	}
	field := func(code string) Mapped {
		m := Mapped{Code: code}
		if len(e.Fields) > 0 {
			m.Details = []any{"field", e.Fields[0].Field, "why", e.Fields[0].Why}
		}
		return m
	}
	switch e.Code {
	case modops.M1CodeRestartRequired:
		return Mapped{Code: codeRestartRequired}, true
	case modops.M1CodeInvalidValue:
		return field(codeInvalidValue), true
	case modops.M1CodeAlreadyInState:
		return field(codeAlreadyInState), true
	case modops.M1CodeModuleUnavailable:
		return Mapped{Code: codeModuleUnavailable}, true
	case modops.M1CodeRateLimited:
		return Mapped{Code: codeRateLimited}, true
	case modops.M1CodeNotFound:
		return Mapped{Code: codeNotFound}, true
	}
	m := Mapped{Code: codeModuleError, Details: []any{"module", "m1"}}
	if e.Unverified {
		m.Details = append(m.Details, "reason", "unverified")
	} else if e.ModuleCode != "" {
		m.Details = append(m.Details, "module_code", e.ModuleCode)
	}
	return m, true
}

// m1ops resolves module 1's operator client. A platform with no address or no operator key for module 1 answers 503 `module_unconfigured`.
func (a *API) m1ops(w http.ResponseWriter, r *http.Request) (*modops.M1Ops, bool) {
	src, _ := a.deps.Modules.(M1Source) // nil, or a ModuleOps that is not a *modops.Admin: nothing is configured
	if src == nil {
		a.fail(w, r, &modops.Error{Module: modclient.M1, Reason: modops.ReasonUnconfigured})
		return nil, false
	}
	ops, err := src.M1()
	if err != nil {
		a.fail(w, r, err)
		return nil, false
	}
	return ops, true
}

// m1identity cleans the administrator's reason and checks that module 1 can be told who acted: the reason is 3 to 500 characters (CleanReason) with no control character (module 1's rule, which CleanReason
// does not share), and the administrator's id is a uuid. A refusal is answered here and nothing has been written.
func (a *API) m1identity(w http.ResponseWriter, r *http.Request, p principal, raw string) (string, modops.M1Actor, bool) {
	reason, err := admin.CleanReason(raw)
	if err != nil {
		a.fail(w, r, err)
		return "", modops.M1Actor{}, false
	}
	who := modops.M1Actor{Name: p.DisplayName, ID: p.AdminID}
	if err := who.CheckIdentity(reason); err != nil {
		a.fail(w, r, err)
		return "", modops.M1Actor{}, false
	}
	return reason, who, true
}

// runM1 audits one module 1 write (admin.RunM1Call) and makes it on a context the administrator's hang-up does not cancel, bounded by moduleCallBudget. It answers the failure itself and reports whether the
// handler may go on.
func (a *API) runM1(w http.ResponseWriter, r *http.Request, p principal, c admin.M1Call, call admin.M1CallFunc) bool {
	run, err := a.m1store().RunM1Call(r.Context(), p.AdminID, c, func(ctx context.Context, key string) (admin.M1Done, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moduleCallBudget)
		defer cancel()
		return call(cctx, key)
	})
	a.noteM1Outcome(r, run, c)
	if err != nil {
		a.fail(w, r, err)
		return false
	}
	return true
}

// noteM1Outcome logs a call whose outcome row could not be written: the call happened and its answer is given, and the "requested" row is all the log holds of it. The line carries the action and the target,
// nothing module 1 said.
func (a *API) noteM1Outcome(r *http.Request, run admin.M1Run, c admin.M1Call) {
	if run.Called && !run.OutcomeRecorded {
		a.log.ErrorContext(r.Context(), "a module 1 call's outcome row could not be written; only its request row stands", "action", c.Action, "target", "m1/"+c.Subject)
	}
}

// m1OperationDetails is what the outcome row says of module 1's own record: its operation id (the join of the two audits), what it did, and the governed state before and after (compact JSON of flags and one
// dial value, never a secret: a dial whose NAME says it is sensitive shows "[set]" for both).
func m1OperationDetails(op modops.M1Operation, sensitiveKey string) map[string]any {
	d := map[string]any{"verified": true, "operation_outcome": op.Outcome, "replayed": op.Replayed}
	if op.ID != nil {
		d["operation_id"] = *op.ID
	}
	if sensitiveKey != "" && admin.SensitiveConfigKey(sensitiveKey) {
		d["before"], d["after"] = "[set]", "[set]"
		return d
	}
	d["before"], d["after"] = op.Before, op.After
	return d
}

// m1FailureDetails is what the outcome row says of a call that failed: whether module 1 acknowledged a write whose effect could not be shown (the module may now hold the new state, the old one or another).
func m1FailureDetails(err error) map[string]any {
	var me *modops.M1Error
	if errors.As(err, &me) && me.Unverified {
		return map[string]any{"verified": false, "acknowledged": true}
	}
	return nil
}

// ---- reads -----------------------------------------------------------------------------------------------------------------------------------------------------------------

// m1NodeList answers GET /v1/admin/modules/m1/nodes: every node module 1 holds or is configured with, from its operator API, `{"items":[node],"next_cursor":""}` (not paged). With `?source=database` it answers the
// legacy read-only view instead (modules_m1.go), which needs no operator key.
func (a *API) m1NodeList(w http.ResponseWriter, r *http.Request, p principal) {
	switch r.URL.Query().Get("source") {
	case "database":
		a.m1NodesFromDatabase(w, r, p)
		return
	case "":
	default:
		a.reply(w, r, codeValidationFailed, "field", "source", "why", "forbidden_value")
		return
	}
	ops, ok := a.m1ops(w, r)
	if !ok {
		return
	}
	nodes, err := ops.Nodes(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nodes, "next_cursor": ""})
}

// m1NodeGet answers GET /v1/admin/modules/m1/nodes/{id}: `{"node":node}`; an id module 1 cannot hold, and one it does not know, are `404 not_found`.
func (a *API) m1NodeGet(w http.ResponseWriter, r *http.Request, _ principal) {
	ops, ok := a.m1ops(w, r)
	if !ok {
		return
	}
	node, err := ops.Node(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node": node})
}

// ---- the moves of a node ---------------------------------------------------------------------------------------------------------------------------------------------------

// m1NodeAction answers POST /v1/admin/modules/m1/nodes/{id}/{drain|undrain|quarantine|unquarantine|reaudit} with {reason}: `{"node":node,"operation":operation}`, the node as module 1 holds it after the move and
// module 1's own record of it. The move is audited (module.m1.node.<verb>) first; a move that is a repeat (the node is already drained, there is no operator quarantine to lift) is `409 already_in_state`
// and its outcome row says `unchanged`; a re-audit while module 1 runs no health watcher is `503 module_unavailable`.
func (a *API) m1NodeAction(w http.ResponseWriter, r *http.Request, p principal) {
	ops, ok := a.m1ops(w, r)
	if !ok {
		return
	}
	verb := r.PathValue("verb")
	id := r.PathValue("id")
	if !modops.ValidM1Action(verb) || !modops.ValidM1NodeID(id) {
		a.reply(w, r, codeNotFound)
		return
	}
	var req moduleReasonBody
	if !a.readJSON(w, r, &req) {
		return
	}
	reason, who, ok := a.m1identity(w, r, p, req.Reason)
	if !ok {
		return
	}
	c := admin.M1Call{Action: admin.M1NodeVerbAction(verb), Subject: id, Reason: reason, Details: map[string]any{"module": "m1", "node": id, "verb": verb}}
	var res modops.M1NodeResult
	if !a.runM1(w, r, p, c, func(ctx context.Context, key string) (admin.M1Done, error) {
		var cerr error
		res, cerr = ops.NodeAction(ctx, id, verb, who, reason, key)
		if cerr != nil {
			return admin.M1Done{Details: m1FailureDetails(cerr)}, cerr
		}
		return admin.M1Done{Details: m1OperationDetails(res.Operation, "")}, nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type m1WarmupCapBody struct {
	// Cap is the node's own daily cap (an integer, 1 to module 1's ceiling) or null to remove it (the node follows the global dial again). Absent is a validation error.
	Cap    json.RawMessage `json:"cap"`
	Reason string          `json:"reason"`
}

// m1WarmupCap answers PUT /v1/admin/modules/m1/nodes/{id}/warmup-cap with {cap, reason}: `{"node":node,"operation":operation}`. A cap of a number sets it (module.m1.node.warmup_cap.set), null removes it
// (module.m1.node.warmup_cap.clear). A number outside 1 to module 1's ceiling is `400 invalid_value` (field `cap`); removing a cap that is not set is `409 already_in_state`.
func (a *API) m1WarmupCap(w http.ResponseWriter, r *http.Request, p principal) {
	ops, ok := a.m1ops(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !modops.ValidM1NodeID(id) {
		a.reply(w, r, codeNotFound)
		return
	}
	var req m1WarmupCapBody
	if !a.readJSON(w, r, &req) {
		return
	}
	raw := strings.TrimSpace(string(req.Cap))
	var capValue *int
	switch {
	case raw == "":
		a.reply(w, r, codeInvalidValue, "field", "cap", "why", "required")
		return
	case raw != "null":
		n, err := strconv.Atoi(raw)
		switch {
		case err != nil:
			a.reply(w, r, codeInvalidValue, "field", "cap", "why", "malformed")
			return
		case n < 1:
			a.reply(w, r, codeInvalidValue, "field", "cap", "why", "out_of_range")
			return
		}
		capValue = &n
	}
	reason, who, ok := a.m1identity(w, r, p, req.Reason)
	if !ok {
		return
	}
	action, verb := admin.ActionM1NodeWarmupCapSet, "set"
	var shown any // the number, or null: the row says what was asked
	if capValue == nil {
		action, verb = admin.ActionM1NodeWarmupCapClear, "clear"
	} else {
		shown = *capValue
	}
	c := admin.M1Call{Action: action, Subject: id, Reason: reason, Details: map[string]any{"module": "m1", "node": id, "verb": verb, "cap": shown}}
	var res modops.M1NodeResult
	if !a.runM1(w, r, p, c, func(ctx context.Context, key string) (admin.M1Done, error) {
		var cerr error
		res, cerr = ops.SetWarmupCap(ctx, id, capValue, who, reason, key)
		if cerr != nil {
			return admin.M1Done{Details: m1FailureDetails(cerr)}, cerr
		}
		return admin.M1Done{Details: m1OperationDetails(res.Operation, "")}, nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, res)
}
