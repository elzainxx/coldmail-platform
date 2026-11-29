#!/usr/bin/env bash
# check-switch-writers.sh [--root DIR] — the panic switch's tables, platform.switches and platform.switch_events, are written by exactly two database functions, each called from exactly one place in this repository.
#
# WHY IT EXISTS (Phase 8, chunk B1; db/migrations/platform_0025_switches.up.sql). The panic switch and the three kill switches are rows. A switch that can be turned off by a statement no administrator issued, with no
# audit row, is a switch that fails silently on the day it is needed. So: platform_app holds SELECT on both tables and nothing else; the rows are written by platform.switch_set (an ACTIVE administrator engages or releases
# one: the function refuses anyone else, an unknown switch and a repeat) and platform.switch_prior_set (the platform remembers what a module held before it was halted: only the prior column of a kill row); the history
# is written by a trigger. This gate keeps the Go side to the same shape:
#   1. NO write statement names either table anywhere in the application or in the install SQL: INSERT INTO, UPDATE [ONLY], DELETE FROM [ONLY], TRUNCATE [TABLE] (also in a list), COPY <table> [(columns)] FROM, MERGE INTO,
#      a pgx.Identifier{"platform", "switches"} (what CopyFrom writes through). The schema must be named (platform): CLAUDE.md rule 12 makes every statement name its schema. Case-insensitive, every identifier optionally quoted
#      (or quoted and escaped inside a Go string), whole words only: platform.switches_archive, platform.switch_events2, another schema's switches, COPY ... TO, SELECT, FOR UPDATE, GRANT, ALTER and COMMENT are not writes.
#   2. platform.switch_set( is called from internal/admin/switches.go ONLY, and platform.switch_prior_set( from internal/switches/store.go ONLY. A third caller is a way to change a switch that does not pass the
#      administrator's transaction, or to rewrite what a module will be restored to.
#   3. Each sanctioned file must exist and hold its call ("the instrument matched nothing" is red), and SetSwitch must do the four things that make an administrator's change safe, in this order, inside its one function:
#      begin with actor.RequireWritable(, go through s.Tx( (the active administrator with a live session), call platform.switch_set( and then WriteAuditIn( (the audit row, in the same transaction: a change with no
#      record cannot be made, and a record of a change that was not made cannot be written).
# WHAT IT SCANS (printed on every run): every non-test *.go under <root>/internal and <root>/cmd, every *.sql under <root>/db EXCEPT <root>/db/migrations/, and, on a separate count, every migration EXCEPT
# platform_0025_switches.up.sql and .down.sql (the migration that creates the tables and the functions): a later migration that writes a switch is as much a second writer as Go that does. Each file is normalised to one
# line first (CR, tab and newline become spaces, byte for byte), so a Go raw string that splits its SQL across lines is read as one statement and the line of the FIRST keyword is recovered from the byte offset.
# FLOOR (a gate whose subject is empty is red, classes 8 and 18): at least one Go file and one migration must have been scanned, both sanctioned files must exist and hold their call, and the matcher must pass its
# own canary (known positives and negatives, including two matches in a row) before it is trusted on the real tree.
#
# Output: `check-switch-writers: scanned ...` lines, one line per finding `path:line: reason`, a `NOT CHECKED:` line, and `check-switch-writers: OK` or `RED`. Exit status: 0 clean, 1 red, 2 usage error.
# Paired control: scripts/check-switch-writers-selftest.sh. Fault proof: ci/faults/p8b/switch-writer (the lead generates it from the committed files: see the report of chunk B1).
#
# NOT CHECKED (also printed on every run): test files (*_test.go) and everything under tests/ (the harness plants rows on purpose); shell scripts, the parent repository and Docs; SQL built by string concatenation,
# fmt.Sprintf or a variable around the table or function name; a write through a view, another function or a rule; GRANTs (the harness's grants test reads the catalogue); what the functions and the trigger do (the
# harness proves it against a real database); that SetSwitch's order is the right one in every branch (the four things are checked by position in the function's text, and the harness proves the behaviour); a SQL
# comment between the keywords. COMMENTS ARE NOT STRIPPED for the write forms: a comment that contains a write statement IS flagged (the gate fails closed; reword the comment).
set -u
export LC_ALL=C

