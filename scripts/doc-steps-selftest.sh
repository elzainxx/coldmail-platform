#!/usr/bin/env bash
# doc-steps-selftest.sh — the paired control of scripts/doc-steps.sh (the extractor and runner of the steps a document marks), scripts/check-doc-steps.sh (the gate over Docs/install.md and
# deploy/README.md) and the log scanner of deploy/ci/installed.sh (Phase 8, chunk C3). Every REJECT case breaks ONE thing in a copy of a good fixture and requires the instrument to go red FOR THE NAMED
# REASON (the exit status AND a fragment of what it says: class 10, a reject case that fails for another reason proves nothing); every reject case has a paired CONTROL that is green, so the break is the
# only difference. A case whose edit changes nothing stops the selftest (a mutation that did not happen would pass for the wrong reason). The selftest has a floor on its case count, and a control that
# proves its own assertion can fail (a wrong reason, and a green command that was expected to be red, are both refused).
#
# SELFTEST_SHARD=<i>/<m> runs only the groups whose number is i modulo m (a process is dear on a Windows machine: m shards run side by side); every shard still counts every case, so the floor holds in
# each. The default 0/1 runs them all, and CI runs it so.
#
# NOT COVERED: deploy/ci/install-owner.sh and the end-state checks of deploy/ci/installed.sh that ask a database or a container (nothing here starts Docker); the install workflow is their first run.
set -u
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/.." && pwd)"
STEPS="$HERE/doc-steps.sh"; GATE="$HERE/check-doc-steps.sh"; INSTALLED="$REPO/deploy/ci/installed.sh"
MIN_CASES=94
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
SHARD="${SELFTEST_SHARD:-0/1}"; SHARD_N="${SHARD%/*}"; SHARD_M="${SHARD#*/}"
case "$SHARD_N$SHARD_M" in *[!0-9]*|'') echo "SELFTEST: SELFTEST_SHARD must look like 2/6"; exit 2;; esac
[ "$SHARD_M" -ge 1 ] && [ "$SHARD_N" -lt "$SHARD_M" ] || { echo "SELFTEST: SELFTEST_SHARD i/m needs 0 <= i < m"; exit 2; }
pass=0; failn=0; ncases=0; nran=0; ngroups=0; ACTIVE=1; LAST_OUT=""
note_fail() { echo "  FAIL: $*"; failn=$((failn+1)); }
group() { ngroups=$((ngroups+1)); if [ $((ngroups % SHARD_M)) -eq "$SHARD_N" ]; then ACTIVE=1; else ACTIVE=0; fi; }
count() { ncases=$((ncases+1)); [ "$ACTIVE" = 1 ] || return 1; nran=$((nran+1)); return 0; }

# expect <name> <want exit status> <fragment the output must contain, or ''> <command...>
expect() {
  local name="$1" want="$2" frag="$3" out rc; shift 3
  count || return 0
  out="$("$@" 2>&1)"; rc=$?
  LAST_OUT="$out"
  if [ "$rc" -ne "$want" ]; then note_fail "$name: exit status $rc, want $want"; printf '%s\n' "$out" | tail -n 4 | sed 's/^/       got: /'; return 1; fi
  if [ -n "$frag" ] && ! printf '%s\n' "$out" | grep -qF -- "$frag"; then note_fail "$name: the exit status is right but the output does not say '$frag'"; printf '%s\n' "$out" | tail -n 4 | sed 's/^/       got: /'; return 1; fi
  pass=$((pass+1)); echo "  ok  $name"
  return 0
}
absent()  { count || return 0; if printf '%s\n' "$LAST_OUT" | grep -qF -- "$2"; then note_fail "$1: the output contains '$2'"; return 1; fi; pass=$((pass+1)); echo "  ok  $1"; }
present() { count || return 0; if ! printf '%s\n' "$LAST_OUT" | grep -qF -- "$2"; then note_fail "$1: the output lacks '$2'"; return 1; fi; pass=$((pass+1)); echo "  ok  $1"; }
# ok_if <name> <command...>: the command succeeds (a test of the state the case just made)
ok_if() { local name="$1"; shift; count || return 0; if "$@"; then pass=$((pass+1)); echo "  ok  $name"; else note_fail "$name"; fi; }
# mutate <src> <dst> <sed expression>: dst is src with one edit; the edit must change something
mutate() {
  local b a; cp "$1" "$2"; b="$(cksum < "$2")"; sed -i -e "$3" "$2"; a="$(cksum < "$2")"
  if [ "$a" = "$b" ]; then echo "SELFTEST FAILED: the edit '$3' changed nothing in $1 (the selftest's pattern is stale)"; exit 1; fi
}

