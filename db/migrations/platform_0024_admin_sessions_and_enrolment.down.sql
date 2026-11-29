-- platform_0024_admin_sessions_and_enrolment.down.sql — undo platform_0024: the three tables (their triggers, indexes and constraints go with them), the two writers of platform.admins and the six trigger functions go.
-- REFUSES (55000) while platform.admin_enrolment_codes or platform.admin_factors holds a row: they are the record of which administrator enrolled which authenticator, with whose code, and the audit log's rows point at
-- the administrators they name; dropping them would erase it. platform.admin_sessions is STATE, not record (a row says that a session counts until its end, and nothing points at it), so it does not hold the down back: it
-- goes with its table, and every administrator signs in again. (Rehearsal on an empty database or a deploy that failed before the first administrator was created; the migrator refuses `down` unless PLATFORM_MIGRATE_ALLOW_DOWN=true.)
-- The audit log itself is append-only and keeps every row it has. platform.admins is untouched: an administrator created through platform.admin_grant stays one.
SET LOCAL ROLE platform_owner;

DO $$
DECLARE
    n bigint;
BEGIN
    SELECT (SELECT count(*) FROM platform.admin_enrolment_codes) + (SELECT count(*) FROM platform.admin_factors) INTO n;
    IF n > 0 THEN
        RAISE EXCEPTION 'platform_0024 down: % row(s) of enrolment codes and factors are on record; dropping the tables would erase who enrolled which authenticator and with which code', n USING ERRCODE = '55000';
    END IF;
END
$$;

DROP FUNCTION platform.admin_deactivate(uuid, uuid);
DROP FUNCTION platform.admin_grant(uuid, uuid, text);
DROP TABLE platform.admin_sessions;            -- its triggers, indexes and constraints go with it
DROP TABLE platform.admin_factors;
DROP TABLE platform.admin_enrolment_codes;
DROP FUNCTION platform.admin_sessions_guard_update();
DROP FUNCTION platform.admin_sessions_guard_insert();
DROP FUNCTION platform.admin_factors_guard_update();
DROP FUNCTION platform.admin_factors_guard_insert();
DROP FUNCTION platform.admin_enrolment_codes_guard_update();
DROP FUNCTION platform.admin_enrolment_codes_guard_insert();

DELETE FROM platform.schema_migrations WHERE version = '0024';
