#!/usr/bin/env bash
# check-brand.sh [--root DIR] [--min-files N] — the product name is written in ONE place under web/: the brand file, and the copy catalogue that takes it from there.
#
# WHY IT EXISTS. The working name of the product is not final until the owner's trademark and domain check (Docs/reskin-spec.md), so the name, the mark and the tagline live in one brand file
# (web/src/brand/: name.ts holds the constant BRAND_NAME, Seal.tsx and Wordmark.tsx the mark) and the copy catalogue takes the name from it (web/src/copy/common.ts, key `common.brand`). Changing the name is
# then one edit. This gate fails when anything else under web/ spells the name: a page, a component, a test or a browser spec (they read BRAND_NAME or t('common.brand')), a README, the page title (index.html
# takes it from the brand file at build time, through vite.config.ts).
#
# WHAT IT ASSERTS (every failure is its own RED line with the reason in it):
#   * the brand file web/src/brand/name.ts exists and defines `export const BRAND_NAME = '<name>'` with a plain one-word name (letters and digits, 2 to 40 characters: a name with a space or a symbol would
#     make "a whole word" a guess, so the gate refuses it instead);
#   * the copy catalogue web/src/copy/common.ts has the key 'common.brand' and takes its value from BRAND_NAME (a literal there is a second place the name is written), importing it from the brand file;
#   * no file under web/ outside the exceptions below contains the name, case-insensitively, as a whole word (so `Cachet`, `CACHET` and `cachet` are found, `cachets` and `cachetting` are not);
#   * it looked at a real number of files (--min-files, default 100): an empty subject is red.
# WHICH FILES. The files git knows under web/ (tracked, plus the untracked ones that are not ignored, so a rehearsal before a commit sees what the commit will hold; on a clean checkout, as in CI, those are
# the same). A file that is listed but not on disk is skipped. Binary files are not read (grep -I).
# BUILT-IN EXCEPTIONS (printed on every run, each with its reason):
#   web/src/brand/        the brand file itself: the one place the name is written
#   web/src/copy/         the copy catalogue: the other place the name may appear (common.brand takes it from the brand file; a sentence of a screen may name the product)
#   web/package-lock.json the lockfile: names and addresses of other people's packages, not ours
#   web/dist/, web/node_modules/   build output and installed packages: never tracked (listed in case something forces them in), not ours
#
# NOT CHECKED (printed on every run): files outside web/ (the documents under Docs/, the Go service's own test fixtures, the deploy bundle: the name is the owner's decision there, in prose and in a fixture);
# a name that is spelled in pieces ("Ca" + "chet"), in another script, or as the path data of a drawing; binary files; the built output; that the brand file is IMPORTED where the name is shown (the unit tests
# of the shell and the router read it); other products' names.
# Exit status: 0 green, 1 red, 2 usage error. Paired control: scripts/check-brand-selftest.sh. Needs bash, git, grep, sed.
set -u -o pipefail

ROOT="."
MIN_FILES=100
usage() { echo "usage: check-brand.sh [--root DIR] [--min-files N]" >&2; exit 2; }
while [ $# -gt 0 ]; do
  case "$1" in
    --root)      [ $# -ge 2 ] || usage; ROOT="$2"; shift 2;;
    --min-files) [ $# -ge 2 ] || usage; MIN_FILES="$2"; shift 2;;
    -h|--help)   usage;;
    *) echo "check-brand: unknown argument: $1" >&2; usage;;
  esac
done
case "$MIN_FILES" in ''|*[!0-9]*) echo "check-brand: --min-files is a whole number" >&2; exit 2;; esac

BRAND_FILE="web/src/brand/name.ts"
COPY_FILE="web/src/copy/common.ts"
reds=0
red() { echo "RED: $*"; reds=$((reds+1)); }
finish() {
  echo "NOT CHECKED: files outside web/ (Docs/, the Go service's fixtures, the deploy bundle); a name spelled in pieces or as path data; binary files; the built output; that the brand file is imported wherever the name is shown"
  if [ "$reds" -eq 0 ]; then echo "check-brand: OK"; exit 0; fi
  echo "check-brand: RED — $reds problem(s)"; exit 1
}

