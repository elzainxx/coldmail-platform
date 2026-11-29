package modops

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/coldmail-platform/platform/internal/modclient"
)

// DefaultHealthBudget is the time one module has to answer all of its health questions: a dead module costs the console this much and no more, whatever the client's own timeout and retries say.
const DefaultHealthBudget = 5 * time.Second

// ModuleHealth is the console's health row of one module: whether the platform can reach it at all, what its anonymous probes say, and (module 2 and 3, with an operator token) the summary its
// operator API gives. Error is the closed reason of the first thing that failed, nil when nothing did.
type ModuleHealth struct {
	Module string `json:"module"`
	// Configured is true when the platform has an address for the module (its anonymous probes can run); AdminConfigured when it also has the module's operator key (PLATFORM_M2_ADMIN_TOKEN,
	// PLATFORM_M3_ADMIN_TOKEN, and for module 1 PLATFORM_M1_OPERATOR_KEY, its operator API of ADR-0026: the row of module 1 carries no summary of the module's own, which it has no route for).
	Configured      bool          `json:"configured"`
	AdminConfigured bool          `json:"admin_configured"`
	Healthz         Healthz       `json:"healthz"`
	Readyz          Readyz        `json:"readyz"`
	Admin           *AdminSummary `json:"admin"`
	Error           *string       `json:"error"`
}

// Healthz is the module's liveness: the process answers.
type Healthz struct {
	OK bool `json:"ok"`
}

// Readyz is the module's readiness: it can work. Checks is the module's own list (db, singleton_lock; module 1: db, pepper, queue), names restricted to plain identifiers.
type Readyz struct {
	Ready  bool            `json:"ready"`
	Checks map[string]bool `json:"checks"`
}

// AdminSummary is the module's own account of itself (GET /v1/admin/health), reduced to counts and a few fixed words.
type AdminSummary struct {
	GeneratedAt      string         `json:"generated_at"`
	WindowSec        int            `json:"window_sec,omitempty"`
	Dispatch         DispatchState  `json:"dispatch"`
	Queue            QueueCounts    `json:"queue"`
	Boxes            BoxCounts      `json:"boxes"`
	Accounts         AccountCounts  `json:"accounts"`
	ActiveConditions []Condition    `json:"active_conditions"`
	ErrorsLastWindow map[string]int `json:"errors_last_window,omitempty"`
}

// DispatchState says whether the module is sending and at which rung of its kill switch (serving, accept_and_defer, refuse_new, stopped).
type DispatchState struct {
	Paused          bool    `json:"paused"`
	Rung            string  `json:"rung,omitempty"`
	SendsLastWindow int     `json:"sends_last_window"`
	SendRatePerMin  float64 `json:"send_rate_per_min"`
}

// QueueCounts are the module's message counts by state.
type QueueCounts struct {
	Queued             int `json:"queued"`
	Assigned           int `json:"assigned"`
	Sending            int `json:"sending"`
	Sent               int `json:"sent"`
	Failed             int `json:"failed"`
	Bounced            int `json:"bounced"`
	Cancelled          int `json:"cancelled"`
	WaitingForCapacity int `json:"waiting_for_capacity"`
}

// BoxCounts are the module's workers (its "boxes") by liveness.
type BoxCounts struct {
	Active                      int  `json:"active"`
	Stale                       int  `json:"stale"`
	Disabled                    int  `json:"disabled"`
	OldestActiveHeartbeatAgeSec *int `json:"oldest_active_heartbeat_age_sec,omitempty"`
}

// AccountCounts are the module's sending accounts by state.
type AccountCounts struct {
	Healthy      int `json:"healthy"`
	Paused       int `json:"paused"`
	Quarantined  int `json:"quarantined"`
	Disabled     int `json:"disabled"`
	AtDailyLimit int `json:"at_daily_limit"`
}

// Condition is one alert the module raised and has not cleared: a fixed condition word, its severity word and since when. The module's own detail text is not passed on.
type Condition struct {
	Condition string `json:"condition"`
	Severity  string `json:"severity,omitempty"`
	Since     string `json:"since,omitempty"`
}

