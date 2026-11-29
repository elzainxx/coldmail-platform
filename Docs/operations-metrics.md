# Operating the platform: logs, metrics and alert rules (Phase 8)

This page is for the person who runs the platform. It says what the platform writes to its log, what it publishes for a monitoring system, and how the alerts of [`alerts.md`](alerts.md) can also be had as rules in Prometheus. Everything here is read-only: nothing on this page can change a balance, a job or a user.

## The log

- **One line per request**, `http_request`, written when the request ends: `method`, `route`, `status`, `duration_ms`, `bytes`, `request_id` and, when the request was signed in, `user_id`. The `route` is the **pattern** the router matched (`GET /v1/jobs/{id}`, `/u/{token...}`, `/` for everything no route took), never the path: the path of the unsubscribe link holds a token. The line never has the query string, a header, a cookie, a body, an address or a credential. `user_id` is the platform's own id of the user, nothing else.
- **A request id on every line the request writes.** The id is in the response header `X-Request-Id`, in the error body (`request_id`) and in every log line of the request, so one `grep` follows a request through the log. The platform makes the id itself (`req_` and 32 hexadecimal digits). It believes an `X-Request-Id` that arrives with the request only when the connection comes from a proxy you named in `PLATFORM_TRUSTED_PROXIES` and the value is one header of 1 to 64 letters, digits, `.`, `_`, `:` and `-`; anybody else's is thrown away, so nobody can choose the id that ties your log together.
- **Loops have no request id.** The job engine, the entitlement loops, the alert watch and the reachability sync write a `loop` attribute (`jobengine`, `entitlements`, `watch`, `reachability`) and, where it applies, a `job`.
- **The format.** `PLATFORM_LOG_FORMAT=json` is one JSON object per line, for a log shipper; `text` is `key=value`, for a person at a terminal. Left alone, it is `json` when `PLATFORM_ENV` is `production` and `text` otherwise. The level is `PLATFORM_LOG_LEVEL`.
- **A net for secrets.** The value of any attribute whose name looks like a secret (`password`, `token`, `secret`, `key`, `authorization`, `cookie`, `credential`, `code`, `email`, in any spelling: `refresh_token`, `apiKey`) is replaced by `[redacted]` before it is written, whatever it is. A name that says it holds an id or a number of the thing (`key_id`, `token_count`) is kept. The one bare `key` that is kept is the key of an alert (`job_stale:<event>`), so that a deployment with no webhook can read which job. The net looks at **names**: it cannot find a secret that a line carries under an innocent name or inside a message, which is why no code path is allowed to log one, and why a test (the log scan, below) looks for the secrets themselves.

### What is proved about the log, and what is not

A test starts the real service, drives it through a sign-in, a refresh, an unsubscribe, an admin call, an enrolment attempt and a job creation with canary strings in the passwords, addresses, tokens, codes, cookies, headers, query strings and bodies, and fails if any canary is anywhere in what the service wrote; a second test proves the scan can find a canary logged on purpose and that the net replaces one logged under a secret name. The browser suite's canary scan reads the logs of the whole stack with a real database. **Not covered:** a line that a store writes after a statement that succeeded (the test's database is down), a module's own log, and a secret in a message.

## The metrics

The platform serves its metrics in the Prometheus text format on a **private listener of its own**, switched on by `PLATFORM_METRICS_ADDR` (off when it is not set). The production bundle is meant to set `PLATFORM_METRICS_ADDR=:9100`, with the port **not published**, so that only containers on the platform's internal network can reach it.

