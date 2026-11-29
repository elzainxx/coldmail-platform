#!/usr/bin/env bash
# dump.sh — the daily logical backup of the platform's database. Docs/backup-restore.md is the plan; deploy/backup/README.md is the short version.
#
#   dump.sh
#
# WHAT IT WRITES, into $BACKUP_DIR, one SET per run, named <prefix>-<UTC stamp> (for example coldmail-20261129T031700Z):
#   <name>.dump.age        a custom-format pg_dump of the tables the platform and the modules own, encrypted to your age PUBLIC key (or <name>.dump.gpg: gpg --symmetric with a passphrase file)
#   <name>.manifest.json   what the dump holds: row counts, SHA-256 of the tables that carry money, identity and consent, balance sums, migration levels, the time. No personal data, no key.
#   <name>.sha256          the checksums of the two files above (the set is COMPLETE only when this file exists: it is written last)
#   last_success           a marker the metrics and the alert read (see "Markers" below)
# WHAT IT COVERS: the schemas platform, verify, send_managed, send_byo and the two tables public.users and public.job_items. NOT the provider's own schemas (auth, storage, ...), NOT the roles (the install
# steps create them: Docs/install.md), NOT the migration tracking tables' rows (the install steps write them).
# ONE SNAPSHOT: a psql session holds a SERIALIZABLE, READ ONLY, DEFERRABLE transaction (it waits for a moment at which no write can make the read anomalous), exports its snapshot, pg_dump dumps THAT snapshot,
# and the manifest facts are read in the same transaction. The dump and the manifest therefore describe one database state even while the platform writes.
# THE DATABASE ROLE: the migrating owner (the `postgres` role on Supabase), through the DIRECT connection on port 5432 (not a transaction-mode pooler). It is not a superuser there and needs none: it reads the
# tables through its membership of the schema owner roles (Docs/backup-restore.md says which).
#
# CONFIGURATION (environment; /etc/coldmail/backup.env under systemd). Nothing is read from the command line.
#   BACKUP_DIR                    required   where the sets are written (created mode 700)
#   BACKUP_ENCRYPTION             age (default) or gpg
#   BACKUP_AGE_RECIPIENT          the age PUBLIC key (starts with age1), or BACKUP_AGE_RECIPIENT_FILE: a file of public keys. The private key lives offline: owner action.
#   BACKUP_GPG_PASSPHRASE_FILE    for gpg: a file holding the passphrase
#   PGHOST PGPORT PGUSER PGPASSWORD (or PGPASSFILE) PGDATABASE PGSSLMODE    the libpq connection; use the direct, session-mode connection; on Supabase set PGSSLMODE=require
#   BACKUP_NAME_PREFIX            default coldmail
#   BACKUP_RELEASE                optional text written into the manifest (the release tag the platform runs: a restore uses the code of that release)
#   BACKUP_RCLONE_REMOTE          optional `remote:path` of the off-host copy (an S3-compatible bucket or an SFTP target); the rclone configuration is yours (RCLONE_CONFIG); BACKUP_REQUIRE_OFFSITE=yes makes it mandatory
#   BACKUP_PRUNE                  yes (default) or no: run prune.sh after a good backup; BACKUP_KEEP_DAILY (14), BACKUP_KEEP_WEEKLY (8), BACKUP_KEEP_MIN (3, never deleted)
#   PSQL, AGE, GPG, RCLONE        the commands of the tools when they are not on the PATH (lib.sh)
#
# Markers (BACKUP_DIR; one `key=value` per line; the file's own modification time is the time of the event):
#   last_success            written when a complete set is on disk: epoch, iso, name, bytes, sha256, facts
#   last_offsite_success    written when the off-host copy of that set is done (only when BACKUP_RCLONE_REMOTE is set)
#   last_failure            written when a run ends in an error: epoch, iso, exit code, reason (never a key or a password)
# Exit status:
#   0 done (a complete set; the off-host copy done when configured)       1 a configuration or usage error, nothing written
#   2 a tool is missing, the database cannot be reached or the lock is held   3 the dump failed (pg_dump or the encryption)   4 the manifest or the checksum could not be made
#   5 the set is on disk but the off-host copy failed (last_success IS written; the next run copies again)      6 the set is complete but pruning failed (nothing is lost)
set -u -o pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh"