usage() { echo "usage: check-switch-writers.sh [--root DIR]" >&2; exit 2; }
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_IN=""
while [ $# -gt 0 ]; do
  case "$1" in
    --root)   [ $# -ge 2 ] || usage; ROOT_IN="$2"; shift 2;;
    --root=*) ROOT_IN="${1#*=}"; shift;;
    -h|--help) usage;;
    *)        echo "check-switch-writers: unknown argument '$1'" >&2; usage;;
  esac
done
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT

SET_FN='platform.switch_set('; PRIOR_FN='platform.switch_prior_set('
SET_FILE=internal/admin/switches.go; PRIOR_FILE=internal/switches/store.go
SELF_UP=platform_0025_switches.up.sql; SELF_DOWN=platform_0025_switches.down.sql
SCOPE="non-test *.go under internal/ and cmd/, *.sql under db/ except db/migrations/, and (counted apart) db/migrations/*.sql except $SELF_UP and $SELF_DOWN"
NOT_CHECKED="NOT CHECKED: test files (*_test.go) and everything under tests/; shell scripts, the parent repository and Docs; SQL built by string concatenation, fmt.Sprintf or a variable around a table or function name; a write through a view, another function or a rule; GRANTs; what the functions and the trigger do (the harness proves that); that SetSwitch's order holds in every branch (its four steps are checked by position in the function's text); a SQL comment between the keywords. Comments are NOT stripped: a comment containing a write statement IS flagged"

# ---- the matcher (see check-m1-callers-writer.sh for the reasoning: no word boundaries in ERE, so they are checked on the normalised text) ----------------------------------------------------------
Q='(\\?")?'
S='[[:space:]]+'
OPT_ONLY='(only[[:space:]]+)?'
TBL="${Q}platform${Q}[[:space:]]*\.[[:space:]]*${Q}(switches|switch_events)${Q}"
LIST_ITEM='[A-Za-z0-9_."\]+'
F_INSERT="insert${S}into${S}${OPT_ONLY}${TBL}"
F_UPDATE="update${S}${OPT_ONLY}${TBL}"
F_DELETE="delete${S}from${S}${OPT_ONLY}${TBL}"
F_TRUNCATE="truncate${S}(table${S})?(${LIST_ITEM}[[:space:]]*,[[:space:]]*)*${OPT_ONLY}${TBL}"
F_COPY="copy${S}${TBL}[[:space:]]*(\([^)]*\))?[[:space:]]*from"
F_MERGE="merge${S}into${S}${OPT_ONLY}${TBL}"
F_IDENT='identifier[[:space:]]*\{[[:space:]]*"platform"[[:space:]]*,[[:space:]]*"(switches|switch_events)"[[:space:]]*\}'
ERE="${F_INSERT}|${F_UPDATE}|${F_DELETE}|${F_TRUNCATE}|${F_COPY}|${F_MERGE}|${F_IDENT}"
CALL_ERE='platform[[:space:]]*\.[[:space:]]*(switch_prior_set|switch_set)[[:space:]]*\('

