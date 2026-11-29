#!/usr/bin/env bash
# restore.sh — restores a backup set made by dump.sh into a FRESH database, then proves the result against the backup's own manifest. Docs/backup-restore.md is the procedure; this is the step that does the work.
#
#   restore.sh --backup-dir DIR --set NAME|latest (--identity FILE | --passphrase-file FILE) [--wipe] [--facts-out FILE]
#   restore.sh --validate-logins              after the missing logins were created again: validate the foreign key that restore.sh left NOT VALID
#
#   --backup-dir DIR        where <name>.dump.age, <name>.manifest.json and <name>.sha256 are (a copy fetched from off the host)
#   --set NAME              the set to restore (coldmail-20261129T031700Z) or `latest`
#   --identity FILE         the age PRIVATE key (kept offline by its holders; given here for the length of the restore), or RESTORE_AGE_IDENTITY
#   --passphrase-file FILE  for a gpg backup (BACKUP_ENCRYPTION is read from the file's suffix), or RESTORE_GPG_PASSPHRASE_FILE
#   --wipe                  the target already holds data and may be REPLACED by the backup. Needs RESTORE_CONFIRM_WIPE=<the database's name>. Without it a target that holds data is refused.
#   --facts-out FILE        write the facts of the restored database (the manifest.sql output) here
#
# THE TARGET is the database the libpq variables name (PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE PGSSLMODE): a new, empty database (on Supabase: a new project, the DIRECT connection on port 5432) reached as the
# MIGRATING role (the `postgres` role), which is not a superuser and needs no more than the membership of the schema owner roles that the install steps gave it.
# THE STEPS, each printed as it runs (the table at the end says which passed):
#   1  the checksum of the dump and of the manifest equal the sha256 file's                         (exit 3)
#   2  the dump decrypts: a wrong private key or one changed byte stops here, before the database is touched   (exit 4)
#   3  it is a pg_dump archive and holds table data                                                  (exit 5)
#   4  the manifest names a migration level and the facts to prove                                    (exit 5)
#   5  the target answers and is empty (a target that holds data is refused without --wipe)           (exit 2, 6)
#   6  the INSTALL STEPS of Docs/install.md, at the level of the dump. preprovision (step 2) and postmodule1 (step 3b) are run by this script (psql); the four migrations (step 3) are YOUR hooks:
#        RESTORE_HOOK_MIGRATE_PLATFORM  RESTORE_HOOK_MIGRATE_M1 (migrations, then verify_app's password)  RESTORE_HOOK_MIGRATE_M2  RESTORE_HOOK_MIGRATE_M3
#      each a command line run with bash -c from the repository directory (RESTORE_REPO_DIR, default two levels above this file), with these variables set: RESTORE_PLATFORM_MIGRATIONS_DIR (a directory holding the
#      platform's migration files up to the dump's level and no further: point PLATFORM_MIGRATIONS_DIR at it), RESTORE_LEVEL_PLATFORM, RESTORE_LEVEL_M1, RESTORE_LEVEL_M2, RESTORE_LEVEL_M3. A hook left unset
#      means "already done": the level is then checked and a database that is not at the dump's level is refused with the step it lacks. Also RESTORE_HOOK_PREPROVISION and RESTORE_HOOK_POSTMODULE1 replace the built-ins.
#   7  the target is at the dump's migration level in every schema (a restore is made with the release that made the backup, then upgraded: the manifest names it)   (exit 7)
#   8  the monthly partitions the dump holds data for exist (module 1's own function creates the missing ones)   (exit 7)
#   9  every table of the dump exists in the target                                                  (exit 7)
#  10  ONE transaction: the foreign keys set aside, the user triggers off, the tables emptied, the data loaded, the foreign keys back and VALIDATED, the triggers on   (exit 8: discard the target)
#  11  the tables analysed
#  12  the checks, as a table: every comparable fact of the manifest, the ledger's row count and hash, the balances, balance_drift, reserve_overdrawn, job_settlement_drift, the foreign keys, the triggers, the jobs
#      in flight, the users without a login                                                           (exit 9: restored but wrong: do not use)
# Exit status 0 only when no check failed. A WARN (users without a login) does not fail it: it is the one thing a logical restore cannot bring back by itself (Docs/backup-restore.md, "Logins").
# The decrypted archive and the SQL made from it are written to a private temporary directory (RESTORE_TMPDIR, default the system's) and deleted when the script ends, whatever the outcome.
# Client tools: PSQL, PG_RESTORE, AGE, GPG as in lib.sh (a command that runs them elsewhere, for example in a container, is allowed: the paths this script hands them must then be visible there).
set -u -o pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh"
REPO="${RESTORE_REPO_DIR:-$(cd "$HERE/../.." && pwd)}"

