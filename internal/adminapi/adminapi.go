// Package adminapi is the admin console's HTTP API (Phase 7): every route under /v1/admin/, documented in Docs/admin-api.md and held to that document by a test.
//
// WHO THE CALLER IS. One middleware (auth.go) stands in front of every route: the request must carry exactly one Bearer token, internal/auth verifies it, the login is resolved to an active platform user
// (internal/tenant), and then, in this order: (1) the user must be an active administrator (admin.Store.Authenticate: platform.admins, disabled_at IS NULL), else 403 `forbidden` whatever the token says;
// (2) the token's `aal` claim must be `aal2` (a TOTP factor verified in this session), else 403 `mfa_required`; (3) the token's session (its `session_id` claim) must have a LIVE row in platform.admin_sessions, a
// row the platform wrote when IT verified the administrator's second factor (POST /session/mfa/verify) and that signing out, a new enrolment code or deactivation revokes: a signed-out administrator's token and a
// token whose session the platform never saw (an aal2 token from a factor enrolled at the login service directly) get the same 403 `mfa_required`. A request that fails (1), (2) or (3) reaches no handler and no
// store. Every store method then checks the admin row AND the session again INSIDE ITS OWN TRANSACTION (admin.Store.Tx, from the session this middleware put in the context), so a handler cannot forget it, an admin
// disabled a moment ago is refused at once and so is a session revoked a moment ago.
//
// WHAT IT CALLS. Only internal/admin (and the stores and module clients it names in Deps): every rule is the store's, never this package's. The audit row of an action is written by the store in the
// same transaction as the action; a content view writes its row FIRST (Docs/phase-7-spec.md, decision 11).
//
// ERRORS. The platform envelope (httpapi.WriteError) with the codes of errors.go; a store error is mapped in ONE function (fail); anything unknown is a 500 `internal_error` whose text is logged under the
// request id and never sent. A module's own text is never sent either (`module_failed` with a module name and a closed reason).
//
// ADDING ROUTES. A slice adds its rows to its own file's group (routes_*.go) and its handlers beside them; allRoutes lists the groups. Mount registers each row behind the middleware.
package adminapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth"
	"github.com/coldmail-platform/platform/internal/logging"
	"github.com/coldmail-platform/platform/internal/ratelimit"
	"github.com/coldmail-platform/platform/internal/switches"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// Verifier is what the middleware asks of internal/auth. *auth.Verifier satisfies it.
type Verifier interface {
	Verify(ctx context.Context, bearer string) (auth.Claims, error)
}

// Resolver is what it asks of internal/tenant. *tenant.Resolver satisfies it.
type Resolver interface {
	ByAuthUser(ctx context.Context, authUserID string) (tenant.Tenant, error)
}

// Admins is what it asks of the admin store to know who is an administrator. *admin.Store satisfies it.
type Admins interface {
	Authenticate(ctx context.Context, userID string) (admin.Admin, error)
}

var (
	_ Verifier = (*auth.Verifier)(nil)
	_ Resolver = (*tenant.Resolver)(nil)
	_ Admins   = (*admin.Store)(nil)
)