# ── the fixture: a good document of two steps ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
GOOD="$T/good.md"
cat > "$GOOD" <<'EOF'
# A fixture

Some prose, and a block that is not a step:

```
echo this is not a step
```

```bash install-step id=one order=1
echo one
```

Between the steps.

```bash install-step id=two order=2
echo two
```
EOF
M="$T/m.md"
ds() { bash "$STEPS" "$@"; }
gm() { group; if [ "$ACTIVE" = 1 ]; then mutate "$GOOD" "$M" "$1"; fi; }   # a group whose document is the good one with one edit

echo "== control: the good document lists, extracts and runs (every reject case below differs from it by one edit)"
group
expect "list: the good document lists its two steps in order" 0 "2 marked step(s)" ds list "$GOOD"
present "list: names the first step with its ci mode" "ci=run"
group
expect "run: the good document runs both steps" 0 "2 steps run, 0 skipped" ds run "$GOOD"
present "run: prints the command it runs, as the document has it" '$ echo two'
group
expect "extract: writes the plan and a script per step" 0 "2 marked step(s)" ds extract "$GOOD" "$T/ex"
ok_if "extract: plan.tsv, 1.sh and 2.sh exist and the script starts at the command" bash -c "[ -s '$T/ex/plan.tsv' ] && [ \"\$(head -c 1 '$T/ex/1.sh')\" = e ] && [ -f '$T/ex/2.sh' ]"
expect "extract: a directory that already holds something is refused, and nothing in it is deleted" 2 "is not empty" ds extract "$GOOD" "$T/ex"
ok_if "extract: the files of that directory are still there" test -s "$T/ex/plan.tsv"

echo "== control: the assertion itself can fail (a wrong reason and a green command expected red are both refused)"
group
ncases=$((ncases+1)); nran=$((nran+1))
( failn=0; pass=0; ncases=0; nran=0; ACTIVE=1; expect x 2 "a reason nothing says" ds run "$T/missing.md" >/dev/null 2>&1 ) && { echo "SELFTEST FAILED: expect accepted a reason the output does not give"; exit 1; }
( failn=0; pass=0; ncases=0; nran=0; ACTIVE=1; expect x 2 "" ds list "$GOOD" >/dev/null 2>&1 ) && { echo "SELFTEST FAILED: expect accepted a green command where red was wanted"; exit 1; }
pass=$((pass+1)); echo "  ok  expect refuses a wrong reason and a wrong exit status"

