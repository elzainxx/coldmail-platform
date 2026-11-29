-- platform_0025_switches.down.sql — undo platform_0025: the two functions, the two tables (their triggers, indexes and constraints go with them) and the two trigger functions go.
-- REFUSES (55000) while a switch is ENGAGED (dropping the table would lift a panic that the modules still hold) and while platform.switch_events holds a row (it is the record of who engaged and released which switch, and
-- of what each module held before it was halted; the audit log's `switch.engage` and `switch.release` rows point at the same moments). A clean database or a deploy that failed before anyone threw a switch goes down;
-- the migrator refuses `down` unless PLATFORM_MIGRATE_ALLOW_DOWN=true. The audit log itself is append-only and keeps every row it has. A module's dial that the platform pushed stays where it is: the owner puts it back
-- by hand (module 1: PUT /v1/admin/config/frontdoor_mode; modules 2 and 3: PUT /v1/admin/config/dispatch_mode).
SET LOCAL ROLE platform_owner;

DO $$
DECLARE
    n bigint;
BEGIN
    SELECT count(*) INTO n FROM platform.switches WHERE engaged;
    IF n > 0 THEN
        RAISE EXCEPTION 'platform_0025 down: % switch(es) are engaged; release them first, or the modules stay halted with nothing in the platform that says so', n USING ERRCODE = '55000';
    END IF;
    SELECT count(*) INTO n FROM platform.switch_events;
    IF n > 0 THEN
        RAISE EXCEPTION 'platform_0025 down: % row(s) of the switch history are on record; dropping the table would erase who engaged and released which switch', n USING ERRCODE = '55000';
    END IF;
END
$$;

DROP FUNCTION platform.switch_prior_set(text, jsonb);
DROP FUNCTION platform.switch_set(uuid, text, boolean, text);
DROP TABLE platform.switch_events;
DROP TABLE platform.switches;                      -- its triggers and constraints go with it
DROP FUNCTION platform.switches_record_event();
DROP FUNCTION platform.switches_guard_update();

DELETE FROM platform.schema_migrations WHERE version = '0025';
