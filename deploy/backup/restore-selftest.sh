#!/usr/bin/env bash
# restore-selftest.sh — proves deploy/backup/restore.sh REFUSES, in the order its header promises and for the reason it names, everything a restore must refuse BEFORE it changes the database: a damaged copy, a manifest that is
# not the dump's, a wrong private key, a file that is not a pg_dump archive, a target that holds data, a --wipe that was not confirmed, a database whose install steps are not done and one whose migration level is not the
# dump's. Each refusal case reads back what the script did to the database: the client tools are stand-ins that RECORD every call, and the cases assert that no statement of the restore transaction was ever sent.
# The stand-ins: psql (answers the script's own questions from a table and logs every call and every script it was given), pg_restore (a table of contents of twelve tables) and age (a command line like age's, an
# authentication that fails for a wrong identity or a changed byte). The real age and the real database run in the harness scope restore.
# Also covered: the usage errors, the hooks of the install steps (their environment, a failing hook, the subset of the platform's migrations at the dump's level), `--validate-logins`, and that every refusal prints the result table
# with the rows of the checks that did pass before it. NOT covered: the restore transaction itself (restore-pre.sql, the data, restore-post.sql) and the checks after it: they need a database.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
RESTORE="$HERE/restore.sh"
. "$HERE/lib.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN=28; cases=0; ok=0; bad=0
verdict() { # label want-rc want-substring out rc [forbidden-substring]
  local label="$1" want="$2" sub="$3" out="$4" rc="$5" forbid="${6:-}" n f=0
  cases=$((cases+1))
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ -n "$forbid" ] && printf '%s\n' "$out" | grep -q -F -- "$forbid"; then f=1; fi
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ] && [ "$f" -eq 0 ]; then ok=$((ok+1)); echo "  ok [$label] rc=$rc — $sub"
  else bad=$((bad+1)); echo "  MISMATCH [$label]: rc=$rc (want $want), substring '$sub' found $n times${forbid:+, forbidden text present: $f}"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}

# ── the stand-ins ──
cat > "$T/age" <<'EOF'
#!/usr/bin/env bash
mode=enc; rec=""; ident=""; infile=""
while [ $# -gt 0 ]; do
  case "$1" in -r) rec="$2"; shift 2;; -R) rec="$(head -1 "$2")"; shift 2;; -d) mode=dec; shift;; -i) ident="$2"; shift 2;; --) shift;; *) infile="$1"; shift;; esac
done
if [ "$mode" = enc ]; then
  p="$(mktemp)"; cat > "$p"
  printf 'STUBAGE1 %s\n' "$rec"; base64 < "$p"; printf 'SUM %s\n' "$(sha256sum < "$p" | cut -d' ' -f1)"; rm -f "$p"
else
  head -1 "$infile" | grep -q '^STUBAGE1 ' || { echo "stubage: not an age file" >&2; exit 1; }
  rec="$(head -1 "$infile" | sed 's/^STUBAGE1 //')"
  [ "$rec" = "$(head -1 "$ident")" ] || { echo "stubage: no identity matched any of the file's recipients" >&2; exit 1; }
  sed '1d;$d' "$infile" | base64 -d > "${infile}.stubdec" 2>/dev/null || { rm -f "${infile}.stubdec"; echo "stubage: damaged" >&2; exit 1; }
  [ "$(sha256sum < "${infile}.stubdec" | cut -d' ' -f1)" = "$(tail -1 "$infile" | sed 's/^SUM //')" ] || { rm -f "${infile}.stubdec"; echo "stubage: authentication failed" >&2; exit 1; }
  cat "${infile}.stubdec"; rm -f "${infile}.stubdec"
fi
EOF
cat > "$T/psql" <<'EOF'
#!/usr/bin/env bash
# a stand-in for psql: answers what restore.sh asks before the restore transaction, logs every call, and logs (never runs) every script it is given on standard input
args="$*"; sql=""
while [ $# -gt 0 ]; do case "$1" in -c) sql="$2"; shift 2;; *) shift;; esac; done
if [ -z "$sql" ]; then
  body="$(cat)"
  printf 'SCRIPT %s | first line: %s\n' "$(printf '%s' "$body" | wc -l | tr -d ' ') lines" "$(printf '%s' "$body" | head -1 | cut -c1-80)" >> "$STUB_LOG"
  case "$args" in *" -1 "*|*"--single-transaction"*) printf 'TRANSACTION\n' >> "$STUB_LOG";; esac
  exit 0
