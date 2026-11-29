-- restore-pre.sql — the FIRST third of the restore transaction. restore.sh feeds psql, in ONE transaction (psql --single-transaction): this file, then the data of the dump (pg_restore --data-only, as text), then
-- restore-post.sql. If anything fails the whole transaction is rolled back and the target is exactly as it was.
--
-- WHAT THIS PART DOES, in order, to the tables the dump covers (the schemas platform, verify, send_managed and send_byo, and public.users and public.job_items; never a schema_migrations table, which the install
-- steps wrote):
--   1. notes the foreign keys (the whole list, with the definition the server prints for each) and DROPS them, so that the data can be loaded in any order; restore-post.sql adds them back, validated: that
--      scan is the integrity check of the restored rows.
--   2. switches off the USER triggers of those tables (the ledger trigger that maintains the balances, the append-only guards, the job lifecycle guards): the dump holds balances, reserves and every row exactly
--      as they were, and a trigger that fired on the load would count them twice or refuse them. The server's own constraint triggers stay as they are.
--   3. empties the tables: the install steps seeded some (the module registry, the unit prices, the system user, the lifecycle table); the dump holds those rows as they are NOW, and replaces them.
-- It needs the privileges the migrating role has through its membership of the schema owner roles (Docs/backup-restore.md); it needs no superuser.
\set ON_ERROR_STOP on
SET LOCAL lock_timeout = '60s';
SET LOCAL statement_timeout = 0;
SET LOCAL search_path = pg_catalog;

CREATE TEMP TABLE restore_tables ON COMMIT DROP AS
SELECT c.oid AS relid, n.nspname::text AS sch, c.relname::text AS tbl, c.relkind, c.relispartition AS ispart
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r', 'p')
   AND (n.nspname IN ('platform', 'verify', 'send_managed', 'send_byo') OR (n.nspname = 'public' AND c.relname IN ('users', 'job_items')))
   AND c.relname <> 'schema_migrations';

-- the foreign keys that touch those tables, on either side (a key on a partitioned table is noted once, through its parent: its children follow it)
CREATE TEMP TABLE restore_fks ON COMMIT DROP AS
SELECT con.oid AS conoid,
       format('%I.%I', ns.nspname, cl.relname) AS tbl,
       con.conname::text AS name,
       pg_get_constraintdef(con.oid) AS def,
       refns.nspname::text AS refschema
  FROM pg_constraint con
  JOIN pg_class cl ON cl.oid = con.conrelid
  JOIN pg_namespace ns ON ns.oid = cl.relnamespace
  JOIN pg_class rc ON rc.oid = con.confrelid
  JOIN pg_namespace refns ON refns.oid = rc.relnamespace
 WHERE con.contype = 'f' AND con.conparentid = 0
   AND (con.conrelid IN (SELECT relid FROM restore_tables) OR con.confrelid IN (SELECT relid FROM restore_tables));

-- nothing to restore into is an error, not a quiet success
SELECT count(*) AS n_tables FROM restore_tables \gset
SELECT (:n_tables < 10) AS too_few \gset
\if :too_few
  \echo restore-pre: FOUND FEWER THAN 10 TABLES in the schemas the dump covers (:n_tables): the install steps did not run on this database
  SELECT 1/0;
\endif
SELECT count(*) AS n_fks FROM restore_fks \gset

SELECT format('ALTER TABLE %s DROP CONSTRAINT %I', tbl, name) FROM restore_fks ORDER BY tbl, name \gexec

SELECT format('ALTER TABLE %I.%I DISABLE TRIGGER USER', sch, tbl) FROM restore_tables WHERE NOT ispart ORDER BY sch, tbl \gexec

SELECT 'TRUNCATE TABLE ' || string_agg(format('%I.%I', sch, tbl), ', ' ORDER BY sch, tbl) FROM restore_tables WHERE NOT ispart \gexec

\echo restore-pre: :n_tables tables emptied, :n_fks foreign keys set aside, user triggers off
