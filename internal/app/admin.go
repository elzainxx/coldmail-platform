package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/gotrue"
	"github.com/coldmail-platform/platform/internal/jobengine"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
)

// The admin console (Phase 7, Docs/admin-api.md). Everything here is wiring: the rules are the store's (internal/admin), the HTTP shape is internal/adminapi's, and a module's operator token
// lives only inside internal/modops and internal/breakglass (never in a response, a log line or an audit row).

// adminSweepEvery is how often the service closes the impersonation windows that ran out and writes their end rows. The user API also closes a stale window when a request carries its header, and
// start, end and current close their own, so the sweep only has to catch a window nobody touched; it is safe in every instance (the SQL function closes a row once).
const adminSweepEvery = time.Minute

// adminBundle is what newAdminAPI builds: the handler set, the module operator clients to close at shutdown and the sweep to run beside the loops.
type adminBundle struct {
	API   *adminapi.API
	Mods  *modops.Admin
	Sweep func(context.Context)
}

// newAdminAPI builds the admin API over the stores of deps. It returns nil (and no error) when the job API's authentication is not configured: the admin routes need the same verifier, and a
// service with no key source serves neither. The login client `gt` may be nil (invitations then answer 503 `invite_unavailable`); the entitlement service and the engine may be nil too (the
// health screen then says so: `loops` is null or lacks the part).
func newAdminAPI(deps apiDeps, cfg config.Config, gt *gotrue.Client, ent *entitlements.Service, eng *jobengine.Engine, log *slog.Logger) (*adminBundle, error) {
	if deps.Auth == nil || deps.Admin == nil {
		log.Info("the admin API is not mounted", "reason", "the job API's authentication is not configured")
		return nil, nil
	}
	mods, err := modops.FromConfigLogged(cfg, nil, log)
	if err != nil {
		return nil, fmt.Errorf("build the module operator clients: %w", err)
	}
	var bg adminapi.BreakGlass
	if cfg.M3URL != "" && cfg.M3AdminToken.Reveal() != "" {
		m3, err := breakglass.NewM3(cfg.M3URL, cfg.M3AdminToken, nil, modclient.FromConfig(cfg))
		if err != nil {
			return nil, fmt.Errorf("build the module 3 break-glass client: %w", err)
		}
		svc, err := breakglass.New(breakglass.Config{Module: m3, Audit: deps.Admin, MFAFresh: cfg.AdminMFAFresh, Log: log})
		if err != nil {
			return nil, fmt.Errorf("build the module 3 break-glass: %w", err)
		}
		bg = svc
	}
	var engine adminapi.EngineProbe // a nil *jobengine.Engine must not become a non-nil interface
	if eng != nil {
		engine = eng
	}
	var entHealth adminapi.EntitlementHealth
	if ent != nil {
		entHealth = ent
	}
	var inviter admin.Inviter
	if gt != nil {
		inviter = gt
	}
	d := adminapi.Deps{
		Verifier: deps.Auth, Resolver: apiResolver(deps.Tenants), Admins: deps.Admin, Store: deps.Admin, Logger: log,
		Inviter: inviter, InviteRedirectURL: cfg.PublicBaseURL,
		ImpersonationTTL: cfg.ImpersonationTTL, EnrolCodeTTL: cfg.AdminEnrolCodeTTL,
		BreakGlass: bg,
		JobMover:   deps.Jobs, ContentRetention: cfg.ContentRetention,
		Modules: mods, Loops: adminapi.NewLoopStatus(adminapi.LoopSources{Entitlements: entHealth, Engine: engine}), StuckAfter: cfg.StuckJobAfter,
		Alerts: deps.Alerts.Sender(), BreakGlassWatch: deps.Alerts.Watch(), // the test alert's engine and the break-glass watch's status (alerts.go); nil interfaces when there is none
		Limits:      deps.Limits.AdminGate(),                                 // the administrator's rate limit and the per-address count of refused requests (Phase 8 B4, security.go)
		SwitchDials: switchDials(cfg, mods), SwitchCache: deps.switchCache(), // the panic and kill switches (Phase 8 B1, switches.go): the modules' dials read live by GET /v1/admin/switches, and the cached reading dropped after a change
	}
	a, err := adminapi.New(d)
	if err != nil {
		return nil, fmt.Errorf("build the admin API: %w", err)
	}
	log.Info("admin API mounted", "routes", len(adminapi.Routes()), "invitations", inviter != nil, "break_glass_client", bg != nil, "m1_operator_api", mods.M1Configured(),
		"impersonation_minutes", int(cfg.ImpersonationTTL/time.Minute), "mfa_fresh_seconds", int(cfg.AdminMFAFresh/time.Second))
	sweep := func(ctx context.Context) {
		t := time.NewTicker(adminSweepEvery)
		defer t.Stop()
		sweepLog := log.With("loop", "admin_sweep") // a loop writes a `loop` attribute and never a request id it does not have (Phase 8 B2)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if closed, skipped, err := deps.Admin.CloseExpired(ctx); err != nil {
					sweepLog.WarnContext(ctx, "closing expired impersonation windows failed", "error", err.Error())
				} else if closed > 0 || skipped > 0 {
					sweepLog.InfoContext(ctx, "closed expired impersonation windows", "closed", closed, "skipped", skipped)
				}
			}
		}
	}
	return &adminBundle{API: a, Mods: mods, Sweep: sweep}, nil
}

// withAdmin adds the admin routes to a mount function (nil allowed): the result mounts both. With no admin API it is the function it was given.
func withAdmin(mount func(*http.ServeMux), a *adminapi.API) func(*http.ServeMux) {
	if a == nil {
		return mount
	}
	return func(mux *http.ServeMux) {
		if mount != nil {
			mount(mux)
		}
		a.Mount(mux)
	}
}
