package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/entitlements"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/modops"
	"github.com/coldmail-platform/platform/internal/watch"
)

// THE ALERT WATCH IN THE SERVICE (Phase 8, chunk B2; internal/watch, Docs/alerts.md). ONE watcher per process, built over the same election the entitlement loops and the job engine run under, over the process's
// own notifier (alerts.go: deps.Alerts.Notifier()), the platform's pool and the modules' anonymous health routes. It runs as one of runLoops' `background` functions, in every instance: a standby probes the
// modules and watches for a missing leader, and the leader judges the conditions. It stops with the loops' context.

// electionAdapter is the entitlement service's leader as the watch sees it.
type electionAdapter struct{ l *entitlements.Leader }

func (e electionAdapter) Ensure(ctx context.Context) bool { return e.l.Ensure(ctx) }

func (e electionAdapter) Standing() watch.Standing {
	s := e.l.Status()
	return watch.Standing{Leading: s.Leading, Losses: s.Losses}
}

// moduleProber probes the three modules' liveness and readiness, anonymously. It is built with NO operator token on purpose: the health summary of modules 2 and 3 is an operator route that the module counts a
// read of, and a probe every thirty seconds must not be one.
type moduleProber struct{ a *modops.Admin }

func newModuleProber(cfg config.Config) (moduleProber, error) {
	a, err := modops.New(modops.Settings{M1URL: cfg.M1URL, M2URL: cfg.M2URL, M3URL: cfg.M3URL, Options: modclient.FromConfig(cfg)})
	if err != nil {
		return moduleProber{}, fmt.Errorf("build the module health probes: %w", err)
	}
	return moduleProber{a: a}, nil
}

// Probe implements watch.ModuleProber: a module is up when its liveness AND readiness answered healthy.
func (p moduleProber) Probe(ctx context.Context) []watch.ModuleResult {
	rows := p.a.Health(ctx)
	out := make([]watch.ModuleResult, 0, len(rows))
	for _, h := range rows {
		out = append(out, watch.ModuleResult{Module: h.Module, Configured: h.Configured, Up: h.Configured && h.Healthz.OK && h.Readyz.Ready})
	}
	return out
}

// close closes the idle connections of the probes' clients.
func (p moduleProber) close() { p.a.Close() }

// watchConfig is where the dials of the watch meet it.
func watchConfig(cfg config.Config) watch.Config {
	return watch.Config{
		Interval:         cfg.WatchInterval,
		ModuleDownProbes: cfg.AlertModuleDownProbes,
		DriftEvery:       cfg.DriftCheck,
		M3SyncAfter:      cfg.AlertM3Sync,
		NoLeaderAfter:    cfg.AlertNoLeader,
		DiskPath:         cfg.DiskPath,
		DiskPercent:      cfg.AlertDiskPercent,
		DBConnPercent:    cfg.AlertDBConnPercent,
	}
}

// newWatcher builds the watch over the pool. notifier is the process's one alert notifier.
func newWatcher(cfg config.Config, pool *pgxpool.Pool, leader *entitlements.Leader, notifier alerts.Notifier, instance string, log *slog.Logger) (*watch.Watcher, moduleProber, error) {
	probes, err := newModuleProber(cfg)
	if err != nil {
		return nil, moduleProber{}, err
	}
	w, err := watch.New(watchConfig(cfg), watch.Deps{
		Election: electionAdapter{l: leader},
		Notifier: notifier,
		Store:    watch.PGStore{Pool: pool},
		Locks:    watch.PGLocks{Pool: pool, Key: entitlements.LeaderLockKey},
		Modules:  probes,
		Pool:     func() watch.PoolStat { p := poolStatsOf(pool); return watch.PoolStat{InUse: p.Acquired, Max: p.Max} },
		Instance: instance,
		Log:      log.With("loop", "watch"),
	})
	if err != nil {
		probes.close()
		return nil, moduleProber{}, fmt.Errorf("build the alert watch: %w", err)
	}
	return w, probes, nil
}
