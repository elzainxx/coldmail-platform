# Backups and restore

Phase 8, chunk B3. This is the plan for getting the platform back after a loss, the commands that make the backups, the key material that no database backup holds, and the procedure that restores everything on a fresh database. The scripts are in [`deploy/backup/`](../deploy/backup/README.md); the install steps they lean on are [`install.md`](install.md). **The restore is proved in CI** by the harness scope `restore`: it destroys a running stack and brings it back from a backup set and a key bundle alone (section 8).

## 1. The short version

- **Two backups of the database, because they fail differently.** (a) Supabase **point-in-time recovery** (PITR), turned on by the owner in the Supabase project: it undoes a mistake from a few minutes ago and brings the provider's logins back with the data. (b) A **daily encrypted dump** made by `deploy/backup/dump.sh`, copied off the host: it survives the loss of the Supabase project itself, and it is the one a restore drill proves.
- **A third thing no database backup holds: the keys.** Module 3's and module 2's credential master keys, module 1's pepper and queue key, the platform's unsubscribe secret and module 1 key secret are **not in the database**. A restore without them is a database full of ciphertext and hashes nobody can use. `deploy/backup/export-keys.sh` writes them into one encrypted bundle that the owner copies off the host. The private key that opens the backups and the bundle is held **offline by at least two named people**.
- **A restore** is: fetch the set and the bundle, make a new database, run the install steps, `deploy/backup/restore.sh`, start the services, check. Every step is in section 6. The script refuses a damaged copy, a wrong key and a database that already holds data **before it changes anything**.
- **What the owner must do** is in section 9 (and in `OWNER-ACTIONS.md` of the parent repository): turn PITR on, make the age key pair, put the public key and the off-host target into the backup host's environment, hold the private key, run the first drill, and repeat it every quarter.

## 2. What each loss needs

| What happened | What brings it back |
|---|---|
| A bad migration, a deleted table, a wrong bulk update, noticed within hours | PITR to a point before it (section 3) |
| The database host or the Supabase project is gone, PITR with it | the daily dump, the key bundle and the private key (sections 4 to 6) |
| The backup host is gone | the off-host copy of the dumps and of the key bundle |
| The platform's server is gone, the database is fine | nothing to restore: install the platform again ([`install.md`](install.md)) with the same keys and the same dials |
| A key file is gone and no bundle exists | **unrecoverable** for module 2 and 3's stored credentials and module 1's address history (section 5); every user re-enters their SMTP password |
| The private key of the bundle is gone | the backups and the bundle cannot be opened: the same as having no backup. Hold it twice |

How much can be lost: with PITR, minutes; with the daily dump, up to a day (the dump runs once a night). How long a restore takes is not known until it is rehearsed on the real size: section 8 says how.

## 3. Plan (a): Supabase point-in-time recovery

**What it needs.** PITR is a paid feature of a Supabase project (a paid plan and the point-in-time-recovery add-on; the project dashboard shows the current wording and price). It is not on by default. It cannot be turned on from this repository or by CI: the owner does it.

**Owner action: turn it on.** In the Supabase dashboard, open the project, then *Database*, then *Backups*, and enable *Point in time recovery*. **Choose a retention of at least 7 days.** The reasoning: the retention must be longer than the longest time it takes to notice a mistake. The platform notices money drift within minutes (`platform.balance_drift`, the alerts of chunk B2), but a deleted suppression list or a wrong price may be noticed on the next working day, and a weekend plus a bank holiday is four. Seven days costs less than the one incident it is for; fourteen is the next step up if the plan allows it.

**To restore from it.** The dashboard's wording changes; the steps do not:

