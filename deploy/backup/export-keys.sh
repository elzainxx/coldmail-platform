#!/usr/bin/env bash
# export-keys.sh — writes the ONE encrypted bundle of the key material a restore needs (deploy/backup/keys.list), for you to copy OFF the host.
#
#   export-keys.sh --out FILE [--secrets-dir DIR] [--list FILE]
#
#   --out FILE         where the bundle is written (mode 600). It must NOT be inside the secrets directory. Copy it off the host, to two places that fail independently, and never keep the only copy here.
#   --secrets-dir DIR  the host's secrets directory (default $BACKUP_SECRETS_DIR)
#   --list FILE        the list of key files (default keys.list beside this script)
# Encryption is the one dump.sh uses: BACKUP_ENCRYPTION=age with BACKUP_AGE_RECIPIENT (a PUBLIC key; the private key is held offline by named people) or gpg with BACKUP_GPG_PASSPHRASE_FILE. Use a recipient
# list with at least TWO keys (BACKUP_AGE_RECIPIENT_FILE) so that one lost private key is not the loss of every backup.
#
# WHAT IS IN THE BUNDLE: every file of keys.list that exists, byte for byte, and KEYS-MANIFEST.txt (name, class, size and SHA-256 of each file, so that import-keys.sh can prove it restored what was exported).
# A REQUIRED key that is missing, empty or larger than 4 KiB stops the export (no bundle is written): a bundle without the pepper is worse than no bundle, because it looks like one.
# NOTHING IS PRINTED THAT IS A KEY: the names, sizes and classes only. At the end it prints the checklist that belongs with the bundle.
# Exit status: 0 done; 1 usage or configuration error; 2 a tool is missing; 3 a required key is missing or unusable; 4 the encryption or the write failed.
set -u -o pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib.sh"
usage() { sed -n '2,/^set -u/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//' >&2; exit 1; }
OUT=""; SECDIR="${BACKUP_SECRETS_DIR:-}"; LIST="$HERE/keys.list"
while [ $# -gt 0 ]; do
  case "$1" in
    --out) [ $# -ge 2 ] || usage; OUT="$2"; shift 2;;
    --secrets-dir) [ $# -ge 2 ] || usage; SECDIR="$2"; shift 2;;
    --list) [ $# -ge 2 ] || usage; LIST="$2"; shift 2;;
    -h|--help) usage;;
    *) echo "export-keys: unknown argument '$1'" >&2; usage;;
  esac