echo "== doc-steps.sh: every refusal, one break each (exit status 2, before anything runs)"
group; expect "a document that does not exist" 2 "does not exist" ds list "$T/missing.md"
gm 's/ install-step//';                                                           expect "a document with no marked block" 2 "the instrument matched nothing" ds list "$M"
gm 's/id=two order=2/id=one order=2/';                                            expect "a duplicate id" 2 "duplicate step id(s): one" ds list "$M"
gm 's/order=2/order=3/';                                                          expect "a gap in the order numbers" 2 "want 1 to 2 with no gap" ds list "$M"
gm 's/order=2/order=1/';                                                          expect "a repeated order number" 2 "used twice" ds list "$M"
gm "s/^echo two\$/echo <the login's id>/";                                        expect "an unresolved placeholder" 2 "unresolved placeholder <the login's id>" ds list "$M"
gm 's/^echo two$/echo <name>/';                                                   expect "an unresolved short placeholder" 2 "unresolved placeholder <name>" ds list "$M"
gm '$d';                                                                          expect "an unterminated fence" 2 "unterminated fence" ds list "$M"
gm 's/id=two order=2/id=two order=2 ci=skip/';                                    expect "a skip with no reason" 2 "ci=skip with no reason" ds list "$M"
gm 's/id=two order=2/id=two order=2 reason="x"/';                                 expect "a reason on a step that runs" 2 "has a reason but is not ci=skip" ds list "$M"
gm 's/order=2/order=2 colour=red/';                                               expect "an unknown key" 2 "unknown key colour" ds list "$M"
gm 's/id=two/id=Two/';                                                            expect "an id that is not lower case" 2 "is not lower-case letters" ds list "$M"
gm 's/order=2/order=0/';                                                          expect "an order that is not from 1" 2 "is not a whole number from 1" ds list "$M"
gm 's/order=2/order=2 ci=maybe/';                                                 expect "a ci mode that is neither run nor skip" 2 "neither run nor skip" ds list "$M"
gm 's/order=2/order=2 output=quiet/';                                             expect "an output mode that is neither shown nor hidden" 2 "neither shown nor hidden" ds list "$M"
gm 's/^```bash install-step id=two/```sh install-step id=two/';                   expect "a block that is not bash" 2 "must be bash" ds list "$M"
gm 's/^echo two$/# only a comment/';                                              expect "a block with no command" 2 "holds no command" ds list "$M"
gm 's/order=2/order=2 ci=skip reason="never closed/';                             expect "an unterminated quote in the info string" 2 "unterminated quote" ds list "$M"
gm 's/order=2/order=2 order=3/';                                                  expect "a key given twice" 2 "is given twice" ds list "$M"
gm 's/^echo two$/if then/'
expect "run: a block that does not parse is refused before the first step runs" 2 "does not parse" ds run "$M"
absent "run: nothing ran before that refusal" "== step 1/2"
gm 's/^echo two$/echo "${NOT_SET_ANYWHERE_X}"/'
expect "run: a variable nothing supplies" 2 "NOT_SET_ANYWHERE_X(step two)" ds run "$M"
absent "run: nothing ran before that refusal (variable)" "== step 1/2"
expect "control of the variable case: the same document runs when the job supplies it" 0 "2 steps run" env NOT_SET_ANYWHERE_X=yes bash "$STEPS" run "$M"
gm 's/^echo two$/NOT_SET_ANYWHERE_X=1\necho "${NOT_SET_ANYWHERE_X}"/'
expect "control: a variable the block assigns itself is not demanded of the job" 0 "2 steps run" ds run "$M"
group
expect "--only names a step that is not there" 2 "which is not a step id" ds run "$GOOD" --only nothere
expect "control: --only names a step that is there" 0 "1 steps run, 0 skipped, 1 not selected by --only" ds run "$GOOD" --only one

echo "== doc-steps.sh: what run does"
cat > "$T/ordered.md" <<'EOF'
```bash install-step id=second order=2
echo SECOND-RAN
```

```bash install-step id=first order=1
echo FIRST-RAN
```
EOF
group
expect "list: steps are listed by their order number, not their place in the document" 0 "" ds list "$T/ordered.md"
ok_if "list: first before second" bash -c "[ \"\$(printf '%s\n' \"\$1\" | grep -n ' first ' | cut -d: -f1)\" -lt \"\$(printf '%s\n' \"\$1\" | grep -n ' second ' | cut -d: -f1)\" ]" _ "$LAST_OUT"
group
expect "run: steps run in the order marked" 0 "2 steps run" ds run "$T/ordered.md"
ok_if "run: FIRST-RAN is printed before SECOND-RAN" bash -c "[ \"\$(printf '%s\n' \"\$1\" | grep -n '^FIRST-RAN' | cut -d: -f1)\" -lt \"\$(printf '%s\n' \"\$1\" | grep -n '^SECOND-RAN' | cut -d: -f1)\" ]" _ "$LAST_OUT"