- It serves `GET /metrics` and `HEAD /metrics` and **nothing else**: any other path is a 404, any other method on `/metrics` is a 405.
- It has **no authentication**, because it is for a private network only. Anything that can reach the port can read every number below (counts and ages: no address, no user, no secret). Never publish the port and never give the public proxy a route to it: the public listener (`PLATFORM_HTTP_ADDR`) has no `/metrics` at all, and the proxy of the bundle answers the path with a 404 before the platform sees it.
- A scrape never asks a module anything and asks the database at most once every 15 seconds (the jobs by status).
- **Scrape every instance.** Each instance reports its own requests, pool and engine counters; the numbers of the checks of the leader (the books, module 3, the disk, the server's connections) are reported only by the instance that leads, and `coldmail_leader` says which one it is.
- **Labels are closed sets.** A label value is a route pattern, a status class, a module id, a job status, an alert kind or a word of this page, never a job, a user, an address or a path. Whatever happens, a family holds at most 1000 series: a sample past that is folded into one series whose labels are all `other`, and `coldmail_metrics_series_overflow_total` counts the folds (it is zero in a healthy process).

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `coldmail_build_info` | gauge | version | Always 1. The label is the version of the build (`PLATFORM_VERSION`, or the version the binary was built with). |
| `coldmail_process_start_time_seconds` | gauge | none | When this process started, in seconds since the Unix epoch. |
| `coldmail_http_requests_total` | counter | route, status_class | Requests served on the public listener, by route pattern and the class of the status (`2xx` to `5xx`). |
| `coldmail_http_request_duration_seconds` | histogram | route | How long the public listener took to serve a request, by route pattern. |
| `coldmail_http_in_flight_requests` | gauge | none | Requests being served right now. |
| `coldmail_ratelimit_decisions_total` | counter | class, decision | Requests the rate limiter decided, by class (`login_ip`, `login_account`, `refresh_ip`, `session_ip`, `forgot_account`, `mfa_user`, `api_user`, `api_anon`, `admin`, `unsubscribe_ip`) and decision (`allowed` or `limited` by the key's own bucket; `shared_allowed` or `shared_limited` by the shared overflow bucket that a key with no bucket of its own uses when the class's table is full). Every combination has a series, at 0 until it happens. |
| `coldmail_ratelimit_keys` | gauge | class | Buckets the class's limiter holds right now. It never exceeds 20000; at the bound new keys use the overflow bucket, and a rising `shared_*` count with a table at its bound is a flood of distinct keys. |
| `coldmail_jobengine_ticks_total` | counter | none | Passes of the job engine in which this instance led. |
| `coldmail_jobengine_standby_ticks_total` | counter | none | Passes of the engine that the leader gate refused (this instance was a standby). |
| `coldmail_jobengine_steps_total` | counter | none | Job steps the engine ran. |
| `coldmail_jobengine_waits_total` | counter | none | Steps stopped by a module that could not answer. |
| `coldmail_jobengine_conflicts_total` | counter | none | Steps the lifecycle or a race refused (the next pass reads the new state). |
| `coldmail_jobengine_unexpected_total` | counter | none | Steps that failed for a reason the engine has no word for. |
| `coldmail_jobengine_panics_total` | counter | none | Steps of the engine that panicked (the loop went on). Should stay at 0. |
| `coldmail_jobengine_refused_total` | counter | none | Jobs failed because a module refused them for good. |
| `coldmail_jobengine_running` | gauge | none | 1 while the engine's loop runs in this instance (a standby's loop runs and is refused by the gate). |
| `coldmail_jobengine_last_tick_age_seconds` | gauge | none | Seconds since the engine's last pass began. |
| `coldmail_jobs` | gauge | module, status | Jobs by module and status, with a 0 for every combination that has none. Read from the database, kept 15 seconds. |
| `coldmail_jobs_oldest_unsettled_age_seconds` | gauge | module | Age of the oldest job of the module that the engine has yet to settle (confirmed, scheduled, running, cancelling or completing; a paused job waits for its user and is not counted), counted from its confirm, 0 when none. |
| `coldmail_jobs_cancelling` | gauge | none | Jobs that are cancelling. |
| `coldmail_jobs_cancelling_oldest_age_seconds` | gauge | none | Seconds since the oldest cancelling job's cancel was asked. |
| `coldmail_jobs_stats_fresh` | gauge | none | 1 when the last query behind the job numbers succeeded; 0 when the numbers are the last good ones. |
| `coldmail_jobs_query_failures_total` | counter | none | Times that query failed. |
| `coldmail_alerts_raised_total` | counter | kind | Alerts accepted after the dedupe, by kind (a kind is one of the closed list of [`alerts.md`](alerts.md); every kind has a series, at 0 until it is raised). |
| `coldmail_alerts_delivered_total` | counter | kind | Alerts the receiver answered with a 2xx. |
| `coldmail_alerts_failed_total` | counter | kind | Alerts whose delivery failed for good, or that were lost at shutdown. |
| `coldmail_alerts_dropped_total` | counter | kind | Alerts dropped because the queue was full or the sender was closed. |
| `coldmail_alerts_deduped_total` | counter | kind | Alerts not raised because the same key was accepted within the window. |
| `coldmail_alerts_retried_total` | counter | none | Extra delivery tries. |
| `coldmail_alerts_log_only_total` | counter | none | Alerts that were only logged because no webhook is set. |
| `coldmail_alerts_queue_length` | gauge | none | Alerts waiting for delivery. |
| `coldmail_alerts_queue_capacity` | gauge | none | Size of that queue. |
| `coldmail_break_glass_state` | gauge | state | Module 3's credential break-glass route as the watch last saw it, one series per state (`on`, `off`, `unknown`) with a 1 on the current one. `unknown` is never `off`. |
| `coldmail_break_glass_on_seconds` | gauge | none | Seconds the route has been seen on without a break (only while it is on). |
| `coldmail_db_pool_connections` | gauge | state | Connections of this instance's pool: `acquired` (in use), `idle`, `total` (opened) and `max` (the limit). |
| `coldmail_db_pool_empty_acquires_total` | counter | none | Times a connection was asked of the pool and none was idle. |
| `coldmail_leader` | gauge | none | 1 on the instance that holds the leader lock, 0 on a standby. |
| `coldmail_leader_losses_total` | counter | none | Times this instance lost a leader lock it held. |
| `coldmail_seconds_without_leader` | gauge | none | Seconds no instance has been seen holding the lock, as this instance counts it (0 while one is). |
| `coldmail_module_configured` | gauge | module | 1 when the platform has an address for the module. A module that is not configured has no other `coldmail_module_` series. |
| `coldmail_module_up` | gauge | module | 1 when the module's liveness and readiness answered healthy at the last probe. |
| `coldmail_module_failed_probes` | gauge | module | Probes of the module in a row that failed. |
| `coldmail_module_last_probe_age_seconds` | gauge | module | Seconds since the module was last probed (the alert watch probes every `PLATFORM_WATCH_INTERVAL_SECONDS`; a scrape never asks a module). |
| `coldmail_stale_events_told_total` | counter | none | Stale job events this process raised an alert for. |
| `coldmail_balance_drift_rows` | gauge | check, module | Rows the last live balance check found, for `balance_drift` and `reserve_overdrawn` and each metered module (0 is healthy). Leader only. |
| `coldmail_balance_drift_last_check_age_seconds` | gauge | none | Seconds since the live balance check last ran (every `PLATFORM_DRIFT_CHECK_MINUTES`). Leader only. |
| `coldmail_m3_sync_stuck_users` | gauge | none | Users whose wanted module 3 state has not converged for longer than `PLATFORM_ALERT_M3_SYNC_MINUTES`. Leader only. |
| `coldmail_m3_sync_stuck_oldest_age_seconds` | gauge | none | The oldest of them, counted from the change of the entitlement. Leader only. |
| `coldmail_disk_used_percent` | gauge | none | Percent of the watched filesystem (`PLATFORM_DISK_PATH`) in use, as `df` counts it. Leader only. |
| `coldmail_disk_total_bytes` | gauge | none | Size of that filesystem. Leader only. |
| `coldmail_disk_available_bytes` | gauge | none | Bytes a user may still write on it. Leader only. |
| `coldmail_db_server_connections` | gauge | none | Backends of every database of the server, this platform's included. Leader only. |
| `coldmail_db_server_max_connections` | gauge | none | The server's `max_connections`. Leader only. |
| `coldmail_backup_marker_present` | gauge | none | 1 when the backup's `last_success` marker (`PLATFORM_BACKUP_MARKER_FILE`) is there and was read. |
| `coldmail_backup_last_success_age_seconds` | gauge | none | Seconds since the last complete backup, from the `epoch=` of the marker the backup scripts write (only when the marker was read). |
| `coldmail_backup_failure_marker_present` | gauge | none | 1 when the `last_failure` marker stands beside the success marker (the last run failed). |
| `coldmail_metrics_series_overflow_total` | counter | metric | Times a sample was folded into the `other` series because its family was full. Should stay at 0. |
| `coldmail_metrics_collector_panics_total` | counter | none | Scrape-time collectors that panicked. Should stay at 0. |

