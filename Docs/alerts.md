# Alerts (Phase 8)

An alert is the platform telling the owner that something needs a human. There is one shape of alert, one closed list of kinds (below) and one way out: a JSON message sent to a **webhook** address you set, or, when you have set none, one line in the log. Alerts carry no secret, no e-mail address and no content of a user: a key, a kind, one line of prose and a few counts and ids.

The engine is `internal/alerts`. The decisions behind it are in [`phase-8-spec.md`](phase-8-spec.md) (decision 6); the settings are in [`config-reference.md`](config-reference.md); the route that sends a test alert is in [`admin-api.md`](admin-api.md).

An alert never stops anything. A loop that cannot reach your webhook still runs; the failure is logged. The queue is in memory: an alert that is waiting when the process dies is lost, and the condition raises it again (the loops that raise alerts run every minute or so).

## The address

`PLATFORM_ALERT_WEBHOOK_URL` is where alerts are sent. Leave it empty and nothing is sent anywhere: every alert is written to the log, at `warn` for a `warning` and at `error` for a `critical`, with its kind and key, once per dedupe window per key. That is a complete setup for a first deployment; read the log.

The rules for the address (the service refuses to start, naming the setting and never the value, when one is broken):

- `https://` with any host; or `http://` **only** where the message cannot leave your own network: a loopback, private or link-local address written as a number (`127.0.0.1`, `[::1]`, `10.x.x.x`, `172.16.x.x` to `172.31.x.x`, `192.168.x.x`, `169.254.x.x`, `fc00::/7`, `fe80::/10`), `localhost` and names ending `.localhost`, `.test`, `.internal` or `.local`, or a one-word service name that starts with a letter (a compose or cluster service such as `alerts-sink`). A public address or a public domain name over plain `http` is refused: an alert would cross the open internet in the clear.
- No user name or password in the address (`https://user:pass@host/`): credentials in a URL end up in logs and proxies. Put a token in the path or the query if your receiver wants one, or sign the body (next section).
- No fragment (`#...`), a port from 1 to 65535 if there is one, printable ASCII only, at most 2048 bytes, and not the unspecified (`0.0.0.0`) or a multicast address.

**The address is treated as a secret**, because many receivers put a token in it. It is never logged and never shown on a screen: the one thing the log says about it is its host (once at start-up, and in the line of a failed delivery). A delivery error is reduced to one word (`timeout`, `connect`, `dns`, `tls`, `network`, `redirect`, `http_status`, `canceled`, or `stopping` when the process was ending) because the text of the underlying error names the address. The platform calls the address directly (no proxy), **never follows a redirect** (a 3xx answer is a failed delivery), and reads at most 4 KiB of the answer, which it throws away and never logs.

## The payload

Every alert is one `POST` with `Content-Type: application/json` and this body (members in this order; `detail` is always an object, `{}` when there is nothing to say):

| Member | Type | Meaning |
|---|---|---|
| `kind` | string | one of the kinds below |
| `key` | string | what makes two alerts the same alert: the kind plus the subject, for example `job_cancel_slow:<job id>`; at most 200 characters |
| `severity` | string | `warning` or `critical` |
| `summary` | string | one line of prose, at most 300 characters, no line break |
| `detail` | object | counts, ids and durations: numbers, true/false, short strings (at most 200 characters) and flat lists of those, at most 20 entries; anything else is dropped before sending (and counted) |
| `instance` | string | the name of the platform instance that raised it (`PLATFORM_INSTANCE_ID`, the host name by default) |
| `at` | string | when it was raised, RFC 3339 in UTC, for example `2026-12-01T09:00:00Z` |

An example (the values are made up):

```json
{"kind":"job_stale","key":"job_stale:6f1c","severity":"warning","summary":"a job made no progress for 31 minutes","detail":{"minutes":31,"module":"m2"},"instance":"platform-1","at":"2026-12-01T09:00:00Z"}
```

The platform sends these headers too: `User-Agent: coldmail-platform-alerts/1`, `X-Alert-Timestamp` (Unix seconds, the time of **this try**), and, when a secret is set, `X-Alert-Signature`.

