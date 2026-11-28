package modops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// Settings builds an Admin. A module is CONFIGURED when its URL is set; its operator API is usable only when its operator token is set too (module 1 has no operator API, so its token field does
// not exist).
type Settings struct {
	M1URL, M2URL, M3URL string
	// M2Token and M3Token are the modules' operator keys (PLATFORM_M2_ADMIN_TOKEN, PLATFORM_M3_ADMIN_TOKEN): a different credential from each module's service token.
	M2Token, M3Token config.Secret
	// HTTPClient is the transport (copied by modclient, which never follows a redirect); nil gets a fresh one with no proxy.
	HTTPClient *http.Client
	// Options are modclient's dials (timeout, retries, backoff); modclient.FromConfig(cfg) builds them.
	Options modclient.Options
	// HealthBudget is the time one module has to answer its health questions; 0 means DefaultHealthBudget.
	HealthBudget time.Duration
	// SummaryTTL is how long a module's authenticated health summary is kept; 0 means DefaultSummaryTTL, negative means never (tests).
	SummaryTTL time.Duration
	// Now is the clock of the summary cache; nil means time.Now.
	Now func() time.Time
}

// placeholderToken is what a client of a module whose operator token is not set is built with: modclient insists on a non-empty bearer secret, and the only calls such a client makes are the
// anonymous probes, which send no Authorization header at all (Request.Anonymous). Operator calls are refused before it is reached (Admin.Ops answers ReasonUnconfigured).
const placeholderToken = "anonymous-probe-only"

// Admin holds the operator clients of the modules. The zero value and a nil *Admin are valid and have no module configured.
type Admin struct {
	ops    map[modclient.Module]*Ops
	budget time.Duration
}

// Format, String, GoString and LogValue render an Admin without its clients (see Ops.Format).
func (a Admin) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, a.String()) }
func (a Admin) String() string {
	return "modops.Admin{modules: " + strconv.Itoa(len(a.ops)) + ", tokens: [redacted]}"
}
func (a Admin) GoString() string     { return a.String() }
func (a Admin) LogValue() slog.Value { return slog.StringValue(a.String()) }

// New builds the clients. A URL or token that cannot be used is an error at start-up (naming only the module), never a route that fails later.
func New(s Settings) (*Admin, error) {
	ttl := s.SummaryTTL
	switch {
	case ttl == 0:
		ttl = DefaultSummaryTTL
	case ttl < 0:
		ttl = 0
	}
	now := s.Now
	if now == nil {
		now = time.Now
	}
	a := &Admin{ops: map[modclient.Module]*Ops{}, budget: s.HealthBudget}
	for _, m := range []struct {
		module modclient.Module
		url    string
		token  config.Secret
		admin  bool
	}{
		{modclient.M1, s.M1URL, "", false},
		{modclient.M2, s.M2URL, s.M2Token, true},
		{modclient.M3, s.M3URL, s.M3Token, true},
	} {
		if m.url == "" {
			continue
		}
		token, hasAdmin := m.token, m.admin && m.token.Reveal() != ""
		if !hasAdmin {
			token = config.Secret(placeholderToken)
		}
		c, err := modclient.New(m.module, m.url, token, s.HTTPClient, s.Options)
		if err != nil {
			return nil, errors.New("modops: the " + string(m.module) + " address or operator token cannot be used")
		}
		a.ops[m.module] = &Ops{module: m.module, c: c, hasAdmin: hasAdmin, ttl: ttl, now: now, cache: &summaryCache{}}
	}
	return a, nil
}

// FromConfig builds an Admin from the platform's configuration: module 1's address (anonymous probes only), module 2's address with PLATFORM_M2_ADMIN_TOKEN, module 3's address with
// PLATFORM_M3_ADMIN_TOKEN, and modclient's dials. hc may be nil.
func FromConfig(cfg config.Config, hc *http.Client) (*Admin, error) {
	return New(Settings{
		M1URL: cfg.M1URL, M2URL: cfg.M2URL, M3URL: cfg.M3URL,
		M2Token: cfg.M2AdminToken, M3Token: cfg.M3AdminToken,
		HTTPClient: hc, Options: modclient.FromConfig(cfg),
	})
}

// Ops returns the operator client of module 2 or module 3. ReasonUnconfigured when the platform has no address or no operator token for it; ReasonNotFound for any other module name (module 1 has
// no operator API).
func (a *Admin) Ops(m modclient.Module) (*Ops, error) {
	if m != modclient.M2 && m != modclient.M3 {
		return nil, newError(m, ReasonNotFound)
	}
	if a == nil || a.ops[m] == nil || !a.ops[m].hasAdmin {
		return nil, newError(m, ReasonUnconfigured)
	}
	return a.ops[m], nil
}

// Configured reports whether the operator API of module 2 or 3 is usable here.
func (a *Admin) Configured(m modclient.Module) bool {
	_, err := a.Ops(m)
	return err == nil
}

// Health answers the health row of each module (m1, m2, m3, in that order), the three asked at once, each within its own budget: a module that does not answer costs the whole answer no more than
// that budget. It returns no error: a module that could not be asked is a row whose Error says why.
func (a *Admin) Health(ctx context.Context) []ModuleHealth {
	order := []modclient.Module{modclient.M1, modclient.M2, modclient.M3}
	out := make([]ModuleHealth, len(order))
	var wg sync.WaitGroup
	for i, m := range order {
		var o *Ops
		budget := time.Duration(0)
		if a != nil {
			o, budget = a.ops[m], a.budget
		}
		if o == nil {
			reason := string(ReasonUnconfigured)
			out[i] = ModuleHealth{Module: string(m), Readyz: Readyz{Checks: map[string]bool{}}, Error: &reason}
			continue
		}
		wg.Go(func() { out[i] = o.Health(ctx, budget) })
	}
	wg.Wait()
	return out
}

// Close closes the idle connections of every client.
func (a *Admin) Close() {
	if a == nil {
		return
	}
	for _, o := range a.ops {
		o.c.CloseIdleConnections()
	}
}
