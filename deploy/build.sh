#!/usr/bin/env bash
# deploy/build.sh — build every image of the production bundle from source, at the commits of tools/modules.lock.
#
#   bash deploy/build.sh                      fetch the three modules at their pinned commits, then build every image
#   BUILD_NO_CACHE=1 bash deploy/build.sh     the same without the build cache (CI does this; so should the first build on a VPS)
#   bash deploy/build.sh --allow-dirty        build from a platform checkout that has uncommitted changes (the images are then tagged -dirty and the owner has said so on purpose)
#
# What it does, in order:
#   1. refuses a platform checkout with uncommitted changes to tracked files (a build must be reproducible from a commit), unless --allow-dirty;
#   2. fetches the three module repositories into deploy/.build/modules at the commits tools/modules.lock names and fails unless each HEAD equals its pin (tools/fetch-modules.sh --lock; a module whose
#      deploy-key variable DEPLOY_KEY_COLDMAIL_* is set is cloned over SSH with that read-only key, any other anonymously over https);
#   3. builds the images with `docker compose build` (the platform from the repository root, module 1 with the platform's recipe tests/harness/m1/Dockerfile because the module ships none, modules 2 and 3
#      from their own Dockerfiles) and pulls the two pinned third-party images (Caddy and the psql client of the setup steps);
#   4. tags every image with the commit it was built from (platform: the platform commit; each module's images: that module's pinned commit), and gives the two setup steps that run the platform's and module
#      1's own images the same image under their own names, so that nothing is built twice;
#   5. writes deploy/.build/build-info.txt (commits and image ids; no secret) — what `docker compose ps` should be compared with after an upgrade.
# It never starts a container and needs no deploy/.env: the placeholder values it gives compose are used only to read the file, never by a build.
#
# NOT DONE HERE: the secrets (deploy/init-secrets.sh), the database steps (deploy/setup.sh), starting the stack.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"
MODULES="$HERE/.build/modules"
ALLOW_DIRTY=0
while [ $# -gt 0 ]; do
  case "$1" in
    --allow-dirty) ALLOW_DIRTY=1; shift;;
    -h|--help) sed -n 2,22p "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0;;
    *) echo "build.sh: unknown argument '$1'" >&2; exit 2;;
  esac
done

say() { printf '%s\n' "$*"; }
die() { printf 'build.sh: %s\n' "$*" >&2; exit 1; }
for tool in docker git; do command -v "$tool" >/dev/null 2>&1 || die "$tool is not installed"; done
docker compose version >/dev/null 2>&1 || die "the docker compose plugin is not installed (Docker Compose v2 is required)"

# 1. the platform commit
PLATFORM_SHA="$(git -C "$ROOT" rev-parse --short=12 HEAD)" || die "$ROOT is not a git checkout"
if [ -n "$(git -C "$ROOT" status --porcelain --untracked-files=no)" ]; then
  [ "$ALLOW_DIRTY" = 1 ] || die "the platform checkout has uncommitted changes to tracked files; commit or stash them, or pass --allow-dirty (the images are then tagged ${PLATFORM_SHA}-dirty)"
  PLATFORM_SHA="${PLATFORM_SHA}-dirty"
fi

# 2. the modules, at the pinned commits
mkdir -p "$MODULES"
say "== fetching the modules at the commits of tools/modules.lock"
bash "$ROOT/tools/fetch-modules.sh" --lock "$ROOT/tools/modules.lock" "$MODULES"
pin() { tr -d '\r' < "$ROOT/tools/modules.lock" | awk -v r="$1" '/^[[:space:]]*#/ || NF==0 {next} $1==r {print substr($2,1,12)}'; }
M1_SHA="$(pin coldmail-verify)"; M2_SHA="$(pin coldmail-send-managed)"; M3_SHA="$(pin coldmail-send-byo)"
[ -n "$M1_SHA" ] && [ -n "$M2_SHA" ] && [ -n "$M3_SHA" ] || die "tools/modules.lock has no pin for one of the three modules"

# 3. build. docker compose reads the WHOLE file before it builds anything, and the file has required variables (`:?`) for the runtime: the build does not use them, so a placeholder is given for every
# variable of .env.example that is not already in the environment. (A build argument never comes from one of them.)
cd "$HERE"
while IFS= read -r name; do
  if [ -z "${!name:-}" ]; then
    case "$name" in
      EDGE_SUBNET) export "$name=192.0.2.0/24";;   # a network's subnet must read as one even when nothing is created from it
      BACKUP_DIR) export "$name=/var/backups/coldmail";;   # a volume source that is not a path would be read as the name of a volume the file does not declare
      *) export "$name=build-only";;
    esac
  fi
done < <(sed -n 's/^\([A-Z][A-Z0-9_]*\)=.*/\1/p' "$HERE/.env.example")
export DOCKER_BUILDKIT=1
BUILD_FLAGS=(--pull)
NOTE=""
if [ "${BUILD_NO_CACHE:-0}" = 1 ]; then BUILD_FLAGS+=(--no-cache); NOTE=" (no cache)"; fi
SERVICES=(platform m1 m2 m2-worker m3 m3-worker setup-m2 setup-m3)
say "== building: ${SERVICES[*]}${NOTE}"
docker compose --profile setup build "${BUILD_FLAGS[@]}" "${SERVICES[@]}"
say "== pulling the pinned third-party images (caddy, the psql client of the setup steps)"
docker compose --profile setup pull caddy setup-psql

# 4. tags
PROJECT="${COMPOSE_PROJECT_NAME:-coldmail}"   # the `name:` of docker-compose.yml; compose names a built image <project>-<service>
tag_one() {  # <service> <commit tag>
  local img="${PROJECT}-$1"
  docker image inspect "$img" >/dev/null 2>&1 || die "after the build there is no image $img (compose names a built image <project>-<service>)"
  docker tag "$img" "$img:$2"
}
tag_one platform "$PLATFORM_SHA"
tag_one m1 "$M1_SHA"
tag_one m2 "$M2_SHA"; tag_one m2-worker "$M2_SHA"; tag_one setup-m2 "$M2_SHA"
tag_one m3 "$M3_SHA"; tag_one m3-worker "$M3_SHA"; tag_one setup-m3 "$M3_SHA"
# the two setup steps that run an image built above under their own service names
docker tag "${PROJECT}-platform" "${PROJECT}-setup-platform"
docker tag "${PROJECT}-platform" "${PROJECT}-setup-platform:$PLATFORM_SHA"
docker tag "${PROJECT}-m1" "${PROJECT}-setup-m1"
docker tag "${PROJECT}-m1" "${PROJECT}-setup-m1:$M1_SHA"

# 5. what was built
INFO="$HERE/.build/build-info.txt"
{
  echo "platform  $PLATFORM_SHA"
  echo "verify    $M1_SHA"
  echo "send-managed $M2_SHA"
  echo "send-byo  $M3_SHA"
  for svc in platform m1 m2 m2-worker m3 m3-worker setup-m2 setup-m3; do
    printf '%s  %s  %s\n' "$svc" "${PROJECT}-$svc" "$(docker image inspect -f '{{.Id}}' "${PROJECT}-$svc")"
  done
} > "$INFO"
say "== built. Commits and image ids are in deploy/.build/build-info.txt:"
sed 's/^/   /' "$INFO"
say "next: bash deploy/init-secrets.sh (first start) or docker compose up -d --no-build --wait (an upgrade)"
