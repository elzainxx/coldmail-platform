#!/usr/bin/env bash
# check-contrast.sh [--css FILE] [--pairs FILE] [--min-pairs N] [--min-colours N] — the contrast of every DECLARED text token on the backgrounds it is used on, in the light theme and in the dark theme.
#
# WHY IT EXISTS. The reskin to "Cachet" (Docs/reskin-spec.md) asks for a gate that computes the contrast of every declared text token on its intended backgrounds, in both themes, from the one
# tokens file. A colour a screen cannot see is a bug no unit test of a page finds (the browser suite's axe run only judges what a screen happens to show). The unit test web/src/design/tokens.test.ts
# judges the same list in TypeScript; this is the second, independent implementation (awk), run by the `gates` workflow on every push, so a change to either the tokens or the list that makes a pair
# unreadable is red in two places that do not share code.
#
# WHAT IT READS.
#   --css    web/src/design/tokens.css : the three blocks of colour variables (`:root` for the light theme, `:root:not([data-theme="light"])` inside `@media (prefers-color-scheme: dark)`, and
#            `:root[data-theme="dark"]`), comments removed first (the header of the file names every block). Only `--c-*: #rrggbb;` lines inside those blocks are tokens.
#   --pairs  scripts/check-contrast-pairs.psv : DATA, one pair per line `class|foreground token|background token|what`, with the class of each pair (normal 4.5:1, large 3:1, ring 3:1, mark 2:1,
#            edge 1.05:1, field-edge 1.3:1: the list's own header says what each class is for and why the last three are below WCAG's 3:1 at the owner's values).
# WHAT IT ASSERTS (every failure is its own RED line with the reason in it):
#   * the three blocks exist and hold colours (`found 0 ...` is red: a gate that matched nothing must not pass), the colour count meets --min-colours (default 40), the pair count meets --min-pairs (default 60);
#   * every colour is a #rrggbb hex; every light variable has a dark value (a dark block that lacks one is red) and the dark blocks hold no variable the light block lacks;
#   * the two dark blocks (the system preference and the user's choice) are identical, value by value;
#   * every pair names an existing class and two tokens that are defined in BOTH themes, and its WCAG 2 contrast ratio meets the class minimum in the light theme AND in the dark theme.
#
# NOT CHECKED (printed on every run): a text colour on a background that no pair lists (a pair is declared, never inferred: a page that puts stone text on an accent fill is not seen here); text over a
# photograph, a gradient or a half-transparent layer (the dialog scrim, a disabled control's reduced opacity); hover, focus and active states beyond the pairs listed; the size class a pair claims (that a
# title is really 24 px is the component's, tests/ui and the browser suite's axe run); the colours of the stylesheets inside a user's own message preview (a sandboxed frame); that the built CSS carries these
# values (the browser suite's axe run reads the rendered page, in both themes).
#
# Exit status: 0 green, 1 red, 2 usage error. Needs bash and a POSIX awk (no gawk extension: it also runs under mawk). Paired control: scripts/check-contrast-selftest.sh.
set -u -o pipefail

CSS="web/src/design/tokens.css"
PAIRS="scripts/check-contrast-pairs.psv"
MIN_PAIRS=60
MIN_COLOURS=40
usage() { echo "usage: check-contrast.sh [--css FILE] [--pairs FILE] [--min-pairs N] [--min-colours N]" >&2; exit 2; }
while [ $# -gt 0 ]; do
  case "$1" in
    --css)         [ $# -ge 2 ] || usage; CSS="$2"; shift 2;;
    --pairs)       [ $# -ge 2 ] || usage; PAIRS="$2"; shift 2;;
    --min-pairs)   [ $# -ge 2 ] || usage; MIN_PAIRS="$2"; shift 2;;
    --min-colours) [ $# -ge 2 ] || usage; MIN_COLOURS="$2"; shift 2;;
    -h|--help)     usage;;
    *) echo "check-contrast: unknown argument: $1" >&2; usage;;
  esac
done
case "$MIN_PAIRS$MIN_COLOURS" in *[!0-9]*) echo "check-contrast: --min-pairs and --min-colours are whole numbers" >&2; exit 2;; esac

echo "check-contrast: css=$CSS pairs=$PAIRS"
red=0
if [ ! -f "$CSS" ];   then echo "RED: the tokens file does not exist: $CSS"; red=1; fi
if [ ! -f "$PAIRS" ]; then echo "RED: the pair list does not exist: $PAIRS"; red=1; fi
if [ "$red" -ne 0 ]; then echo "check-contrast: RED"; exit 1; fi

# CRLF from a Windows checkout is stripped explicitly (an awk on this host hides it, a bash read does not).
tr -d '\r' < "$CSS"   > "${TMPDIR:-/tmp}/check-contrast.$$.css"
tr -d '\r' < "$PAIRS" > "${TMPDIR:-/tmp}/check-contrast.$$.psv"
trap 'rm -f "${TMPDIR:-/tmp}/check-contrast.$$.css" "${TMPDIR:-/tmp}/check-contrast.$$.psv"' EXIT

