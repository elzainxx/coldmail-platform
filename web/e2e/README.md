# The browser end-to-end tests

Playwright specs (`*.spec.ts`) that drive the built web app in Chromium against the real stack. They run in the harness scope **`e2e`** (`tests/harness/e2e/stage.sh`, `tests/harness/docker-compose.e2e.yml`, dispatched from the `harness` workflow) and nowhere else. A developer's machine usually has no Docker, so **the GitHub runner is the evidence**; locally you can only type-check (`npm run typecheck`) and list (`npm run e2e:list`, no browser, no stack: the `web` workflow does this on every push to keep the specs loading).

## What the stack is

Everything is on the harness's private network (`internal: true`, no published port). The browser container is inside it.

| Name (inside the network) | What |
|---|---|
| `https://app.harness.test` | the platform: the built app, `/session/...`, `/v1/...`, `/u/<token>` (one origin) behind a TLS sidecar (nginx, a per-run **self-signed** certificate; the config sets `ignoreHTTPSErrors`). There is no `/config.json`: the browser is given no key and talks to this origin alone (the page's `connect-src` is `'self'`) |
| `https://auth.harness.test/auth/v1` | a real, digest-pinned GoTrue, at the path a hosted Supabase project serves it at; the issuer of every token. **The platform calls it, server to server; the browser never does.** The test runner opens an invite link at it (that is GoTrue's own `/verify` page) and nothing else |
| `http://smtp-ctl:8025` | the controllable SMTP sink's control API (what modules 2 and 3 deliver to) |
| `http://e2e-mail:8025` | the API of the Mailpit that GoTrue's own mail goes to (the admin console's invite, the recovery mail): `E2E_MAIL_URL`, read by `support/mail.ts`. Plain SMTP on 1025, no TLS, no credential, nothing else delivers there |
| modules 1, 2, 3 | real, unmodified, with their workers; module 1 asks a **fixture DNS** and its vendor fallback is **on**, wired to module 1's own ZeroBounce stand-in |

The engine runs with a 200 ms tick, so a small job finishes in seconds. Nothing reaches the internet.

## Environment (read lazily by `support/env.ts`; `--list` needs none)

`E2E_BASE_URL`, `E2E_GOTRUE_URL` (an invite link and the check of a mail's link only), `E2E_ANON_KEY` (public by design; no spec sends it: only the platform holds it now), `E2E_SINK_URL`, `E2E_MAIL_URL` (GoTrue's mail sink: `support/mail.ts`), `E2E_M3_SINK_HOST`, `E2E_FIXTURES`, `E2E_ARTIFACTS_DIR`, `E2E_SHOTS_DIR`. No service-role key, JWT secret or database credential is in the container: a spec cannot make users or write the database (the stage did, before the run).

## The users (`support/users.ts`, from the fixtures file the stage wrote)

| tag | funded | use it for |
|---|---|---|
| `a` | 100000 credits at module 1 and at module 2, module 3 enabled, a sending account at module 2 | the main user of most specs |
| `b` | the same | the **other** user of the cross-user specs (A must never see B's jobs, accounts, suppressions or results, in the UI and in the API) |
| `c` | the same | the one spec that opens an **invite link in the browser** and sets a password on the screen. Nothing in the helpers ever opens `c`'s invite |
| `s` | nothing: no credits, no entitlement, no sending account | the error states (a low balance, module 3 not enabled, no sending account) |

Every user has an `invite_link` (minted by GoTrue's admin route; open it with `page.goto(link)`: GoTrue verifies it and sends the browser to the app with the session in the URL fragment, which is what the invite screen consumes) and a per-run `password`. `ready(request, 'a')` gives a signed-in session **without a screen** (it signs in at the platform's `POST /session/login`; the first time it opens the invite WITHOUT a browser and sets the password with the invite's own tokens at `POST /session/set-password`); it keeps no state, so call it at the top of any test. The `Session` it returns is the **access token** alone: the refresh token is the platform's httpOnly cookie, which no helper reads. `bearer(session)` is the header of an API call. For a spec that signs in **through the screen**, use the user's `email` and `password` (call `ready` first for `a`, `b` and `s`, so the password exists).

**The users are shared by the whole run** (one worker, files in order): their balances, jobs, suppression lists and module 3 accounts accumulate across specs. Do not assume an empty state; make your own data (unique recipients, below) and assert what changed. Specs must not depend on the order of the files.

## Data

`support/data.ts`: `recipients(tag, n)` makes `<tag>-01@example.test`... (**unique to a spec**, so another spec's unsubscribe cannot suppress them and the sink can be read for them alone), `sendCsv`, `csv`, `csvFile`, `fixturePath`. The files of `fixtures/`:

| file | what the stack makes of it (derived from the harness's own proofs; the first run confirms each) |
|---|---|
| `verify-list.csv` (12 lines: `email,first_name,company`) | 1 malformed line (`not-an-address`), 1 repeat (`ANA@...` of `ana@...`), 10 to check. `*@free.example.test` (4): has an MX, so **risky / plausible**, free. `*@d1..d4.example.test` (4): no MX in the fixture DNS, so **invalid / no_mx**, charged. `valid+e2e0000N@provider.example.test` (2): routed to the vendor stand-in, which answers valid: **risky / externally verified**, charged at the vendor's price. The vendor is ON, so the preview of a customer who has not opted out is **2 credits per row** and 1 per row for one who has (settings: vendor opt-out) |
| `send-list.csv` (`email,first_name,topic`) | six recipients the sink accepts, except `bounce@example.test` once the spec sets `sinkMode(request, { reject_rcpt: ['bounce@example.test'] })` (a 550 at RCPT TO: a bounce). A blank `first_name` or `topic` takes the template's fallback |
| `suppression-import.csv` (`email`) | 3 addresses, 1 repeat, 1 invalid: the import's `added`, `already_there` and `invalid` |

A send job's recipients may be any address: the senders relay through the user's account to the sink, nothing resolves the recipient's domain.

## Sending: modules 2 and 3 and the sink (`support/sink.ts`)

* Module 2 needs nothing from the screens: users `a`, `b`, `c` already have a dedicated pool and an account that names the sink.
* **Module 3 account through the screens** (A7/A10): host `E2E_M3_SINK_HOST` (`10.smtp-ctl.example.test`, a private-looking alias of the sink: the account verifies), port `1025`, any username and secret (the sink accepts any credential), and a From address **`...@example.test`**: the From-gate runs in **enforce** against a fixture DNS where `example.test` is aligned (the screen shows the aligned result). A From domain outside the fixture (for instance `x@unaligned.test`) is **not** aligned: use it for the other From-gate result. Module 3 sends on one lane with at most a second between two sends.
* **Bounces, deferrals and slowness** are the sink's mode, per recipient: `sinkMode(request, { reject_rcpt: [...] })`, `defer_rcpt`, and `data_delay_ms` with `delay_recipients` (a message to those recipients stays in flight that long: the window a pause or a cancel needs; 2 to 3 seconds each). The mode REPLACES the previous one: put the default back with `sinkMode(request, {})` when you are done. **Never reset the sink** (`POST /api/reset`): other specs' messages are in it.
* **The unsubscribe link of a message**: `const [m] = await waitForMessages(request, address)`, `unsubscribeLink(await rawMessage(request, m.seq))`, then `page.goto(link)` in the BROWSER (it is under `https://app.harness.test/u/<token>`). The next job of the same user excludes that address (suppressed).
* The sender's `Message-ID`, `To`, `Subject` and bodies are in the raw message; `headerOf(raw, 'Subject')` unfolds a header.

## The three helpers every screen spec uses

* `shot(page, 'job-detail-running')` (`support/shots.ts`): a full-page PNG under `E2E_SHOTS_DIR`, uploaded with the run. One name per main screen and state, lower case, digits and hyphens. The stage fails a run with fewer pictures than `E2E_MIN_SHOTS`.
* `expectNoA11yViolations(page)` (`support/axe.ts`): axe-core, WCAG 2 A and AA, contrast included, **fails on any violation**. Call it once the screen has settled (data in, spinner gone). `exclude: ['[data-testid=preview-frame]']` leaves the sandboxed preview of a user's own HTML out; never exclude the page.
* `expectNoInternalWords(page)` (`support/copy.ts`): the readable text of the page (and the attributes a screen reader speaks) holds none of the words of `web/src/copy/internal-words.json`. **That file is a STUB until the lead replaces it** (an array of strings, or an object with `words`).

## Rules for a spec

* Find elements by **role and accessible name taken from the copy catalogue** (`web/src/copy`), never by CSS class. `data-testid` only for the ones the spec lists (`job-row-<id>`, `job-status-<id>`, `balance-<module>`, `sample-<n>`, `preview-frame`, `results-row-<ordinal>`, `account-row-<id>`, `suppression-row-<n>`).
* **No `test.skip`, `test.fixme`, `test.only` or `test.fail`**: a test that cannot run FAILS. The stage refuses a report with a skipped test and `forbidOnly` refuses an `only`. A paired control (a check that must fail on a bad page) belongs next to each check, as in `smoke.spec.ts`.
* **Never put a token, a key, an invite link or a password in an assertion message or a `console.log`**: they are secrets of a throw-away stack and the stage refuses a run whose output holds a secret or anything shaped like a JWT. Compare booleans and statuses (`expect(x === y, 'what it means').toBe(true)`), not values.
* Wait for what you assert (`expect(locator).toHaveText(...)`, `expect.poll(...)`), never for a fixed time; a job moves within seconds, a pause or cancel needs a send in flight (the sink's `data_delay_ms`).
* One worker, no retry: a flaky test is a failed test.
* **A test that is accused of flaking is proved by a repeat, not by a rerun** (Phase 8, chunk A1b): dispatch the `harness` workflow with `-f scope=e2e -f e2e_repeat=10 -f e2e_grep=<a part of that one test's title>`. The stage then runs only that test, ten times, with `--retries=0 --workers=1`, and is green only if all ten passed at their first attempt (`E2E-REPEAT: 10 of 10 executions passed (retries 0)`; a retry is a failure). Every execution of a test must be able to run again on a stack the earlier ones used: make your own data per execution (`test.info().repeatEachIndex` is the number of the execution) and put back what you changed.
* A test that needs more credits than the stage gave (the longest verification list reserves about 200,000) adds them **through the admin grant route** (`grantCredits` in `support/cross-api.ts`, as `adminToken(request, 'b')`), never by SQL: the ledger and the audit log stay honest. `support/big-list.ts` makes the 100,000-line list of the verification-cancel test and counts its results (its unit tests run with `npm test`).

## What the stage checks around the run (`tests/harness/e2e/stage.sh`)

The specs are listed first (`E2E_MIN_TESTS`, **raise it as specs land**: it is the scope's own floor and it is not in `tests/floors-harness.txt`), then run; the stage reads `results.json` (`check-report.mjs`: nothing failed, nothing skipped, nothing flaky, as many ran as were listed), at least `E2E_MIN_SHOTS` pictures exist, and every file of the artifacts directory (the zipped traces unpacked) is read for the run's infrastructure secrets (the directory is emptied on a hit). The services' logs and the run's own output are read for secrets and JWT-shaped strings. The traces of a FAILED test hold the test users' passwords and tokens by nature (Playwright records requests and typed values): they belong to a stack that is gone when the run ends.

## Not covered by this scope

Chromium only; a self-signed certificate and no real edge; GoTrue's mail goes to a plain-SMTP sink of the scope (`e2e-mail`: a real mail provider, TLS to the mail server, a bounce and a real inbox are not covered), and only TOTP is exercised of the second steps; a fixture DNS for module 1 and for the From-gate; the sink, never a real mailbox provider; one worker.

## The administrators (`support/admin.ts`)

Phase 7, and since Phase 8 eight. The stage makes the administrators beside the five users, **after** the users (so the acting admin of every credit grant stays the one stage 4b made). Each is a GoTrue login with a minted password and a confirmed address (GoTrue's admin `POST /admin/users`: they sign in at once, there is no invite to open), a `public.users` row, and a `platform.admins` row with a display name, made by the harness's superuser. **No TOTP factor exists at the start** (the specs enrol one: the enrolment screens are exercised). They are in the fixtures file under `admins`; `admin('a')` returns one, `admins()` all.

**Phase 8: the web enrols nobody but an administrator with a one-time code** (Docs/session-api.md), and the platform counts only the sessions it verified itself. So the stage also writes, for each administrator whose `code` is `live` or `expired`, a row of `platform.admin_enrolment_codes` (the platform keeps only the SHA-256 of the code; the stage computes it itself, so the code is on no command line), and puts the code in the fixtures file as `enrolment_code` (32 lower-case hexadecimal characters; the platform and the screen accept it in any case, with or without the groups of four). A live code lasts eight hours; an expired one was made two hours before the run and ended an hour before it (the table refuses a later change of the end, so the past is written at the insert). **A code is a credential of the run**: it is never in an assertion message, a log line or a picture (the stage reads every log and the run's own output for it; the specs that type one keep their traces off, because a trace of a failed test would hold what was typed). The stack sets `PLATFORM_ADMIN_ENROL_ATTEMPTS` to 100 (default 5): every request of the run comes from one address and the specs refuse many codes on purpose, and the lock itself is proved by the platform's own tests, not by this scope.

| tag | state | second step | e-mail, display name | use it for |
|---|---|---|---|---|
| `a` | active | `enrol`, live code | `e2e-admin-a@example.test`, "E2E Admin A" | the admin of the screen specs: enrols **through the enrol screen** (`enrolMfa(page, 'a')`: its own code, then the picture, then the first code), or through the platform's route by whichever helper needs it first (the access sweep sorts before the screen specs) |
| `b` | active | `enrol`, live code | `e2e-admin-b@example.test`, "E2E Admin B" | the second admin and **the reader of the audit log** (`audit.ts` signs in as `b`; it enrols through the platform's route, with its code, when nobody has, and a spec that signs `b` in through a screen uses the secret the helper kept). Two names in the log; one open impersonation per admin |
| `nomfa` | active | `never`, no code | `e2e-admin-nomfa@example.test`, "E2E Admin NoMfa" | an administrator who **never** has a factor: its aal1 session must be refused the admin area and the admin API (`mfa_required`), and the enrol screen asks for a code it does not have. No helper enrols it (`adminToken` throws; its aal1 token for the refusal is `(await login(request, 'nomfa')).access_token`) |
| `disabled` | `disabled_at` set | `enrol`, no code | `e2e-admin-disabled@example.test`, "E2E Admin Disabled" | refused everywhere as a non-admin (`forbidden`), **whatever its token**. The platform enrols it for nobody (`enrol_forbidden`), so a valid aal2 token of a disabled admin is made the way an attacker would, **at the login service directly** (`aal2AtTheLoginService`, `support/enrolment.ts`). The login service takes ONE enrolment of a login at aal1 (a second is 403 `insufficient_aal`: run 46257096661), so the first spec that needs the token enrols it (admin-access.spec.ts) and keeps the factor (memory and a mode-600 file in the container, like the platform-enrolled secrets); every later one answers that factor's challenge. Only `disabled` and `att` are enrolled this way. The row is made active and then disabled by an UPDATE, as an owner would |
| `c1` | active | `enrol`, live code | `e2e-admin-c1@example.test`, "E2E Admin C1" | `admin-enrolment.spec.ts`: enrols **through the screen** (a wrong code, then its own in the platform's spelling, the picture and the key, a wrong first code, the right one), and its code is then used up. Another administrator's code for a refusal test |
| `c2` | active | `enrol`, live code | `e2e-admin-c2@example.test`, "E2E Admin C2" | `admin-enrolment.spec.ts`: refused `c1`'s code like a wrong one, enrolled with its own through the platform's route (twice before the first verification: the code is kept unused until then), then the code is a used one |
| `late` | active | `never`, expired code | `e2e-admin-late@example.test`, "E2E Admin Late" | a code that ended before the run began: refused exactly like a wrong one |
| `att` | active | `never`, no code | `e2e-admin-att@example.test`, "E2E Admin Attacker" | a password and nothing else: the person who knows an administrator's password. Refused every kind of code with one answer; enrols an authenticator at the login service directly and gets a genuine aal2 token that the platform still refuses everywhere |

Helpers (`support/admin.ts`; re-read the header of the file for the rules):

* `signInAs(page, who)`: the sign-in page with the admin's password; waits for the dashboard. The admin area is entered afterwards and asks its code there.
* `enrolMfa(page, tag?, { code? })`: the enrol screen is showing: types the administrator's one-time enrolment code (the fixture's, or `code`), reads the secret the screen then shows (`data-testid=mfa-secret`), types the current code, confirms, waits for the screen to close, **returns the secret** (and keeps it under `tag`). `typeEnrolmentCode` and `finishEnrolment` are its two halves, for a spec that checks something between them.
* `answerMfa(page, secret)` / `signInWithMfa(page, who, entry, secret?)`: the code screen; `entry` is a path (`page.goto`, which a reload-proof session survives) or a function that clicks to the admin area.
* `adminToken(request, who)` / `adminApi(request, who)` / `api(request, token, headers?)`: an aal2 access token **without a screen** (`POST /session/login`, then `GET /session/me` to ask where the PLATFORM says the second step stands, then `POST /session/mfa/enroll` with the one-time code when it says "enrol" and `POST /session/mfa/verify` for the factor it names), cached until shortly before it ends, and the calls of the admin API with it (`get/post/put` and the `*Json` forms that throw naming the call, the status and the platform's error code). Pass `{ 'X-Impersonation': id }` as `headers` to act as an impersonating admin.

The sweep of the whole admin table (`support/admin-sweep.ts`: `sweep`, `offenders`, `refusedAs`, `reachedHandler`) is shared by `admin-access.spec.ts` and `admin-enrolment.spec.ts`; the refusals of an enrolment are compared as structures (`refusalOf`: status, word, sentence, details: never the request id) by `support/enrolment.ts`.

The users `a`, `b`, `c`, `s` are the ones the console acts on (and `n`, the one `admin-enrolment.spec.ts` makes an administrator through the console and deactivates again) (their balances, jobs and module 3 state are shared by the whole run: make your own data). To disable, enable or invite without disturbing the other specs, **invite a new address from the console** (`e2e-<something unique>@example.test`) and act on that user.

## The second step (TOTP): `support/totp.ts` and the replay rule

TOTP is RFC 6238 on `node:crypto` (HMAC-SHA1, 30-second steps, 6 digits). Its unit tests (`totp.test.ts`, the RFC's appendix B vectors and their controls) run with the app's own tests (`npm test`, the `web` workflow): `vite.config.ts` includes `e2e/support/**/*.test.ts`, never the `*.spec.ts`.

* **GoTrue v2.198.0, read from its source** (`internal/api/mfa.go`, `verifyTOTPFactor`): a code is valid for the server's previous, current and next step (a skew of one) and **there is no replay check**: nothing records that a code was used. The helper is stricter on purpose: `freshCode(secret)` never hands out the same step twice for one secret in one process (current step, then the next, then the previous one while at least ten seconds of the current step are left); when all were used it waits for the next step to begin (up to 30 s, only for a fourth code of one secret within a minute). **Every code a helper types or sends comes from `freshCode`**; a spec that needs a code calls it, never `totpAt`.
* **The secret is kept for the run**, in memory and in a mode-600 file in the runner container's `/tmp` (`rememberSecret`/`mfaSecret`/`needSecret`): Playwright starts a new worker after a failed test and a secret held only in memory would fail every later admin test. The file is never an artifact and goes with the container.
* **GoTrue ends the user's other sessions below aal2 when a factor is verified.** Finish the browser's code screen (`answerMfa`) **before** you take `adminToken` for the same admin, or the token's verification ends the browser's pending aal1 session. An aal2 session is never ended by another sign in.
* **The windows of this stack** (docker-compose.e2e.yml): `PLATFORM_ADMIN_MFA_FRESH_SECONDS=30` (the dial's own minimum: the break-glass needs a TOTP verification at most 30 s old, so a spec types a fresh code and acts at once, and waits 35 s to prove `mfa_stale`) and `PLATFORM_IMPERSONATION_MINUTES=2` (a read-only view as a user ends 2 minutes after it began, by the database's clock: a spec waits for it, whole minutes are the dial's unit).
* Module 3's break-glass route is switched on in this scope only (`ADMIN_BREAK_GLASS=enabled` on module 3); module 2's operator key is the platform's alone (`PLATFORM_M2_ADMIN_TOKEN`): neither is in the runner's environment.

## The audit log (`support/audit.ts`)

Every admin write leaves one row (decision 10 of `Docs/phase-7-spec.md`); the e2e suite drives each action once and reads its row through the admin API, as admin `b`.

```ts
const mark = await auditMark(request)                      // before the action: the newest row's id
// ... the admin acts (the screen or the API) ...
const rows = await expectAudit(request, { action: 'credits.grant', admin: 'a', targetUser: user('s').id, reasonContains: 'e2e', after: mark })
expect(rows.every(detailsHoldNoAddress)).toBe(true)         // details hold ids and counts, never an address
await expectNoAudit(request, { action: 'user.disable', after: mark })   // the control: a refused action leaves no row
```

`after` keeps an earlier test's row from satisfying a later one (the log is shared by the whole run). `auditRows(request, filter)` pages through `GET /v1/admin/audit` (`admin_id`, `user_id`, `action`, `entry_type`, `from`, `to`). A row is visible as soon as the action's answer came (it is written in the action's own transaction): nothing polls. Failures name the action, the admin's tag and counts, never a detail.

## GoTrue's mail (`support/mail.ts`)

The admin console's invite is a mail: the platform asks GoTrue's admin `POST /invite`, GoTrue mails the link. In this stack GoTrue's SMTP host is `e2e-mail` (a Mailpit of the scope's own, plain SMTP), so a spec **reads the invite from its API**:

```ts
const before = await mailCount(request, address)           // before the click that sends the invite
// ... the console invites `address` ...
const link = await actionLink(request, address, 'invite', { after: before })
await page.goto(link)                                      // GoTrue verifies it and sends the browser on to the app with the session in the URL fragment
```

`actionLink(request, address, 'recovery', ...)` reads the recovery mail of "forgot password" the same way (GoTrue sends at most one recovery mail a second to one user here). The link is returned, never printed or put in a message; `linkOf` checks it starts with `E2E_GOTRUE_URL` (a link under another host means GoTrue was given another external URL). The stage's own users and administrators send **no** mail (their invite links are minted, `fixtures.users.*.invite_link`), and the stage proves the whole path once before any spec runs (it invites `e2e-mailcheck@example.test` through GoTrue and reads the mail back).

## The session and the admin API specs (chunk C13, part 1)

Three files prove the exit criteria of Part 0.1 (the session) and of the admin API on the real stack. None of them drives an admin screen (the screen specs do); `session.spec.ts` drives only the sign-in screens.

| File | Tests | What it proves |
|---|---|---|
| `session.spec.ts` | 10 | a reload on each of the seven main screens (the heading, `POST /session/refresh` 200 and a rotated cookie, the API answers); sign out, Back, reload show the sign-in page and nothing of the app; the cookie's attributes and the page that cannot read it; the stolen-cookie replay (401 `no_session` after sign out, 200 while the session lives: on a throw-away session of user b), and GoTrue's own refusal of the old access token after the sign out; the three CSRF walls of `/session/refresh` and `/session/logout`, each alone, with the cookie untouched; a GET is 405 and never the app, an OPTIONS never a preflight; no token in storage or markup and no request to the sign-in service; forgot password, same answer and a mail only for the known address |
| `admin-access.spec.ts` | 6 | EVERY route of `Docs/admin-api.md` is swept with no token and a bad token (401), a plain user (403 `forbidden`), the disabled administrator at aal1 and at aal2 (403 `forbidden`), the administrator with no factor (403 `mfa_required`), and administrator `a` at aal2 (the handler is reached; the audit log shows the sweep wrote nothing but the export's own row); the number of routes and what the sweep does not check are printed |
| `admin-enrolment.spec.ts` | 13 | Phase 8 (the web enrols nobody but an administrator with a one-time code, and the platform counts only the sessions it verified itself): a password alone enrols nothing (one answer for a missing, empty, wrong and malformed code; `GET /session/me` says "enrol"; every route of the table refuses its aal1 token and writes nothing; the screen's one neutral sentence); a plain user and a disabled administrator are `enrol_forbidden` whatever the body (control: an administrator gets the other word); a code made for another administrator, an expired code and a missing one are refused with the very status, word, sentence and details of a wrong one, the right code enrols, its first verification gives a session the platform holds, and the code is then used up; through the screen (the picture and the key come only after the code, a wrong first code is refused, axe); the attacker's path (an authenticator enrolled at the login service directly gives a genuine aal2 token that every route still refuses); sign out is immediate (a token copied from the network is refused the moment the person signs out) and a second tab shows the sign-in screen, not a spinner; and the console's administrator management in two browser windows (add: the code is shown once in one read-only box and is gone when it is closed; the new administrator enrols; a new code removes the authenticator and ends the sessions; a deactivation makes the next call fail; the audit rows under the acting administrator, with no code in them). Traces and failure pictures are off for the whole file (a code typed into a page would be in them) |
| `admin-breakglass-banner.spec.ts` | 3 | Phase 8: module 3 runs with its credential reveal ON in this scope, so the platform says `on` and every admin page carries one bar (axe, a picture); the answers of `GET /v1/admin/me` and the health screen rewritten on their way to the page show that `off` and `unknown` have no bar, `unknown` is its own mark and never the word for off, and `on` shows the bar again; the test alert (a reason of two letters is refused inline and sends nothing; the sentence says how it was handed on; the `alert.test` row under the acting administrator holds a key and a delivery and nothing else) |
| `admin-actions-audit.spec.ts` | 19 | each audit action driven ONCE against a throw-away target and its row read as admin `b`: the action, `E2E Admin A` by id and name, the kind, the target user, the target, the reason, details without an address; a refused call writes no row; the three content views (the row is written no later than the answer); the three job moves; the read-only view, with `content.impersonated_view` (one row per content route and target, none for a repeat or for metadata); the export; the module operations (two rows, `requested` then `done`) and a dial that is read back from the module's own summary; every action of the closed list seen at the end |

* **The route table and the closed list of actions are CONSTANTS** (`support/admin-contract.ts`) because this container mounts `web/` alone and `Docs/` is not in it. `support/admin-contract.test.ts` (vitest, `npm test`, the `web` workflow checks the whole repository out) reads `Docs/admin-api.md`, `Docs/phase-7-spec.md` and the `Action...` constants of `internal/admin` and fails when they differ from the constants in either direction; `internal/adminapi/docs_test.go` holds the document to the Go route table. A new route or action fails a unit test first, then the specs sweep or drive it. `AUDIT_ACTION_DRIVEN_BY` says which spec drives each action (`m3.break_glass.reveal` is the break-glass spec's: the closing test of `admin-actions-audit.spec.ts` judges only its own).
* **The throw-away targets**: a user invited from the console (`e2e-adm-<run>@example.test`, signed in through the invite mail), a module 2 send job of user b (slowed by the sink, ended in `afterAll`), module 2's account and pool of user c and one dial (each undone in a `finally`), and the cost of `m2_bounced` (changed and changed back). The first group and the job group are `describe.serial` (each test needs what the one before left; a failure skips the rest of THAT group), the rest are independent.
* **The aal2 sweep is safe** because every write handler validates before it changes anything and the sweep sends `{}` to an id nobody has; the test reads the log before and after to prove it.
* `support/admin-flows.ts`: `claimsOf(token)` (the `aal` of a token, for a boolean), `rowsAfter(request, mark, filter)` and `rowsAfterExceptExpiry` (the rows written after a mark; the second leaves out the `impersonation.end` the platform writes on its own clock when a window runs out).

## Flows (`support/flows-*.ts`: sign in, verify job, send wizard, messages at the sink)

Reusable steps of `login.spec.ts`, `verify-job.spec.ts` and `chained-send.spec.ts`. Every control is found by role and accessible name from the copy catalogue (`import { t } from '../src/copy/index.ts'`); the only selectors that are not a role plus a name are the listed test ids and one attribute (`chooseVerification` picks a verification's radio by its value, the job id, because its name is a time two verifications can share).

**The session is the platform's httpOnly cookie (the access token is in memory): `page.goto` and a reload KEEP the user signed in** (the app asks `POST /session/refresh` before it shows anything), and only a sign out (or an ended session) takes the cookie away. A fresh test context has no cookie, so `signIn` is for a page that is not signed in yet. After `signIn`/`openAs`, move by the navigation (`goTo(page, 'jobs')`; it is faster, not required); a recipient's own page (an unsubscribe link) is opened in a second page of the same context (`context.newPage()`), which shares the cookie. A test that needs to look at the page BEFORE the app shows a screen holds the first question back with `page.route('**/session/refresh', ...)` (see `sandbox.spec.ts`).

| File | What it gives |
|---|---|
| `flows-data.ts` | `runId()` (6 hex characters, new on every call: `recipients('cs' + runId(), 4)`), `parseCsv` (RFC 4180, for a downloaded file), `fmt`, `numberIn`, `escapeRegExp`, `must` |
| `flows-ui.ts` | `openAs(page, request, 'a')` (the user's password through the API, then the sign-in SCREEN), `signIn`, `signOut`, `goTo`, `settled(page, 'name')` (no spinner, `expectNoInternalWords`, axe with the sandboxed frames left out, a picture), `shotFrame` (a picture of one frame: a full-page picture shows a sandboxed frame empty), `readBalance`, `chooseCsv` (the file chooser), `stat`/`statNumber`/`statNote`/`unitCost` (the figures of a preview), `confirmNow`, `openConfirmedJob`, `createVerifyJobFromCsv`, `waitForJobStatus` (ends at once when the job ended in another state), `readResultRows`, `downloadResults`, `resultsFileNamePattern` |
| `flows-send.ts` | the four steps of New send job (`chooseSender`, `chooseVerification`, `chooseUnknown`, `chooseListFile`, `continueTo`, `writeMessage`, `toPreview`, `stepHeading`, `sampleHeading`) and the wording of the recipient's own pages (`UNSUBSCRIBE_PAGE`: they are the Go service's static HTML, not the catalogue) |
| `flows-mail.ts` | `readSinkFor(request, address, { count })`: the message(s) of ONE recipient, parsed (subject, decoded text and HTML parts through 8bit, quoted-printable and base64, the count of `List-Unsubscribe` and `List-Unsubscribe-Post` headers, `unsubscribeUrl()`); `sinkCount` |
| `flows-api.ts` | the starting points that are not the subject of the spec: `finishedVerification(request, session, rows, key)` (draft, preview, confirm, wait), `draftVerification`, `balances`, `suppressionsMatching`, `waitForJobEnd` |

Facts the specs rely on, and that are easy to forget:

* **A send chained to a finished verification keeps the merge data of the list it was verified from** (valid, risky and unknown rows keep their `fields`; an invalid row never carries any; the job lists the NAMES in `merge_fields`, which the authoring palette offers). So `{{first_name}}` is the recipient's own, and a field with no fallback leaves out exactly the rows whose cell is empty. The chained specs build their verified list on the spot (`chainedList`: unique recipients, a `first_name` column empty for ONE risky row); `fixtures/verify-list.csv` belongs to `verify-job.spec.ts` and is not changed for them.
* **One active job per user and module**: a spec waits for its job to end before it makes the next one of the same kind, and a spec that confirms nothing leaves its draft let go (back to the message, or never confirmed).
* **The unsubscribe route is rate limited per client address (30 a minute, one bucket behind the edge)**: a spec opens at most a few links.
