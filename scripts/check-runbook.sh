#!/usr/bin/env bash
# check-runbook.sh [--root DIR] [--min-kinds N] [--min-items N] — BLOCKING gate: the four operational documents of Phase 8 (chunk C2) say what the code says, and hold nothing real.
#
#   Docs/runbook.md, Docs/go-live-checklist.md, Docs/onboarding-runbook.md, Docs/terms-disclosures-draft.md
#
# WHAT IT FAILS ON (each problem is one RED line naming the file, the line where there is one, and the reason):
#   0. a document is missing or empty, or has no status line (`**Status:` in its first 8 lines): the gate matched nothing / the reader cannot tell what the page is.
#   a. a `Kind*` constant of internal/alerts/alerts.go has no subsection in the runbook: a Markdown heading that names its string value in backticks (so a kind added to the code is red until the runbook says what to do about it).
#   b. a dial named PLATFORM_* in any of the four documents is named in none of Docs/config-reference.md, Docs/migrator-reference.md and deploy/.env.example (the three places a platform setting is defined: the service,
#      the migration runner, the production bundle). A name that exists nowhere is a typo or a dial that was removed.
#   c. a command line inside a fenced block names a platform-migrate subcommand that cmd/platform-migrate does not have: both the `platform-migrate <sub>` form and the production bundle's `setup-platform <sub>` form
#      (the compose service whose entrypoint is platform-migrate). The valid words are read from internal/migrate/config.go (the Cmd constants) and the usage text of cmd/platform-migrate/main.go.
#   d. the checklist: lacks the dated promotions (the strings L+14 and L+28, the item that names the shadow safeguards, and the two dials retention_mode and account_purge_mode), or is not ONE ordered numbered list
#      (numbers 1..N with no gap, in order) in which every item carries a box [ ], a "Who: owner|operator" and an "Evidence:".
#   e. the terms draft lacks the banner "**DRAFT, legal review recommended; not legal advice**" in its first 6 lines.
#   f. a relative link of a document does not resolve (the file, and for a Markdown target the #anchor against the target's headings), or points into another repository (those are cited in plain text: the
#      cross-repository check of platform-check resolves them from the repository root, not from Docs/).
#   g. a document contains an IPv4 address outside the documentation ranges (192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24; loopback 127.0.0.0/8 and 0.0.0.0 are allowed), a drive-letter or Windows home path, a
#      backticked 7-to-40 character hexadecimal string (platform-check resolves every one as a commit, and these documents quote no commit, relative dates only) or a bare 40-character hexadecimal string.
#
# FLOORS (a gate whose subject is empty is red): every document exists and is not empty; alerts.go yields at least --min-kinds kinds (default 1; the real run says 12); the subcommand list has at least one word
# besides help; at least one PLATFORM_* name, one migrator command line and one link are found in the documents; the checklist has at least --min-items items (default 1; the real run says 40); the dial sources hold at
# least one name.
#
# NOT CHECKED (printed on every run): that the prose is true; that any command works (none is run); that a dial's value, a host or a screen is right; real host names, domain names, e-mail addresses and keys in the
# text (only IPv4 addresses, drive paths and commit-shaped strings are read, and IPv6 is not); links to Markdown anchors of a target other than Markdown, links written as HTML, and reference-style links; that the
# evidence a checklist item cites exists; that the numbers a document quotes (a default, a limit) equal the code (the gates and tests that own the number do that).
# Paired control: scripts/check-runbook-selftest.sh. Exit status: 0 green, 1 red, 2 usage error.
set -u
export LC_ALL=C

ROOT="."; MIN_KINDS=1; MIN_ITEMS=1
while [ $# -gt 0 ]; do
  case "$1" in
    --root)       ROOT="${2:?--root needs a directory}"; shift 2;;
    --min-kinds)  MIN_KINDS="${2:?--min-kinds needs a number}"; shift 2;;
    --min-items)  MIN_ITEMS="${2:?--min-items needs a number}"; shift 2;;
    *) echo "check-runbook: unknown argument '$1'" >&2; echo "usage: check-runbook.sh [--root DIR] [--min-kinds N] [--min-items N]" >&2; exit 2;;
  esac
done
case "$MIN_KINDS$MIN_ITEMS" in *[!0-9]*|'') echo "check-runbook: --min-kinds and --min-items are numbers" >&2; exit 2;; esac

NOT_CHECKED="NOT CHECKED: that the prose is true; that any command works (none is run); that a dial value, a host or a screen is right; real host names, domain names, e-mail addresses and keys in the text (only IPv4 addresses, drive paths and commit-shaped strings are read; no IPv6); links written as HTML or by reference, and anchors of a target that is not Markdown; that the evidence a checklist item cites exists; that a quoted number equals the code"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
fail=0
bad() { echo "  RED: $*"; fail=$((fail+1)); }
die() { echo "check-runbook: RED — $*"; echo "$NOT_CHECKED"; exit 1; }

