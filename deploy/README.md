# deploy/ — the production bundle

Everything needed to run the platform and its three modules on ONE Linux VPS, built there from source at the commits of [`tools/modules.lock`](../tools/modules.lock), with Supabase cloud as the database and the sign-in service. The procedures an operator follows (and the 3 a.m. card) are in [`Docs/runbook.md`](../Docs/runbook.md); the owner's list of real-world acts is [`Docs/go-live-checklist.md`](../Docs/go-live-checklist.md); the backup and the restore are [`Docs/backup-restore.md`](../Docs/backup-restore.md). This page says what is in the directory, in which order the files are used, and what the numbers are.

## What is in the bundle

| Path | What it is |
|---|---|
| `docker-compose.yml` | the seven runtime services (`caddy`, `platform`, `m1`, `m2`, `m2-worker`, `m3`, `m3-worker`) and the five one-shot setup steps (profile `setup`). Only Caddy publishes a port. The gate [`scripts/check-deploy-bundle.sh`](../scripts/check-deploy-bundle.sh) holds it to its own rules |
| `Caddyfile` | the public edge: automatic HTTPS in front of the platform and nothing else; what is public and what is a 404; the access log that never holds a token |
| `.env.example` | every variable the compose file reads, with no value. `init-secrets.sh` copies it to `.env` |
| `build.sh` | fetch the three modules at their pinned commits and build every image from source, tagging each with its commit |
| `init-secrets.sh` | make `.env` and `secrets/` for a NEW installation (passwords, keys, tokens with their hashes, the two private certificate authorities). Refuses to run twice |
| `setup.sh` | the database steps, in the one order that works; `--check` reads `.env` and changes nothing; `--upgrade` repeats only what an upgrade needs |
| `sql/` | the two `psql` scripts the setup steps run (the password of module 1's login; the two workers' rows) |
| `tools/` | the recipe of module 2's token tool, used by `init-secrets.sh` |
| `backup/` | the daily encrypted dump, the key bundle, the restore, the retention and their selftests: [`backup/README.md`](backup/README.md) |
| `m1-node/` | the bundle of the SEPARATE port-25 host that module 1's verifier node runs on, and the WireGuard tunnel to it: [`m1-node/README.md`](m1-node/README.md) |
| `ci/` | what the `deploy` workflow adds to the bundle to bring it up from nothing on a runner: the services the cloud provides (Postgres, the sign-in service, a mail sink), `smoke.sh`, and for the `install` workflow the owner's stand-in (`install-owner.sh`) and the end-state check (`installed.sh`) |

Generated on the host and never committed (`.gitignore`): `.env`, `secrets/`, `.build/`.

## The host

A Linux VPS with Docker and the Compose plugin version 2, a synchronised clock, **more than 4 GB of memory** (the containers alone are limited to 3.3 GB), disk for the images, the logs and the backups, and inbound ports 80 and 443 and nothing else but SSH (keys only). The domain's A (and AAAA) record points at it before the first start, or Caddy cannot get a certificate. The Supabase project and its Auth settings are the owner's part of the checklist and come first.

## The order of the first start

Run everything from the checkout, at a release tag, not at a branch. **Every command below is a marked step** (the info string `bash install-step`, the convention at the top of [`Docs/install.md`](../Docs/install.md)): `scripts/doc-steps.sh` extracts the blocks from this page, in the order of their numbers, and the `install` workflow runs them on a fresh runner (see "How CI proves the bundle"). A block with `ci=skip` is one a runner cannot do, and the workflow lists it as NOT RUN with its reason.

1. **Build every image**, from source, at the pinned commits:

   ```bash install-step id=build order=1
   BUILD_NO_CACHE=1 bash deploy/build.sh
   ```

2. **Make `deploy/.env` and `deploy/secrets/`** (once; it refuses to run twice):

   ```bash install-step id=secrets order=2
   bash deploy/init-secrets.sh
   ```

   Back up **now**, off this machine: `deploy/secrets/m2/kms-master.key`, `deploy/secrets/m3/kms-master.key` and `M1_PEPPER` of `deploy/.env`.

3. **Fill in what only you know**: the lines `init-secrets.sh` listed as still empty (the domain, the Supabase address, keys and issuer, the migrating password: `Docs/runbook.md` section 2.4 has the list).

   ```bash install-step id=edit-env order=3 ci=skip reason="the owner's own values (the domain, the Supabase project's address, keys and issuer, the migrating password): the install workflow fills the same lines with deploy/ci/install-owner.sh, printed as the owner's role"
   ${EDITOR:-vi} deploy/.env
   ```

4. **Check it**: this says which required line is missing, and changes nothing.

   ```bash install-step id=check order=4
   bash deploy/setup.sh --check
   ```

5. **The database steps**, in the one order that works (it asks for the migrating password when `DB_MIGRATE_PASSWORD` is neither in your shell nor in `deploy/.env`):

   ```bash install-step id=setup order=5
   bash deploy/setup.sh
   ```

