# deploy/backup — the backups, the key bundle and the restore

The plan, the procedure and the reasons are in [`Docs/backup-restore.md`](../../Docs/backup-restore.md). This page says what is in the directory and how to run each part. Run the scripts with `bash` (`bash dump.sh`); they do not depend on an executable bit.

## The files

| File | What it does |
|---|---|
| `dump.sh` | the daily logical backup: one snapshot, `pg_dump | age` (or gpg), a manifest, a checksum file, the markers, the off-host copy (`rclone`), retention. Configuration is the environment only (`systemd/backup.env.example`) |
| `dump-pipe.sh` | the pipeline `dump.sh` runs inside its snapshot session (not for direct use) |
| `manifest.sql` | the facts of a database (counts, hashes, sums, migration levels, partitions): run by `dump.sh` in the snapshot and by `restore.sh` on the restored database |
| `verify-manifest.sh` | compares a manifest with the facts of a database, one line per fact; exit 0 only when every comparable fact is equal |
| `prune.sh` | the retention policy: the newest of each of the last 14 days and 8 weeks, always the newest 3; only files of the exact backup names; `--dry-run`, `--remote` |
| `export-keys.sh` | one encrypted bundle of the keys in `keys.list`, for the owner to copy off the host; prints the custody checklist |
| `import-keys.sh` | restores the bundle into a new directory after checking every file against the bundle's own manifest |
| `keys.list` | the key material a restore cannot do without: name, class, required or not |
| `restore.sh` | restores a set into a fresh database (checksum, decryption, install steps, one transaction, validation) and prints the table of checks; `--validate-logins` |
| `restore-pre.sql`, `restore-post.sql` | the two halves of the restore transaction around the data |
| `lib.sh` | the helpers the scripts share |
| `systemd/` | the service and timer units, the environment example, the cron line |
| `*-selftest.sh` | the selftests of the scripts (below) |

## The commands

```
# the backup (the environment is /etc/coldmail/backup.env)
dump.sh
prune.sh --dir /var/backups/coldmail --dry-run

# the keys (BACKUP_AGE_RECIPIENT is the public key; the private key is never on the host)
export-keys.sh --out coldmail-keys-<date>.age --secrets-dir /etc/coldmail/secrets
import-keys.sh --bundle coldmail-keys-<date>.age --to <new directory> --identity <private key file>

# the restore (libpq variables of the NEW database; hooks for the install steps: see restore.sh's header)
restore.sh --backup-dir <dir> --set latest --identity <private key file>
restore.sh --validate-logins
```

## The exit codes

`dump.sh`: 0 done, 1 configuration, 2 tool or database or lock, 3 dump, 4 manifest or checksum, 5 off-host copy failed, 6 prune failed. `restore.sh`: 0 passed, 1 usage, 2 tool or database, 3 checksum, 4 decryption, 5 not a dump or no usable manifest, 6 target holds data, 7 install steps or migration level, 8 the restore transaction failed (rolled back), 9 the checks failed. `import-keys.sh`: 1 usage, 2 tool, 3 does not decrypt, 4 not a bundle `export-keys.sh` wrote, 5 a required key is missing, 6 the target is not empty. `export-keys.sh`: 1 usage, 2 tool, 3 a required key is missing, 4 write failed. `prune.sh`: 1 usage, 2 unreadable, 3 a delete failed, 4 clock refused, 5 internal.

## The markers the alert reads

In `BACKUP_DIR`: `last_success` (`epoch`, `iso`, `name`, `bytes`, `sha256`, `facts`), `last_offsite_success` (`epoch`, `iso`, `name`) and `last_failure` (`epoch`, `iso`, `exit`, `reason`; removed by the next good run). One `key=value` per line; the file's modification time is the time of the event.

## The selftests

Run by the `gates` workflow on every push; each has paired failing cases and a minimum number of cases:

| Selftest | Proves |
|---|---|
| `prune-selftest.sh` | the retention policy, the never-delete-the-newest rule, what is and is not a backup file, the clock refusal, the off-host path against a stand-in `rclone` |
| `verify-manifest-selftest.sh` | the manifest writer and reader round trip; every kind of difference is red and names its key; an empty manifest is red |
| `keys-selftest.sh` | the key bundle: every refusal writes nothing; a wrong key or one changed byte is exit 3; a tampered or hostile archive is exit 4; gpg round trip |
| `dump-selftest.sh` | `dump.sh` end to end against stand-ins: the set, the markers, the round trip through the real `verify-manifest.sh`, every failure and its marker, the off-host order, retention |
| `restore-selftest.sh` | `restore.sh` refuses, in order and before any write, a damaged copy, a manifest that is not the dump's, a wrong key, a non-archive, a target with data, an unconfirmed `--wipe`, missing install steps and a wrong level |

What they do **not** cover: a real database, a real `age`, a real remote, systemd. Those are the harness scope `restore` (`tests/harness/restore/stage.sh`), which destroys a running stack and restores it from a backup set and a key bundle alone, and the owner's own first drill.
