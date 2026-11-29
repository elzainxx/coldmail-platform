#!/usr/bin/env bash
# import-keys.sh — restores the key bundle export-keys.sh wrote into a (new, empty) secrets directory, and proves it restored exactly what was exported.
#
#   import-keys.sh --bundle FILE --to DIR [--list FILE] [--identity FILE | --passphrase-file FILE]
#
#   --bundle FILE      the encrypted bundle (from your off-host copy)
#   --to DIR           the secrets directory to fill: it must not exist or must be empty (a restore never overwrites a key that is there); it is created mode 700
#   --list FILE        the list of keys the installation needs (default keys.list beside this script): every REQUIRED name must be in the bundle
#   --identity FILE    the age private key (an identity file) that opens the bundle (or RESTORE_AGE_IDENTITY). It is read from where you put it for the restore and is never copied.
#   --passphrase-file  for a gpg bundle: the file holding the passphrase (or RESTORE_GPG_PASSPHRASE_FILE); BACKUP_ENCRYPTION=gpg says it is one
#
# WHAT IT CHECKS BEFORE IT WRITES A SINGLE KEY: the bundle decrypts (a wrong key or a damaged file stops here and nothing is written); the archive is flat and holds only plain files with plain names (no path, no
# link, no device: a bundle cannot write outside --to); every file is at most 4 KiB; KEYS-MANIFEST.txt is there and names every file, and every file's SHA-256 equals the one it names; every required name of the
# list is there. Only then are the files written, mode 600, into --to. It prints the names, never a value.
# Exit status: 0 done; 1 usage error; 2 a tool is missing; 3 the bundle did not decrypt; 4 the bundle is not what export-keys.sh writes (the reason is printed); 5 a required key is missing; 6 --to is not empty.
set -u -o pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh"
usage() { sed -n '2,/^set -u/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//' >&2; exit 1; }
BUNDLE=""; TO=""; LIST="$HERE/keys.list"
while [ $# -gt 0 ]; do
  case "$1" in
    --bundle) [ $# -ge 2 ] || usage; BUNDLE="$2"; shift 2;;
    --to) [ $# -ge 2 ] || usage; TO="$2"; shift 2;;
    --list) [ $# -ge 2 ] || usage; LIST="$2"; shift 2;;
    --identity) [ $# -ge 2 ] || usage; export RESTORE_AGE_IDENTITY="$2"; shift 2;;
    --passphrase-file) [ $# -ge 2 ] || usage; export RESTORE_GPG_PASSPHRASE_FILE="$2"; shift 2;;
    -h|--help) usage;;
    *) echo "import-keys: unknown argument '$1'" >&2; usage;;
  esac
done
[ -n "$BUNDLE" ] && [ -n "$TO" ] || usage
[ -r "$BUNDLE" ] || { echo "import-keys: cannot read the bundle $BUNDLE" >&2; exit 1; }
[ -r "$LIST" ] || { echo "import-keys: cannot read the list $LIST" >&2; exit 1; }
export BACKUP_ENCRYPTION="${BACKUP_ENCRYPTION:-age}"
case "$BACKUP_ENCRYPTION" in
  age) [ -n "${RESTORE_AGE_IDENTITY:-}" ] && [ -r "${RESTORE_AGE_IDENTITY}" ] || { echo "import-keys: give the age private key with --identity (or RESTORE_AGE_IDENTITY)" >&2; exit 1; }; bk_tool AGE_C AGE age; bk_need_cmd "${AGE_C[0]}";;
  gpg) [ -n "${RESTORE_GPG_PASSPHRASE_FILE:-}" ] && [ -r "${RESTORE_GPG_PASSPHRASE_FILE}" ] || { echo "import-keys: give the passphrase file with --passphrase-file (or RESTORE_GPG_PASSPHRASE_FILE)" >&2; exit 1; }; bk_tool GPG_C GPG gpg; bk_need_cmd "${GPG_C[0]}";;
  *) echo "import-keys: BACKUP_ENCRYPTION must be age or gpg" >&2; exit 1;;
esac
bk_need_cmd tar sha256sum awk mktemp
if [ -e "$TO" ]; then
  [ -d "$TO" ] || { echo "import-keys: $TO exists and is not a directory" >&2; exit 6; }
  [ -z "$(ls -A "$TO" 2>/dev/null)" ] || { echo "import-keys: REFUSED — $TO is not empty: a restore never overwrites a key that is already there (use a new directory)" >&2; exit 6; }
fi

umask 077
W="$(mktemp -d)" || exit 2; trap 'rm -rf "$W"' EXIT
bk_decrypt "$BUNDLE" > "$W/bundle.tar" 2> "$W/dec.err" || { echo "import-keys: the bundle did not decrypt (a wrong private key, a wrong passphrase or a damaged file); nothing was written: $(head -c 160 "$W/dec.err" | tr -c 'A-Za-z0-9 .,:;=_/()-' '?')" >&2; exit 3; }
[ -s "$W/bundle.tar" ] || { echo "import-keys: the decrypted bundle is empty" >&2; exit 3; }

