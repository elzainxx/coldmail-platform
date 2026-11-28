package adminapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// THE HANDLERS OF READ-ONLY IMPERSONATION (Phase 7, chunk C7). Every rule is the store's (internal/admin impersonation.go): the window is the database's clock, one open window per admin, the target must be
// an active non-admin user, each start and end is audited in the transaction that makes it. These handlers read a body, call the store and write the answer; the length of the window is a dial
// (PLATFORM_IMPERSONATION_MINUTES) that internal/app puts in Deps.ImpersonationTTL.

// defaultImpersonationTTL is the window when the wiring gave none (internal/app always gives the dial's value; the unit tests of this package do not).
const defaultImpersonationTTL = 30 * time.Minute

func init() {
	// ErrImpersonationActive is the store's sentinel for a second start; the code and its message are in errors.go since the foundation
	registerMapper(func(err error) (Mapped, bool) {
		if errors.Is(err, admin.ErrImpersonationActive) {
			return Mapped{Code: codeImpersonating}, true
		}
		return Mapped{}, false
	})
}

func (a *API) impersonationTTL() time.Duration {
	if a.deps.ImpersonationTTL > 0 {
		return a.deps.ImpersonationTTL
	}
	return defaultImpersonationTTL
}

// impersonationView is an impersonation as the API shows it: its id, who is being viewed and when the window ends. The reason is the audit log's and is not repeated.
func impersonationView(im admin.Impersonation) map[string]any {
	return map[string]any{
		"id":         im.ID,
		"user":       map[string]any{"id": im.UserID, "email": im.UserEmail},
		"expires_at": im.ExpiresAt.UTC().Format(time.RFC3339Nano),
	}
}

type startImpersonationBody struct {
	UserID string `json:"user_id"`
	Reason string `json:"reason"`
}

// startImpersonation: POST /v1/admin/impersonations {user_id, reason} -> 201 {impersonation:{id, user:{id,email}, expires_at}}. 409 impersonation_active while one is open, 404 for a user that is not there or
// is not active, 400 validation_failed (field user_id, why is_an_administrator) for an administrator, 400 reason_required.
func (a *API) startImpersonation(w http.ResponseWriter, r *http.Request, p principal) {
	var body startImpersonationBody
	if !a.readJSON(w, r, &body) {
		return
	}
	im, err := a.store.StartImpersonation(r.Context(), p.AdminID, body.UserID, body.Reason, a.impersonationTTL())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"impersonation": impersonationView(im)})
}

// currentImpersonation: GET /v1/admin/impersonations/current -> {impersonation: {...}} or {impersonation: null} (a window past its end is closed first and is not current).
func (a *API) currentImpersonation(w http.ResponseWriter, r *http.Request, p principal) {
	im, err := a.store.CurrentImpersonation(r.Context(), p.AdminID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if im == nil {
		writeJSON(w, http.StatusOK, map[string]any{"impersonation": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"impersonation": impersonationView(*im)})
}

// endImpersonation: POST /v1/admin/impersonations/{id}/end -> {ended: true}. Idempotent; another admin's id and an unknown id are the same 404.
func (a *API) endImpersonation(w http.ResponseWriter, r *http.Request, p principal) {
	if !a.noBody(w, r) {
		return
	}
	if err := a.store.EndImpersonation(r.Context(), p.AdminID, r.PathValue("id")); err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ended": true})
}
