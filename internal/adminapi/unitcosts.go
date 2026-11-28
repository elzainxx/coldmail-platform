package adminapi

// UNIT COSTS (Phase 7): list, edit and history. Thin handlers.

import (
	"net/http"
	"strings"
)

// GET /v1/admin/unit-costs
func (a *API) listUnitCosts(w http.ResponseWriter, r *http.Request, p principal) {
	units, err := a.ua().UnitCosts(r.Context(), p.AdminID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"units": orEmpty(units)})
}

type unitCostBody struct {
	Cost   *int64 `json:"cost"` // a pointer: a missing cost is told from a zero one, and a fraction or a string does not decode
	Reason string `json:"reason"`
}

// PUT /v1/admin/unit-costs/{unit} {cost, reason}
func (a *API) updateUnitCost(w http.ResponseWriter, r *http.Request, p principal) {
	unit := strings.ToLower(r.PathValue("unit"))
	var body unitCostBody
	if !a.readJSON(w, r, &body) {
		return
	}
	if body.Cost == nil {
		a.reply(w, r, codeValidationFailed, "field", "cost", "why", "required")
		return
	}
	u, err := a.ua().UpdateUnitCost(r.Context(), p.AdminID, unit, *body.Cost, body.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unit": u})
}

// GET /v1/admin/unit-costs/{unit}/history
func (a *API) unitCostHistory(w http.ResponseWriter, r *http.Request, p principal) {
	h, err := a.ua().UnitCostHistory(r.Context(), p.AdminID, strings.ToLower(r.PathValue("unit")))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": orEmpty(h)})
}
