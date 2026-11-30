#!/usr/bin/env bash
# check-contrast-selftest.sh — proves scripts/check-contrast.sh is green on a good tokens file and a good pair list, and RED, FOR THE REASON IT NAMES, on every way of getting it wrong:
# a text colour under 4.5:1 (light, and dark only), a large-text pair under 3:1, a ring under 3:1, a token missing from a theme, a value that is not a hex, a dark block that drifts from the
# other, a light variable with no dark value, a file with no colours at all, an empty pair list, an unknown class, a malformed line, the floors, a missing file. Every red case is paired with a
# green case that differs only in the property it breaks, so the reason is the property and not the fixture. The last cases run the real tokens file and the real list, and a mutation of them,
# and a control proves the selftest itself can fail (a gate that always passes makes a red case misbehave).
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; ROOT="$(cd "$HERE/.." && pwd)"; GATE="$HERE/check-contrast.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN=30
: > "$T/results"

# mkcss: the tokens file of a fixture, from variables (a case sets what it breaks). L* light, D* the user's dark choice, M* the dark of the system preference (default: the same as D).
mkcss() {
  local lg="${LGROUND:-#f6f6f4}" ls="${LSURFACE:-#ffffff}" li="${LINK:-#1c1c1e}" lst="${LSTONE:-#6b6b6b}" lf="${LFOCUS:-#7a6235}" lb="${LBIG:-#888888}"
  local dg="${DGROUND:-#121213}" ds="${DSURFACE:-#1a1a1c}" di="${DINK:-#ecebe7}" dst="${DSTONE:-#a3a29d}" df="${DFOCUS:-#c9b08a}" db="${DBIG:-#9a9a9a}"
  local mg="${MGROUND:-$dg}" ms="${MSURFACE:-$ds}" mi="${MINK:-$di}" mst="${MSTONE:-$dst}" mf="${MFOCUS:-$df}" mb="${MBIG:-$db}"
  {
    printf '%s
' '/* The header names every block: :root { --c-ink: #ffffff; } and :root[data-theme="dark"] { --c-stone: #ffffff; } are only words here. */'
    printf '%s
' ':root {' '  color-scheme: light;' "  --c-ground: $lg;" "  --c-surface: $ls;" "  --c-ink: $li;"
    [ -n "${NO_L_STONE:-}" ] || printf '%s
' "  --c-stone: $lst;"
    printf '%s
' "  --c-focus: $lf;" "  --c-big: $lb;" '}' ''
    printf '%s
' '@media (prefers-color-scheme: dark) {' '  :root:not([data-theme="light"]) {' '    color-scheme: dark;' "    --c-ground: $mg;" "    --c-surface: $ms;" "    --c-ink: $mi;"
    [ -n "${NO_M_STONE:-}" ] || printf '%s
' "    --c-stone: $mst;"
    printf '%s
' "    --c-focus: $mf;" "    --c-big: $mb;" '  }' '}' ''
    printf '%s
' ':root[data-theme="dark"] {' '  color-scheme: dark;' "  --c-ground: $dg;" "  --c-surface: $ds;" "  --c-ink: $di;"
    [ -n "${NO_D_STONE:-}" ] || printf '%s
' "  --c-stone: $dst;"
    printf '%s
' "  --c-focus: $df;" "  --c-big: $db;" '}' ''
    printf '%s
' '@theme inline {' '  --color-*: initial;' '  --color-ground: var(--c-ground);' '}'
  } > "$T/t.css"
}
# mkpairs: the list of a fixture (the class of the figure pair is a variable: the same colour judged as large and as normal text)
mkpairs() {
  printf '%s\n' '# a comment, then a blank line' '' \
    'normal|--c-ink|--c-ground|ink on the ground' \
    'normal|--c-stone|--c-surface|stone on a card' \
    "${BIGCLASS:-large}|--c-big|--c-surface|a figure" \
    'ring|--c-focus|--c-surface|the focus ring' > "$T/t.psv"
}
# expect <label> <want-rc> <fragment> [gate args...]: runs the gate on $T/t.css and $T/t.psv (or the files a case names) and records the verdict in a file, so a case may run in a subshell
expect() {
  label="$1"; want="$2"; sub="$3"; shift 3
  out="$(bash "${GATE_UNDER_TEST:-$GATE}" --css "${CSS_UNDER_TEST:-$T/t.css}" --pairs "${PAIRS_UNDER_TEST:-$T/t.psv}" --min-pairs 4 --min-colours 6 "$@" 2>&1)"; rc=$?
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ]; then echo ok >> "${RES:-$T/results}"; echo "  ok [$label] rc=$rc — $sub"
  else echo bad >> "${RES:-$T/results}"; echo "  MISMATCH [$label]: rc=$rc (want $want), '$sub' x$n"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}