normalise() { tr '\r\t\n' '   ' < "$1" > "$2"; }
kind_of() {
  local w="${1%%[^A-Za-z]*}"
  case "${w,,}" in
    insert) echo "INSERT INTO";; update) echo "UPDATE";; delete) echo "DELETE FROM";; truncate) echo "TRUNCATE";;
    copy) echo "COPY ... FROM";; merge) echo "MERGE INTO";; identifier) echo "pgx.Identifier, as CopyFrom writes through it";; *) echo "write";;
  esac
}
# offsets <ere> <normalised file> <out>: one `offset|text` line per match whose edges are word boundaries; non-zero when grep ITSELF failed (a crashed grep prints no match, which would read as a clean file)
offsets() {
  local ere="$1" nf="$2" out="$3" S_ rec off text prev next rc
  : > "$out"
  grep -a -o -b -i -E "$ere" "$nf" > "$T/g.out"; rc=$?
  [ "$rc" -le 1 ] || return "$rc"
  S_="$(<"$nf")"
  while IFS= read -r rec; do
    off="${rec%%:*}"; text="${rec#*:}"
    if [ "$off" -gt 0 ]; then prev="${S_:$((off-1)):1}"; case "$prev" in [A-Za-z0-9_]) continue;; esac; fi
    next="${S_:$((off+${#text})):1}"; case "$next" in [A-Za-z0-9_]) continue;; esac
    printf '%s|%s\n' "$off" "$text" >> "$out"
  done < "$T/g.out"
  return 0
}
# canary <ere> <want> <text>: the matcher must find exactly <want> matches in <text>
canary_fail=0
canary() {
  local ere="$1" want="$2" text="$3" got
  printf '%s\n' "$text" | tr '\r\t\n' '   ' > "$T/c.n"
  offsets "$ere" "$T/c.n" "$T/c.off" || { echo "  canary: grep itself failed"; canary_fail=$((canary_fail+1)); return; }
  got=$(wc -l < "$T/c.off" | tr -d ' ')
  if [ "$got" != "$want" ]; then echo "  canary: wanted $want match(es), found $got, in: $text"; canary_fail=$((canary_fail+1)); fi
}
for t in 'switches' 'switch_events'; do
  canary "$ERE" 1 "INSERT INTO platform.$t (name, engaged) VALUES (\$1, true)"
  canary "$ERE" 1 "insert into platform.$t"
  canary "$ERE" 1 "$(printf 'INSERT\n\tINTO\n\t\tplatform.%s (name)' "$t")"
  canary "$ERE" 1 "INSERT INTO \"platform\".\"$t\" (name)"
  canary "$ERE" 1 "q := \"INSERT INTO \\\"platform\\\".\\\"$t\\\" (name)\""
  canary "$ERE" 1 "UPDATE platform.$t SET engaged = false"
  canary "$ERE" 1 "UPDATE ONLY platform.$t SET engaged = false"
  canary "$ERE" 1 "DELETE FROM platform.$t WHERE name = \$1"
  canary "$ERE" 1 "TRUNCATE platform.$t"
  canary "$ERE" 1 "TRUNCATE TABLE platform.$t CASCADE"
  canary "$ERE" 1 "TRUNCATE platform.jobs, platform.$t"
  canary "$ERE" 1 "COPY platform.$t (name) FROM STDIN"
  canary "$ERE" 1 "MERGE INTO platform.$t s USING x ON true WHEN MATCHED THEN UPDATE SET engaged = false"
  canary "$ERE" 1 "tx.CopyFrom(ctx, pgx.Identifier{\"platform\", \"$t\"}, cols, src)"
  canary "$ERE" 2 "UPDATE platform.$t SET engaged = false; DELETE FROM platform.$t"
  canary "$ERE" 0 "SELECT name, engaged FROM platform.$t ORDER BY name"
  canary "$ERE" 0 "SELECT 1 FROM platform.$t FOR UPDATE"
  canary "$ERE" 0 "INSERT INTO platform.${t}_archive (name)"
  canary "$ERE" 0 "UPDATE platform.${t}2 SET x = 1"
  canary "$ERE" 0 "UPDATE other.$t SET x = 1"
  canary "$ERE" 0 "UPDATE myplatform.$t SET x = 1"
  canary "$ERE" 0 "xupdate platform.$t set x = 1"
  canary "$ERE" 0 "COPY platform.$t TO STDOUT"
  canary "$ERE" 0 "GRANT SELECT ON platform.$t TO platform_app"
  canary "$ERE" 0 "ALTER TABLE platform.$t ADD COLUMN x int"
  canary "$ERE" 0 "pgx.Identifier{\"platform\", \"${t}_archive\"}"