done
[ -n "$OUT" ] || usage
[ -n "$SECDIR" ] && [ -d "$SECDIR" ] || { echo "export-keys: the secrets directory is not set or is not a directory (--secrets-dir or BACKUP_SECRETS_DIR)" >&2; exit 1; }
[ -r "$LIST" ] || { echo "export-keys: cannot read the list $LIST" >&2; exit 1; }
reason="$(bk_enc_check 2>&1)" || { echo "export-keys: $reason" >&2; exit 1; }
bk_need_cmd tar sha256sum awk mktemp
case "${BACKUP_ENCRYPTION:-age}" in age) bk_tool AGE_C AGE age; bk_need_cmd "${AGE_C[0]}";; gpg) bk_tool GPG_C GPG gpg; bk_need_cmd "${GPG_C[0]}";; esac
# the bundle must not land beside the keys it was made from
SECABS="$(cd "$SECDIR" && pwd)"; OUTDIR="$(cd "$(dirname "$OUT")" 2>/dev/null && pwd)" || { echo "export-keys: the directory of --out does not exist" >&2; exit 1; }
case "$OUTDIR/" in "$SECABS"/*) echo "export-keys: --out is inside the secrets directory: write the bundle somewhere you will copy it from, not next to the keys" >&2; exit 1;; esac
[ ! -e "$OUT" ] || { echo "export-keys: $OUT already exists: a bundle is never overwritten (name a new one)" >&2; exit 1; }

umask 077
W="$(mktemp -d)" || exit 2; trap 'rm -rf "$W"' EXIT
mkdir "$W/b" || exit 2
: > "$W/KEYS-MANIFEST.txt"
echo "# the key bundle of a coldmail installation: name, class, bytes, sha256 (the values are in the files of this archive)" >> "$W/KEYS-MANIFEST.txt"
n=0; skipped=0
while IFS='|' read -r name class required what; do
  case "$name" in ''|'#'*) continue;; esac
  [[ "$name" =~ ^[a-z0-9][a-z0-9._-]{0,63}$ ]] || { echo "export-keys: the list names '$name', which is not a plain file name (lower-case letters, digits . _ -)" >&2; exit 1; }
  case "$class" in irrecoverable|painful) ;; *) echo "export-keys: the list gives $name the class '$class' (irrecoverable or painful)" >&2; exit 1;; esac
  case "$required" in yes|no) ;; *) echo "export-keys: the list gives $name the required flag '$required' (yes or no)" >&2; exit 1;; esac
  f="$SECABS/$name"
  if [ ! -f "$f" ] || [ ! -s "$f" ]; then
    if [ "$required" = yes ]; then echo "export-keys: REFUSED — the required key '$name' is not in $SECABS or is empty ($what): no bundle was written" >&2; exit 3; fi
    skipped=$((skipped+1)); continue
  fi
  sz="$(bk_file_size "$f")"
  [ "$sz" -le 4096 ] || { echo "export-keys: REFUSED — '$name' is $sz bytes: a key is never that large (is the list pointing at the wrong file?): no bundle was written" >&2; exit 3; }
  cp -- "$f" "$W/b/$name" || exit 2
  printf '%s|%s|%s|%s\n' "$name" "$class" "$sz" "$(bk_sha256 "$f")" >> "$W/KEYS-MANIFEST.txt"
  n=$((n+1))
done < <(tr -d '\r' < "$LIST")
[ "$n" -ge 1 ] || { echo "export-keys: the list holds no item (or none exists): the instrument matched nothing; no bundle was written" >&2; exit 3; }
cp "$W/KEYS-MANIFEST.txt" "$W/b/KEYS-MANIFEST.txt"
( cd "$W/b" && tar --format=ustar --owner=0 --group=0 --numeric-owner -cf - . ) > "$W/bundle.tar" 2> "$W/tar.err" || { echo "export-keys: tar failed: $(head -c 200 "$W/tar.err")" >&2; exit 4; }
bk_encrypt < "$W/bundle.tar" > "$W/bundle.enc" 2> "$W/enc.err" || { echo "export-keys: the encryption failed: $(head -c 200 "$W/enc.err" | tr -c 'A-Za-z0-9 .,:;=_/()-' '?')" >&2; exit 4; }
[ -s "$W/bundle.enc" ] || { echo "export-keys: the encrypted bundle is empty" >&2; exit 4; }
cp "$W/bundle.enc" "$OUT.partial" && chmod 600 "$OUT.partial" && mv "$OUT.partial" "$OUT" || { rm -f "$OUT.partial"; echo "export-keys: cannot write $OUT" >&2; exit 4; }

echo "export-keys: wrote $OUT ($(bk_file_size "$OUT") bytes, encrypted with ${BACKUP_ENCRYPTION:-age}); $n key file(s) inside, $skipped optional one(s) absent"
awk -F'|' '!/^#/ && NF >= 4 { printf "  %-30s %-14s %5d bytes\n", $1, $2, $3 }' "$W/KEYS-MANIFEST.txt"
cat <<'EOF'

CHECKLIST — keep this with the bundle, fill it in, and look at it every time a key is rotated or a person leaves:
  [ ] The bundle was copied OFF this host to two places that fail independently (for example the password manager of the company AND an offline disk in a safe).
        copy 1: ______________________   copy 2: ______________________
  [ ] The PRIVATE key that opens it is held offline by at least two named people (never on this host, never in the repository, never in a chat).
        holders: ______________________  ______________________
  [ ] The bundle was RESTORED, with import-keys.sh, on a machine that is not this one, and the restore drill (Docs/backup-restore.md) passed with it.
        last drill: ____-__-__   by: ______________________
  [ ] After the next key rotation: export a NEW bundle and keep the old one (the old backups need the old keys: Docs/backup-restore.md, "Keys and rotation").
EOF