# ---- green, and what a green run says
mkcss; mkpairs
expect "a good file and list"                         0 "check-contrast: OK"
expect "it counts what it read"                       0 "4 pairs x 2 themes = 8 judgements"
expect "it prints what it did not check"              0 "NOT CHECKED: a text colour on a background that no pair lists"
expect "the tightest pair is named"                   0 "tightest text, large-text or ring pair:"
printf '%s\r\n' ':root {' '  --c-ground: #f6f6f4;' '  --c-surface: #ffffff;' '  --c-ink: #1c1c1e;' '  --c-stone: #6b6b6b;' '  --c-focus: #7a6235;' '  --c-big: #888888;' '}' '@media (prefers-color-scheme: dark) {' '  :root:not([data-theme="light"]) {' '    --c-ground: #121213;' '    --c-surface: #1a1a1c;' '    --c-ink: #ecebe7;' '    --c-stone: #a3a29d;' '    --c-focus: #c9b08a;' '    --c-big: #9a9a9a;' '  }' '}' ':root[data-theme="dark"] {' '  --c-ground: #121213;' '  --c-surface: #1a1a1c;' '  --c-ink: #ecebe7;' '  --c-stone: #a3a29d;' '  --c-focus: #c9b08a;' '  --c-big: #9a9a9a;' '}' > "$T/crlf.css"
CSS_UNDER_TEST="$T/crlf.css" expect "a file with CRLF line endings"  0 "check-contrast: OK"

# ---- a text colour under 4.5:1, in each theme (the green case above is the same list on good values)
LSTONE='#9a9a9a' mkcss; expect "light: secondary text too faint"                          1 "stone on a card (normal, light): --c-stone #9a9a9a on --c-surface #ffffff is 2.81:1, needs 4.5:1"
DSTONE='#3a3a3a' mkcss; expect "dark only: secondary text too dark, the light theme is fine" 1 "stone on a card (normal, dark): --c-stone #3a3a3a on --c-surface #1a1a1c"
DSTONE='#3a3a3a' mkcss; expect "dark only: the light theme is not blamed"                 1 "check-contrast: RED — 1 problem(s)"
LINK='#8a8a8a' mkcss;   expect "light: body text on the ground too faint"                  1 "ink on the ground (normal, light)"
# ---- large text: the same colour passes as large text and fails as normal text (the property is the class, not the colour)
mkcss; BIGCLASS=large mkpairs;  expect "large text at 3.54:1 is allowed"                   0 "check-contrast: OK"
mkcss; BIGCLASS=normal mkpairs; expect "the same colour as normal text is not"             1 "a figure (normal, light): --c-big #888888 on --c-surface #ffffff is 3.54:1, needs 4.5:1"
LBIG='#aaaaaa' mkcss; mkpairs;  expect "large text under 3:1"                              1 "a figure (large, light): --c-big #aaaaaa on --c-surface #ffffff is 2.32:1, needs 3:1"
# ---- the focus ring
LFOCUS='#b9a98a' mkcss; mkpairs; expect "the focus ring under 3:1"                         1 "the focus ring (ring, light): --c-focus #b9a98a on --c-surface #ffffff"
# ---- tokens that are missing, or not colours
NO_L_STONE=1 NO_D_STONE=1 NO_M_STONE=1 mkcss; expect "a token missing from every theme"    1 "--c-stone is not defined in the light theme"
NO_D_STONE=1 mkcss; expect "a light variable with no dark value (data-theme=dark)"         1 "--c-stone has no dark value in the data-theme=dark block"
NO_M_STONE=1 mkcss; expect "a light variable with no dark value (system preference)"       1 "--c-stone has no dark value in the system-preference dark block"
LINK='rgb(0 0 0)' mkcss; expect "a value that is not a hex colour"                         1 "--c-ink in the light theme is not a #rrggbb hex colour: \"rgb(0 0 0)\""
LINK='#fff' mkcss; expect "a three-digit hex is not accepted (one form, so one parser)"    1 "--c-ink in the light theme is not a #rrggbb hex colour"
# ---- the two dark blocks are one
MSTONE='#a3a29e' mkcss; expect "the dark blocks drift apart by one digit"                  1 "the two dark blocks differ at --c-stone: #a3a29e under the system preference, #a3a29d under data-theme=dark"
MSTONE='#a3a29d' mkcss; expect "paired control: the same value in both is fine"            0 "check-contrast: OK"
# ---- a comment is not a block: the header of every fixture names a block with a white ink (green above); the same header does not hide a real fault
LINK='#fefefe' mkcss; expect "a comment naming a block does not hide a real fault"         1 "ink on the ground (normal, light)"
# ---- the subject must not be empty
mkcss; mkpairs
printf '%s\n' '/* nothing here */' 'body { color: red; }' > "$T/none.css"
CSS_UNDER_TEST="$T/none.css" expect "a file with no colour blocks at all"                  1 "found 0 colour tokens in the light block (:root)"
printf '%s\n' '# only a comment' '' > "$T/empty.psv"
PAIRS_UNDER_TEST="$T/empty.psv" expect "an empty pair list"                                1 "found 0 pairs in the pair list"
expect "the pair floor is not met"                                                         1 "found only 4 pairs in the pair list, the floor is 9" --min-pairs 9
expect "the colour floor is not met"                                                       1 "found only 6 colour tokens in the light block, the floor is 30" --min-colours 30
# ---- the list itself
printf '%s\n' 'huge|--c-ink|--c-ground|ink' > "$T/class.psv"
PAIRS_UNDER_TEST="$T/class.psv" expect "an unknown class"                                  1 "pair list line 1: unknown class \"huge\""
printf '%s\n' 'normal|--c-ink|--c-ground' > "$T/short.psv"
PAIRS_UNDER_TEST="$T/short.psv" expect "a line with three fields"                          1 "pair list line 1: malformed"
printf '%s\n' 'normal|ink|--c-ground|ink' > "$T/name.psv"
PAIRS_UNDER_TEST="$T/name.psv" expect "a token that is not a --c- variable"                1 "pair list line 1: a token starts with --c-"
printf '%s\n' 'normal|--c-ink|--c-nowhere|ink on nothing' > "$T/ghost.psv"
PAIRS_UNDER_TEST="$T/ghost.psv" expect "a pair naming a token that no theme defines"       1 "--c-nowhere is not defined in the light theme"
# ---- files and usage
CSS_UNDER_TEST="$T/absent.css" expect "the tokens file is missing"                         1 "the tokens file does not exist"
PAIRS_UNDER_TEST="$T/absent.psv" expect "the pair list is missing"                         1 "the pair list does not exist"
out="$(bash "$GATE" --bogus 2>&1)"; rc=$?
if [ "$rc" -eq 2 ] && printf '%s' "$out" | grep -qF "unknown argument"; then echo ok >> "$T/results"; echo "  ok [an unknown argument] rc=2"; else echo bad >> "$T/results"; echo "  MISMATCH [an unknown argument]: rc=$rc"; fi

