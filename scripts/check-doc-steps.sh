#!/usr/bin/env bash
# check-doc-steps.sh [--root DIR] [--doc REL]... [--min-steps N] [--min-paths N] [--min-commands N] — BLOCKING gate (Phase 8, chunk C3): the commands that Docs/install.md and deploy/README.md MARK as steps
# (a fenced block `bash install-step id=... order=...`, the convention of scripts/doc-steps.sh) are well formed and name only what exists. The `install` workflow RUNS them; this gate runs on every push, where
# no Docker is.
#
#   1. every document extracts: scripts/doc-steps.sh refuses a duplicate id, a gap or a repeat in the order numbers, an unresolved <...> placeholder, an unterminated fence, a skip with no reason, a document
#      with no marked block; its message is the gate's reason
#   2. every marked block parses (`bash -n`); the order numbers follow the document from top to bottom (what CI runs is what a reader reads); at least --min-steps (5) steps per document
#   3. every script, SQL or file path a marked block names under scripts/ db/ deploy/ cmd/ tools/ tests/ ci/ internal/ Docs/ exists in the repository (what the installation generates is allowed:
#      deploy/.env, deploy/secrets, deploy/.build); every `bash <script>.sh --flag` names a flag the script has; every `platform-migrate <command>` and `setup-platform <command>` is a command
#      internal/migrate/config.go defines; the flags of `create-first-admin` exist in the migrator's source; every setup-* service named is a service of deploy/docker-compose.yml
#   4. floors, so that a gate that matched nothing is red: --min-paths (8) paths, --min-commands (3) migrator commands, both documents present
#
# NOT CHECKED (printed on every run): that a command WORKS (the `install` workflow runs every step that is not ci=skip, on a fresh runner, and prints the others as NOT RUN with their reasons); that the prose
# around the steps is true; the arguments of a command after its name (a wrong value of a flag is the runner's to find); a path that is built from a variable; an image name; a command split over two lines
# (its flags are read on the line that names it); anything in an unmarked block.
# Paired control: scripts/doc-steps-selftest.sh. Exit status: 0 green, 1 red, 2 usage error.
set -u
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="."; DOCS=(); MIN_STEPS=5; MIN_PATHS=8; MIN_COMMANDS=3
while [ $# -gt 0 ]; do
  case "$1" in
    --root) ROOT="${2:?--root needs a directory}"; shift 2;;
    --doc) DOCS+=("${2:?--doc needs a path relative to the root}"); shift 2;;
    --min-steps) MIN_STEPS="${2:?}"; shift 2;;
    --min-paths) MIN_PATHS="${2:?}"; shift 2;;
    --min-commands) MIN_COMMANDS="${2:?}"; shift 2;;
    *) echo "check-doc-steps: unknown argument '$1'" >&2; exit 2;;
  esac
done
case "$MIN_STEPS$MIN_PATHS$MIN_COMMANDS" in *[!0-9]*|'') echo "check-doc-steps: the floors are numbers" >&2; exit 2;; esac
[ "${#DOCS[@]}" -gt 0 ] || DOCS=(Docs/install.md deploy/README.md)
STEPS="$HERE/doc-steps.sh"
NOT_CHECKED='NOT CHECKED: that a command works (the install workflow runs every step that is not ci=skip and prints the rest as NOT RUN); that the prose is true; the value of an argument; a path built from a variable; an image name; a command split over two lines; unmarked blocks'
fail=0; bad() { echo "  FAIL: $*"; fail=$((fail+1)); }
[ -f "$STEPS" ] || { echo "check-doc-steps: RED — $STEPS does not exist"; exit 1; }
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
NL=$'\n'

