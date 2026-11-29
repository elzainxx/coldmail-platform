#!/usr/bin/env bash
# security-npm-audit.sh <dir> [<label>] — `npm audit --omit=dev --audit-level=high` for one Node package, with the cases npm itself cannot judge (Phase 8, chunk B4; the `npm-audit` job of
# .github/workflows/security.yml runs it for web/ and for the Node worker packages of modules 2 and 3 at the commits tools/modules.lock pins).
#
#   * <dir>/package-lock.json exists:  npm audit runs against it (production dependencies only) and fails on a HIGH or CRITICAL advisory; the table npm prints is the job's log.
#   * no lockfile and no production dependencies:  there is nothing to audit; the script says so and passes. The package's own claim is what is read (the module 2 and 3 workers declare
#     `"dependencies": {}` on purpose: the no-database, no-KMS boundary of those modules is structural).
#   * no lockfile and production dependencies:  RED. An install that resolves versions on the day it runs is not an install anybody audited; the fix is a lockfile in that package's repository.
#   * no package.json, or one that is not JSON:  RED (an instrument that looked at nothing must not pass).
#
# Nothing is installed and no script of the package is run: `npm audit` reads the lockfile and asks the registry. The directory is untrusted data (a module checkout): it is passed to npm as
# --prefix and to node as an argument, and no interpreter or build tool is started INSIDE it.
#
# NOT CHECKED: devDependencies (--omit=dev: they are not in any image), advisories below HIGH, and anything npm's advisory database does not know.
set -u
DIR="${1:-}"; LABEL="${2:-$DIR}"
[ -n "$DIR" ] || { echo "usage: security-npm-audit.sh <dir> [<label>]" >&2; exit 2; }
echo "security-npm-audit: $LABEL"
[ -f "$DIR/package.json" ] || { echo "  FAIL: $DIR has no package.json: nothing was audited"; echo "security-npm-audit: RED"; exit 1; }
deps="$(node -e 'try{const p=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(String(Object.keys(p.dependencies||{}).length))}catch(e){process.stdout.write("bad")}' "$DIR/package.json")"
[ "$deps" != "bad" ] || { echo "  FAIL: $DIR/package.json is not JSON"; echo "security-npm-audit: RED"; exit 1; }
if [ -f "$DIR/package-lock.json" ]; then
  echo "  $deps production dependencies, lockfile present: npm audit --omit=dev --audit-level=high"
  if npm --prefix "$DIR" audit --omit=dev --audit-level=high; then
    echo "security-npm-audit: OK ($LABEL)"; exit 0
  fi
  echo "  FAIL: npm audit reported a HIGH or CRITICAL advisory (or could not run) for $LABEL"
  echo "security-npm-audit: RED"; exit 1
fi
if [ "$deps" = "0" ]; then
  echo "  no lockfile and no production dependencies: nothing to audit"
  echo "NOT CHECKED: devDependencies, which are in no image"
  echo "security-npm-audit: OK ($LABEL)"; exit 0
fi
echo "  FAIL: $deps production dependencies and no package-lock.json: the install is not reproducible, so it cannot be audited (a finding for the repository that owns $LABEL)"
echo "security-npm-audit: RED"; exit 1
