#!/usr/bin/env bash
# doc-steps.sh — run the commands of a DOCUMENT, extracted from the document itself, so that the document cannot drift from what CI runs (Phase 8, chunk C3).
#
#   bash scripts/doc-steps.sh list <doc> [--skipped]        the marked steps in order: order, id, ci mode, line (--skipped: only the ones CI does not run, with their reasons)
#   bash scripts/doc-steps.sh run  <doc> [--only id,id,...]  extract the marked blocks, run them in the order marked, one `bash -euo pipefail` each, in the working directory, with the job's environment
#   bash scripts/doc-steps.sh extract <doc> <dir>            parse and check only; writes <dir>/plan.tsv (order, id, ci, output, line, reason) and <dir>/<order>.sh (used by check-doc-steps.sh)
#
# THE MARKING CONVENTION (also stated at the top of Docs/install.md). A step is a fenced block whose info string says `bash install-step` and then key=value words:
#     ```bash install-step id=<name> order=<n> [ci=skip reason="why CI cannot run it"] [output=hidden]
#   id      lower-case letters, digits and hyphens, unique in the document
#   order   1, 2, 3, ... with no gap and no repeat: the order the steps run in (the gate also requires it to follow the document from top to bottom)
#   ci      run (default) or skip; a skip carries a reason and is printed as NOT RUN with it, so that the steps only the owner can do stay visible
#   output  shown (default) or hidden: the step prints a secret (the first administrator's one-time code), so its output is kept in a temp file and never printed
#   Inside a marked block a variable the job must supply is written ${NAME}; an angle-bracket placeholder (<the login's id>) is REFUSED, because nothing could fill it in. Prose and unmarked blocks are free.
#
# WHAT IT REFUSES (exit status 2, before it runs anything): a document that does not exist; a document with no marked block ("the instrument matched nothing"); a duplicate id; a gap or a repeat in the order
# numbers; an unknown key, a bad id, a bad order, a bad ci or output value; a skip with no reason; a run step with a reason; a marked block with an unresolved <...> placeholder, with no command, in a
# language other than bash, or that does not parse (`bash -n`); an unterminated fence; `--only` naming an id that is not there; a ${NAME} a selected step reads that nothing supplies (the job's environment,
# or an assignment in the block itself). CRLF line endings are stripped (a document saved on Windows is read as it is meant).
# `run` stops at the FIRST failing step (exit status 1), prints its output tail, and ends with `N steps run, M skipped (...)`. A step's output is shown as it runs (tee) unless it is hidden.
#
# NOT DONE HERE: it does not know what a command means (a block that succeeds and does the wrong thing is green: the end-state check of the workflow, deploy/ci/installed.sh, is the second instrument), it
# runs every block in a fresh shell (a variable one block sets is not seen by the next: give the next the job's environment), and a block that needs a human (a dashboard click) is prose, not a step.
set -u
export LC_ALL=C

die() { printf 'doc-steps: %s\n' "$*" >&2; exit 2; }
usage() { printf 'usage: doc-steps.sh list <doc> [--skipped] | run <doc> [--only id,id,...] | extract <doc> <dir>\n' >&2; exit 2; }

