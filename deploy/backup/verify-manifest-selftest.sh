#!/usr/bin/env bash
# verify-manifest-selftest.sh — proves deploy/backup/verify-manifest.sh (and the manifest writer it reads, bk_facts_json in lib.sh) go RED, for the reason they name, on each way a restored database can differ from
# its backup, and stay green on an identical one. No database: the facts are files. The manifests are made by the REAL writer from a facts list the way dump.sh makes them, so the writer and the reader are
# tested together (a round trip), not each against a hand-written file.
# Paired controls: the green case; every difference is a RED case that names its key; the verdict helper reports a wrong expectation as a mismatch; a manifest or a facts file that holds nothing is RED, never green.
# NOT covered: manifest.sql itself (it needs a database: the restore drill of the harness runs it on a real one), and the assembly of the whole manifest.json by dump.sh (only the facts object).
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
VM="$HERE/verify-manifest.sh"
. "$HERE/lib.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN=24; cases=0; ok=0; bad=0
verdict() { # label want-rc want-substring out rc [forbidden-substring]
  local label="$1" want="$2" sub="$3" out="$4" rc="$5" forbid="${6:-}" n f=0
  cases=$((cases+1))
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ -n "$forbid" ] && printf '%s\n' "$out" | grep -q -F -- "$forbid"; then f=1; fi
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ] && [ "$f" -eq 0 ]; then ok=$((ok+1)); echo "  ok [$label] rc=$rc — $sub"
  else bad=$((bad+1)); echo "  MISMATCH [$label]: rc=$rc (want $want), substring '$sub' found $n times${forbid:+, forbidden text present: $f}"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}
TAB="$(printf '\t')"

# the facts of a database: 24 comparable ones, an info fact and a partition
mkfacts() { # file
  {
    for t in platform.ledger platform.balances platform.reserves platform.suppressions platform.jobs public.users public.job_items verify.cache send_byo.accounts send_managed.accounts; do
      echo "eq.count.$t${TAB}$(( ${#t} * 7 ))"
    done
    for t in platform.ledger platform.balances platform.reserves platform.m3_entitlements platform.suppressions platform.admins platform.unit_costs platform.jobs platform.job_results public.users; do
      echo "eq.hash.$t${TAB}$(printf '%s' "$t" | sha256sum | cut -d' ' -f1)"
    done
    echo "eq.sum.platform.balances.m1.available${TAB}1200"; echo "eq.sum.platform.balances.m1.reserved${TAB}35"
    echo "eq.sum.platform.balances.m2.available${TAB}90"; echo "eq.ledger.max_id${TAB}41"
    echo "eq.jobs.running${TAB}1"; echo "eq.jobs.succeeded${TAB}3"
    echo "eq.migration.platform.max${TAB}0023"; echo "eq.migration.platform.count${TAB}24"
    echo "info.snapshot_time${TAB}2026-11-29T03:17:00Z"; echo "info.server_version${TAB}17.4"
    echo "part.verify.verification_raw_2026_11${TAB}verify.verification_raw FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')"
  } > "$1"
}
mkmanifest() { # facts-file manifest-file
  { echo '{'; echo '  "format": 1,'; echo '  "name": "coldmail-20261129T031700Z",'; echo '  "facts": {'; bk_facts_json < "$1"; echo '  }'; echo '}'; } > "$2"
}
mkfacts "$T/db.tsv"; mkmanifest "$T/db.tsv" "$T/m.json"
nfacts="$(grep -c "^eq\." "$T/db.tsv")"

# 1. identical: green, and every fact is printed
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/db.tsv" 2>&1)"; rc=$?
verdict "identical facts: green" 0 "$nfacts fact(s) compared, $nfacts equal, 0 different" "$out" "$rc"
verdict "identical: every fact is listed (the ledger's hash)" 0 "ok    eq.hash.platform.ledger" "$out" "$rc"
verdict "identical: it says what it did not check" 0 "NOT checked" "$out" "$rc"
# the round trip of the writer: the manifest holds the facts one per line, the comma on all but the last
verdict "the writer: one fact per line, a comma after all but the last" 0 "$((nfacts + 3))" "$(grep -c '^    "' "$T/m.json")" 0
verdict "the writer: the last fact has no comma" 0 "no comma" "$(grep '^    "' "$T/m.json" | tail -1 | grep -q ',$' && echo "a comma" || echo "no comma")" 0

# 2. each difference is red and names its key
sed "s/^\(eq.hash.platform.ledger$TAB\).*/\1$(printf '%064d' 0)/" "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "the ledger hash differs" 1 "DIFF  eq.hash.platform.ledger" "$out" "$rc"
verdict "... and only that one" 1 "1 different" "$out" "$rc"
sed "s/^\(eq.count.platform.ledger$TAB\).*/\199999/" "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "a row count differs" 1 "DIFF  eq.count.platform.ledger" "$out" "$rc"
sed "s/^\(eq.sum.platform.balances.m1.available$TAB\).*/\11201/" "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "a balance sum is one credit off" 1 "DIFF  eq.sum.platform.balances.m1.available" "$out" "$rc" "ok    eq.sum.platform.balances.m1.available"
grep -v "^eq.hash.platform.balances$TAB" "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "a fact missing from the restored database" 1 "missing from the restored database" "$out" "$rc"
{ cat "$T/db.tsv"; echo "eq.count.send_byo.a_new_table${TAB}0"; } > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "a table that appeared since the backup is a difference, not a skip" 1 "not in the manifest" "$out" "$rc"
sed "s/^\(eq.migration.platform.max$TAB\).*/\10022/" "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "a migration level that is one behind" 1 "DIFF  eq.migration.platform.max" "$out" "$rc"
sed "s/^\(eq.jobs.running$TAB\).*/\10/" "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "the job in flight is gone" 1 "DIFF  eq.jobs.running" "$out" "$rc"
sed "s/^\(eq.count.public.users$TAB\).*/&  /" "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "a trailing space in a value is a difference (the comparison is exact)" 1 "DIFF  eq.count.public.users" "$out" "$rc"