usage() { sed -n '2,/^set -u/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//' >&2; exit 1; }
DIR=""; SET=""; WIPE=0; FACTS_OUT=""; VALIDATE=0
while [ $# -gt 0 ]; do
  case "$1" in
    --backup-dir)      [ $# -ge 2 ] || usage; DIR="$2"; shift 2;;
    --set)             [ $# -ge 2 ] || usage; SET="$2"; shift 2;;
    --identity)        [ $# -ge 2 ] || usage; export RESTORE_AGE_IDENTITY="$2"; shift 2;;
    --passphrase-file) [ $# -ge 2 ] || usage; export RESTORE_GPG_PASSPHRASE_FILE="$2"; shift 2;;
    --wipe)            WIPE=1; shift;;
    --facts-out)       [ $# -ge 2 ] || usage; FACTS_OUT="$2"; shift 2;;
    --validate-logins) VALIDATE=1; shift;;
    -h|--help)         usage;;
    *) echo "restore: unknown argument '$1'" >&2; usage;;
  esac
done

# ── the result table ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
R_N=0; R_FAIL=0; R_WARN=0; declare -a R_NAME=() R_EXP=() R_ACT=() R_RES=()
rec() { R_NAME[R_N]="$1"; R_EXP[R_N]="$2"; R_ACT[R_N]="$3"; R_RES[R_N]="$4"; R_N=$((R_N+1)); [ "$4" = FAIL ] && R_FAIL=$((R_FAIL+1)); [ "$4" = WARN ] && R_WARN=$((R_WARN+1)); return 0; }
print_table() {
  local i
  echo
  printf '%-52s %-26s %-26s %s\n' "CHECK" "EXPECTED (the backup)" "RESTORED" "RESULT"
  for ((i = 0; i < R_N; i++)); do printf '%-52s %-26s %-26s %s\n' "${R_NAME[i]}" "${R_EXP[i]}" "${R_ACT[i]}" "${R_RES[i]}"; done
  echo
}
TMPD=""; MIGSUB=""
finish() {
  local rc=$?
  [ -z "$TMPD" ] || rm -rf "$TMPD"
  [ -z "$MIGSUB" ] || rm -rf "$MIGSUB"
  [ "$R_N" -eq 0 ] || print_table
  if [ "$rc" -eq 0 ] && [ "$R_FAIL" -eq 0 ]; then
    echo "restore: PASSED — $R_N check(s), $R_WARN warning(s)"
  elif [ "$rc" -eq 0 ]; then
    echo "restore: FAILED — $R_FAIL check(s) failed (see the table)"; exit 9
  else
    echo "restore: STOPPED with exit status $rc (the step named above; nothing after it ran)"
  fi
}
failed_row() { rec "restore" "-" "${2:0:100}" FAIL; }       # called by bk_die with (code, reason)
BK_ON_DIE=failed_row
trap finish EXIT
step() { echo; echo "==== [$1/12] $2"; }

[ "$VALIDATE" = 1 ] || { [ -n "$DIR" ] && [ -n "$SET" ] || usage; }   # the arguments are judged before anything is looked for on the PATH
# ── tools ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
bk_tool PSQL_C PSQL psql; bk_tool PGR_C PG_RESTORE pg_restore
bk_need_cmd "${PSQL_C[0]}" sha256sum awk sort tr mktemp sed
psqlq() { "${PSQL_C[@]}" -X -q -A -t -v ON_ERROR_STOP=1 "$@" < /dev/null; }   # never reads standard input: a `docker exec -i` inside a `while read` loop would swallow the loop's input
psqli() { "${PSQL_C[@]}" -X -q -A -t -v ON_ERROR_STOP=1 "$@"; }                   # reads standard input (a script on `-f -`)