fi
printf 'QUERY %s\n' "$(printf '%s' "$sql" | tr '\n' ' ' | cut -c1-110)" >> "$STUB_LOG"
case "$sql" in
  *"SELECT current_database()"*) echo postgres;;
  *"unnest(ARRAY['platform.ledger'"*) echo "${STUB_ROWS:-0}";;
  *"to_regclass('public.users') IS NOT NULL"*) echo t;;
  *"FROM public.users WHERE id <>"*) echo "${STUB_USERS:-0}";;
  *"to_regnamespace('verify')"*) [ "${STUB_VERIFY:-0}" = 1 ] && echo verify;;
  *"schema_migrations') IS NOT NULL"*) echo "${STUB_TRACK:-f}";;
  *"VALIDATE CONSTRAINT"*) printf '%s' "${STUB_UNVALID:-}";;
  *"provision_m1_caller"*) echo t;;
  *) printf 'UNEXPECTED\n' >> "$STUB_LOG";;
esac
exit 0
EOF
cat > "$T/pg_restore" <<'EOF'
#!/usr/bin/env bash
case "$*" in
  *" -l "*|-l*) i=1; for t in platform.ledger platform.balances platform.reserves platform.jobs platform.job_rows platform.job_results platform.suppressions platform.admins public.users public.job_items verify.verifications send_byo.accounts; do s="${t%%.*}"; n="${t#*.}"; echo "$((4000+i)); 0 $((16000+i)) TABLE DATA $s $n postgres"; i=$((i+1)); done;;
  *) echo "pg_restore stub: called to restore, which these cases must never reach" >> "$STUB_LOG"; exit 1;;
esac
EOF
chmod +x "$T/age" "$T/psql" "$T/pg_restore"
export STUB_LOG="$T/calls.log"
REC="age1stubrecipient0123456789abcdefghij"; WRONG="age1wrongrecipient0123456789abcdefgh"
printf '%s\n' "$REC" > "$T/id.txt"; printf '%s\n' "$WRONG" > "$T/id-wrong.txt"

# ── a backup set, made the way dump.sh makes one (the real facts writer and manifest layout) ──
TAB="$(printf '\t')"
mkfacts() { # level
  { for i in $(seq 1 24); do echo "eq.count.platform.t$i${TAB}$((i * 3))"; done
    echo "eq.migration.platform.max${TAB}$1"; echo "eq.migration.platform.count${TAB}$((10#$1 + 1))"
    echo "eq.migration.verify.max${TAB}0020"; echo "eq.migration.send_managed.max${TAB}0030"; echo "eq.migration.send_byo.max${TAB}0040"
    echo "info.snapshot_time${TAB}2026-11-29T03:17:00Z"; }
}
mkset() { # dir name level [archive-first-bytes]
  local d="$1" name="$2" level="$3" head="${4:-PGDMP}"
  mkdir -p "$d"
  { printf '%s' "$head"; head -c 600 /dev/urandom; } | "$T/age" -r "$REC" > "$d/$name.dump.age"
  mkfacts "$level" > "$T/facts.tsv"
  { echo '{'; echo '  "format": 1,'; echo "  \"name\": \"$name\","; echo '  "release": "selftest-1",'; echo '  "created_at": "2026-11-29T03:17:00Z",'
    echo "  \"dump_sha256\": \"$(sha256sum < "$d/$name.dump.age" | cut -d' ' -f1)\","; echo '  "facts": {'; bk_facts_json < "$T/facts.tsv"; echo '  }'; echo '}'; } > "$d/$name.manifest.json"
  ( cd "$d" && sha256sum "$name.dump.age" "$name.manifest.json" > "$name.sha256" )
}
NAME="coldmail-20261129T031700Z"
run() { # dir [more args...]: runs restore.sh with the stand-ins; sets OUT and RC; clears the call log first
  local d="$1"; shift; : > "$STUB_LOG"
  OUT="$(RESTORE_TMPDIR="$T" PSQL="$T/psql" PG_RESTORE="$T/pg_restore" AGE="$T/age" RESTORE_REPO_DIR="$HERE/../.." bash "$RESTORE" --backup-dir "$d" --set "$NAME" --identity "$T/id.txt" "$@" 2>&1)"; RC=$?
}
touched() { grep -c 'TRANSACTION\|TRUNCATE\|restore-pre\|pg_restore stub' "$STUB_LOG" 2>/dev/null || true; }
calls() { grep -c . "$STUB_LOG" 2>/dev/null || true; }