6. **The first administrator.** Make the person's login in the Supabase dashboard (Authentication, Users), put its id in `AUTH_USER_ID` and the display name in `ADMIN_NAME` in your shell, then run the command. It prints **one enrolment code, once**: copy it from the terminal (`Docs/install.md`, "The first administrator"). `-T` keeps compose from asking for a terminal, so the step also runs where there is none.

   ```bash install-step id=first-admin order=6 output=hidden
   cd deploy
   docker compose --profile setup run --rm -T setup-platform create-first-admin --auth-user-id "${AUTH_USER_ID}" --display-name "${ADMIN_NAME}"
   ```

7. **Start**, in order: the modules, then the platform, then Caddy:

   ```bash install-step id=start order=7
   cd deploy
   docker compose up -d --no-build --wait
   ```

8. **Take the migrating password out of `deploy/.env`** (nothing at runtime reads it; give it to `setup.sh` in the shell when you need it again):

   ```bash install-step id=drop-migrate-password order=8
   sed -i '/^DB_MIGRATE_PASSWORD=/d' deploy/.env
   ```

Then export the key bundle and schedule the backup ([`backup/README.md`](backup/README.md)). `Docs/runbook.md` section 2 is this list with the reasons and what you should see.

**What compose refuses without.** `docker compose` stops at once, naming the variable, when a required one is empty: the domain, the certificate contact, the edge subnet, the database host, every password, key, token and hash the services need, the Supabase address, public key and issuer. The platform itself refuses to start in production without a token issuer, a source of token keys (`PLATFORM_JWKS_URL` or `PLATFORM_JWT_SECRET`: one of the two, which `setup.sh --check` tests because a compose file cannot say "one of two"), its public address and the address of its proxy, and with the rate limiter off.

## Ports

