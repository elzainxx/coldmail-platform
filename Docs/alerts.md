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
- **Counters.** The totals (raised, delivered, failed, dropped, deduplicated, retried, details dropped, and the same per kind) are what the metrics endpoint of Phase 8 chunk B2 will publish.

**Not checked by the platform:** that your receiver does anything with an alert (it learns only the status you answered), and that an alert survives a restart.

## The kinds

The list is closed: a kind is added in `internal/alerts/alerts.go` first, and a test fails until it is described here. Each entry says what raises it and what to do. A kind marked "raised from chunk B2" is part of the observability chunk of Phase 8 and is not raised yet when this document is first written; its meaning is fixed now so a receiver can be set up for it.

### `job_cancel_slow`

**Raised when:** a job has been `cancelling` for longer than `PLATFORM_CANCEL_TARGET_SECONDS`. Raised by the job engine of the instance that leads (Phase 8 chunk A1); key `job_cancel_slow:<job id>`.

**What to do:** open the job in the admin console (the id is in `detail`) and look at its module in the health page. A module that is down or paused holds the cancel back; once it answers, the engine finishes the cancel by itself. If the module is healthy and the job still does not end, the stuck-jobs list and the engine log lines for that job say where it waits.

### `job_stale`

**Raised when:** a running job made no progress for longer than its module's staleness limit (`PLATFORM_JOB_STALE_AFTER_MIN_M1`, `_M2`, `_M3`). The engine already writes a `stale` event on the job; this is the same condition sent to you. Raised from chunk B2.

**What to do:** open the stuck-jobs list in the admin console, look at the module's health and the job, and decide: wait, cancel, or fix the module. Nothing is done to the job for you.

### `module_down`

**Raised when:** a module (verify, send-managed or send-byo) did not answer its health route for the configured number of probes in a row. Raised from chunk B2.

**What to do:** check that module's own log and host, restart it if it is stuck. Jobs of that module wait and nothing is lost; they resume when it answers.

### `balance_drift`

**Raised when:** the scheduled check of the credit balances found a row where a balance does not equal what the ledger adds up to. Raised from chunk B2.

**What to do:** do not edit a balance or a ledger row (the ledger is append-only and the balance has one writer). Read `platform.balance_drift`, find the ledger rows of that user and module, and treat it as an incident: something wrote outside the ledger, or the database was changed by hand.

### `m3_sync_stuck`

**Raised when:** a user's wanted module 3 state (enabled or suspended) has not been seen in module 3 within the configured time. Raised from chunk B2.

**What to do:** open the module 3 sync page of the admin console (`GET /v1/admin/m3/sync?only=diverged`), check that module 3 is reachable and that the platform's operator key for it is the right one.

### `leader_lost`

**Raised when:** this instance lost the leader lock, or no instance has led for the configured time. The loops (entitlement expiry and reconcile, the job engine) run only in the leader. Raised from chunk B2.

**What to do:** check that at least one platform instance is running and can reach the database. A leader that went away is replaced by a standby within seconds; if none comes, restart an instance.

### `break_glass_on`

**Raised when:** module 3's credential break-glass route (the route that can show one mailbox's SMTP password, `ADMIN_BREAK_GLASS=enabled` in module 3) has been **enabled** for longer than `PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES` (120 by default). Every platform instance asks module 3 every `PLATFORM_BREAKGLASS_PROBE_SECONDS` (60) whether the route is there, by a read-only request that sends no credential and cannot reveal anything (a `GET` of the route, which module 3 answers `405` when the route exists and `404` when it does not). The first time it finds the route on, it logs a warning; while it is on, the admin console shows a banner on every page (`GET /v1/admin/me` and `GET /v1/admin/modules/health` carry `break_glass`). Key `break_glass_on`; severity `critical`; `detail` has `minutes_on` and `after_minutes`. A module 3 that cannot be reached is reported as `unknown`, never as off.

**What to do:** if you meant to use the break-glass, finish and turn it off: remove `ADMIN_BREAK_GLASS` from module 3's environment and restart module 3, then check the audit log of the platform and module 3's account history for what was revealed. If you did not enable it, treat it as a break-in: it is switched on only by editing module 3's environment.

### `disk_near_full`

**Raised when:** the disk that holds the data of the host is fuller than the configured share. Raised from chunk B2.

**What to do:** free space or grow the disk before the database stops accepting writes; check backups and logs first, they are the usual cause.

### `db_connections_near`

**Raised when:** the database connections in use are past the configured share of the database's limit. Raised from chunk B2.

**What to do:** look for a runaway query or an instance that holds too many connections; add capacity or lower pool sizes before new requests start to be refused.

### `panic_switch`

**Raised when:** the panic switch, or the kill switch of one module, was thrown. You are told at once. Raised from chunk B2 (the switch itself is chunk B1).

**What to do:** confirm that someone meant it (the audit log says who). The runbook says how to look at what was halted and how to resume; nothing sent so far is lost.

### `test`

**Raised when:** an administrator sends a test alert (`POST /v1/admin/alerts/test`, next section). The key is fresh every time, so the dedupe never swallows it; severity `warning`; `summary` says it is a test.

**What to do:** nothing; it proves that the path from the platform to your receiver works.

## Testing the webhook

1. Set `PLATFORM_ALERT_WEBHOOK_URL` (and, preferably, `PLATFORM_ALERT_WEBHOOK_SECRET`) on every instance and restart. The log says `alerts are delivered to a webhook` with the host, or `alerts are only logged` when no address is set.
2. As an administrator (signed in with the second factor), call `POST /v1/admin/alerts/test` (the API directly or, when it offers one, the admin console; see [`admin-api.md`](admin-api.md)). The answer is `{"queued":true,"delivery":"webhook"}` or, with no address, `{"queued":true,"delivery":"log_only"}`. Delivery is asynchronous: look at your receiver, and at the log of the instance that took the request.
3. Check the signature with the snippet above. An administrator action writes an `alert.test` row in the audit log (who, when, with which reason) before anything is sent.
4. A test alert with the queue full answers `{"queued":false,"delivery":"webhook","reason":"queue_full"}`: the receiver is stuck or very slow.
