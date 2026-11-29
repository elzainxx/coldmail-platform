-- manifest.sql — the FACTS about a platform database, one per line as `key<TAB>value`. Run by psql with -X -A -t (unaligned, tuples only), inside the transaction whose snapshot the dump uses (dump.sh) and
-- against the restored database (restore.sh): the two outputs of one database state are byte for byte equal, and verify-manifest.sh compares them.
--
-- WHAT A FACT IS. A key that starts with `eq.` must be equal after a restore: a row count of every table the dump covers, a SHA-256 over the rows of the tables that carry money, identity and
-- consent, the sum of the balances per module, the number of jobs per status, and the migration level of each schema. A key that starts with `info.` is only printed (the server version, the time). A key
-- that starts with `part.` names a partition and its bounds, so that a restore can create the partitions the dump holds data for.
--
-- WHAT IT NEVER HOLDS: no address, no name, no credential, no user id. A hash of a table cannot be read back into rows, and the counts and sums are numbers.
--
-- HOW THE HASH IS MADE. The text of each row (`t::text`, in UTC and ISO dates so that no session setting changes it), the rows sorted by that text in the C collation (so that no collation changes the order),
-- joined with a line feed, then SHA-256. It reads every row of those tables once. It needs SELECT on the tables, which the migrating role has through its membership of the owner roles (Docs/backup-restore.md).
--
-- A table that is not there (an older level of the schema) simply has no fact: the restore compares the sets of keys too, so a missing key is a difference, never a silent pass.

SET LOCAL TimeZone = 'UTC';
SET LOCAL DateStyle = 'ISO, MDY';
SET LOCAL IntervalStyle = 'postgres';
SET LOCAL extra_float_digits = 1;
SET LOCAL bytea_output = 'hex';
SET LOCAL statement_timeout = 0;

SELECT f.k || chr(9) || f.v
FROM (
  -- the row count of every table the dump covers (a partitioned table counts once, through its parent)
  SELECT 'eq.count.' || n.nspname || '.' || c.relname AS k,
         (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text AS v
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition
     AND (n.nspname IN ('platform', 'verify', 'send_managed', 'send_byo') OR (n.nspname = 'public' AND c.relname IN ('users', 'job_items')))
  UNION ALL
  -- a SHA-256 over the rows of the tables that carry money, identity and consent
  SELECT 'eq.hash.' || h.tbl,
         (xpath('/row/h/text()', query_to_xml(format($q$SELECT encode(sha256(convert_to(coalesce(string_agg(t::text, E'\n' ORDER BY t::text COLLATE "C"), ''), 'UTF8')), 'hex') AS h FROM %s t$q$, h.tbl), false, true, '')))[1]::text
    FROM (VALUES ('platform.ledger'), ('platform.balances'), ('platform.reserves'), ('platform.m3_entitlements'), ('platform.suppressions'), ('platform.admins'),
                 ('platform.unit_costs'), ('platform.jobs'), ('platform.job_results'), ('public.users')) AS h(tbl)
   WHERE to_regclass(h.tbl) IS NOT NULL
  UNION ALL
  -- the balances, summed per module
  SELECT 'eq.sum.platform.balances.' || b.module_id || '.available', sum(b.available)::text FROM platform.balances b GROUP BY b.module_id
  UNION ALL
  SELECT 'eq.sum.platform.balances.' || b.module_id || '.reserved', sum(b.reserved)::text FROM platform.balances b GROUP BY b.module_id
  UNION ALL
  -- the ledger's extent
  SELECT 'eq.ledger.rows', count(*)::text FROM platform.ledger
  UNION ALL
  SELECT 'eq.ledger.max_id', coalesce(max(id), 0)::text FROM platform.ledger
  UNION ALL
  -- jobs per status (the jobs in flight are the ones that are not in a final status)
  SELECT 'eq.jobs.' || j.status, count(*)::text FROM platform.jobs j GROUP BY j.status
  UNION ALL
  -- the migration level of every schema that keeps a tracking table
  SELECT 'eq.migration.' || m.sch || '.count',
         (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.schema_migrations', m.sch), false, true, '')))[1]::text
    FROM (VALUES ('platform'), ('verify'), ('send_managed'), ('send_byo')) AS m(sch)
   WHERE to_regclass(m.sch || '.schema_migrations') IS NOT NULL
  UNION ALL
  SELECT 'eq.migration.' || m.sch || '.max',
         coalesce((xpath('/row/c/text()', query_to_xml(format('SELECT max(version) AS c FROM %I.schema_migrations', m.sch), false, true, '')))[1]::text, '')
    FROM (VALUES ('platform'), ('verify'), ('send_managed'), ('send_byo')) AS m(sch)
   WHERE to_regclass(m.sch || '.schema_migrations') IS NOT NULL
  UNION ALL
  -- the partitions of the covered tables and their bounds (information for the restore, not compared)
  SELECT 'part.' || n.nspname || '.' || c.relname,
         pn.nspname || '.' || pc.relname || ' ' || pg_get_expr(c.relpartbound, c.oid)
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    JOIN pg_inherits i ON i.inhrelid = c.oid
    JOIN pg_class pc ON pc.oid = i.inhparent
    JOIN pg_namespace pn ON pn.oid = pc.relnamespace
   WHERE c.relispartition AND n.nspname IN ('platform', 'verify', 'send_managed', 'send_byo')
  UNION ALL
  SELECT 'info.server_version', current_setting('server_version')
  UNION ALL
  SELECT 'info.snapshot_time', to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
) f
WHERE f.v IS NOT NULL
ORDER BY f.k COLLATE "C";
