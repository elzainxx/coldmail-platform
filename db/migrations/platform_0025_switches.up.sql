-- platform_0025_switches.up.sql — Phase 8, chunk B1: the panic switch and the per-module kill switches (Docs/phase-8-spec.md; Docs/admin-api.md, "Panic switch and kill switches").
--
-- WHAT THIS IS. Four switches, as four rows that exist for ever: `panic` (halts new work in every module) and `kill_m1`, `kill_m2`, `kill_m3` (halt one module). An ENGAGED switch makes the platform stop feeding the
-- module (the job engine submits and starts nothing for it; a confirm or a resume of one of its jobs is refused) and has the module's own dial pushed to the value that stops it claiming new work (module 1: frontdoor_mode
-- accept_and_defer; modules 2 and 3: dispatch_mode accept_and_defer), while whatever is already in flight finishes and is reported once. The switches survive every restart because they are rows.
--
--   1. platform.switches        one row per switch (the primary key is the name, and a CHECK allows only the four, so no row can be added or renamed), whether it is engaged, the administrator who last changed it, the reason
--                               they gave, when (the database's clock), and, on a kill_m* row, `prior`: the value the platform found in that module's dial before it pushed the halt, so that a release puts it back
--                               (a small closed object: {"value": a word of the module's own vocabulary, "source": env | override | none}; the panic row never holds one, because a module is halted by either of two switches and its prior is
--                               the module's, not the switch's). A switch is never deleted or truncated (a missing row would read as "not engaged"): the triggers refuse every role, the owner and the superuser too.
--   2. platform.switch_events   the append-only history of the four: an `engage` or `release` (with the administrator and the reason) and the platform's own bookkeeping of a module's prior (`prior_set`, `prior_clear`). It has NO
--                               writer of its own: a trigger on platform.switches writes every row, in the statement that changed the switch, so a change that leaves no trail cannot happen.
--   3. platform.switch_set(admin, name, engaged, reason)   SECURITY DEFINER: the ONLY way an administrator's engage or release is written. It refuses a caller who is not an ACTIVE administrator (the admin row is locked FOR SHARE, so a
--                               concurrent deactivation waits: the same refusal as platform.admin_grant), an unknown switch, and a repeat (engaging an engaged switch, releasing a disengaged one: the caller maps both to a conflict and no
--                               second row is written). The admin store calls it in the SAME transaction as the audit row (`switch.engage` / `switch.release`).
--   4. platform.switch_prior_set(name, prior)   SECURITY DEFINER: the ONLY way a module's prior is recorded or cleared. It acts for no administrator (the reconcile loop of the leader calls it: nobody is signed in), touches only the
--                               `prior` column of a kill_m* row, records a prior only when the row has none yet and clears one only when there is one (it says whether it changed anything). The admin who engaged the switch is on the
--                               switch row and in the audit log; this function only remembers what the module held.
--
-- PRIVILEGES. platform_app and platform_admin: SELECT on both tables and nothing else (an UPDATE, an INSERT, a DELETE or a TRUNCATE is refused by privilege, and by the triggers below to everybody who has one); EXECUTE of the two
-- functions: platform_app only (REVOKE ALL FROM PUBLIC first). Nobody but the two functions writes platform.switches, and nobody but the trigger writes platform.switch_events (scripts/check-switch-writers.sh holds the Go side to it).
--
-- NULL TRAP (CLAUDE.md rule 13): every CHECK below is over NOT NULL columns or says IS NULL / IS NOT NULL / COALESCE for the nullable ones (reason, changed_by, prior, admin_id).
-- Created AS platform_owner (see platform_0002).

SET LOCAL ROLE platform_owner;

-- ── 1. the switches ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
CREATE TABLE platform.switches (
    name       text        PRIMARY KEY,
    engaged    boolean     NOT NULL,
    reason     text,
    changed_by uuid,
    changed_at timestamptz NOT NULL DEFAULT now(),
    prior      jsonb,
    CONSTRAINT switches_changed_by_fk FOREIGN KEY (changed_by) REFERENCES platform.admins (id) ON DELETE RESTRICT,
    CONSTRAINT switches_name_vocabulary CHECK (name IN ('panic', 'kill_m1', 'kill_m2', 'kill_m3')),
    -- a reason is what the administrator wrote: 3 to 500 characters, trimmed (the Go side cleans it; the database holds the same line)
    CONSTRAINT switches_reason_shape CHECK (reason IS NULL OR (reason = btrim(reason) AND char_length(reason) BETWEEN 3 AND 500)),
    -- an engaged switch says who and why; a row nobody ever touched is disengaged and says nothing
    CONSTRAINT switches_engaged_names_who_and_why CHECK (NOT engaged OR (changed_by IS NOT NULL AND reason IS NOT NULL)),
    CONSTRAINT switches_untouched_is_disengaged CHECK (changed_by IS NOT NULL OR (NOT engaged AND reason IS NULL)),
    -- the module's prior: only on a module's own row, a closed object in the vocabulary of that module's dial
    -- the CASE keeps `prior - 'value'` (which RAISES for a scalar or an array that is not an object) from being evaluated for anything but an object: SQL does not promise the order of the terms of an AND
    CONSTRAINT switches_prior_shape CHECK (prior IS NULL OR COALESCE(
        CASE WHEN jsonb_typeof(prior) = 'object' THEN
            name <> 'panic'
            AND (prior - 'value' - 'source') = '{}'::jsonb
            AND jsonb_typeof(prior -> 'value') = 'string'
            AND jsonb_typeof(prior -> 'source') = 'string'
            AND prior ->> 'source' IN ('env', 'override', 'none')
            AND ((name = 'kill_m1' AND prior ->> 'value' IN ('serving', 'accept_and_defer', 'reject'))
              OR (name IN ('kill_m2', 'kill_m3') AND prior ->> 'value' IN ('serving', 'accept_and_defer', 'refuse_new', 'stopped')))
        ELSE false END,
        false))
);
COMMENT ON TABLE platform.switches IS 'The panic switch and the three per-module kill switches (Phase 8, B1): four rows that exist for ever. Written only by platform.switch_set (an administrator engages or releases) and platform.switch_prior_set (the platform remembers what a module held before it was halted). Never deleted or truncated.';
COMMENT ON COLUMN platform.switches.prior IS 'On a kill_m* row: what the module''s own dial held before the platform pushed the halt ({"value","source"}), so that a release puts it back; NULL when the platform has pushed nothing. The panic row never holds one.';
COMMENT ON COLUMN platform.switches.changed_by IS 'The administrator who last engaged or released the switch; NULL for a row nobody ever touched.';

INSERT INTO platform.switches (name, engaged, changed_at) VALUES ('panic', false, now()), ('kill_m1', false, now()), ('kill_m2', false, now()), ('kill_m3', false, now());

-- ── 2. the history ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
CREATE TABLE platform.switch_events (
    id          bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    switch_name text        NOT NULL,
    event       text        NOT NULL,
    admin_id    uuid,
    reason      text,
    detail      jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT switch_events_switch_fk FOREIGN KEY (switch_name) REFERENCES platform.switches (name) ON DELETE RESTRICT,
    CONSTRAINT switch_events_admin_fk FOREIGN KEY (admin_id) REFERENCES platform.admins (id) ON DELETE RESTRICT,
    CONSTRAINT switch_events_event_vocabulary CHECK (event IN ('engage', 'release', 'prior_set', 'prior_clear')),
    -- an engage or a release names the administrator and the reason; the platform's own bookkeeping names neither
    CONSTRAINT switch_events_shape CHECK (
        (event IN ('engage', 'release') AND admin_id IS NOT NULL AND reason IS NOT NULL)
        OR (event IN ('prior_set', 'prior_clear') AND admin_id IS NULL AND reason IS NULL)),
    CONSTRAINT switch_events_detail_is_an_object CHECK (jsonb_typeof(detail) = 'object')
);
CREATE INDEX switch_events_switch_idx ON platform.switch_events (switch_name, id DESC);
COMMENT ON TABLE platform.switch_events IS 'Append-only history of the four switches (Phase 8, B1): every engage and release with the administrator and the reason, and the bookkeeping of a module''s prior. Written only by the trigger of platform.switches.';

CREATE TRIGGER switch_events_append_only BEFORE UPDATE OR DELETE ON platform.switch_events FOR EACH ROW EXECUTE FUNCTION platform.reject_mutation();
CREATE TRIGGER switch_events_no_truncate BEFORE TRUNCATE ON platform.switch_events FOR EACH STATEMENT EXECUTE FUNCTION platform.reject_mutation();
CREATE TRIGGER switches_no_delete BEFORE DELETE ON platform.switches FOR EACH ROW EXECUTE FUNCTION platform.reject_mutation();
CREATE TRIGGER switches_no_truncate BEFORE TRUNCATE ON platform.switches FOR EACH STATEMENT EXECUTE FUNCTION platform.reject_mutation();

-- ── what a change of a switch must look like ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
-- The name never changes. A change of `engaged` is a change of the administrator's: it names an active administrator, comes with a reason and a time that does not go backwards, and does not carry a change of the prior
-- (the two are two events). A change of the prior alone changes nothing else (the time and the administrator of the last engage or release stay). SECURITY DEFINER because it calls platform.require_active_admin.
CREATE FUNCTION platform.switches_guard_update() RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    IF NEW.name IS DISTINCT FROM OLD.name THEN
        RAISE EXCEPTION 'platform.switches: the name of a switch never changes'
            USING ERRCODE = '23001', CONSTRAINT = 'switches_name_never_changes';
    END IF;
    IF NEW.engaged IS DISTINCT FROM OLD.engaged THEN
        IF NEW.prior IS DISTINCT FROM OLD.prior THEN
            RAISE EXCEPTION 'platform.switches: a switch is engaged or released in one statement and its prior is recorded in another'
                USING ERRCODE = '23001', CONSTRAINT = 'switches_change_and_prior_are_two_events';
        END IF;
        IF NEW.changed_by IS NULL OR NEW.reason IS NULL OR NEW.changed_at < OLD.changed_at THEN
            RAISE EXCEPTION 'platform.switches: a change of a switch names the administrator, the reason and a time that does not go back'
                USING ERRCODE = '23514', CONSTRAINT = 'switches_change_is_attributed';
        END IF;
        PERFORM platform.require_active_admin(NEW.changed_by, 'platform.switches.changed_by');
    ELSIF NEW.reason IS DISTINCT FROM OLD.reason OR NEW.changed_by IS DISTINCT FROM OLD.changed_by OR NEW.changed_at IS DISTINCT FROM OLD.changed_at THEN
        RAISE EXCEPTION 'platform.switches: the administrator, the reason and the time of a switch change only with the switch'
            USING ERRCODE = '23001', CONSTRAINT = 'switches_attribution_changes_with_the_switch';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.switches_guard_update() IS 'SECURITY DEFINER (owner platform_owner): the name never changes; engaging or releasing names an active administrator and a reason and is not mixed with a change of the prior; a change of the prior alone leaves the rest as it was.';
REVOKE ALL ON FUNCTION platform.switches_guard_update() FROM PUBLIC;
CREATE TRIGGER switches_guard_update BEFORE UPDATE ON platform.switches FOR EACH ROW EXECUTE FUNCTION platform.switches_guard_update();

-- the one writer of the history: in the statement that changed the switch
CREATE FUNCTION platform.switches_record_event() RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    IF NEW.engaged IS DISTINCT FROM OLD.engaged THEN
        INSERT INTO platform.switch_events (switch_name, event, admin_id, reason, created_at)
        VALUES (NEW.name, CASE WHEN NEW.engaged THEN 'engage' ELSE 'release' END, NEW.changed_by, NEW.reason, NEW.changed_at);
    ELSIF NEW.prior IS DISTINCT FROM OLD.prior THEN
        INSERT INTO platform.switch_events (switch_name, event, detail)
        VALUES (NEW.name, CASE WHEN NEW.prior IS NULL THEN 'prior_clear' ELSE 'prior_set' END, jsonb_build_object('prior', COALESCE(NEW.prior, OLD.prior)));
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.switches_record_event() IS 'SECURITY DEFINER (owner platform_owner): writes the history row of every engage, release and change of a prior, in the statement that changed platform.switches. Nothing else writes platform.switch_events.';
REVOKE ALL ON FUNCTION platform.switches_record_event() FROM PUBLIC;
CREATE TRIGGER switches_record_event AFTER UPDATE ON platform.switches FOR EACH ROW EXECUTE FUNCTION platform.switches_record_event();

-- ── 3. the two writers ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
CREATE FUNCTION platform.switch_set(p_admin uuid, p_name text, p_engaged boolean, p_reason text) RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
DECLARE
    v_engaged boolean;
    v_changed timestamptz;
BEGIN
    -- the administrator is read FOR SHARE: a deactivation of them that is running waits for this transaction, so "active when it acted" cannot be raced
    PERFORM 1 FROM platform.admins a WHERE a.id = p_admin AND a.disabled_at IS NULL FOR SHARE;
    IF p_admin IS NULL OR NOT FOUND THEN
        RAISE EXCEPTION 'platform.switch_set: the actor is not an active administrator'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_is_active';
    END IF;
    SELECT s.engaged, s.changed_at INTO v_engaged, v_changed FROM platform.switches s WHERE s.name = p_name FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'platform.switch_set: no such switch'
            USING ERRCODE = 'P0002';
    END IF;
    IF v_engaged = p_engaged THEN
        RAISE EXCEPTION 'platform.switch_set: the switch is already %', CASE WHEN p_engaged THEN 'engaged' ELSE 'released' END
            USING ERRCODE = '23514', CONSTRAINT = CASE WHEN p_engaged THEN 'switch_already_engaged' ELSE 'switch_not_engaged' END;
    END IF;
    -- the time of the change is the clock at the moment the row is locked, never earlier than the last change: a transaction that began before the one it waited for must not write a time that goes back
    UPDATE platform.switches SET engaged = p_engaged, reason = p_reason, changed_by = p_admin, changed_at = GREATEST(clock_timestamp(), v_changed) WHERE name = p_name;
END
$fn$;
COMMENT ON FUNCTION platform.switch_set(uuid, text, boolean, text) IS 'SECURITY DEFINER (owner platform_owner): an ACTIVE administrator engages (true) or releases (false) a switch. Refuses an actor who is not an active administrator (23514 admin_is_active), an unknown switch (P0002) and a repeat (23514 switch_already_engaged / switch_not_engaged). The history row is written by the trigger; the caller writes the audit row in the same transaction.';
REVOKE ALL ON FUNCTION platform.switch_set(uuid, text, boolean, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform.switch_set(uuid, text, boolean, text) TO platform_app;

CREATE FUNCTION platform.switch_prior_set(p_name text, p_prior jsonb) RETURNS boolean
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    IF p_name IS NULL OR p_name NOT IN ('kill_m1', 'kill_m2', 'kill_m3') THEN
        RAISE EXCEPTION 'platform.switch_prior_set: only the row of a module holds a prior'
            USING ERRCODE = '23514', CONSTRAINT = 'switch_prior_is_a_modules';
    END IF;
    IF p_prior IS NULL THEN
        UPDATE platform.switches SET prior = NULL WHERE name = p_name AND prior IS NOT NULL;
    ELSE
        UPDATE platform.switches SET prior = p_prior WHERE name = p_name AND prior IS NULL;   -- a prior already recorded is the module's own and is never overwritten
    END IF;
    RETURN FOUND;
END
$fn$;
COMMENT ON FUNCTION platform.switch_prior_set(text, jsonb) IS 'SECURITY DEFINER (owner platform_owner): records the value a module''s dial held before the halt was pushed (only when none is recorded) or, with NULL, clears it (only when one is). Returns whether it changed anything. Acts for no administrator: the leader''s reconcile loop calls it.';
REVOKE ALL ON FUNCTION platform.switch_prior_set(text, jsonb) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform.switch_prior_set(text, jsonb) TO platform_app;

-- ── privileges ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
-- Read-only for both roles: the writers are the two functions above (and the trigger), which run as the owner.
GRANT SELECT ON platform.switches TO platform_app;
GRANT SELECT ON platform.switches TO platform_admin;
GRANT SELECT ON platform.switch_events TO platform_app;
GRANT SELECT ON platform.switch_events TO platform_admin;

INSERT INTO platform.schema_migrations (version) VALUES ('0025');
