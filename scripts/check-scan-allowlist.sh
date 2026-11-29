#!/usr/bin/env bash
# check-scan-allowlist.sh [--file FILE] [--findings PATH]... [--min-entries N] [--today YYYY-MM-DD] — the image scanner's allowlist (.trivyignore) is documented, current and alive.
#
# WHY IT EXISTS (Phase 8, chunk B4): the `images` job of .github/workflows/security.yml fails on every HIGH or CRITICAL vulnerability with a fix available. An allowlist is a hole in that
# scanner: a line there silences a finding. The hole is allowed only when it is a decision somebody wrote down, so every entry of FILE must be:
#
#   * IMMEDIATELY preceded by a line `# reason: <text of at least 12 characters>` (why this one is not fixed, and whose it is to fix);
#   * written `<ID> exp:YYYY-MM-DD` with a date that has not passed (Trivy itself stops ignoring an entry on that date, so a finding comes back by itself; this gate also fails on the
#     expired line, so the file is cleaned and not merely outlived);
#   * not a duplicate of another entry.
#
# And, when the scan's own list of findings is given (`--findings`, a file or a directory of files, one finding id per line or anywhere in the text: the `images` job writes one file per
# image from a scan that did NOT use the allowlist), every entry must appear in at least one of them: an entry that matches nothing is a fix that was shipped and a line nobody removed, or
# a typo that excuses nothing. Without `--findings` that half is not checked and the output says so.
#
# Blank lines and other `#` comments are fine. A missing file is an empty allowlist (nothing is excused). `--min-entries N` is the floor the real run states on what it found (the real
# repository's allowlist may well be empty, so it is 0 there; the selftest uses a floor to prove the instrument reads entries at all).
#
# NOT CHECKED: that Trivy reads this file (the scan step passes it by name and the first runner run shows it), that an id is a real vulnerability id (only its shape), and, without `--findings`,
# that an entry still matches a finding.
set -u
FILE=".trivyignore"; MIN=0; TODAY=""; FINDINGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --file) FILE="${2:?--file needs a path}"; shift 2;;
    --findings) FINDINGS+=("${2:?--findings needs a path}"); shift 2;;
    --min-entries) MIN="${2:?--min-entries needs a number}"; shift 2;;
    --today) TODAY="${2:?--today needs a date}"; shift 2;;
    *) echo "check-scan-allowlist: unknown argument '$1'" >&2; exit 2;;
  esac
done
[ -n "$TODAY" ] || TODAY="$(date -u +%F)"
case "$TODAY" in [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;; *) echo "check-scan-allowlist: --today must be YYYY-MM-DD" >&2; exit 2;; esac

n=0; bad=0; prev=""; ids=""
fail() { bad=$((bad+1)); echo "  FAIL: $*"; }
if [ -f "$FILE" ]; then
  ln=0
  while IFS= read -r l || [ -n "$l" ]; do
    l="$(printf '%s' "$l" | tr -d '\r')"; ln=$((ln+1))
    case "$l" in *[![:space:]]*) ;; *) prev=""; continue;; esac   # a blank line separates entries from comments above
    case "$l" in
      '#'*) prev="$l"; continue;;
    esac
    n=$((n+1))
    set -- $l
    id="$1"; rest="${2:-}"; extra="${3:-}"
    if ! printf '%s' "$id" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._-]{3,63}$'; then fail "line $ln: '$id' is not a vulnerability id"; fi
    reason="$(printf '%s' "$prev" | sed -n 's/^#[[:space:]]*reason:[[:space:]]*//p')"
    if [ "${#reason}" -lt 12 ]; then fail "line $ln: $id has no reason: the line above it must be '# reason: <at least 12 characters>'"; fi
    case "$rest" in
      exp:[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9])
        d="${rest#exp:}"
        if [ "$d" \< "$TODAY" ] || [ "$d" = "$TODAY" ]; then fail "line $ln: $id expired on $d"; fi;;
      '') fail "line $ln: $id has no expiry: write '$id exp:YYYY-MM-DD'";;
      *) fail "line $ln: $id has a malformed expiry '$rest' (want exp:YYYY-MM-DD)";;
    esac
    [ -z "$extra" ] || fail "line $ln: $id has text after its expiry"
    case " $ids " in *" $id "*) fail "line $ln: $id is listed twice";; esac
    ids="$ids $id"
    prev=""
  done < "$FILE"
fi
echo "check-scan-allowlist: $n allowlist entries in $FILE (floor $MIN)"
[ "$n" -ge "$MIN" ] || fail "found $n entries, the floor is $MIN: the instrument read less than it should have"

if [ "${#FINDINGS[@]}" -gt 0 ]; then
  files=0; text=""
  for p in "${FINDINGS[@]}"; do
    if [ -d "$p" ]; then
      for f in "$p"/*; do [ -f "$f" ] || continue; files=$((files+1)); text="$text
$(tr -d '\r' < "$f")"; done
    elif [ -f "$p" ]; then files=$((files+1)); text="$text
$(tr -d '\r' < "$p")"
    else fail "--findings $p does not exist"; fi
  done
  [ "$files" -gt 0 ] || fail "--findings named no file with findings: a check that read nothing must not pass"
  for id in $ids; do
    if ! printf '%s\n' "$text" | grep -Eq "(^|[^A-Za-z0-9._-])$(printf '%s' "$id" | sed 's/[.]/\\./g')([^A-Za-z0-9._-]|$)"; then
      fail "$id matches no finding of the scan ($files findings file(s) read): the allowlist excuses nothing here; remove the entry"
    fi
  done
  echo "check-scan-allowlist: every entry was looked for in $files findings file(s)"
else
  echo "NOT CHECKED: that each entry still matches a finding (no --findings given)"
fi
echo "NOT CHECKED: that Trivy reads $FILE, and that an id names a real vulnerability (only its shape is checked)"
[ "$bad" -eq 0 ] || { echo "check-scan-allowlist: RED"; exit 1; }
echo "check-scan-allowlist: OK"