var summaryShape = modclient.Object(
	modclient.Req("generated_at", modclient.Str),
	modclient.Opt("window_sec", modclient.Int),
	modclient.Req("dispatch", modclient.Object(
		modclient.Req("dispatch_paused", modclient.Bool),
		modclient.Opt("dispatch_rung", modclient.Str),
		modclient.Opt("sends_last_window", modclient.Int),
		modclient.Opt("send_rate_per_min", modclient.Num),
	)),
	modclient.Req("queue", modclient.Object(
		modclient.Opt("queued", modclient.Int), modclient.Opt("assigned", modclient.Int), modclient.Opt("sending", modclient.Int), modclient.Opt("sent", modclient.Int),
		modclient.Opt("failed", modclient.Int), modclient.Opt("bounced", modclient.Int), modclient.Opt("cancelled", modclient.Int), modclient.Opt("waiting_for_capacity", modclient.Int),
	)),
	modclient.Req("boxes", modclient.Object(
		modclient.Opt("active", modclient.Int), modclient.Opt("stale", modclient.Int), modclient.Opt("disabled", modclient.Int), modclient.Opt("oldest_active_heartbeat_age_sec", modclient.Int.OrNull()),
	)),
	modclient.Req("accounts", modclient.Object(
		modclient.Opt("healthy", modclient.Int), modclient.Opt("paused", modclient.Int), modclient.Opt("quarantined", modclient.Int), modclient.Opt("disabled", modclient.Int), modclient.Opt("at_daily_limit", modclient.Int),
	)),
	modclient.Opt("active_conditions", modclient.ArrayOf(modclient.Object(
		modclient.Req("condition", modclient.Str), modclient.Opt("severity", modclient.Str), modclient.Opt("since", modclient.Str),
	)).OrNull()),
	modclient.Opt("errors_last_window", modclient.MapOf(modclient.Int).OrNull()),
)

type wireSummary struct {
	GeneratedAt string `json:"generated_at"`
	WindowSec   int    `json:"window_sec"`
	Dispatch    struct {
		Paused          bool    `json:"dispatch_paused"`
		Rung            *string `json:"dispatch_rung"`
		SendsLastWindow int     `json:"sends_last_window"`
		SendRatePerMin  float64 `json:"send_rate_per_min"`
	} `json:"dispatch"`
	Queue            QueueCounts   `json:"queue"`
	Boxes            BoxCounts     `json:"boxes"`
	Accounts         AccountCounts `json:"accounts"`
	ActiveConditions []struct {
		Condition string  `json:"condition"`
		Severity  *string `json:"severity"`
		Since     *string `json:"since"`
	} `json:"active_conditions"`
	ErrorsLastWindow map[string]int `json:"errors_last_window"`
}

// maxCounted bounds the entries of the lists the summary carries (conditions, error classes).
const maxCounted = 50

func (w wireSummary) summary() (*AdminSummary, bool) {
	s := &AdminSummary{
		GeneratedAt: w.GeneratedAt, WindowSec: w.WindowSec,
		Dispatch: DispatchState{Paused: w.Dispatch.Paused, Rung: word(w.Dispatch.Rung), SendsLastWindow: w.Dispatch.SendsLastWindow, SendRatePerMin: w.Dispatch.SendRatePerMin},
		Queue:    w.Queue, Boxes: w.Boxes, Accounts: w.Accounts, ActiveConditions: []Condition{},
	}
	if stamp(&w.GeneratedAt) == "" {
		return nil, false
	}
	for _, c := range w.ActiveConditions {
		if len(s.ActiveConditions) == maxCounted {
			break
		}
		s.ActiveConditions = append(s.ActiveConditions, Condition{Condition: word(&c.Condition), Severity: word(c.Severity), Since: stamp(c.Since)})
	}
	if len(w.ErrorsLastWindow) > 0 {
		s.ErrorsLastWindow = map[string]int{}
		keys := make([]string, 0, len(w.ErrorsLastWindow))
		for k := range w.ErrorsLastWindow {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if len(s.ErrorsLastWindow) == maxCounted {
				break
			}
			if identifier.MatchString(k) {
				s.ErrorsLastWindow[k] = w.ErrorsLastWindow[k]
			}
		}
	}
	return s, true
}

