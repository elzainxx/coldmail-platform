package config

import (
	"fmt"
	"time"
)

// THE SWITCH DIALS (Phase 8, chunk B1; consumer: internal/app's switch wiring: the leader's reconcile loop of internal/switches and the job engine's halted poll; Docs/admin-api.md, "Panic switch and kill
// switches"). The panic switch and the three module kill switches themselves are rows of the database (platform.switches), not dials: they survive restarts and are thrown through the admin API. These two dials
// say how the platform carries a switch out.
const (
	VarSwitchReconcileSeconds     = "PLATFORM_SWITCH_RECONCILE_SECONDS"
	VarSwitchConvergeAlertSeconds = "PLATFORM_SWITCH_CONVERGE_ALERT_SECONDS"
)

// The bounds of the switch dials. The loop passes at least every second (each pass reads one table and, for a module a switch concerns, asks that module's operator API twice) and at most every ten minutes
// (a panic must not wait longer than that to reach a module); a module is alerted for after at least five seconds and at most a day.
const (
	minSwitchReconcileSeconds = 1
	maxSwitchReconcileSeconds = 600
	minSwitchConvergeSeconds  = 5
	maxSwitchConvergeSeconds  = 86400
)

var (
	switchReconcileDoc = fmt.Sprintf("Seconds between two passes of the switch reconcile loop, which the leader runs: it reads the panic switch and the three kill switches from the database and drives each module's own dial to what they ask (module 1: `frontdoor_mode`; modules 2 and 3: `dispatch_mode`; `accept_and_defer` while a switch halts the module, the value the dial held before when it is released), reading every change back, and tries again at the next pass for a module that did not take it, so a module that was down when the switch was thrown is halted as soon as it answers. A module that no switch concerns, and that holds no recorded value to put back, is not touched at all. The job engine also looks again at a job waiting on a halt at this interval, so a released module starts again within it. Integer, %d to %d. Consumed by `internal/app` (`switches.ReconcilerConfig.Every`, `jobengine.Config.HaltedPoll`).", minSwitchReconcileSeconds, maxSwitchReconcileSeconds)
	switchConvergeDoc  = fmt.Sprintf("Seconds a module may stay away from what the switches ask (its dial does not read back as halting new work, or as the value it held before after a release) before the critical alert `switch_not_converged` is raised for it (key `switch_not_converged:<module>`, repeated once per `PLATFORM_ALERT_DEDUPE_MINUTES` while it lasts). The loop keeps trying whatever this says; the alert only tells you. Integer, %d to %d. Consumed by `internal/app` (`switches.ReconcilerConfig.AlertAfter`).", minSwitchConvergeSeconds, maxSwitchConvergeSeconds)
)

// switchVars are the Vars() entries of these dials, in documentation order.
func switchVars() []Var {
	return []Var{
		{Name: VarSwitchReconcileSeconds, Default: "5", Doc: switchReconcileDoc},
		{Name: VarSwitchConvergeAlertSeconds, Default: "60", Doc: switchConvergeDoc},
	}
}

// loadSwitches reads one of the dials above into c. It reports false when the value was refused (the reason is recorded through fail, and never holds the value).
func (c *Config) loadSwitches(name, raw string, intIn func(name, raw string, lo, hi int) (int, bool)) bool {
	switch name {
	case VarSwitchReconcileSeconds:
		n, ok := intIn(name, raw, minSwitchReconcileSeconds, maxSwitchReconcileSeconds)
		if !ok {
			return false
		}
		c.SwitchReconcile = time.Duration(n) * time.Second
	case VarSwitchConvergeAlertSeconds:
		n, ok := intIn(name, raw, minSwitchConvergeSeconds, maxSwitchConvergeSeconds)
		if !ok {
			return false
		}
		c.SwitchConvergeAlert = time.Duration(n) * time.Second
	}
	return true
}