cat > "$T/three.md" <<'EOF'
```bash install-step id=a order=1
echo A-RAN
```

```bash install-step id=b order=2
exit 3
```

```bash install-step id=c order=3
touch "${MARKER}"
```
EOF
group; rm -f "$T/marker"
expect "run: stops at the first failing step" 1 "STEP FAILED: b (order 2" env MARKER="$T/marker" bash "$STEPS" run "$T/three.md"
present "run: says the exit status of the step" "exit status 3"
present "run: says how many steps ran before it" "1 steps run before it"
ok_if "run: the step after the failure did not run" test ! -e "$T/marker"
group; if [ "$ACTIVE" = 1 ]; then mutate "$T/three.md" "$M" 's/^exit 3$/true/'; fi
expect "control of the failure case: with the failing step fixed all three run" 0 "3 steps run" env MARKER="$T/marker" bash "$STEPS" run "$M"
ok_if "control: the third step does run when nothing fails (the marker is made)" test -e "$T/marker"
group; rm -f "$T/marker"
expect "run: --only runs only the named step" 0 "1 steps run, 0 skipped, 2 not selected by --only" env MARKER="$T/marker" bash "$STEPS" run "$T/three.md" --only a
ok_if "run --only: a step that was not selected did not run" test ! -e "$T/marker"

gm 's/id=two order=2/id=two order=2 ci=skip reason="needs a real account"/'
expect "run: a skipped step is NOT RUN with its reason, and the summary lists it" 0 "1 steps run, 1 skipped (two: needs a real account)" ds run "$M"
present "run: prints NOT RUN at the step" "NOT RUN: needs a real account"
expect "list: names the skipped step as NOT RUN with the reason" 0 "NOT RUN" ds list "$M"
expect "list --skipped: only the skipped steps" 0 "reason: needs a real account" ds list "$M" --skipped
absent "list --skipped: the step that runs is not listed" " one "

gm 's/^echo one$/echo "the enrolment code is $(printf SECRET)VALUE"/'
expect "control: a shown step prints its output" 0 "SECRETVALUE" ds run "$M"
gm 's/^echo one$/echo "the enrolment code is $(printf SECRET)VALUE"/; s/id=one order=1/id=one order=1 output=hidden/'
expect "run: a hidden step succeeds" 0 "the output of this step is hidden" ds run "$M"
absent "run: a hidden step's output is never printed" "SECRETVALUE"
gm 's/^echo one$/echo "the enrolment code is $(printf SECRET)VALUE"; echo boom; exit 1/; s/id=one order=1/id=one order=1 output=hidden/'
expect "run: a hidden step that fails is reported" 1 "STEP FAILED: one" ds run "$M"
absent "run: a hidden failing step never prints its secret line" "SECRETVALUE"
present "run: a hidden failing step shows the lines that name no code" "boom"

gm 's/^echo one$/false | true/';          expect "run: a pipeline that fails in its first command fails the step (pipefail)" 1 "STEP FAILED: one" ds run "$M"
gm 's/^echo one$/true | true/';           expect "control: a pipeline of two good commands passes" 0 "2 steps run" ds run "$M"
gm 's/^echo one$/echo "$UNSET_INSIDE_X"/'; expect "run: an unset plain variable fails the step (set -u)" 1 "STEP FAILED: one" ds run "$M"

group
sed 's/$/\r/' "$GOOD" > "$T/crlf.md"
ok_if "the CRLF fixture really has carriage returns" bash -c "[ \"\$(tr -cd '\\r' < '$T/crlf.md' | wc -c)\" -gt 0 ]"
expect "a document with CRLF line endings is read as it is meant" 0 "2 steps run" ds run "$T/crlf.md"
ok_if "the CRLF document's output carries no carriage return" bash -c "[ \"\$(printf '%s' \"\$1\" | tr -cd '\\r' | wc -c)\" -eq 0 ]" _ "$LAST_OUT"

