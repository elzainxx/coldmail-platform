#!/usr/bin/env bash
# check-brand-selftest.sh — proves scripts/check-brand.sh is green on a tree that writes the product name only in the brand file and the copy catalogue, and RED, FOR THE REASON IT NAMES, on every
# way of spreading it: in a page, a test, a browser spec, the page title, a README; in capitals; and on every way of breaking the brand file (missing, no constant, a name with a space) and the copy
# key (missing, a literal, no import). Each red case is paired with a green case that differs only in the property it breaks (the name in the exempt place, a longer word, the right case). Every case
# builds a throwaway git work tree, runs the real gate on it, and asserts the exit code AND a fragment of the printed reason. A control proves the selftest itself can fail.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; ROOT="$(cd "$HERE/.." && pwd)"; GATE="$HERE/check-brand.sh"
T="$(mktemp -d)" || exit 2; trap 'rm -rf "$T"' EXIT
MIN=28
: > "$T/results"
NAME="Wexford"   # a made-up name: the selftest never spells the real one

# mktree DIR: a work tree with the brand file, the catalogue, and a few ordinary files, as a clean app has them
mktree() {
  d="$1"; rm -rf "$d"; mkdir -p "$d/web/src/brand" "$d/web/src/copy" "$d/web/src/pages" "$d/web/src/shell" "$d/web/e2e" "$d/Docs"
  git -C "$d" init -q
  printf '%s\n' "// the brand file" "export const BRAND_NAME = '$NAME'" "export const TAGLINE_AFTER = ' with care.'" > "$d/web/src/brand/name.ts"
  printf '%s\n' "export function Mark() { return null }" > "$d/web/src/brand/Seal.tsx"
  printf '%s\n' "import { BRAND_NAME } from '../brand/name.ts'" "import type { AreaCopy } from './types.ts'" "" "export const common = {" "  'common.brand': BRAND_NAME," "  'common.save': 'Save'," "} as const" > "$d/web/src/copy/common.ts"
  printf '%s\n' "export const t = (k: string) => k" > "$d/web/src/copy/index.ts"
  printf '%s\n' "export function Page() { return null }" > "$d/web/src/pages/Page.tsx"
  printf '%s\n' "import { it } from 'vitest'" "it('works', () => {})" > "$d/web/src/shell/shell.test.tsx"
  printf '%s\n' "import { test } from '@playwright/test'" "test('works', async () => {})" > "$d/web/e2e/smoke.spec.ts"
  printf '%s\n' "<!doctype html><title>%BRAND_NAME%</title>" > "$d/web/index.html"
  printf '%s\n' "# web" "The customer app." > "$d/web/README.md"
  printf '%s\n' "{}" > "$d/web/package-lock.json"
  printf '%s\n' "# a document outside web/" > "$d/Docs/note.md"
}
# add DIR FILE LINE: append a line to a file of the tree
add() { printf '%s\n' "$3" >> "$1/$2"; }
D="$T/tree"
# expect <label> <dir> <want-rc> <fragment> [gate args...]
expect() {
  label="$1"; d="$2"; want="$3"; sub="$4"; shift 4
  out="$(bash "${GATE_UNDER_TEST:-$GATE}" --root "$d" --min-files 5 "$@" 2>&1)"; rc=$?
  n=$(printf '%s\n' "$out" | grep -c -F -- "$sub" || true)
  if [ "$rc" -eq "$want" ] && [ "$n" -ge 1 ]; then echo ok >> "${RES:-$T/results}"; echo "  ok [$label] rc=$rc — $sub"
  else echo bad >> "${RES:-$T/results}"; echo "  MISMATCH [$label]: rc=$rc (want $want), '$sub' x$n"; printf '%s\n' "$out" | sed 's/^/      | /'; fi
}

