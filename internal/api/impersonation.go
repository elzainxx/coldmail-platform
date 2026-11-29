package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/coldmail-platform/platform/internal/actor"
	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// VIEWING AS A USER (Phase 7, chunk C7; Docs/phase-7-spec.md, decision 12; Docs/jobs-api.md, "Viewing as a user").
//
// An administrator who opened a read-only impersonation (the admin API, POST /v1/admin/impersonations) sends X-Impersonation: <id> with their OWN Bearer token on the user routes, and the request then acts as the
// TARGET user, read-only. The header is accepted ONLY when every one of these holds, judged on every request and in this order, and any that does not is the same 403 `impersonation_invalid` (one answer, so
// the header tells a caller nothing about which check failed; the reason goes to the log as one word):
//
//  1. the API was given an Impersonation (Deps.Impersonation), and the request carries exactly one such header;
//  2. the bearer token verified and its login resolved to an active user (the unchanged checks that come before: a failure there is the ordinary 401);
//  3. the token's `aal` claim is `aal2` (the administrator's second factor was verified in this session);
//  4. the user is an active administrator (platform.admins, not disabled), read at this request;
//  5. the row named by the header is that administrator's own, open, inside its window BY THE DATABASE'S CLOCK, and its target is still an active user who is no administrator (Impersonation.ResolveImpersonation,
//     one statement that also counts the request);
//  6. the method is GET or HEAD, and, when the route returns the user's content, its audit row is written (below).
//
// Then the request is the target's: principal.UserID is the target and the context carries actor.Info{ReadOnly}, which every store that writes refuses (actor.RequireWritable, the first statement of every
// writing method; a test per store lists them). A second wall stands in front of the handlers: under impersonation any method other than GET and HEAD is `403 impersonation_read_only` before the handler runs. A
// request WITHOUT the header is exactly what it was: the administrator's own bearer without it acts as the administrator as a user, on their own data.
//
// WHAT IS READ IS AUDITED FIRST (decision 11, applied to a view as a user; impersonation_views.go). A GET that returns the user's CONTENT (a job's template or results, the suppression list, module 3's accounts) writes a
// `content_view` audit row (`content.impersonated_view`, once per window, route and target in five minutes) BEFORE the handler runs, and when the row cannot be written the answer is `503 audit_unavailable` and
// no handler code has run. A route that returns metadata writes nothing. The start and the end of the window are audited by the admin API. The answers are `Cache-Control: no-store` like every answer.

// Admins is what the middleware asks of the admin store to know who is an administrator. *admin.Store satisfies it.
type Admins interface {
	Authenticate(ctx context.Context, userID string) (admin.Admin, error)
}

// Impersonation is what the middleware asks for a request that carries the header: the administrator check, the one question about the row and the audit row of a look at the user's content. *admin.Store
// satisfies it. ok is false for every refusal of the header (not the admin's, not open, past its end, an inactive or administrator target); err is a failure of the database, which is not a refusal.
// AuditImpersonatedView returns nil when the look is on record (now, or already within the last five minutes) and an error when it is not, in which case the handler must not run.
type Impersonation interface {
	Admins
	ResolveImpersonation(ctx context.Context, adminID, id string) (userID string, ok bool, err error)
	AuditImpersonatedView(ctx context.Context, adminID string, v admin.ImpersonatedView) error
}

var _ Impersonation = (*admin.Store)(nil)

// The codes of viewing as a user, additive-only like the rest, documented in Docs/jobs-api.md (a test holds the document to this list) and worded in the web copy catalogue.
const (
	// codeImpersonationInvalid: a request carried X-Impersonation and the header is not accepted (the log says why, in one word).
	codeImpersonationInvalid = "impersonation_invalid"
	// codeImpersonationReadOnly: the request would write, and the request acts under an impersonation. It comes from the HTTP backstop and from every store that writes (actor.ErrReadOnly).
	codeImpersonationReadOnly = "impersonation_read_only"
)

func init() {
	messages[codeImpersonationInvalid] = "This view as a user is not available: it has ended, or it is not yours."
	messages[codeImpersonationReadOnly] = "This is a read-only view: nothing can be changed while viewing as a user."
}

// errImpersonationInvalid is the error the middleware answers through classify, so that the one function still decides what a client is told.
var errImpersonationInvalid = errors.New("api: the impersonation header is not accepted")

