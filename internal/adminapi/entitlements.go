package adminapi

// MODULE 3 ENTITLEMENTS (Phase 7): enable (with an optional end date), disable, and the list of wanted against observed. Thin handlers.

import (
	"net/http"
	"time"
)

type m3EnableBody struct {
	Until  *string `json:"until"` // an RFC 3339 instant, or null / absent for no end date
	Reason string  `json:"reason"`
}

// POST /v1/admin/users/{id}/m3/enable {until?, reason}
func (a *API) enableM3(w http.ResponseWriter, r *http.Request, p principal) {
	id, ok := a.pathUserID(w, r)
	if !ok {
		return
	}
	var body m3EnableBody
	if !a.readJSON(w, r, &body) {
		return
	}
	var until *time.Time
	if body.Until != nil {
		t, err := time.Parse(time.RFC3339, *body.Until)
		if err != nil {
			a.reply(w, r, codeValidationFailed, "field", "until", "why", "not_a_time")
			return
		}
		until = &t
	}
	d, err := a.ua().EnableM3(r.Context(), p.AdminID, id, until, body.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"m3": d})
}

// POST /v1/admin/users/{id}/m3/disable {reason}
func (a *API) disableM3(w http.ResponseWriter, r *http.Request, p principal) {
	id, ok := a.pathUserID(w, r)
	if !ok {
		return
	}
	var body reasonBody
	if !a.readJSON(w, r, &body) {
		return
	}
	d, err := a.ua().DisableM3(r.Context(), p.AdminID, id, body.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"m3": d})
}

// GET /v1/admin/m3/sync?only=diverged&cursor=&limit=
func (a *API) m3Sync(w http.ResponseWriter, r *http.Request, p principal) {
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	var diverged bool
	switch r.URL.Query().Get("only") {
	case "":
	case "diverged":
		diverged = true
	default:
		a.reply(w, r, codeValidationFailed, "field", "only", "why", "unknown")
		return
	}
	rows, next, err := a.ua().M3Sync(r.Context(), p.AdminID, diverged, cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": orEmpty(rows), "next_cursor": next})
}
