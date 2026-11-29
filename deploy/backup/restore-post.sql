-- restore-post.sql — the LAST third of the restore transaction (restore-pre.sql, the data, this file). It puts back what restore-pre.sql set aside, and then reads the result.
--
--   1. looks for users without a login: public.users.auth_user_id points at the provider's auth.users, which a logical restore into a new project does not bring back (Docs/backup-restore.md, "Logins").
--   2. adds every foreign key back, VALIDATED: the server scans the restored rows against it, so a row that points at nothing fails the whole restore here. The one key that points into the provider's schema auth
--      is added NOT VALID when logins are missing (it still guards every new row; it is validated by restore.sh --validate-logins once the logins exist).
--   3. switches the user triggers on again.
-- The last line it prints is the sentinel restore.sh looks for: a stream that was cut short never reaches it.
\set ON_ERROR_STOP on
SET LOCAL search_path = pg_catalog;

SELECT (count(*) > 0) AS has_missing_logins, count(*) AS missing_logins
  FROM public.users u
 WHERE u.auth_user_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM auth.users a WHERE a.id = u.auth_user_id) \gset

-- every key that does not point into the provider's schema: validated
SELECT format('ALTER TABLE %s ADD CONSTRAINT %I %s', tbl, name, def) FROM restore_fks WHERE refschema <> 'auth' ORDER BY tbl, name \gexec

-- the key into auth.users: validated when every login is there, NOT VALID when some are missing
\if :has_missing_logins
  SELECT format('ALTER TABLE %s ADD CONSTRAINT %I %s NOT VALID', tbl, name, regexp_replace(def, ' NOT VALID$', '')) FROM restore_fks WHERE refschema = 'auth' ORDER BY tbl, name \gexec
\else
  SELECT format('ALTER TABLE %s ADD CONSTRAINT %I %s', tbl, name, def) FROM restore_fks WHERE refschema = 'auth' ORDER BY tbl, name \gexec
\endif

SELECT format('ALTER TABLE %I.%I ENABLE TRIGGER USER', sch, tbl) FROM restore_tables WHERE NOT ispart ORDER BY sch, tbl \gexec

SELECT 'restore.missing_logins' || chr(9) || :'missing_logins';
SELECT 'restore.foreign_keys' || chr(9) || count(*)::text FROM restore_fks;
SELECT 'restore.sentinel' || chr(9) || 'reached';