// Deps are what the admin API is built from. Verifier, Resolver, Admins and Store are required; every other field belongs to a slice and, when nil, makes that slice's routes answer 503
// `module_unconfigured` (or are not mounted, as the slice says), never a panic.
type Deps struct {
	Verifier Verifier
	Resolver Resolver
	Admins   Admins
	Store    *admin.Store
	Logger   *slog.Logger

	// Slices add their own fields below, one comment line each, so that two slices never edit the same line.

	// Inviter sends the invitation of POST /v1/admin/users (the login service's admin route, server side; *gotrue.Client satisfies admin.Inviter). nil: the invite answers 503 `invite_unavailable`.
	Inviter admin.Inviter
	// InviteRedirectURL is the public base URL the invitation link lands on (the web app); "" leaves the login service's own default.
	InviteRedirectURL string
	// UserAdmin is what the users, credits, module 3, unit cost and audit handlers call; nil means Store (the production wiring). Tests give a fake.
	UserAdmin UserAdmin

	// ImpersonationTTL is how long a read-only view as a user lasts (the dial PLATFORM_IMPERSONATION_MINUTES, Config.ImpersonationTTL); 0 means 30 minutes.
	ImpersonationTTL time.Duration

	// M1Nodes is what the legacy module 1 node view calls (`?source=database`: it reads the install function platform.m1_nodes()); nil means Store (the production wiring). Tests give a fake.
	M1Nodes M1NodeSource
	// M1Store is what the module 1 operator routes write their audit rows with (admin.RunM1Call: the request row first, module 1's operation id in the second); nil means Store (the production wiring). Tests give a fake.
	M1Store M1CallStore

	// BreakGlass is the module 3 credential break-glass (*breakglass.Service, built by internal/app over module 3's operator key and the dial PLATFORM_ADMIN_MFA_FRESH_SECONDS); nil: POST /v1/admin/m3/break-glass answers 503 `module_unconfigured`.
	BreakGlass BreakGlass

	// JobViews is what the job monitoring and the three audited content views call; nil means Store (the production wiring). Tests give a fake.
	JobViews JobViews
	// JobMover is the job store (*jobs.Store satisfies admin.JobMover): cancel, pause and resume for a user run through it, in the admin store's transaction. nil (and no JobActing): those three routes answer 503 `module_unconfigured`.
	JobMover admin.JobMover
	// JobActing is what the cancel, pause and resume handlers call; nil means an admin.Acting built over Store and JobMover. Tests give a fake.
	JobActing JobActing
	// ContentRetention is the dial PLATFORM_CONTENT_RETENTION_DAYS as a duration (Config.ContentRetention): the window of GET /v1/admin/jobs/{id}/content ends that long after the job ended. 0: `expires_at` is null.
	ContentRetention time.Duration

	// Modules drives module 2 and 3's operator APIs and asks the three modules' anonymous probes (*modops.Admin, built by internal/app: modops.FromConfig); nil: the module routes answer 503 `module_unconfigured` and the health route shows three unconfigured rows.
	Modules ModuleOps
	// Loops reports the platform's own loops (leader lock, job engine, entitlement sync) for GET /v1/admin/modules/health (NewLoopStatus over the running service and engine); nil: `loops` is null.
	Loops LoopStatus
	// StuckAfter is how long an executing job may make no progress before GET /v1/admin/ops/stuck-jobs lists it (the dial PLATFORM_STUCK_JOB_MINUTES, Config.StuckJobAfter); 0 means DefaultStuckAfter (30 minutes).
	StuckAfter time.Duration
	// ModuleStore is what the module routes write their audit rows with and read the stuck jobs from; nil means Store (the production wiring). Tests give a fake.
	ModuleStore ModuleStore

	// Alerts is the alert engine POST /v1/admin/alerts/test sends its test alert through (*alerts.Webhook, built by internal/app); nil: that route answers 503 `module_unconfigured` (`details.module` `alerts`).
	Alerts AlertSender
	// AlertAudit writes the audit row of a test alert; nil means Store (the production wiring). Tests give a fake.
	AlertAudit AlertAuditor
	// BreakGlassWatch is the break-glass watch whose status GET /v1/admin/me and GET /v1/admin/modules/health report as `break_glass` (*breakglass.Watcher, built by internal/app); nil: the state is `unknown`.
	BreakGlassWatch BreakGlassWatch

	// AdminMgmt is what the administrator-management handlers call (who the administrators are, making one, issuing a new enrolment code, switching one off); nil means Store (the production wiring). Tests give a fake.
	AdminMgmt AdminManager
	// EnrolCodeTTL is how long an enrolment code lasts (the dial PLATFORM_ADMIN_ENROL_CODE_MINUTES, Config.AdminEnrolCodeTTL); 0 means 30 minutes.
	EnrolCodeTTL time.Duration

	// SwitchAdmin is what the panic and kill switch routes call (*admin.Store satisfies it); nil means Store (the production wiring). Tests give a fake.
	SwitchAdmin SwitchAdmin
	// SwitchDials are the three modules' halt dials, read live by GET /v1/admin/switches for the modules something concerns (built by internal/app over the module operator clients); the zero value reads nothing
	// (every module is then "not configured" in that answer).
	SwitchDials switches.Dials
	// SwitchCache is the process's cached reading of the switches (*switches.Store): dropped after a change so that this process sees it at once; nil: nothing to drop.
	SwitchCache SwitchCache

	// Limits is the platform's rate limiter as the admin API uses it (Phase 8 B4: internal/ratelimit, Set.AdminGate): one bucket per administrator once the second factor and the live session were checked, and one per
	// client address for every request that authentication refused, a user who is no administrator included (the over-limit one is answered 429 instead of the 401 or 403). nil limits nothing.
	Limits ratelimit.Gate
}

