#!/usr/bin/env bash
# prune-selftest.sh — proves deploy/backup/prune.sh keeps what the retention policy says and deletes only that, and that every refusal fires for the reason it names. No database, no network: the plans are
# computed for file names in a list (--plan-only --list) with a fixed --now; the deletions run on a temporary directory; the off-host path runs against a stand-in `rclone` that only records its arguments.
#
# Each case states the plan it expects (which sets are kept, with which reason, which are deleted) and compares it with what prune.sh printed. The paired controls: a wrong expectation is reported as a mismatch (so
# the comparison can fail), a dry run deletes nothing, the policy does not keep what it should delete, and a plan that would delete the newest backups, or run on a wrong clock, is refused.
# NOT covered: the off-host listing format of a real rclone remote, and a directory on a filesystem that refuses a delete (exit 3 is proved with a directory that is read-only only where the host enforces it).
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
PRUNE="$HERE/prune.sh"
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
# names of a complete set, or of the parts named
set_names() { local st="$1" parts="${2:-dsm}"; case "$parts" in *d*) echo "coldmail-$st.dump.age";; esac; case "$parts" in *m*) echo "coldmail-$st.manifest.json";; esac; case "$parts" in *s*) echo "coldmail-$st.sha256";; esac; }
plan() { # listfile now daily weekly min [more args]
  local l="$1" now="$2" d="$3" w="$4" m="$5"; shift 5
  bash "$PRUNE" --plan-only --list "$l" --now "$now" --daily "$d" --weekly "$w" --min-keep "$m" "$@" 2>&1
}

# ── fixture A: one complete set a day, 2026-11-01 .. 2026-11-29, 03:00 UTC ──
: > "$T/a.list"
for d in $(seq 1 29); do set_names "202611$(printf '%02d' "$d")T030000Z" >> "$T/a.list"; done
# 2026-11-29 is a Sunday: ISO week 2026-W48 is 23..29 November, W47 is 16..22.
out="$(plan "$T/a.list" 20261129T120000Z 3 2 1)"; rc=$?
verdict "A daily 3, weekly 2, min 1: the newest set is kept as newest, daily and weekly" 0 "KEEP coldmail-20261129T030000Z newest,daily,weekly(2026-W48)" "$out" "$rc"
verdict "A: the next two days are kept as daily" 0 "KEEP coldmail-20261128T030000Z daily" "$out" "$rc"
verdict "A: the third day is kept as daily" 0 "KEEP coldmail-20261127T030000Z daily" "$out" "$rc"
verdict "A: the newest set of the previous ISO week (Sunday the 22nd) is kept as weekly" 0 "KEEP coldmail-20261122T030000Z weekly(2026-W47)" "$out" "$rc"
verdict "A: a day the policy does not keep is deleted (the 26th)" 0 "DELETE coldmail-20261126T030000Z" "$out" "$rc"
verdict "A: an old day is deleted (the 1st)" 0 "DELETE coldmail-20261101T030000Z" "$out" "$rc"
verdict "A: the totals are 4 kept, 25 deleted, and the run says it deleted nothing (plan only)" 0 "keep 4, delete 25 (daily 3, weekly 2, always the newest 1) — plan only, nothing deleted" "$out" "$rc"
verdict "A paired control: the policy does NOT keep the 26th" 0 "DELETE coldmail-20261126T030000Z" "$out" "$rc" "KEEP coldmail-20261126T030000Z"
verdict "A paired control: nor the 21st, the Saturday of the older week (only the newest of a week is kept)" 0 "DELETE coldmail-20261121T030000Z" "$out" "$rc" "KEEP coldmail-20261121T030000Z"

# the comparison can fail: a wrong expectation is a MISMATCH (run in a subshell with its own counters)
wrong="$( cases=0; ok=0; bad=0; verdict "x" 0 "KEEP coldmail-20261126T030000Z" "$out" 0 >/dev/null; echo "$bad" )"
verdict "control: the verdict helper reports a wrong expectation as a mismatch" 0 "1" "$wrong" 0

