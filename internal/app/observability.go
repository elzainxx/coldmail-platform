package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"runtime/debug"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/jobengine"
	"github.com/coldmail-platform/platform/internal/logging"
	"github.com/coldmail-platform/platform/internal/metrics"
	"github.com/coldmail-platform/platform/internal/server"
	"github.com/coldmail-platform/platform/internal/watch"
)

// THE OBSERVABILITY WIRING (Phase 8, chunk B2): the logger (its format and its redaction net), the proxies whose request id is believed, and the private metrics listener. The rules are the packages' own
// (internal/logging, internal/httpapi, internal/metrics); this file is where the dials meet them. The metrics themselves are metrics.go, the alert watch is watch.go.

// newLogger builds the service's logger: the format of PLATFORM_LOG_FORMAT (JSON in production, text otherwise, unless the dial says), the level of PLATFORM_LOG_LEVEL, the request id of every line's context and the
// redaction of every secret-shaped key. One bare `key` is let through: the key of an alert (internal/alerts logs it, so that a deployment with no webhook can tell which job).
func newLogger(cfg config.Config, w io.Writer) (*slog.Logger, error) {
	return logging.NewWith(logging.Options{Level: cfg.LogLevel, Format: cfg.EffectiveLogFormat(), SafeKey: alertKeyShaped}, w)
}

// alertKeyShaped says whether a value is the key of one of the platform's alerts: a kind of the closed list, alone or followed by a colon and a subject of the characters the keys use. A secret is never that.
func alertKeyShaped(v string) bool {
	for _, kind := range alerts.Kinds() {
		rest, ok := strings.CutPrefix(v, kind)
		if !ok {
			continue
		}
		if rest == "" {
			return true
		}
		if !strings.HasPrefix(rest, ":") || len(rest) < 2 || len(rest) > 190 {
			continue
		}
		clean := true
		for i := 1; i < len(rest); i++ {
			c := rest[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == ':' || c == '_' || c == '-' || c == '.') {
				clean = false
				break
			}
		}
		if clean {
			return true
		}
	}
	return false
}

// trustedProxies parses PLATFORM_TRUSTED_PROXIES (already validated by config.Load, so an error here is a wiring bug).
func trustedProxies(cfg config.Config) ([]netip.Prefix, error) {
	if cfg.TrustedProxies == "" {
		return nil, nil
	}
	return config.ParseTrustedProxies(cfg.TrustedProxies)
}

// metricsListener is the background function that serves the private metrics listener until the loops' context ends, or nil when PLATFORM_METRICS_ADDR is not set. It uses the same graceful server as the public
// listener, over metrics.Router, which serves GET /metrics and nothing else. A listener that cannot bind is logged at error and the platform goes on (a monitoring problem is not an outage of the service; the scraper
// sees the target down). The line that says it is up names the bound address (a test listens on port 0 and reads it there).
func metricsListener(cfg config.Config, reg *metrics.Registry, log *slog.Logger) func(context.Context) {
	if cfg.MetricsAddr == "" {
		return nil
	}
	return func(ctx context.Context) {
		ln := make(chan net.Addr, 1)
		go func() {
			select {
			case a := <-ln:
				log.InfoContext(ctx, "the metrics listener is up (private: GET /metrics only, no authentication)", "addr", a.String())
			case <-ctx.Done():
			}
		}()
		// server.Run is given NO logger: its lines say "http server listening", which is the public listener's line (a test, and an operator's grep, take the first one for the address of the service)
		err := server.Run(ctx, server.ServerConfig{Addr: cfg.MetricsAddr, ReadHeaderTimeout: cfg.ReadHeaderTimeout, ShutdownTimeout: min(cfg.ShutdownTimeout, 5*time.Second), Ready: ln}, metrics.Router(reg, log), nil, nil)
		if err != nil && ctx.Err() == nil {
			log.ErrorContext(ctx, "the metrics listener stopped: the platform goes on without it", "why", "listen_or_serve_failed")
		}
	}
}

// versionLabel is the version coldmail_build_info reports: PLATFORM_VERSION when it is set, otherwise the version the binary was built with (Version, set by -ldflags), otherwise what the Go toolchain stamped
// into the binary (the module's version, or the first twelve characters of the commit of a build made from a repository), otherwise `dev`.
func versionLabel(cfg config.Config) string {
	if cfg.Version != "" {
		return cfg.Version
	}
	info, _ := debug.ReadBuildInfo()
	return versionFrom(Version, info)
}

// versionFrom is versionLabel's choice among the binary's own words.
func versionFrom(ldflagsVersion string, info *debug.BuildInfo) string {
	if ldflagsVersion != "" && ldflagsVersion != "dev" {
		return ldflagsVersion
	}
	if info != nil {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 12 && validVersionWord(s.Value[:12]) {
				return s.Value[:12]
			}
		}
	}
	return "dev"
}

func validVersionWord(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' || c == '+') {
			return false
		}
	}
	return s != ""
}

// appMetricsSources is what the collectors of this process read: the engine (nil when it is not built), the alert engine's counters, the break-glass watch, the watch's last look, the pool, the jobs table and the
// backup marker. A part this process does not have is a nil source, and its metrics are not reported.
func appMetricsSources(cfg config.Config, pool *pgxpool.Pool, eng *jobengine.Engine, al *alertsBundle, w *watch.Watcher) metricsSources {
	src := metricsSources{
		Version:      versionLabel(cfg),
		Started:      time.Now(),
		Pool:         func() poolStats { return poolStatsOf(pool) },
		Jobs:         pgJobStats{pool: pool},
		BackupMarker: cfg.BackupMarkerFile,
		Alerts:       al.Stats,
	}
	if eng != nil {
		src.Engine = func() (jobengine.Stats, jobengine.Activity) { return eng.Stats(), eng.Activity() }
	}
	if al != nil && al.Watcher != nil {
		src.Break = al.Watcher.Status
	}
	if w != nil {
		src.Watch = w.Status
	}
	return src
}