// API serves the admin routes. It holds nothing that changes after New.
type API struct {
	verifier Verifier
	resolver Resolver
	admins   Admins
	store    *admin.Store
	log      *slog.Logger
	deps     Deps
}

// New builds the API. A missing required dependency is a wiring bug and an error at start-up, never a route that fails later.
func New(d Deps) (*API, error) {
	switch {
	case isNil(d.Verifier):
		return nil, errors.New("adminapi.New: no token verifier")
	case isNil(d.Resolver):
		return nil, errors.New("adminapi.New: no tenant resolver")
	case isNil(d.Admins):
		return nil, errors.New("adminapi.New: no admin authenticator")
	case d.Store == nil:
		return nil, errors.New("adminapi.New: no admin store")
	}
	log := d.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &API{verifier: d.Verifier, resolver: d.Resolver, admins: d.Admins, store: d.Store, log: logging.Contextual(log), deps: d}, nil
}

func isNil(v any) bool {
	if v == nil {
		return true
	}
	switch p := v.(type) {
	case *auth.Verifier:
		return p == nil
	case *tenant.Resolver:
		return p == nil
	case *admin.Store:
		return p == nil
	}
	return false
}

// principal is the administrator a request acts as.
type principal struct {
	AdminID     string // platform.admins.id = public.users.id
	DisplayName string
	AuthUserID  string
	SessionID   string // the token's session_id claim: the session whose live row the store checked ("" is never a principal)
	Claims      auth.Claims
}

// route is one row of the route table: what Mount registers, what Routes returns and what Docs/admin-api.md is checked against.
type route struct {
	method  string
	pattern string // the path, with {id} where an id goes
	handle  func(a *API, w http.ResponseWriter, r *http.Request, p principal)
}

// allRoutes is the whole surface: one group per slice, each in its own file.
func allRoutes() []route {
	var out []route
	for _, g := range [][]route{coreRoutes, usersRoutes, auditRoutes, monitorRoutes, impersonationRoutes, modulesRoutes, modulesM1Routes, breakglassRoutes, adminsRoutes, alertsRoutes, switchesRoutes} {
		out = append(out, g...)
	}
	return out
}

// Routes lists the routes as "METHOD /path", in the order they are registered.
func Routes() []string {
	rs := allRoutes()
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.method + " " + r.pattern
	}
	return out
}

// Mount registers every route on the mux, each behind the authentication middleware. It is httpapi.Deps.Mount.
func (a *API) Mount(mux *http.ServeMux) {
	for _, r := range allRoutes() {
		h := r.handle
		mux.Handle(r.method+" "+r.pattern, a.authenticated(func(w http.ResponseWriter, req *http.Request, p principal) { h(a, w, req, p) }))
	}
}

// coreRoutes: who am I.
var coreRoutes = []route{
	{http.MethodGet, "/v1/admin/me", (*API).me},
}

func (a *API) me(w http.ResponseWriter, _ *http.Request, p principal) {
	writeJSON(w, http.StatusOK, map[string]any{
		"admin": map[string]any{"id": p.AdminID, "display_name": p.DisplayName},
		"aal":   p.Claims.AAL,
		// the break-glass watch's status, for the banner the console shows on every admin page while module 3's credential reveal route is on (additive; alerts.go)
		"break_glass": a.breakGlassView(false),
	})
}