1. Decide the point: a time just before the mistake, from the logs and the audit rows (`platform.admin_audit`, `platform.job_events`).
2. In the dashboard, restore the project to that point **into a new project** (never over the live one while you are still looking). Wait until the new project is healthy.
3. A PITR restore brings back the whole database: every schema, the roles, **the provider's logins** and the data. It does not bring back the project's settings, so redo [`install.md`](install.md) step 5 (remove `public` from the exposed schemas) and the Supabase Auth settings (email and password sign-in on, public sign-up off), and copy the new project's keys.
4. **Re-point every connection.** The new project has a new host and new keys. Change, on every instance and module: `PLATFORM_DATABASE_URL`, the platform migrator's `PLATFORM_MIGRATE_DATABASE_URL`, each module's database URL, and `PLATFORM_GOTRUE_URL`, `PLATFORM_PUBLIC_SUPABASE_ANON_KEY`, `PLATFORM_JWT_SECRET` or `PLATFORM_JWKS_URL`, `PLATFORM_JWT_ISSUER`, `PLATFORM_GOTRUE_SERVICE_KEY` ([`config-reference.md`](config-reference.md)). Restart. The roles' passwords came back with the database, so no password step is needed unless you changed them.
5. The keys are the ones you already hold: nothing in a PITR restore changes them. Run the checks of section 6, step 8.

What PITR does not do: it does not protect against the loss of the Supabase account or the project's deletion by a person with rights to do it (the daily dump does), and it does not restore the keys.

## 4. Plan (b): the daily logical dump

### What it is

`deploy/backup/dump.sh` writes one **set** per run, named `coldmail-<UTC time>` (for example `coldmail-20261129T031700Z`):

| File | What |
|---|---|
| `<name>.dump.age` | a custom-format `pg_dump` of the tables the platform and the modules own, encrypted to your age public key (`<name>.dump.gpg` when you use gpg with a passphrase file) |
| `<name>.manifest.json` | what the dump holds: a row count of every table, a SHA-256 of the ledger, the balances, the reserves, the module 3 entitlements, the suppressions, the admins, the unit prices, the jobs, the job results and the users, the balance sums per module, the jobs per status, the migration level of each schema, the time, the release. **No personal data, no key.** |
| `<name>.sha256` | the checksums of the two files above; the set is complete only when this file exists (it is written last) |

and two markers next to them (section 4, "What the alert reads").

**What it covers:** the schemas `platform`, `verify` (module 1), `send_managed` (module 2) and `send_byo` (module 3), and the two tables `public.users` and `public.job_items` (`tests/public-allowlist.txt` is the list of what may live in `public`).

**What it does not cover, and why:**