if [ "$VALIDATE" = 1 ]; then
  out="$(psqlq -c "SELECT format('ALTER TABLE %I.%I VALIDATE CONSTRAINT %I', n.nspname, c.relname, k.conname) FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE k.contype = 'f' AND NOT k.convalidated AND n.nspname IN ('platform','verify','send_managed','send_byo','public')" 2>&1)" || bk_die 2 "cannot read the foreign keys: $out"
  [ -n "$out" ] || { echo "restore: every foreign key is already validated"; exit 0; }
  printf '%s\n' "$out" | while IFS= read -r stmt; do echo "  $stmt"; done
  printf '%s\n' "$out" | psqli -1 -f - > /dev/null 2> "${TMPDIR:-/tmp}/restore-validate.err" || { cat "${TMPDIR:-/tmp}/restore-validate.err" >&2; rm -f "${TMPDIR:-/tmp}/restore-validate.err"; bk_die 7 "a foreign key could not be validated: users without a login remain (create their logins with the same ids first)"; }
  rm -f "${TMPDIR:-/tmp}/restore-validate.err"
  echo "restore: every foreign key is now validated"; exit 0
fi

[ -d "$DIR" ] || bk_die 1 "--backup-dir $DIR is not a directory"
PREFIX="${BACKUP_NAME_PREFIX:-coldmail}"; bk_valid_prefix "$PREFIX" || bk_die 1 "BACKUP_NAME_PREFIX is not a valid prefix"
if [ "$SET" = latest ]; then
  SET="$(ls -1 "$DIR" | grep -E "^${PREFIX}-${BK_STAMP_RE}\\.sha256\$" | sed 's/\.sha256$//' | LC_ALL=C sort | tail -1)"
  [ -n "$SET" ] || bk_die 1 "no complete set (a .sha256 file) in $DIR"
fi
[[ "$SET" =~ ^${PREFIX}-${BK_STAMP_RE}$ ]] || bk_die 1 "--set must be a name like ${PREFIX}-20261129T031700Z, or latest"
MAN="$DIR/$SET.manifest.json"; SUM="$DIR/$SET.sha256"
DUMP=""; ENC=""
for e in age gpg; do [ -f "$DIR/$SET.dump.$e" ] && { [ -z "$DUMP" ] || bk_die 1 "both an age and a gpg dump of $SET exist"; DUMP="$DIR/$SET.dump.$e"; ENC="$e"; }; done
[ -n "$DUMP" ] || bk_die 1 "$DIR holds no $SET.dump.age or $SET.dump.gpg"
[ -f "$MAN" ] && [ -f "$SUM" ] || bk_die 1 "the set $SET is not complete in $DIR: it needs $SET.manifest.json and $SET.sha256 beside the dump"
export BACKUP_ENCRYPTION="$ENC"
case "$ENC" in
  age) [ -n "${RESTORE_AGE_IDENTITY:-}" ] && [ -r "${RESTORE_AGE_IDENTITY}" ] || bk_die 1 "give the age private key with --identity (or RESTORE_AGE_IDENTITY)"; bk_tool AGE_C AGE age; bk_need_cmd "${AGE_C[0]}";;
  gpg) [ -n "${RESTORE_GPG_PASSPHRASE_FILE:-}" ] && [ -r "${RESTORE_GPG_PASSPHRASE_FILE}" ] || bk_die 1 "give the passphrase file with --passphrase-file (or RESTORE_GPG_PASSPHRASE_FILE)"; bk_tool GPG_C GPG gpg; bk_need_cmd "${GPG_C[0]}";;
esac
umask 077
TMPD="$(mktemp -d "${RESTORE_TMPDIR:-${TMPDIR:-/tmp}}/restore.XXXXXX")" || bk_die 2 "cannot create a temporary directory (RESTORE_TMPDIR)"
ARCH="$TMPD/archive.dump"
echo "restore: set $SET from $DIR"

