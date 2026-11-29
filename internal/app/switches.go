package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/jobs"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
	"github.com/coldmail-platform/platform/internal/switches"
)

// THE PANIC SWITCH AND THE KILL SWITCHES IN THE SERVICE (Phase 8, chunk B1; internal/switches; Docs/admin-api.md, "Panic switch and kill switches"). What is wired here:
//
//	the STORE (apiDeps.Switches, built with the job store in apiDeps.build): the one cached reading of the four switches, handed to the job store (a confirm or a resume of a job of a halted module is refused), to
//	the job engine (it feeds a halted module nothing), to the user API (`halted` on GET /v1/me) and to the admin API (it drops the cache after a change);
//	the DIALS: each module's halt dial behind its operator API, built from the module addresses of the configuration (a module with no address has no dial: there is nothing of it to halt);
//	the RECONCILE LOOP: the leader's loop that drives the dials to what the switches ask (switches.Reconciler), run beside the job engine, under the same election and stopped with it, before the
//	entitlement loops give the leader lock back.

// switchDials are the three modules' halt dials. A module with no address in the configuration has none.
func switchDials(cfg config.Config, mods *modops.Admin) switches.Dials {
	var d switches.Dials
	if cfg.M1URL != "" {
		d.M1 = switches.NewM1Dial(mods)
	}
	if cfg.M2URL != "" {
		d.M2 = switches.NewOpsDial(mods, modclient.M2)
	}
	if cfg.M3URL != "" {
		d.M3 = switches.NewOpsDial(mods, modclient.M3)
	}
	return d
}

// halter is the job store's and the engine's view of the switches: nil (a nil INTERFACE, never a typed nil pointer) when this process built none.
func (d apiDeps) halter() jobs.Halter {
	if d.Switches == nil {
		return nil
	}
	return d.Switches
}

// newSwitchReconciler builds the reconcile loop over the process's switch store, the module operator clients (mods: the admin API's when it is mounted, else one of its own, which close returns for the caller to
// close at shutdown) and the process's one notifier. It returns nil with no error when there is no election (a service built with none: tests) or no switch store.
func newSwitchReconciler(cfg config.Config, deps apiDeps, leader *entitlements.Leader, mods *modops.Admin, log *slog.Logger) (rec *switches.Reconciler, closeMods func(), err error) {
	if leader == nil || deps.Switches == nil {
		return nil, func() {}, nil
	}
	closeMods = func() {}
	if mods == nil {
		if mods, err = modops.FromConfig(cfg, nil); err != nil {
			return nil, closeMods, fmt.Errorf("build the module operator clients of the switch reconcile loop: %w", err)
		}
		closeMods = mods.Close
	}
	dials := switchDials(cfg, mods)
	rec, err = switches.NewReconciler(switches.ReconcilerConfig{
		Store:      deps.Switches,
		Dials:      dials,
		Gate:       leader,
		Alerts:     deps.Alerts.Notifier(),
		Every:      cfg.SwitchReconcile,
		AlertAfter: cfg.SwitchConvergeAlert,
		Log:        log.With("loop", "switches"),
	})
	if err != nil {
		closeMods()
		return nil, func() {}, fmt.Errorf("build the switch reconcile loop: %w", err)
	}
	log.Info("the switch reconcile loop is built", "m1_dial", dials.M1 != nil, "m2_dial", dials.M2 != nil, "m3_dial", dials.M3 != nil,
		"every", cfg.SwitchReconcile.String(), "alert_after", cfg.SwitchConvergeAlert.String())
	return rec, closeMods, nil
}

// combineLoops makes one runner of the leader-gated loops that stop first (the job engine and the switch reconcile loop): both run until the context ends and Run returns when both have. With one it is that
// one, with none it is nil (a nil INTERFACE: runLoops starts nothing for it).
func combineLoops(loops ...loopRunner) loopRunner {
	var live []loopRunner
	for _, l := range loops {
		if l != nil {
			live = append(live, l)
		}
	}
	switch len(live) {
	case 0:
		return nil
	case 1:
		return live[0]
	}
	return multiRunner(live)
}

// multiRunner runs several loops side by side.
type multiRunner []loopRunner

func (m multiRunner) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for _, l := range m {
		wg.Go(func() {
			if err := l.Run(ctx); err != nil {
				mu.Lock()
				first = errors.Join(first, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return first
}

// switchCache is the admin API's handle on the cached reading of the switches: nil (a nil INTERFACE) when this process built none.
func (d apiDeps) switchCache() adminapi.SwitchCache {
	if d.Switches == nil {
		return nil
	}
	return d.Switches
}
