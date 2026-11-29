package config

import (
	"fmt"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coldmail-platform/platform/internal/logging"
)

// THE OBSERVABILITY DIALS (Phase 8, chunk B2; consumers: internal/logging, internal/httpapi, internal/metrics, internal/watch, built by internal/app: observability.go and watch.go there; Docs/operations-metrics.md and
// Docs/alerts.md). Logs: the format and the proxies whose request id is believed. Metrics: the private listener, the version label, the backup marker. The alert conditions: how often the watch looks, and the
// threshold of each condition. Every dial has a default that is safe to run with, and none of them holds a secret.
const (
	VarLogFormat             = "PLATFORM_LOG_FORMAT"
	VarTrustedProxies        = "PLATFORM_TRUSTED_PROXIES"
	VarMetricsAddr           = "PLATFORM_METRICS_ADDR"
	VarVersion               = "PLATFORM_VERSION"
	VarBackupMarkerFile      = "PLATFORM_BACKUP_MARKER_FILE"
	VarWatchIntervalSeconds  = "PLATFORM_WATCH_INTERVAL_SECONDS"
	VarAlertModuleDownProbes = "PLATFORM_ALERT_MODULE_DOWN_PROBES"
	VarDriftCheckMinutes     = "PLATFORM_DRIFT_CHECK_MINUTES"
	VarAlertM3SyncMinutes    = "PLATFORM_ALERT_M3_SYNC_MINUTES"
	VarAlertNoLeaderSeconds  = "PLATFORM_ALERT_NO_LEADER_SECONDS"
	VarDiskPath              = "PLATFORM_DISK_PATH"
	VarAlertDiskPercent      = "PLATFORM_ALERT_DISK_PERCENT"
	VarAlertDBConnPercent    = "PLATFORM_ALERT_DB_CONN_PERCENT"
)

// The bounds of the dials. The watch looks at least every five seconds (the database is asked a few cheap questions each time) and at most every hour; a module is down after at most a hundred failed probes in a
// row; the drift check reads the whole ledger's sums, so it runs at most once a minute and at least once a day; a wanted state of module 3 is stuck after a minute at the least and a day at the most; "no leader"
// is judged at ten seconds at the least (a leader that changes hands takes a few ticks) and an hour at the most; a percentage is 1 to 100; a path, a version and the list of proxies are bounded in size.
const (
	MinWatchIntervalSeconds = 5
	maxWatchIntervalSeconds = 3600
	maxModuleDownProbes     = 100
	maxDriftCheckMinutes    = 1440
	maxM3SyncMinutes        = 1440
	minNoLeaderSeconds      = 10
	maxNoLeaderSeconds      = 3600
	maxPathBytes            = 255
	maxVersionBytes         = 64
	maxTrustedProxies       = 32
)

// logFormatByEnvironment is the documented default of PLATFORM_LOG_FORMAT: it stands for "json when PLATFORM_ENV is production, text otherwise" and is not a value (Config.LogFormat stays empty for it).
const logFormatByEnvironment = "(by environment)"

// ProductionEnv is the PLATFORM_ENV that makes the default log format JSON.
const ProductionEnv = "production"