done
canary "$ERE" 0 'INSERT INTO platform.balances (user_id) VALUES ($1)'
canary "$ERE" 0 'SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)'
canary "$CALL_ERE" 1 'SELECT platform.switch_set($1::uuid, $2::text, $3::boolean, $4::text)'
canary "$CALL_ERE" 1 'SELECT platform . switch_prior_set ($1::text, $2::jsonb)'
canary "$CALL_ERE" 2 'SELECT platform.switch_set($1, $2, $3, $4); SELECT platform.switch_prior_set($1, $2)'
canary "$CALL_ERE" 0 'SELECT platform.switch_set_all($1)'
canary "$CALL_ERE" 0 'xplatform.switch_set($1)'
canary "$CALL_ERE" 0 'CREATE FUNCTION platform.switches_guard_update() RETURNS trigger'
canary "$CALL_ERE" 0 'switch_set('
if [ "$canary_fail" -gt 0 ]; then
  echo "check-switch-writers: RED — the matcher failed its own canary ($canary_fail case(s) above): the instrument cannot be trusted (is grep -o -b -E available?)"
  exit 1
fi

# ---- the subject ------------------------------------------------------------------------------------------------------------------------------------------------------------------------
ROOT="$(cd "${ROOT_IN:-$HERE/..}" 2>/dev/null && pwd)" || { echo "check-switch-writers: RED — the root '$ROOT_IN' is not a directory: the instrument matched nothing"; exit 1; }
: > "$T/go.abs"; : > "$T/sql.abs"; : > "$T/mig.abs"
for d in internal cmd; do [ -d "$ROOT/$d" ] && find "$ROOT/$d" -type f -name '*.go' ! -name '*_test.go' >> "$T/go.abs"; done
if [ -d "$ROOT/db" ]; then find "$ROOT/db" -path "$ROOT/db/migrations" -prune -o -type f -name '*.sql' -print >> "$T/sql.abs"; fi
if [ -d "$ROOT/db/migrations" ]; then find "$ROOT/db/migrations" -type f -name '*.sql' ! -name "$SELF_UP" ! -name "$SELF_DOWN" >> "$T/mig.abs"; fi
: > "$T/files"
for kind in go sql mig; do
  sort "$T/$kind.abs" | while IFS= read -r f; do printf '%s\n' "${f#"$ROOT"/}"; done > "$T/$kind.rel"
  cat "$T/$kind.rel" >> "$T/files"
done
ngo=$(wc -l < "$T/go.rel" | tr -d ' '); nsql=$(wc -l < "$T/sql.rel" | tr -d ' '); nmig=$(wc -l < "$T/mig.rel" | tr -d ' ')
nself=0; [ -f "$ROOT/db/migrations/$SELF_UP" ] && nself=1
echo "check-switch-writers: scope: $SCOPE (root: $ROOT)"
echo "check-switch-writers: scanned $ngo Go file(s) and $nsql SQL file(s) outside db/migrations/, and $nmig migration file(s) other than the switches' own ($nself found)"
if [ "$ngo" -lt 1 ]; then echo "check-switch-writers: RED — found 0 Go files under internal/ and cmd/ in $ROOT: the instrument matched nothing (a wrong --root, or an empty checkout)"; exit 1; fi
if [ "$nself" -lt 1 ]; then echo "check-switch-writers: RED — $SELF_UP is not in $ROOT/db/migrations: the migration that creates the switches (and the two functions) is the subject of this gate"; exit 1; fi

