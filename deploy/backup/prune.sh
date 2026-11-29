#!/usr/bin/env bash
# prune.sh — the retention policy of the backups: keep the newest backup of each of the last N days and of each of the last M weeks, ALWAYS keep the newest few, delete the rest.
#
#   prune.sh --dir DIR [--prefix coldmail] [--daily 14] [--weekly 8] [--min-keep 3] [--incomplete-hours 48] [--dry-run]
#   prune.sh --remote remote:path ...        the same policy on the off-host copy (rclone lsf to list, rclone deletefile to delete)
#   prune.sh --plan-only --list FILE [--now STAMP] ...   print the plan for the file names in FILE (one per line) and delete nothing: how the selftest runs it
#
# THE UNIT IS A SET: <prefix>-<UTC stamp>.dump.age (or .gpg), .manifest.json and .sha256. A set is COMPLETE when all three are there (dump.sh writes the checksum file last). The policy, in this order:
#   1. the newest --min-keep COMPLETE sets are kept, whatever else the policy says (default 3; never less than 1: a prune that can delete the newest backup is refused)
#   2. the newest set of each of the most recent --daily distinct UTC days that have a complete set is kept (default 14)
#   3. the newest set of each of the most recent --weekly distinct ISO weeks that have a complete set is kept (default 8)
#   4. every other complete set is deleted
#   5. an INCOMPLETE set (a run that died half way) is deleted only when it is older than --incomplete-hours (default 48), is not among the newest --min-keep sets of any kind, and at least one complete set
#      exists; otherwise it is kept and reported
# It touches ONLY files whose names are exactly <prefix>-<stamp>.(dump.age|dump.gpg|manifest.json|sha256), never a directory, never a marker (last_success ...), never a file of another name.
# A set dated in the future (more than a day ahead of --now: the host's clock is wrong) stops the run with exit 4 and deletes nothing.
#
# Output: one line per set (`KEEP name reasons`, `DELETE name`, `KEEP name incomplete: ...`) and a last line `prune: ...` with the totals (dump.sh logs that line).
# Exit status: 0 done (or planned); 1 usage error; 2 the directory or the remote cannot be read; 3 a delete failed; 4 the clock check refused; 5 the plan broke its own rule (a bug: nothing was deleted).
set -u -o pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh"

usage() { sed -n '2,/^set -u/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//' >&2; exit 1; }
DIR=""; REMOTE=""; LIST=""; PREFIX="coldmail"; DAILY=14; WEEKLY=8; MINKEEP=3; INC_H=48; NOW=""; DRY=0; PLAN_ONLY=0
while [ $# -gt 0 ]; do
  case "$1" in
    --dir)              [ $# -ge 2 ] || usage; DIR="$2"; shift 2;;
    --remote)           [ $# -ge 2 ] || usage; REMOTE="$2"; shift 2;;
    --list)             [ $# -ge 2 ] || usage; LIST="$2"; shift 2;;
    --prefix)           [ $# -ge 2 ] || usage; PREFIX="$2"; shift 2;;
    --daily)            [ $# -ge 2 ] || usage; DAILY="$2"; shift 2;;
    --weekly)           [ $# -ge 2 ] || usage; WEEKLY="$2"; shift 2;;
    --min-keep)         [ $# -ge 2 ] || usage; MINKEEP="$2"; shift 2;;
    --incomplete-hours) [ $# -ge 2 ] || usage; INC_H="$2"; shift 2;;
    --now)              [ $# -ge 2 ] || usage; NOW="$2"; shift 2;;
    --dry-run)          DRY=1; shift;;
    --plan-only)        PLAN_ONLY=1; shift;;
    -h|--help)          usage;;
    *) echo "prune: unknown argument '$1'" >&2; usage;;
  esac