var (
	logFormatDoc      = "The format of the log lines: `json` (one JSON object per line, what a log shipper reads) or `text` (`key=value`, for a person at a terminal). Either way a line carries the request id of the request it belongs to and the value of every attribute whose name looks like a secret (`password`, `token`, `secret`, `key`, `authorization`, `cookie`, `credential`, `code`, `email`) is replaced by `[redacted]`. The default (by environment) means `json` when `PLATFORM_ENV` is `production` and `text` for any other value. Anything but `json` and `text` stops the service at start-up (exit status 2). Consumed by `internal/app` (`logging.NewWith`)."
	trustedProxiesDoc = fmt.Sprintf("The proxies in front of the service, whose `X-Request-Id` and `X-Forwarded-For` headers are believed (the first ties the log together, the second names the real client for every per-address limit; a header from any other peer is ignored): a comma-separated list of at most %d addresses or CIDR ranges (`10.1.0.5`, `10.1.0.0/16`, `fd00::/8`) of the proxy that stands in front of the service, matched against the address of the connection itself. A request from any other peer, and any value that is not one header of 1 to 64 letters, digits, `.`, `_`, `:` and `-`, gets a fresh `req_` id, so nobody else can choose the id that ties the log together. The default (unset) trusts nobody, and is refused when `PLATFORM_ENV` is `production` (the service is behind a proxy there). A range that is every address (`0.0.0.0/0`, `::/0`) is refused. Consumed by `internal/app` (`httpapi.Deps.TrustedProxies`, `clientip.New`).", maxTrustedProxies)
	metricsAddrDoc    = "TCP listen address, host:port, of the PRIVATE metrics listener, which serves `GET /metrics` in the Prometheus text format and nothing else, with no authentication. Bind it to an address only your monitoring can reach (a loopback address, or the container's internal network) and never publish it or route to it from the public proxy: the public listener (`PLATFORM_HTTP_ADDR`) has no `/metrics`. The default (unset) means the listener is off. It must not be the same port as `PLATFORM_HTTP_ADDR`. A listener that cannot bind is logged at error and the platform goes on serving. Consumed by `internal/app` (`internal/metrics`; Docs/operations-metrics.md)."
	versionDoc        = fmt.Sprintf("The version label of this build, reported by the metric `coldmail_build_info` and nowhere else: printable ASCII with no spaces, at most %d characters. The default (unset) means the version the binary was built with (`dev` for a build with no version). Consumed by `internal/app` (`coldmail_build_info`).", maxVersionBytes)
	backupMarkerDoc   = fmt.Sprintf("Path of the marker `last_success` that the backup scripts write in their backup directory (`deploy/backup`, `Docs/backup-restore.md`): a file of `key=value` lines, one of them `epoch=` and the Unix time of the last complete backup. When set, the metrics report the age of the last good backup (`coldmail_backup_last_success_age_seconds`) and whether the file `last_failure` that stands beside it is there; the file is only read, and must be readable by the platform (mount the backup directory read-only). The default (unset) means the metrics say nothing about backups. At most %d bytes. Consumed by `internal/app` (the backup metrics).", maxPathBytes)
	watchIntervalDoc  = fmt.Sprintf("Seconds between two passes of the alert watch (`internal/watch`), the one loop that judges the alert conditions of Docs/alerts.md: module down, stale jobs, balance drift, a stuck module 3 sync, the leader, the disk and the database connections. Only the instance that holds the leader lock raises alerts (the others only watch for a missing leader). Integer, %d to %d. Consumed by `internal/app` (`watch.Config.Interval`).", MinWatchIntervalSeconds, maxWatchIntervalSeconds)
	moduleDownDoc     = fmt.Sprintf("How many probes of a module's health in a row must fail before the critical alert `module_down` is raised for it (one probe per pass of the watch, so the alert comes after this many times `PLATFORM_WATCH_INTERVAL_SECONDS`). A probe fails when the module's liveness or readiness route does not answer healthy; a module whose address is not set is never probed. Integer, 1 to %d. Consumed by `internal/app` (`watch.Config.ModuleDownProbes`).", maxModuleDownProbes)
	driftCheckDoc     = fmt.Sprintf("Minutes between two runs of the live balance check, which reads the two views `platform.balance_drift` and `platform.reserve_overdrawn` (the same ones the CI gate reads) and raises the critical alert `balance_drift` for any row, with the number of rows and the module and never a user or an amount. It runs first when the instance becomes the leader. The check sums the whole ledger: do not run it every minute on a large one. Integer, 1 to %d. Consumed by `internal/app` (`watch.Config.DriftEvery`).", maxDriftCheckMinutes)
	m3SyncDoc         = fmt.Sprintf("Minutes a wanted module 3 state (an entitlement that was enabled, disabled or expired) may stay unconverged (module 3 not seen in the wanted state: `converged_version` below `want_version` in `platform.m3_sync`), counted from the change of the entitlement, before the warning `m3_sync_stuck` is raised with the number of such users. Integer, 1 to %d. Consumed by `internal/app` (`watch.Config.M3SyncAfter`).", maxM3SyncMinutes)
	noLeaderDoc       = fmt.Sprintf("Seconds without any platform instance holding the leader lock, as this instance sees it (its own election and the database's lock table), before the critical alert `leader_lost` with key `leader_lost:none` is raised: the loops (entitlement expiry and reconcile, the job engine, the alert watch) run only in the leader. An instance that LOSES the lock it held raises the warning `leader_lost` at once, whatever this says. A database that cannot be reached counts as no leader. Integer, %d to %d. Consumed by `internal/app` (`watch.Config.NoLeaderAfter`).", minNoLeaderSeconds, maxNoLeaderSeconds)
	diskPathDoc       = fmt.Sprintf("A path on the filesystem whose fullness the disk alert judges (the data disk of the host: the directory the backups and the logs fill). At most %d bytes of text with no control character. The default is `/` (in a container, its own root: point it at a mounted data volume). A path that cannot be read is logged and judged again at the next pass, never an alert. Consumed by `internal/app` (`watch.Config.DiskPath`).", maxPathBytes)
	diskPercentDoc    = "Percent of the filesystem of `PLATFORM_DISK_PATH` that may be used (as `df` counts it: used over used plus what a user may still write) before the warning `disk_near_full` is raised; the alert is raised at this value and above. Integer, 1 to 100. Consumed by `internal/app` (`watch.Config.DiskPercent`)."
	dbConnDoc         = "Percent of the database's `max_connections` that may be in use (the sum of the backends of every database of the server, this platform's pools included) before the warning `db_connections_near` is raised, and the same percent of this instance's own pool in use before it is raised for the pool; the alert is raised at this value and above. Integer, 1 to 100. Consumed by `internal/app` (`watch.Config.DBConnPercent`)."
)