fail_marker() { # called by bk_die: records the failure for the alert
  local code="$1" reason="$2"
  [ -n "${BACKUP_DIR:-}" ] && [ -d "$BACKUP_DIR" ] || return 0
  bk_marker "$BACKUP_DIR/last_failure" "epoch=$(date -u +%s)" "iso=$(date -u +%Y-%m-%dT%H:%M:%SZ)" "exit=$code" "reason=$(printf '%s' "$reason" | tr -c 'A-Za-z0-9 .,:;=_/()-' '?' | cut -c1-200)" || true
}
BK_ON_DIE=fail_marker

# ── configuration ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
[ -n "${BACKUP_DIR:-}" ] || bk_die 1 "BACKUP_DIR is not set"
bk_safe_path "$BACKUP_DIR" || bk_die 1 "BACKUP_DIR must use only letters, digits and _ . / - (it is written into a generated script)"
case "$BACKUP_DIR" in /*) ;; *) bk_die 1 "BACKUP_DIR must be an absolute path";; esac
PREFIX="${BACKUP_NAME_PREFIX:-coldmail}"; bk_valid_prefix "$PREFIX" || bk_die 1 "BACKUP_NAME_PREFIX must be lower-case letters, digits and hyphens, starting with a letter, at most 30 characters"
ENC="${BACKUP_ENCRYPTION:-age}"; export BACKUP_ENCRYPTION="$ENC"
SUFFIX="$(bk_enc_suffix)" || bk_die 1 "BACKUP_ENCRYPTION must be age or gpg"
reason="$(bk_enc_check 2>&1)" || bk_die 1 "$reason"
if [ "$ENC" = age ] && [ -n "${BACKUP_AGE_RECIPIENT:-}" ]; then [[ "$BACKUP_AGE_RECIPIENT" =~ ^age1[a-z0-9]{20,100}$ ]] || bk_die 1 "BACKUP_AGE_RECIPIENT is not shaped like an age public key"; fi
if [ "$ENC" = age ] && [ -n "${BACKUP_AGE_RECIPIENT_FILE:-}" ]; then bk_safe_path "$BACKUP_AGE_RECIPIENT_FILE" || bk_die 1 "BACKUP_AGE_RECIPIENT_FILE must use only letters, digits and _ . / -"; fi
if [ "$ENC" = gpg ]; then bk_safe_path "$BACKUP_GPG_PASSPHRASE_FILE" || bk_die 1 "BACKUP_GPG_PASSPHRASE_FILE must use only letters, digits and _ . / -"; fi
KEEP_DAILY="${BACKUP_KEEP_DAILY:-14}"; KEEP_WEEKLY="${BACKUP_KEEP_WEEKLY:-8}"; KEEP_MIN="${BACKUP_KEEP_MIN:-3}"
for v in "$KEEP_DAILY" "$KEEP_WEEKLY" "$KEEP_MIN"; do case "$v" in ''|*[!0-9]*) bk_die 1 "BACKUP_KEEP_DAILY, BACKUP_KEEP_WEEKLY and BACKUP_KEEP_MIN must be whole numbers";; esac; done
[ "$KEEP_MIN" -ge 1 ] || bk_die 1 "BACKUP_KEEP_MIN must be at least 1: a prune that may delete the newest backup is refused"
PRUNE="${BACKUP_PRUNE:-yes}"; case "$PRUNE" in yes|no) ;; *) bk_die 1 "BACKUP_PRUNE must be yes or no";; esac
REMOTE="${BACKUP_RCLONE_REMOTE:-}"
case "${BACKUP_REQUIRE_OFFSITE:-no}" in yes) [ -n "$REMOTE" ] || bk_die 1 "BACKUP_REQUIRE_OFFSITE=yes but BACKUP_RCLONE_REMOTE is not set";; no) ;; *) bk_die 1 "BACKUP_REQUIRE_OFFSITE must be yes or no";; esac
if [ -n "$REMOTE" ]; then [[ "$REMOTE" =~ ^[A-Za-z0-9_.-]+:[A-Za-z0-9_./-]*$ ]] || bk_die 1 "BACKUP_RCLONE_REMOTE must look like remote:path (letters, digits and _ . / - only)"; fi
RELEASE="${BACKUP_RELEASE:-}"; [[ "$RELEASE" =~ ^[A-Za-z0-9_.+-]{0,64}$ ]] || bk_die 1 "BACKUP_RELEASE may hold only letters, digits and _ . + - (at most 64)"

bk_tool PSQL_C PSQL psql
bk_need_cmd "${PSQL_C[0]}" sha256sum awk sort tr mktemp flock
[ "$ENC" = age ] && { bk_tool AGE_C AGE age; bk_need_cmd "${AGE_C[0]}"; }
[ "$ENC" = gpg ] && { bk_tool GPG_C GPG gpg; bk_need_cmd "${GPG_C[0]}"; }
[ -z "$REMOTE" ] || { bk_tool RCLONE_C RCLONE rclone; bk_need_cmd "${RCLONE_C[0]}"; }

umask 077
mkdir -p "$BACKUP_DIR" || bk_die 2 "cannot create $BACKUP_DIR"
chmod 700 "$BACKUP_DIR" 2>/dev/null || true
exec 9> "$BACKUP_DIR/.lock" || bk_die 2 "cannot open the lock file in $BACKUP_DIR"
flock -n 9 || bk_die 2 "another backup is running (the lock $BACKUP_DIR/.lock is held)"

STAMP="$(bk_stamp)"; NAME="$PREFIX-$STAMP"
while [ -e "$BACKUP_DIR/$NAME.sha256" ]; do sleep 1; STAMP="$(bk_stamp)"; NAME="$PREFIX-$STAMP"; done   # two runs in one second must not share a name
WORK="$BACKUP_DIR/.work-$NAME"; mkdir -p "$WORK" || bk_die 2 "cannot create $WORK"
cleanup() { rm -rf "$WORK"; rm -f "$BACKUP_DIR/$NAME".*.partial 2>/dev/null || true; }
trap cleanup EXIT
DUMP="$BACKUP_DIR/$NAME.dump.$SUFFIX"; MAN="$BACKUP_DIR/$NAME.manifest.json"; SUM="$BACKUP_DIR/$NAME.sha256"
bk_safe_path "$WORK" || bk_die 1 "the work path $WORK has a character this script does not write into a generated script"

# ── the database answers, and we can read what we dump ──────────────────────────────────────────────────────────────────────────────────────────────────────────
"${PSQL_C[@]}" -X -q -A -t -v ON_ERROR_STOP=1 -c 'SELECT 1' > /dev/null 2> "$WORK/connect.err" || { bk_die 2 "the database cannot be reached (the libpq variables PGHOST, PGUSER, PGPASSWORD, PGDATABASE; PGSSLMODE=require for Supabase): $(tr -c 'A-Za-z0-9 .,:;=_/()-' '?' < "$WORK/connect.err" | head -c 200)"; }
bk_info "backup $NAME: connected; encryption $ENC; the set goes to $BACKUP_DIR"

# ── one snapshot: the dump and the facts ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
PARTIAL="$DUMP.partial"
PIPE_ENV="BK_OUT='$PARTIAL' BK_STATUS='$WORK/pipe.status' BK_LIB='$HERE/lib.sh' BK_ENCRYPTION='$ENC'"
if [ "$ENC" = age ]; then
  if [ -n "${BACKUP_AGE_RECIPIENT:-}" ]; then PIPE_ENV="$PIPE_ENV BACKUP_AGE_RECIPIENT='$BACKUP_AGE_RECIPIENT'"; else PIPE_ENV="$PIPE_ENV BACKUP_AGE_RECIPIENT_FILE='$BACKUP_AGE_RECIPIENT_FILE'"; fi
else
  PIPE_ENV="$PIPE_ENV BACKUP_GPG_PASSPHRASE_FILE='$BACKUP_GPG_PASSPHRASE_FILE'"
fi
bk_safe_path "$HERE" || bk_die 1 "the directory of the scripts ($HERE) has a character this script does not write into a generated script"
{
  echo '\set ON_ERROR_STOP on'
  echo 'BEGIN ISOLATION LEVEL SERIALIZABLE READ ONLY DEFERRABLE;'
  echo 'SET LOCAL statement_timeout = 0;'
  echo 'SELECT pg_export_snapshot() AS snap \gset'
  echo '\setenv BK_SNAPSHOT :snap'
  echo "\\! $PIPE_ENV bash '$HERE/dump-pipe.sh'"
  echo "\\o '$WORK/facts.tsv'"
  echo "\\i '$HERE/manifest.sql'"
  echo '\o'
  echo 'COMMIT;'
} > "$WORK/dump.sql"
"${PSQL_C[@]}" -X -q -A -t -v ON_ERROR_STOP=1 -f "$WORK/dump.sql" > "$WORK/psql.out" 2> "$WORK/psql.err" || bk_die 3 "the snapshot session failed: $(tr -c 'A-Za-z0-9 .,:;=_/()-' '?' < "$WORK/psql.err" | head -c 300)"
[ -s "$WORK/pipe.status" ] || bk_die 3 "the dump pipeline left no status: it did not run (the psql in use cannot run a shell command, or the path of dump-pipe.sh is not visible to it)"
read -r st_dump st_enc < "$WORK/pipe.status"
[ "$st_dump" = 0 ] || bk_die 3 "pg_dump failed (exit $st_dump)"
[ "$st_enc" = 0 ] || bk_die 3 "the encryption failed (exit $st_enc)"
[ -s "$PARTIAL" ] || bk_die 3 "the dump file is empty"
[ -s "$WORK/facts.tsv" ] || bk_die 4 "the manifest facts are empty: manifest.sql returned nothing"

# a quick look that the file is what it should be (an age file starts with its header; a gpg file is binary). It does NOT prove the dump is restorable: the restore drill does.
if [ "$ENC" = age ]; then head -c 21 "$PARTIAL" | grep -q '^age-encryption.org/v1' || bk_die 3 "the dump file does not start with an age header: the encryption did not run"; fi

# ── the facts, as the manifest ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
bk_facts_json < "$WORK/facts.tsv" > "$WORK/facts.json" 2> "$WORK/facts.err" || bk_die 4 "the facts could not be written into a manifest: $(head -c 200 "$WORK/facts.err")"
nfacts="$(wc -l < "$WORK/facts.json" | tr -d ' ')"; neq="$(grep -c '^eq\.' "$WORK/facts.tsv" || true)"
[ "$neq" -ge 20 ] || bk_die 4 "the manifest has only $neq comparable facts (at least 20 expected: a count per table and a hash per money table)"

DSHA="$(bk_sha256 "$PARTIAL")"; DBYTES="$(bk_file_size "$PARTIAL")"
mv -f "$PARTIAL" "$DUMP" || bk_die 4 "cannot move the dump into place"
{
  echo '{'
  echo '  "format": 1,'
  echo "  \"created_at\": \"$(date -u +%Y-%m-%dT%H:%M:%SZ)\","
  echo "  \"name\": \"$NAME\","
  echo "  \"release\": \"$RELEASE\","
  echo "  \"encryption\": \"$ENC\","
  echo "  \"dump_file\": \"$NAME.dump.$SUFFIX\","
  echo "  \"dump_bytes\": $DBYTES,"
  echo "  \"dump_sha256\": \"$DSHA\","
  echo '  "facts": {'
  cat "$WORK/facts.json"
  echo '  }'
  echo '}'
} > "$WORK/manifest.json" || bk_die 4 "cannot write the manifest"
mv -f "$WORK/manifest.json" "$MAN" || bk_die 4 "cannot move the manifest into place"
( cd "$BACKUP_DIR" && sha256sum -- "$NAME.dump.$SUFFIX" "$NAME.manifest.json" > "$WORK/set.sha256" ) || bk_die 4 "cannot compute the checksums"
( cd "$BACKUP_DIR" && cp "$WORK/set.sha256" "$NAME.sha256.partial" && sha256sum -c --quiet "$NAME.sha256.partial" ) || bk_die 4 "the checksum file does not verify the files it was made from"
mv -f "$BACKUP_DIR/$NAME.sha256.partial" "$SUM" || bk_die 4 "cannot move the checksum file into place"
bk_info "backup $NAME: complete: $DBYTES bytes, sha256 ${DSHA:0:16}..., $neq comparable facts"
bk_marker "$BACKUP_DIR/last_success" "epoch=$(date -u +%s)" "iso=$(date -u +%Y-%m-%dT%H:%M:%SZ)" "name=$NAME" "bytes=$DBYTES" "sha256=$DSHA" "facts=$neq" || bk_die 4 "cannot write the last_success marker"
rm -f "$BACKUP_DIR/last_failure"

# ── the copy off the host ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
rc=0
if [ -n "$REMOTE" ]; then
  ok=1
  for f in "$NAME.dump.$SUFFIX" "$NAME.manifest.json" "$NAME.sha256"; do   # the checksum file last: a remote set is complete only when it is there
    if ! "${RCLONE_C[@]}" copyto --checksum --retries 3 "$BACKUP_DIR/$f" "$REMOTE/$f" > "$WORK/rclone.out" 2>&1; then ok=0; bk_warn "the off-host copy of $f failed: $(tr -c 'A-Za-z0-9 .,:;=_/()-' '?' < "$WORK/rclone.out" | tail -c 200)"; break; fi
  done
  if [ "$ok" = 1 ]; then
    bk_marker "$BACKUP_DIR/last_offsite_success" "epoch=$(date -u +%s)" "iso=$(date -u +%Y-%m-%dT%H:%M:%SZ)" "name=$NAME" || true
    bk_info "backup $NAME: copied off the host to the remote"
  else
    bk_marker "$BACKUP_DIR/last_failure" "epoch=$(date -u +%s)" "iso=$(date -u +%Y-%m-%dT%H:%M:%SZ)" "exit=5" "reason=the off-host copy failed; the set is on this host" || true
    rc=5
  fi
else
  bk_info "backup $NAME: no BACKUP_RCLONE_REMOTE set, so the set is NOT copied off this host (a backup that lives only on the host does not survive the host)"
fi

# ── retention ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
if [ "$PRUNE" = yes ]; then
  if ! bash "$HERE/prune.sh" --dir "$BACKUP_DIR" --prefix "$PREFIX" --daily "$KEEP_DAILY" --weekly "$KEEP_WEEKLY" --min-keep "$KEEP_MIN" > "$WORK/prune.out" 2>&1; then
    bk_warn "pruning failed (nothing was lost): $(tr -c 'A-Za-z0-9 .,:;=_/()-' '?' < "$WORK/prune.out" | tail -c 300)"
    [ "$rc" = 0 ] && rc=6
  else
    bk_info "retention: $(tail -1 "$WORK/prune.out")"
  fi
fi
exit "$rc"