# ---- green, and what a green run says
mktree "$D"
expect "a clean tree"                                          "$D" 0 "check-brand: OK"
expect "it says which name it read and how much it read"       "$D" 0 "name \"$NAME\"; 5 files read"
expect "it lists its exceptions"                                "$D" 0 "built-in exceptions: web/src/brand/"
expect "it prints what it did not check"                        "$D" 0 "NOT CHECKED: files outside web/"
# the exempt places may hold the name
mktree "$D"; add "$D" web/src/brand/Seal.tsx "// the $NAME seal"
expect "the name in the brand directory is the one place"       "$D" 0 "check-brand: OK"
mktree "$D"; add "$D" web/src/copy/index.ts "// $NAME is the product"
expect "the name in the copy catalogue is allowed"              "$D" 0 "check-brand: OK"
mktree "$D"; add "$D" web/package-lock.json "\"$NAME\": 1"
expect "the name in the lockfile is not ours"                   "$D" 0 "check-brand: OK"
mktree "$D"; mkdir -p "$D/web/dist"; echo "<title>$NAME</title>" > "$D/web/dist/index.html"
expect "the name in the build output is not a source"           "$D" 0 "check-brand: OK"
mktree "$D"; add "$D" Docs/note.md "The product is called $NAME."
expect "the name in a document outside web/ is not judged"      "$D" 0 "check-brand: OK"
# a longer word is not the name (whole words only)
mktree "$D"; add "$D" web/src/pages/Page.tsx "// ${NAME}s and ${NAME}ing and my${NAME} and ${NAME}_x are not the name"
expect "a longer word that holds the name is not the name"      "$D" 0 "check-brand: OK"

# ---- the name where it must not be
mktree "$D"; add "$D" web/src/pages/Page.tsx "const title = '$NAME dashboard'"
expect "the name in a page"                                     "$D" 1 "the product name is written in web/src/pages/Page.tsx (outside the brand file and the copy catalogue), line 2:"
mktree "$D"; add "$D" web/src/shell/shell.test.tsx "expect(document.title).toBe('$NAME')"
expect "the name in a unit test"                                "$D" 1 "the product name is written in web/src/shell/shell.test.tsx"
mktree "$D"; add "$D" web/e2e/smoke.spec.ts "await expect(page).toHaveTitle('$NAME')"
expect "the name in a browser spec"                             "$D" 1 "the product name is written in web/e2e/smoke.spec.ts"
mktree "$D"; printf '%s\n' "<!doctype html><title>$NAME</title>" > "$D/web/index.html"
expect "the name in the page title"                             "$D" 1 "the product name is written in web/index.html"
mktree "$D"; add "$D" web/README.md "$NAME is the working name."
expect "the name in a README under web/"                        "$D" 1 "the product name is written in web/README.md"
mktree "$D"; add "$D" web/src/pages/Page.tsx "// WEXFORD in capitals"
expect "the name in capitals"                                   "$D" 1 "the product name is written in web/src/pages/Page.tsx"
mktree "$D"; add "$D" web/src/pages/Page.tsx "// wexford in lower case"
expect "the name in lower case"                                 "$D" 1 "the product name is written in web/src/pages/Page.tsx"
mktree "$D"; add "$D" web/src/pages/Page.tsx "// ($NAME)"
expect "the name between punctuation"                           "$D" 1 "the product name is written in web/src/pages/Page.tsx"
mktree "$D"; mkdir -p "$D/web/src/pages/sub dir"; add "$D" "web/src/pages/sub dir/A.tsx" "// $NAME"
expect "the name in a file whose directory has a space"         "$D" 1 "the product name is written in web/src/pages/sub dir/A.tsx"
mktree "$D"; printf '%s\r\n' "// the page of $NAME" > "$D/web/src/pages/Win.tsx"
expect "the name in a file with CRLF line endings"              "$D" 1 "the product name is written in web/src/pages/Win.tsx"