cat > "$T/nested.md" <<'EOF'
1. A list item:

   ```bash install-step id=nested order=1
   X=1
   test "$X" = 1
   ```
EOF
group
expect "a block indented under a list item is dedented and runs" 0 "1 steps run" ds run "$T/nested.md"
if [ "$ACTIVE" = 1 ]; then ds extract "$T/nested.md" "$T/ex2" >/dev/null 2>&1; fi
ok_if "the indentation of the fence is taken off the command" bash -c "[ \"\$(head -c 1 '$T/ex2/1.sh')\" = X ]"

mkdir -p "$T/wd"; printf '```bash install-step id=where order=1\npwd\n```\n' > "$T/where.md"
group
expect "run: a step runs in the working directory it was started from" 0 "/wd" bash -c "cd '$T/wd' && bash '$STEPS' run '$T/where.md'"

echo "== check-doc-steps.sh: the gate, on a fixture tree (floors lowered) and on the real documents"
R="$T/root"
mkroot() {
  rm -rf "$R"; mkdir -p "$R/Docs" "$R/deploy" "$R/db/install" "$R/scripts" "$R/internal/migrate" "$R/cmd/platform-migrate"
  cat > "$R/Docs/install.md" <<'EOF'
# fixture install

```bash install-step id=provision order=1
psql "${URL}" -f db/install/x.sql
```

```bash install-step id=tool order=2
bash scripts/tool.sh --flag
```

```bash install-step id=migrate order=3
bin/platform-migrate up-and-set-password
```

```bash install-step id=admin order=4 output=hidden
bin/platform-migrate create-first-admin --auth-user-id "${A}" --display-name "${N}"
```

```bash install-step id=svc order=5 ci=skip reason="a runner cannot do this"
docker compose run --rm -T setup-psql
echo ok
```
EOF
  cat > "$R/deploy/README.md" <<'EOF'
# fixture readme

```bash install-step id=build order=1
bash scripts/tool.sh
```

```bash install-step id=admin order=2 output=hidden
cd deploy
docker compose --profile setup run --rm -T setup-platform create-first-admin --auth-user-id "${A}" --display-name "${N}"
```
EOF
  : > "$R/db/install/x.sql"
  printf '# the flag is --flag\n' > "$R/scripts/tool.sh"
  printf 'services:\n  setup-psql:\n    image: x\n  setup-platform:\n    image: y\n' > "$R/deploy/docker-compose.yml"
  printf 'const (\n\tCmdUp = "up"\n\tCmdUpAndSetPassword = "up-and-set-password"\n\tCmdCreateFirstAdmin = "create-first-admin"\n)\n' > "$R/internal/migrate/config.go"
  printf 'const (\n\tFlagAuthUserID = "--auth-user-id"\n\tFlagDisplayName = "--display-name"\n)\n' > "$R/internal/migrate/firstadmin.go"
  printf 'package main\n' > "$R/cmd/platform-migrate/main.go"
}
LOW=(--min-steps 1 --min-paths 1 --min-commands 1)
gate() { bash "$GATE" --root "$R" "${LOW[@]}" "$@"; }
treesum() { cat $(find "$R" -type f | sort) 2>/dev/null | cksum; find "$R" -type f | wc -l; }
# a group whose tree is the good fixture with one edit (the edit is a shell command on $R); an edit that changes nothing stops the selftest
tg() { group; if [ "$ACTIVE" = 1 ]; then local b a; mkroot; b="$(treesum)"; eval "$1"; a="$(treesum)"; if [ "$1" != ':' ] && [ "$a" = "$b" ]; then echo "SELFTEST FAILED: the edit '$1' changed nothing in the fixture tree (the selftest's pattern is stale)"; exit 1; fi; fi; }
tg ':'
expect "gate control: the fixture tree is green" 0 "check-doc-steps: OK" gate
present "gate: prints what it did not check" "NOT CHECKED:"
present "gate: counts the steps it read" "2 document(s), 7 marked step(s) (6 ci=run, 1 ci=skip with a reason)"
tg 'sed -i "s#db/install/x.sql#db/install/gone.sql#" "$R/Docs/install.md"'
expect "gate: a file the step names is not there" 1 "names 'db/install/gone.sql' and no such path exists" gate
tg 'sed -i "s/ --flag\$/ --nope/" "$R/Docs/install.md"'
expect "gate: a flag the script never mentions" 1 "the script never mentions --nope" gate
tg 'sed -i "s/up-and-set-password/up-and-sets/" "$R/Docs/install.md"'
expect "gate: a migrator command that does not exist" 1 "runs the migrator with 'up-and-sets', which internal/migrate/config.go does not define" gate
tg 'sed -i "s/--display-name/--nickname/" "$R/deploy/README.md"'
expect "gate: a flag of create-first-admin that the migrator does not define" 1 "gives create-first-admin the flag --nickname" gate
tg 'sed -i "s/setup-psql\$/setup-zzz/" "$R/Docs/install.md"'
expect "gate: a service the compose file does not define" 1 "names the service setup-zzz" gate
tg 'sed -i "s/order=1/order=9/; s/order=2/order=1/; s/order=9/order=2/" "$R/Docs/install.md"'
expect "gate: order numbers that do not follow the document" 1 "must follow the document from top to bottom" gate
tg 'sed -i "s/^echo ok\$/if then/" "$R/Docs/install.md"'
expect "gate: a block that does not parse" 1 "does not parse (bash -n)" gate
tg 'sed -i "s/id=tool/id=provision/" "$R/Docs/install.md"'
expect "gate: a duplicate id is a document that does not extract" 1 "does not extract: doc-steps: " gate
present "gate: and says why" "duplicate step id(s): provision"
tg 'sed -i "s/ ci=skip reason=\"a runner cannot do this\"//; s/id=svc order=5/id=svc order=5 ci=skip/" "$R/Docs/install.md"'
expect "gate: a skip with no reason is refused" 1 "ci=skip with no reason" gate
tg 'sed -i "s/psql \"\${URL}\"/psql \"<the url>\"/" "$R/Docs/install.md"'
expect "gate: an angle-bracket placeholder in a marked block" 1 "unresolved placeholder" gate
group; if [ "$ACTIVE" = 1 ]; then mkroot; fi
expect "gate: a floor on steps" 1 "fewer than the floor of 9" gate --min-steps 9
expect "gate: a floor on paths" 1 "fewer than the floor of 99: the gate matched nothing" gate --min-paths 99
expect "gate: a floor on migrator commands" 1 "fewer than the floor of 99: the gate matched nothing" gate --min-commands 99
expect "gate: one document only is not enough" 1 "only 1 document(s) were given" gate --doc Docs/install.md
tg 'rm "$R/deploy/README.md"'
expect "gate: a document that is missing" 1 "deploy/README.md does not exist" gate
tg ': > "$R/internal/migrate/config.go"'
expect "gate: no migrator command to compare with is red, not green" 1 "found no command constant" gate
tg 'rm "$R/deploy/docker-compose.yml"'
expect "gate: a service named and no compose file" 1 "deploy/docker-compose.yml does not exist" gate