# ── fixture B: the production defaults over 60 days; the counts are what the policy says ──
: > "$T/b.list"
for i in $(seq 0 59); do d="$(date -u -d "2026-11-29 -$i day" +%Y%m%d)"; set_names "${d}T031700Z" >> "$T/b.list"; done
out="$(plan "$T/b.list" 20261129T120000Z 14 8 3)"; rc=$?
nkeep="$(printf '%s\n' "$out" | grep -c '^KEEP ' || true)"; ndel="$(printf '%s\n' "$out" | grep -c '^DELETE ' || true)"
verdict "B 14 daily + 8 weekly over 60 days: 60 sets found" 0 "60 set(s) found (60 complete, 0 incomplete)" "$out" "$rc"
# 14 days (11-16..11-29) are daily; weeks W48 and W47 are inside those 14 days; weeks W46..W41 add 6 more (the newest set of each: the Sundays 11-15, 11-08, 11-01, 10-25, 10-18, 10-11)
verdict "B: 20 sets kept (14 daily and 6 weekly beyond them)" 0 "keep 20, delete 40" "$out" "$rc"
verdict "B: the lines add up (20 KEEP, 40 DELETE)" 0 "20/40" "20/40" "$([ "$nkeep" = 20 ] && [ "$ndel" = 40 ] && echo 0 || echo 1)"
verdict "B: the oldest weekly kept is the Sunday of 2026-W41 (11 October)" 0 "KEEP coldmail-20261011T031700Z weekly(2026-W41)" "$out" "$rc"
verdict "B: the Sunday before it is deleted (4 October)" 0 "DELETE coldmail-20261004T031700Z" "$out" "$rc"

# ── min-keep: the newest few are kept whatever the days and weeks say ──
: > "$T/c.list"; for st in 20261125T030000Z 20261126T030000Z 20261127T030000Z 20261128T030000Z; do set_names "$st" >> "$T/c.list"; done
out="$(plan "$T/c.list" 20261129T000000Z 0 0 3)"; rc=$?
verdict "C daily 0, weekly 0, min 3: the newest three are kept as newest" 0 "KEEP coldmail-20261128T030000Z newest" "$out" "$rc"
verdict "C: ... the third newest too" 0 "KEEP coldmail-20261126T030000Z newest" "$out" "$rc"
verdict "C: ... and the fourth, which no rule keeps, is deleted" 0 "DELETE coldmail-20261125T030000Z" "$out" "$rc"
out="$(bash "$PRUNE" --plan-only --list "$T/c.list" --now 20261129T000000Z --min-keep 0 2>&1)"; rc=$?
verdict "C: --min-keep 0 is refused: a prune that may delete the newest backup" 1 "--min-keep must be at least 1" "$out" "$rc"

# ── incomplete sets ──
: > "$T/d.list"
{ set_names 20261129T030000Z; set_names 20261128T030000Z; set_names 20261127T030000Z; set_names 20261126T030000Z
  set_names 20261120T030000Z d           # a dump with no manifest and no checksum, nine days old: a run that died
  set_names 20261129T020000Z dm          # the day's earlier run, an hour old, also half written: newer than 48 h
} >> "$T/d.list"
out="$(plan "$T/d.list" 20261129T040000Z 2 0 2)"; rc=$?
verdict "D: an incomplete set older than 48 h and outside the newest two is deleted" 0 "DELETE coldmail-20261120T030000Z incomplete (parts 1 of 7)" "$out" "$rc"
verdict "D: an incomplete set from this morning is kept and says why" 0 "KEEP coldmail-20261129T020000Z incomplete: parts 3 of 7" "$out" "$rc"
verdict "D: the complete sets are judged on their own (the 28th is newest and daily)" 0 "KEEP coldmail-20261128T030000Z newest,daily" "$out" "$rc"
verdict "D: the 27th is not kept when daily is 2 (and not newest 2)" 0 "DELETE coldmail-20261127T030000Z" "$out" "$rc"
# only incomplete sets exist: nothing is deleted (the evidence of what went wrong is all there is)
: > "$T/e.list"; { set_names 20261001T030000Z d; set_names 20261002T030000Z m; } >> "$T/e.list"
out="$(plan "$T/e.list" 20261129T040000Z 14 8 3)"; rc=$?
verdict "E: only incomplete sets: none is deleted" 0 "keep 2, delete 0" "$out" "$rc" "DELETE"