RB="Docs/runbook.md"; CL="Docs/go-live-checklist.md"; OB="Docs/onboarding-runbook.md"; TD="Docs/terms-disclosures-draft.md"
DOCS="$RB $CL $OB $TD"
BANNER='**DRAFT, legal review recommended; not legal advice**'

[ -d "$ROOT" ] || die "the root '$ROOT' is not a directory: the instrument matched nothing"

# ---- 0. the subjects exist, are not empty, have a status line; make three working copies of each: whole, prose (fences blanked, line numbers kept), fenced (only the fenced lines, as N:text) ----
present=""
for d in $DOCS; do
  f="$ROOT/$d"; b="$(basename "$d")"
  if [ ! -f "$f" ]; then bad "$d does not exist: it is one of the four operational documents"; continue; fi
  tr -d '\r' < "$f" > "$T/$b"
  if [ ! -s "$T/$b" ]; then bad "$d is empty: the gate matched nothing"; continue; fi
  present="$present $d"
  : > "$T/$b.fenced"
  awk -v P="$T/$b.prose" -v F="$T/$b.fenced" '
    /^[ \t]*```/ { f = !f; print "" > P; next }
    { if (f) { print "" > P; print NR ":" $0 >> F } else { print $0 > P } }
  ' "$T/$b"
  [ -f "$T/$b.prose" ] || : > "$T/$b.prose"
  if ! head -n 8 "$T/$b" | grep -qF '**Status:'; then bad "$d has no status line (**Status:** ...) in its first 8 lines"; fi
done
have() { case " $present " in *" $1 "*) return 0;; esac; return 1; }

# ---- a. every alert kind has a runbook subsection ----------------------------------------------------------------------------------------------------------------------------------------------
ALERTS="$ROOT/internal/alerts/alerts.go"; nkinds=0
if [ ! -f "$ALERTS" ]; then
  bad "internal/alerts/alerts.go does not exist: the list of alert kinds cannot be read"
else
  kinds="$(tr -d '\r' < "$ALERTS" | sed -n -E 's/^[[:space:]]*Kind[A-Za-z0-9]+[[:space:]]*=[[:space:]]*"([a-z0-9_]+)".*/\1/p')"
  nkinds="$(printf '%s\n' "$kinds" | grep -c .)"
  if [ "$nkinds" -lt "$MIN_KINDS" ]; then
    bad "found $nkinds Kind constant(s) in internal/alerts/alerts.go, fewer than the floor of $MIN_KINDS: the instrument matched nothing"
  elif have "$RB"; then
    heads="$(grep -E '^#{1,6}[[:space:]]' "$T/runbook.md.prose")"
    for k in $kinds; do
      [[ $heads == *"\`$k\`"* ]] || bad "$RB has no subsection (a heading that names \`$k\` in backticks) for the alert kind $k of internal/alerts/alerts.go"
    done
  fi
fi

# ---- b. every PLATFORM_* name is defined somewhere ---------------------------------------------------------------------------------------------------------------------------------------------
NAME_RE='PLATFORM_[A-Z0-9_]*[A-Z0-9]'
{ for s in Docs/config-reference.md Docs/migrator-reference.md deploy/.env.example; do [ -f "$ROOT/$s" ] && tr -d '\r' < "$ROOT/$s"; done; } | grep -oE "$NAME_RE" | sort -u > "$T/known-dials"
nknown="$(grep -c . "$T/known-dials")"
[ "$nknown" -ge 1 ] || bad "Docs/config-reference.md, Docs/migrator-reference.md and deploy/.env.example together name no PLATFORM_* dial: the list the documents are held to is empty"
: > "$T/refs"
for d in $present; do
  b="$(basename "$d")"
  grep -noE "$NAME_RE" "$T/$b" | sed "s|^|$d:|" >> "$T/refs"          # Docs/x.md:LINE:NAME
done
nrefs="$(grep -c . "$T/refs")"
while IFS= read -r line; do
  bad "$line is named in none of Docs/config-reference.md, Docs/migrator-reference.md and deploy/.env.example"
done < <(awk -F: -v K="$T/known-dials" 'BEGIN { while ((getline l < K) > 0) k[l] = 1 } !($3 in k) { print $1 ":" $2 ": " $3 }' "$T/refs")
[ "$nrefs" -ge 1 ] || bad "no PLATFORM_* dial is named in the four documents: the instrument matched nothing"

# ---- c. the migrator subcommands in command lines exist -----------------------------------------------------------------------------------------------------------------------------------------
MAIN="$ROOT/cmd/platform-migrate/main.go"; CFG="$ROOT/internal/migrate/config.go"; ncmd=0; nsubs=0
if [ ! -f "$MAIN" ]; then
  bad "cmd/platform-migrate/main.go does not exist: the subcommands cannot be read"
else
  { [ -f "$CFG" ] && tr -d '\r' < "$CFG" | sed -n -E 's/^[[:space:]]*Cmd[A-Za-z0-9]+[[:space:]]*=[[:space:]]*"([a-z][a-z-]*)".*/\1/p'
    tr -d '\r' < "$MAIN" | sed -n -E 's/^[[:space:]]*platform-migrate[[:space:]]+([a-z][a-z-]*).*/\1/p'
    echo help; } | sort -u > "$T/subs"
  nsubs="$(grep -c . "$T/subs")"
  [ "$nsubs" -ge 2 ] || bad "found $nsubs platform-migrate subcommand(s) (help counts): the instrument matched nothing"
  for d in $present; do
    b="$(basename "$d")"
    while IFS= read -r ln; do
      num="${ln%%:*}"; text="${ln#*:}"; t="${text#"${text%%[![:space:]]*}"}"
      case "$t" in '#'*) continue;; esac
      sub=""
      if [[ $t =~ platform-migrate[[:space:]]+([^[:space:]]+) ]]; then sub="${BASH_REMATCH[1]}"; ncmd=$((ncmd+1))
      elif [[ $t =~ setup-platform[[:space:]]+([^[:space:]]+) ]]; then
        sub="${BASH_REMATCH[1]}"; ncmd=$((ncmd+1))
        case "$sub" in -*|'#'*|'|'*|'>'*|'&'*|';'*|'\') sub="";; esac
      elif [[ $t =~ (platform-migrate|setup-platform)[[:space:]]*$ ]]; then ncmd=$((ncmd+1))
      fi
      [ -n "$sub" ] || continue
      grep -qxF -- "$sub" "$T/subs" || bad "$d:$num: a command line names the platform-migrate subcommand '$sub', which cmd/platform-migrate does not have"
    done < "$T/$b.fenced"
  done
  [ "$ncmd" -ge 1 ] || bad "no command line of a fenced block names platform-migrate or setup-platform: the instrument matched nothing"
fi

# ---- d. the checklist: dated promotions, one ordered list, every item complete -----------------------------------------------------------------------------------------------------------
nitems=0
if have "$CL"; then
  for s in 'L+14' 'L+28' 'retention_mode' 'account_purge_mode'; do
    grep -qF -- "$s" "$T/go-live-checklist.md" || bad "$CL lacks the dated promotion string '$s'"
  done
  tr 'A-Z' 'a-z' < "$T/go-live-checklist.md" | grep -F 'shadow safeguards' > /dev/null || bad "$CL lacks the item for the shadow safeguards (the text 'shadow safeguards')"
  prev=0
  while IFS= read -r ln; do
    num="${ln%%:*}"; text="${ln#*:}"; n="${text%%.*}"; nitems=$((nitems+1))
    [ "$n" -eq $((prev+1)) ] || bad "$CL:$num: item number $n follows $prev: the list must be ONE ordered list numbered 1, 2, 3 ... with no gap"
    prev="$n"
    case "$text" in *"[ ]"*|*"[x]"*) :;; *) bad "$CL:$num: item $n has no checkbox [ ]";; esac
    [[ $text =~ Who:\ (owner|operator) ]] || bad "$CL:$num: item $n does not say who does it (Who: owner or operator)"
    [[ $text == *"Evidence:"* ]] || bad "$CL:$num: item $n does not say where the evidence is (Evidence: ...)"
  done < <(grep -nE '^[0-9]+\. ' "$T/go-live-checklist.md.prose")
  [ "$nitems" -ge "$MIN_ITEMS" ] || bad "$CL has $nitems numbered item(s), fewer than the floor of $MIN_ITEMS: the instrument matched nothing"
fi

# ---- e. the terms draft carries its banner ----------------------------------------------------------------------------------------------------------------------------------------------------
if have "$TD"; then
  head -n 6 "$T/terms-disclosures-draft.md" | grep -qF "$BANNER" || bad "$TD lacks the banner $BANNER in its first 6 lines"
fi

# ---- f. links ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
slugs_of() {  # the GitHub slugs of the headings of a Markdown file (fences skipped)
  tr -d '\r' < "$1" | awk '
    /^[ \t]*```/ { f = !f; next }
    f { next }
    /^#+[ \t]/ { s = $0; sub(/^#+[ \t]+/, "", s); sub(/[ \t]+$/, "", s); s = tolower(s); gsub(/[`*]/, "", s); gsub(/[^a-z0-9 _-]/, "", s); gsub(/ /, "-", s); print s }'
}
nlinks=0; nanch=0
for d in $present; do
  b="$(basename "$d")"; dir="$(dirname "$ROOT/$d")"
  while IFS=: read -r ln link; do
    [ -n "$link" ] || continue
    target="${link#](}"; target="${target%)}"
    case "$target" in http://*|https://*|mailto:*) continue;; esac
    nlinks=$((nlinks+1))
    path="${target%%#*}"; frag=""; case "$target" in *'#'*) frag="${target#*#}";; esac
    case "$path" in *coldmail-verify/*|*coldmail-send-managed/*|*coldmail-send-byo/*) bad "$d:$ln: the link '$target' points into another repository; cite a module's file in plain text (platform-check resolves such a citation from the repository root, not from Docs/)"; continue;; esac
    if [ -z "$path" ]; then file="$ROOT/$d"; else file="$dir/$path"; fi
    if [ ! -e "$file" ]; then bad "$d:$ln: the link '$target' does not resolve: no such file '${path:-$d}'"; continue; fi
    if [ -n "$frag" ]; then
      case "$file" in
        *.md) nanch=$((nanch+1)); slugs_of "$file" | grep -qxF -- "$frag" || bad "$d:$ln: the link '$target' names an anchor that no heading of '${path:-$d}' makes";;
      esac
    fi
  done < <(grep -noE '\]\([^)[:space:]]+\)' "$T/$b.prose")
done
[ "$nlinks" -ge 1 ] || bad "no relative link found in the four documents: the instrument matched nothing"

# ---- g. nothing real: IPv4, drive paths, commit-shaped strings ---------------------------------------------------------------------------------------------------------------------------------
nip=0
for d in $present; do
  b="$(basename "$d")"
  while IFS=: read -r ln hit; do
    ip="$(printf '%s\n' "$hit" | grep -oE '[0-9]{1,3}(\.[0-9]{1,3}){3}' | head -n 1)"
    [ -n "$ip" ] || continue
    ok=1; IFS=. read -r o1 o2 o3 o4 <<< "$ip"
    for o in $o1 $o2 $o3 $o4; do [ "$o" -le 255 ] 2>/dev/null || ok=0; done
    [ "$ok" = 1 ] || continue                                 # 999.1.1.1 is not an address (a version or a number)
    nip=$((nip+1))
    case "$ip" in 192.0.2.*|198.51.100.*|203.0.113.*|127.*|0.0.0.0) continue;; esac
    bad "$d:$ln: the IPv4 address $ip is outside the documentation ranges (192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24): a real address must never be in a public repository"
  done < <(grep -noE '(^|[^A-Za-z0-9_.])[0-9]{1,3}(\.[0-9]{1,3}){3}($|[^A-Za-z0-9_.]|\.($|[^0-9]))' "$T/$b")
  while IFS=: read -r ln hit; do
    bad "$d:$ln: a drive-letter or Windows path ('${hit#?}'): no personal path may be in a public repository"
  done < <(grep -noE '(^|[^A-Za-z0-9_%$\\/])[A-Za-z]:[\\/][A-Za-z0-9_.$~@-]{2,}' "$T/$b")
  while IFS=: read -r ln hit; do
    bad "$d:$ln: the backticked hexadecimal string $hit looks like a commit: platform-check resolves it as one and these documents quote no commit (use a relative date or name the tag)"
  done < <(grep -noE '`[0-9a-f]{7,40}`' "$T/$b")
  while IFS=: read -r ln hit; do
    bad "$d:$ln: a bare 40-character hexadecimal string ($hit) looks like a commit or a key: no commit and no key may be in these documents"
  done < <(grep -noE '(^|[^0-9A-Za-z])[0-9a-f]{40}($|[^0-9A-Za-z])' "$T/$b")
done

# ---- the report --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
echo "check-runbook: $(printf '%s\n' $present | grep -c .) document(s); $nkinds alert kind(s) held to subsections; $nrefs PLATFORM_* reference(s) against $nknown known dial name(s); $ncmd migrator command line(s) against $nsubs subcommand(s); $nitems checklist item(s); $nlinks link(s) ($nanch anchor(s)); $nip IPv4 address(es) classified"
echo "$NOT_CHECKED"
if [ "$fail" -gt 0 ]; then echo "check-runbook: RED — $fail problem(s)"; exit 1; fi
echo "check-runbook: OK"