# ---- the real files, and a mutation of them
real="$(cd "$ROOT" && bash scripts/check-contrast.sh 2>&1)"; rc=$?
if [ "$rc" -eq 0 ] && printf '%s\n' "$real" | grep -qF "check-contrast: OK" && printf '%s\n' "$real" | grep -qE "read: [0-9]+ colour tokens"; then echo ok >> "$T/results"; echo "  ok [the real tokens file and the real list are green] $(printf '%s\n' "$real" | grep '^read:')"
else echo bad >> "$T/results"; echo "  MISMATCH [the real files]: rc=$rc"; printf '%s\n' "$real" | sed 's/^/      | /'; fi
sed 's/^  --c-stone: #6b6b6b;/  --c-stone: #9c9c9c;/' "$ROOT/web/src/design/tokens.css" > "$T/mutated.css"
if cmp -s "$T/mutated.css" "$ROOT/web/src/design/tokens.css"; then echo bad >> "$T/results"; echo "  MISMATCH [the mutation of the real file changed nothing: the control would be void]"; fi
CSS_UNDER_TEST="$T/mutated.css" PAIRS_UNDER_TEST="$ROOT/scripts/check-contrast-pairs.psv" expect "the real file with a faint stone is red (the real list sees it)" 1 "(normal, light): --c-stone #9c9c9c on"

# ---- the control: against a gate that always passes, a red case must MISBEHAVE, or the red cases above could not fail
printf '#!/usr/bin/env bash\necho "check-contrast: OK"\nexit 0\n' > "$T/always-ok.sh"
LSTONE='#9a9a9a' mkcss; mkpairs
RES="$T/control.res" GATE_UNDER_TEST="$T/always-ok.sh" expect "(control) faint text against a gate that always passes" 1 "needs 4.5:1" > /dev/null
if grep -q '^bad' "$T/control.res" 2>/dev/null; then echo ok >> "$T/results"; echo "  ok [control: a gate that always passes makes a red case misbehave, so the cases above can fail]"
else echo bad >> "$T/results"; echo "  MISMATCH [control]: the selftest did not notice a gate that always passes"; fi

cases=$(wc -l < "$T/results" | tr -d ' '); ok=$(grep -c '^ok' "$T/results" || true); bad=$(grep -c '^bad' "$T/results" || true)
echo "selftest: $cases cases, $ok behaved as expected, $bad did not"
[ "$cases" -ge "$MIN" ] || { echo "check-contrast-selftest: RED — only $cases cases ran (minimum $MIN)"; exit 1; }
[ "$bad" -eq 0 ] || { echo "check-contrast-selftest: RED — $bad case(s) misbehaved"; exit 1; }
echo "check-contrast-selftest: OK"
