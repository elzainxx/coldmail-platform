package adminapi

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
)

// The module operations of the console (chunk C8): the health of the three modules and of the platform's own loops, the stuck jobs, and module 2 and 3's accounts, pools and config dials. The
// operator tokens of the modules live in internal/modops and never reach this package; a module's failure is one closed word (modules_errors.go).

// DefaultStuckAfter is how long an executing job may make no progress before the stuck-jobs list shows it, when Deps.StuckAfter is zero (the default of PLATFORM_STUCK_JOB_MINUTES).
const DefaultStuckAfter = 30 * time.Minute

// moduleCallBudget bounds one mutating module call from the moment it starts: it is made on a context that the administrator's hang-up does not cancel (a half-known state is worse than a call
// that finishes), so it needs a limit of its own, above the module client's own attempts.
const moduleCallBudget = 90 * time.Second

// ModuleOps is what the module routes ask of the module clients. *modops.Admin satisfies it, and its zero value and a nil pointer are valid (nothing configured).
type ModuleOps interface {
	// Ops returns the operator client of module 2 or 3; an *modops.Error with ReasonUnconfigured when it has no address or no operator token.
	Ops(m modclient.Module) (*modops.Ops, error)
	// Health asks the three modules' anonymous probes (and the operator summaries) at once.
	Health(ctx context.Context) []modops.ModuleHealth
}

var _ ModuleOps = (*modops.Admin)(nil)

// ModuleStore is what the module routes ask of the admin store: the audited call of a mutating module operation, and the stuck-jobs read. *admin.Store satisfies it.
type ModuleStore interface {
	RunModuleCall(ctx context.Context, adminID string, c admin.ModuleCall, call admin.ModuleCallFunc) (admin.ModuleRun, error)
	StuckJobs(ctx context.Context, adminID string, after time.Duration, cursor string, limit int) ([]admin.StuckJob, string, error)
}

var _ ModuleStore = (*admin.Store)(nil)

// modStore is the store the module routes call: Deps.ModuleStore when a test gave one, else the admin store.
func (a *API) modStore() ModuleStore {
	if a.deps.ModuleStore != nil {
		return a.deps.ModuleStore
	}
	return a.store
}

// modOps resolves {module} of a route (m2 or m3; anything else is a 404, module 1 having no operator API) to its operator client. A module that is not configured answers 503
// `module_unconfigured`.
func (a *API) modOps(w http.ResponseWriter, r *http.Request) (*modops.Ops, string, bool) {
	m := modclient.Module(r.PathValue("module"))
	if m != modclient.M2 && m != modclient.M3 {
		a.reply(w, r, codeNotFound)
		return nil, "", false
	}
	if a.deps.Modules == nil {
		a.fail(w, r, &modops.Error{Module: m, Reason: modops.ReasonUnconfigured})
		return nil, "", false
	}
	ops, err := a.deps.Modules.Ops(m)
	if err != nil {
		a.fail(w, r, err)
		return nil, "", false
	}
	return ops, string(m), true
}

// modFlag reads an optional boolean filter of the query: absent is nil, "true" and "false" are themselves, anything else is a 400 naming the field.
func (a *API) modFlag(w http.ResponseWriter, r *http.Request, q url.Values, name string) (*bool, bool) {
	switch v := q.Get(name); v {
	case "":
		return nil, true
	case "true", "false":
		b := v == "true"
		return &b, true
	}
	a.reply(w, r, codeValidationFailed, "field", name, "why", "malformed")
	return nil, false
}