mkset "$T/good" "$NAME" 0023

# 1. usage
OUT="$(bash "$RESTORE" 2>&1)"; RC=$?
verdict "no arguments is a usage error" 1 "restore.sh --backup-dir DIR --set" "$OUT" "$RC"
run "$T/good" --set; verdict "a flag without its value is a usage error" 1 "restore.sh --backup-dir DIR --set" "$OUT" "$RC"
OUT="$(PSQL="$T/psql" PG_RESTORE="$T/pg_restore" AGE="$T/age" bash "$RESTORE" --backup-dir "$T/good" --set "not-a-set" --identity "$T/id.txt" 2>&1)"; RC=$?
verdict "a set name that is not <prefix>-<stamp> is refused" 1 "--set must be a name like" "$OUT" "$RC"
OUT="$(PSQL="$T/psql" PG_RESTORE="$T/pg_restore" AGE="$T/age" bash "$RESTORE" --backup-dir "$T/good" --set "$NAME" 2>&1)"; RC=$?
verdict "no private key given is a usage error" 1 "give the age private key" "$OUT" "$RC"
mkdir -p "$T/incomplete"; cp "$T/good/$NAME.dump.age" "$T/good/$NAME.sha256" "$T/incomplete/"
run "$T/incomplete"; verdict "a set without its manifest is refused as incomplete" 1 "is not complete" "$OUT" "$RC"

# 2. the copy is damaged: refused before ANY database call
cp -r "$T/good" "$T/flip"; size="$(wc -c < "$T/flip/$NAME.dump.age")"; mid=$((size / 2))
byte="$(dd if="$T/flip/$NAME.dump.age" bs=1 skip="$mid" count=1 2>/dev/null | od -An -tx1 | tr -d ' ')"; new="$([ "$byte" = 41 ] && echo 42 || echo 41)"
printf "\\x$new" | dd of="$T/flip/$NAME.dump.age" bs=1 seek="$mid" conv=notrunc 2>/dev/null
run "$T/flip"
verdict "a dump with one changed byte is refused by its checksum (exit 3)" 3 "does not match" "$OUT" "$RC"
verdict "... and the database was never called" 0 "0 calls" "$(calls) calls" 0
verdict "... and the table says which check failed" 3 "CHECK" "$OUT" "$RC" "PASSED"
# the manifest of another dump: both checksums are right, the pair is not
cp -r "$T/good" "$T/pair"; { printf 'PGDMP'; head -c 500 /dev/urandom; } | "$T/age" -r "$REC" > "$T/pair/$NAME.dump.age"; ( cd "$T/pair" && sha256sum "$NAME.dump.age" "$NAME.manifest.json" > "$NAME.sha256" )
run "$T/pair"
verdict "a dump that is not the one the manifest names is refused although the checksum file is true (exit 3)" 3 "are not a pair" "$OUT" "$RC"
verdict "... and the database was never called" 0 "0 calls" "$(calls) calls" 0