| Port | Who | Reachable from |
|---|---|---|
| 80, 443 (TCP) | `caddy` | the internet (80 answers the certificate challenge and redirects to https) |
| 8080 | `platform`, `m1`, `m2`, `m3` | inside the stack only: the platform from `edge` (Caddy), the modules from `internal` (the platform) |
| 8443, 8444 | `m2`, `m3` (the workers' mutual-TLS channels) | `internal` only (the two workers) |
| 9100 | `platform` (metrics, no authentication) | `internal` only; **no route in the Caddyfile and nothing published**; a scraper joins the `internal` network ([`Docs/operations-metrics.md`](../Docs/operations-metrics.md)) |
| 8081 | `caddy` (its own health check) | the container's own loopback |

Three networks. `edge`: Caddy and the platform and nothing else, on the fixed subnet `EDGE_SUBNET`, which is also what `PLATFORM_TRUSTED_PROXIES` says: the platform believes the client address and the request id only from that range. `internal`: no route to the outside; the platform to the modules and each worker to its control. `egress`: outbound only, because a service with no route out cannot reach a cloud database, the DNS servers or the mail servers. No module is ever on `edge`.

## The numbers: how long a stop takes

`docker compose stop` sends SIGTERM and waits `stop_grace_period` before SIGKILL. Each period is longer than what the service needs to drain; the gate fails when one is missing. **A longer drain than its period loses work in flight**: change both together.

| Service | `stop_grace_period` | What it needs | Where that number is read |
|---|---|---|---|
| `caddy` | 30 s | 10 s: the Caddyfile's `grace_period` | `deploy/Caddyfile` |
| `platform` | 60 s | 30 s: `PLATFORM_SHUTDOWN_TIMEOUT_SEC` (default 30), then the engine and the loops stop and the leader gives its lock back | `internal/config` (`Docs/config-reference.md`), `internal/server/server.go` |
| `m1` | 30 s | 5 s: the control plane's own shutdown (leased work is picked up again) | module 1's `control-plane/cmd/control-plane/main.go` |
| `m2`, `m3` | 120 s | 30 s `shutdown_drain_timeout_sec` (a database row, seeded 30) plus 10 s for the listener; the module's own systemd unit says 120 | each module's `Docs/config-reference.md` and install guide |
| `m2-worker`, `m3-worker` | 60 s | 0 s: exits at once (a send in flight is picked up again by the control); 60 is this bundle's margin | each worker's `services/worker/src/index.js` |

If you raise `shutdown_drain_timeout_sec` of a module or `PLATFORM_SHUTDOWN_TIMEOUT_SEC`, raise the period in `docker-compose.yml` first.

## Logs

Every container writes to Docker's `json-file` log, five files of 10 MB at most each (one anchor in the compose file, named by every service). `docker compose logs --since 15m platform`, `docker compose logs -f caddy`. The platform logs JSON (one object per line) with a `request_id`; Caddy's access log is JSON too, carries the same `request_id`, and never holds a cookie, a token or a query string (the unsubscribe token is cut off the address). One `grep` of a request id follows a request from the edge into the platform ([`Docs/runbook.md`](../Docs/runbook.md) section 10). Ship the logs elsewhere if you need more than the last few days.

## The client address and the request id

Caddy sends the client's address in `X-Forwarded-For` (replacing whatever the client sent) and a fresh `X-Request-Id`. The platform believes them only from the `edge` subnet, so the limits that count per address (sign-in, refresh, the unsubscribe page) count the real client. Behind a CDN, set `CADDY_TRUSTED_PROXIES` to the CDN's exact ranges and read [`Docs/security-review.md`](../Docs/security-review.md) section 8 first: the platform's own `PLATFORM_TRUSTED_PROXIES` would then also have to name where the CDN's address arrives from, and this bundle does not set that up.

## The security headers

The platform sends every security header of its own answers. The Caddyfile adds nothing to them and sets headers only on the 404s it writes itself, each as a default that never replaces a header already present ([`Docs/security-review.md`](../Docs/security-review.md) section 8). `PLATFORM_HSTS` defaults to on in production.

## The backup marker

The platform reports the age of the last good backup (`coldmail_backup_last_success_age_seconds`) by reading the marker `last_success` that [`backup/dump.sh`](backup/dump.sh) writes. The compose file mounts the backup directory (`BACKUP_DIR`, default `/var/backups/coldmail`) read-only at `/backup`. Two details: the directory must exist before the first start (Docker would create it owned by root), and `dump.sh` makes it mode 700 while the platform runs as the user with id **10003**. Make them meet by giving the backup user that id and the directory to it (with the directory of `BACKUP_DIR` if you changed it):

```bash install-step id=backup-user order=9 ci=skip reason="makes a system user and changes the owner of a directory on the owner's own host (it needs root and a real backup directory); a runner is not that host"
sudo useradd --system --uid 10003 coldmail-backup
sudo chown coldmail-backup /var/backups/coldmail
```

Until they meet the metric says `coldmail_backup_marker_present 0`, never a made-up age.

## What must be backed up, off this machine

`deploy/secrets/m2/kms-master.key`, `deploy/secrets/m3/kms-master.key` and `M1_PEPPER` of `deploy/.env` cannot be recreated: losing the first two makes every stored sending credential unrecoverable, losing the third separates all verification history for ever. The two `ca.key` files (nothing mounts them) should leave the machine once the stack is up. `deploy/backup/export-keys.sh` makes one encrypted bundle of them ([`Docs/backup-restore.md`](../Docs/backup-restore.md) section 5). The database is backed up by `deploy/backup/dump.sh` and by the project's point-in-time recovery.

## Upgrade and rollback

An upgrade is a rebuild at the new lock and a start:

```bash install-step id=upgrade order=10 ci=skip reason="an upgrade of a running installation: it needs a newer release tag and the real backup environment (/etc/coldmail/backup.env); a fresh runner has neither (the deploy workflow brings up the first start, not an upgrade)"
git fetch --tags && git checkout "${NEW_RELEASE_TAG}"
bash deploy/backup/dump.sh                         # a fresh dump first (with /etc/coldmail/backup.env loaded)
BUILD_NO_CACHE=1 bash deploy/build.sh
bash deploy/setup.sh --upgrade                     # the migrations, in the required order
cd deploy && docker compose up -d --no-build --wait
```

(`NEW_RELEASE_TAG` is the tag you are upgrading to.)

Compose recreates only the services whose image or settings changed. `deploy/.build/build-info.txt` lists the commits and image ids to compare with `docker compose images`. **A rollback** is the same with the previous tag: check it out, rebuild, `docker compose up -d --no-build --wait`. Images are tagged with their commit, so the previous release's images stay on the host until you remove them (remove only older ones). The database is forward-only: a migration is never undone by a rollback, and the previous code runs on the newer schema only if that release says so. A release that cannot run on the old schema says so in its notes; the way back then is a restore ([`Docs/backup-restore.md`](../Docs/backup-restore.md)). The full procedure, with what you should see at each step, is [`Docs/runbook.md`](../Docs/runbook.md) section 3.

## How CI proves the bundle

The workflow [`deploy.yml`](../.github/workflows/deploy.yml) builds every image from source with no cache, brings the bundle up from nothing with the files of [`ci/`](ci/) added (a Postgres and a sign-in service standing in for Supabase, a mail sink standing in for the internet), and runs [`ci/smoke.sh`](ci/smoke.sh) through the public door only: sign-in, a verification job, a send job whose message arrives with a working unsubscribe link, the unsubscribe followed and the suppression seen, and from outside that no module port answers and only 80 and 443 are published. The gate `check-deploy-bundle` reads the files themselves on every push.

That workflow calls the scripts directly; it does not prove that **this page** is right. The workflow [`install.yml`](../.github/workflows/install.yml) does: on a fresh runner it **extracts the marked steps of this page and of [`Docs/install.md`](../Docs/install.md) with `scripts/doc-steps.sh` and runs them as written** (this page's steps 1 and 2, then the owner's own values, which a stand-in of the owner's accounts supplies and the workflow prints as such, then steps 4 to 8), asserts the end state with [`ci/installed.sh`](ci/installed.sh) and prints the steps marked `ci=skip` as NOT RUN with their reasons. The gate `check-doc-steps` reads the marked blocks on every push (they parse, their order follows the page, and every script, file and migrator command they name exists).

**What CI cannot prove**: a real Let's Encrypt certificate (the runner serves a certificate of its own), a real Supabase project, a real port-25 host, and a real mailbox. Those are the owner's first start and the checklist.
