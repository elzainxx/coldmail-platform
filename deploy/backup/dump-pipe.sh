#!/usr/bin/env bash
# dump-pipe.sh — the one pipeline dump.sh runs INSIDE its psql session: pg_dump (the snapshot the session exported) | encrypt > the .partial file. Not for direct use.
#
# Why a separate script: dump.sh keeps one psql transaction open (SERIALIZABLE, READ ONLY, DEFERRABLE) so that the dump and the manifest facts see ONE snapshot, and psql runs this through `\!` while that
# transaction is open. psql's shell is `sh`, which has no pipefail, so the pipeline lives here, where both exit statuses are read and written to a file for dump.sh to check.
#
# Everything arrives in the environment (dump.sh writes the assignments in front of the command, values it has already checked):
#   BK_SNAPSHOT        the exported snapshot id (psql sets it with \setenv)
#   BK_OUT             the file to write (dump.sh gives it a .partial name and renames it only after every check)
#   BK_STATUS          the file this script writes its two exit statuses to: `<pg_dump> <encrypt>`
#   BK_ENCRYPTION      age or gpg;  BACKUP_AGE_RECIPIENT / BACKUP_AGE_RECIPIENT_FILE or BACKUP_GPG_PASSPHRASE_FILE as dump.sh was given them
#   BK_LIB             the path of lib.sh
# The tools are the ones on the PATH where psql runs: pg_dump, and age or gpg. The connection is psql's own (the libpq variables of its environment).
# Nothing is printed to standard output (a dump that went there would be mixed into psql's output); progress and errors go to standard error without a key or a passphrase in them.
set -u -o pipefail
: "${BK_SNAPSHOT:?}" "${BK_OUT:?}" "${BK_STATUS:?}" "${BK_LIB:?}"
. "$BK_LIB"
export BACKUP_ENCRYPTION="${BK_ENCRYPTION:-age}"
umask 077
dumpcmd=(pg_dump --format=custom --compress=6 --no-sync --snapshot="$BK_SNAPSHOT"
  -t 'platform.*' -t 'verify.*' -t 'send_managed.*' -t 'send_byo.*' -t public.users -t public.job_items
  --exclude-table-data='*.schema_migrations')
"${dumpcmd[@]}" 2> "${BK_OUT}.dumperr" | bk_encrypt > "$BK_OUT" 2> "${BK_OUT}.encerr"
st=("${PIPESTATUS[@]}")
echo "${st[0]:-1} ${st[1]:-1}" > "$BK_STATUS"
# the tools' own messages (a pg_dump warning, a missing table); never the dump itself
for f in "${BK_OUT}.dumperr" "${BK_OUT}.encerr"; do [ -s "$f" ] && sed 's/^/dump-pipe: /' "$f" >&2; rm -f "$f"; done
exit 0