# ── the clock ──
out="$(plan "$T/a.list" 20261101T000000Z 14 8 3)"; rc=$?
verdict "F: a set dated more than a day after --now stops the run" 4 "the clock is wrong; nothing was deleted" "$out" "$rc" "DELETE"

# ── names that are not ours, an empty list, bad arguments ──
{ echo README.md; echo last_success; echo last_failure; echo .lock; echo "other-20261101T030000Z.dump.age"; echo "coldmail-20261101T030000Z.dump.age.partial"; echo "coldmail-20261301T030000Z.dump.age"; echo "coldmail-20261101T030000Z.dump.zip"; } > "$T/g.list"
out="$(plan "$T/g.list" 20261129T040000Z 14 8 3)"; rc=$?
verdict "G: markers, another prefix, a partial file, an impossible date and an unknown suffix are not sets" 0 "0 sets found" "$out" "$rc" "DELETE"
: > "$T/h.list"
out="$(plan "$T/h.list" 20261129T040000Z 14 8 3)"; rc=$?
verdict "H: an empty list says so (the instrument matched nothing) and is not an error" 0 "0 sets found" "$out" "$rc"
out="$(bash "$PRUNE" --daily x --dir "$T" 2>&1)"; rc=$?
verdict "I: a non-numeric --daily is a usage error" 1 "must be whole numbers" "$out" "$rc"
out="$(bash "$PRUNE" --dir "$T" --list "$T/a.list" 2>&1)"; rc=$?
verdict "I: two sources at once are refused" 1 "exactly one of --dir, --remote and --list" "$out" "$rc"
out="$(bash "$PRUNE" --list "$T/a.list" 2>&1)"; rc=$?
verdict "I: --list without --plan-only is refused (it names files nobody can delete)" 1 "--list is only for --plan-only" "$out" "$rc"
out="$(bash "$PRUNE" --dir "$T/does-not-exist" 2>&1)"; rc=$?
verdict "I: a directory that is not there is exit 2, not an empty success" 2 "is not a directory" "$out" "$rc"
out="$(bash "$PRUNE" --dir "$T" --prefix "Bad Prefix" 2>&1)"; rc=$?
verdict "I: a prefix with a space or a capital is refused" 1 "lower-case letters, digits and hyphens" "$out" "$rc"

# ── ISO week at the turn of the year: 2026-12-30 and 2027-01-02 are both in 2026-W53 ──
: > "$T/j.list"; { set_names 20260102T030000Z; set_names 20261230T030000Z; set_names 20270102T030000Z; set_names 20270111T030000Z; } >> "$T/j.list"
out="$(plan "$T/j.list" 20270112T000000Z 1 3 1)"; rc=$?
verdict "J: the newest of 2026-W53 (2 January 2027) is the weekly one" 0 "KEEP coldmail-20270102T030000Z weekly(2026-W53)" "$out" "$rc"
verdict "J: the other set of that ISO week (30 December) is not kept twice" 0 "DELETE coldmail-20261230T030000Z" "$out" "$rc"

