# Runbook

**Status:** written in Phase 8 (chunk C2) from the code and the documents of the platform and its three modules. Every command was checked against the code or the document that defines it, and none was rehearsed on a real host: the first real install, upgrade and restore are the rehearsal, and this page is corrected after each. Dates are relative: L is the go-live day. Companion pages: [`go-live-checklist.md`](go-live-checklist.md), [`onboarding-runbook.md`](onboarding-runbook.md), [`install.md`](install.md), [`backup-restore.md`](backup-restore.md), [`alerts.md`](alerts.md), [`operations-metrics.md`](operations-metrics.md), [`admin-api.md`](admin-api.md).

This page is for the person who runs the platform: at 3 a.m. with an alert in hand, and on the day of a deploy or an upgrade. It says what to type and what you should see. It uses placeholders in angle brackets (`<domain>`, `<job id>`): replace them, and never paste a real secret into a chat, a ticket or a shell history. The words **operator** (you), **owner** (decides money, legal matters, keys and anything irreversible) and **module maintainer** (the person who knows a module's code; each module has its own repository and its own `Docs/operator-runbook.md`) are used throughout.

## 0. The first five minutes (the 3 a.m. card)

All `docker compose` commands run from the `deploy/` directory of the platform checkout on the VPS.

1. **Is everything up?** `docker compose ps`. Seven services should be `running` and `healthy`: `caddy`, `platform`, `m1`, `m2`, `m2-worker`, `m3`, `m3-worker`. A service that is restarting or `unhealthy` is where to look first.
2. **Does the public edge answer?** `curl -fsS https://<domain>/healthz` prints a small fixed JSON answer. It says the platform process is alive and nothing more.
3. **What does the platform itself say?** Sign in to the admin console (it needs your six-digit code), open **Modules**, and read *Module and platform health*: one row per module (alive, ready), the leader, the job engine, and the break-glass state. A red row names the module.
4. **What happened in the last quarter of an hour?** `docker compose logs --since 15m platform | tail -n 80`. Errors carry a `request_id`; one `grep` of it follows a request through the log (section 10).
5. **What does the alert say?** Find its `kind` in section 6 and follow that subsection. If it is not an alert but a customer's report, section 11 lists the usual failures.

If money looks wrong (a balance that does not add up), or a module is sending something it must not, **throw the panic switch first and think second** (section 5): it is lossless, it is reversible, and it is audited.

**Reading the database from the VPS.** The Supabase dashboard's SQL editor works for any read-only query below. From the VPS, the setup container carries `psql` and the migrating login (keep that password out of `deploy/.env` once the install is done, and type it into the shell only when you need it):

```
read -rs DB_MIGRATE_PASSWORD; export DB_MIGRATE_PASSWORD
docker compose --profile setup run --rm setup-psql -c "select count(*) from platform.balance_drift"
```

## 1. The map

| Service | What it is | Where it listens | State |
|---|---|---|---|
| `caddy` | the one public edge, automatic HTTPS | 80 and 443 (the only published ports) | certificates in the `caddy_data` volume |
| `platform` | the API, the web app, the job engine, the loops, the alert watch | 8080 inside; the metrics port 9100 when you switch it on | none of its own: the database |
| `m1` | module 1, verification (control plane) | 8080 inside | the database; the pepper and queue key in `deploy/.env` |
| `m2`, `m2-worker` | module 2, sending from the platform's own accounts | 8080 inside; the workers dial the control over mutual TLS | the database; `deploy/secrets/m2/` |
| `m3`, `m3-worker` | module 3, sending through the customer's own mailboxes | 8080 inside; same shape as module 2 | the database; `deploy/secrets/m3/` |
| the verifier node | the host that opens port 25 for module 1 | on its own host, reached over WireGuard | its own configuration |

Three networks: `edge` (Caddy and the platform), `internal` (no route to the outside: the platform to the modules, each worker to its control) and `egress` (outbound only: the cloud database, DNS, mail servers). Nothing but Caddy publishes a port.

**What is stored where, and what a loss costs.** The database (Supabase) holds everything that is data. `deploy/.env` and `deploy/secrets/` hold what the database cannot: the pepper, the queue key, the two master keys, the secrets, the certificate authorities. A host rebuilt from the repository with those two kept and the database intact is the same installation. The reverse is not true: see [`backup-restore.md`](backup-restore.md) for what each loss needs.

## 2. Deploy from nothing

Do the owner's part of [`go-live-checklist.md`](go-live-checklist.md) first (the Supabase project and its Auth settings, the domain, the host). Then, on the VPS (Linux with Docker and the Compose plugin version 2, ports 80 and 443 open, the domain's A record pointing at it):

**2.1 Get the code at a release, not at a branch.**

```
git clone <platform repository url> coldmail-platform
cd coldmail-platform
git checkout <release tag>
```

**2.2 Build every image from source at the pinned commits.** `deploy/build.sh` fetches the three modules at exactly the commits of `tools/modules.lock` and refuses to go on if one is not there, builds, tags each image with the commit it came from, and writes `deploy/.build/build-info.txt`. It refuses a checkout with uncommitted changes. Use a build without cache the first time:

```
BUILD_NO_CACHE=1 bash deploy/build.sh
```

**2.3 Make the secrets.** One command, once. It refuses to run if `deploy/.env` or `deploy/secrets/` already exists (replacing a pepper or a master key of a running installation would destroy data):

```
bash deploy/init-secrets.sh
```

It writes `deploy/.env` (mode 600) with every generated value (four database passwords, module 1's pepper and queue key, the platform's unsubscribe and key secrets, six bearer tokens with their hashes, two worker ids) and `deploy/secrets/m2/` and `deploy/secrets/m3/` (a private certificate authority, a control leaf, a worker leaf and a master key each). **Back up now, off this machine, before anything else:** `deploy/secrets/m2/kms-master.key`, `deploy/secrets/m3/kms-master.key` and `M1_PEPPER` from `deploy/.env`. These cannot be recreated; see section 8.6. Then move `ca.key` of each module off the machine (nothing mounts it).

