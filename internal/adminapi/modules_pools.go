package adminapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
)

// Module 2's pools. Module 3 has none. The one write the console makes is the pool's `enabled` switch (module 2's PATCH /v1/admin/pools/{id} with {enabled} and nothing else): the name, the routing
// strategy and the fallback chain are not the console's to change.

// poolOps resolves module 2's operator client for the pool routes.
func (a *API) poolOps(w http.ResponseWriter, r *http.Request) (*modops.Ops, bool) {
	if a.deps.Modules == nil {
		a.fail(w, r, &modops.Error{Module: modclient.M2, Reason: modops.ReasonUnconfigured})
		return nil, false
	}
	ops, err := a.deps.Modules.Ops(modclient.M2)
	if err != nil {
		a.fail(w, r, err)
		return nil, false
	}
	return ops, true
}

// poolList answers GET /v1/admin/modules/m2/pools?kind=&owner_user_id=&enabled=&cursor=&limit=.
func (a *API) poolList(w http.ResponseWriter, r *http.Request, _ principal) {
	ops, ok := a.poolOps(w, r)
	if !ok {
		return
	}
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	f := modops.PoolFilter{Kind: q.Get("kind"), OwnerUserID: q.Get("owner_user_id")}
	if f.Enabled, ok = a.modFlag(w, r, q, "enabled"); !ok {
		return
	}
	page, err := ops.ListPools(r.Context(), f, cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

type poolEnabledBody struct {
	// Enabled is a pointer so that a body without it is a validation error, not a switch to false.
	Enabled *bool  `json:"enabled"`
	Reason  string `json:"reason"`
}

// poolEnabled answers POST /v1/admin/modules/m2/pools/{id}/enabled with {enabled, reason}: the pool is read, the request is recorded, the module switches it, and the pool is read AGAIN before the
// answer says it took effect (a switch whose read back disagrees is a `module_failed` that says so in the audit row: verified false).
func (a *API) poolEnabled(w http.ResponseWriter, r *http.Request, p principal) {
	ops, ok := a.poolOps(w, r)
	if !ok {
		return
	}
	id, valid := modops.NormalizeID(r.PathValue("id"))
	if !valid {
		a.reply(w, r, codeNotFound)
		return
	}
	var req poolEnabledBody
	if !a.readJSON(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		a.reply(w, r, codeValidationFailed, "field", "enabled", "why", "required")
		return
	}
	reason, err := admin.CleanReason(req.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	before, err := ops.GetPool(r.Context(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	enabled := *req.Enabled
	c := admin.ModuleCall{
		Module: string(modclient.M2), Action: admin.ActionModulePoolUpdate, Subject: id, Reason: reason,
		Details: map[string]any{"module": string(modclient.M2), "id": id, "verb": "enabled", "old": before.Enabled, "new": enabled},
	}
	var pool modops.Pool
	run, err := a.modStore().RunModuleCall(r.Context(), p.AdminID, c, func(ctx context.Context) (admin.ModuleDone, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moduleCallBudget)
		defer cancel()
		var cerr error
		pool, cerr = ops.SetPoolEnabled(cctx, id, enabled)
		if cerr != nil {
			return admin.ModuleDone{Details: unverifiedDetails(cerr)}, cerr
		}
		return admin.ModuleDone{Details: map[string]any{"verified": true}}, nil
	})
	a.noteOutcome(r, run, c)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pool": pool})
}

// unverifiedDetails is what the "failed" row of a write says when the module acknowledged the write and the read back did not prove it (or could not be made): the module may now hold the new value
// or the old one, and the row must not read as "nothing happened".
func unverifiedDetails(err error) map[string]any {
	var me *modops.Error
	if errors.As(err, &me) && me.Unverified {
		return map[string]any{"verified": false, "acknowledged": true}
	}
	return nil
}
