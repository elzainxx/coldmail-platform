# Phase 8 — Hardening and launch (the final phase): spec

Roadmap: [`coldmail-platform-build-plan.md`](coldmail-platform-build-plan.md). Previous: [`phase-7-spec.md`](phase-7-spec.md) (platform code `031fd35`, docs `0f3faa6`; verify `8aa147c`, send-managed `0065533`, send-byo `1637aec`). One phase, one session (resumable from this file alone), one report. Evidence is run ids. **The phase is verified in three parts, each on its own head (A, B, C), then a final head with all eight workflows plus the deploy-bundle, restore-drill, load and clean-install jobs.** When it ends, what is left anywhere is the owner's real-world actions and future work recorded as such.

**How to resume:** read this file, `git log` on the branch `p8-platform` of `coldmail-platform` and the Status column below; the chunk after the last CLOSED one is next. The scratch folder `p8-scratch` beside the parent checkout (agent briefs, a verified gitleaks) is deleted at the end.

## Chunks

| # | Chunk | Exit check | Status | Evidence |
|---|---|---|---|---|
| A1 | A cancel of a big job reaches a terminal state within 60 s for 100,000 rows (cause found and fixed; a dial-backed target with an alert) | `jobs` scope, a 100,000-row cancel | OPEN | |
| A1b | The verify-cancel browser test is fixed at its cause: 10 of 10 consecutive runs, no retry, no weakened assertion | a browser job of ten repeats | OPEN | |
| A2 | Admin enrolment: the web never enrols a first factor; one-time short-lived enrolment code (create-first-admin, later by an admin); an admin session counts only when the platform itself verified it | db-tests, e2e, an API sweep | OPEN | |
| A3 | Admin sign-out is immediate (server-side session list checked on every admin call); the recommended user token lifetime is 15 minutes | db-tests, e2e | OPEN | |
| A4 | Break-glass: off in production; startup warning, console banner and an alert after a dial while on; incident procedure in the runbook | go, e2e | OPEN | |
| A5 | Module 1 operator API (nodes, warm-up cap, live dials), audited in module 1 and in the platform, wired into the console | module 1 CI, e2e against the real node stack | OPEN | |
| A6 | Part A verified on its own head | eight workflows + scopes | OPEN | |
| B1 | Panic switch and per-module kill switches: lossless halt and resume in each module | scopes, counted at the sink | OPEN | |
| B2 | Observability: JSON logs with request ids (no secret: canary scan), a metrics endpoint, the alert set to a webhook | e2e or harness, each alert received | OPEN | |
| B3 | Backups and the restore drill (database, master key, pepper): a restore from backup alone passes | `restore` scope | OPEN | |
| B4 | Security review of the public surfaces: rate limits, headers, govulncheck, npm audit, image scan; findings of medium or higher fixed | go, web, gates, e2e | OPEN | |
| B5 | Load test at realistic sizes on the runner; the numbers recorded | `load` scope | OPEN | |
| B6 | Part B verified on its own head | eight workflows + scopes | OPEN | |
| C1 | The production deployment bundle (`deploy/`) and the CI job that brings it up from nothing and smoke-tests it | `deploy` job | OPEN | |
| C2 | The runbook, the go-live checklist, the onboarding runbook, the terms-disclosure drafts | `platform-check`, `gates` | OPEN | |
| C3 | A clean install reproduced from the docs alone, commands extracted from the docs | `install` job | OPEN | |
| C4 | Everything closed: open decisions closed or moved to `future-work.md`, the not-checked list holds owner actions only, build plan P8 done, final `OWNER-ACTIONS.md`, parent re-pinned, only `main` everywhere | `check-verified-heads` | OPEN | |
| C5 | Final verification: all eight workflows on the final code head plus the deploy, restore, load and install jobs and the fault proofs of the new gates | `check-verified-heads` | OPEN | |

## Decisions taken (one line each; none is irreversible unless it says so)

### Part A