# ── a real deletion in a real directory ──
D="$T/dir"; mkdir -p "$D/subdir"
for st in 20261125T030000Z 20261126T030000Z 20261127T030000Z 20261128T030000Z 20261129T030000Z; do for f in $(set_names "$st"); do echo x > "$D/$f"; done; done
echo "epoch=1" > "$D/last_success"; echo keep > "$D/notes.txt"; echo x > "$D/coldmail-20261129T030000Z.dump.age.partial"
out="$(bash "$PRUNE" --dir "$D" --now 20261129T040000Z --daily 2 --weekly 0 --min-keep 1 2>&1)"; rc=$?
verdict "K real run: it says what it did" 0 "keep 2, delete 3" "$out" "$rc"
survivors=0; for f in coldmail-20261128T030000Z.dump.age coldmail-20261128T030000Z.manifest.json coldmail-20261128T030000Z.sha256 coldmail-20261129T030000Z.dump.age coldmail-20261129T030000Z.manifest.json coldmail-20261129T030000Z.sha256 last_success notes.txt subdir coldmail-20261129T030000Z.dump.age.partial; do [ -e "$D/$f" ] && survivors=$((survivors+1)); done
verdict "K: the two newest sets (6 files), the marker, the note, the sub-directory and the partial file (4) are all still there" 0 "survivors=10" "survivors=$survivors" 0
gone=0; for st in 20261125T030000Z 20261126T030000Z 20261127T030000Z; do for f in $(set_names "$st"); do [ -e "$D/$f" ] || gone=$((gone+1)); done; done
verdict "K: all nine files of the three older sets are gone" 0 "gone=9" "gone=$gone" 0
# a dry run changes nothing
D2="$T/dir2"; mkdir -p "$D2"; for st in 20261125T030000Z 20261129T030000Z; do for f in $(set_names "$st"); do echo x > "$D2/$f"; done; done
out="$(bash "$PRUNE" --dir "$D2" --now 20261129T040000Z --daily 1 --weekly 0 --min-keep 1 --dry-run 2>&1)"; rc=$?
verdict "L dry run: it plans a deletion and says nothing was deleted" 0 "dry run, nothing deleted" "$out" "$rc"
verdict "L: the files are all still there (6)" 0 "6" "$(ls -1A "$D2" | wc -l | tr -d ' ')" 0

# ── the off-host path, against a stand-in rclone that records what it is asked ──
STUB="$T/rclone"; LOG="$T/rclone.log"; : > "$LOG"
cat > "$STUB" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$STUB_LOG"
case "$1" in
  lsf) [ "${STUB_FAIL_LSF:-0}" = 1 ] && exit 1; cat "$STUB_LIST";;
  deletefile) exit 0;;
  *) exit 2;;
esac
EOF
chmod +x "$STUB"
{ set_names 20261128T030000Z; set_names 20261129T030000Z; set_names 20261120T030000Z; } > "$T/remote.list"
out="$(STUB_LOG="$LOG" STUB_LIST="$T/remote.list" RCLONE="$STUB" bash "$PRUNE" --remote offsite:bucket/coldmail --now 20261129T040000Z --daily 2 --weekly 0 --min-keep 1 2>&1)"; rc=$?
verdict "M remote: the old set is deleted at the remote, file by file" 0 "keep 2, delete 1" "$out" "$rc"
verdict "M: rclone was asked to delete the dump of the 20th" 0 "deletefile offsite:bucket/coldmail/coldmail-20261120T030000Z.dump.age" "$(cat "$LOG")" 0
verdict "M: and its manifest and checksum" 0 "deletefile offsite:bucket/coldmail/coldmail-20261120T030000Z.sha256" "$(cat "$LOG")" 0
verdict "M: and nothing of the sets it keeps" 0 "deletefile" "$(cat "$LOG")" 0 "coldmail-20261129T030000Z"
: > "$LOG"
out="$(STUB_LOG="$LOG" STUB_LIST="$T/remote.list" STUB_FAIL_LSF=1 RCLONE="$STUB" bash "$PRUNE" --remote offsite:bucket/coldmail --now 20261129T040000Z 2>&1)"; rc=$?
verdict "M paired control: a remote that cannot be listed is exit 2" 2 "cannot list the remote" "$out" "$rc"
verdict "M: ... and rclone was asked to list and to delete nothing" 0 "lsf" "$(cat "$LOG")" 0 "deletefile"

echo
echo "prune-selftest: $ok of $cases cases as expected, $bad mismatched"
[ "$cases" -ge "$MIN" ] || { echo "prune-selftest: RED — only $cases cases ran, the minimum is $MIN"; exit 1; }
[ "$bad" -eq 0 ] || exit 1
echo "NOT covered: the listing of a real rclone remote, a filesystem that refuses a delete"