done
bk_valid_prefix "$PREFIX" || { echo "prune: --prefix must be lower-case letters, digits and hyphens, starting with a letter" >&2; exit 1; }
for v in "$DAILY" "$WEEKLY" "$MINKEEP" "$INC_H"; do case "$v" in ''|*[!0-9]*) echo "prune: --daily, --weekly, --min-keep and --incomplete-hours must be whole numbers" >&2; exit 1;; esac; done
[ "$MINKEEP" -ge 1 ] || { echo "prune: --min-keep must be at least 1 (a prune that may delete the newest backup is refused)" >&2; exit 1; }
n_src=0; [ -n "$DIR" ] && n_src=$((n_src+1)); [ -n "$REMOTE" ] && n_src=$((n_src+1)); [ -n "$LIST" ] && n_src=$((n_src+1))
[ "$n_src" -eq 1 ] || { echo "prune: give exactly one of --dir, --remote and --list" >&2; exit 1; }
if [ -n "$LIST" ] && [ "$PLAN_ONLY" != 1 ]; then echo "prune: --list is only for --plan-only (it names files nobody can delete)" >&2; exit 1; fi
[ -z "$NOW" ] && NOW="$(bk_stamp)"
bk_valid_stamp "$NOW" || { echo "prune: --now must be a UTC stamp like 20261129T031700Z" >&2; exit 1; }
NOW_EPOCH="$(bk_epoch "$NOW")" || { echo "prune: --now is not a real instant" >&2; exit 1; }

# ── the names ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
NAMES="$(mktemp)" || exit 2; trap 'rm -f "$NAMES"' EXIT
if [ -n "$LIST" ]; then
  [ -r "$LIST" ] || { echo "prune: cannot read $LIST" >&2; exit 2; }
  tr -d '\r' < "$LIST" > "$NAMES"
elif [ -n "$DIR" ]; then
  [ -d "$DIR" ] || { echo "prune: $DIR is not a directory" >&2; exit 2; }
  ( cd "$DIR" && ls -1A ) > "$NAMES" 2>/dev/null || { echo "prune: cannot list $DIR" >&2; exit 2; }
else
  bk_tool RCLONE_C RCLONE rclone; bk_need_cmd "${RCLONE_C[0]}"
  "${RCLONE_C[@]}" lsf --files-only "$REMOTE" > "$NAMES" 2>/dev/null || { echo "prune: cannot list the remote" >&2; exit 2; }
fi

declare -A MASK=()      # stamp -> bit mask of the parts present: 1 dump, 2 manifest, 4 checksum
declare -A SUFF=()      # stamp -> the dump's suffix (age or gpg)
re="^${PREFIX}-(${BK_STAMP_RE})\\.(dump\\.(age|gpg)|manifest\\.json|sha256)$"
while IFS= read -r f; do
  if [[ "$f" =~ $re ]]; then
    st="${BASH_REMATCH[1]}"; part="${BASH_REMATCH[2]}"
    bk_epoch "$st" >/dev/null || continue            # a stamp that is not a real instant is not ours
    case "$part" in
      dump.age|dump.gpg) MASK[$st]=$(( ${MASK[$st]:-0} | 1 )); SUFF[$st]="${part#dump.}";;
      manifest.json)     MASK[$st]=$(( ${MASK[$st]:-0} | 2 ));;
      sha256)            MASK[$st]=$(( ${MASK[$st]:-0} | 4 ));;
    esac
  fi
done < "$NAMES"

mapfile -t STAMPS < <(printf '%s\n' "${!MASK[@]}" | grep . | LC_ALL=C sort -r)
nsets="${#STAMPS[@]}"
if [ "$nsets" -eq 0 ]; then echo "prune: 0 sets found${DIR:+ in $DIR}${REMOTE:+ at the remote}: nothing to do (if this is not a new installation, check --dir and --prefix)"; exit 0; fi

# the clock check: a set from the future means the policy cannot be trusted
newest_epoch="$(bk_epoch "${STAMPS[0]}")"
if [ "$newest_epoch" -gt $(( NOW_EPOCH + 86400 )) ]; then echo "prune: REFUSED — the newest set (${STAMPS[0]}) is dated more than a day after now ($NOW): the clock is wrong; nothing was deleted" >&2; exit 4; fi

# ── the plan ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
declare -A WHY=()       # stamp -> reasons it is kept
declare -A DAYSEEN=() WEEKSEEN=()
ncomplete=0; kept_complete=0; ndays=0; nweeks=0
for st in "${STAMPS[@]}"; do
  [ "${MASK[$st]}" = 7 ] || continue
  ncomplete=$((ncomplete+1))
  day="${st:0:8}"; week="$(date -u -d "${st:0:4}-${st:4:2}-${st:6:2}" +%G-W%V)"
  why=""
  [ "$ncomplete" -le "$MINKEEP" ] && why="newest"
  if [ -z "${DAYSEEN[$day]:-}" ]; then
    DAYSEEN[$day]=1
    if [ "$ndays" -lt "$DAILY" ]; then ndays=$((ndays+1)); why="${why:+$why,}daily"; fi
  fi
  if [ -z "${WEEKSEEN[$week]:-}" ]; then
    WEEKSEEN[$week]=1
    if [ "$nweeks" -lt "$WEEKLY" ]; then nweeks=$((nweeks+1)); why="${why:+$why,}weekly($week)"; fi
  fi
  [ -n "$why" ] && { WHY[$st]="$why"; kept_complete=$((kept_complete+1)); }