1. **A big cancel.** The target is a dial: `PLATFORM_CANCEL_TARGET_SECONDS` (default 60). A job that is `cancelling` for longer is a `job_cancel_slow` alert (the alert engine of decision 6) and a `stale` event; the cause is found by running the 100,000-row case in the `jobs` scope with the platform's non-request log lines and the module's state printed on failure.
2. **Admin sessions are the platform's own.** `platform.admin_sessions(session_id, admin_id, created_at, expires_at, revoked_at)`: a row exists only when the PLATFORM verified the admin's second factor (`POST /session/mfa/verify` for a user that is an active administrator, with a factor the platform itself enrolled: decision 3), keyed by the `session_id` claim of the new aal2 token. **Every admin route requires `aal2` AND a live row for the token's `session_id`** (not revoked, not past `expires_at`; `PLATFORM_ADMIN_SESSION_HOURS`, default 12; the row's check is in the admin store's transaction like the admin check). Sign-out (`/session/logout`) revokes the row first, so an admin token used after sign-out is refused at once; so is a token whose session the platform never saw (an attacker who enrols an authenticator against GoTrue directly with the password gets an aal2 token the platform does not honour). A refresh keeps the session id and so the row.
3. **Admin enrolment codes.** `platform.admin_enrolment_codes(id, admin_id, code_hash, created_at, expires_at, used_at, issued_by)`: one code per admin at a time, 128 bits, shown once, stored as SHA-256, valid `PLATFORM_ADMIN_ENROL_CODE_MINUTES` (default 30), single use. `platform-migrate create-first-admin` prints one; an administrator issues one for a new administrator (`POST /v1/admin/admins`, `POST /v1/admin/admins/{id}/enrolment-code`, reason required, audited, the code returned once). `POST /session/mfa/enroll` for a user that is an administrator REQUIRES a valid code in the body (`enrolment_code`); the enrolment records `platform.admin_factors(admin_id, factor_id, created_at, verified_at)`; the code is consumed when the first verify of that factor succeeds. An administrator with no registered factor can do nothing in the admin area but enrol with a code; a used, expired or foreign code is refused; reissuing a code removes the administrator's registered factors and revokes their sessions. A user who is not an administrator is not enrolled by the web at all.
4. **User token lifetime.** `Docs/install.md` recommends a 15-minute Supabase JWT expiry (a refresh is silent since Phase 7).
5. **Break-glass is off.** Production sets nothing; the platform probes module 3 at start and every minute (a `GET` of the route answers 405 when mounted and 404 when not) and shows `break_glass: on|off` in the admin health; while it is on: a log warning at start, a banner on every admin page, and an alert once it has been on for `PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES` (default 120). The incident procedure is in the runbook (enable, restart, act, disable, restart, review the audit).
6. **Alerts** (Part A builds the engine, Part B the conditions): `internal/alerts` sends JSON to `PLATFORM_ALERT_WEBHOOK_URL` (https, or http on a private address; empty = alerts are logged only), optionally signed (`PLATFORM_ALERT_WEBHOOK_SECRET`, HMAC-SHA256 in `X-Alert-Signature`), deduplicated by key within `PLATFORM_ALERT_DEDUPE_MINUTES` (default 30), at most one in flight, a failed delivery is retried and logged, never blocking a loop. Conditions run in the leader's loop.
7. **Module 1 operator API** (additive, module repo `coldmail-verify`): routes under `/v1/admin/` authenticated by an operator key (hashes in env, as modules 2 and 3), audited in module 1 (an append-only table with the caller's `requested_by` fields), idempotent per action; node list/drain/quarantine/unquarantine/re-audit, the warm-up cap, and a live dial table for the dials module 1 can reload without a restart (the list is in module 1's docs; every other dial stays restart-only and the console says so).

### Part B and C

(filled while building)

## Findings and things noticed

- **A1, the cancel of a 100,000-row job.** Two causes in module 1, found in this order. (1) The cancel swept every unclaimed row in ONE statement inside the request; the platform's 15 s attempt timeout cancelled the request, the transaction rolled back (the cancel mark with it) and the next tick started again: a livelock. Fixed in module 1 (ADR-0025: the mark is committed first, the sweep runs in chunks of 5,000 inside a time budget, a maintenance loop finishes it): module 1 CI [ci 46219574724](https://github.com/elzainxx/coldmail-verify/actions/runs/46219574724) shows a 100,000-row cancel answered in 2.7 s, status read 237 ms, 100 result pages with a median of 12 ms, and a control that replays the old single statement under a deadline and keeps nothing. (2) With that fixed, the first end-to-end proof (stage J8 of the `jobs` scope) showed the platform recording 93,803 results in one 8.8 s step, and then 6,157 rows that module 1 holds neither cancelled nor settled for 360 s. The database diagnostics added to J8 named the cause: module 1's drainer claim (`UPDATE ... WHERE id IN (SELECT ... ORDER BY ... FOR UPDATE SKIP LOCKED LIMIT 10)`) was one active statement for 29 s and then 49 s, because on a table bulk-loaded seconds earlier (no statistics) the planner turned the `IN (subselect with LIMIT)` into a nested-loop semi join that re-runs the subselect for every outer row, locking rows as it goes; the cancel sweep skips locked rows, and no claim ever finished (`settled=0`). The claim is rewritten as a MATERIALIZED CTE (module 1, round 2; see the chunk row for the run).
- **A2/A3 test gaps found by the runner.** The sweep over the admin routes no longer saw the removal of the assurance (`aal2`) check, because a token without a live session is refused first; two cases (aal1 and no-claim tokens whose session IS live) were added so the fault is seen again, and the three fault patches that the new guard code rotted (`p2/install-doc`, `p7/admin-active-check`, `p7/admin-mfa-gate`) were regenerated from the committed files.
- **Seven agents in one tree** worked: the cost was selftests that read exact lines of `tests/harness/run.sh` (three stage selftests read the lines the restore scope edited: the restore scope's switches now sit on lines and a block of their own).

## Not checked (named owner or phase)

(filled when the phase ends: only owner actions remain)