## Signing, and checking the signature

Set `PLATFORM_ALERT_WEBHOOK_SECRET` (32 to 256 printable characters, for example 64 random hexadecimal characters; it needs the address) and every try carries

```
X-Alert-Signature: sha256=<64 hexadecimal characters>
```

which is the HMAC-SHA256, under the secret, of **the timestamp, a full stop, and the exact body bytes**: `timestamp + "." + body`, where `timestamp` is the text of the `X-Alert-Timestamp` header. Verify it over the bytes you received, before parsing them, and compare in constant time. Reject a timestamp that is more than a few minutes from your clock (it stops a captured message being replayed); each try, including a retry, carries its own fresh timestamp and signature.

In Go:

```go
func verify(secret, timestamp string, body []byte, header string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "." + string(body)))
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(header))
}
```

In a shell (`body.json` holds the bytes as received; `TS` and `SIG` are the two header values):

```sh
want="sha256=$( { printf '%s.' "$TS"; cat body.json; } \
  | openssl dgst -sha256 -hmac "$ALERT_SECRET" -hex | sed 's/^.* //')"
[ "$want" = "$SIG" ] && echo valid || echo INVALID
```

With no secret set no signature is sent and the timestamp header is only informative. Anyone who can reach your receiver can then send it fake alerts, so use a secret, or an address only the platform can reach.

## Deduplication, retries and the queue

- **One alert per key per window.** The same `key` is accepted at most once per `PLATFORM_ALERT_DEDUPE_MINUTES` (30 by default), counted from the moment the first was accepted. A condition that stays true is raised again when the window has passed, so a break-glass route left on is reported again every 30 minutes, not every minute. Each platform instance has its own memory of this. A key whose delivery **failed for good** is held for 5 minutes (or the window, if shorter) and not the whole window, so a receiver that was down is told as soon as it is back.
- **Retries.** A delivery that fails in a way that may pass (no answer, a timeout of `PLATFORM_ALERT_TIMEOUT_SECONDS`, 5 by default, an answer of 408, 425, 429 or 5xx) is tried again after 1 second, 4 seconds and 16 seconds: four tries in all. Any other answer (another 4xx, a redirect, a certificate that does not verify) is final. A delivery that has failed for good is logged **once**, at `error`, with the kind, the key, the status and one word for why.
- **One at a time, a bounded queue.** One worker sends alerts in order, one at a time. The queue holds 64; when it is full the **newest** alert is dropped and counted, and the platform is never slowed down by a receiver that is stuck. On shutdown the platform tries each waiting alert once, for at most two seconds.
- **Counters.** The totals (raised, delivered, failed, dropped, deduplicated, retried, and the same per kind) are published by the metrics endpoint (`coldmail_alerts_*`, [`operations-metrics.md`](operations-metrics.md)), which also has rules in the Prometheus language for the same conditions, as an alternative to the webhook.

**Not checked by the platform:** that your receiver does anything with an alert (it learns only the status you answered), and that an alert survives a restart.

## The kinds

The list is closed: a kind is added in `internal/alerts/alerts.go` first, and a test fails until it is described here. Each entry says what raises it and what to do.

**Who raises them.** One loop, the **alert watch** (`internal/watch`), judges the conditions below every `PLATFORM_WATCH_INTERVAL_SECONDS` (30 seconds by default). It runs in every instance, but only the instance that holds the **leader lock** (the one that runs the job engine and the entitlement loops) raises the alerts of the books, the jobs, module 3, the disk and the database; a standby probes the modules and watches for a missing leader. So one condition is one alert, whatever the number of instances, and **the disk of a standby is not judged**. A condition that cannot be judged (the database does not answer, the disk cannot be read) is logged once per way of failing and tried again at the next pass; it is not an alert about itself. Every alert has a **stable key** (the kind, and where a condition has several subjects a closed word such as a module id), so the dedupe window keeps a condition that stays true to one alert per window, and no alert carries a user, an address, an amount or a secret: counts, module ids and the platform's own job ids.