- **The provider's own schemas** (`auth`, `storage`, ...). They change with the provider's versions and hold its secrets. The platform needs exactly one thing from `auth`: every `public.users` row points at a login in `auth.users`. How a restore deals with that is section 6, step 5.
- **The roles.** `platform_owner`, `platform_app`, `platform_admin`, `send_managed_*`, `send_byo_*`, `verify_*` are created by the install steps ([`install.md`](install.md) steps 2 and 3), and their passwords are set by the install steps from your own secret store (`PLATFORM_APP_PASSWORD`, `SEND_MANAGED_MODULE_PASSWORD`, `SEND_BYO_MODULE_PASSWORD`, module 1's `verify_app` password). A restore therefore **re-creates the roles by running the install steps first**, then loads data into the schema they made.
- **The rows of the migration tracking tables** (`schema_migrations`). The install steps write them; the manifest records the level instead.
- **The keys** (section 5).

### One snapshot

`dump.sh` opens one transaction (`SERIALIZABLE READ ONLY DEFERRABLE`: it waits for a moment at which no concurrent write can make the read inconsistent), exports its snapshot, runs `pg_dump --snapshot` on that snapshot, and reads the manifest's facts in the same transaction. The dump and the manifest therefore describe **one** database state even while the platform is writing. The plaintext of the dump never touches the disk: `pg_dump` is piped into `age`.

### The database role

It connects as **the migrating role** (`postgres` on Supabase) through the **direct connection** on port 5432, with `PGSSLMODE=require`. Never through the transaction-mode pooler (the same rule as the migrator's: the snapshot needs one backend for the whole session). A host that has no IPv6 route to the project's direct address may use the project's **session-mode** pooler address instead (also port 5432; session mode keeps one backend for the whole session, so the snapshot holds): the provider's connection page says which address and user name that is. It needs **no superuser**, which Supabase does not give you: the install steps made the migrating role a member, with `INHERIT`, of `platform_owner` (migration `platform_0000`), of `send_managed_owner` and `send_byo_owner` (`db/install/preprovision.sql`) and of `verify_owner` (module 1's migration 0016), so it can read every table of those schemas. Modules 2 and 3 turn row-level security on for their tables, and a dump must not be filtered by it: the `postgres` role of a Supabase project can bypass it (`BYPASSRLS`), and a role that cannot would get `pg_dump`'s "query would be affected by row-level security policy" error. A role that lacks any of these fails with a permission error naming the table, and the run exits 3.

### What you need on the backup host

`bash` 4.3 or later, `flock`, `sha256sum`, `awk`, the PostgreSQL client tools of **the server's major version or newer** (`psql`, `pg_dump`, `pg_restore`: Supabase runs 17 today; on Debian or Ubuntu the packages of the PostgreSQL project's own repository), `age` (`apt install age`, or a release from its project page), and `rclone` for the off-host copy. The scripts live in a checkout of this repository (for example `/opt/coldmail`).

### Set it up (owner action)

1. **Make the key pair, on a machine that is not the backup host** (a laptop you control):

   ```
   age-keygen -o coldmail-backup.key        # prints the public key: age1...
   ```

   The file `coldmail-backup.key` is the **private key**. It is never copied to the backup host, never put in the repository, never sent in a chat. Store it in two independent places, held by two named people (a password manager that both can open, and an offline disk in a safe). The **public key** (the `age1...` line) goes on the backup host. Give the key more than one recipient (a file of public keys, one per holder) so that one lost private key is not the loss of every backup.
2. **The environment file** `/etc/coldmail/backup.env` (mode 600, owned by the backup user; the example is `deploy/backup/systemd/backup.env.example`). All values below are placeholders:

   ```
   BACKUP_DIR=/var/backups/coldmail
   BACKUP_AGE_RECIPIENT=age1<your public key>
   PGHOST=db.<project-ref>.supabase.co
   PGPORT=5432
   PGUSER=postgres
   PGDATABASE=postgres
   PGSSLMODE=require
   PGPASSFILE=/etc/coldmail/pgpass          # one line: host:port:database:user:password, mode 600
   BACKUP_RELEASE=<the release tag the platform runs>
   BACKUP_RCLONE_REMOTE=offsite:coldmail-backups
   RCLONE_CONFIG=/etc/coldmail/rclone.conf
   ```

   If `age` is not acceptable to you, `BACKUP_ENCRYPTION=gpg` with `BACKUP_GPG_PASSPHRASE_FILE=/etc/coldmail/backup.passphrase` encrypts with `gpg --symmetric` instead; then the passphrase takes the place of the private key in everything below and is held the same way.
3. **The off-host copy.** `rclone` copies each set to an S3-compatible bucket or an SFTP target. Make the remote with `rclone config` (as the backup user) and give the backup user a credential that can **write** and **list** the bucket but not delete or overwrite (turn on the bucket's object lock or versioning, and let the bucket's own lifecycle rule expire old sets): then a compromised backup host cannot erase the backups. Placeholders only in this repository; the remote's name and the bucket are yours.
4. **Run it once by hand**, as the backup user:

   ```
   set -a; . /etc/coldmail/backup.env; set +a
   bash /opt/coldmail/deploy/backup/dump.sh; echo "exit $?"
   ls -l /var/backups/coldmail
   ```

   Expected: exit 0, a set of three files, `last_success`, and (with a remote) `last_offsite_success`.
5. **Schedule it.** The systemd units are in `deploy/backup/systemd/`:

   ```
   sudo cp deploy/backup/systemd/coldmail-backup.service deploy/backup/systemd/coldmail-backup.timer /etc/systemd/system/
   sudo systemctl daemon-reload && sudo systemctl enable --now coldmail-backup.timer
   systemctl list-timers coldmail-backup.timer
   ```

   The timer runs at 03:17 UTC with a random delay of up to ten minutes and catches up after a downtime. Where there is no systemd, `deploy/backup/systemd/coldmail-backup.cron.example` is the same thing as a cron line.

### Retention

`dump.sh` runs `prune.sh` after a good backup: **the newest backup of each of the last 14 days, the newest of each of the last 8 weeks, and always the newest 3**, whatever the days and weeks say (`BACKUP_KEEP_DAILY`, `BACKUP_KEEP_WEEKLY`, `BACKUP_KEEP_MIN`; the minimum cannot be set below 1). It deletes only files of the exact form `coldmail-<stamp>.(dump.age|dump.gpg|manifest.json|sha256)`; a half-written set is kept for 48 hours and then removed only when a complete one exists; a set dated in the future (a wrong clock) stops it with nothing deleted. `prune.sh --remote remote:path` applies the same rules to the off-host copy; the safer arrangement is the bucket's own lifecycle rule (section 4, step 3). Run `prune.sh --dir <dir> --dry-run` to see what it would do.

### What the alert reads

The metrics and alert chunk (B2) reads three small files in `BACKUP_DIR`, each a few `key=value` lines whose own modification time is the time of the event:

| File | Written when | Keys |
|---|---|---|
| `last_success` | a complete set is on disk | `epoch`, `iso`, `name`, `bytes`, `sha256`, `facts` |
| `last_offsite_success` | the off-host copy of that set is done | `epoch`, `iso`, `name` |
| `last_failure` | a run ended in an error (removed by the next good run) | `epoch`, `iso`, `exit`, `reason` |

Alert when `last_success` is older than 26 hours, when `last_offsite_success` is older than 26 hours (if a remote is set), or when `last_failure` exists.

### Exit codes of `dump.sh`

| Code | Meaning |
|---|---|
| 0 | a complete set; the off-host copy done when configured |
| 1 | a configuration or usage error; nothing was written |
| 2 | a tool is missing, the database cannot be reached, or another backup holds the lock |
| 3 | the dump failed (`pg_dump` or the encryption) |
| 4 | the manifest or the checksum could not be made |
| 5 | the set is on the host but the off-host copy failed (`last_success` is written; the next run copies the new set) |
| 6 | the set is complete but pruning failed (nothing was lost) |

## 5. The keys

### What is not in the database, and what it costs to lose it

| Key (file name in the secrets directory) | Read by | Read from | Losing it |
|---|---|---|---|
| `m1.pepper` | module 1 | `TM_PEPPER` (the exact bytes of the variable: the file must hold the value with **no trailing newline**) | every stored address hash, every verification and cache row, the whole history of module 1 stops joining any address. **Irrecoverable.** |
| `m1.queue-key` (and `m1.queue-key.prev` during a rotation) | module 1 | `TM_QUEUE_ADDR_KEY`, `TM_QUEUE_ADDR_KEY_PREV` | the addresses of a job in flight cannot be read; the job cannot resume and must be run again |
| `m2.master-key`, `m2.credential-key-id` | module 2's Control | the file named by `KMS_DEV_KEY_FILE` (32 raw bytes) and `CREDENTIAL_KEY_ID` | every stored SMTP credential of module 2 is ciphertext nobody can open. **Irrecoverable.** |
| `m3.master-key`, `m3.credential-key-id` | module 3's Control | the same two variables | every user's stored SMTP password is unreadable; each user must enter it again. **Irrecoverable.** The failure is silent until the first send of each account: a clean start proves nothing |
| `platform.unsubscribe-secret` | the platform | `PLATFORM_UNSUBSCRIBE_SECRET` | every unsubscribe link already sent answers "not valid": recipients of past mailings can no longer opt out through it. Replaceable, at that price |
| `platform.m1-key-secret`, `platform.m1-key-version` | the platform | `PLATFORM_M1_KEY_SECRET`, `PLATFORM_M1_KEY_VERSION` | every user's module 1 key derives from it; lose it and each user needs a new key version provisioned. Replaceable, at that price |

`deploy/backup/keys.list` is this table as data: one line per key, whether it is required, and its class. If your deployment keeps a key under another file name, change the first column of that file and nothing else.

**What is deliberately not in the bundle:** the database roles' passwords (set again by the install steps from your secret store), the module service tokens and worker tokens (minted again with each module's own tool; their hashes are in the module's environment and database), the mTLS certificates (issued again), the Supabase keys (the provider's), and the private key that opens the bundle.

### Export the bundle (on the host that holds the secrets directory)

```
set -a; . /etc/coldmail/backup.env; set +a
BACKUP_SECRETS_DIR=/etc/coldmail/secrets \
  bash /opt/coldmail/deploy/backup/export-keys.sh --out /root/coldmail-keys-$(date -u +%Y%m%d).age
```

It writes one encrypted file with every key of `keys.list` that exists and a manifest of names, sizes and SHA-256s (no value). It **refuses** (no file written) when a required key is missing, empty or implausibly large, and when `--out` is inside the secrets directory. It prints the checklist below. Then:

1. **Copy the bundle off the host to two places** that fail independently, and delete the host's copy.
2. **Fill in the checklist** and keep it with the copies:

   ```
   [ ] copy 1: ______________    copy 2: ______________
   [ ] private key held offline by: ______________  and  ______________
   [ ] last restored in a drill on: ____-__-__  by: ______________
   ```
3. **Export a new bundle after every rotation** and every change of a key file, and when a person who held the private key leaves.

### Restore the bundle

```
bash /opt/coldmail/deploy/backup/import-keys.sh --bundle coldmail-keys-20261129.age --to /etc/coldmail/secrets-restored --identity coldmail-backup.key
```

It decrypts, checks that the archive is flat and holds only plain files with plain names and none larger than 4 KiB, checks every file's SHA-256 against the bundle's own manifest, checks that every required key of `keys.list` is there, and **only then** writes the files, mode 600, into a directory that did not exist or was empty (it never overwrites a key). Then give each file to the service that reads it: the two master keys to the owner of the Controls' key mount (mode 400, owned by the Control's user: the modules' install guides), and set the variables of the table above from the files.

### Rotation and old backups

A dump holds data **encrypted or hashed under the keys that were current when it was made**. So:

- **The pepper is never rotated casually.** A new pepper de-joins the whole history. Rotation, if ever forced, is a migration of module 1's history, not an operator command.
- **Module 2 and 3's master keys have no rotation in V1** (module 3's accepted-risk record says so). If a leak forces a change, every user re-enters their SMTP password under the new key, and the dumps made before the change contain credentials that only the **old** key opens. **Keep the old key bundle for as long as any dump made under it exists** (14 days of dailies and 8 weeks of weeklies, so about two months after the last dump under that key), name it by date, and write the date range in the checklist. Delete an old bundle only after the last dump that needs it has been pruned.
- **The queue key** rotates through `TM_QUEUE_ADDR_KEY_PREV` for the length of the overlap. The bundle holds both while it lasts.
- **The unsubscribe secret and module 1's key secret** can be replaced at the prices in the table; after replacing, export a new bundle.
- A restore of an old dump with the **current** keys works for everything except what was encrypted under a key that has since been replaced.

