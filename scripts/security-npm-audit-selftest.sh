#!/usr/bin/env bash
# security-npm-audit-selftest.sh — proves security-npm-audit.sh calls npm audit the one way it must, goes red when npm does, passes a package with no dependencies and no lockfile, and goes red, for the
# reason it names, on a package with dependencies and no lockfile, on a missing package.json and on one that is not JSON. npm is a fake that records its arguments and answers FAKE_NPM_RC.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; G="$HERE/security-npm-audit.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
mkdir -p "$T/bin"
printf '#!/usr/bin/env bash\necho "$@" >> "$FAKE_NPM_LOG"\nexit "${FAKE_NPM_RC:-0}"\n' > "$T/bin/npm"; chmod +x "$T/bin/npm"
MIN=10; cases=0; ok=0; bad=0
# expect <label> <want-rc> <substring> <npm-rc> <package.json or -> <lockfile yes|no> [want-npm-calls]
expect() {
  label="$1"; want="$2"; sub="$3"; nrc="$4"; pkg="$5"; lock="$6"; calls="${7:-}"; cases=$((cases+1))
  d="$T/p$cases"; mkdir -p "$d"
  [ "$pkg" = "-" ] || printf '%s' "$pkg" > "$d/package.json"
  [ "$lock" = "yes" ] && printf '{}' > "$d/package-lock.json"
  : > "$T/npm.log"
  out="$(PATH="$T/bin:$PATH" FAKE_NPM_LOG="$T/npm.log" FAKE_NPM_RC="$nrc" bash "$G" "$d" "$label" 2>&1)"; rc=$?
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  seen="$(wc -l < "$T/npm.log" | tr -d ' ')"
  good=1
  [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ] || good=0
  [ -z "$calls" ] || [ "$seen" = "$calls" ] || good=0
  if [ "$good" = 1 ]; then ok=$((ok+1)); echo "  ok [$label] rc=$rc npm-calls=$seen — $sub"
  else bad=$((bad+1)); echo "  MISMATCH [$label]: rc=$rc (want $want), '$sub' x$n, npm calls $seen (want ${calls:-any})"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}
DEPS='{"name":"a","dependencies":{"left-pad":"1.0.0"}}'
NODEPS='{"name":"w","type":"module","dependencies":{}}'
expect "lockfile, npm clean"               0 "security-npm-audit: OK"                       0 "$DEPS"   yes 1
expect "lockfile, npm reports advisories"  1 "npm audit reported a HIGH or CRITICAL"        1 "$DEPS"   yes 1
expect "no deps, no lockfile"              0 "nothing to audit"                             1 "$NODEPS" no  0
expect "no dependencies member at all"     0 "nothing to audit"                             1 '{"name":"x"}' no 0
expect "deps without a lockfile"           1 "no package-lock.json"                         0 "$DEPS"   no  0
expect "no package.json"                   1 "has no package.json"                          0 "-"       no  0
expect "package.json is not JSON"          1 "is not JSON"                                  0 "{nope"   no  0
expect "an empty lockfile package passes"  0 "lockfile present"                             0 "$NODEPS" yes 1
expect "the same package, npm red"         1 "security-npm-audit: RED"                      1 "$NODEPS" yes 1
cases=$((cases+1))
if bash "$G" >/dev/null 2>&1; then bad=$((bad+1)); echo "  MISMATCH [no argument]: rc=0"; else ok=$((ok+1)); echo "  ok [no argument] refused"; fi
# the arguments of the one npm call are exactly the audit the spec asks for
d="$T/p1"; : > "$T/npm.log"; PATH="$T/bin:$PATH" FAKE_NPM_LOG="$T/npm.log" bash "$G" "$d" x >/dev/null 2>&1
cases=$((cases+1))
if [ "$(cat "$T/npm.log")" = "--prefix $d audit --omit=dev --audit-level=high" ]; then ok=$((ok+1)); echo "  ok [the npm command line] --prefix <dir> audit --omit=dev --audit-level=high"
else bad=$((bad+1)); echo "  MISMATCH [the npm command line]: $(cat "$T/npm.log")"; fi
echo "selftest: $cases cases, $ok behaved as expected, $bad did not"
[ "$cases" -ge "$MIN" ] || { echo "selftest: RED — $cases cases ran, floor is $MIN"; exit 1; }
[ "$bad" -eq 0 ]