**Not checked by the platform:** a leader that holds the lock while its own loops are stuck (the lock is the session of the database; nothing here looks inside the loops), and a condition on an instance that is not running.

### `job_cancel_slow`

**Raised when:** a job has been `cancelling` for longer than `PLATFORM_CANCEL_TARGET_SECONDS`. Raised by the job engine of the instance that leads (Phase 8 chunk A1); key `job_cancel_slow:<job id>`.

**What to do:** open the job in the admin console (the id is in `detail`) and look at its module in the health page. A module that is down or paused holds the cancel back; once it answers, the engine finishes the cancel by itself. If the module is healthy and the job still does not end, the stuck-jobs list and the engine log lines for that job say where it waits.

### `job_stale`

**Raised when:** a running job made no progress for longer than its module's staleness limit (`PLATFORM_JOB_STALE_AFTER_MIN_M1`, `_M2`, `_M3`). The engine already writes a `stale` event on the job (in `platform.job_events`, at most once per limit while the job stays stale); the watch reads those events, so the alert is the very observation the engine made and no second clock decides what is stale. **One alert per event:** the key is `job_stale:<event id>`, a job that stays stale is a new event (and a new alert) after another limit, and an event is told once by the leader that read it. A new leader looks back ten minutes at its first pass, so an event written while no instance led is still told (and one told by the leader before it may be told again). Severity `warning`; `detail` has `job` (the platform's id of the job), `module`, `status`, `stale_after_seconds` and `event`.

**What to do:** open the stuck-jobs list in the admin console, look at the module's health and the job, and decide: wait, cancel, or fix the module. Nothing is done to the job for you.

### `module_down`

**Raised when:** a module (verify, send-managed or send-byo) failed its health probe `PLATFORM_ALERT_MODULE_DOWN_PROBES` times in a row (3 by default; one probe per pass of the watch, so about 90 seconds). A probe fails when the module's liveness route or its readiness route does not answer healthy; the probes are anonymous (no operator key is used), and a module with no address is never probed. Every instance probes, so a standby that becomes the leader already has its count. One answer resets the count. Key `module_down:<module>` (`m1`, `m2`, `m3`), severity `critical`; `detail` has `module`, `failed_probes` and `threshold`. The alert is raised again at every pass while the module stays down, and the dedupe window makes that one alert per window.

**What to do:** check that module's own log and host, restart it if it is stuck. Jobs of that module wait and nothing is lost; they resume when it answers.

### `balance_drift`

**Raised when:** the scheduled live check found a row. Every `PLATFORM_DRIFT_CHECK_MINUTES` (60 by default; and at once when an instance becomes the leader) the leader reads, from the live database, the two views the CI gate `check-balance-invariant` reads: `platform.balance_drift` (a balance that does not equal what the ledger adds up to) and `platform.reserve_overdrawn` (a reserve settled for more than it held). **Any row at all** is an alert. Key `balance_drift:<check>:<module>` (`check` is `balance_drift` or `reserve_overdrawn`), severity `critical`; `detail` has `check`, `module` and `rows` (the count): never a user, never an amount, which the views list for whoever investigates. The check sums the whole ledger, so do not set the period to a minute on a large one; a check that fails to run is tried again at the next pass.

**What to do:** do not edit a balance or a ledger row (the ledger is append-only and the balance has one writer). Read `platform.balance_drift`, find the ledger rows of that user and module, and treat it as an incident: something wrote outside the ledger, or the database was changed by hand.

### `m3_sync_stuck`

**Raised when:** a user's wanted module 3 state (enabled or suspended) has not been seen in module 3 within `PLATFORM_ALERT_M3_SYNC_MINUTES` (15 by default): a row of `platform.m3_sync` whose `converged_version` is below its `want_version` (the predicate the reconcile loop works from) and whose entitlement changed at least that long ago. One alert whatever the number of users: key `m3_sync_stuck`, severity `warning`; `detail` has `users` (the count), `oldest_minutes` and `after_minutes`. A module 3 that contradicts a user it had converged takes that user back to "not converged" and the clock of the entitlement's change applies, so an old entitlement that module 3 contradicts is told at the next pass if the reconcile loop has not put it right by then.

