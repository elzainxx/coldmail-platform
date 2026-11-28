# Phase 7 — Session fix, suppression ruling, Admin console: spec

Roadmap: [`coldmail-platform-build-plan.md`](coldmail-platform-build-plan.md). Previous: [`phase-6-spec.md`](phase-6-spec.md) (platform code `c0d1a4e`, docs `bbbb050`; verify `8aa147c`, send-managed `0065533`, send-byo `67a7e15`). One phase, one session, one report. Evidence is run ids; the verified head and its runs are cited here when the phase ends.

## Chunks

| # | Chunk | Exit check | Status | Evidence |
|---|---|---|---|---|
| C1 | Session on the server (Part 0.1): `internal/gotrue` and `internal/session`, routes `/session/*`, httpOnly `__Host-` refresh cookie, access token in memory, CSRF on the cookie routes, logout revokes at GoTrue, the browser no longer talks to GoTrue (CSP `connect-src 'self'`) | go unit tests, e2e | OPEN | |
| C2 | The web app on that session: boot refreshes silently, reload keeps the session, logout then back and reload shows nothing, invite and recovery links, forgot password, password change, TOTP enrol and verify screens | web tests, e2e | OPEN | |
| C3 | Suppression removal without a warning (Part 0.2); the history row stays | web tests, db-tests, e2e | OPEN | |
| C4 | Admin foundation: migration `platform_0023`, `internal/admin` core (active-admin check in the store on every call, the one audit writer), token claims `aal` and `amr`, admin authentication (aal2), `is_admin` in `GET /v1/me`, the route sweep | db-tests, go, e2e | OPEN | |
| C5 | Users (invite, list, search, detail, disable, enable), credits (grant, adjust, ledger), module 3 entitlements (enable with an optional date, disable, wanted against observed), unit costs (edit, history), the audit log (search, CSV export) | db-tests | OPEN | |
| C6 | Monitoring: all jobs live and filterable, a job's items and outcomes, content inside the 7-day window with the audit row written first (same transaction); acting for a user (cancel, pause, resume) | db-tests, e2e | OPEN | |
| C7 | Read-only impersonation: record, expiry by the database clock, header on the user routes, every write refused in the store layer (all writers, by an AST-checked table) and by an HTTP backstop; the sweep over every user write route | db-tests, go | OPEN | |
| C8 | Module operations: health and readiness of the modules, the platform's own loops, stuck and stale jobs; module 2's pool and accounts; module 1's nodes; the quarantine lists; config dials (read and edit, each change audited) | e2e against the real modules | OPEN | |
| C9 | Module 3 credential break-glass: own route and screen, reason, second confirmation, MFA re-entered at that moment, audited before the reveal, shown once, never logged or cached | go, e2e | OPEN | |
| C10 | Web admin: shell, users, credits, entitlements, unit costs | web tests, e2e | OPEN | |
| C11 | Web admin: monitoring, audit log, acting for a user, the impersonation banner | web tests, e2e | OPEN | |
| C12 | Web admin: module operations and the break-glass screen | web tests, e2e | OPEN | |
| C13 | The `e2e` scope extended: GoTrue with TOTP, an admin user with a TOTP factor, the module operator tokens, one spec per exit criterion, screenshots of every admin screen | `harness` scope `e2e` | OPEN | |
| C14 | One review pass over the session, the admin authentication, the audit-first path, impersonation and the break-glass | findings fixed | OPEN | |
| C15 | Final verification (eight workflows once on the final code head, the `e2e` scope, fault proofs of the gates the phase changed), build plan P7 done, parent re-pinned | `check-verified-heads` | OPEN | |

## Decisions taken (one line each; none is irreversible unless it says so)

### Part 0 — the session

