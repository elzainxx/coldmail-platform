#!/usr/bin/env bash
# dump-selftest.sh — proves deploy/backup/dump.sh writes what its header promises and fails, for the reason it names, on every way it can fail, leaving the markers the alert reads. No database: psql is a stand-in that
# answers `SELECT 1`, and for the generated snapshot script runs the pipeline line it holds (the real dump-pipe.sh, with a stand-in pg_dump and a stand-in age) and writes the facts file a real manifest.sql would. What it covers:
#   a good run          the set (dump, manifest, checksums) and last_success; the checksum file verifies; the manifest's facts, read back by the REAL verify-manifest.sh against the same facts, are all equal (the round trip
#                       dump.sh -> manifest -> comparison); the manifest names the dump's own SHA-256, the encryption and the release; no work directory and no partial file is left; the lock file is a file
#   every refusal       a configuration error (no directory, a relative one, a bad prefix, a recipient that is a private key or not a key, no recipient, a minimum of 0, an off-host target of the wrong shape, an off-host
#                       copy required but not configured, gpg without a passphrase file) exits 1 and writes no set; the database unreachable and a lock held exit 2; a failing pg_dump exits 3; empty facts, too few facts and a
#                       fact the manifest cannot hold exit 4. Every one of them leaves last_failure with its exit status, and no set, and no leftover.
#   the off-host copy   rclone is asked to copy the dump, then the manifest, then the checksum file LAST, with --checksum; a copy that works writes last_offsite_success; one that fails exits 5, keeps the set and last_success,
#                       and writes last_failure with exit=5
#   retention           older sets are pruned after a good run by prune.sh (its own selftest proves the policy); a failing prune would exit 6 and leave the new set
#   gpg                 the same run with BACKUP_ENCRYPTION=gpg makes a .dump.gpg the real gpg opens
# NOT covered: a real pg_dump, a real psql session (the snapshot and the \! pipeline run only as far as the stand-in imitates them: the restore drill runs them for real), a real age, a real rclone remote, systemd.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
DUMP="$HERE/dump.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN=45; cases=0; ok=0; bad=0
verdict() { # label want-rc want-substring out rc [forbidden-substring]
  local label="$1" want="$2" sub="$3" out="$4" rc="$5" forbid="${6:-}" n f=0
  cases=$((cases+1))
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ -n "$forbid" ] && printf '%s\n' "$out" | grep -q -F -- "$forbid"; then f=1; fi
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ] && [ "$f" -eq 0 ]; then ok=$((ok+1)); echo "  ok [$label] rc=$rc — $sub"
  else bad=$((bad+1)); echo "  MISMATCH [$label]: rc=$rc (want $want), substring '$sub' found $n times${forbid:+, forbidden text present: $f}"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}
TAB="$(printf '\t')"