**What to do:** open the module 3 sync page of the admin console (`GET /v1/admin/m3/sync?only=diverged`), check that module 3 is reachable and that the platform's operator key for it is the right one.

### `leader_lost`

**Raised when:** this instance lost the leader lock it held, or no instance has been seen leading for `PLATFORM_ALERT_NO_LEADER_SECONDS` (120 by default). The loops (entitlement expiry and reconcile, the job engine, the alert checks) run only in the leader. Two alerts, both of this kind, judged in every instance:

- **Lost** (key `leader_lost:<instance>`, severity `warning`; `detail` has `instance`, `losses` and `leading_now`): the election counts every time its session failed or answered as another backend, and a loss that the next tick made good (the engine asks every second and a half) is still counted. A planned stop is not a loss.
- **None** (key `leader_lost:none`, severity `critical`; `detail` has `seconds`, `after_seconds` and `database_answered`): this instance has not led, and has not seen the leader lock held by any session of the database (it asks the database's lock table), for the dial's time. A database that does not answer counts as no leader, and `database_answered` says so. An instance that has just started has the whole dial to see a leader. A leader that holds the lock but whose loops are stuck is **not** seen (the lock is held).

**What to do:** check that at least one platform instance is running and can reach the database. A leader that went away is replaced by a standby within seconds; if none comes, restart an instance.

### `break_glass_on`

**Raised when:** module 3's credential break-glass route (the route that can show one mailbox's SMTP password, `ADMIN_BREAK_GLASS=enabled` in module 3) has been **enabled** for longer than `PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES` (120 by default). Every platform instance asks module 3 every `PLATFORM_BREAKGLASS_PROBE_SECONDS` (60) whether the route is there, by a read-only request that sends no credential and cannot reveal anything (a `GET` of the route, which module 3 answers `405` when the route exists and `404` when it does not). The first time it finds the route on, it logs a warning; while it is on, the admin console shows a banner on every page (`GET /v1/admin/me` and `GET /v1/admin/modules/health` carry `break_glass`). Key `break_glass_on`; severity `critical`; `detail` has `minutes_on` and `after_minutes`. A module 3 that cannot be reached is reported as `unknown`, never as off.

**What to do:** if you meant to use the break-glass, finish and turn it off: remove `ADMIN_BREAK_GLASS` from module 3's environment and restart module 3, then check the audit log of the platform and module 3's account history for what was revealed. If you did not enable it, treat it as a break-in: it is switched on only by editing module 3's environment.

### `disk_near_full`

**Raised when:** the filesystem of `PLATFORM_DISK_PATH` (`/` by default: point it at the data volume) is used `PLATFORM_ALERT_DISK_PERCENT` (85 by default) or more, as `df` counts it (used over used plus what a user may still write): the alert is raised **at** the dial's value, not above it. Judged by the leader only, on the leader's own filesystem. Key `disk_near_full`, severity `warning`; `detail` has `used_percent` and `threshold_percent`. A path that cannot be read is logged, never an alert. The platform builds on every system but reads the disk only where `statfs` exists (Linux).

**What to do:** free space or grow the disk before the database stops accepting writes; check backups and logs first, they are the usual cause.

### `db_connections_near`