# the real documents: green, and three breaks of copies of them
RR="$T/real"
mkrr() {  # the real documents and what they name, in a scratch tree
  if [ ! -d "$RR/deploy" ]; then
    mkdir -p "$RR/Docs" "$RR/internal" "$RR/cmd"
    cp -r "$REPO/deploy" "$RR/deploy"; rm -rf "$RR/deploy/.build" "$RR/deploy/secrets" "$RR/deploy/.env"
    cp -r "$REPO/db" "$RR/db"; cp -r "$REPO/internal/migrate" "$RR/internal/migrate"; cp -r "$REPO/cmd/platform-migrate" "$RR/cmd/platform-migrate"
  fi
  cp "$REPO/Docs/install.md" "$RR/Docs/install.md"; cp "$REPO/deploy/README.md" "$RR/deploy/README.md"
}
group
expect "gate control: the real documents are green on the real tree" 0 "check-doc-steps: OK" bash "$GATE" --root "$REPO"
group; if [ "$ACTIVE" = 1 ]; then mkrr; fi
expect "gate control: the copy of the real documents is green" 0 "check-doc-steps: OK" bash "$GATE" --root "$RR"
group; if [ "$ACTIVE" = 1 ]; then mkrr; b="$(cksum < "$RR/Docs/install.md")"; sed -i 's#db/install/postmodule1.sql$#db/install/postmodule9.sql#' "$RR/Docs/install.md"; [ "$b" != "$(cksum < "$RR/Docs/install.md")" ] || { echo "SELFTEST FAILED: the edit of the real install document changed nothing (the pattern is stale)"; exit 1; }; fi
expect "gate: the real install document naming a file that is not there" 1 "db/install/postmodule9.sql" bash "$GATE" --root "$RR"
group; if [ "$ACTIVE" = 1 ]; then mkrr; b="$(cksum < "$RR/Docs/install.md")"; sed -i 's#bin/platform-migrate up-and-set-password$#bin/platform-migrate up-and-setpassword#' "$RR/Docs/install.md"; [ "$b" != "$(cksum < "$RR/Docs/install.md")" ] || { echo "SELFTEST FAILED: the edit of the real install document changed nothing (the pattern is stale)"; exit 1; }; fi
expect "gate: the real install document naming a migrator command that is not there" 1 "up-and-setpassword" bash "$GATE" --root "$RR"
group; if [ "$ACTIVE" = 1 ]; then mkrr; b="$(cksum < "$RR/deploy/README.md")"; sed -i 's/bash deploy\/setup.sh --check$/bash deploy\/setup.sh --verify-everything/' "$RR/deploy/README.md"; [ "$b" != "$(cksum < "$RR/deploy/README.md")" ] || { echo "SELFTEST FAILED: the edit of the real README changed nothing (the pattern is stale)"; exit 1; }; fi
expect "gate: the real README running setup.sh with a flag it does not have" 1 "--verify-everything" bash "$GATE" --root "$RR"
group; if [ "$ACTIVE" = 1 ]; then mkrr; b="$(cksum < "$RR/deploy/README.md")"; sed -i 's/ reason="makes a system user[^"]*"//' "$RR/deploy/README.md"; [ "$b" != "$(cksum < "$RR/deploy/README.md")" ] || { echo "SELFTEST FAILED: the edit of the real README changed nothing (the pattern is stale)"; exit 1; }; fi
expect "gate: the real README with a skipped step that has lost its reason" 1 "ci=skip with no reason" bash "$GATE" --root "$RR"

echo "== deploy/ci/installed.sh: the log scanner finds a planted code and nothing else"
group
expect "scanner: finds a planted code in both of its spellings, and a clean log has none" 0 "the scanner finds a planted code" bash "$INSTALLED" --selftest-scan

echo
echo "doc-steps-selftest: shard $SHARD ran $nran of $ncases case(s) in $ngroups group(s): $pass went as named, $failn problem(s)"
[ "$pass" -eq "$nran" ] || { echo "SELFTEST FAILED: $nran case(s) ran and only $pass went as named"; exit 1; }
[ "$nran" -ge 1 ] || { echo "SELFTEST FAILED: this shard ran no case"; exit 1; }
if [ "$ncases" -lt "$MIN_CASES" ]; then echo "SELFTEST FAILED: only $ncases case(s) were counted, fewer than the floor of $MIN_CASES (cases were removed, or the list stopped early)"; exit 1; fi
[ "$failn" -eq 0 ] || { echo "SELFTEST FAILED"; exit 1; }
echo "doc-steps-selftest: OK"