# 3. decryption: a wrong private key stops before the database; so does a changed byte under a true checksum
run "$T/good" --identity "$T/id-wrong.txt"
verdict "the wrong private key is refused (exit 4)" 4 "did not decrypt" "$OUT" "$RC"
verdict "... and the database was never called" 0 "0 calls" "$(calls) calls" 0
cp -r "$T/good" "$T/forged"; printf "\\x$new" | dd of="$T/forged/$NAME.dump.age" bs=1 seek="$mid" conv=notrunc 2>/dev/null
nsum="$(sha256sum < "$T/forged/$NAME.dump.age" | cut -d' ' -f1)"; sed -i "s/\"dump_sha256\": \"[0-9a-f]*\"/\"dump_sha256\": \"$nsum\"/" "$T/forged/$NAME.manifest.json"
( cd "$T/forged" && sha256sum "$NAME.dump.age" "$NAME.manifest.json" > "$NAME.sha256" )
run "$T/forged"
verdict "a changed byte whose checksum and manifest were made good again is refused by the authentication (exit 4)" 4 "did not decrypt" "$OUT" "$RC"
verdict "... and the database was never called" 0 "0 calls" "$(calls) calls" 0
mkset "$T/junk" "$NAME" 0023 "NOTADUMP"
run "$T/junk"
verdict "a decrypted file that is not a pg_dump archive is refused (exit 5)" 5 "no PGDMP header" "$OUT" "$RC"
verdict "... and the database was never called" 0 "0 calls" "$(calls) calls" 0

# 4. the manifest
mkdir -p "$T/thin"; cp "$T/good/$NAME.dump.age" "$T/thin/"; { echo '{'; echo "  \"dump_sha256\": \"$(sha256sum < "$T/thin/$NAME.dump.age" | cut -d' ' -f1)\","; echo '  "facts": {'; printf '    "eq.count.platform.a": "1",\n    "eq.migration.platform.max": "0023"\n'; echo '  }'; echo '}'; } > "$T/thin/$NAME.manifest.json"
( cd "$T/thin" && sha256sum "$NAME.dump.age" "$NAME.manifest.json" > "$NAME.sha256" )
run "$T/thin"
verdict "a manifest with two facts is refused (exit 5): it was not written by dump.sh" 5 "comparable facts (at least 20 expected)" "$OUT" "$RC"
verdict "... and the database was never called" 0 "0 calls" "$(calls) calls" 0

# 5. the target holds data: the first four checks have PASSED and the refusal is before any write
export STUB_ROWS=7
run "$T/good"
verdict "a target that holds data is refused (exit 6) and says how to replace it on purpose" 6 "run again with --wipe and RESTORE_CONFIRM_WIPE=postgres" "$OUT" "$RC"
verdict "... the checksum, the decryption, the archive and the manifest passed before it (their rows are in the table)" 6 "the archive lists its tables" "$OUT" "$RC"
verdict "... and no statement of the restore was sent" 0 "0 writes" "$(touched) writes" 0
run "$T/good" --wipe
verdict "--wipe without RESTORE_CONFIRM_WIPE is refused (exit 6)" 6 "--wipe needs RESTORE_CONFIRM_WIPE" "$OUT" "$RC"
OUT="$(RESTORE_CONFIRM_WIPE=other RESTORE_TMPDIR="$T" PSQL="$T/psql" PG_RESTORE="$T/pg_restore" AGE="$T/age" RESTORE_REPO_DIR="$HERE/../.." bash "$RESTORE" --backup-dir "$T/good" --set "$NAME" --identity "$T/id.txt" --wipe 2>&1)"; RC=$?
verdict "--wipe with the wrong database name is refused (exit 6), naming both" 6 "you named 'other'" "$OUT" "$RC"
verdict "... and no statement of the restore was sent" 0 "0 writes" "$(touched) writes" 0
export STUB_ROWS=0