**Raised when:** the database connections in use reach `PLATFORM_ALERT_DB_CONN_PERCENT` (80 by default) of their limit, at that value or above. Two alerts of this kind, both `warning`, judged by the leader: the **server's** (key `db_connections_near:server`: the backends of every database of the server, this platform's pools included, against the server's `max_connections`; `detail` has `scope`, `in_use`, `max` and `threshold_percent`) and this instance's **pool** (key `db_connections_near:pool`: the connections of the leader's own pool in use against its limit).

**What to do:** look for a runaway query or an instance that holds too many connections; add capacity or lower pool sizes before new requests start to be refused.

### `panic_switch`

**Raised when:** the panic switch, or the kill switch of one module, was thrown (engaged) or released. You are told at once, by the request that did it, after the change was committed. Raised by the switch itself (Phase 8 chunk B1), through the same notifier, not by the alert watch. Key `panic_switch:<switch>:<engage or release>:<the change's time in nanoseconds>`, so every change is its own alert and the dedupe window never swallows a second throw; severity `critical` for the panic being engaged and `warning` for every other change; `detail` has `switch` (`panic`, `kill_m1`, `kill_m2` or `kill_m3`), `engaged` (true or false) and `changed_by_id` (the administrator's id; the reason is in the audit log, not here).

**What to do:** confirm that someone meant it (the audit log says who and why: the rows `switch.engage` and `switch.release`). The panic and kill switches page of the admin console shows what is halted and whether each module has taken the halt; to resume, release the switch (nothing sent so far is lost, and nothing is sent twice).

### `switch_not_converged`

**Raised when:** a switch is engaged (or was just released) and a module has not taken what it asks within `PLATFORM_SWITCH_CONVERGE_ALERT_SECONDS` (60 by default): the module's own dial (module 1: `frontdoor_mode`; modules 2 and 3: `dispatch_mode`) does not read back as halting new work (or, after a release, as the value it held before). Raised by the reconcile loop of the leader (Phase 8 chunk B1), which pushes, reads back and tries again every `PLATFORM_SWITCH_RECONCILE_SECONDS` and never gives up: a module that is down when the switch is thrown is halted when it comes back. Key `switch_not_converged:<module>` (`m1`, `m2`, `m3`), severity `critical`; `detail` has `module`, `desired` (the dial's value the platform is asking for), `observed` (what it last read, or `unknown`), `seconds` (how long the module has not converged) and `reason` (one closed word, never a module's text: the operator client's own, for modules 2 and 3 `unconfigured`, `unauthorized`, `conflict`, `invalid`, `unavailable`, `timeout` or `failed`, and for module 1 its codes such as `module_unavailable`, `restart_required`, `invalid_value` or `module_error`; and the platform's: `no_operator` when it holds no operator key for the module, `read_back_differs` when the module answered and did not keep the value, `panic` or `failed`). The platform itself has stopped feeding the module the moment the switch was engaged (no new row, no new job), so what a module that is down keeps is only what it had already been given.

**What to do:** open the module's health in the admin console, restart the module or fix the platform's operator key for it (`PLATFORM_M1_OPERATOR_KEY`, `PLATFORM_M2_ADMIN_TOKEN`, `PLATFORM_M3_ADMIN_TOKEN`), or set the dial by hand (the console's module configuration page): the loop sees it and stops alerting. Nothing is lost while it is unconverged; the alert is repeated once per dedupe window.

### `test`

**Raised when:** an administrator sends a test alert (`POST /v1/admin/alerts/test`, next section). The key is fresh every time, so the dedupe never swallows it; severity `warning`; `summary` says it is a test.

**What to do:** nothing; it proves that the path from the platform to your receiver works.

## Testing the webhook

1. Set `PLATFORM_ALERT_WEBHOOK_URL` (and, preferably, `PLATFORM_ALERT_WEBHOOK_SECRET`) on every instance and restart. The log says `alerts are delivered to a webhook` with the host, or `alerts are only logged` when no address is set.
2. As an administrator (signed in with the second factor), call `POST /v1/admin/alerts/test` (the API directly or, when it offers one, the admin console; see [`admin-api.md`](admin-api.md)). The answer is `{"queued":true,"delivery":"webhook"}` or, with no address, `{"queued":true,"delivery":"log_only"}`. Delivery is asynchronous: look at your receiver, and at the log of the instance that took the request.
3. Check the signature with the snippet above. An administrator action writes an `alert.test` row in the audit log (who, when, with which reason) before anything is sent.
4. A test alert with the queue full answers `{"queued":false,"delivery":"webhook","reason":"queue_full"}`: the receiver is stuck or very slow.