# the migrator's commands: the constants of internal/migrate/config.go (the file check-install-doc.sh also reads)
CFG="$ROOT/internal/migrate/config.go"
cmds=""
[ -f "$CFG" ] && cmds="$(tr -d '\r' < "$CFG" | sed -n 's/^[[:space:]]*Cmd[A-Za-z]*[[:space:]]*=[[:space:]]*"\([a-z][a-z-]*\)".*/\1/p' | sort -u)"
[ -n "$cmds" ] || { echo "check-doc-steps: RED — found no command constant in $CFG: the migrator's command list could not be read (the gate matched nothing)"; echo "$NOT_CHECKED"; exit 1; }
COMPOSE="$ROOT/deploy/docker-compose.yml"
compose_text=""; [ -f "$COMPOSE" ] && compose_text="$(tr -d '\r' < "$COMPOSE")"

# What a marked block names, one record per token: <order> TAB <kind> TAB <value> [TAB <second value>]
#   P path   B script and flag of `bash <script>.sh --flag`   C a migrator command   F a flag after create-first-admin   V a setup-* service
# One awk per document (not a dozen processes per step): the input is every step's block after a line `@@STEP <TAB> <order>`. No regular-expression interval is used (mawk).
AWK_TOKENS=''
read -r -d '' AWK_TOKENS <<'AWK' || true
function boundary(line, pos,   c) { if (pos <= 1) return 1; c = substr(line, pos - 1, 1); return (c !~ /[A-Za-z0-9_.\/$-]/) }
function flags(kind, rest, extra,    f) {
  sub(/[;&|#].*$/, "", rest)
  while (match(rest, /(^|[ \t])--[a-z][a-z-]*/)) {
    f = substr(rest, RSTART, RLENGTH); gsub(/[ \t]/, "", f)
    print cur "\t" kind "\t" extra f
    rest = substr(rest, RSTART + RLENGTH)
  }
}
/^@@STEP\t/ { split($0, a, "\t"); cur = a[2]; next }
{
  line = $0
  s = line; off = 0
  while (match(s, /(scripts|db|deploy|cmd|tools|tests|ci|internal|Docs)\/[A-Za-z0-9_.\/-]*[A-Za-z0-9_]/)) {
    pos = off + RSTART
    if (boundary(line, pos)) { print cur "\tP\t" substr(s, RSTART, RLENGTH); off += RSTART + RLENGTH - 1; s = substr(s, RSTART + RLENGTH) }
    else { off += RSTART; s = substr(s, RSTART + 1) }
  }
  if (match(line, /(^|[ \t;&|(])bash[ \t]+[A-Za-z0-9_.\/-]+\.sh/)) {
    m = substr(line, RSTART, RLENGTH); rest = substr(line, RSTART + RLENGTH)
    sub(/^[ \t;&|(]*bash[ \t]+/, "", m)
    flags("B", rest, m "\t")
  }
  s = line
  while (match(s, /(platform-migrate|setup-platform)[ \t]+[a-z][a-z-]*/)) {
    m = substr(s, RSTART, RLENGTH); n = split(m, w, /[ \t]+/); print cur "\tC\t" w[n]
    s = substr(s, RSTART + RLENGTH)
  }
  idx = index(line, "create-first-admin")
  if (idx > 0) flags("F", substr(line, idx + 18), "")
  s = line
  while (match(s, /(^|[^A-Za-z0-9_-])setup-[a-z0-9]+/)) {
    m = substr(s, RSTART, RLENGTH); sub(/^[^a-z]*/, "", m); print cur "\tV\t" m
    s = substr(s, RSTART + RLENGTH)
  }
}
AWK

ndocs=0; nsteps=0; nrun=0; nskip=0; npaths=0; ncmds=0; nflags=0; nsvc=0
for doc in "${DOCS[@]}"; do
  ndocs=$((ndocs+1))
  d="$T/doc$ndocs"
  if [ ! -f "$ROOT/$doc" ]; then bad "$doc does not exist"; continue; fi
  if ! msg="$(bash "$STEPS" extract "$ROOT/$doc" "$d" 2>&1)"; then
    bad "$doc does not extract: $(printf '%s' "$msg" | tr '\n' ' ')"
    continue
  fi
  n="$(wc -l < "$d/plan.tsv" | tr -d ' ')"
  [ "$n" -ge "$MIN_STEPS" ] || bad "$doc has $n marked step(s), fewer than the floor of $MIN_STEPS (steps were unmarked, or the gate reads the wrong file)"
  declare -A ID=() LINE=()
  prev=0; : > "$d/all.txt"
  while IFS="$(printf '\t')" read -r order id ci output line reason; do
    nsteps=$((nsteps+1)); ID[$order]="$id"; LINE[$order]="$line"
    if [ "$ci" = skip ]; then nskip=$((nskip+1)); else nrun=$((nrun+1)); fi
    if ! bash -n "$d/$order.sh" 2>"$T/syn"; then bad "$doc step $id (line $line) does not parse (bash -n): $(head -n 2 "$T/syn" | tr '\n' ' ')"; fi
    if [ "$line" -le "$prev" ]; then bad "$doc step $id (order $order, line $line) comes before the step with the order below it (line $prev): the order numbers must follow the document from top to bottom"; fi
    prev="$line"
    printf '@@STEP\t%s\n' "$order" >> "$d/all.txt"; cat "$d/$order.sh" >> "$d/all.txt"
  done < "$d/plan.tsv"
  awk "$AWK_TOKENS" "$d/all.txt" | sort -u > "$d/tokens.tsv"
  while IFS="$(printf '\t')" read -r order kind a b; do
    id="${ID[$order]}"
    case "$kind" in
      P)  # a path
        case "$a" in deploy/.env|deploy/.env.*|deploy/secrets|deploy/secrets/*|deploy/.build|deploy/.build/*) continue;; esac
        npaths=$((npaths+1))
        [ -e "$ROOT/$a" ] || bad "$doc step $id names '$a' and no such path exists";;
      B)  # bash <script>.sh --flag: the script must have the flag
        nflags=$((nflags+1))
        [ -f "$ROOT/$a" ] && { grep -qF -- "$b" "$ROOT/$a" || bad "$doc step $id runs $a with $b and the script never mentions $b"; };;
      C)  # a migrator command
        ncmds=$((ncmds+1))
        case "$NL$cmds$NL" in *"$NL$a$NL"*) ;; *) bad "$doc step $id runs the migrator with '$a', which internal/migrate/config.go does not define (it defines: $(printf '%s' "$cmds" | tr '\n' ' '))";; esac;;
      F)  # a flag of create-first-admin
        nflags=$((nflags+1))
        grep -rqF -- "\"$a\"" "$ROOT/cmd/platform-migrate" "$ROOT/internal/migrate" --include='*.go' 2>/dev/null || bad "$doc step $id gives create-first-admin the flag $a, which the migrator's source never defines";;
      V)  # a one-shot service of the bundle
        nsvc=$((nsvc+1))
        if [ -z "$compose_text" ]; then bad "$doc step $id names the service $a and deploy/docker-compose.yml does not exist"
        else case "$NL$compose_text$NL" in *"$NL  $a:$NL"*) ;; *) bad "$doc step $id names the service $a, which deploy/docker-compose.yml does not define";; esac; fi;;
    esac
  done < "$d/tokens.tsv"
  unset ID LINE
done
[ "$ndocs" -ge 2 ] || bad "only $ndocs document(s) were given: the gate reads Docs/install.md AND deploy/README.md"
[ "$npaths" -ge "$MIN_PATHS" ] || bad "found $npaths path(s) in the marked blocks, fewer than the floor of $MIN_PATHS: the gate matched nothing (or the blocks no longer name a script or a file)"
[ "$ncmds" -ge "$MIN_COMMANDS" ] || bad "found $ncmds migrator command(s) in the marked blocks, fewer than the floor of $MIN_COMMANDS: the gate matched nothing"

echo "check-doc-steps: $ndocs document(s), $nsteps marked step(s) ($nrun ci=run, $nskip ci=skip with a reason), $npaths path(s), $ncmds migrator command(s), $nflags flag(s), $nsvc setup service(s) checked"
echo "$NOT_CHECKED"
if [ "$fail" -gt 0 ]; then echo "check-doc-steps: RED — $fail problem(s)"; exit 1; fi
echo "check-doc-steps: OK"
