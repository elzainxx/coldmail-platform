package adminapi

// USERS (Phase 7): the list, the detail, the invitation, and switching a user off and on. The handlers are thin (decode, call the store, encode): every rule, the reason, the audit row and the active-admin check
// are the store's (internal/admin). The shapes are the contract of Docs/phase-7-spec.md and Docs/admin-api.md.

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// UserAdmin is what the handlers of the users, credits, module 3, unit cost and audit slice call. *admin.Store satisfies it; the tests of this package give a fake, so that the HTTP layer (validation, the shapes,
// paging, the mapping of errors) is proved without a database, and the database half is proved by tests/harness against the real store.
type UserAdmin interface {
	ListUsers(ctx context.Context, adminID, q, cursor string, limit int) ([]admin.User, string, error)
	GetUser(ctx context.Context, adminID, userID string) (admin.UserDetail, error)
	InviteUser(ctx context.Context, adminID string, req admin.InviteReq, inv admin.Inviter) (admin.User, error)
	SetUserActive(ctx context.Context, adminID, userID string, active bool, reason string) (admin.User, error)

	GrantCredits(ctx context.Context, adminID string, req admin.CreditReq) (admin.CreditResult, error)
	AdjustCredits(ctx context.Context, adminID string, req admin.CreditReq) (admin.CreditResult, error)
	Ledger(ctx context.Context, adminID, userID, module, cursor string, limit int) ([]admin.LedgerEntry, string, error)

	EnableM3(ctx context.Context, adminID, userID string, until *time.Time, reason string) (admin.M3Detail, error)
	DisableM3(ctx context.Context, adminID, userID, reason string) (admin.M3Detail, error)
	M3Sync(ctx context.Context, adminID string, onlyDiverged bool, cursor string, limit int) ([]admin.M3SyncRow, string, error)

	UnitCosts(ctx context.Context, adminID string) ([]admin.UnitCost, error)
	UpdateUnitCost(ctx context.Context, adminID, unit string, cost int64, reason string) (admin.UnitCost, error)
	UnitCostHistory(ctx context.Context, adminID, unit string) ([]admin.UnitCostChange, error)

	SearchAudit(ctx context.Context, adminID string, f admin.AuditFilter, cursor string, limit int) ([]admin.AuditEntry, string, error)
	ExportAudit(ctx context.Context, adminID string, f admin.AuditFilter, fn func(admin.AuditEntry) error) error
}

var _ UserAdmin = (*admin.Store)(nil)

// ua is the store of this slice's handlers.
func (a *API) ua() UserAdmin {
	if a.deps.UserAdmin != nil {
		return a.deps.UserAdmin
	}
	return a.store
}

var uuidInPath = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// pathUserID reads {id}. Anything that is not a uuid is a 404, as an id nobody has is: the answer says nothing about what ids look like.
func (a *API) pathUserID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := strings.ToLower(r.PathValue("id"))
	if !uuidInPath.MatchString(id) {
		a.reply(w, r, codeNotFound)
		return "", false
	}
	return id, true
}

// reasonBody is the body of the routes that take a reason and nothing else.
type reasonBody struct {
	Reason string `json:"reason"`
}

// orEmpty makes a nil slice an empty one: a list is `[]` on the wire, never null.
func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// GET /v1/admin/users?q=&cursor=&limit=
func (a *API) listUsers(w http.ResponseWriter, r *http.Request, p principal) {
	cursor, limit, ok := a.pageParams(w, r)
	if !ok {
		return
	}
	users, next, err := a.ua().ListUsers(r.Context(), p.AdminID, r.URL.Query().Get("q"), cursor, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": orEmpty(users), "next_cursor": next})
}

// GET /v1/admin/users/{id}
func (a *API) getUser(w http.ResponseWriter, r *http.Request, p principal) {
	id, ok := a.pathUserID(w, r)
	if !ok {
		return
	}
	d, err := a.ua().GetUser(r.Context(), p.AdminID, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	d.RecentJobs = orEmpty(d.RecentJobs)
	writeJSON(w, http.StatusOK, d)
}

type inviteBody struct {
	Email  string `json:"email"`
	Reason string `json:"reason"`
}

// POST /v1/admin/users {email, reason}
func (a *API) inviteUser(w http.ResponseWriter, r *http.Request, p principal) {
	var body inviteBody
	if !a.readJSON(w, r, &body) {
		return
	}
	u, err := a.ua().InviteUser(r.Context(), p.AdminID, admin.InviteReq{Email: body.Email, Reason: body.Reason, RedirectURL: a.deps.InviteRedirectURL}, a.deps.Inviter)
	if err != nil {
		var inc *admin.InviteIncompleteError
		if errors.As(err, &inc) {
			// the one case where an action half-happened: the login exists, the platform's row does not. The operator needs the login id and the request id; the cause is a word, never the text of an error.
			a.log.ErrorContext(r.Context(), "invitation sent but the platform user row was not saved: the login is orphaned", "auth_user_id", inc.AuthUserID, "cause", inviteCause(inc.Cause))
		}
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": u})
}

// inviteCause is a closed word for why the row was not saved.
func inviteCause(err error) string {
	switch {
	case errors.Is(err, admin.ErrAuditUnavailable):
		return "audit_unavailable"
	case errors.Is(err, admin.ErrNotAdmin):
		return "admin_no_longer_active"
	}
	return "database"
}

// POST /v1/admin/users/{id}/disable|enable {reason}
func (a *API) setActive(active bool) func(w http.ResponseWriter, r *http.Request, p principal) {
	return func(w http.ResponseWriter, r *http.Request, p principal) {
		id, ok := a.pathUserID(w, r)
		if !ok {
			return
		}
		var body reasonBody
		if !a.readJSON(w, r, &body) {
			return
		}
		u, err := a.ua().SetUserActive(r.Context(), p.AdminID, id, active, body.Reason)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"user": u})
	}
}

func (a *API) disableUser(w http.ResponseWriter, r *http.Request, p principal) {
	a.setActive(false)(w, r, p)
}

func (a *API) enableUser(w http.ResponseWriter, r *http.Request, p principal) {
	a.setActive(true)(w, r, p)
}