# 6. the install steps
run "$T/good"
verdict "an empty database whose install steps are not done is refused (exit 7), naming the steps" 7 "the install steps are not done" "$OUT" "$RC"
verdict "... the built-in step 2 (preprovision) did run, as a script on standard input" 0 "SCRIPT" "$(cat "$STUB_LOG")" 0
verdict "... and nothing of the restore transaction was sent" 0 "0 writes" "$(touched) writes" 0
verdict "... the table names the failed step" 7 "restore" "$OUT" "$RC" "PASSED"
OUT="$(RESTORE_HOOK_MIGRATE_PLATFORM='echo HOOK-LEVEL=$RESTORE_LEVEL_PLATFORM HOOK-FILES=$(ls "$RESTORE_PLATFORM_MIGRATIONS_DIR" | wc -l | tr -d " ") HOOK-LAST=$(ls "$RESTORE_PLATFORM_MIGRATIONS_DIR" | tail -1)' RESTORE_TMPDIR="$T" PSQL="$T/psql" PG_RESTORE="$T/pg_restore" AGE="$T/age" RESTORE_REPO_DIR="$HERE/../.." bash "$RESTORE" --backup-dir "$T/good" --set "$NAME" --identity "$T/id.txt" 2>&1)"; RC=$?
verdict "a hook gets the dump's level and a directory of the platform's migrations up to it only (24 versions, 48 files)" 7 "HOOK-LEVEL=0023 HOOK-FILES=48" "$OUT" "$RC"
verdict "... whose last file is the one of the dump's level" 7 "HOOK-LAST=platform_0023_" "$OUT" "$RC"
mkset "$T/old" "$NAME" 0010
OUT="$(RESTORE_HOOK_MIGRATE_PLATFORM='echo HOOK-FILES=$(ls "$RESTORE_PLATFORM_MIGRATIONS_DIR" | wc -l | tr -d " ")' RESTORE_TMPDIR="$T" PSQL="$T/psql" PG_RESTORE="$T/pg_restore" AGE="$T/age" RESTORE_REPO_DIR="$HERE/../.." bash "$RESTORE" --backup-dir "$T/old" --set "$NAME" --identity "$T/id.txt" 2>&1)"; RC=$?
verdict "paired control: a dump of level 0010 gets 22 files (11 versions), not 48" 7 "HOOK-FILES=22" "$OUT" "$RC" "HOOK-FILES=48"
mkset "$T/future" "$NAME" 9999
run "$T/future"
verdict "a dump of a level this release has no migrations for is refused (exit 7) and names the release to use" 7 "do not reach the dump's level 9999" "$OUT" "$RC"
verdict "... the manifest's release is named" 7 "selftest-1" "$OUT" "$RC"
OUT="$(RESTORE_HOOK_MIGRATE_PLATFORM='echo the hook says no >&2; exit 3' RESTORE_TMPDIR="$T" PSQL="$T/psql" PG_RESTORE="$T/pg_restore" AGE="$T/age" RESTORE_REPO_DIR="$HERE/../.." bash "$RESTORE" --backup-dir "$T/good" --set "$NAME" --identity "$T/id.txt" 2>&1)"; RC=$?
verdict "a failing install hook stops the restore (exit 7), names the step and says to discard the target" 7 "MIGRATE_PLATFORM" "$OUT" "$RC" "PASSED"
verdict "... and the output of the hook is shown" 7 "the hook says no" "$OUT" "$RC"
export STUB_TRACK=t
run "$T/good"
verdict "paired control: with every tracking table present the script gets past the install check (the stand-in answers no facts, so it is refused at the LEVEL read, which is the next check)" 7 "is not at the dump's migration level in 5 place(s)" "$OUT" "$RC" "the install steps are not done"
export STUB_TRACK=f

# 7. --validate-logins
OUT="$(PSQL="$T/psql" bash "$RESTORE" --validate-logins 2>&1)"; RC=$?
verdict "--validate-logins with nothing to validate says so (exit 0)" 0 "every foreign key is already validated" "$OUT" "$RC"
OUT="$(STUB_UNVALID="ALTER TABLE public.users VALIDATE CONSTRAINT users_auth_user_id_fkey" PSQL="$T/psql" bash "$RESTORE" --validate-logins 2>&1)"; RC=$?
verdict "--validate-logins with one unvalidated key runs the statement (exit 0)" 0 "every foreign key is now validated" "$OUT" "$RC"

# 8. the control: the verdict helper can fail
wrong="$( cases=0; ok=0; bad=0; verdict "x" 0 "never printed" "$OUT" 0 >/dev/null; echo "$bad" )"
verdict "control: the verdict helper reports a wrong expectation as a mismatch" 0 "1" "$wrong" 0

echo
echo "restore-selftest: $ok of $cases cases as expected, $bad mismatched"
[ "$cases" -ge "$MIN" ] || { echo "restore-selftest: RED — only $cases cases ran, the minimum is $MIN"; exit 1; }
[ "$bad" -eq 0 ] || exit 1
echo "NOT covered: the restore transaction (restore-pre.sql, the data, restore-post.sql) and the checks after it (they need a database: the harness scope restore), the real age and gpg, a pg_restore of a real archive"