1. **The browser stops talking to GoTrue.** Every sign-in step goes through the platform's own routes under `/session/` (same origin). The browser holds no key at all (no anon key, no `/config.json`), and the CSP says `connect-src 'self'`. The Go service calls GoTrue server to server with `PLATFORM_GOTRUE_URL` (it replaces `PLATFORM_PUBLIC_SUPABASE_URL`, which the browser needed and nothing does now) and the public anon key `PLATFORM_PUBLIC_SUPABASE_ANON_KEY` (kept, now used by the service alone).
2. **The refresh token lives in one cookie**: `__Host-coldmail_rt`, `HttpOnly; Secure; SameSite=Strict; Path=/`, no `Domain` (the `__Host-` prefix makes the browser refuse anything else), `Max-Age` `PLATFORM_SESSION_MAX_DAYS` (default 30, renewed at each rotation). The access token is in the response body and in memory only. A reload calls `POST /session/refresh` and gets a new access token, so it does not sign the user out; while that one call runs the app shows a neutral loading state, never the sign-in page.
3. **CSRF on the cookie routes (`/session/refresh`, `/session/logout`): three independent walls**, each tested alone: `SameSite=Strict`; the `Origin` header (when present) must equal the public origin (`PLATFORM_PUBLIC_BASE_URL`, else the request's own host) and a `Sec-Fetch-Site` other than `same-origin` or `none` is refused; and a custom header `X-Platform-Csrf: 1` is required (a cross-site form or a simple fetch cannot add it without a CORS preflight, which the service never answers). A refusal is `403 csrf_refused`, the cookie untouched. Routes that take a Bearer token are not cookie routes and need none.
4. **Logout revokes at GoTrue.** `POST /session/logout` refreshes with the cookie's token (so it holds an access token of that session), calls GoTrue's `/logout?scope=local`, clears the cookie with `Max-Age=0` and answers 204; afterwards the old refresh token is refused by GoTrue (the replay test). A refresh that GoTrue refuses clears the cookie and answers 401. Two refreshes of one token at once (two tabs, a reload during a silent refresh) share one GoTrue call (single flight), because GoTrue's reuse detection would otherwise end the session.
5. **GoTrue's words never reach the browser.** `internal/gotrue` maps every answer to a closed set of classes (`invalid_credentials`, `session_expired`, `weak_password`, `rate_limited`, `unavailable`, `mfa_invalid_code`, `link_invalid`, …); the platform's error envelope and the copy catalogue carry the wording.
6. **Invite and recovery links.** GoTrue's link ends at the app with the tokens in the URL fragment. The app posts them once to `POST /session/set-password` together with the new password; the service sets the password (GoTrue `PUT /user` with that access token), rotates the refresh token and sets the cookie. The fragment is removed from the address bar before anything else happens (as before).
7. **Suppression removal (owner ruling, Part 0.2):** allowed for every entry with no warning, no confirmation text about the source, a plain action like any other. The append-only history row (who, when, the original source) stays: it is a record, not a warning. **The owner acknowledged that re-mailing an address that unsubscribed itself is the user's legal responsibility.**

### Part 1 — the admin console

8. **Who is an admin:** a row in `platform.admins` with `disabled_at IS NULL`, **and** an access token whose `aal` is `aal2` (a TOTP factor verified in this session), **and** an active user. All three are judged on every request; the admin row is read in the store layer (`internal/admin`: a plain read of `platform.admins` inside the transaction of every call, because `platform_app` holds no UPDATE on that table and a row lock would need it) so a disabled admin is refused at once, and the database's own trigger (`FOR SHARE` on the admin row, on every audit write) refuses a disabled admin's audit row and waits for a concurrent disabling. A non-admin gets `403 forbidden` whatever its token (nothing about MFA is revealed to it); an admin without aal2 gets `403 mfa_required`. The UI shows the admin area only when `GET /v1/me` says `is_admin` and the session is aal2.
9. **MFA is Supabase TOTP, proxied.** `/session/mfa/enroll` and `/session/mfa/verify` (Bearer) call GoTrue's factor routes; the verify route runs challenge and verify in one call and returns the aal2 session (and the new cookie). Enrolling is open to any signed-in user; only admins are *required* to have it.
10. **One audit writer, reason always.** `platform.admin_audit.reason` is NOT NULL and non-blank in the database, so every admin write carries a reason: required from the admin (3 to 500 characters) for anything that changes money, access, a module or a job, and a fixed text (`monitoring view`, `audit export`) for the read-only kinds. Money adjustments already get their audit row by trigger (`ledger.adjustment`); the API writes no second one. Details are JSON with ids and counts only, never an address, a secret, a template or a message.
11. **Content views are audited first, in the same transaction.** Every route that returns an address of a user's list, a template, merge data or a rendered message (`entry_type = content_view`) opens a transaction, inserts the audit row, then reads and returns; if the insert fails the transaction is rolled back and the answer is `503 audit_unavailable` with no content. A test forces the audit insert to fail and asserts no content byte is returned. A job's metadata (status, counts, charges) is not content and is not audited as a view.
12. **Impersonation is read-only and bounded.** `POST /v1/admin/impersonations {user_id, reason}` writes a row in `platform.impersonations` (admin, user, reason, started, expires = start + `PLATFORM_IMPERSONATION_MINUTES` default 30, ended) and an `impersonation.start` audit row in one transaction; one active impersonation per admin; the target must be an active non-admin user. The app then sends `X-Impersonation: <id>` with the admin's own Bearer token on the user routes; the middleware accepts it only for the same admin, aal2, not ended, not expired by the database clock. The request then acts as the target user with a read-only marker in its context. **Every store method that writes calls `actor.RequireWritable(ctx)` first** (jobs, suppressions, settings, the module 3 account calls), a Go test lists every exported method of those stores, requires each to be classed read or write, and requires each write to call the guard; an HTTP backstop refuses any method other than GET and HEAD under impersonation as well; the sweep drives every non-GET route of the user API. Start and end are audited (`impersonation.end` carries the count of requests served). **A read that returns the user's content** (a job's template, the addresses of its results and its results file, the suppression list, module 3's accounts) **writes one `content_view` row `content.impersonated_view` BEFORE the handler runs** (target the job, or the viewed user for a list; reason `impersonated view`; details the window id and the route pattern), at most once per window, route and target in five minutes by the database clock, and fails closed (`503 audit_unavailable`, no handler); reads of metadata (the job list, events, settings, balances, `/v1/me`) are not audited. (The independent review found that auditing only start and end let an admin read every address of a job through the window without a row: decision 11 now holds for impersonation too.)
13. **Acting for a user is its own action**, not impersonation: `POST /v1/admin/jobs/{id}/cancel|pause|resume {reason}` runs the job store's move with actor kind `admin` and `acting_admin_id` (the columns exist since `platform_0011`), and writes the audit row in the same transaction.
14. **Module operator tokens never leave the server.** Each module's operator token is a dial of the platform (names in the module section), used only by `internal/modops`; nothing in a response, a log line or an audit row carries one. The admin API answers module failures as `502 module_failed` with a module name and a closed reason, never the module's text.
15. **Config dials: read and edit through the module's own admin API; the audit row carries the dial name, the old and the new value** (never a secret value: a dial the module marks secret shows only that it is set). A change is verified by reading it back before the answer says it took effect.
16. **Break-glass (module 3 credentials) is separate from monitoring**: its own route, reason, a typed second confirmation (the account id), an access token whose latest TOTP verification is at most `PLATFORM_ADMIN_MFA_FRESH_SECONDS` (default 120) old (read from the token's `amr` claim, so the admin re-enters a code on the screen first), the audit row written first (if it fails, nothing is asked of the module), the secret returned once with `Cache-Control: no-store`, never held in a variable that outlives the response, never logged, never put in an audit row. A test greps the platform's log and the audit rows for the secret.
17. **Invites** go through GoTrue's admin route with a server-side service key (`PLATFORM_GOTRUE_SERVICE_KEY`; without it the invite answers `503 invite_unavailable`); the `public.users` row is created in the same call with GoTrue's user id as `id` and `auth_user_id` (as the first-admin command does), so the invited user can sign in the moment they set a password. Disabling sets `public.users.is_active = false` (every request re-reads it, so the effect is immediate) and revokes nothing at GoTrue.
18. **Admin screens use operator vocabulary** (module names, unit ids, job statuses) but never a module's raw text, a stack, a secret, or an address outside a content view; the copy catalogue holds one wording per admin error code and the same gate fails on a code without one. The user-screen deny-list of internal words applies to the user app only.

## API contract

Errors keep the one envelope `{"error":{"code","message","request_id"}}`. Every admin route needs `Authorization: Bearer` and the checks of decision 8. Lists take `?cursor=&limit=` (limit 1 to 200, default 50) and answer `next_cursor` (empty at the end). `reason` is a string of 3 to 500 characters (trimmed). New codes (each in `Docs/admin-api.md`, in the classify table and in the copy catalogue): `forbidden`, `mfa_required`, `mfa_stale`, `reason_required`, `audit_unavailable`, `impersonation_read_only`, `impersonation_invalid`, `impersonation_active`, `already_exists`, `invite_unavailable`, `module_failed`, `module_unconfigured`, `csrf_refused`, `no_session`, plus the existing `validation_failed`, `not_found`, `conflict`.

### Session (same origin; JSON; `Cache-Control: no-store`)

| Route | Auth | Request | Response |
|---|---|---|---|
| `POST /session/login` | none | `{email, password}` | `200 {access_token, expires_in, aal, factors:[{id,type,status}]}` and the cookie; wrong credentials `401 invalid_credentials` (one answer for every cause) |
| `POST /session/refresh` | cookie + CSRF | — | the same body; `401 no_session` clears the cookie |
| `POST /session/logout` | cookie + CSRF | — | `204`, cookie cleared, session revoked at GoTrue |
| `POST /session/forgot` | none | `{email}` | `202` always (no answer about the address) |
| `POST /session/set-password` | the link's tokens in the body | `{access_token, refresh_token, password}` | session body and cookie; `400 link_invalid`, `400 weak_password` |
| `POST /session/password` | Bearer | `{password}` | `204`; `400 weak_password` |
| `POST /session/mfa/enroll` | Bearer | — | `{factor_id, secret, uri, qr_svg}` (the QR is GoTrue's SVG) |
| `POST /session/mfa/verify` | Bearer | `{factor_id, code}` | session body (`aal: "aal2"`) and a new cookie; `400 mfa_invalid_code` |

### Admin (all under `/v1/admin/`)

| Route | Request | Response |
|---|---|---|
| `GET /v1/admin/me` | — | `{admin:{id,display_name}, aal}` |
| `GET /v1/admin/users` | `?q=` (address part) | `{users:[user], next_cursor}` where `user` = `{id,email,is_active,is_admin,created_at,balances:{m1:{available,reserved},m2:{available,reserved}},m3:{enabled,until,state},active_jobs}` |
| `GET /v1/admin/users/{id}` | — | `{user, m3:{enabled,until,wanted,observed,converged}, recent_jobs:[job]}` |
| `POST /v1/admin/users` | `{email, reason}` | `201 {user}` (the invite); `409 already_exists`, `503 invite_unavailable` |
| `POST /v1/admin/users/{id}/disable`, `/enable` | `{reason}` | `{user}` |
| `POST /v1/admin/users/{id}/credits/grant` | `{module:"m1"\|"m2", amount, reason, idempotency_key?}` | `{entry, balance}` |
| `POST /v1/admin/users/{id}/credits/adjust` | the same (credits removed) | `{entry, balance}` |
| `GET /v1/admin/users/{id}/ledger` | `?module=` | `{entries:[{id,module,kind,available_delta,reserved_delta,acting_admin:{id,display_name}\|null,reason,created_at}], next_cursor}` |
| `POST /v1/admin/users/{id}/m3/enable` | `{until?, reason}` | `{m3}` |
| `POST /v1/admin/users/{id}/m3/disable` | `{reason}` | `{m3}` |
| `GET /v1/admin/m3/sync` | `?only=diverged` | `{users:[{id,email,enabled,until,wanted,observed,converged}], next_cursor}` |
| `GET /v1/admin/unit-costs` | — | `{units:[{unit,module,description,cost,updated_at,changed_by}]}` |
| `PUT /v1/admin/unit-costs/{unit}` | `{cost, reason}` | `{unit}`; `m1_vendor` must stay above 1 |
| `GET /v1/admin/unit-costs/{unit}/history` | — | `{history:[{old_cost,new_cost,changed_by,reason,changed_at}]}` |
| `GET /v1/admin/jobs` | `?user_id=&module=&status=&q=` | `{jobs:[{id,user:{id,email},module,kind,status,created_at,updated_at,counts}], next_cursor}` (metadata, not audited) |
| `GET /v1/admin/jobs/{id}` | — | `{job, events:[…]}` (metadata) |
| `GET /v1/admin/jobs/{id}/items` | — | **content view** `{items:[{ordinal,email,outcome,charge}], next_cursor}` |
| `GET /v1/admin/jobs/{id}/content` | — | **content view** `{window:{open,expires_at}, template:{subject,html,text}\|null, merge_fields:[…]}` |
| `GET /v1/admin/jobs/{id}/items/{ordinal}/message` | — | **content view** `{open,subject,html,text}` (`open:false` after the 7 days) |
| `POST /v1/admin/jobs/{id}/cancel`, `/pause`, `/resume` | `{reason}` | `{job}` |
| `POST /v1/admin/impersonations` | `{user_id, reason}` | `201 {impersonation:{id,user:{id,email},expires_at}}` |
| `GET /v1/admin/impersonations/current` | — | `{impersonation\|null}` |
| `POST /v1/admin/impersonations/{id}/end` | — | `{ended:true}` |
| `GET /v1/admin/audit` | `?admin_id=&user_id=&action=&entry_type=&from=&to=` | `{entries:[{id,admin:{id,display_name},entry_type,action,target_type,target_id,target_user:{id,email}\|null,reason,details,created_at}], next_cursor}` |
| `GET /v1/admin/audit.csv` | the same filters | `text/csv` (through `csvsafe`); writes an `audit.export` row |

The module operations and the break-glass routes are in the next section.

### Audit actions (a closed list; the e2e suite drives each once and reads its row)

`user.invite`, `user.disable`, `user.enable`, `credits.grant`, `ledger.adjustment` (by the existing trigger), `m3.enable`, `m3.disable`, `unit_cost.update`, `job.cancel`, `job.pause`, `job.resume`, `impersonation.start`, `impersonation.end`, `audit.export`, `content.items`, `content.template`, `content.message`, `content.impersonated_view` (these four are `content_view`), the module operation actions and `m3.break_glass.reveal` (listed with the module section).

## Findings and things noticed (none blocks this phase)

(filled while building)

## Not checked (named owner or phase)

Real browsers other than the one Playwright image (owner); the public edge, TLS, DNS, the client address behind the proxy and rate limits on `/session/login` (P8); a real mail provider for the invite mail (owner smoke test); the wording of the terms about content monitoring (P8).