**The backup marker.** `deploy/backup/dump.sh` writes `last_success` in its backup directory when a complete set is on disk: one `key=value` per line, `epoch=` the Unix time of the backup. Set `PLATFORM_BACKUP_MARKER_FILE` to that file and mount the backup directory into the platform read-only; the platform only reads it. If the marker cannot be read the metrics say `coldmail_backup_marker_present 0` and report no age: an age is never made up.

## A scrape configuration

```yaml
# prometheus.yml: scrape the platform on its private port. One target per instance.
scrape_configs:
  - job_name: coldmail-platform
    scrape_interval: 15s
    metrics_path: /metrics
    static_configs:
      - targets: ["platform:9100"]          # the service name on the internal network; or 192.0.2.10:9100
        labels: { service: platform }
rule_files:
  - coldmail-rules.yml
```

## Alert rules for the same conditions

The platform's own watch ([`alerts.md`](alerts.md)) sends these to the webhook. If you would rather have them in Prometheus, or in both, these rules say the same things. They use the metrics above and nothing else. The numbers are the defaults of the dials; change them with the dials.

```yaml
# coldmail-rules.yml
groups:
  - name: coldmail-platform
    rules:
      - alert: PlatformScrapeDown                 # the platform's own metrics cannot be read: everything below is blind
        expr: up{job="coldmail-platform"} == 0
        for: 2m
        labels: { severity: critical }

      - alert: ModuleDown                         # alerts.md: module_down (3 probes of 30 s in a row)
        expr: coldmail_module_up == 0 and on(module) coldmail_module_failed_probes >= 3
        for: 0m
        labels: { severity: critical }

      - alert: JobStale                           # alerts.md: job_stale (the engine's own limit is per module; this is the oldest job in flight)
        expr: coldmail_jobs_oldest_unsettled_age_seconds > 3600
        for: 5m
        labels: { severity: warning }

      - alert: CancelSlow                         # alerts.md: job_cancel_slow (PLATFORM_CANCEL_TARGET_SECONDS)
        expr: coldmail_jobs_cancelling_oldest_age_seconds > 60
        for: 1m
        labels: { severity: warning }

      - alert: BalanceDrift                       # alerts.md: balance_drift (the leader's live check; any row)
        expr: coldmail_balance_drift_rows > 0
        for: 0m
        labels: { severity: critical }

      - alert: M3SyncStuck                        # alerts.md: m3_sync_stuck
        expr: coldmail_m3_sync_stuck_users > 0
        for: 0m
        labels: { severity: warning }

      - alert: NoLeader                           # alerts.md: leader_lost (no instance leads)
        expr: sum(coldmail_leader) == 0
        for: 2m
        labels: { severity: critical }

      - alert: LeaderLostAndRegained              # alerts.md: leader_lost (an instance lost a lock it held)
        expr: increase(coldmail_leader_losses_total[15m]) > 0
        labels: { severity: warning }

      - alert: DiskNearFull                       # alerts.md: disk_near_full (PLATFORM_ALERT_DISK_PERCENT)
        expr: coldmail_disk_used_percent >= 85
        for: 5m
        labels: { severity: warning }

      - alert: DatabaseConnectionsNear            # alerts.md: db_connections_near (server and pool)
        expr: |
          (coldmail_db_server_connections / coldmail_db_server_max_connections >= 0.8)
          or (coldmail_db_pool_connections{state="acquired"} / coldmail_db_pool_connections{state="max"} >= 0.8)
        for: 5m
        labels: { severity: warning }

      - alert: BreakGlassOn                       # alerts.md: break_glass_on (module 3's credential reveal route is enabled)
        expr: coldmail_break_glass_state{state="on"} == 1
        for: 120m
        labels: { severity: critical }

      - alert: BackupTooOld                       # Docs/backup-restore.md: a daily backup that is more than a day and a half old
        expr: coldmail_backup_marker_present == 0 or coldmail_backup_last_success_age_seconds > 129600
        for: 30m
        labels: { severity: critical }

      - alert: AlertDeliveryFailing               # the platform's webhook cannot reach its receiver
        expr: increase(coldmail_alerts_failed_total[15m]) > 0
        labels: { severity: warning }

      - alert: EnginePanics
        expr: increase(coldmail_jobengine_panics_total[15m]) > 0
        labels: { severity: warning }

      - alert: ServerErrors
        expr: sum(rate(coldmail_http_requests_total{status_class="5xx"}[5m])) / sum(rate(coldmail_http_requests_total[5m])) > 0.05
        for: 10m
        labels: { severity: warning }
```

`NoLeader` and the leader-only metrics need every instance scraped. The rule for a stale job here is a coarser one than the engine's (which judges each module by its own limit and says so in the job's history); the watch's `job_stale` alert is the exact one.

## What is not checked

The tests prove the exposition format, the closed label sets, that the public listener has no `/metrics` and the private one serves nothing else, and that each metric of this table is emitted with the type and labels written here. They do not prove that a Prometheus accepts the sample rules (they were not run against one), that your network keeps the private port private, or that a receiver does anything with an alert.
