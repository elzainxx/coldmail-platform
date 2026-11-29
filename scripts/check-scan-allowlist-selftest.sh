#!/usr/bin/env bash
# check-scan-allowlist-selftest.sh — proves check-scan-allowlist.sh is green on an absent, empty or well-formed allowlist and RED, for the reason it names, on every way of getting it wrong:
# an entry with no reason (or a reason that is not on the line above, or a short one), no expiry, a malformed or passed expiry, a duplicate, a bad id, text after the expiry, a floor not met,
# and — with a findings list — an entry that matches nothing.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; G="$HERE/check-scan-allowlist.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN=18; cases=0; ok=0; bad=0
TODAY=2026-11-29
# expect <label> <want-rc> <substring> <file-content or -> [extra args...]
expect() {
  label="$1"; want="$2"; sub="$3"; content="$4"; shift 4; cases=$((cases+1))
  if [ "$content" = "-" ]; then rm -f "$T/ign"; else printf '%b' "$content" > "$T/ign"; fi
  out="$(bash "$G" --file "$T/ign" --today "$TODAY" "$@" 2>&1)"; rc=$?
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ]; then ok=$((ok+1)); echo "  ok [$label] rc=$rc — $sub"
  else bad=$((bad+1)); echo "  MISMATCH [$label]: rc=$rc (want $want), '$sub' x$n"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}
GOOD='# reason: the base image ships a busybox with no fixed version yet; owner: the platform maintainer\nCVE-2026-11111 exp:2027-02-01\n'
printf 'CVE-2026-11111\nGHSA-aaaa-bbbb-cccc\n' > "$T/found1"; mkdir -p "$T/fd"; printf 'nothing here\n' > "$T/fd/a"; printf 'a line\nCVE-2026-11111 in libfoo\n' > "$T/fd/b"

expect "no file"                            0 "0 allowlist entries"            "-"
expect "an empty file"                      0 "check-scan-allowlist: OK"       ""
expect "comments and blank lines only"      0 "check-scan-allowlist: OK"       "# nothing is excused\n\n   \n# really\n"
expect "one good entry"                     0 "1 allowlist entries"            "$GOOD"
expect "one good entry, CRLF"               0 "check-scan-allowlist: OK"       "# reason: a long enough reason here\r\nCVE-2026-11111 exp:2027-02-01\r\n"
expect "no reason"                          1 "CVE-2026-11111 has no reason"   "CVE-2026-11111 exp:2027-02-01\n"
expect "an unrelated comment is no reason"  1 "CVE-2026-11111 has no reason"   "# the busybox one\nCVE-2026-11111 exp:2027-02-01\n"
expect "a reason that is too short"         1 "CVE-2026-11111 has no reason"   "# reason: later\nCVE-2026-11111 exp:2027-02-01\n"
expect "a reason separated by a blank line" 1 "CVE-2026-11111 has no reason"   "# reason: a long enough reason here\n\nCVE-2026-11111 exp:2027-02-01\n"
expect "one reason for two entries"         1 "CVE-2026-22222 has no reason"   "# reason: a long enough reason here\nCVE-2026-11111 exp:2027-02-01\nCVE-2026-22222 exp:2027-02-01\n"
expect "no expiry"                          1 "has no expiry"                  "# reason: a long enough reason here\nCVE-2026-11111\n"
expect "a malformed expiry"                 1 "malformed expiry 'exp:soon'"    "# reason: a long enough reason here\nCVE-2026-11111 exp:soon\n"
expect "an expired entry"                   1 "expired on 2026-11-01"          "# reason: a long enough reason here\nCVE-2026-11111 exp:2026-11-01\n"
expect "an entry that expires today"        1 "expired on 2026-11-29"          "# reason: a long enough reason here\nCVE-2026-11111 exp:2026-11-29\n"
expect "a duplicate"                        1 "is listed twice"                "# reason: a long enough reason here\nCVE-2026-11111 exp:2027-02-01\n# reason: a long enough reason here\nCVE-2026-11111 exp:2027-03-01\n"
expect "text after the expiry"              1 "text after its expiry"          "# reason: a long enough reason here\nCVE-2026-11111 exp:2027-02-01 please\n"
expect "not an id"                          1 "is not a vulnerability id"      "# reason: a long enough reason here\n!! exp:2027-02-01\n"
expect "the floor is not met"               1 "the floor is 1"                 "# nothing\n" --min-entries 1
expect "the floor is met"                   0 "check-scan-allowlist: OK"       "$GOOD" --min-entries 1
expect "findings: the entry is there"       0 "looked for in 1 findings"       "$GOOD" --findings "$T/found1"
expect "findings: the entry is nowhere"     1 "matches no finding"             "# reason: a long enough reason here\nCVE-2026-99999 exp:2027-02-01\n" --findings "$T/found1"
expect "findings: a directory, in the 2nd"  0 "looked for in 2 findings"       "$GOOD" --findings "$T/fd"
expect "findings: a longer id is not it"    1 "matches no finding"             "# reason: a long enough reason here\nCVE-2026-111 exp:2027-02-01\n" --findings "$T/found1"
expect "findings: a path that is not there" 1 "does not exist"                 "$GOOD" --findings "$T/nope"
expect "without findings it says so"        0 "NOT CHECKED: that each entry still matches a finding" "$GOOD"
echo "selftest: $cases cases, $ok behaved as expected, $bad did not"
[ "$cases" -ge "$MIN" ] || { echo "selftest: RED — $cases cases ran, floor is $MIN"; exit 1; }
[ "$bad" -eq 0 ]