## 6. Restoring, step by step

Everything here runs on a machine that has the client tools, `age` and a checkout of this repository **at the release the manifest names** (`"release"` in the manifest; the install steps of a newer release may have changed the schema, and the restore refuses a database that is not at the dump's migration level: restore at the dump's release, then upgrade).

**Step 1: fetch** from the off-host copy: the set (`.dump.age`, `.manifest.json`, `.sha256`) into a directory, the newest key bundle, and bring the private key. Check the copy: `(cd <dir> && sha256sum -c <name>.sha256)`.

**Step 2: a new database.** A new Supabase project (or an empty database that has the provider's `auth` schema). Note the **direct** connection string of the `postgres` role. Do not run any migration yet; `restore.sh` runs the install steps, or you run them yourself in the order of [`install.md`](install.md) and tell it so (below).

**Step 3: the keys.**

```
bash deploy/backup/import-keys.sh --bundle <bundle>.age --to <secrets dir> --identity <private key file>
```

**Step 4: the restore.** Set the libpq variables for the **new** database (`PGHOST`, `PGUSER=postgres`, `PGPASSWORD` or `PGPASSFILE`, `PGDATABASE`, `PGSSLMODE=require`), then give the migrations as hooks. A hook is a command line `restore.sh` runs for you from the repository directory, with these variables set: `RESTORE_PLATFORM_MIGRATIONS_DIR` (a directory of the platform's migration files **up to the dump's level and no further**), `RESTORE_LEVEL_PLATFORM`, `RESTORE_LEVEL_M1`, `RESTORE_LEVEL_M2`, `RESTORE_LEVEL_M3`. For example, with the production bundle's migrators installed as commands:

```
export RESTORE_HOOK_MIGRATE_PLATFORM='PLATFORM_MIGRATIONS_DIR="$RESTORE_PLATFORM_MIGRATIONS_DIR" platform-migrate up-and-set-password'
export RESTORE_HOOK_MIGRATE_M1='<module 1: its migrator, then ALTER ROLE verify_app PASSWORD ...>'
export RESTORE_HOOK_MIGRATE_M2='<module 2: its migrator, up-and-set-password>'
export RESTORE_HOOK_MIGRATE_M3='<module 3: its migrator, up-and-set-password>'
bash deploy/backup/restore.sh --backup-dir <dir> --set latest --identity <private key file>
```

(`PLATFORM_MIGRATE_DATABASE_URL`, `PLATFORM_APP_PASSWORD` and the modules' own variables are in the environment of the hooks, as they are at an install.) `restore.sh` runs, in order:

| Step | What | If it fails |
|---|---|---|
| 1 | the checksums of the dump and the manifest equal the `.sha256` file, and the manifest names this dump | exit 3: the copy is damaged or altered; fetch another. **Nothing was touched** |
| 2 | the dump decrypts: a wrong private key or a single changed byte fails the encryption's own authentication | exit 4. **Nothing was touched** |
| 3, 4 | it is a `pg_dump` archive with table data, and the manifest names a migration level and enough facts | exit 5. **Nothing was touched** |
| 5 | the target answers and holds no data (a target that holds data is refused; `--wipe` with `RESTORE_CONFIRM_WIPE=<database name>` replaces it on purpose) | exit 2 or 6 |
| 6 | the install steps: `db/install/preprovision.sql` (built in), your hooks for the four migrations, `db/install/postmodule1.sql` (built in, after module 1's) | exit 7: the failing step is named; discard the database and start from a fresh one |
| 7 | every schema is at the dump's migration level | exit 7 |
| 8 | the monthly partitions of module 1's raw log that the dump holds data for exist (module 1's own function creates the missing ones) | exit 7 |
| 9 | every table of the dump exists | exit 7 |
| 10 | **one transaction**: the foreign keys are set aside, the user triggers switched off, the tables emptied, the data loaded, the foreign keys put back and **validated**, the triggers switched on | exit 8: the transaction rolled back; the database holds what it held before |
| 11, 12 | the tables analysed; the checks (below) | exit 9: restored but wrong: **do not use it** |

Why the triggers are off while the data loads: the dump holds the balances, the reserves and every ledger row exactly as they were, and a trigger that fired on the load would count them twice (the ledger trigger maintains the balances) or refuse them (the append-only guards, the job lifecycle). The server's own constraint triggers stay on; the foreign keys are put back **validated**, which is a full scan of the restored rows against them: a row that points at nothing fails the restore here.

The checks of step 12 are printed as a table (CHECK, EXPECTED from the manifest, RESTORED, RESULT). It must show `PASS` for: the ledger's row count and **hash** equal to the manifest's, the balances' hash and each module's balance sums equal, every other comparable fact equal (a count of every table and the hashes of ten), `platform.balance_drift`, `platform.reserve_overdrawn` and `platform.job_settlement_drift` empty, the user triggers all on, the foreign keys all valid. It shows `INFO` for the jobs the engine will pick up. It shows `WARN`, and does not fail, for the one thing it cannot bring back by itself, the logins.

**Step 5: the logins.** `public.users.auth_user_id` is a foreign key to the provider's `auth.users`, which a logical dump does not carry. If you restored into the **same project**, or from a PITR restore, the logins are there and the table says `0` users without a login. If you restored into a **new empty project**, the restore reports how many users have no login and leaves that one key `NOT VALID` (it still guards every new row). Each such user needs a login **with the same id** (the platform's user id *is* the login's id): create them with the provider's tools (the dashboard's *Authentication*, or the Auth admin API, which accepts an id), set their email, and let them use "forgot password". Administrators must also enrol their second factor again with a new enrolment code. When the logins exist:

```
bash deploy/backup/restore.sh --validate-logins
```

It validates the key and says so. Until then the users concerned cannot sign in; nothing else is affected. Test this once on the real provider in the first drill: it is the one step the CI drill makes with a plain `INSERT` into `auth.users` and cannot prove against a hosted project.

**Step 6: start.** Put the keys in place (the master keys for the Controls; the variables for module 1 and the platform), point every service at the new database ([`config-reference.md`](config-reference.md)), and start the modules **before** the platform. Module 2's and module 3's workers register again with the tokens their `boxes` rows (restored) hold hashes of; if a worker's token is lost, mint a new one with the module's own tool and update its row as at an install.

**Step 7: the platform.** Start one instance. The job engine runs in the leader and picks up the jobs that were in flight (`running`, `paused`, `cancelling`, `completing`): each is looked at at the next pass, module 1 resumes a job whose queue key came back, and the engine records and charges what finishes. Watch `select status, count(*) from platform.jobs group by 1` and the log lines `job moved by the engine`.

**Step 8: check, with your own eyes** (the CI drill does all of these and prints what it compared):

```
select count(*) from platform.balance_drift;        -- 0
select count(*) from platform.reserve_overdrawn;    -- 0
select count(*), max(id) from platform.ledger;      -- equal to eq.ledger.rows and eq.ledger.max_id in the manifest
```

- **A stored module 3 credential still decrypts.** Press the Test button of one user's SMTP account in the app, or call module 3: `POST /v1/send-byo/accounts/<id>/test?user_id=<user>` with the service token. `verification.state` must be `verified`. Then send one real message through an account that is yours to a mailbox that is yours. A wrong master key starts cleanly and fails here, as `credential decrypt failed`.
- **Module 2** the same with one account's send. **Module 1:** verify one address that was verified before the loss and look at `verify.verifications`: a new row with the same `email_hash` means the pepper is the right one.
- **Consent:** a recipient who unsubscribed before the loss is still in `platform.suppressions`, and a new job that lists them skips them.
- **Upgrade** to the current release with the normal procedure when the dump's release is older, and only after the checks pass.

## 7. If a restore stops

| Exit | Meaning | What to do |
|---|---|---|
| 1 | a usage error | read the usage text |
| 2 | a tool is missing or the database cannot be reached | the message names it |
| 3 | the copy does not match its checksum, or the manifest is not the dump's | fetch the set from the other copy |
| 4 | the dump did not decrypt | the wrong private key, or a changed file: try the other key holder, fetch another copy |
| 5 | not a dump, or a manifest with too few facts | the file is not what `dump.sh` wrote |
| 6 | the target holds data | use an empty database, or `--wipe` and `RESTORE_CONFIRM_WIPE=<name>` if replacing it is the intent |
| 7 | the install steps are not at the dump's level, or one failed | the message names the step; fix and start from a fresh database |
| 8 | the restore transaction failed and was rolled back | the error is printed; if it names a missing table or column, the install steps are at the wrong release |
| 9 | the checks failed | the table says which; the database is restored but wrong: discard it |

## 8. The drill, and what CI proves

**CI** (the `harness` workflow, dispatched with scope `restore`) runs the whole thing on a runner, with the real scripts:

1. brings up the stack (module 1 with a fixture DNS, modules 2 and 3 with their workers, the sinks, one platform instance, the database image of a real install) and gives it a life: users with credits at module 1 and 2, settled jobs of all three modules, a module 3 account with a stored credential and a send through it, a real one-click unsubscribe, and **one module 1 job still running**;
2. writes what it will compare to a directory **outside the stack's volumes**, runs `dump.sh` and `export-keys.sh` with an age key pair made for the run, and copies the set and the bundle to a directory the stack never mounts;
3. **destroys everything**: containers, volumes, network, the secrets directory, the host's backup directory, the modules' own key files, and overwrites the environment file's copies of the keys;
4. makes a **fresh database and a fresh secrets directory**, runs the control cases (one flipped byte; a flipped byte whose checksum was made good again; the wrong private key: each refused before the database is touched, which is read back), `import-keys.sh`, and `restore.sh` with the install steps as hooks;
5. starts the modules on the restored keys and asserts: every user's balances equal the recorded ones, the ledger's rows and digest equal, the jobs by status equal, the stored ciphertexts equal, module 1's append-only verification log still holds, as its oldest rows, exactly the rows the backup held (a count at least as large and an order-independent digest of those rows equal to the one recorded before the destroy: module 1 has appended to the log since it started, and a lost or altered row is red), the drift views empty, the unsubscribed address suppressed through the platform's own filter, module 1's restored pepper writes the same hash, module 3's stored credential decrypts, and a new message of the **old** module 2 and module 3 accounts reaches the sink;
6. starts the platform: the job that was running **resumes and ends**, the scenario program's `verify` holds every invariant for it (reserve fully released, charged items equal settled results), and a **new** module 2 send job works;
7. runs the **negative controls**: module 3 started with a wrong master key and module 1 with a wrong pepper must make the same checks say no; the right keys are put back.

**What only the owner can prove** (CI cannot): the real Supabase project (PITR, the logins, the direct connection, the exposed-schema setting), the real bucket and `rclone` remote, the real size and time of a restore, and that the two key holders can really open the bundle. **Rehearse on staging**: once now, then every quarter and after every change of key, restore the newest set into a scratch project, run the checks of step 8, time it, and write the date and the time in the checklist of section 5. The first drill on the real size is what turns "up to a day of loss" and "a restore takes about..." from estimates into numbers.

## 9. Owner actions (these also go to `OWNER-ACTIONS.md`)

1. **Turn PITR on** in the Supabase project and choose a retention of at least 7 days (section 3).
2. **Make the age key pair** off the host; give the public key to the backup host; hold the private key in two places with two named people (section 4).
3. **Give the backup host its environment**: the direct connection of the `postgres` role in a password file, `PGSSLMODE=require`, the age public key, the `rclone` remote of the off-host bucket (with a credential that cannot delete), `BACKUP_RELEASE` (section 4).
4. **Export the key bundle**, copy it off the host to two places, fill in the checklist, and export a new one after every rotation (section 5).
5. **Schedule the backup** (the systemd timer or the cron line) and wire `last_success` and `last_offsite_success` into the alert (chunk B2).
6. **Run the first restore drill on staging** with the real provider and the real size; test the logins step on the real project; record the date and the duration (sections 6 and 8).
7. **Decide who holds the keys** and review it when someone leaves.

## 10. Not checked here

- CI restores into a database of the **same image a real install runs on**, not a hosted Supabase project: the provider's pooler, its PITR, its backups, its dashboard, what it does when a login is created again and whether its role has every privilege the restore needs on the day are the owner's to prove (section 8).
- The off-host copy is `rclone`'s: the drill copies to a directory, not to a bucket, and `prune.sh --remote` and the bucket's lifecycle rule are tested with a stand-in.
- The time and the memory of a restore of a **production-sized** database. The restore reads the whole archive and validates every foreign key by a scan.
- The restore transaction is proved when the stack is quiet. The dump's snapshot is what makes a **live** dump consistent; the drill runs that code but not under concurrent writes.
- **Authenticity of a backup against someone who can write to the backup store.** `age` encrypts to a public key, so anyone who has it can make a valid file. Protect the bucket (object lock, a credential that cannot delete or overwrite) and compare the `.sha256` of a copy with the one of another place.
- A rotation of any key: the drill restores keys, it does not rotate them (section 5 says what a rotation does to old dumps).
