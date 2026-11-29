package breakglass

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// THE PROBE: IS MODULE 3'S CREDENTIAL REVEAL ROUTE MOUNTED? (Phase 8, chunk A4; Docs/phase-8-spec.md decision 5.)
//
// Module 3 mounts `POST /v1/admin/accounts/{id}/break-glass` only when it was started with ADMIN_BREAK_GLASS=enabled (ADR-0024 of module 3); with the flag off the route is not registered at all. The platform
// must know which of the two it is, in every instance, without ever asking for a credential and without writing anything. THE SIGNAL, read from module 3's router (services/control/internal/adminapi/
// server.go and method_dispatch.go at the commit the harness builds) and held by module 3's own tests (breakglass_nodb_test.go, TestBreakGlass_RouteExistsOnlyWithTheFlag):
//
//   - Module 3's handler is a Go 1.22 method-and-path mux wrapped in `methodDispatch`, which asks the mux FIRST and the operator key only inside a matched route's handler. So a request whose METHOD is wrong for
//     a route that exists never reaches authentication: it is answered by the wrapper, `405` with module 3's own error envelope (`error.code` `method_not_allowed`) and `Allow: POST`, to anybody.
//   - The same request for a path that is NOT a route (the flag off) is `404` with the envelope code `not_found` and no `Allow`.
//
// So ONE anonymous `GET` of the route answers the question: 405 + `method_not_allowed` is ON, 404 + `not_found` is OFF. It is read-only by construction: it is a GET, it carries NO Authorization header (the
// operator key is not sent; the answer does not need it, and the key is never put on a request that is only a question), no body, and a GET is never routed to the reveal handler, so nothing can be revealed, audited
// or changed by it. Every other answer is UNKNOWN, never off: a refused connection, a timeout, a 5xx, a 401, a 200, a redirect, a body that is not module 3's envelope (a proxy's bare 404 or 405 is not module 3
// saying anything), or an envelope with another code. "Could not tell" is not "off".
//
// WHAT THIS DOES NOT PROVE, said plainly: that the module answering is module 3 and not something that copies its envelope (the platform trusts the address it was given, as it does for every module call), and
// that a route which answers 405 would reveal for an administrator (that is the break-glass service's gates, not the probe's). A module 3 older than the method wrapper answers plain text and reads as unknown.

// ProbePath is what the probe asks. The account id is the all-zero uuid: the route is matched before any id is looked at, and nothing is looked up for a GET.
const ProbePath = "/v1/admin/accounts/00000000-0000-0000-0000-000000000000/break-glass"

// probeTimeout bounds one probe (a stuck module 3 must not hold the watcher past one interval).
const probeTimeout = 10 * time.Second

// State is what the platform knows about module 3's credential reveal route.
type State string

const (
	// StateOn: the route is mounted (module 3 was started with ADMIN_BREAK_GLASS=enabled).
	StateOn State = "on"
	// StateOff: module 3 answered as itself that the route is not there.
	StateOff State = "off"
	// StateUnknown: module 3 could not be asked, or did not answer as module 3 would. NEVER to be read as off.
	StateUnknown State = "unknown"
)

// The words of ProbeResult.Reason for an unknown state (a closed set; the log and nothing else carries them).
const (
	ReasonProbeUnavailable = "unavailable" // not reachable, not ready, rate limited, paused, canceled
	ReasonProbeTimeout     = "timeout"
	ReasonProbeRefused     = "refused" // module 3 answered 400, 401, 403, 409, 410, 413 or 422: it did not answer a GET of a route the way module 3 does
	ReasonProbeContract    = "contract"
	ReasonProbeInternal    = "internal"
)

// ProbeResult is what one probe learned.
type ProbeResult struct {
	State State
	// Reason is one word for an unknown state, "" otherwise.
	Reason string
	// Status is the HTTP status module 3 answered with (0 when there was no answer). For the log only.
	Status int
}

// Prober asks module 3 whether the route is mounted. It never returns an error: what it could not learn is StateUnknown.
type Prober interface {
	Probe(ctx context.Context) ProbeResult
}

// ProberFunc adapts a function (a test's fake) to Prober.
type ProberFunc func(ctx context.Context) ProbeResult

// Probe implements Prober.
func (f ProberFunc) Probe(ctx context.Context) ProbeResult { return f(ctx) }

// Probe is the real prober, over modclient: no redirect is followed, no proxy is used, the answer is read through a size limit and nothing of it reaches an error.
type Probe struct {
	c       *modclient.Client
	timeout time.Duration
}

var _ Prober = (*Probe)(nil)

// NewProbe builds the prober for module 3's control address (PLATFORM_M3_URL). modclient builds every client with a bearer secret, so token is required to construct one (the probe's own requests are
// anonymous and never send it); opts are the usual module dials (modclient.FromConfig(cfg)), whose timeout bounds a probe when it is shorter than ten seconds. Its errors never contain the URL or the key.
func NewProbe(baseURL string, token config.Secret, hc *http.Client, opts modclient.Options) (*Probe, error) {
	c, err := modclient.New(modclient.M3, baseURL, token, hc, opts)
	if err != nil {
		return nil, err
	}
	timeout := probeTimeout
	if opts.Timeout > 0 && opts.Timeout < timeout {
		timeout = opts.Timeout
	}
	return &Probe{c: c, timeout: timeout}, nil
}

// Probe makes the one anonymous GET and reads the answer by the rules at the top of this file.
func (p *Probe) Probe(ctx context.Context) ProbeResult {
	if p == nil || p.c == nil {
		return ProbeResult{State: StateUnknown, Reason: ReasonProbeInternal}
	}
	_, err := p.c.Do(ctx, modclient.Request{
		Module:    modclient.M3,
		Route:     "m3.break_glass.probe",
		Method:    http.MethodGet,
		Path:      ProbePath,
		Anonymous: true, // the operator key is not sent: the answer does not need it
		Timeout:   p.timeout,
		// not Idempotent: a probe that fails is not repeated here, the next one is an interval away
	})
	if err == nil {
		// a 200 to a GET of a POST-only route is not module 3 (a success body could be anything: it is never read)
		return ProbeResult{State: StateUnknown, Reason: ReasonProbeContract, Status: http.StatusOK}
	}
	var me *modclient.Error
	if !errors.As(err, &me) {
		return ProbeResult{State: StateUnknown, Reason: ReasonProbeInternal}
	}
	switch {
	case me.Kind == modclient.NotFound && me.Status == http.StatusNotFound && me.Enveloped && me.Code == "not_found":
		return ProbeResult{State: StateOff, Status: me.Status}
	case me.Kind == modclient.Contract && me.Status == http.StatusMethodNotAllowed && me.Enveloped && me.Code == "method_not_allowed":
		return ProbeResult{State: StateOn, Status: me.Status}
	}
	res := ProbeResult{State: StateUnknown, Status: me.Status}
	switch me.Kind {
	case modclient.Unavailable, modclient.Paused, modclient.RateLimited, modclient.Canceled:
		res.Reason = ReasonProbeUnavailable
	case modclient.Timeout:
		res.Reason = ReasonProbeTimeout
	case modclient.Refused:
		res.Reason = ReasonProbeRefused
	case modclient.Contract, modclient.NotFound, modclient.NotSupported:
		res.Reason = ReasonProbeContract // including a 404 or a 405 that is not module 3's own envelope
	default:
		res.Reason = ReasonProbeInternal
	}
	return res
}