# The parser. Reads the document (CR already removed) and writes, for every marked block, <out>/body.<seq> and one row of <out>/index.tsv:
#   seq <TAB> order <TAB> id <TAB> ci <TAB> output <TAB> line <TAB> reason
# Every refusal is a row "line <TAB> message" of <out>/errors.txt. No regular-expression interval ({n}) is used: mawk, the awk of a stock Ubuntu, may not have them.
AWK_PARSE=''
read -r -d '' AWK_PARSE <<'AWK' || true
function err(line, msg) { printf "%d\t%s\n", line, msg >> errs; nerr++ }
function trim(s) { sub(/^[ \t]+/, "", s); sub(/[ \t]+$/, "", s); return s }
function parse_info(s,    key, val, i, word) {
  nw = 0; split("", words); split("", kv); perr = ""
  while (length(s) > 0) {
    sub(/^[ \t]+/, "", s)
    if (s == "") break
    if (match(s, /^[A-Za-z_][A-Za-z0-9_-]*=/)) {
      key = substr(s, 1, RLENGTH - 1); s = substr(s, RLENGTH + 1)
      if (substr(s, 1, 1) == "\"") {
        s = substr(s, 2); i = index(s, "\"")
        if (i == 0) { perr = "an unterminated quote in the info string"; return }
        val = substr(s, 1, i - 1); s = substr(s, i + 1)
      } else {
        match(s, /^[^ \t]*/); val = substr(s, 1, RLENGTH); s = substr(s, RLENGTH + 1)
      }
      if (key in kv) { perr = "the key " key " is given twice"; return }
      kv[key] = val
    } else {
      match(s, /^[^ \t]+/); word = substr(s, 1, RLENGTH); s = substr(s, RLENGTH + 1)
      words[++nw] = word
    }
  }
}
function finish_block(    k, ok, id, order, ci, output, reason, n, placeholder, hascmd, body_line, ln) {
  ok = 1
  parse_info(info)
  if (perr != "") { err(fstart, perr); return }
  if (words[1] != "bash") { err(fstart, "the language of a marked block must be bash (the info string starts with '" words[1] "')"); ok = 0 }
  if (nw != 2 || words[2] != "install-step") { err(fstart, "the info string of a marked block is: bash install-step id=<name> order=<n> [ci=skip reason=\"...\"] [output=hidden]"); ok = 0 }
  for (k in kv) if (k != "id" && k != "order" && k != "ci" && k != "reason" && k != "output") { err(fstart, "unknown key " k " in the info string"); ok = 0 }
  id = ("id" in kv) ? kv["id"] : ""; order = ("order" in kv) ? kv["order"] : ""
  ci = ("ci" in kv) ? kv["ci"] : "run"; output = ("output" in kv) ? kv["output"] : "shown"; reason = ("reason" in kv) ? kv["reason"] : ""
  if (id == "") { err(fstart, "a marked block has no id="); ok = 0 } else if (id !~ /^[a-z][a-z0-9-]*$/) { err(fstart, "the id '" id "' is not lower-case letters, digits and hyphens starting with a letter"); ok = 0 }
  if (order == "") { err(fstart, "a marked block has no order="); ok = 0 } else if (order !~ /^[1-9][0-9]*$/) { err(fstart, "the order '" order "' is not a whole number from 1"); ok = 0 }
  if (ci != "run" && ci != "skip") { err(fstart, "ci=" ci " is neither run nor skip"); ok = 0 }
  if (output != "shown" && output != "hidden") { err(fstart, "output=" output " is neither shown nor hidden"); ok = 0 }
  if (ci == "skip" && reason == "") { err(fstart, "step " id " is ci=skip with no reason=\"...\": a step CI does not run must say why"); ok = 0 }
  if (ci == "run" && reason != "") { err(fstart, "step " id " has a reason but is not ci=skip"); ok = 0 }
  hascmd = 0; placeholder = ""
  for (n = 1; n <= nbody; n++) {
    body_line = bodyl[n]
    if (body_line !~ /^[ \t]*(#.*)?$/) hascmd = 1
    if (placeholder == "" && match(body_line, /<[A-Za-z][^<>]*[A-Za-z0-9_'.]>/)) placeholder = substr(body_line, RSTART, RLENGTH)
  }
  if (!hascmd) { err(fstart, "step " id " holds no command"); ok = 0 }
  if (placeholder != "") { err(fstart, "step " id " has an unresolved placeholder " placeholder ": write ${NAME} for what the job supplies, or leave the block unmarked"); ok = 0 }
  if (!ok) return
  seq++
  for (n = 1; n <= nbody; n++) print bodyl[n] > (out "/body." seq)
  close(out "/body." seq)
  gsub(/\t/, " ", reason)
  printf "%d\t%s\t%s\t%s\t%s\t%d\t%s\n", seq, order, id, ci, output, fstart, reason >> (out "/index.tsv")
}
BEGIN { infence = 0; marked = 0; seq = 0; nerr = 0; printf "" > (out "/index.tsv"); close(out "/index.tsv") }
{
  line = $0
  if (!infence) {
    if (match(line, /^ *(```+|~~~+)/)) {
      match(line, /^ */); indent = RLENGTH
      rest = substr(line, indent + 1)
      match(rest, /^(`+|~+)/); flen = RLENGTH; fch = substr(rest, 1, 1)
      info = trim(substr(rest, flen + 1))
      infence = 1; fstart = NR; marked = 0; nbody = 0; split("", bodyl)
      if (info ~ /(^|[ \t])install-step([ \t]|$)/) marked = 1
    }
    next
  }
  if (match(line, /^ *(```+|~~~+) *$/)) {
    t = trim(line)
    if (substr(t, 1, 1) == fch && length(t) >= flen) {
      if (marked) finish_block()
      infence = 0; marked = 0
      next
    }
  }
  if (marked) {
    for (k = 0; k < indent && substr(line, 1, 1) == " "; k++) line = substr(line, 2)
    bodyl[++nbody] = line
  }
}
END { if (infence) err(fstart, "an unterminated fence: the block opened here is never closed (every marked block after it would be swallowed)") }
AWK

# parse_doc <doc> <dir>: parse and check the document; on success <dir>/plan.tsv (order id ci output line reason, sorted by order) and <dir>/<order>.sh exist
parse_doc() {
  local doc="$1" out="$2" n bad dups want got
  [ -f "$doc" ] || die "$doc does not exist"
  mkdir -p "$out" || die "cannot make $out"
  tr -d '\r' < "$doc" > "$out/doc.txt"
  : > "$out/errors.txt"
  awk -v out="$out" -v errs="$out/errors.txt" "$AWK_PARSE" "$out/doc.txt" || die "the parser failed on $doc"
  if [ -s "$out/errors.txt" ]; then
    while IFS="$(printf '\t')" read -r ln msg; do printf 'doc-steps: %s:%s: %s\n' "$doc" "$ln" "$msg" >&2; done < "$out/errors.txt"
    exit 2
  fi
  n="$(wc -l < "$out/index.tsv" | tr -d ' ')"
  [ "$n" -ge 1 ] || die "$doc has no marked block (install-step): the instrument matched nothing"
  dups="$(cut -f3 "$out/index.tsv" | sort | uniq -d | tr '\n' ' ')"
  [ -z "$dups" ] || die "$doc: duplicate step id(s): $dups"
  got="$(cut -f2 "$out/index.tsv" | sort -n | tr '\n' ' ')"
  want="$(seq 1 "$n" | tr '\n' ' ')"
  if [ "$got" != "$want" ]; then
    bad="$(cut -f2 "$out/index.tsv" | sort -n | uniq -d | tr '\n' ' ')"
    [ -z "$bad" ] || die "$doc: the order number(s) $bad are used twice"
    die "$doc: the order numbers are '${got% }', want 1 to $n with no gap"
  fi
  sort -t "$(printf '\t')" -k2,2n "$out/index.tsv" | while IFS="$(printf '\t')" read -r seq order id ci output line reason; do
    printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$order" "$id" "$ci" "$output" "$line" "$reason" >> "$out/plan.tsv"
    cp "$out/body.$seq" "$out/$order.sh"
  done
  [ -s "$out/plan.tsv" ] || die "internal error: the plan of $doc is empty"
}

cmd_extract() {
  [ $# -eq 2 ] || usage
  if [ -e "$2" ] && [ -n "$(ls -A "$2" 2>/dev/null)" ]; then die "$2 exists and is not empty: extract writes into a directory of its own and deletes nothing"; fi
  parse_doc "$1" "$2"
  printf 'doc-steps: %s: %s marked step(s)\n' "$1" "$(wc -l < "$2/plan.tsv" | tr -d ' ')"
}

cmd_list() {
  local doc="" skipped=0 n
  while [ $# -gt 0 ]; do case "$1" in --skipped) skipped=1; shift;; -*) usage;; *) [ -z "$doc" ] && doc="$1" || usage; shift;; esac; done
  [ -n "$doc" ] || usage
  T="$(mktemp -d)" || die "no temp directory"
  trap 'rm -rf "$T"' EXIT
  parse_doc "$doc" "$T"
  n="$(wc -l < "$T/plan.tsv" | tr -d ' ')"
  if [ "$skipped" = 0 ]; then printf '== %s: %s marked step(s), in the order they run\n' "$doc" "$n"; fi
  while IFS="$(printf '\t')" read -r order id ci output line reason; do
    if [ "$ci" = skip ]; then
      printf '   %3s  %-26s NOT RUN  (%s line %s)  reason: %s\n' "$order" "$id" "$doc" "$line" "$reason"
    elif [ "$skipped" = 0 ]; then
      printf '   %3s  %-26s ci=run   (%s line %s)%s\n' "$order" "$id" "$doc" "$line" "$([ "$output" = hidden ] && printf '  output hidden')"
    fi
  done < "$T/plan.tsv"
  return 0
}

cmd_run() {
  local doc="" only="" n order id ci output line reason sel ran=0 skipped=0 notsel=0 skips="" t0 rc name miss="" bodyf v
  while [ $# -gt 0 ]; do
    case "$1" in
      --only) [ $# -ge 2 ] || usage; only="$2"; shift 2;;
      --only=*) only="${1#--only=}"; shift;;
      -*) usage;;
      *) [ -z "$doc" ] && doc="$1" || usage; shift;;
    esac
  done
  [ -n "$doc" ] || usage
  T="$(mktemp -d)" || die "no temp directory"
  trap 'rm -rf "$T"' EXIT
  parse_doc "$doc" "$T"
  n="$(wc -l < "$T/plan.tsv" | tr -d ' ')"
  if [ -n "$only" ]; then
    for name in $(printf '%s' "$only" | tr ',' ' '); do
      cut -f2 "$T/plan.tsv" | grep -qx -- "$name" || die "--only names '$name', which is not a step id of $doc"
    done
  fi
  # before anything runs: every selected step parses, and every ${NAME} it reads is supplied (so that a mistake is found now and not after twenty minutes of building)
  while IFS="$(printf '\t')" read -r order id ci output line reason; do
    if [ -n "$only" ] && ! printf '%s' "$only" | tr ',' '\n' | grep -qx -- "$id"; then continue; fi
    [ "$ci" = run ] || continue
    bodyf="$T/$order.sh"
    bash -n "$bodyf" 2>"$T/syntax.txt" || { cat "$T/syntax.txt" >&2; die "$doc: step $id (line $line) does not parse (bash -n)"; }
    for v in $(grep -ohE '\$\{[A-Za-z_][A-Za-z0-9_]*\}' "$bodyf" | sed 's/^\${//; s/}$//' | sort -u); do
      if [ -z "$(eval "printf %s \"\${$v+x}\"")" ] && ! grep -qE "^[[:space:]]*(export[[:space:]]+)?$v=" "$bodyf"; then miss="$miss $v(step $id)"; fi
    done
  done < "$T/plan.tsv"
  [ -z "$miss" ] || die "the environment of this job does not supply:$miss (a marked block reads a \${NAME} that nothing sets)"
  printf '== doc-steps run %s%s: %s marked step(s)\n' "$doc" "$([ -n "$only" ] && printf ' (only: %s)' "$only")" "$n"
  while IFS="$(printf '\t')" read -r order id ci output line reason; do
    if [ -n "$only" ] && ! printf '%s' "$only" | tr ',' '\n' | grep -qx -- "$id"; then notsel=$((notsel+1)); continue; fi
    bodyf="$T/$order.sh"
    printf '\n== step %s/%s: %s  (%s line %s)\n' "$order" "$n" "$id" "$doc" "$line"
    sed 's/^/    $ /' "$bodyf"
    if [ "$ci" = skip ]; then
      printf '   NOT RUN: %s\n' "$reason"
      skipped=$((skipped+1)); skips="${skips}${skips:+; }$id: $reason"
      continue
    fi
    t0=$SECONDS; rc=0
    if [ "$output" = hidden ]; then
      printf '   (the output of this step is hidden: it prints a secret)\n'
      bash -euo pipefail "$bodyf" </dev/null >"$T/$order.log" 2>&1 || rc=$?
    else
      # the status of the step, not of tee: this script does not set pipefail (a `grep -q` after a pipe would die of SIGPIPE under it)
      bash -euo pipefail "$bodyf" </dev/null 2>&1 | tee "$T/$order.log"
      rc="${PIPESTATUS[0]}"
    fi
    if [ "$rc" -ne 0 ]; then
      printf '\ndoc-steps: STEP FAILED: %s (order %s, %s line %s), exit status %s\n' "$id" "$order" "$doc" "$line" "$rc"
      if [ "$output" = hidden ]; then
        printf 'the tail of its output, without any line that names a code (the step prints one):\n'
        grep -vi 'code' "$T/$order.log" | tail -n 20 | sed 's/^/   | /'
      else
        printf 'the last lines of its output:\n'
        tail -n 40 "$T/$order.log" | sed 's/^/   | /'
      fi
      printf 'doc-steps: %s steps run before it, %s skipped\n' "$ran" "$skipped"
      exit 1
    fi
    ran=$((ran+1))
    printf '   ok: %s (%ss)\n' "$id" "$((SECONDS - t0))"
  done < "$T/plan.tsv"
  printf '\ndoc-steps: %s: %s steps run, %s skipped%s%s\n' "$doc" "$ran" "$skipped" "$([ -n "$skips" ] && printf ' (%s)' "$skips")" "$([ "$notsel" -gt 0 ] && printf ', %s not selected by --only' "$notsel")"
  if [ "$ran" -lt 1 ]; then die "no step ran: the instrument matched nothing (check --only)"; fi
}

[ $# -ge 1 ] || usage
sub="$1"; shift
case "$sub" in
  list) cmd_list "$@";;
  run) cmd_run "$@";;
  extract) cmd_extract "$@";;
  -h|--help|help) sed -n 2,28p "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//';;
  *) usage;;
esac