// Summary reads the module's authenticated health summary (GET /v1/admin/health). The module raises its alert webhook on a rising edge of a condition when this route is read, so the answer is
// kept for DefaultSummaryTTL: however often the console asks, the module is asked at most once in that time. Failures are not kept.
func (o *Ops) Summary(ctx context.Context) (*AdminSummary, error) {
	if !o.hasAdmin {
		return nil, newError(o.module, ReasonUnconfigured)
	}
	o.cache.mu.Lock()
	if o.cache.sum != nil && o.ttl > 0 && o.now().Sub(o.cache.at) < o.ttl {
		s := o.cache.sum.clone()
		o.cache.mu.Unlock()
		return s, nil
	}
	o.cache.mu.Unlock()
	resp, e := o.call(ctx, modclient.Request{Route: o.route("health"), Method: http.MethodGet, Path: "/v1/admin/health", Idempotent: true}, false)
	if e != nil {
		return nil, e
	}
	var w wireSummary
	if e := o.decode(resp, &w, summaryShape); e != nil {
		return nil, e
	}
	s, ok := w.summary()
	if !ok {
		return nil, newError(o.module, ReasonFailed)
	}
	o.cache.mu.Lock()
	o.cache.sum, o.cache.at = s, o.now()
	o.cache.mu.Unlock()
	return s.clone(), nil
}

// clone is a copy that shares no slice, map or pointer with s, so what a caller does to its answer cannot change what the next caller is given.
func (s *AdminSummary) clone() *AdminSummary {
	cp := *s
	cp.ActiveConditions = append([]Condition(nil), s.ActiveConditions...)
	if s.ErrorsLastWindow != nil {
		cp.ErrorsLastWindow = make(map[string]int, len(s.ErrorsLastWindow))
		for k, v := range s.ErrorsLastWindow {
			cp.ErrorsLastWindow[k] = v
		}
	}
	if s.Boxes.OldestActiveHeartbeatAgeSec != nil {
		n := *s.Boxes.OldestActiveHeartbeatAgeSec
		cp.Boxes.OldestActiveHeartbeatAgeSec = &n
	}
	return &cp
}

// Health asks the module's anonymous /healthz and /readyz and (with an operator token) its summary, all at once, within budget. It never returns an error: what failed is in the row.
func (o *Ops) Health(ctx context.Context, budget time.Duration) ModuleHealth {
	if budget <= 0 {
		budget = DefaultHealthBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	h := ModuleHealth{Module: string(o.module), Configured: true, AdminConfigured: o.hasAdmin, Readyz: Readyz{Checks: map[string]bool{}}}
	var (
		wg               sync.WaitGroup
		hErr, rErr, aErr error
		ready            *modclient.Readiness
		summary          *AdminSummary
	)
	wg.Go(func() { _, hErr = o.c.Health(ctx) })
	wg.Go(func() { ready, rErr = o.c.Ready(ctx) })
	if o.hasAdmin {
		wg.Go(func() { summary, aErr = o.Summary(ctx) })
	}
	wg.Wait()

	h.Healthz.OK = hErr == nil
	if ready != nil {
		h.Readyz.Ready = ready.Ready
		for name, ok := range ready.Checks {
			if identifier.MatchString(name) && len(h.Readyz.Checks) < maxCounted {
				h.Readyz.Checks[name] = ok
			}
		}
	}
	h.Admin = summary
	// the closed reason of the first thing that failed, in the order the questions are asked (a "not ready" answer is an answer, not a failure: it shows in Readyz)
	for _, err := range []error{hErr, rErr, aErr} {
		if err == nil {
			continue
		}
		var me *Error
		if !errors.As(err, &me) {
			me = translate(o.module, err, false)
		}
		reason := string(me.Reason)
		h.Error = &reason
		break
	}
	return h
}
