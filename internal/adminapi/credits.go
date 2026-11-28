package adminapi

// CREDITS (Phase 7): grant, adjust and the ledger. Thin handlers: the amount, the reason, the idempotency and the audit row are the store's.

import (
	"net/http"

	"github.com/coldmail-platform/platform/internal/admin"
)

// creditBody is the body of a grant and of an adjustment. Amount is a pointer so that a missing amount is told from a zero one, and a number that is not an integer (1.5, 1e3) or a string does not decode.
type creditBody struct {
	Module         string `json:"module"`
	Amount         *int64 `json:"amount"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
}

// credit is POST /v1/admin/users/{id}/credits/grant|adjust.
func (a *API) credit(w http.ResponseWriter, r *http.Request, p principal, grant bool) {
	id, ok := a.pathUserID(w, r)
	if !ok {
		return
	}
	var body creditBody
	if !a.readJSON(w, r, &body) {
		return
	}
	if body.Amount == nil {
		a.reply(w, r, codeValidationFailed, "field", "amount", "why", "required")
		return
	}
	req := admin.CreditReq{UserID: id, Module: body.Module, Amount: *body.Amount, Reason: body.Reason, IdempotencyKey: body.IdempotencyKey}
	var (
		res admin.CreditResult
		err error
	)
	if grant {
		res, err = a.ua().GrantCredits(r.Context(), p.AdminID, req)
	} else {
		res, err = a.ua().AdjustCredits(r.Context(), p.AdminID, req)
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) grantCredits(w http.ResponseWriter, r *http.Request, p principal) {
	a.credit(w, r, p, true)
}
func (a *API) adjustCredits(w http.ResponseWriter, r *http.Request, p principal) {
	a.credit(w, r, p, false)
}

// GET /v1/admin/users/{id}/ledger?module=&cursor=&limit=
func (a *API) userLedger(w http.ResponseWriter, r *http.Request, p principal) {
	id, ok := a.pathUserID(w, r)
	if !ok {
		return
	}
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	entries, next, err := a.ua().Ledger(r.Context(), p.AdminID, id, r.URL.Query().Get("module"), cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": orEmpty(entries), "next_cursor": next})
}