**2.4 Fill in what only you know.** Edit `deploy/.env`. The generator leaves these empty: `PLATFORM_DOMAIN` (a name, not a URL), `ACME_EMAIL`, `DB_HOST`, `DB_MIGRATE_PASSWORD`, `PLATFORM_GOTRUE_URL` (with its `/auth/v1`), `PLATFORM_PUBLIC_SUPABASE_ANON_KEY`, `PLATFORM_JWT_ISSUER`, and one of `PLATFORM_JWKS_URL` or `PLATFORM_JWT_SECRET`. Also `PLATFORM_GOTRUE_SERVICE_KEY` if you want invitations (without it the console answers `503 invite_unavailable`), and `DB_PORT` and `DB_USER_SUFFIX` when you use the session pooler. The file `deploy/.env.example` says what each one is. Use the direct connection or the **session-mode** pooler for the database, never the transaction-mode pooler (the leader lock and the modules' singleton lock are session locks).

**A dial the bundle does not pass on.** The compose file gives the platform the settings named in `deploy/.env.example` (the alert webhook address and its secret, the metrics address, the backup marker and module 1's operator key are among them); every other dial of [`config-reference.md`](config-reference.md) keeps its default. To set one that is not passed on, add one line to the `platform` service of `deploy/docker-compose.yml` and one line to `deploy/.env.example`, and put the value in `deploy/.env`: the header of the compose file says the same. Check with `docker compose config --quiet` that the file still reads, and recreate the service.

**2.5 Run the database steps, in this order.** `deploy/setup.sh` runs them for you. These are the same steps by name, in the order [`install.md`](install.md) requires (the platform's chain first, because the modules refuse to migrate against a database that lacks the columns it adds):

```
docker compose --profile setup run --rm setup-psql -v ON_ERROR_STOP=1 -f /sql/preprovision.sql
docker compose --profile setup run --rm setup-platform
docker compose --profile setup run --rm setup-m1
docker compose --profile setup run --rm setup-psql -v ON_ERROR_STOP=1 -f /deploy-sql/m1-set-password.sql
docker compose --profile setup run --rm setup-psql -v ON_ERROR_STOP=1 -f /sql/postmodule1.sql
docker compose --profile setup run --rm setup-m2
docker compose --profile setup run --rm setup-m3
docker compose --profile setup run --rm setup-psql -v ON_ERROR_STOP=1 -f /deploy-sql/seed-workers.sql
```

Each step is idempotent; a repeat is safe. A step that fails stops the list: read its message, fix the cause, run it again. Check the platform's level with `docker compose --profile setup run --rm setup-platform status` (every version applied, none PENDING).

**2.6 The first administrator.** Create the person's login in the Supabase dashboard (Authentication, Users: an email and a password) and copy its id. Put the id in `AUTH_USER_ID` and the person's name in `ADMIN_NAME` in your shell, then:

```
docker compose --profile setup run --rm -T setup-platform create-first-admin --auth-user-id "${AUTH_USER_ID}" --display-name "${ADMIN_NAME}"
```

It prints **one enrolment code, once** (eight groups of four characters, valid 30 minutes by default). Copy it at once; it is stored only as a hash and appears nowhere else. Do not run this in a shared terminal recording or a CI log. The administrator signs in to the web app with the password, enters the code on the enrolment screen, scans the QR code with an authenticator app and enters the first six-digit code: **that last step completes the enrolment**. Until then the account is half-made. The command refuses to run once any administrator exists (an administrator makes the others, in the console: Administrators). If the code is lost or ran out, or the only administrator lost the authenticator, section 9 has the recovery.

**2.7 Start, in the right order.** The compose file makes the order: the three modules until healthy, then the platform, then Caddy; each worker after its control.

```
docker compose up -d --no-build --wait
```

`--wait` returns when every service is healthy, or fails and says which is not. The first start of Caddy fetches its certificate (HTTP-01 on port 80), which needs the domain's record to be right: `docker compose logs caddy` says what it is waiting for.

**2.8 Check it is alive.** Every line should be true:

- `docker compose ps` shows seven services healthy.
- `curl -fsS https://<domain>/healthz` answers, and `https://<domain>/readyz` is a 404 (it is never public, by design).
- You can sign in at `https://<domain>`, pass the six-digit code, and the console's *Module and platform health* shows module 1, module 2 and module 3 ready and this instance as leader.
- `docker compose logs platform | grep "job API mounted"` finds a line; `grep "unsubscribe link is not configured"` finds none (a send job cannot be confirmed without the link).
- The break-glass state reads **Off** (section 7).

**2.9 Close the install.** Remove `DB_MIGRATE_PASSWORD` from `deploy/.env` (it is the one privileged credential and no runtime service reads it). Export the key bundle and schedule the daily dump ([`backup-restore.md`](backup-restore.md), sections 4 and 5). Set the alert webhook and send a test alert (section 6, last paragraph). Run the rest of the checklist.

## 3. Upgrade

**The rule of order, always:** platform migrations first, then module 1's, then the install step after module 1, then modules 2 and 3, then the new images. The order is a requirement, not a habit ([`install.md`](install.md), "The platform's migrations run before the modules'").

**3.1 Read the pins.** `tools/modules.lock` has one line per module, `<repository> <40-character commit>`. A release moves these lines together with the platform. See what a release would change before you build it:

```
git fetch --tags
git diff HEAD <new release tag> -- tools/modules.lock
git log --oneline HEAD..<new release tag>
```

A module whose line did not change is not rebuilt in any way that matters. After a build, `deploy/.build/build-info.txt` lists the platform commit, the three module commits and the image id of every service; compare it with what is running (`docker compose images`).

**3.2 Before you start.** Take a fresh dump so that the first step back is recent: `bash deploy/backup/dump.sh` (with `/etc/coldmail/backup.env` loaded, [`backup-restore.md`](backup-restore.md) section 4). Read the release notes for a migration that refuses to run while a condition holds. Do not upgrade while an alert is open.

**3.3 Build, migrate, restart.**

```
git checkout <new release tag>
BUILD_NO_CACHE=1 bash deploy/build.sh
read -rs DB_MIGRATE_PASSWORD; export DB_MIGRATE_PASSWORD
docker compose --profile setup run --rm setup-platform
docker compose --profile setup run --rm setup-m1
docker compose --profile setup run --rm setup-psql -v ON_ERROR_STOP=1 -f /sql/postmodule1.sql
docker compose --profile setup run --rm setup-m2
docker compose --profile setup run --rm setup-m3
docker compose up -d --no-build --wait
unset DB_MIGRATE_PASSWORD
```

`setup-platform` with no argument is `up-and-set-password`: it applies the pending migrations and sets the runtime password again from `PLATFORM_APP_PASSWORD`. The step after module 1 is run again on every upgrade (it converges, and a release may add a function to it). Compose recreates only the services whose image or settings changed. The platform is briefly unavailable while it restarts: a running job simply goes on afterwards (the engine resumes from the database).

**3.4 How to tell it worked.**

- `docker compose ps`: seven services healthy; `docker compose images` shows the commits of `deploy/.build/build-info.txt`.
- `docker compose --profile setup run --rm setup-platform status`: nothing PENDING.
- The console's health page: three modules ready, a leader, break-glass off.
- `docker compose logs --since 10m platform | grep -i "error"` shows nothing new.
- A small real job of each kind goes to its end, as a throwaway customer would do it (the smoke test of [`go-live-checklist.md`](go-live-checklist.md)).
- No new alert in the hour that follows.

**3.5 If a module repository moved but the platform did not** (a release of one module only): the same steps; `build.sh` fetches the new pin, and only that module's image and its setup step change.

## 4. Rollback

**Images: yes.** Every build is tagged with the commit it came from. To go back to the previous release without rebuilding, point the plain name at the old tag and recreate the service:

```
docker image ls coldmail-platform
docker tag coldmail-platform:<old commit> coldmail-platform:latest
docker compose up -d --no-build platform
```

The same for a module image (`coldmail-m1`, `coldmail-m2`, `coldmail-m2-worker`, `coldmail-m3`, `coldmail-m3-worker`). Keep the images of the previous release on the host until the new one has run for a week: do not prune them (section 6, `disk_near_full`).

**Migrations: roll forward.** The rule is that a migration that has run on a database with real data is never undone; a defect is fixed by a new migration in the next release. The reasons are written into the files:

- `platform-migrate down <version>` exists but is for a rehearsal or a failed deploy. It needs `PLATFORM_MIGRATE_ALLOW_DOWN=true`, undoes exactly one version, and refuses while a higher version is applied (always newest first).
- Many down files **refuse by themselves** once the data they would destroy exists, and say so: the job lifecycle, job rows and results, the suppression flag, pause and cancel capabilities, template rows, user settings, the content retention, the suppression removal history, impersonations, the administrators' enrolment and sessions, and the switches (each refuses while its table holds a row, or a job that the older schema cannot hold). Two destroy money and audit history outright (the registry and ledger, and the suppression list with the audit log): they are never run against a database that holds real data.
- Module 1 has no down migrations at all; modules 2 and 3 have them for their own rehearsals. Treat all three as forward-only.

So a bad release is: **switch the affected module off if it harms** (section 5), **roll the image back** if the old image still works with the new schema (the release notes say whether it does: a migration that changed or removed something the old image reads makes rolling that image back unsafe, and then only the forward fix is open), and **fix forward**.

**The restore is the last resort**, for a loss of data and not for a bad release: PITR to a point before the mistake, or the dump and the key bundle into a fresh database. It loses everything written after that point (the platform's money is in the database: a restore is a decision of the owner). The procedure is [`backup-restore.md`](backup-restore.md), sections 3 and 6; the first drill on the real project turns its estimates into numbers.

## 5. The panic switch and the kill switches

Four switches, four database rows: **panic** halts new work in every module; **kill_m1**, **kill_m2** and **kill_m3** halt one. The full reference is [`admin-api.md`](admin-api.md), "Panic switch and kill switches"; this is the operator's view.

**When to throw one.**

- Throw **panic** when you do not yet know what is wrong and money or mail may be moving: a balance that does not add up (`balance_drift`), a break-in suspected (an engage or an admin session you did not make), a template that is wrong going out to real recipients, a module sending at the wrong rate.
- Throw **one kill switch** when one module is the problem: module 2 sending a wrong message, module 3 misbehaving, module 1 running up vendor spend.
- **Do not** use it to stop a module that is simply down (jobs wait for it, free, and resume by themselves) or for one customer (disable that user in the console; or cancel their job).

**How.** In the admin console, the panic and kill switches page: choose the switch, give a **reason** (3 to 500 characters; it goes into the audit log and to the owner's alert), confirm. The same acts are `POST /v1/admin/switches/{name}/engage` and `.../release` (names `panic`, `kill_m1`, `kill_m2`, `kill_m3`). Engaging an engaged switch, or releasing one that is off, is refused as a conflict and writes nothing. The switch is a row: it survives every restart and a second instance sees it within about a second.

**What each module does.** The platform stops feeding the module at once: its engine submits no further row and starts none of its jobs. Then, within `PLATFORM_SWITCH_RECONCILE_SECONDS` (5 by default), the leader sets the module's own dial so that it stops claiming work while it still accepts and finishes what it holds:

| Module | Dial set | Effect |
|---|---|---|
| module 1 | `frontdoor_mode` to `accept_and_defer` (live, no restart) | bulk jobs are still accepted and stored; the drainer leases nothing new; the items it already leased finish and settle once; a synchronous verify answers "paused" |
| module 2 | `dispatch_mode` to `accept_and_defer` | runs are still accepted and queued; nothing new is claimed or given to a worker; outcomes of mail that already left are still recorded |
| module 3 | `dispatch_mode` to `accept_and_defer` | the same, byte for byte |

The platform records what the dial held first and restores it on release; it never loosens a stricter value an operator set (a module already at `refuse_new` or `stopped` counts as halted, and a release leaves it alone). A module that is **down** when the switch is thrown is halted as soon as it answers.

**What the page shows, and what to wait for.** Each module's row says halted or not and whether it has **converged** (its dial reads back as halted). Wait until every halted module is converged; if one is not after `PLATFORM_SWITCH_CONVERGE_ALERT_SECONDS` (60) the critical alert `switch_not_converged` is raised (section 6). Until then the platform has stopped feeding the module but the module may still be claiming what it already holds.

**What users see.** A halted module: the app knows it from `GET /v1/me` (`halted` and `halted_modules`) and shows that new work is paused and offers no Start for that module (the exact wording of the banner is filled when the switch screen of the app is final). A confirm or a resume of a job of a halted module is refused with `503 platform_halted`. Drafts, previews, cancels, pauses and every read still work. Jobs already running **are not killed**: what a module had already claimed finishes and is reported and charged once.

**What it costs.** Nothing is lost, failed or sent twice. One consequence is visible to customers: a job that was confirmed and could not start during the halt keeps its credits and its slot until its start deadline (`PLATFORM_JOB_MAX_START_DELAY_MIN`, 30 minutes by default) and then **expires free**, its credits released; the customer starts it again. A halt longer than that expires every job that was waiting to start. Tell the affected customers.

**How to resume.** Release the switch (same page, a reason again). The platform puts the module's dial back, reads it back, and the engine starts the waiting jobs within a few seconds. Check: every module converged, the `panic_switch` alert for the release arrived, the console's jobs list moves again.

**If a switch will not take.** The most common cause is that the platform holds no operator credential for the module (`PLATFORM_M1_OPERATOR_KEY`, `PLATFORM_M2_ADMIN_TOKEN`, `PLATFORM_M3_ADMIN_TOKEN`): the platform still stops feeding it, but cannot stop it claiming, and `switch_not_converged` says `no_operator` in its detail. Fix the key (section 8.2) or set the dial by hand on the console's module settings page: the loop sees the value and stops alerting. As the hardest stop of all, `docker compose stop m2-worker m3-worker` ends sending at once; a send in flight is picked up again by the control when the worker comes back (the modules' own runbooks, "A worker died", describe it). Use the switch first.

## 6. Incidents: one entry per alert kind

An alert arrives as one JSON message at your webhook (or one line in the platform's log when none is set): `kind`, `key`, `severity`, `summary`, `detail`, `instance`, `at`. It carries no secret, address or message content. Every kind below has the same four parts: **what it means**, **how to confirm**, **what to do**, **when to escalate**. Escalating means the owner for money, legal and key decisions, and the module maintainer for a defect inside a module (the module's own `Docs/operator-runbook.md` is the reference there). The kinds are a closed list in `internal/alerts`; [`alerts.md`](alerts.md) is the reference for how each is raised.

### `job_cancel_slow`

**What it means.** A job has been `cancelling` for longer than `PLATFORM_CANCEL_TARGET_SECONDS` (60 by default). The job is not touched; the module's own answer ends a cancel. Warning.

**Confirm.** Open the job in the console (its id is in `detail`) and look at its module's health. Then read module 1's `cancel:` lines, which say how far each call got: `docker compose logs --since 30m m1 | grep -E "cancel"`. The line `cancel: job=<id> outcome=... remaining=<n>` names the rows still to sweep; `cancel-sweep: moved N unclaimed row(s)` says the maintenance loop is working; `cancel: slow chunk` or `cancel-sweep: maintenance pass FAILED` say where it is not. In the database, the number of unswept rows of a module 1 job should fall at every repeat:

```
docker compose --profile setup run --rm setup-psql -c "select count(*) from verify.work_items where job_id = '<job id>' and status in ('ready','waiting_retry')"
```

If module 1 has nothing left to sweep and the job still says `cancelling`, the time is in the platform's own step. The engine logs every step that takes longer than five seconds, once, with where the time went: `docker compose logs --since 30m platform | grep "took longer than the slow-step limit"`. The `phases` field lists the phases of the step in order (`cancel`, `module 1 listing`, `observe`, `finish`, each with its time). A `finish` of more than a few seconds is the platform's database and not the module: the statements that end a job count its rows against its results, and a job's rows and results are loaded seconds before they are counted, into tables whose statistics are a minute old, which once made one such statement take 40 seconds for 30,000 rows. Those statements no longer depend on the statistics, so a `finish` that is slow again means the database is overloaded or a transaction holds the job's rows: the `pg_stat_activity` query below shows it.

**Do.** A big cancel takes several calls by design (module 1 commits the cancel mark first, then sweeps in chunks); if the count falls, wait. A module that is down or paused holds the cancel back: restore it and the engine finishes the cancel by itself. If the count does not fall and the logs show no error, look for a long transaction that holds the rows (the sweep skips locked rows): `docker compose --profile setup run --rm setup-psql -c "select pid, now() - xact_start as age, state, left(query, 80) from pg_stat_activity where state <> 'idle' order by xact_start limit 10"`. Do not edit job rows or ledger rows by hand.

**Escalate.** To the module 1 maintainer if the module is healthy, no transaction is holding the rows and the count has not fallen for fifteen minutes (module 1's runbook sections on a slow cancel and on how the drainer claims work).

### `job_stale`

**What it means.** A running job made no progress (no row handed over, no result recorded) for longer than its module's limit (`PLATFORM_JOB_STALE_AFTER_MIN_M1`, `_M2`, `_M3`: 30, 15 and 15 minutes). The engine already wrote a `stale` event on the job; the alert is that observation. Nothing is done to the job. Warning.

**Confirm.** Console, Modules, *Stuck and stale jobs*: the job, its owner, how long idle. Then the module's row in *Module and platform health*.

**Do.** Decide in this order. (1) Is the module down or not ready? Fix it (`module_down`); the job resumes. (2) Is a switch engaged for that module (section 5)? A halted job raises no stale event, but check anyway. (3) Is module 2 or module 3 at a `dispatch_mode` of `refuse_new` or `stopped`, or are all of the customer's mailboxes paused or on hold (module 3 shows *waiting for capacity*)? The module's account list in the console says; fix the cause or tell the customer. (4) Is the job engine running? The health page's `engine` row says `running`; an instance started with `PLATFORM_JOB_ENGINE_ENABLED=false` that wins the leader lock holds every job where it is: restart it with the engine on. (5) If none of that, cancel the job from the console (a reason is required; the customer sees that an administrator took the step) and let the customer start again.

**Escalate.** To the module maintainer when the module is healthy, nothing above applies and the job stays idle for twice its limit.

### `module_down`

**What it means.** A module failed its liveness or readiness probe three times in a row (`PLATFORM_ALERT_MODULE_DOWN_PROBES`, about 90 seconds). Jobs of that module wait, free, and resume when it answers; nothing is invented. Critical.

**Confirm.** `docker compose ps` for the service; `docker compose logs --since 15m <m1|m2|m3>`; the console's health row says which check is false (`db`, `singleton_lock`; module 1 also `pepper` and `queue`).

**Do.** `docker compose restart <service>` once. Module 1's readiness is all-or-nothing on `TM_QUEUE_ADDR_KEY`: a module 1 that is alive and not ready usually lost its queue key or its pepper (check `deploy/.env` is intact and was not edited). A module 2 or 3 control that is not ready on `singleton_lock` means a second control holds the database lock: there must be exactly one (never scale `m2` or `m3` above one). A module that cannot reach the database: check the Supabase project's status and the host's outbound network. A host out of memory (a service killed): `docker compose ps` shows restarts; section 12 has the sizes.

**Escalate.** To the module maintainer if a restart does not bring it back twice, or if it crash-loops; and to the owner if the cause is the database provider.

### `balance_drift`

**What it means.** The live check found a row in `platform.balance_drift` (a balance that does not equal what the ledger adds up to) or in `platform.reserve_overdrawn` (a reserve settled for more than it held). Any row at all. Critical. The ledger is append-only and the balance has exactly one writer, so a row means something wrote outside the ledger, or the database was changed by hand.

**Confirm.**

```
docker compose --profile setup run --rm setup-psql -c "select * from platform.balance_drift"
docker compose --profile setup run --rm setup-psql -c "select * from platform.reserve_overdrawn"
```

The alert names the check and the module and never a user; these views list them.

**Do.** **Do not edit a balance or a ledger row** (they refuse it, and an attempt hides the evidence). Throw the kill switch of the module named in the alert, or the panic switch if you do not know (section 5): it stops new reserves while you look. Read the ledger rows of the user and module (console, Users, the user, Ledger) and the audit log around the time the row appeared; list who has database access and what changed the database (a hand-run statement, a restore, a migration that ran). Write down what you find before changing anything.

**Escalate.** At once, to the owner: this is a money incident. A correction is a new ledger row made through the console's credit adjustment with a reason, decided by the owner after the cause is known. A restore (PITR) is the owner's decision.

### `m3_sync_stuck`

**What it means.** A customer's wanted module 3 state (enabled, suspended or expired) was not seen in module 3 within `PLATFORM_ALERT_M3_SYNC_MINUTES` (15). The danger is real: a user whose access was ended may still be sending, because the suspend did not reach module 3. Warning.

**Confirm.** Console, Users, *Module 3 sync* (the users whose wanted state differs from the observed state; the API route is `GET /v1/admin/m3/sync?only=diverged`). The health page's `entitlement_sync` row shows `config_fault` while module 3 refuses the platform's key. `docker compose logs --since 15m platform | grep -i "m3"`.

**Do.** Check module 3 is up (`module_down`) and that `PLATFORM_M3_ADMIN_TOKEN` in `deploy/.env` is the plaintext of a key whose hash module 3 holds in `ADMIN_API_KEY_HASHES` (section 8.2). The reconcile loop retries every `PLATFORM_M3_RECONCILE_INTERVAL_SEC` (5) and converges by itself once the cause is fixed. If someone who must be stopped is still sending while module 3 cannot be reached, engage `kill_m3` (section 5) or disable the user in the console.

**Escalate.** To the module 3 maintainer if module 3 answers and still contradicts the platform after the key is right.

### `leader_lost`

**What it means.** Two alerts of this kind. **Lost** (warning): this instance lost the leader lock it held; a loss the next tick made good is still counted. **None** (critical, key `leader_lost:none`): no instance has led for `PLATFORM_ALERT_NO_LEADER_SECONDS` (120), or the database cannot be asked. The loops (entitlement expiry and reconcile, the job engine, the alert watch's books) run only in the leader, so with no leader nothing settles and nothing expires.

**Confirm.** `docker compose ps platform`; `docker compose logs --since 15m platform | grep -i "leader"` (the lines `this instance is now the leader`, `lost the leader lock`, `another instance holds the leader lock`); the health page's `leader` row. Who holds the lock, from the database (exactly one row means one leader):

```
docker compose --profile setup run --rm setup-psql -c "select a.application_name as leader, a.pid, a.backend_start from pg_locks l join pg_stat_activity a on a.pid = l.pid where l.locktype = 'advisory' and l.granted and l.objsubid = 1 and ((l.classid::bigint << 32) | l.objid::bigint) = 7200000002"
```

**Do.** With one instance, **Lost** followed by a regained lead is a blip of the database session (the provider's maintenance, a pooler restart): note it, and watch for a repeat. **None** means the platform cannot reach its database or the process is down: `docker compose restart platform`, then check the connection string is a direct or session-mode one (a transaction-mode pooler cannot hold the lock). Check the Supabase project's status.

**Escalate.** To the owner if it repeats more than twice a day (a provider problem or a connection-limit problem: see `db_connections_near`).

### `break_glass_on`

**What it means.** Module 3's credential reveal route has been enabled for longer than `PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES` (120). It is off in production; only editing module 3's environment turns it on. Critical.

**Confirm.** The console shows a banner on every admin page and the health page says **On** with the time it began. The route can also be checked from module 3's own start-up log: `docker compose logs m3 | grep -i "break-glass"` (a line `MOUNTED` is on; `NOT mounted` is off).

**Do.** If you meant to use it and are done: finish section 7 (set it back, restart, review the audit). If **nobody** meant to enable it, treat it as a break-in: someone changed module 3's environment. Throw `kill_m3`, set it off (section 7, step 4), review the platform's audit log and module 3's account history for any reveal, check who has shell access to the VPS and `deploy/` and its override files, and tell the owner.

**Escalate.** At once to the owner if the enabling was not yours or anybody's.

### `disk_near_full`

**What it means.** The filesystem of `PLATFORM_DISK_PATH` is used `PLATFORM_ALERT_DISK_PERCENT` (85) or more. Judged by the leader only, on its own filesystem. Warning. A full disk stops the database client and Docker, and stops backups.

**Confirm.** `df -h`; `docker system df`; `du -sh /var/backups/coldmail` (or your `BACKUP_DIR`).

**Do.** The usual causes, in order: backups kept on the same disk (run `bash deploy/backup/prune.sh --dir <backup dir> --dry-run` and read what it would remove; the off-host copy is the real one), the build cache and old images (`docker builder prune`; **keep the images of the previous release**, section 4: remove only older ones, by name), container logs (each container keeps at most 5 files of 10 MB, so about 350 MB in all: a bigger log directory means something else). Never delete files in `deploy/secrets/` or a Docker volume to make room: the `caddy_data` volume holds the certificates.

**Escalate.** To the owner when freeing space is not enough: the disk must grow before the next backup.

### `db_connections_near`

**What it means.** The database connections in use reached `PLATFORM_ALERT_DB_CONN_PERCENT` (80) of their limit: either the **server's** (all databases of the project, key `db_connections_near:server`) or this instance's **pool** (key `db_connections_near:pool`). Warning.

**Confirm.** Who holds them: `docker compose --profile setup run --rm setup-psql -c "select usename, count(*) from pg_stat_activity group by 1 order by 2 desc"`. A query that runs for minutes: the `pg_stat_activity` query in `job_cancel_slow` above.

**Do.** One leader connection is held for as long as the instance leads, by design. A runaway is usually one role with many connections: restart the owning service (`docker compose restart <service>`). If the server's limit is the issue, the project's plan or its pooler settings are the lever (the owner's decision). Do not restart the database.

**Escalate.** To the owner when it repeats: a bigger plan, or fewer connections per module.

### `panic_switch`

**What it means.** A switch was thrown or released. You are told by the request that did it. Critical for the panic engaged, warning for every other change. `detail` has the switch, whether it is engaged, and the administrator's id (the reason is in the audit log).

**Confirm.** The audit log (console, Audit log, filter by the action `switch.engage` or `switch.release`) says who and why. The switch page says what is halted and which modules have converged.

**Do.** If it was you or the person on call: nothing, the alert is the receipt. If you do not know who did it, treat it as a possible compromise of an administrator: deactivate that administrator in the console (Administrators), review the audit log around the time, and decide on the release only after you understand. To resume, section 5.

**Escalate.** To the owner when the audit row does not match anybody's account of events.

### `switch_not_converged`

**What it means.** A switch is engaged (or was just released) and a module has not taken it within `PLATFORM_SWITCH_CONVERGE_ALERT_SECONDS` (60): the module's own dial does not read back as halting new work (or as the value it held before). The loop keeps trying; the platform has already stopped feeding the module. Critical. `detail.reason` is one closed word.

**Confirm.** The switch page: the module's `desired` and `observed`. `docker compose logs --since 10m platform | grep -i switch`.

**Do.** By `reason`: `no_operator` means the platform has no operator credential for that module (section 8.2); `unauthorized` means the module refused the platform's key (the hash in the module and the key in `deploy/.env` do not match); `unavailable` or `timeout` means the module is down or slow (`module_down`); `read_back_differs` means the module answered and did not keep the value (look at the module's own log and its dial in the console's module settings page); `restart_required` is module 1 saying the dial needs a restart (an old module 1: check its pin). Fix the cause, or set the dial by hand on the module settings page: the loop sees it and stops alerting. Nothing is lost while it is unconverged.

**Escalate.** To the module maintainer when the module answers, the key is right and the dial still does not hold.

### `test`

**What it means.** An administrator sent a test alert. Nothing is wrong.

**Do.** Nothing. It proves the path from the platform to your receiver. To send one: console, Modules, *Alerts and break-glass*, the test alert button (or `POST /v1/admin/alerts/test`); the answer says `webhook` or `log_only`. Check that your receiver got it and that its signature verifies ([`alerts.md`](alerts.md), "Signing, and checking the signature"). Do it after every change of the address or the secret.

### Alerts that exist only as Prometheus rules

[`operations-metrics.md`](operations-metrics.md) has rules for conditions that are not an alert kind: the platform's own metrics cannot be scraped (everything is blind: check `docker compose ps platform` and the metrics address), the **backup is too old or its failure marker is present** (read `last_failure` in the backup directory, its `reason` and `exit` fields, and [`backup-restore.md`](backup-restore.md) for what each exit code means; run `bash deploy/backup/dump.sh` by hand with the environment loaded and read the first error; **a night without a backup is not an emergency, three are**), alert deliveries failing (your receiver is down or the secret does not match), the job engine panicking (`coldmail_jobengine_panics_total` rises: keep the log lines and tell the maintainer), and a rising share of 5xx answers (the platform log's `http_request` lines name the route).

## 7. Incident: reveal one SMTP credential (the break-glass)

This is the one way an operator can read a customer's mailbox password. It is **off**, the owner decided whether it may ever be used ([`go-live-checklist.md`](go-live-checklist.md)), and every step below is recorded. Use it only when the customer cannot be helped any other way, and tell the owner first. The customer's mailbox password is not "content": it is never shown in monitoring.

**1. Enable the route on module 3.** The route exists only when module 3's control is started with `ADMIN_BREAK_GLASS=enabled` (the exact word). The compose file does not set it, and you should not edit the committed file: use a throwaway override file kept off the repository.

```
cd deploy
printf 'services:\n  m3:\n    environment:\n      ADMIN_BREAK_GLASS: enabled\n' > ~/break-glass.override.yml
docker compose -f docker-compose.yml -f ~/break-glass.override.yml up -d --no-build --no-deps m3
```

**2. Restart is the same step** (compose recreates `m3` because its environment changed; its worker reconnects by itself). Check module 3 says so: `docker compose logs --since 2m m3 | grep -i "break-glass"` shows a line that says `MOUNTED`. Within `PLATFORM_BREAKGLASS_PROBE_SECONDS` (60) the console shows the **break-glass banner** on every admin page and the health page says On: that proves the platform sees it. From this moment the clock of `PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES` (120) runs.

**3. Act.** Console, **Break-glass**. Five steps, in order: choose the account; give the reason (3 to 500 characters: the customer's ticket, what you tried); type the account's id again to confirm; enter a **fresh six-digit code** from your authenticator (a code older than `PLATFORM_ADMIN_MFA_FRESH_SECONDS`, 120 by default, is refused, and every reveal needs its own); press reveal. The password, host, port and username are shown **once**, on that page, and removed after 60 seconds, when you press Done, or when you leave. Do not copy it into a chat or a ticket; use it where it is needed and let the page forget it. The platform writes its audit row **before** it asks module 3 (if that row cannot be written, nothing is revealed), and module 3 writes its own row before it decrypts.

**4. Set it back at once.** Do not wait for the alert.

```
cd deploy
docker compose up -d --no-build --no-deps m3
rm ~/break-glass.override.yml
```

The plain command recreates `m3` without the variable: the route disappears. Check: `docker compose logs --since 2m m3 | grep -i "break-glass"` says `NOT mounted`; within a minute the console's banner is gone and the health page says **Off**; if the alert `break_glass_on` was already raised, no new one comes.

**5. Review the audit.** Console, Audit log, filter by the action `m3.break_glass.reveal`: you should see, for each reveal, a row with outcome `requested` and then one with `revealed` (or `failed` with a one-word reason), under your name and your reason, and **nothing else**. Then open the account's history in the module settings (*Accounts and pools*, history of the account): module 3's own `credential_revealed` row, with your name and reason. A reveal you do not recognise, a row with `requested` and no second row (the process died in the middle: the secret may or may not have been shown), or any reveal while the route was supposed to be off, is an incident for the owner.

**6. Tell the customer if the owner's policy says so.** The operator has seen their mailbox password. The safe practice, a recommendation and not a platform rule, is to ask the customer to change that password once the problem is solved.

If a reveal answers `502 module_failed` with `unsupported`, the route is not mounted: step 1 did not take effect (module 3 answers 404 when it is off). With `refused` module 3 said no: the platform's operator key is wrong, or the account has no credential to give.

## 8. Key rotation

Nothing here is rotated casually. For each secret: what it protects, how to change it, what stays valid during the change, what it invalidates. After any change, **export a new key bundle** ([`backup-restore.md`](backup-restore.md), section 5), because a restore uses the keys of the day. All edits are in `deploy/.env` (mode 600) and each service is recreated with `docker compose up -d --no-build <service>`.

### 8.1 The module 1 caller secret (`PLATFORM_M1_KEY_SECRET` and its version)

**What it is.** Every customer's module 1 key is not stored: the platform derives it, on every call, as an HMAC under `PLATFORM_M1_KEY_SECRET` of the text `m1-caller`, the key version (`PLATFORM_M1_KEY_VERSION`) and the user's id. Module 1 keeps only the SHA-256 of each key in its table `verify.api_callers`. The version is **inside** the text, so a version-2 key is a different key from the version-1 key even under one secret, and module 1 can hold both at once (two rows for one caller, overlapping).

**How a rotation goes.** The platform registers a user's key for the version it presents at that user's first module 1 call after a restart, through the install function from [`install.md`](install.md) step 3b, so the new keys appear beside the old ones without an operator step.

1. Make the new secret and take the next version: `openssl rand -hex 32`; the version is the current `PLATFORM_M1_KEY_VERSION` plus one (1 to 999).
2. In `deploy/.env` set `PLATFORM_M1_KEY_SECRET` to the new secret and `PLATFORM_M1_KEY_VERSION` to the new number; `docker compose up -d --no-build platform`. **Both change together.** From then on the platform presents only the new version, and registers each user's new key at that user's next module 1 job. **The old keys stay valid** (nothing has ended them), so nobody gets a 401 and no job in flight breaks.
3. Watch a day of real module 1 traffic: no `401` from module 1 in the platform log, jobs finish.
4. **Retire the old keys.** The old rows have no end date, so a leaked old secret would still open them until you give them one. There is no command line for this (the library function that does it, `RetireM1CallerVersion`, is used by the tests and the operator tools only), so use this reviewed statement through the migrating login after module 1's install step (it ends every platform-made key row created before the restart of step 2; a customer who has not run a job since gets the new key at their next job). Rehearse it on a copy first, and write down the time of step 2 (`<restart time>`, UTC):

```
docker compose --profile setup run --rm setup-psql -c "set role verify_admin; update verify.api_callers set not_after = least(coalesce(not_after, 'infinity'::timestamptz), now() + interval '1 hour'), status = 'rotating_out' where caller_id like 'platform-user-%' and created_at < '<restart time>'::timestamptz"
```

5. Forget the old secret. Export a new key bundle.

**What it invalidates.** Nothing at once; after step 4 the old derivation only. **If you set the new secret before the platform can register keys** (the install step after module 1 was never run), every module 1 call answers 401 and jobs wait until it is: run that step ([`install.md`](install.md) step 3b).

### 8.2 The modules' operator keys and service tokens

Each is a pair: the platform holds the plaintext (in `deploy/.env`), the module holds only a hash. Every module accepts **several hashes at once** (comma-separated), which makes a rotation without downtime: add the new, move the platform, remove the old.

| Credential | Platform holds | Module holds | Module setting |
|---|---|---|---|
| module 1 operator key | `PLATFORM_M1_OPERATOR_KEY` | its SHA-256 | `TM_OPERATOR_KEY_HASHES` (up to four hashes, comma-separated) |
| module 2 operator key | `PLATFORM_M2_ADMIN_TOKEN` | a bcrypt hash | `ADMIN_API_KEY_HASHES` (variable `M2_ADMIN_KEY_HASH` of `deploy/.env`) |
| module 2 service token | `PLATFORM_M2_SERVICE_TOKEN` | a bcrypt hash | `PLATFORM_TOKEN_HASHES` (variable `M2_PLATFORM_TOKEN_HASH`) |
| module 3 operator key | `PLATFORM_M3_ADMIN_TOKEN` | a bcrypt hash | `ADMIN_API_KEY_HASHES` (variable `M3_ADMIN_KEY_HASH`) |
| module 3 service token | `PLATFORM_M3_SERVICE_TOKEN` | a bcrypt hash | `PLATFORM_TOKEN_HASHES` (variable `M3_PLATFORM_TOKEN_HASH`) |

**Modules 2 and 3 (the same steps for each of the four rows).**

1. Mint a new pair with the module's own tool, the image `init-secrets.sh` built (it prints the key once and its bcrypt hash, and needs no network):

```
docker run --rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges coldmail-tool-provision-worker admin-key
```

2. In `deploy/.env` make the module's hash variable hold **both** hashes, the new one first, comma-separated, in single quotes (a bcrypt hash holds dollar signs): `M2_ADMIN_KEY_HASH='<new hash>,<old hash>'`. Recreate the module: `docker compose up -d --no-build m2`.
3. Put the new key in the platform's variable (`PLATFORM_M2_ADMIN_TOKEN=<new key>`); recreate the platform. Check: the console's module screens for that module work (the health row's `admin_configured` is true), and `docker compose logs platform` shows no `unauthorized`.
4. Remove the old hash from the variable; recreate the module. **Never let the list go empty**: an empty `ADMIN_API_KEY_HASHES` unmounts the module's admin API (fail-closed) and you lose the surface you were using. The two domains (operator and service) never share a credential; rotate them one at a time.

**Module 1.** [`install.md`](install.md) ("Module 1's operator key", step 5) is the procedure: make the key and its hash (`openssl rand -hex 32`, then its SHA-256), list **two** hashes in `TM_OPERATOR_KEY_HASHES` and restart module 1, move the platform to the new `PLATFORM_M1_OPERATOR_KEY` and restart it, then remove the old hash and restart module 1 again. Module 1's own audit row of every action records the first eight characters of the hash that matched, so you can see which key still calls. The compose file of the production bundle must pass these two variables to the platform and to module 1; if your copy does not, add the lines to the `platform` and `m1` services and to `deploy/.env.example`, and the platform's panic switch cannot halt module 1's drainer until you do (section 5).

### 8.3 The unsubscribe secret (`PLATFORM_UNSUBSCRIBE_SECRET`)

**There is no rotation.** The secret signs the token of every unsubscribe link; the platform keeps no previous secret and no list of old ones. **Changing it makes every link already sent answer "This link is not valid"** (a 404 page, one status for every bad token): recipients of past mailings can no longer unsubscribe through their link. The platform does nothing about old links: it cannot tell a link signed under a former secret from a forged one.

So: never change it unless it leaked. If it did, change it (`openssl rand -hex 32`, at least 32 bytes, recreate the platform), accept that old links die, tell the owner, and be ready to add a recipient to the customer's suppression list by hand when they write to you (the customer does it in the app, or an administrator through the impersonation view if the customer asks). Back it up with the key bundle: losing it is the same loss.

### 8.4 The JWT secret and the signing keys

The platform verifies users' access tokens from Supabase with the project's **JWKS** (asymmetric keys, `PLATFORM_JWKS_URL`) or its **legacy JWT secret** (`PLATFORM_JWT_SECRET`), or both at once: each token is judged by the source of its own algorithm. The safe path from the secret to asymmetric keys is to set `PLATFORM_JWKS_URL` while the secret is still set, move the project to asymmetric keys in the Supabase dashboard, and remove the secret from `deploy/.env` once no token signed with it can still be alive (the access-token lifetime, 15 minutes when you follow [`install.md`](install.md) step 4). Changing the legacy secret itself: put the new value in `PLATFORM_JWT_SECRET` and recreate the platform at the same moment as the change in the dashboard; tokens signed under the old one are refused until the app's silent refresh brings a new one, so users may see one failed request. Not rehearsed on a real project: do the first one at a quiet hour. A rotated-in JWKS key verifies from the first token that names it at least 30 seconds after the previous fetch.

### 8.5 The alert webhook secret (`PLATFORM_ALERT_WEBHOOK_SECRET`)

The platform signs with one secret, so make the **receiver** accept two for the overlap: add the new secret on the receiver beside the old, set `PLATFORM_ALERT_WEBHOOK_SECRET` to the new one in `deploy/.env`, recreate the platform, send a test alert (section 6, `test`), then remove the old secret from the receiver. An alert waiting in the platform's memory when it restarts is lost, and the condition raises it again. Treat the webhook **address** the same way: it is a secret too (many receivers put a token in it).

### 8.6 The master keys, the pepper and the other key files (restore-only)

**Module 2's and module 3's master keys, module 1's pepper and queue key.** These are not rotated in version 1, and what a rotation would mean is what [`backup-restore.md`](backup-restore.md) section 5 says: the master keys have no rotation path (module 3's accepted-risk record says so); if a leak forces a change, **every user re-enters their SMTP password** under the new key, and the dumps made before the change hold credentials that only the **old** key opens, so keep the old key bundle for as long as such a dump exists (about two months). **The pepper is never rotated**: a new pepper separates the whole history of module 1 from every address. The queue key rotates through module 1's `TM_QUEUE_ADDR_KEY_PREV` for the length of the overlap. So the working rule is: back them up the day they are made, hold the private key of the bundle in two places with two people, run the restore drill each quarter.

**Database passwords.** The four runtime logins (`platform_app`, `verify_app`, `send_managed_app`, `send_byo_app`) take their passwords from `deploy/.env`. To change one: set the new value there, run the module's setup step again (`setup-platform set-app-password` for the platform; `setup-m1` and `setup-psql -f /deploy-sql/m1-set-password.sql` for module 1; `setup-m2` and `setup-m3` for the sending modules), recreate the service. The migrating login's password is the Supabase project's own.

**Certificates.** The leaves that `init-secrets.sh` made for the mutual-TLS channels last 1825 days (about five years) and the two authorities 3650 days: **put the end date in your calendar**, because a worker whose certificate ran out cannot connect. Re-issuing a leaf, the authority and a worker's token follows each module's own runbook ("Rotating the mTLS CA or a worker cert"); there is no dual-trust mode for the authority, so plan a window. The public certificate of the domain is Caddy's: it renews by itself, and `ACME_EMAIL` gets the expiry notices.

## 9. The administrator's session, enrolment and a lost authenticator

- **Sign out.** The console's sign-out ends the administrator's session on the platform at once: the next admin call with that token is refused (`403 mfa_required`), whatever the token's own lifetime. A session also ends `PLATFORM_ADMIN_SESSION_HOURS` (12) after the last six-digit code; a new code opens a new one.
- **A new administrator.** Console, Administrators: make an existing, active user an administrator (a reason is required). The answer shows an **enrolment code once**; give it to the person at once, by a channel other than the one you reach them on for everything else. They sign in with their password, enter the code, scan the QR code and enter the first six-digit code. The code lasts `PLATFORM_ADMIN_ENROL_CODE_MINUTES` (30).
- **A lost authenticator.** Another administrator issues a new code (Administrators, issue a code: it **removes** the old authenticator and ends the administrator's sessions, and an administrator can never issue their own). Then the person enrols again as above.
- **The only administrator lost the authenticator, or the first code ran out.** No one else can issue a code. The recovery is the SQL of [`install.md`](install.md), Step 4, "The first administrator", item 3, run through the migrating login in one transaction (it supersedes the code, removes the authenticator, ends the sessions and makes a new code you make yourself with `openssl rand -hex 16`). Write it in your own change log: it leaves no audit row of the platform's.
- **Too many wrong codes.** `PLATFORM_ADMIN_ENROL_ATTEMPTS` (5) refused codes within 15 minutes lock that administrator and that address for 15 minutes; the count is in the memory of the process, so a restart of the platform clears it.
- **Deactivate** an administrator (Administrators): they are refused at once and their sessions end. An administrator cannot deactivate themselves, so one always remains.
- **A disabled customer** (Users, disable) is refused at once on every request; it revokes nothing at the login service.

## 10. Logs and metrics

**Where the logs are.** Docker keeps each container's output (a JSON file, five files of 10 MB at most per container, oldest dropped): `docker compose logs --since 30m <service>`, `docker compose logs -f platform` to follow. The platform writes JSON in production (one object per line); Caddy writes its access log as JSON on its own output (`docker compose logs caddy`).

**The request id.** Every request has an id, `req_` and 32 hexadecimal digits, in the `X-Request-Id` response header, in the error body (`request_id`) and in every log line the request wrote. A customer who reports an error can give you the id from the error screen; then:

```
docker compose logs --since 24h platform | grep "<request id>"
```

The platform's access line (`http_request`) has the method, the route **pattern** (never the path: the unsubscribe path holds a token), the status, the duration and the user's id. Its log never holds a password, token, key, address or message body; a name that looks like a secret is replaced by `[redacted]`. The loops (the engine, the entitlements, the alert watch) have no request id and write a `loop` attribute instead. To see more for an hour, set `PLATFORM_LOG_LEVEL=debug` in `deploy/.env`, recreate the platform, and set it back.

**Metrics.** Set `PLATFORM_METRICS_ADDR=:9100` on the platform service to switch on the **private** metrics listener (off when unset). Never publish the port and never route to it from Caddy (the Caddyfile answers `/metrics` with a 404 before the platform sees it). Read it from inside the stack:

```
docker compose exec platform wget -qO- http://127.0.0.1:9100/metrics
```

Point your scraper at the service name on the internal network, one target per instance ([`operations-metrics.md`](operations-metrics.md) has the scrape configuration, every metric and ready rules). Backup age needs `PLATFORM_BACKUP_MARKER_FILE` and the backup directory mounted read-only.

**Rotation of logs.** Docker's own option does it (above). The backup directory is pruned by `deploy/backup/prune.sh` after every good backup (14 daily and 8 weekly sets, always the newest 3).

## 11. Common failures

| Symptom | Likely cause | What to do |
|---|---|---|
| Nobody can sign in; `503 auth_unavailable` | the platform cannot get the signing keys (JWKS address unreachable or its certificate not trusted) | the platform log has one warn line per stretch with a class word (`unreachable`, `timeout`, `certificate`, `bad_status`, `unreadable`, `bad_key_set`); from the VPS reach the host of `PLATFORM_JWKS_URL`; check the Supabase project's status |
| Sign-in works, then every request is `401` | `PLATFORM_JWT_ISSUER` does not match the token's issuer, or the secret and key set do not match the project | compare `PLATFORM_JWT_ISSUER` with the project's (`https://<project-ref>.supabase.co/auth/v1`) |
| Invitation fails with `invite_unavailable` | `PLATFORM_GOTRUE_SERVICE_KEY` is not set, or the login was made and the row was not saved | set the key; for the second case the log names the login id under the request id: [`admin-api.md`](admin-api.md) ("Invitations") says how to repair |
| A send job will not confirm: `unsubscribe_not_configured` | `PLATFORM_UNSUBSCRIBE_SECRET` or `PLATFORM_PUBLIC_BASE_URL` is unset on this instance | set both on every instance (section 8.3) |
| The certificate is not issued | the domain's A record is wrong, or port 80 is closed | `docker compose logs caddy`; fix DNS or the firewall; Caddy retries by itself |
| A job stuck `cancelling` | module 1's sweep is slow, or the module is down | `job_cancel_slow` (section 6) |
| A module is down | crash, out of memory, database unreachable | `module_down` (section 6); jobs wait, free |
| Console says `module_unconfigured` for a module | the platform holds no operator key for it | section 8.2 |
| A balance is wrong | a bug or a hand edit | `balance_drift` (section 6): throw the switch, do not edit |
| A customer says a confirmed job disappeared after a halt | it expired free at its start deadline | their credits were released; they start it again (section 5) |
| A customer says credits are "missing" | credits are held (reserved) by their active jobs and released at the end | Users, the user, Balances and Ledger: available and reserved are shown apart |
| The leader keeps changing, or no instance ever leads | the connection string is a transaction-mode pooler | use the direct or session-mode connection ([`install.md`](install.md), "Running more than one instance") |
| The engine does not move jobs | an instance with `PLATFORM_JOB_ENGINE_ENABLED=false` holds the lock, or no leader | `job_stale` and `leader_lost` (section 6) |
| Module 1 verifies only the cheap layers | no verifier node is configured (`M1_SMTP_MODE=disabled`) | the node's procedure in `deploy/m1-node/`; the owner's port-25 host is on the checklist |

**The engine, the leader and a standby.** Every instance serves HTTP; the loops (the expiry and reconcile of module 3, the job engine, the switch reconcile, the alert books) run in exactly one, the leader, which holds one session-level database lock. A standby asks again at every tick and takes over within about five seconds when the leader is gone. With one instance there is no standby: a restart is a short pause of the loops and nothing else. A leader cut off from the database but not killed keeps its server-side session until the server decides the peer is gone (TCP keepalive): nothing runs twice, a takeover is late.

## 12. Capacity

The container memory limits of the bundle add up to 3.3 GB (caddy 256 MB, platform 768 MB, module 1 768 MB, module 2 512 MB and its worker 256 MB, module 3 512 MB and its worker 256 MB): a VPS needs more than 4 GB of memory for the operating system and Docker on top, and disk for the images, the build cache, the logs and the backups.

The limits that are set by configuration: one job holds at most `PLATFORM_JOB_MAX_ROWS` (100000) rows, the largest page of results is `PLATFORM_RESULTS_PAGE_MAX` (1000), a list is at most 64 MiB (the edge allows a body of 65 MiB for job creation), the engine looks at no more than a hundred due jobs per pass and hands module 2 and module 3 their rows in batches of `PLATFORM_JOB_SUBMIT_BATCH` (500).

**How many jobs move at once, and the connections that costs.** The engine runs `PLATFORM_JOB_STEP_CONCURRENCY` job steps at once (4 by default, 1 to 32), each of a different job, so one customer's big job does not hold up everybody else's, and the steps of jobs that are `cancelling` run in a lane of their own of 2 slots that is started first, so a cancel does not wait for a free slot. `1` is the engine as it was before Phase 8, one step at a time. Every running step needs a database connection while it works, and the pool is the process's own (one per instance; only the leader runs steps). Counted from the code:

| What holds a connection | Connections |
|---|---|
| the leader's session (taken once, kept while the instance leads) | 1 |
| the engine's pass (read the work, housekeeping), one statement at a time | 1 |
| the general steps (`PLATFORM_JOB_STEP_CONCURRENCY`; a step has one connection at a time and never takes a second while it holds one) | 4 by default |
| the cancel lane | 2 |
| the other loops of the leader (entitlements, switches, the watch) | about 3 |
| the HTTP API (requests that reach the database at the same time) | about 5 |
| **The pool wants** | **the steps plus 12: 16 by default** |

A `PLATFORM_DATABASE_URL` that does not say `pool_max_conns` gets that (never fewer than 16, and the driver's own number when it is higher); the start-up log says `database pool` with the size. A string that does say `pool_max_conns` is left as written, and the log warns (`the database pool named by pool_max_conns in PLATFORM_DATABASE_URL is smaller than the job engine wants`) when it is below the table: the steps then wait for a connection (each step is still bounded by `PLATFORM_JOB_STEP_TIMEOUT_SEC`, and nothing deadlocks), which brings the old one-job-at-a-time delay back. Before you raise the dial, or set a smaller pool because the database server's own limit is tight (every module has a pool of its own on the same server: the `db_connections_near` alert in section 6 says when it is near), add the numbers up: steps plus 12 must fit the server's limit together with what the three modules hold. Two jobs of one customer for one module still take turns inside the database (the same lock every money change takes, bounded by `PLATFORM_MONEY_LOCK_TIMEOUT_MS`); jobs of different customers or modules do not wait for each other.

**The lease of a send, and the duplicates a long queue makes.** Module 2 and module 3 give every pushed job a lease (`job_max_processing_time_sec`, 120 seconds by default, counted from the push). A job that has not reported by then is taken back and sent again, and if the first send was only slow, the recipient gets the message twice (the modules document this window). A worker's queue counts against the lease, so the lease has to be longer than the longest a job waits: twelve workers that send a message a second drain about 1,400 pushed jobs in the 120 seconds. If a sender is saturated (the load run, with eleven users and 68,000 rows being handed over, sent 32 of 10,000 messages twice at the default), either send less at once, add workers, or raise the lease (it must stay above `smtp_operation_timeout_sec`, which is 30; the module's operator API sets it, and module 2's runbook shows the call). Watch for it: rows of module 2's `job_events` whose actor is `reclaim_loop` (a job moved from `assigned` or `sending` back to `queued`) are the sign.

**Measured on the runner (Phase 8 load test).** The scope is `harness.yml -f scope=load` and the record is [`load-test.md`](load-test.md) ("Results"): [run 46453640712](https://github.com/elzainxx/coldmail-platform/actions/runs/46453640712), a GitHub-hosted runner of 4 vCPU and 16 GiB running the whole stack, rate limits off, module 1 on a fixture DNS, module 2 to a sink with its pacing dials at zero. The runner is a shared machine of a different size from your VPS: use these as relative numbers, not promises.

| What | Size of the test | Measured | Where the evidence is |
|---|---|---|---|
| Module 1 job: confirmation to the last result recorded | 99,960 rows, with 20 other jobs and a 10,000-recipient send running | 276 s until module 1 holds the list (the hand-over), then 709 s to the end: 141 results a second; the job ends 20 s after the last result | load run 46453640712 |
| Module 1 job: a cancel until `cancelled` | 100,000 rows | within the target on a quiet system (stage J8), 36 to 62 s with the whole load running (target 60 s, `PLATFORM_CANCEL_TARGET_SECONDS`) | jobs run 46438251824 (J8), load runs 46279440458 and 46453640712 |
| Module 2 job: settlement, item by item, equal to the module's report | 9,960 recipients | the sink holds 9,960 messages to 9,960 addresses, the platform recorded 9,960 sent, module 2 says 9,960 sent; 14 messages a second under load, 45 on an idle sender | load run 46453640712 |
| Module 3 job: settlement, item by item, equal to the module's report | the small jobs of the `sendjobs-m3` scope (12 and 24 lines, with kills) | exact at the sink every time; module 3 is not in the load scope (it is up and unused there), so its rate at size is not measured: the first customers' use of it is small, and the lease note above applies to it as to module 2 | sendjobs-m3 run 46263103616 |
| Job creation | a list of 100,000 lines | about 12 s to create, under a second to confirm | load runs 46279440458 and 46453640712 |
| Results page and CSV download of the largest job | 100 pages of 1,000 | the job's detail page with its results table loads in 1.25 s at the 95th percentile with twenty users; the CSV is streamed a page at a time and was not timed here | load run 46453640712 |
| The platform process: peak memory under load | not measured by the scope | read it on your host in the first week (`docker stats`); the container limit is 768 MB | the operator's |
| The database: size and growth per 100,000 job rows | not measured by the scope | read it on your host after the first big job (`\dt+ platform.*`); results, charges and events are the rows that grow | the operator's |

## 13. What this runbook does not cover

- It was not run on a real host or against a real Supabase project: the first install, the first upgrade, the first restore and the first rotation of each key are rehearsals, and this page is corrected after each.
- Module internals: each module's own `Docs/operator-runbook.md` is the reference for its queue, its workers, its accounts and its dials.
- The verifier node's host (its own procedure in `deploy/m1-node/`) and the WireGuard tunnel to it.
- The Supabase project's own settings, plan and backups: [`install.md`](install.md) and [`backup-restore.md`](backup-restore.md) say which are the owner's.
- Real mailbox providers: how they treat the one-click unsubscribe headers and the senders' reputation is the owner's smoke test.