done
declare -A VERDICT=()   # stamp -> keep | delete
nkeep=0; ndel=0; ninc=0
rank=0
for st in "${STAMPS[@]}"; do
  rank=$((rank+1))
  m="${MASK[$st]}"
  if [ "$m" = 7 ]; then
    if [ -n "${WHY[$st]:-}" ]; then VERDICT[$st]=keep; nkeep=$((nkeep+1)); echo "KEEP $PREFIX-$st ${WHY[$st]}"
    else VERDICT[$st]=delete; ndel=$((ndel+1)); echo "DELETE $PREFIX-$st"; fi
  else
    ninc=$((ninc+1))
    age_h=$(( (NOW_EPOCH - $(bk_epoch "$st")) / 3600 ))
    if [ "$ncomplete" -ge 1 ] && [ "$rank" -gt "$MINKEEP" ] && [ "$age_h" -ge "$INC_H" ]; then VERDICT[$st]=delete; ndel=$((ndel+1)); echo "DELETE $PREFIX-$st incomplete (parts $m of 7), ${age_h}h old"
    else VERDICT[$st]=keep; nkeep=$((nkeep+1)); echo "KEEP $PREFIX-$st incomplete: parts $m of 7, ${age_h}h old (kept: newer than ${INC_H}h, among the newest ${MINKEEP}, or no complete set exists)"; fi
  fi
done

# the plan's own rule: the newest MINKEEP complete sets are all kept (the first section proves it holds, even if a later edit of the loop above breaks it)
chk=0
for st in "${STAMPS[@]}"; do
  [ "${MASK[$st]}" = 7 ] || continue
  chk=$((chk+1)); [ "$chk" -le "$MINKEEP" ] || break
  if [ "${VERDICT[$st]}" != keep ]; then echo "prune: BUG — the plan would delete $PREFIX-$st, one of the newest $MINKEEP complete sets; nothing was deleted" >&2; exit 5; fi
done

summary="prune: $nsets set(s) found ($ncomplete complete, $ninc incomplete): keep $nkeep, delete $ndel (daily $DAILY, weekly $WEEKLY, always the newest $MINKEEP)"
if [ "$PLAN_ONLY" = 1 ]; then echo "$summary — plan only, nothing deleted"; exit 0; fi
if [ "$DRY" = 1 ]; then echo "$summary — dry run, nothing deleted"; exit 0; fi
if [ "$ndel" -eq 0 ]; then echo "$summary"; exit 0; fi

# ── the deletion ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
rc=0
for st in "${STAMPS[@]}"; do
  [ "${VERDICT[$st]}" = delete ] || continue
  for part in "dump.${SUFF[$st]:-age}" manifest.json sha256; do
    f="$PREFIX-$st.$part"
    grep -qxF -- "$f" "$NAMES" || continue
    if [ -n "$DIR" ]; then rm -f -- "$DIR/$f" || { echo "prune: could not delete $f" >&2; rc=3; }
    else "${RCLONE_C[@]}" deletefile "$REMOTE/$f" >/dev/null 2>&1 || { echo "prune: could not delete $f at the remote" >&2; rc=3; }; fi
  done
  # a gpg and an age dump of one stamp cannot both exist, but delete the other suffix if the listing has it (it would otherwise be orphaned)
  for alt in dump.age dump.gpg; do
    f="$PREFIX-$st.$alt"; [ "$alt" = "dump.${SUFF[$st]:-age}" ] && continue
    grep -qxF -- "$f" "$NAMES" || continue
    if [ -n "$DIR" ]; then rm -f -- "$DIR/$f" || rc=3; else "${RCLONE_C[@]}" deletefile "$REMOTE/$f" >/dev/null 2>&1 || rc=3; fi
  done
done
echo "$summary"
exit "$rc"
