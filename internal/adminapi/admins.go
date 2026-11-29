package adminapi

// ADMINISTRATOR MANAGEMENT (Phase 8, A2; Docs/phase-8-spec.md, decision 3; Docs/admin-api.md): who the administrators are, making an existing user one (with a one-time enrolment code), issuing a new code to
// one who lost their authenticator (which removes the registered factor and revokes the sessions) and switching one off. The handlers are thin; every rule, the reason, the audit row (in the same transaction) and
// the active-administrator-with-a-live-session check are the store's (internal/admin/admins.go).
//
// THE CODE IS IN ONE ANSWER AND NOWHERE ELSE. A code comes back once, in the body of the answer that made it (`enrolment.code`), with `Cache-Control: no-store` like every admin answer. It is not logged here
// (nothing in this file logs a result), not in an error, and not in the audit row (the store writes ids, counts and an expiry).

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// DefaultEnrolCodeTTL is how long an enrolment code lasts when the API was not told (the dial PLATFORM_ADMIN_ENROL_CODE_MINUTES says; its default is 30 minutes).
const DefaultEnrolCodeTTL = 30 * time.Minute

// AdminManager is what the handlers of this file call. *admin.Store satisfies it; the tests of this package give a fake, so that the HTTP layer (the shapes, the reason, the mapping of errors, the code in
// one answer only) is proved without a database, and the database half is proved by tests/harness against the real store.
type AdminManager interface {
	ListAdmins(ctx context.Context, adminID string) ([]admin.AdminEntry, error)
	CreateAdmin(ctx context.Context, adminID string, req admin.CreateAdminReq, ttl time.Duration) (admin.CreateAdminResult, error)
	IssueEnrolmentCode(ctx context.Context, adminID, targetID, reason string, ttl time.Duration) (admin.IssueResult, error)
	DeactivateAdmin(ctx context.Context, adminID, targetID, reason string) (admin.DeactivateResult, error)
}

var _ AdminManager = (*admin.Store)(nil)

func (a *API) am() AdminManager {
	if a.deps.AdminMgmt != nil {
		return a.deps.AdminMgmt
	}
	return a.store
}

func (a *API) enrolTTL() time.Duration {
	if a.deps.EnrolCodeTTL > 0 {
		return a.deps.EnrolCodeTTL
	}
	return DefaultEnrolCodeTTL
}

func init() { registerMapper(adminsSliceErrors) }

// adminsSliceErrors adds the closed word of a conflict (`own_code`, `own_account`, `not_active`, `already_inactive`, `busy`) to the one code `conflict`, and says that an administrator whose session is not
// live is told to use the second factor (the same answer as an administrator on aal1: nothing tells the two apart).
func adminsSliceErrors(err error) (Mapped, bool) {
	var ce *admin.ConflictError
	switch {
	case errors.As(err, &ce):
		return Mapped{Code: codeConflict, Details: []any{"reason", ce.Reason}}, true
	case errors.Is(err, admin.ErrNoSession):
		return Mapped{Code: codeMFARequired}, true
	}
	return Mapped{}, false
}

// enrolmentBody is the one place a code is written into an answer.
type enrolmentBody struct {
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
}

func enrolmentOf(c admin.IssuedCode) enrolmentBody {
	return enrolmentBody{Code: c.Code, ExpiresAt: c.ExpiresAt.UTC().Format(time.RFC3339)}
}

// GET /v1/admin/admins
func (a *API) listAdmins(w http.ResponseWriter, r *http.Request, p principal) {
	list, err := a.am().ListAdmins(r.Context(), p.AdminID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"admins": orEmpty(list)})
}

type createAdminBody struct {
	UserID      string `json:"user_id"`
	DisplayName string `json:"display_name"`
	Reason      string `json:"reason"`
}

// POST /v1/admin/admins {user_id, display_name?, reason}
func (a *API) createAdmin(w http.ResponseWriter, r *http.Request, p principal) {
	var body createAdminBody
	if !a.readJSON(w, r, &body) {
		return
	}
	res, err := a.am().CreateAdmin(r.Context(), p.AdminID, admin.CreateAdminReq{UserID: body.UserID, DisplayName: body.DisplayName, Reason: body.Reason}, a.enrolTTL())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"admin": res.Admin, "reactivated": res.Reactivated, "enrolment": enrolmentOf(res.Code)})
}

// POST /v1/admin/admins/{id}/enrolment-code {reason}
func (a *API) issueEnrolmentCode(w http.ResponseWriter, r *http.Request, p principal) {
	id, ok := a.pathUserID(w, r)
	if !ok {
		return
	}
	var body reasonBody
	if !a.readJSON(w, r, &body) {
		return
	}
	res, err := a.am().IssueEnrolmentCode(r.Context(), p.AdminID, id, body.Reason, a.enrolTTL())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"admin": res.Admin, "enrolment": enrolmentOf(res.Code), "factors_removed": res.FactorsRemoved, "sessions_revoked": res.SessionsRevoked})
}

// POST /v1/admin/admins/{id}/deactivate {reason}
func (a *API) deactivateAdmin(w http.ResponseWriter, r *http.Request, p principal) {
	id, ok := a.pathUserID(w, r)
	if !ok {
		return
	}
	var body reasonBody
	if !a.readJSON(w, r, &body) {
		return
	}
	res, err := a.am().DeactivateAdmin(r.Context(), p.AdminID, id, body.Reason)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"admin": res.Admin, "sessions_revoked": res.SessionsRevoked})
}