fail=0; nwrite=0; ncall=0
problem() { echo "$1"; fail=$((fail+1)); }
declare -A HAS_SET HAS_PRIOR
while IFS= read -r rel; do
  f="$ROOT/$rel"
  content="$(<"$f")"; lc="${content,,}"
  case "$lc" in *switches*|*switch_events*|*switch_set*|*switch_prior_set*) ;; *) continue;; esac
  normalise "$f" "$T/n"
  # 1. the write forms
  offsets "$ERE" "$T/n" "$T/off"; rc=$?
  if [ "$rc" -ne 0 ]; then problem "check-switch-writers: the matcher failed on $rel (grep exit status $rc): the file was not read, so a pass would prove nothing"; continue; fi
  while IFS='|' read -r off text; do
    [ -n "$off" ] || continue
    ln=$(( $(head -c "$off" "$f" | wc -l) + 1 ))
    name=$(printf '%s' "$text" | grep -a -o -i -E 'switch_events|switches' | tail -n 1 | tr 'A-Z' 'a-z')
    problem "$rel:$ln: write to platform.$name ($(kind_of "$text")) — the switches are written only by platform.switch_set (admin.Store.SetSwitch: an active administrator, with its audit row in the same transaction) and platform.switch_prior_set (switches.Store.SetPrior), and the history by a trigger"; nwrite=$((nwrite+1))
  done < "$T/off"
  # 2. the calls of the two functions
  offsets "$CALL_ERE" "$T/n" "$T/off"; rc=$?
  if [ "$rc" -ne 0 ]; then problem "check-switch-writers: the call matcher failed on $rel (grep exit status $rc): the file was not read, so a pass would prove nothing"; continue; fi
  while IFS='|' read -r off text; do
    [ -n "$off" ] || continue
    ln=$(( $(head -c "$off" "$f" | wc -l) + 1 ))
    case "$text" in
      *prior*) HAS_PRIOR[$rel]=1; [ "$rel" = "$PRIOR_FILE" ] || { problem "$rel:$ln: call of platform.switch_prior_set( outside $PRIOR_FILE — a module's prior is recorded and forgotten by the leader's reconcile loop through switches.Store.SetPrior and nowhere else"; ncall=$((ncall+1)); };;
      *)       HAS_SET[$rel]=1;   [ "$rel" = "$SET_FILE" ]   || { problem "$rel:$ln: call of platform.switch_set( outside $SET_FILE — a switch is engaged and released by an administrator through admin.Store.SetSwitch, in one transaction with its audit row"; ncall=$((ncall+1)); };;
    esac
  done < "$T/off"
done < "$T/files"

# 3. the sanctioned callers exist and call
[ -n "${HAS_SET[$SET_FILE]+x}" ]     || problem "$SET_FILE:1: the sanctioned caller of $SET_FN does not exist or does not call it: the instrument matched nothing (an administrator has no way to throw a switch, or a matcher that no longer reads the file)"
[ -n "${HAS_PRIOR[$PRIOR_FILE]+x}" ] || problem "$PRIOR_FILE:1: the sanctioned caller of $PRIOR_FN does not exist or does not call it: the instrument matched nothing (the reconcile loop has no way to record a prior)"
# 4. SetSwitch does its four things, in order, inside its one function
if [ -f "$ROOT/$SET_FILE" ]; then
  awk '/^func \(s \*Store\) SetSwitch\(/ {on=1} on {print} on && /^}/ {exit}' "$ROOT/$SET_FILE" | tr '\r\t\n' '   ' > "$T/fn"
  body="$(<"$T/fn")"
  if [ -z "${body// /}" ]; then
    problem "$SET_FILE:1: no function (s *Store) SetSwitch( in the sanctioned file: the one place an administrator changes a switch"
  else
    prev=-1; step=0
    for needle in 'actor.RequireWritable(' 's.Tx(' 'platform.switch_set(' 'WriteAuditIn('; do
      step=$((step+1)); rest="${body#*"$needle"}"
      if [ "$rest" = "$body" ]; then problem "$SET_FILE:1: SetSwitch does not contain $needle — an administrator's change must begin with actor.RequireWritable(, run in s.Tx( (an active administrator with a live session), call platform.switch_set( and write its audit row with WriteAuditIn( in the same transaction"; continue; fi
      pos=$(( ${#body} - ${#rest} ))
      if [ "$pos" -lt "$prev" ]; then problem "$SET_FILE:1: SetSwitch has $needle before an earlier step: the order is actor.RequireWritable(, s.Tx(, platform.switch_set(, WriteAuditIn("; fi
      prev=$pos
    done
  fi
fi

echo "check-switch-writers: $nwrite write(s) to the switch tables, $ncall call(s) of a switch function outside its sanctioned file, over $ngo Go and $nsql SQL file(s) and $nmig later migration(s)"
echo "$NOT_CHECKED"
[ "$fail" -eq 0 ] || { echo "check-switch-writers: RED — $fail problem(s): $nwrite write(s) to platform.switches / platform.switch_events outside the two functions, $ncall call(s) of a switch function outside $SET_FILE / $PRIOR_FILE"; exit 1; }
echo "check-switch-writers: OK"