# ── 1 the checksums ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 1 "the checksums of the dump and the manifest equal the sha256 file"
( cd "$DIR" && sha256sum -c "$SET.sha256" ) > "$TMPD/sum.out" 2>&1 || { sed 's/^/    | /' "$TMPD/sum.out" >&2; bk_die 3 "the checksum of a file of $SET does not match $SET.sha256: the copy is damaged or altered; fetch another copy. The database was not touched."; }
sed 's/^/    | /' "$TMPD/sum.out"
want="$(bk_manifest_field "$MAN" dump_sha256)"; got="$(bk_sha256 "$DUMP")"
[ -n "$want" ] && [ "$want" = "$got" ] || bk_die 3 "the manifest names a dump with sha256 ${want:-none} and the dump file has $got: the manifest and the dump are not a pair. The database was not touched."
rec "the dump's checksum (sha256)" "${want:0:16}..." "${got:0:16}..." PASS

# ── 2 decrypt ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 2 "the dump decrypts (the key is the right one and not one byte was changed)"
bk_decrypt "$DUMP" > "$ARCH" 2> "$TMPD/dec.err" || bk_die 4 "the dump did not decrypt: a wrong private key or passphrase, or a damaged file ($(head -c 160 "$TMPD/dec.err" | tr -c 'A-Za-z0-9 .,:;=_/()-' '?')). The database was not touched."
[ "$(head -c 5 "$ARCH")" = PGDMP ] || bk_die 5 "the decrypted file is not a pg_dump custom-format archive (no PGDMP header). The database was not touched."
rec "the dump decrypts ($ENC) and is a pg_dump archive" "-" "$(bk_file_size "$ARCH") bytes" PASS

# ── 3 the archive ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 3 "the archive is readable and holds table data"
bk_need_cmd "${PGR_C[0]}"
"${PGR_C[@]}" -l "$ARCH" > "$TMPD/toc.txt" 2> "$TMPD/toc.err" || bk_die 5 "pg_restore cannot read the archive: $(head -c 200 "$TMPD/toc.err")"
awk '$4 == "TABLE" && $5 == "DATA" { print $6 "." $7 }' "$TMPD/toc.txt" | LC_ALL=C sort -u > "$TMPD/archive-tables.txt"
NT="$(wc -l < "$TMPD/archive-tables.txt" | tr -d ' ')"
[ "$NT" -ge 10 ] || bk_die 5 "the archive holds $NT table data entries (at least 10 expected): the instrument matched nothing"
echo "    $NT tables with data in the archive"
rec "the archive lists its tables" "-" "$NT tables" PASS

# ── 4 the manifest ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 4 "the manifest names the migration level and the facts to prove"
bk_manifest_facts "$MAN" > "$TMPD/manifest.facts"
fact_of() { awk -F '\t' -v k="$2" '$1 == k { v = $0; sub(/^[^\t]*\t/, "", v); print v; exit }' "$1"; }
LV_PLATFORM="$(fact_of "$TMPD/manifest.facts" eq.migration.platform.max)"
[[ "$LV_PLATFORM" =~ ^[0-9]{4}$ ]] || bk_die 5 "the manifest names no platform migration level (eq.migration.platform.max)"
LV_M1="$(fact_of "$TMPD/manifest.facts" eq.migration.verify.max)"; LV_M2="$(fact_of "$TMPD/manifest.facts" eq.migration.send_managed.max)"; LV_M3="$(fact_of "$TMPD/manifest.facts" eq.migration.send_byo.max)"
NEQ="$(grep -c '^eq\.' "$TMPD/manifest.facts" || true)"; [ "$NEQ" -ge 20 ] || bk_die 5 "the manifest holds $NEQ comparable facts (at least 20 expected)"
echo "    release: $(bk_manifest_field "$MAN" release | sed 's/^$/(not recorded)/'); made $(bk_manifest_field "$MAN" created_at); levels: platform $LV_PLATFORM, module 1 ${LV_M1:-?}, module 2 ${LV_M2:-?}, module 3 ${LV_M3:-?}; $NEQ comparable facts"
rec "the manifest's migration level" "platform $LV_PLATFORM" "read" PASS

