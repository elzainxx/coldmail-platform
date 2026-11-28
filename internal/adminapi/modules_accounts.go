package adminapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modops"
)

// Module 2 and 3's sending accounts, read and moved through the module's own operator API. A list of the quarantined accounts is the account list with ?quarantined=true. The reads write
// nothing; every move is audited FIRST (admin.RunModuleCall: the "requested" row is committed before the module is called, a second row says what came of it).

// systemUser is module 2's shared-pool owner: an account in a shared pool names it, and it is no person, so an audit row is about no user then.
const systemUser = "00000000-0000-0000-0000-000000000000"

// accountList answers GET /v1/admin/modules/{module}/accounts?user_id=&pool_id=&paused=&quarantined=&disabled=&cursor=&limit=.
func (a *API) accountList(w http.ResponseWriter, r *http.Request, _ principal) {
	ops, _, ok := a.modOps(w, r)
	if !ok {
		return
	}
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	f, ok := a.accountFilter(w, r, q)
	if !ok {
		return
	}
	page, err := ops.ListAccounts(r.Context(), f, cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *API) accountFilter(w http.ResponseWriter, r *http.Request, q url.Values) (modops.AccountFilter, bool) {
	f := modops.AccountFilter{UserID: q.Get("user_id"), PoolID: q.Get("pool_id")}
	var ok bool
	if f.Paused, ok = a.modFlag(w, r, q, "paused"); !ok {
		return f, false
	}
	if f.Quarantined, ok = a.modFlag(w, r, q, "quarantined"); !ok {
		return f, false
	}
	if f.Disabled, ok = a.modFlag(w, r, q, "disabled"); !ok {
		return f, false
	}
	return f, true
}

// accountGet answers GET /v1/admin/modules/{module}/accounts/{id}.
func (a *API) accountGet(w http.ResponseWriter, r *http.Request, _ principal) {
	ops, _, ok := a.modOps(w, r)
	if !ok {
		return
	}
	acc, err := ops.GetAccount(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": acc})
}

// accountEvents answers GET /v1/admin/modules/{module}/accounts/{id}/events: the module's own history of the account.
func (a *API) accountEvents(w http.ResponseWriter, r *http.Request, _ principal) {
	ops, _, ok := a.modOps(w, r)
	if !ok {
		return
	}
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	page, err := ops.AccountEvents(r.Context(), r.PathValue("id"), cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// moduleReasonBody is the body of every mutating module route that has no value of its own: the administrator's reason.
type moduleReasonBody struct {
	Reason string `json:"reason"`
}

// accountAction answers POST /v1/admin/modules/{module}/accounts/{id}/{quarantine|unquarantine|pause|unpause|disable|enable} with {reason}.
//
// The account is read FIRST (a missing account is a 404 before anything is recorded, and the owner and the flags it has are what the audit row names). Then admin.RunModuleCall writes the
// "requested" row and commits it, calls the module and writes the "done" or "failed" row. A move the module says was already made (its 422 conflict on that flag) is a success with `already`: the
// effect is what was asked, and the answer says it changed nothing.
func (a *API) accountAction(w http.ResponseWriter, r *http.Request, p principal) {
	ops, mod, ok := a.modOps(w, r)
	if !ok {
		return
	}
	verb := r.PathValue("verb")
	if !modops.ValidVerb(verb) {
		a.reply(w, r, codeNotFound)
		return
	}
	id, valid := modops.NormalizeID(r.PathValue("id"))
	if !valid {
		a.reply(w, r, codeNotFound)
		return
	}
	var req moduleReasonBody
	if !a.readJSON(w, r, &req) {
		return
	}
	reason, err := admin.CleanReason(req.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	before, err := ops.GetAccount(r.Context(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	c := admin.ModuleCall{
		Module: mod, Action: admin.ModuleAccountAction(verb), Subject: id, Reason: reason,
		Details: map[string]any{"module": mod, "id": id, "verb": verb, "from": modops.FlagsOf(before)},
	}
	if before.UserID != systemUser {
		c.TargetUserID = before.UserID
	}
	var res modops.ActionResult
	run, err := a.modStore().RunModuleCall(r.Context(), p.AdminID, c, func(ctx context.Context) (admin.ModuleDone, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moduleCallBudget)
		defer cancel()
		var cerr error
		res, cerr = ops.AccountAction(cctx, id, verb, reason)
		if cerr != nil {
			return admin.ModuleDone{}, cerr
		}
		return admin.ModuleDone{Details: map[string]any{"to": modops.FlagsOf(res.Account), "already": res.Already}}, nil
	})
	a.noteOutcome(r, run, c)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": res.Account, "already": res.Already})
}

// noteOutcome logs a call whose outcome row could not be written: the call happened and its answer is given, and the "requested" row is all the log holds of it. The line carries the action and the
// module, nothing a module said.
func (a *API) noteOutcome(r *http.Request, run admin.ModuleRun, c admin.ModuleCall) {
	if run.Called && !run.OutcomeRecorded {
		a.log.ErrorContext(r.Context(), "a module call's outcome row could not be written; only its request row stands", "action", c.Action, "target", c.Module+"/"+c.Subject)
	}
}