# the archive's shape, read before anything is extracted
tar -tvf "$W/bundle.tar" > "$W/listing.txt" 2> "$W/tar.err" || { echo "import-keys: the decrypted bundle is not a tar archive: $(head -c 120 "$W/tar.err")" >&2; exit 4; }
tar -tf "$W/bundle.tar" | sed 's#^\./##' | grep -v '^$' | grep -vx '\.' > "$W/names.txt"
[ -s "$W/names.txt" ] || { echo "import-keys: the bundle holds no file" >&2; exit 4; }
if grep -qv '^-' "$W/listing.txt"; then
  # directory entries for . are tolerated (the archive is made from `.`); every other non-file entry is refused
  bad="$(awk '!/^-/ && !/^d.* \.\/?$/ {print}' "$W/listing.txt" | head -1)"
  [ -z "$bad" ] || { echo "import-keys: the bundle holds an entry that is not a plain file (a link, a device or a directory): refused" >&2; exit 4; }
fi
while IFS= read -r nm; do
  [[ "$nm" =~ ^([a-z0-9][a-z0-9._-]{0,63}|KEYS-MANIFEST\.txt)$ ]] || { echo "import-keys: the bundle holds a file with a name that is not a plain name: refused (nothing was written)" >&2; exit 4; }
done < "$W/names.txt"
[ "$(sort "$W/names.txt" | uniq -d | wc -l | tr -d ' ')" = 0 ] || { echo "import-keys: the bundle names one file twice: refused" >&2; exit 4; }
grep -qx 'KEYS-MANIFEST.txt' "$W/names.txt" || { echo "import-keys: the bundle has no KEYS-MANIFEST.txt: it was not made by export-keys.sh" >&2; exit 4; }

mkdir "$W/x" && tar -xf "$W/bundle.tar" -C "$W/x" --no-same-owner --no-same-permissions 2> "$W/untar.err" || { echo "import-keys: the archive could not be unpacked: $(head -c 120 "$W/untar.err")" >&2; exit 4; }
# every file is small, listed in the manifest, and equal to its hash; every file of the manifest is there
nfiles=0
while IFS= read -r nm; do
  [ "$nm" = KEYS-MANIFEST.txt ] && continue
  f="$W/x/$nm"
  [ -f "$f" ] && [ ! -L "$f" ] || { echo "import-keys: '$nm' is not a plain file: refused" >&2; exit 4; }
  [ "$(bk_file_size "$f")" -le 4096 ] || { echo "import-keys: '$nm' is larger than 4 KiB: a key is never that large: refused" >&2; exit 4; }
  line="$(grep -E "^$(printf '%s' "$nm" | sed 's/[.[\*^$]/\\&/g')\\|" "$W/x/KEYS-MANIFEST.txt" | head -1)"
  [ -n "$line" ] || { echo "import-keys: '$nm' is in the bundle but not in its KEYS-MANIFEST.txt: refused" >&2; exit 4; }
  want="$(printf '%s' "$line" | awk -F'|' '{print $4}')"; got="$(bk_sha256 "$f")"
  [ "$want" = "$got" ] || { echo "import-keys: the SHA-256 of '$nm' is not the one the manifest names: the bundle was altered or damaged: refused (nothing was written)" >&2; exit 4; }
  nfiles=$((nfiles+1))
done < "$W/names.txt"
while IFS='|' read -r nm _ _ _; do
  case "$nm" in ''|'#'*) continue;; esac
  grep -qx "$nm" "$W/names.txt" || { echo "import-keys: KEYS-MANIFEST.txt names '$nm' and the archive does not hold it: refused" >&2; exit 4; }
done < "$W/x/KEYS-MANIFEST.txt"
# the installation's required keys are all there
missing=0
while IFS='|' read -r name class required what; do
  case "$name" in ''|'#'*) continue;; esac
  if [ "$required" = yes ] && ! grep -qx "$name" "$W/names.txt"; then echo "import-keys: the bundle lacks the required key '$name' ($what)" >&2; missing=$((missing+1)); fi
done < <(tr -d '\r' < "$LIST")
[ "$missing" = 0 ] || { echo "import-keys: $missing required key(s) are not in the bundle: nothing was written" >&2; exit 5; }

# only now: write
mkdir -p "$TO" && chmod 700 "$TO" || { echo "import-keys: cannot create $TO" >&2; exit 6; }
while IFS= read -r nm; do
  [ "$nm" = KEYS-MANIFEST.txt ] && continue
  cp -- "$W/x/$nm" "$TO/$nm" && chmod 600 "$TO/$nm" || { echo "import-keys: cannot write $TO/$nm" >&2; exit 6; }
done < "$W/names.txt"
echo "import-keys: restored $nfiles key file(s) into $TO, each equal to the SHA-256 the bundle recorded:"
awk -F'|' '!/^#/ && NF >= 4 { printf "  %-30s %-14s %5d bytes\n", $1, $2, $3 }' "$W/x/KEYS-MANIFEST.txt"
echo "import-keys: next, give each file to the service that reads it (the master keys to the owner uid of module 2 and module 3's control, mode 400), then start the services and run the checks of Docs/backup-restore.md, step 8"