# 3. what is NOT compared: info and part facts
sed -e "s/^\(info.snapshot_time$TAB\).*/\12027-01-01T00:00:00Z/" -e "s/^\(info.server_version$TAB\).*/\118.0/" -e "/^part\./d" "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "info and partition facts may differ and are never compared" 0 "0 different" "$out" "$rc"
# a Windows line ending in the facts file does not make a difference
sed 's/$/\r/' "$T/db.tsv" > "$T/x.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/x.tsv" 2>&1)"; rc=$?
verdict "CRLF line endings in the facts file are not a difference" 0 "0 different" "$out" "$rc"

# 4. a value with a quote survives the manifest (the one escape)
{ cat "$T/db.tsv"; echo "eq.note.quote${TAB}a\"b"; } > "$T/q.tsv"; mkmanifest "$T/q.tsv" "$T/qm.json"
out="$(bash "$VM" --manifest "$T/qm.json" --actual "$T/q.tsv" 2>&1)"; rc=$?
verdict "a value that holds a double quote round-trips through the manifest" 0 "0 different" "$out" "$rc"
verdict "... and is written escaped" 0 '"eq.note.quote": "a\"b"' "$(cat "$T/qm.json")" 0

# 5. the writer refuses what the reader cannot read back
out="$( { cat "$T/db.tsv"; printf 'eq.note.bs\ta\\b\n'; } | bk_facts_json 2>&1 >/dev/null )"; rc=$?
verdict "the writer refuses a value with a backslash" 1 "backslash" "$out" "$rc"
out="$( { cat "$T/db.tsv"; printf 'eq.note.nl\tcaf\xc3\xa9\n'; } | bk_facts_json 2>&1 >/dev/null )"; rc=$?
verdict "the writer refuses a value that is not printable ASCII" 1 "not printable ASCII" "$out" "$rc"
out="$( { cat "$T/db.tsv"; printf 'bad key\tv\n'; } | bk_facts_json 2>&1 >/dev/null )"; rc=$?
verdict "the writer refuses a key with a space" 1 "bad fact key" "$out" "$rc"
out="$( printf '' | bk_facts_json 2>&1 )"; rc=$?
verdict "the writer refuses an empty list (a manifest of nothing)" 1 "" "x$out" "$rc"
out="$( { echo "SET"; cat "$T/db.tsv"; } | bk_facts_json 2>&1 | wc -l | tr -d ' ' )"
verdict "a status line psql printed (no tab) is skipped, not written" 0 "$((nfacts + 3))" "$out" 0

# 6. nothing to compare is RED, never green
printf '{\n  "facts": {\n  }\n}\n' > "$T/empty.json"
out="$(bash "$VM" --manifest "$T/empty.json" --actual "$T/db.tsv" 2>&1)"; rc=$?
verdict "a manifest with no facts is exit 2 and says the minimum" 2 "fewer than the minimum" "$out" "$rc" "0 equal"
head -n 8 "$T/db.tsv" > "$T/few.tsv"; mkmanifest "$T/few.tsv" "$T/few.json"
out="$(bash "$VM" --manifest "$T/few.json" --actual "$T/few.tsv" 2>&1)"; rc=$?
verdict "a manifest of eight facts is below the default minimum of 20" 2 "holds 8 comparable" "$out" "$rc"
out="$(bash "$VM" --manifest "$T/few.json" --actual "$T/few.tsv" --min-facts 5 2>&1)"; rc=$?
verdict "paired control: the same eight facts pass when the minimum is lowered to 5" 0 "8 equal" "$out" "$rc"
: > "$T/none.tsv"
out="$(bash "$VM" --manifest "$T/m.json" --actual "$T/none.tsv" 2>&1)"; rc=$?
verdict "a facts file with nothing in it is exit 2 (the instrument matched nothing)" 2 "matched nothing" "$out" "$rc"
out="$(bash "$VM" --manifest "$T/absent.json" --actual "$T/db.tsv" 2>&1)"; rc=$?
verdict "a manifest that is not there is exit 2" 2 "cannot read the manifest" "$out" "$rc"
out="$(bash "$VM" --manifest "$T/m.json" 2>&1)"; rc=$?
verdict "a missing --actual is a usage error" 2 "usage:" "$out" "$rc"

# 7. the helper can fail
wrong="$( cases=0; ok=0; bad=0; verdict "x" 0 "99 equal" "$out" 0 >/dev/null; echo "$bad" )"
verdict "control: the verdict helper reports a wrong expectation as a mismatch" 0 "1" "$wrong" 0

echo
echo "verify-manifest-selftest: $ok of $cases cases as expected, $bad mismatched"
[ "$cases" -ge "$MIN" ] || { echo "verify-manifest-selftest: RED — only $cases cases ran, the minimum is $MIN"; exit 1; }
[ "$bad" -eq 0 ] || exit 1
echo "NOT covered: manifest.sql (needs a database; the restore drill runs it), the assembly of the whole manifest.json by dump.sh"
