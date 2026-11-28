-- platform_0023_impersonations.down.sql — undo platform_0023: the table of impersonations, its two trigger functions and the closing function go.
-- REFUSES (55000) while the table holds a row: it is the record of which administrator viewed the platform as which user and for how long, and the audit log's impersonation.start / impersonation.end rows point at
-- its ids; dropping it would erase half of that record. (Rehearsal on an empty database or a deploy that failed before any impersonation; the migrator refuses `down` unless PLATFORM_MIGRATE_ALLOW_DOWN=true.)
-- The audit log itself is append-only and keeps every row it has.
SET LOCAL ROLE platform_owner;

DO $$
DECLARE
    n bigint;
BEGIN
    SELECT count(*) INTO n FROM platform.impersonations;
    IF n > 0 THEN
        RAISE EXCEPTION 'platform_0023 down: % impersonation(s) are on record; dropping the table would erase the record of an administrator viewing as a user', n USING ERRCODE = '55000';
    END IF;
END
$$;

DROP FUNCTION platform.impersonation_close_expired(uuid);
DROP TABLE platform.impersonations;          -- its triggers, indexes and constraints go with it
DROP FUNCTION platform.impersonations_guard_update();
DROP FUNCTION platform.impersonations_guard_insert();

DELETE FROM platform.schema_migrations WHERE version = '0023';