// observabilityVars are the Vars() entries of these dials, in documentation order.
func observabilityVars() []Var {
	return []Var{
		{Name: VarLogFormat, Default: logFormatByEnvironment, Doc: logFormatDoc},
		{Name: VarTrustedProxies, Default: unsetMarker, Doc: trustedProxiesDoc},
		{Name: VarMetricsAddr, Default: unsetMarker, Doc: metricsAddrDoc},
		{Name: VarVersion, Default: unsetMarker, Doc: versionDoc},
		{Name: VarBackupMarkerFile, Default: unsetMarker, Doc: backupMarkerDoc},
		{Name: VarWatchIntervalSeconds, Default: "30", Doc: watchIntervalDoc},
		{Name: VarAlertModuleDownProbes, Default: "3", Doc: moduleDownDoc},
		{Name: VarDriftCheckMinutes, Default: "60", Doc: driftCheckDoc},
		{Name: VarAlertM3SyncMinutes, Default: "15", Doc: m3SyncDoc},
		{Name: VarAlertNoLeaderSeconds, Default: "120", Doc: noLeaderDoc},
		{Name: VarDiskPath, Default: "/", Doc: diskPathDoc},
		{Name: VarAlertDiskPercent, Default: "85", Doc: diskPercentDoc},
		{Name: VarAlertDBConnPercent, Default: "80", Doc: dbConnDoc},
	}
}