awk -v MINPAIRS="$MIN_PAIRS" -v MINCOLOURS="$MIN_COLOURS" -v CSSNAME="${TMPDIR:-/tmp}/check-contrast.$$.css" '
function hexval(c) { return index("0123456789abcdef", tolower(c)) - 1 }
function lin(v,   s) { s = v / 255; return (s <= 0.04045) ? s / 12.92 : ((s + 0.055) / 1.055) ^ 2.4 }
function lum(h,   r, g, b) {
  r = hexval(substr(h, 2, 1)) * 16 + hexval(substr(h, 3, 1))
  g = hexval(substr(h, 4, 1)) * 16 + hexval(substr(h, 5, 1))
  b = hexval(substr(h, 6, 1)) * 16 + hexval(substr(h, 7, 1))
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b)
}
function ratio(a, b,   x, y) { x = lum(a); y = lum(b); if (x < y) { x = y; y = lum(a) } return (x + 0.05) / (y + 0.05) }
function trim(s) { sub(/^[ \t]+/, "", s); sub(/[ \t]+$/, "", s); return s }
function red(msg) { printf "RED: %s\n", msg; nred++ }
# remove block comments, across lines
function strip(line,   out, s, e) {
  out = ""
  while (length(line) > 0) {
    if (incomment) {
      e = index(line, "*/")
      if (e == 0) return out
      line = substr(line, e + 2); incomment = 0
    } else {
      s = index(line, "/*")
      if (s == 0) return out line
      out = out substr(line, 1, s - 1); line = substr(line, s + 2); incomment = 1
    }
  }
  return out
}
function count(str, ch,   n, i) { n = 0; for (i = 1; i <= length(str); i++) if (substr(str, i, 1) == ch) n++; return n }
BEGIN {
  nred = 0; depth = 0; blk = ""; blkdepth = 0; inmedia = 0; incomment = 0
  MIN["normal"] = 4.5; MIN["large"] = 3; MIN["ring"] = 3; MIN["mark"] = 2; MIN["edge"] = 1.05; MIN["field-edge"] = 1.3
  THEME["L"] = "light"; THEME["D"] = "dark"
}
# ---- file 1: the tokens ----
FILENAME == CSSNAME {
  line = trim(strip($0))
  if (line == "") next
  opens = count(line, "{"); closes = count(line, "}")
  if (blk == "" && depth == 0 && index(line, ":root[data-theme=\"dark\"]") == 1 && opens > 0) { blk = "D"; blkdepth = depth + 1 }
  else if (blk == "" && depth == 0 && index(line, ":root") == 1 && index(line, "[") == 0 && opens > 0) { blk = "L"; blkdepth = depth + 1 }
  else if (blk == "" && depth == 0 && index(line, "@media") == 1 && index(line, "prefers-color-scheme: dark") > 0) { inmedia = 1 }
  else if (blk == "" && inmedia && depth == 1 && index(line, ":root:not([data-theme=\"light\"])") == 1 && opens > 0) { blk = "M"; blkdepth = depth + 1 }
  else if (blk != "" && depth >= blkdepth && substr(line, 1, 3) == "--c") {
    n = index(line, ":")
    if (n > 0) {
      name = trim(substr(line, 1, n - 1)); val = trim(substr(line, n + 1)); sub(/;.*$/, "", val); val = trim(val)
      if (name ~ /^--c-[a-z0-9-]+$/) {
        key = blk SUBSEP name
        if (!(key in V)) { nvars[blk]++; order[blk, nvars[blk]] = name }
        V[key] = val
      }
    }
  }
  depth += opens - closes
  if (blk != "" && depth < blkdepth) blk = ""
  if (inmedia && depth == 0) inmedia = 0
  next
}
# ---- file 2: the pairs ----
{
  line = trim($0)
  if (line == "" || substr(line, 1, 1) == "#") next
  nf = split(line, f, "|")
  ln = FNR
  if (nf != 4 || trim(f[1]) == "" || trim(f[2]) == "" || trim(f[3]) == "" || trim(f[4]) == "") { red("pair list line " ln ": malformed (want class|foreground token|background token|what): " line); next }
  k = trim(f[1]); fg = trim(f[2]); bg = trim(f[3]); what = trim(f[4])
  if (!(k in MIN)) { red("pair list line " ln ": unknown class \"" k "\" (want normal, large, ring, mark, edge or field-edge)"); next }
  if (fg !~ /^--c-[a-z0-9-]+$/ || bg !~ /^--c-[a-z0-9-]+$/) { red("pair list line " ln ": a token starts with --c- (got \"" fg "\" and \"" bg "\")"); next }
  np++; PK[np] = k; PF[np] = fg; PB[np] = bg; PW[np] = what
}
END {
  # the subject must not be empty
  for (bi = 1; bi <= 3; bi++) {
    b = substr("LMD", bi, 1)
    label = (b == "L") ? "the light block (:root)" : (b == "M") ? "the dark block of the system preference" : "the dark block of the user choice (data-theme=dark)"
    if (nvars[b] + 0 == 0) red("found 0 colour tokens in " label " — the instrument matched nothing (is this the tokens file?)")
  }
  if (nvars["L"] + 0 > 0 && nvars["L"] + 0 < MINCOLOURS) red("found only " nvars["L"] " colour tokens in the light block, the floor is " MINCOLOURS ": the instrument read less than it should have")
  if (np + 0 == 0) red("found 0 pairs in the pair list — the instrument matched nothing (a gate with nothing to check must not pass)")
  else if (np < MINPAIRS) red("found only " np " pairs in the pair list, the floor is " MINPAIRS ": the instrument read less than it should have")

  # every colour is a hex; the dark blocks carry every light variable and nothing more; the two dark blocks are identical
  for (bi = 1; bi <= 3; bi++) {
    b = substr("LMD", bi, 1)
    for (i = 1; i <= nvars[b] + 0; i++) {
      name = order[b, i]; val = V[b SUBSEP name]
      if (val !~ /^#[0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F]$/) red(name " in the " THEME[(b == "L") ? "L" : "D"] " theme is not a #rrggbb hex colour: \"" val "\"")
    }
  }
  for (i = 1; i <= nvars["L"] + 0; i++) {
    name = order["L", i]
    if (!(("D" SUBSEP name) in V)) red(name " has no dark value in the data-theme=dark block (every light variable needs one)")
    if (!(("M" SUBSEP name) in V)) red(name " has no dark value in the system-preference dark block (every light variable needs one)")
  }
  for (i = 1; i <= nvars["D"] + 0; i++) {
    name = order["D", i]
    if (!(("L" SUBSEP name) in V)) red(name " is in the dark block but not in the light block")
    if (("M" SUBSEP name) in V && V["M" SUBSEP name] != V["D" SUBSEP name]) red("the two dark blocks differ at " name ": " V["M" SUBSEP name] " under the system preference, " V["D" SUBSEP name] " under data-theme=dark")
  }
  for (i = 1; i <= nvars["M"] + 0; i++) {
    name = order["M", i]
    if (!(("D" SUBSEP name) in V)) red("the two dark blocks differ: " name " is in the system-preference block but not under data-theme=dark")
  }

  # the pairs, in both themes (the dark theme is judged on the user-choice block; the blocks are proved identical above)
  checks = 0; worst = 999; worstwhat = ""
  for (p = 1; p <= np; p++) {
    for (ti = 1; ti <= 2; ti++) {
      b = (ti == 1) ? "L" : "D"; tn = THEME[b]
      fv = ((b SUBSEP PF[p]) in V) ? V[b SUBSEP PF[p]] : ""
      bv = ((b SUBSEP PB[p]) in V) ? V[b SUBSEP PB[p]] : ""
      if (fv == "") { red(PW[p] " (" PK[p] ", " tn "): " PF[p] " is not defined in the " tn " theme"); continue }
      if (bv == "") { red(PW[p] " (" PK[p] ", " tn "): " PB[p] " is not defined in the " tn " theme"); continue }
      if (fv !~ /^#[0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F]$/ || bv !~ /^#[0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F]$/) { continue }
      r = ratio(fv, bv); checks++
      m = MIN[PK[p]]
      if (r + 0 < m + 0) red(PW[p] " (" PK[p] ", " tn "): " PF[p] " " fv " on " PB[p] " " bv " is " sprintf("%.2f", r) ":1, needs " m ":1")
      if (PK[p] == "normal" || PK[p] == "large" || PK[p] == "ring") { margin = r - m; if (margin < worst) { worst = margin; worstwhat = PW[p] " (" tn ") " sprintf("%.2f", r) ":1 against " m ":1" } }
    }
  }
  printf "read: %d colour tokens (light), %d (dark, system preference), %d (dark, user choice); %d pairs x 2 themes = %d judgements\n", nvars["L"] + 0, nvars["M"] + 0, nvars["D"] + 0, np + 0, checks
  if (worstwhat != "") printf "tightest text, large-text or ring pair: %s\n", worstwhat
  if (nred > 0) { printf "check-contrast: RED — %d problem(s)\n", nred }
  rc = (nred > 0) ? 1 : 0
  exit rc
}
' "${TMPDIR:-/tmp}/check-contrast.$$.css" "${TMPDIR:-/tmp}/check-contrast.$$.psv"
rc=$?

echo "NOT CHECKED: a text colour on a background that no pair lists (a pair is declared, never inferred); text over an image, a gradient or a half-transparent layer (the scrim, a disabled control); hover, focus and active states beyond the pairs listed; that a pair's size class is true of the component; that the built CSS carries these values (the browser suite's axe run reads the rendered page); the marks and edges below WCAG's 3:1 are judged only against their floors (see the header of $PAIRS)"
if [ "$rc" -eq 0 ]; then echo "check-contrast: OK"; exit 0; fi
exit 1
