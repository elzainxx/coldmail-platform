#!/usr/bin/env bash
# verify-manifest.sh — compares the facts a backup recorded (its manifest.json) with the facts of a restored database (the output of manifest.sql), and prints one line per fact.
#
#   verify-manifest.sh --manifest FILE --actual FILE [--min-facts N] [--quiet]
#
#   --manifest FILE   the manifest.json dump.sh wrote (one fact per line inside its "facts" object)
#   --actual FILE     the facts of the database being checked: `key<TAB>value` per line, the output of manifest.sql (restore.sh makes it)
#   --min-facts N     the least number of `eq.` facts the manifest must hold (default 20): a manifest that holds fewer was not made by dump.sh, and "all 0 facts equal" must never read as a pass
#   --quiet           print only the differences and the summary
#
# WHAT IT COMPARES: every fact whose key starts with `eq.` must be present on both sides and equal. A key on one side only is a difference (a table that appeared or vanished), not a skip.
# `info.` and `part.` facts are never compared (the time of the dump and the server version cannot be equal; the partitions are the restore's input, not its result).
# PURE: it reads two files and writes to standard output; it needs awk and sort and nothing else (it sources lib.sh for the manifest reader), so a selftest runs it without a database (verify-manifest-selftest.sh).
#
# Exit status: 0 every fact equal; 1 at least one difference; 2 a usage error or an unreadable or implausible input (also: fewer than --min-facts facts).
# Prints, last, what it did NOT check.
set -u -o pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh"

usage() { echo "usage: verify-manifest.sh --manifest FILE --actual FILE [--min-facts N] [--quiet]" >&2; exit 2; }
MANIFEST=""; ACTUAL=""; MIN=20; QUIET=0
while [ $# -gt 0 ]; do
  case "$1" in
    --manifest)  [ $# -ge 2 ] || usage; MANIFEST="$2"; shift 2;;
    --actual)    [ $# -ge 2 ] || usage; ACTUAL="$2"; shift 2;;
    --min-facts) [ $# -ge 2 ] || usage; MIN="$2"; shift 2;;
    --quiet)     QUIET=1; shift;;
    -h|--help)   usage;;
    *) echo "verify-manifest: unknown argument '$1'" >&2; usage;;
  esac
done
[ -n "$MANIFEST" ] && [ -n "$ACTUAL" ] || usage
case "$MIN" in ''|*[!0-9]*) echo "verify-manifest: --min-facts must be a number" >&2; exit 2;; esac
[ -r "$MANIFEST" ] || { echo "verify-manifest: cannot read the manifest $MANIFEST" >&2; exit 2; }
[ -r "$ACTUAL" ] || { echo "verify-manifest: cannot read the facts $ACTUAL" >&2; exit 2; }

T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT

# the manifest's facts (lib.sh: the lines of its "facts" object; \" is the one escape, which dump.sh writes and refuses any other)
bk_manifest_facts "$MANIFEST" | LC_ALL=C sort -t "$(printf '\t')" -k1,1 > "$T/m.tsv"

# the actual facts: key<TAB>value, anything else is ignored
tr -d '\r' < "$ACTUAL" | awk -F '\t' 'NF >= 2 && $1 != "" { k = $1; v = $0; sub(/^[^\t]*\t/, "", v); printf "%s\t%s\n", k, v }' | LC_ALL=C sort -t "$(printf '\t')" -k1,1 > "$T/a.tsv"

nm="$(grep -c '^eq\.' "$T/m.tsv" || true)"
na="$(grep -c '^eq\.' "$T/a.tsv" || true)"
if [ "$nm" -lt "$MIN" ]; then
  echo "verify-manifest: RED — the manifest holds $nm comparable (eq.) facts, fewer than the minimum $MIN: it was not written by dump.sh, or it is damaged; nothing was compared" >&2
  exit 2
fi
if [ "$na" -lt 1 ]; then
  echo "verify-manifest: RED — the database's facts file holds no eq. fact: the instrument matched nothing (did manifest.sql run?)" >&2
  exit 2
fi

# the comparison: one pass over the union of the keys
awk -F '\t' -v quiet="$QUIET" '
  FNR == NR { if ($1 ~ /^eq\./) { m[$1] = substr($0, length($1) + 2); seen[$1] = 1 } next }
  { if ($1 ~ /^eq\./) { a[$1] = substr($0, length($1) + 2); seen[$1] = 1 } }
  END {
    n = 0; for (k in seen) keys[++n] = k
    # sort the keys (insertion sort: a few hundred at most)
    for (i = 2; i <= n; i++) { v = keys[i]; j = i - 1; while (j >= 1 && keys[j] > v) { keys[j + 1] = keys[j]; j-- } keys[j + 1] = v }
    same = 0; diff = 0
    for (i = 1; i <= n; i++) {
      k = keys[i]
      if (!(k in m)) { diff++; printf "  DIFF  %-52s not in the manifest (a table or fact that appeared); restored: %s\n", k, show(a[k]); continue }
      if (!(k in a)) { diff++; printf "  DIFF  %-52s missing from the restored database; manifest: %s\n", k, show(m[k]); continue }
      if (m[k] != a[k]) { diff++; printf "  DIFF  %-52s manifest %s  restored %s\n", k, show(m[k]), show(a[k]); continue }
      same++
      if (!quiet) printf "  ok    %-52s %s\n", k, show(m[k])
    }
    printf "verify-manifest: %d fact(s) compared, %d equal, %d different\n", same + diff, same, diff
    exit (diff > 0 ? 1 : 0)
  }
  function show(s) { if (length(s) > 20) return substr(s, 1, 16) "..."; return s }
' "$T/m.tsv" "$T/a.tsv"
rc=$?
echo "verify-manifest: NOT checked — facts that are not in the manifest by design (the contents of the rows beyond the hashes of ten tables, the tables of other schemas, the roles and their grants, the provider's own schemas), and whether the backup was made from the right database (it compared $nm manifest facts with $na facts of this database)"
exit "$rc"