// loadObservability reads one of the dials above into c. It reports false when the value was refused (the reason is recorded through fail, and never holds the value).
func (c *Config) loadObservability(name, raw string, intIn func(name, raw string, lo, hi int) (int, bool), fail func(name, reason string)) bool {
	switch name {
	case VarLogFormat:
		if raw == logFormatByEnvironment {
			return true
		}
		f, err := logging.ParseFormat(raw)
		if err != nil || raw == "" {
			fail(name, "must be one of: "+strings.Join(logging.FormatNames(), ", "))
			return false
		}
		c.LogFormat = f
	case VarTrustedProxies:
		if raw == unsetMarker {
			return true
		}
		prefixes, err := ParseTrustedProxies(raw)
		if err != nil {
			fail(name, err.Error())
			return false
		}
		parts := make([]string, len(prefixes))
		for i, p := range prefixes {
			parts[i] = p.String()
		}
		c.TrustedProxies = strings.Join(parts, ",")
	case VarMetricsAddr:
		if raw == unsetMarker {
			return true
		}
		if !validListenAddr(raw) {
			fail(name, "must be a listen address as host:port, for example 127.0.0.1:9100")
			return false
		}
		if raw == c.HTTPAddr && !strings.HasSuffix(raw, ":0") {
			fail(name, "must not be the address of "+VarHTTPAddr+": the metrics are never served on the public listener")
			return false
		}
		c.MetricsAddr = raw
	case VarVersion:
		if raw == unsetMarker {
			return true
		}
		if !validClaimText(raw, maxVersionBytes) {
			fail(name, fmt.Sprintf("must be printable ASCII with no spaces, at most %d bytes", maxVersionBytes))
			return false
		}
		c.Version = raw
	case VarBackupMarkerFile:
		if raw == unsetMarker {
			return true
		}
		if !validPathText(raw) {
			fail(name, fmt.Sprintf("must be a file path of 1 to %d bytes of text with no control character", maxPathBytes))
			return false
		}
		c.BackupMarkerFile = raw
	case VarDiskPath:
		if !validPathText(raw) {
			fail(name, fmt.Sprintf("must be a path of 1 to %d bytes of text with no control character", maxPathBytes))
			return false
		}
		c.DiskPath = raw
	case VarWatchIntervalSeconds:
		n, ok := intIn(name, raw, MinWatchIntervalSeconds, maxWatchIntervalSeconds)
		if !ok {
			return false
		}
		c.WatchInterval = time.Duration(n) * time.Second
	case VarAlertModuleDownProbes:
		n, ok := intIn(name, raw, 1, maxModuleDownProbes)
		if !ok {
			return false
		}
		c.AlertModuleDownProbes = n
	case VarDriftCheckMinutes:
		n, ok := intIn(name, raw, 1, maxDriftCheckMinutes)
		if !ok {
			return false
		}
		c.DriftCheck = time.Duration(n) * time.Minute
	case VarAlertM3SyncMinutes:
		n, ok := intIn(name, raw, 1, maxM3SyncMinutes)
		if !ok {
			return false
		}
		c.AlertM3Sync = time.Duration(n) * time.Minute
	case VarAlertNoLeaderSeconds:
		n, ok := intIn(name, raw, minNoLeaderSeconds, maxNoLeaderSeconds)
		if !ok {
			return false
		}
		c.AlertNoLeader = time.Duration(n) * time.Second
	case VarAlertDiskPercent:
		n, ok := intIn(name, raw, 1, 100)
		if !ok {
			return false
		}
		c.AlertDiskPercent = n
	case VarAlertDBConnPercent:
		n, ok := intIn(name, raw, 1, 100)
		if !ok {
			return false
		}
		c.AlertDBConnPercent = n
	}
	return true
}

// EffectiveLogFormat is the format the logger is built with: the dial's value, or by the environment when it was left alone: JSON in production, text otherwise.
func (c Config) EffectiveLogFormat() string {
	if c.LogFormat != "" {
		return c.LogFormat
	}
	if strings.EqualFold(strings.TrimSpace(c.Env), ProductionEnv) {
		return logging.FormatJSON
	}
	return logging.FormatText
}

// validPathText accepts 1 to maxPathBytes bytes of valid text with no control character.
func validPathText(s string) bool {
	if len(s) < 1 || len(s) > maxPathBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// ParseTrustedProxies reads the list of PLATFORM_TRUSTED_PROXIES: comma-separated addresses and CIDR ranges, spaces around an entry ignored, at most maxTrustedProxies of them, none of them every address. A bare
// address is the range of that one address. The error says what is wrong and never echoes an entry.
func ParseTrustedProxies(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("must be a comma-separated list of addresses and CIDR ranges with no empty entry")
		}
		var p netip.Prefix
		if strings.Contains(part, "/") {
			pp, err := netip.ParsePrefix(part)
			if err != nil {
				return nil, fmt.Errorf("must be a comma-separated list of addresses and CIDR ranges, for example 10.1.0.0/16")
			}
			p = pp.Masked()
		} else {
			a, err := netip.ParseAddr(part)
			if err != nil || a.Zone() != "" {
				return nil, fmt.Errorf("must be a comma-separated list of addresses and CIDR ranges, for example 10.1.0.5")
			}
			a = a.Unmap()
			p = netip.PrefixFrom(a, a.BitLen())
		}
		if p.Bits() == 0 {
			return nil, fmt.Errorf("must not trust every address (a range of /0)")
		}
		if p.Addr().Is4In6() {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			if p.Bits() < 0 {
				return nil, fmt.Errorf("must not trust every address (a range of /0)")
			}
		}
		out = append(out, p)
		if len(out) > maxTrustedProxies {
			return nil, fmt.Errorf("must hold at most %d addresses or ranges", maxTrustedProxies)
		}
	}
	return out, nil
}