// classifyImpersonation maps the errors of viewing as a user (a write refused, a header not accepted, an audit row that could not be written). ok is false for any other error.
func classifyImpersonation(err error) (problem, bool) {
	switch {
	case errors.Is(err, actor.ErrReadOnly):
		return problem{status: http.StatusForbidden, code: codeImpersonationReadOnly, expected: true}, true
	case errors.Is(err, errImpersonationInvalid):
		return problem{status: http.StatusForbidden, code: codeImpersonationInvalid, expected: true}, true
	case errors.Is(err, errAuditUnavailable):
		return problem{status: http.StatusServiceUnavailable, code: codeAuditUnavailable, expected: true}, true
	}
	return problem{}, false
}

// headerImpersonation is the request header that names the impersonation to view under.
const headerImpersonation = "X-Impersonation"

// aal2 is the assurance level of a session whose second factor was verified.
const aal2 = "aal2"

// The log words of a refused header: one word each, chosen from the TYPE of the failure, never the header's value.
const (
	whyImpNotConfigured = "impersonation_not_configured"
	whyImpHeader        = "impersonation_header_not_exactly_one"
	whyImpNoMFA         = "impersonation_second_factor_not_verified"
	whyImpNotAdmin      = "impersonation_caller_not_an_administrator"
	whyImpNoSession     = "impersonation_admin_session_not_live"
	whyImpRow           = "impersonation_row_not_valid_for_the_caller"
)

// impersonationRequested is true when the request names an impersonation at all, whatever the value (an empty header is a header, and is refused).
func impersonationRequested(r *http.Request) bool {
	_, present := r.Header[headerImpersonation]
	return present
}

// impersonate judges the header of a request whose bearer token verified (claims) and whose login resolved to the active user t. It answers the refusal itself and reports false, or returns who the request now
// acts as and the context value that makes it read-only.
func (a *API) impersonate(w http.ResponseWriter, r *http.Request, claims auth.Claims, t tenant.Tenant) (principal, actor.Info, bool) {
	refuse := func(why string) (principal, actor.Info, bool) {
		a.log.InfoContext(r.Context(), "impersonation refused", "reason", why, "method", r.Method, "path", r.URL.Path)
		a.fail(w, r, errImpersonationInvalid)
		return principal{}, actor.Info{}, false
	}
	values := r.Header.Values(headerImpersonation)
	switch {
	case a.imp == nil:
		return refuse(whyImpNotConfigured)
	case len(values) != 1:
		return refuse(whyImpHeader)
	case claims.AAL != aal2:
		return refuse(whyImpNoMFA)
	}
	// the administrator's session rides in the context for the admin store (Authenticate, ResolveImpersonation, AuditImpersonatedView ask for its live row): a signed-out administrator's token opens no view as a user
	r = r.WithContext(admin.WithSession(r.Context(), claims.SessionID))
	if _, err := a.imp.Authenticate(r.Context(), t.UserID); err != nil {
		switch {
		case errors.Is(err, admin.ErrNotAdmin):
			return refuse(whyImpNotAdmin)
		case errors.Is(err, admin.ErrNoSession):
			return refuse(whyImpNoSession)
		}
		a.fail(w, r, err) // the database could not be asked: not a refusal of the header
		return principal{}, actor.Info{}, false
	}
	target, ok, err := a.imp.ResolveImpersonation(r.Context(), t.UserID, values[0])
	if err != nil {
		a.fail(w, r, err)
		return principal{}, actor.Info{}, false
	}
	if !ok || target == "" || target == t.UserID || target == tenant.SystemUserID {
		return refuse(whyImpRow)
	}
	// the second wall, in front of every handler: a view as a user reads. (A refused write is counted by the row like any request that passed the header: the count is what the window was asked.)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		a.log.InfoContext(r.Context(), "write refused under impersonation", "method", r.Method, "path", r.URL.Path)
		a.fail(w, r, actor.ErrReadOnly)
		return principal{}, actor.Info{}, false
	}
	// the audit row of a look at the user's content, BEFORE any handler code: a failure here answers 503 and the handler never runs
	impID := strings.ToLower(values[0])
	if !a.auditImpersonatedView(w, r, t.UserID, impID, target) {
		return principal{}, actor.Info{}, false
	}
	return principal{UserID: target}, actor.Info{ReadOnly: true, ImpersonationID: impID, AdminID: t.UserID}, true
}