# ---- the brand file
mktree "$D"; rm "$D/web/src/brand/name.ts"
expect "the brand file is missing"                              "$D" 1 "the brand file does not exist: web/src/brand/name.ts"
mktree "$D"; printf '%s\n' "export const OTHER = 'x'" > "$D/web/src/brand/name.ts"
expect "the brand file has no BRAND_NAME"                       "$D" 1 "defines no BRAND_NAME constant"
mktree "$D"; printf '%s\n' "export const BRAND_NAME = 'Two Words'" > "$D/web/src/brand/name.ts"
expect "a name with a space is refused, not guessed"            "$D" 1 "is not a plain one-word name"
mktree "$D"; printf '%s\r\n' "export const BRAND_NAME = \"$NAME\"" > "$D/web/src/brand/name.ts"
expect "a double-quoted constant with CRLF is read"             "$D" 0 "name \"$NAME\""
# ---- the copy key
mktree "$D"; printf '%s\n' "export const common = { 'common.save': 'Save' }" > "$D/web/src/copy/common.ts"
expect "the copy key is missing"                                "$D" 1 "has no 'common.brand' key"
mktree "$D"; printf '%s\n' "import { BRAND_NAME } from '../brand/name.ts'" "export const common = { 'common.brand': 'Plain', 'x': BRAND_NAME }" > "$D/web/src/copy/common.ts"
expect "the copy key is a literal, a second place for the name"  "$D" 1 "does not take its value from BRAND_NAME"
mktree "$D"; printf '%s\n' "export const common = { 'common.brand': BRAND_NAME }" > "$D/web/src/copy/common.ts"
expect "the copy file does not import the constant"             "$D" 1 "does not import BRAND_NAME from the brand file"
mktree "$D"; rm "$D/web/src/copy/common.ts"
expect "the copy file is missing"                               "$D" 1 "the copy catalogue file does not exist"
# ---- the subject
mktree "$D"
expect "too few files: the floor is red, not green"             "$D" 1 "read only 5 file(s) under web/, the floor is 50" --min-files 50
rm -rf "$T/notgit"; mkdir -p "$T/notgit/web/src/brand" "$T/notgit/web/src/copy"; cp "$D/web/src/brand/name.ts" "$T/notgit/web/src/brand/"; cp "$D/web/src/copy/common.ts" "$T/notgit/web/src/copy/"
expect "not a git work tree"                                    "$T/notgit" 1 "is not a git work tree"
out="$(bash "$GATE" --bogus 2>&1)"; rc=$?
if [ "$rc" -eq 2 ] && printf '%s' "$out" | grep -qF "unknown argument"; then echo ok >> "$T/results"; echo "  ok [an unknown argument] rc=2"; else echo bad >> "$T/results"; echo "  MISMATCH [an unknown argument]: rc=$rc"; fi

# ---- the real tree
real="$(cd "$ROOT" && bash scripts/check-brand.sh --min-files 300 2>&1)"; rc=$?
if [ "$rc" -eq 0 ] && printf '%s\n' "$real" | grep -qF "check-brand: OK" && printf '%s\n' "$real" | grep -qE "[0-9]+ files read"; then echo ok >> "$T/results"; echo "  ok [the real tree is green] $(printf '%s\n' "$real" | grep '^check-brand: name')"
else echo bad >> "$T/results"; echo "  MISMATCH [the real tree]: rc=$rc"; printf '%s\n' "$real" | sed 's/^/      | /'; fi

# ---- the control: against a gate that always passes, a red case must MISBEHAVE, or the red cases above could not fail
printf '#!/usr/bin/env bash\necho "check-brand: OK"\nexit 0\n' > "$T/always-ok.sh"
mktree "$D"; add "$D" web/src/pages/Page.tsx "const title = '$NAME dashboard'"
RES="$T/control.res" GATE_UNDER_TEST="$T/always-ok.sh" expect "(control) the name in a page, against a gate that always passes" "$D" 1 "the product name is written in" > /dev/null
if grep -q '^bad' "$T/control.res" 2>/dev/null; then echo ok >> "$T/results"; echo "  ok [control: a gate that always passes makes a red case misbehave, so the cases above can fail]"
else echo bad >> "$T/results"; echo "  MISMATCH [control]: the selftest did not notice a gate that always passes"; fi

cases=$(wc -l < "$T/results" | tr -d ' '); ok=$(grep -c '^ok' "$T/results" || true); bad=$(grep -c '^bad' "$T/results" || true)
echo "selftest: $cases cases, $ok behaved as expected, $bad did not"
[ "$cases" -ge "$MIN" ] || { echo "check-brand-selftest: RED — only $cases cases ran (minimum $MIN)"; exit 1; }
[ "$bad" -eq 0 ] || { echo "check-brand-selftest: RED — $bad case(s) misbehaved"; exit 1; }
echo "check-brand-selftest: OK"