echo "check-brand: root=$ROOT brand-file=$BRAND_FILE copy-file=$COPY_FILE"
echo "built-in exceptions: web/src/brand/ (the one place the name is written); web/src/copy/ (the copy catalogue takes it from the brand file); web/package-lock.json (other people's package names); web/dist/ and web/node_modules/ (never tracked, not ours)"

# ---- 1. the brand file and its constant
NAME=""
if [ ! -f "$ROOT/$BRAND_FILE" ]; then
  red "the brand file does not exist: $BRAND_FILE (the name, the tagline and the mark live there)"
else
  NAME="$(tr -d '\r' < "$ROOT/$BRAND_FILE" | sed -n "s/^export const BRAND_NAME *\(: *string *\)\{0,1\}= *['\"]\([^'\"]*\)['\"].*$/\2/p" | head -n 1)"
  if [ -z "$NAME" ]; then
    red "$BRAND_FILE defines no BRAND_NAME constant (want: export const BRAND_NAME = 'the name')"
  elif ! printf '%s' "$NAME" | grep -Eq '^[A-Za-z][A-Za-z0-9]{1,39}$'; then
    red "BRAND_NAME in $BRAND_FILE is not a plain one-word name (letters and digits, 2 to 40 characters): the whole-word search needs one"
    NAME=""
  fi
fi

# ---- 2. the copy key
if [ ! -f "$ROOT/$COPY_FILE" ]; then
  red "the copy catalogue file does not exist: $COPY_FILE"
else
  CLEAN="$(tr -d '\r' < "$ROOT/$COPY_FILE")"
  KEYLINE="$(printf '%s\n' "$CLEAN" | grep -F "'common.brand':" | head -n 1)"
  if [ -z "$KEYLINE" ]; then
    red "$COPY_FILE has no 'common.brand' key (the copy catalogue carries the name under that key)"
  else
    if ! printf '%s' "$KEYLINE" | grep -Eq "'common\.brand':[[:space:]]*BRAND_NAME[[:space:]]*(,|\}|$)"; then
      red "'common.brand' in $COPY_FILE does not take its value from BRAND_NAME: the name is written there as a literal, a second place"
    fi
    if ! printf '%s\n' "$CLEAN" | grep -Eq "^import .*BRAND_NAME.* from '\.\./brand/name\.ts'"; then
      red "$COPY_FILE does not import BRAND_NAME from the brand file (../brand/name.ts)"
    fi
  fi
fi

# ---- 3. the name appears nowhere else under web/
if [ -z "$NAME" ]; then
  echo "check-brand: no usable name was read from the brand file, so no file was searched"
  finish
fi
if ! git -C "$ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  red "$ROOT is not a git work tree: the gate reads the files git knows under web/"
  finish
fi
scanned=0; skipped=0; hits=0
while IFS= read -r -d '' f; do
  case "$f" in
    web/src/brand/*|web/src/copy/*|web/package-lock.json|web/dist/*|web/node_modules/*) skipped=$((skipped+1)); continue;;
  esac
  [ -f "$ROOT/$f" ] || continue
  scanned=$((scanned+1))
  matches="$(tr -d '\r' < "$ROOT/$f" | grep -Iin -w -- "$NAME" 2>/dev/null | head -n 3 || true)"
  if [ -n "$matches" ]; then
    hits=$((hits+1))
    first="$(printf '%s\n' "$matches" | head -n 1 | cut -c1-120)"
    red "the product name is written in $f (outside the brand file and the copy catalogue), line $first"
  fi
done < <(git -C "$ROOT" ls-files -z --cached --others --exclude-standard -- web)
echo "check-brand: name \"$NAME\"; $scanned files read, $skipped files under the built-in exceptions, $hits file(s) with the name outside them"
if [ "$scanned" -lt "$MIN_FILES" ]; then
  red "read only $scanned file(s) under web/, the floor is $MIN_FILES: the instrument looked at less than it should have (a gate whose subject is empty is red)"
fi
finish