# ── 5 the target ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 5 "the target database answers and holds no data"
DBNAME="$(psqlq -c 'SELECT current_database()' 2>"$TMPD/conn.err")" || bk_die 2 "the target cannot be reached (PGHOST, PGUSER, PGPASSWORD, PGDATABASE; PGSSLMODE=require for Supabase): $(head -c 200 "$TMPD/conn.err" | tr -c 'A-Za-z0-9 .,:;=_/()-' '?')"
target_rows() { # rows in the tables that carry a tenant's data, summed; 0 when the platform is not installed at all
  local a b=0
  a="$(psqlq -c "SELECT coalesce(sum((xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %s', t), false, true, '')))[1]::text::bigint), 0)
                   FROM unnest(ARRAY['platform.ledger','platform.jobs','platform.admins','platform.suppressions','public.job_items','send_byo.accounts','send_managed.accounts','send_byo.jobs','send_managed.jobs']) AS t
                  WHERE to_regclass(t) IS NOT NULL" 2>/dev/null)" || return 1
  if [ "$(psqlq -c "SELECT to_regclass('public.users') IS NOT NULL" 2>/dev/null)" = t ]; then b="$(psqlq -c "SELECT count(*) FROM public.users WHERE id <> '00000000-0000-0000-0000-000000000000'" 2>/dev/null)" || return 1; fi
  echo $((a + b))
}
ROWS="$(target_rows)" || bk_die 2 "the target's tables cannot be counted (is the role allowed to read them?)"
[[ "$ROWS" =~ ^[0-9]+$ ]] || bk_die 2 "the target's tables cannot be counted (got '$ROWS')"
if [ "${ROWS:-0}" -gt 0 ]; then
  if [ "$WIPE" != 1 ]; then bk_die 6 "the target database '$DBNAME' already holds data ($ROWS rows in the ledger, jobs, users and accounts): a restore goes into an EMPTY database. If it is meant to be replaced, run again with --wipe and RESTORE_CONFIRM_WIPE=$DBNAME"; fi
  [ "${RESTORE_CONFIRM_WIPE:-}" = "$DBNAME" ] || bk_die 6 "--wipe needs RESTORE_CONFIRM_WIPE set to the database's name ($DBNAME): you named '${RESTORE_CONFIRM_WIPE:-nothing}'. Nothing was changed."
  bk_warn "the target '$DBNAME' holds data ($ROWS rows): it will be REPLACED, as --wipe and RESTORE_CONFIRM_WIPE say"
  rec "the target is empty" "empty" "$ROWS rows (wiped as told)" WARN
else
  rec "the target is empty" "empty" "empty" PASS
fi

# ── 6 the install steps ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 6 "the install steps of Docs/install.md, at the level of the dump"
# the subset of the platform migrations goes in a directory of its own, readable by anyone (SQL files hold no secret): a hook may run the migrator as another user or in a container, and the private directory of the archive must not be opened for it
MIGSUB="$(mktemp -d "${RESTORE_TMPDIR:-${TMPDIR:-/tmp}}/restore-migrations.XXXXXX")" || bk_die 2 "cannot create a temporary directory for the migrations"
chmod 755 "$MIGSUB"; nmig=0
for f in "$REPO"/db/migrations/platform_[0-9][0-9][0-9][0-9]_*.sql; do
  [ -e "$f" ] || break
  b="$(basename "$f")"; n="${b:9:4}"
  if [ $((10#$n)) -le $((10#$LV_PLATFORM)) ]; then cp "$f" "$MIGSUB/$b" && chmod 644 "$MIGSUB/$b"; nmig=$((nmig+1)); fi
done
[ "$nmig" -eq $(( 2 * (10#$LV_PLATFORM + 1) )) ] || bk_die 7 "the platform migrations in $REPO/db/migrations do not reach the dump's level $LV_PLATFORM ($nmig files up to it, $(( 2 * (10#$LV_PLATFORM + 1) )) expected): restore with the release that made the backup (the manifest's release: $(bk_manifest_field "$MAN" release))"
export RESTORE_PLATFORM_MIGRATIONS_DIR="$MIGSUB" RESTORE_LEVEL_PLATFORM="$LV_PLATFORM" RESTORE_LEVEL_M1="$LV_M1" RESTORE_LEVEL_M2="$LV_M2" RESTORE_LEVEL_M3="$LV_M3" RESTORE_REPO_DIR="$REPO"
run_hook() { # NAME DESCRIPTION [builtin-sql-file]
  local hv="RESTORE_HOOK_$1" cmd st
  cmd="${!hv:-}"
  if [ -n "$cmd" ]; then
    echo "  -- $1: $2 (your hook)"
    ( cd "$REPO" && bash -c "$cmd" ) 2>&1 | sed 's/^/     | /'; st="${PIPESTATUS[0]}"
    [ "$st" = 0 ] || bk_die 7 "the install step $1 ($2) failed with exit status $st: its output is above. The target may be half installed: discard it and start from a fresh database."
  elif [ -n "${3:-}" ]; then
    echo "  -- $1: $2 (built in: $3)"
    "${PSQL_C[@]}" -X -v ON_ERROR_STOP=1 < "$REPO/$3" 2>&1 | sed 's/^/     | /'; st="${PIPESTATUS[0]}"
    [ "$st" = 0 ] || bk_die 7 "the install step $1 ($2: $3) failed with exit status $st: its output is above"
  else
    echo "  -- $1: $2 (no hook set: the level is checked below)"
  fi
}
run_hook PREPROVISION "Docs/install.md step 2, the required role provisioning" db/install/preprovision.sql
run_hook MIGRATE_PLATFORM "step 3.1, the platform's migrations up to $LV_PLATFORM"
run_hook MIGRATE_M1 "step 3.2, module 1's migrations and verify_app's password"
if [ -n "$(psqlq -c "SELECT to_regnamespace('verify')" 2>/dev/null)" ]; then run_hook POSTMODULE1 "step 3b, platform.provision_m1_caller and platform.m1_nodes()" db/install/postmodule1.sql; fi
run_hook MIGRATE_M2 "step 3.3, module 2's migrations"
run_hook MIGRATE_M3 "step 3.3, module 3's migrations"

# ── 7 the levels ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 7 "the target is at the dump's migration level in every schema"
need=""; for sch in platform verify send_managed send_byo; do [ "$(psqlq -c "SELECT to_regclass('$sch.schema_migrations') IS NOT NULL" 2>/dev/null)" = t ] || need="$need $sch"; done
if [ -n "$need" ]; then
  bk_die 7 "the install steps are not done: no migration tracking table in schema(s)${need}. Run the steps of Docs/install.md step 3 (platform, module 1, module 2, module 3) up to the manifest's levels, or give the hooks RESTORE_HOOK_MIGRATE_PLATFORM, _M1, _M2 and _M3"
fi
psqli -1 -f - < "$HERE/manifest.sql" > "$TMPD/target0.facts" 2> "$TMPD/facts0.err" || bk_die 7 "the facts of the target could not be read: $(head -c 300 "$TMPD/facts0.err")"
bad=0
while IFS=$'\t' read -r k v; do
  case "$k" in eq.migration.*) ;; *) continue;; esac
  a="$(fact_of "$TMPD/target0.facts" "$k")"
  if [ "$a" = "$v" ]; then rec "migration level $k" "$v" "$a" PASS; else rec "migration level $k" "$v" "${a:-(absent)}" FAIL; bad=$((bad+1)); fi
done < "$TMPD/manifest.facts"
[ "$bad" = 0 ] || bk_die 7 "the target is not at the dump's migration level in $bad place(s) (the table lists them): install with the release that made the backup (manifest release: $(bk_manifest_field "$MAN" release)), then upgrade after the restore"

# ── 8 partitions ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 8 "the monthly partitions the dump holds data for exist"
made=0
while IFS=$'\t' read -r k v; do
  case "$k" in part.*) ;; *) continue;; esac
  name="${k#part.}"
  [ "$(psqlq -c "SELECT to_regclass('$name') IS NOT NULL" 2>/dev/null)" = t ] && continue
  parent="${v%% *}"
  re_from="FROM \\('([^']+)'\\)"
  if [ "$parent" = verify.verification_raw ] && [[ "$v" =~ $re_from ]]; then
    start="${BASH_REMATCH[1]}"
    printf 'SET ROLE verify_owner;\nSELECT verify.ensure_verification_raw_partitions_at(%s::timestamptz, 0);\n' "'$start'" | psqli -f - > /dev/null 2> "$TMPD/part.err" || bk_die 7 "partition $name could not be created through module 1's verify.ensure_verification_raw_partitions_at: $(head -c 200 "$TMPD/part.err")"
    [ "$(psqlq -c "SELECT to_regclass('$name') IS NOT NULL" 2>/dev/null)" = t ] || bk_die 7 "partition $name does not exist after module 1's function ran for $start"
    made=$((made+1))
  else
    bk_die 7 "partition $name of $parent is missing and this script has no rule to create it: create it by hand ($v) and run again"
  fi
done < "$TMPD/manifest.facts"
echo "    $made partition(s) created"
rec "the dump's partitions exist" "-" "$made created" PASS

# ── 9 every table is there ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 9 "every table of the dump exists in the target"
# the query goes in on STDIN: psql does not substitute :'tables' in the text of -c (the first runner run said so: a syntax error at the colon), it does on standard input
lack="$(echo "SELECT coalesce(string_agg(x, ', '), '') FROM unnest(string_to_array(:'tables', ',')) AS x WHERE to_regclass(x) IS NULL;" | psqli -v tables="$(paste -sd, "$TMPD/archive-tables.txt")" 2>"$TMPD/lack.err")" || bk_die 7 "cannot compare the tables: $(head -c 200 "$TMPD/lack.err")"
[ -z "$lack" ] || bk_die 7 "the target lacks tables the dump holds data for: $lack — the install steps are not at the dump's level"
rec "every table of the dump exists" "$NT tables" "$NT tables" PASS

# ── 10 the transaction ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 10 "ONE transaction: set the foreign keys and triggers aside, empty the tables, load the data, put them back"
"${PGR_C[@]}" --data-only --no-owner --no-privileges -f "$TMPD/data.sql" "$ARCH" 2> "$TMPD/prdata.err" || bk_die 8 "pg_restore could not turn the archive into SQL: $(head -c 300 "$TMPD/prdata.err"). The target was not touched."
[ -s "$TMPD/data.sql" ] || bk_die 8 "pg_restore wrote no data. The target was not touched."
grep -q '^COPY ' "$TMPD/data.sql" || bk_die 8 "the data SQL holds no COPY statement: nothing to load. The target was not touched."
cat "$HERE/restore-pre.sql" "$TMPD/data.sql" "$HERE/restore-post.sql" > "$TMPD/all.sql"
"${PSQL_C[@]}" -X -q -A -t -1 -v ON_ERROR_STOP=1 -f - < "$TMPD/all.sql" > "$TMPD/load.out" 2> "$TMPD/load.err" || {
  sed 's/^/    | /' "$TMPD/load.err" | tail -20 >&2
  bk_die 8 "the restore transaction failed and was rolled back: the target holds exactly what it held before (see the error above). If it names a missing table or column the install steps are not at the dump's level."
}
grep -q "^restore[.]sentinel[[:space:]]reached\$" "$TMPD/load.out" || bk_die 8 "the restore transaction ended without reaching its last statement: do not use this target, discard it"
MISSING_LOGINS="$(awk -F '\t' '$1 == "restore.missing_logins" {print $2}' "$TMPD/load.out")"
grep -v '^restore\.' "$TMPD/load.out" | head -5 | sed 's/^/    | /' || true
grep '^restore-pre' "$TMPD/load.out" | sed 's/^/    | /' || true
rec "the restore transaction" "committed" "committed" PASS

# ── 11 analyse ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 11 "the tables analysed (planner statistics)"
psqlq -c "SELECT format('ANALYZE %I.%I', n.nspname, c.relname) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','p') AND NOT c.relispartition AND (n.nspname IN ('platform','verify','send_managed','send_byo') OR (n.nspname = 'public' AND c.relname IN ('users','job_items')))" 2>/dev/null | psqli -f - > /dev/null 2>&1 || bk_warn "ANALYZE did not complete (the restore is not affected; run ANALYZE yourself)"

# ── 12 the checks ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
step 12 "the checks against the manifest and the invariants of the platform"
psqli -1 -f - < "$HERE/manifest.sql" > "$TMPD/restored.facts" 2> "$TMPD/facts1.err" || bk_die 9 "the facts of the restored database could not be read: $(head -c 300 "$TMPD/facts1.err")"
[ -z "$FACTS_OUT" ] || cp "$TMPD/restored.facts" "$FACTS_OUT"
# the named figures first (the ones a person looks for), then every comparable fact
show() { # label key
  local e a; e="$(fact_of "$TMPD/manifest.facts" "$2")"; a="$(fact_of "$TMPD/restored.facts" "$2")"
  if [ -n "$e" ] && [ "$e" = "$a" ]; then rec "$1" "${e:0:24}" "${a:0:24}" PASS; else rec "$1" "${e:-(absent)}" "${a:-(absent)}" FAIL; fi
}
show "ledger rows" eq.ledger.rows
show "ledger hash (sha256 of every row)" eq.hash.platform.ledger
show "balances hash (every user's balance)" eq.hash.platform.balances
show "reserves hash" eq.hash.platform.reserves
show "module 3 entitlements hash" eq.hash.platform.m3_entitlements
show "suppressions hash (consent)" eq.hash.platform.suppressions
show "users hash" eq.hash.public.users
while IFS=$'\t' read -r k v; do case "$k" in eq.sum.platform.balances.*) show "balance sum ${k#eq.sum.platform.balances.}" "$k";; esac; done < "$TMPD/manifest.facts"
bash "$HERE/verify-manifest.sh" --manifest "$MAN" --actual "$TMPD/restored.facts" --quiet > "$TMPD/vm.out" 2>&1; vmrc=$?
sed 's/^/    | /' "$TMPD/vm.out"
cmp_line="$(sed -n 's/^verify-manifest: [0-9]* fact(s) compared, \([0-9]*\) equal, \([0-9]*\) different.*/\1 equal, \2 different/p' "$TMPD/vm.out" | head -1)"
if [ "$vmrc" = 0 ]; then rec "every comparable fact of the manifest" "$NEQ equal" "${cmp_line:-all equal}" PASS; else rec "every comparable fact of the manifest" "$NEQ equal" "${cmp_line:-see above}" FAIL; fi
count_of() { psqlq -c "SELECT count(*) FROM $1" 2>/dev/null || echo "error"; }
for v in balance_drift reserve_overdrawn job_settlement_drift; do
  if [ "$(psqlq -c "SELECT to_regclass('platform.$v') IS NOT NULL" 2>/dev/null)" = t ]; then n="$(count_of "platform.$v")"; if [ "$n" = 0 ]; then rec "platform.$v" "0 rows" "0 rows" PASS; else rec "platform.$v" "0 rows" "$n rows" FAIL; fi; fi
done
nfk="$(psqlq -c "SELECT count(*) FROM pg_constraint k JOIN pg_namespace n ON n.oid = k.connamespace WHERE k.contype = 'f' AND NOT k.convalidated AND n.nspname IN ('platform','verify','send_managed','send_byo','public')" 2>/dev/null || echo error)"
if [ "$nfk" = 0 ]; then rec "foreign keys validated" "all" "all" PASS
elif [ "${MISSING_LOGINS:-0}" -gt 0 ] && [ "$nfk" = 1 ]; then rec "foreign keys validated" "all" "all but users -> auth.users" WARN
else rec "foreign keys validated" "all" "$nfk not valid" FAIL; fi
ntg="$(psqlq -c "SELECT count(*) FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE NOT t.tgisinternal AND t.tgenabled = 'D' AND n.nspname IN ('platform','verify','send_managed','send_byo','public')" 2>/dev/null || echo error)"
if [ "$ntg" = 0 ]; then rec "user triggers enabled" "all" "all" PASS; else rec "user triggers enabled" "all" "$ntg disabled" FAIL; fi
inflight="$(psqlq -c "SELECT count(*) FROM platform.jobs WHERE status IN ('confirmed','scheduled','running','paused','cancelling','completing')" 2>/dev/null || echo error)"
rec "jobs the engine will pick up when the platform starts" "(from the facts)" "$inflight" INFO
if [ "${MISSING_LOGINS:-0}" = 0 ]; then rec "users without a login (auth.users)" "0" "0" PASS
else rec "users without a login (auth.users)" "0" "${MISSING_LOGINS}" WARN; fi
echo "    users without a login: ${MISSING_LOGINS:-0} (the provider's logins are not in the dump: Docs/backup-restore.md, \"Logins\"; after they exist again, restore.sh --validate-logins)"
echo "restore: NOT checked here — that a stored module 3 credential decrypts (it needs module 3 running with the restored master key: Docs/backup-restore.md, step 8), that the engine resumes the jobs in flight, and that every row is right beyond the hashes of ten tables"
exit 0