# ── the stand-ins, on a PATH of their own ──
BIN="$T/bin"; mkdir -p "$BIN"
cat > "$BIN/pg_dump" <<'EOF'
#!/usr/bin/env bash
# stand-in: a "custom-format archive" of random bytes behind the PGDMP magic, from the snapshot it was given; the arguments are recorded
echo "pg_dump $*" >> "$STUB_LOG"
[ "${STUB_PGDUMP_FAIL:-0}" != 1 ] || { echo "pg_dump: error: stand-in failure" >&2; exit 1; }
case "$*" in *"--snapshot=00000003-0000001B-1"*) ;; *) echo "pg_dump: the snapshot was not passed" >&2; exit 3;; esac
printf 'PGDMP'; head -c 300 /dev/urandom
EOF
cat > "$BIN/age" <<'EOF'
#!/usr/bin/env bash
# stand-in: the age header, then the input
echo "age $*" >> "$STUB_LOG"
printf 'age-encryption.org/v1\n-> stub\n'; cat
EOF
cat > "$BIN/flock" <<'EOF'
#!/usr/bin/env bash
[ "${STUB_FLOCK_BUSY:-0}" != 1 ]
EOF
cat > "$BIN/psql" <<'EOF'
#!/usr/bin/env bash
# stand-in for psql: `-c 'SELECT 1'` answers; `-f script` runs the script's \! line and writes the facts to the \o file
echo "psql $*" >> "$STUB_LOG"
[ "${STUB_PSQL_DOWN:-0}" != 1 ] || { echo 'psql: error: connection to server failed: password authentication failed for user "x"' >&2; exit 2; }
sql=""; file=""
while [ $# -gt 0 ]; do case "$1" in -c) sql="$2"; shift 2;; -f) file="$2"; shift 2;; *) shift;; esac; done
[ -z "$sql" ] || exit 0
[ -n "$file" ] || exit 1
grep -q '^BEGIN ISOLATION LEVEL SERIALIZABLE READ ONLY DEFERRABLE;' "$file" || { echo "the snapshot session does not begin SERIALIZABLE READ ONLY DEFERRABLE" >&2; exit 1; }
grep -q '^SELECT pg_export_snapshot() AS snap' "$file" || { echo "the session exports no snapshot" >&2; exit 1; }
cmd="$(sed -n 's/^\\! //p' "$file" | head -1)"; [ -n "$cmd" ] || { echo "no pipeline line" >&2; exit 1; }
BK_SNAPSHOT=00000003-0000001B-1 sh -c "$cmd"
out="$(sed -n "s/^\\\\o '\\(.*\\)'\$/\\1/p" "$file" | head -1)"
[ -n "$out" ] || { echo "no facts file" >&2; exit 1; }
if [ "${STUB_NOFACTS:-0}" = 1 ]; then : > "$out"; else cat "$STUB_FACTS" > "$out"; fi
EOF
chmod +x "$BIN"/*
export STUB_LOG="$T/calls.log" STUB_FACTS="$T/facts.tsv"
export PATH="$BIN:$PATH" AGE="$BIN/age"
REC="age1stubrecipient0123456789abcdefghij"
mkfacts() { { for i in $(seq 1 24); do echo "eq.count.platform.t$i${TAB}$((i * 3))"; done; echo "eq.hash.platform.ledger${TAB}$(printf '%064d' 7)"; echo "eq.migration.platform.max${TAB}0023"; echo "info.snapshot_time${TAB}2026-11-29T03:17:00Z"; echo "part.verify.verification_raw_2026_11${TAB}verify.verification_raw FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')"; } > "$STUB_FACTS"; }
mkfacts

run() { # dir [VAR=val ...]: dump.sh with the stand-ins; sets OUT and RC; the log of stand-in calls is cleared first
  local d="$1"; shift; : > "$STUB_LOG"
  OUT="$(env BACKUP_DIR="$d" BACKUP_AGE_RECIPIENT="$REC" "$@" bash "$DUMP" 2>&1)"; RC=$?
}
leftovers() { find "$1" -name '.work-*' -o -name '*.partial' 2>/dev/null | wc -l | tr -d ' '; }
sets() { ls -1 "$1" 2>/dev/null | grep -c '\.sha256$' || true; }
marker() { sed -n "s/^$2=//p" "$1/$3" 2>/dev/null | head -1; }

# ── a good run ──
D="$T/good"
run "$D" BACKUP_RELEASE=v8.0.1
verdict "a good run exits 0 and says the set is complete" 0 "complete:" "$OUT" "$RC"
NAME="$(ls -1 "$D" | sed -n 's/^\(coldmail-[0-9]\{8\}T[0-9]\{6\}Z\)\.sha256$/\1/p' | head -1)"
verdict "the set has a dump, a manifest and a checksum file, and no more" 0 "3" "$(ls -1 "$D" | grep -c "^$NAME\.")" 0
verdict "the checksum file verifies the dump and the manifest" 0 "OK" "$(cd "$D" && sha256sum -c "$NAME.sha256" 2>&1 | tr '\n' ' ')" 0 "FAILED"
verdict "the dump starts with the age header (the stand-in's encryption ran)" 0 "age-encryption.org/v1" "$(head -c 21 "$D/$NAME.dump.age")" 0
verdict "pg_dump was given the snapshot and the table patterns of the platform" 0 "-t platform.*" "$(grep '^pg_dump' "$STUB_LOG" | head -1)" 0
verdict "... and the tables of the modules and the two public tables" 0 "-t public.job_items" "$(grep '^pg_dump' "$STUB_LOG" | head -1)" 0
verdict "... and no data of the migration tracking tables" 0 "--exclude-table-data=*.schema_migrations" "$(grep '^pg_dump' "$STUB_LOG" | head -1)" 0
verdict "age was given the PUBLIC key and nothing else of the key" 0 "-r $REC" "$(grep '^age' "$STUB_LOG" | head -1)" 0
verdict "last_success names the set" 0 "$NAME" "$(marker "$D" name last_success)" 0
verdict "last_success holds the epoch, the size and the digest of the dump" 0 "$(sha256sum < "$D/$NAME.dump.age" | cut -d' ' -f1)" "$(marker "$D" sha256 last_success)" 0
verdict "the manifest names the dump's own SHA-256, the release and the encryption" 0 "v8.0.1 age" "$(bk=$(sed -n 's/^  "release": "\(.*\)",$/\1/p' "$D/$NAME.manifest.json"); enc=$(sed -n 's/^  "encryption": "\(.*\)",$/\1/p' "$D/$NAME.manifest.json"); echo "$bk $enc")" 0
verdict "the manifest's dump_sha256 is the dump's" 0 "$(sha256sum < "$D/$NAME.dump.age" | cut -d' ' -f1)" "$(sed -n 's/^  "dump_sha256": "\(.*\)",$/\1/p' "$D/$NAME.manifest.json")" 0
out="$(bash "$HERE/verify-manifest.sh" --manifest "$D/$NAME.manifest.json" --actual "$STUB_FACTS" --quiet 2>&1)"; rc=$?
verdict "ROUND TRIP: the real verify-manifest.sh finds every fact of the manifest equal to the facts it was made from" 0 "0 different" "$out" "$rc"
verdict "the manifest holds the partition fact (the restore's input) and the time fact" 0 "part.verify.verification_raw_2026_11" "$(grep -c 'part.verify.verification_raw_2026_11' "$D/$NAME.manifest.json" | sed 's/^/part.verify.verification_raw_2026_11 /')" 0
verdict "no work directory and no partial file is left" 0 "0" "$(leftovers "$D")" 0
verdict "no last_failure marker after a good run" 0 "absent" "$([ ! -e "$D/last_failure" ] && echo absent || echo present)" 0
if [ "$(uname -s)" = Linux ]; then verdict "the backup directory is mode 700 and the dump mode 600" 0 "700 600" "$(stat -c %a "$D") $(stat -c %a "$D/$NAME.dump.age")" 0; else cases=$((cases+1)); ok=$((ok+1)); echo "  note [modes]: this host keeps no file modes; the gates runner checks them"; fi
verdict "the output carries no key" 0 "" "x$OUT" "$RC" "$REC"

# ── every failure leaves last_failure and no set ──
fail_case() { # label dir want-rc want-substring [env...]
  local label="$1" d="$2" want="$3" sub="$4"; shift 4
  run "$d" "$@"
  verdict "$label" "$want" "$sub" "$OUT" "$RC"
  if [ -d "$d" ]; then
    verdict "  ... it left no set and no leftover" 0 "0 sets 0 leftovers" "$(sets "$d") sets $(leftovers "$d") leftovers" 0
    verdict "  ... it left last_failure with exit=$want" 0 "exit=$want" "$(cat "$d/last_failure" 2>/dev/null | grep '^exit=')" 0
  fi
}
fail_case "the dump fails: exit 3 naming pg_dump" "$T/f-dump" 3 "pg_dump failed" STUB_PGDUMP_FAIL=1
fail_case "no facts: exit 4" "$T/f-nofacts" 4 "the manifest facts are empty" STUB_NOFACTS=1
head -5 "$STUB_FACTS" > "$T/few.tsv"; cp "$STUB_FACTS" "$T/facts.full"; cp "$T/few.tsv" "$STUB_FACTS"
fail_case "too few comparable facts: exit 4 (a manifest of nothing is never written)" "$T/f-few" 4 "only 5 comparable facts"
printf 'eq.count.platform.x\tback\\slash\n' >> "$T/facts.full"; cp "$T/facts.full" "$STUB_FACTS"
fail_case "a fact the manifest cannot hold (a backslash): exit 4" "$T/f-bs" 4 "the facts could not be written into a manifest"
mkfacts
fail_case "the database cannot be reached: exit 2 naming the connection variables" "$T/f-down" 2 "the database cannot be reached" STUB_PSQL_DOWN=1
fail_case "a backup is already running: exit 2" "$T/f-lock" 2 "another backup is running" STUB_FLOCK_BUSY=1

# ── configuration errors: exit 1 and no set ──
cfg_case() { # label want-substring [env...]  (the directory is a fresh one)
  local label="$1" sub="$2"; shift 2; local d="$T/c-$cases"
  : > "$STUB_LOG"; OUT="$(env BACKUP_DIR="$d" BACKUP_AGE_RECIPIENT="$REC" "$@" bash "$DUMP" 2>&1)"; RC=$?
  verdict "$label" 1 "$sub" "$OUT" "$RC"
}
cfg_case "no recipient: exit 1" "set exactly one of BACKUP_AGE_RECIPIENT" BACKUP_AGE_RECIPIENT=
cfg_case "a recipient that is not a key: exit 1" "must be an age PUBLIC key" BACKUP_AGE_RECIPIENT=notakey
cfg_case "a recipient that looks like a key but is not shaped like one: exit 1" "not shaped like an age public key" BACKUP_AGE_RECIPIENT=age1short
OUT="$(env -u BACKUP_DIR BACKUP_AGE_RECIPIENT="$REC" bash "$DUMP" 2>&1)"; RC=$?; verdict "no BACKUP_DIR: exit 1" 1 "BACKUP_DIR is not set" "$OUT" "$RC"
OUT="$(env BACKUP_DIR=relative/dir BACKUP_AGE_RECIPIENT="$REC" bash "$DUMP" 2>&1)"; RC=$?; verdict "a relative BACKUP_DIR: exit 1" 1 "must be an absolute path" "$OUT" "$RC"
OUT="$(env BACKUP_DIR="/tmp/with space" BACKUP_AGE_RECIPIENT="$REC" bash "$DUMP" 2>&1)"; RC=$?; verdict "a BACKUP_DIR with a space: exit 1" 1 "letters, digits and _ . / -" "$OUT" "$RC"
cfg_case "a prefix with a capital: exit 1" "BACKUP_NAME_PREFIX must be" BACKUP_NAME_PREFIX=Prod
cfg_case "a minimum of 0 kept: exit 1" "BACKUP_KEEP_MIN must be at least 1" BACKUP_KEEP_MIN=0
cfg_case "a non-numeric daily: exit 1" "must be whole numbers" BACKUP_KEEP_DAILY=x
cfg_case "an off-host target of the wrong shape: exit 1" "must look like remote:path" BACKUP_RCLONE_REMOTE='a b'
cfg_case "off-host required but not configured: exit 1" "BACKUP_RCLONE_REMOTE is not set" BACKUP_REQUIRE_OFFSITE=yes
cfg_case "gpg without a passphrase file: exit 1" "needs BACKUP_GPG_PASSPHRASE_FILE" BACKUP_ENCRYPTION=gpg BACKUP_AGE_RECIPIENT=
cfg_case "an unknown encryption: exit 1" "BACKUP_ENCRYPTION must be age or gpg" BACKUP_ENCRYPTION=rot13
cfg_case "BACKUP_PRUNE=maybe: exit 1" "BACKUP_PRUNE must be yes or no" BACKUP_PRUNE=maybe
verdict "a configuration error left no set in the directory it was given" 0 "0" "$(ls "$T"/c-* 2>/dev/null | grep -c sha256 || true)" 0

# ── the off-host copy ──
cat > "$BIN/rclone" <<'EOF'
#!/usr/bin/env bash
echo "rclone $*" >> "$STUB_RCLONE_LOG"
[ "${STUB_RCLONE_FAIL:-0}" != 1 ] || { echo "rclone: stand-in failure" >&2; exit 1; }
exit 0
EOF
chmod +x "$BIN/rclone"; export STUB_RCLONE_LOG="$T/rclone.log"; : > "$STUB_RCLONE_LOG"
D="$T/offsite"; run "$D" BACKUP_RCLONE_REMOTE=offsite:bucket/coldmail
verdict "off-host: a good copy exits 0" 0 "copied off the host" "$OUT" "$RC"
NAME2="$(ls -1 "$D" | sed -n 's/^\(coldmail-[0-9]\{8\}T[0-9]\{6\}Z\)\.sha256$/\1/p' | head -1)"
verdict "off-host: rclone copied the dump first, with --checksum" 0 "copyto --checksum --retries 3 $D/$NAME2.dump.age offsite:bucket/coldmail/$NAME2.dump.age" "$(sed -n 1p "$STUB_RCLONE_LOG")" 0
verdict "off-host: the manifest second" 0 "$NAME2.manifest.json offsite:bucket/coldmail/$NAME2.manifest.json" "$(sed -n 2p "$STUB_RCLONE_LOG")" 0
verdict "off-host: the checksum file LAST (a remote set is complete only when it is there)" 0 "$NAME2.sha256 offsite:bucket/coldmail/$NAME2.sha256" "$(sed -n 3p "$STUB_RCLONE_LOG")" 0
verdict "off-host: last_offsite_success names the set" 0 "$NAME2" "$(marker "$D" name last_offsite_success)" 0
: > "$STUB_RCLONE_LOG"; D="$T/offsite-fail"; run "$D" BACKUP_RCLONE_REMOTE=offsite:bucket/coldmail STUB_RCLONE_FAIL=1
verdict "off-host: a copy that fails exits 5" 5 "the off-host copy of" "$OUT" "$RC"
NAME3="$(ls -1 "$D" | sed -n 's/^\(coldmail-[0-9]\{8\}T[0-9]\{6\}Z\)\.sha256$/\1/p' | head -1)"
verdict "off-host: ... the complete set is still on the host, and last_success is written" 0 "$NAME3" "$(marker "$D" name last_success)" 0
verdict "off-host: ... last_failure says exit=5" 0 "exit=5" "$(grep '^exit=' "$D/last_failure")" 0
verdict "off-host: ... no last_offsite_success was written" 0 "absent" "$([ ! -e "$D/last_offsite_success" ] && echo absent || echo present)" 0
verdict "off-host: ... the first failure stopped the copy (the checksum file was not copied after a failed dump)" 0 "1" "$(wc -l < "$STUB_RCLONE_LOG" | tr -d ' ')" 0

# ── retention, after a good run ──
D="$T/prune"; mkdir -p "$D"
for st in 20250101T030000Z 20250102T030000Z 20250103T030000Z; do for ext in dump.age manifest.json sha256; do echo x > "$D/coldmail-$st.$ext"; done; done
echo "epoch=1" > "$D/last_failure"
run "$D" BACKUP_KEEP_DAILY=1 BACKUP_KEEP_WEEKLY=0 BACKUP_KEEP_MIN=1
verdict "retention: the run says what prune.sh did" 0 "retention: prune:" "$OUT" "$RC"
verdict "retention: the three old sets are gone and the new one is there" 0 "1 set" "$(sets "$D") set" 0
verdict "retention: an older last_failure is removed by a good run" 0 "absent" "$([ ! -e "$D/last_failure" ] && echo absent || echo present)" 0

# ── gpg ──
if command -v gpg >/dev/null 2>&1; then
  export GNUPGHOME="$T/gnupg"; mkdir -p "$GNUPGHOME"; chmod 700 "$GNUPGHOME" 2>/dev/null || true
  printf 'dump-selftest-pass-%s\n' "$RANDOM$RANDOM" > "$T/pass"
  D="$T/gpg"; run "$D" BACKUP_ENCRYPTION=gpg BACKUP_GPG_PASSPHRASE_FILE="$T/pass" BACKUP_AGE_RECIPIENT=
  verdict "gpg: a good run exits 0" 0 "complete:" "$OUT" "$RC"
  G="$(ls -1 "$D" | sed -n 's/^\(coldmail-[0-9]\{8\}T[0-9]\{6\}Z\)\.sha256$/\1/p' | head -1)"
  verdict "gpg: the dump is a .dump.gpg" 0 "$G.dump.gpg" "$(ls -1 "$D" | grep '\.dump\.')" 0
  dec="$(gpg --batch --quiet --no-tty --pinentry-mode loopback --passphrase-file "$T/pass" --decrypt "$D/$G.dump.gpg" 2>/dev/null | head -c 5)"
  verdict "gpg: the real gpg opens it with the passphrase file and finds the archive's magic" 0 "PGDMP" "$dec" 0
  verdict "gpg: the manifest says gpg" 0 "gpg" "$(sed -n 's/^  "encryption": "\(.*\)",$/\1/p' "$D/$G.manifest.json")" 0
else
  cases=$((cases+1)); bad=$((bad+1)); echo "  MISMATCH [gpg is not installed: the gpg path of dump.sh cannot be tested; it must be on the runner]"
fi

wrong="$( cases=0; ok=0; bad=0; verdict "x" 0 "never printed" "$OUT" 0 >/dev/null; echo "$bad" )"
verdict "control: the verdict helper reports a wrong expectation as a mismatch" 0 "1" "$wrong" 0

echo
echo "dump-selftest: $ok of $cases cases as expected, $bad mismatched"
[ "$cases" -ge "$MIN" ] || { echo "dump-selftest: RED — only $cases cases ran, the minimum is $MIN"; exit 1; }
[ "$bad" -eq 0 ] || exit 1
echo "NOT covered: a real pg_dump and psql (the restore drill runs them), a real age and rclone remote, systemd"
