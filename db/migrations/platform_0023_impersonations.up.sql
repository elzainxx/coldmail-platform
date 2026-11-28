-- platform_0023_impersonations.up.sql — Phase 7, chunk C7: an administrator may VIEW AS a user, read-only, for a bounded time (Docs/phase-7-spec.md, decision 12).
--
-- WHAT THIS IS. One table, platform.impersonations: one row per time an admin looked at the platform as a user. The row is what the user API's middleware asks, on every request that carries the header
-- X-Impersonation: is this row the caller's own, still open, not past its end by the DATABASE'S clock, and is the target still an active user who is no admin. Nothing in Go judges time: the end of the
-- window is `expires_at`, written as now() + the dial in SQL, and every comparison is `expires_at > now()` in a statement of the database.
--
--   1. the table            admin, user, reason, started_at, expires_at, ended_at, ended_by ('admin' | 'expired' | 'replaced'), requests (how many requests carried its header and were admitted). 'replaced' is RESERVED: no code path writes it
--                           today (a second start while one is open is refused, not a replacement); it is in the vocabulary so a later rule needs no migration.
--   2. one open per admin   a UNIQUE partial index (admin_id WHERE ended_at IS NULL): an admin can hold one open impersonation. An open row past its end still holds the slot until it is closed; the store closes it first.
--   3. what the database refuses on INSERT   (trigger impersonations_guard_insert, SECURITY DEFINER like the other callers of platform.require_active_admin): a disabled admin (the same refusal as the audit log,
--                           23514 admin_is_active), a target who is an admin (impersonation_target_is_not_an_admin), a target who is not active (impersonation_target_is_active) and a row that is born closed or with a
--                           count (impersonation_starts_open). The CHECKs add: not the system user, not oneself, a non-blank reason, an end after the start and no later than 24 hours after it (a wall against a runaway dial).
--   4. what it refuses on UPDATE   (trigger impersonations_guard_update): a closed row never changes again; the identity columns (id, admin, user, reason, start, end) never change; the counter only goes up and only
--                           while the row is inside its window; a row is closed 'expired' only once its end has passed (and then at its end instant: ended_at = expires_at), 'admin' or 'replaced' only inside the window and
--                           at the database's now(). Every comparison with time is the database's clock, so a Go process with a wrong clock can neither extend nor cut a window.
--   5. DELETE and TRUNCATE are refused for every role (the table is a record: platform.reject_mutation).
--   6. platform.impersonation_close_expired(admin)   SECURITY DEFINER: closes every open row whose end has passed (one admin's, or every admin's when NULL) with ended_by = 'expired' AND writes its
--                           `impersonation.end` row in platform.admin_audit, in the same statement's transaction per row, so every expired row ends with EXACTLY ONE end row whatever closed it (the admin's next call, a request
--                           with the stale header, or the periodic sweep) and two closers at once cannot write two (FOR UPDATE SKIP LOCKED, and a closed row is immutable). An admin who has been DISABLED cannot be named in the audit log
--                           (admin_is_active), so that row is skipped and counted, left open and unusable (the middleware refuses a disabled admin before it reads the row); it is the owner's to close by hand.
--   7. privileges           platform_app: SELECT, INSERT, and UPDATE of (ended_at, ended_by, requests) only; platform_admin: SELECT.
--
-- NULL TRAP (CLAUDE.md rule 13): every CHECK below is over NOT NULL columns or says IS NULL / IS DISTINCT FROM / COALESCE for the nullable ones (ended_at, ended_by).
-- Created AS platform_owner (see platform_0002).

SET LOCAL ROLE platform_owner;

CREATE TABLE platform.impersonations (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    admin_id   uuid        NOT NULL,
    user_id    uuid        NOT NULL,
    reason     text        NOT NULL,
    started_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    ended_at   timestamptz,
    ended_by   text,
    requests   integer     NOT NULL DEFAULT 0,
    CONSTRAINT impersonations_admin_fk FOREIGN KEY (admin_id) REFERENCES platform.admins (id) ON DELETE RESTRICT,
    CONSTRAINT impersonations_user_fk FOREIGN KEY (user_id) REFERENCES public.users (id) ON DELETE RESTRICT,
    CONSTRAINT impersonations_reason_not_blank CHECK (btrim(reason) <> ''),
    CONSTRAINT impersonations_not_the_system_user CHECK (user_id <> '00000000-0000-0000-0000-000000000000'::uuid),
    CONSTRAINT impersonations_not_oneself CHECK (user_id <> admin_id),
    CONSTRAINT impersonations_expires_after_start CHECK (expires_at > started_at),
    CONSTRAINT impersonations_window_is_bounded CHECK (expires_at <= started_at + interval '24 hours'),
    CONSTRAINT impersonations_ended_by_vocabulary CHECK (ended_by IS NULL OR ended_by IN ('admin', 'expired', 'replaced')),
    CONSTRAINT impersonations_end_is_a_pair CHECK ((ended_at IS NULL) = (ended_by IS NULL)),
    CONSTRAINT impersonations_ended_after_start CHECK (ended_at IS NULL OR ended_at >= started_at),
    CONSTRAINT impersonations_expired_ends_at_expiry CHECK (ended_by IS DISTINCT FROM 'expired' OR ended_at IS NOT DISTINCT FROM expires_at),
    CONSTRAINT impersonations_admin_ends_inside_the_window CHECK (ended_by IS DISTINCT FROM 'admin' OR COALESCE(ended_at < expires_at, false)),
    CONSTRAINT impersonations_requests_not_negative CHECK (requests >= 0)
);
-- one open impersonation per admin
CREATE UNIQUE INDEX impersonations_one_open_per_admin ON platform.impersonations (admin_id) WHERE ended_at IS NULL;
CREATE INDEX impersonations_admin_idx ON platform.impersonations (admin_id, started_at DESC);
CREATE INDEX impersonations_user_idx ON platform.impersonations (user_id, started_at DESC);
COMMENT ON TABLE platform.impersonations IS 'One row per time an administrator viewed the platform as a user, read-only (Phase 7, decision 12). Open while ended_at IS NULL; the window ends at expires_at, judged by the database clock only. A closed row never changes; nothing is deleted. The audit log holds impersonation.start and impersonation.end rows for every one.';
COMMENT ON COLUMN platform.impersonations.requests IS 'How many requests carried the row''s header and were admitted by the user API: one per request, counted by the same statement that checks the row (a write that the API then refuses as read-only is counted too: it is what the window was asked).';
COMMENT ON COLUMN platform.impersonations.ended_by IS 'admin: the admin ended it inside the window; expired: its end passed and the platform closed it (ended_at = expires_at); replaced: RESERVED, never written today.';

-- ── what the database refuses on INSERT ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
-- SECURITY DEFINER: it calls platform.require_active_admin (no role may execute that directly) and row-locks public.users (FOR SHARE: a concurrent deactivation of the target waits for this transaction, so "active when the
-- row was written" cannot be raced).
CREATE FUNCTION platform.impersonations_guard_insert() RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
DECLARE
    v_active boolean;
BEGIN
    PERFORM platform.require_active_admin(NEW.admin_id, 'platform.impersonations.admin_id');
    IF NEW.ended_at IS NOT NULL OR NEW.ended_by IS NOT NULL OR NEW.requests <> 0 THEN
        RAISE EXCEPTION 'platform.impersonations: a row starts open, with no end and no request counted'
            USING ERRCODE = '23514', CONSTRAINT = 'impersonation_starts_open';
    END IF;
    IF EXISTS (SELECT 1 FROM platform.admins WHERE id = NEW.user_id) THEN
        RAISE EXCEPTION 'platform.impersonations: the target is an administrator, who cannot be viewed as'
            USING ERRCODE = '23514', CONSTRAINT = 'impersonation_target_is_not_an_admin';
    END IF;
    SELECT is_active INTO v_active FROM public.users WHERE id = NEW.user_id FOR SHARE;
    -- not found: the foreign key refuses an unknown user (23503), as it always does; found and not active: refused here
    IF FOUND AND NOT v_active THEN
        RAISE EXCEPTION 'platform.impersonations: the target is not an active user'
            USING ERRCODE = '23514', CONSTRAINT = 'impersonation_target_is_active';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.impersonations_guard_insert() IS 'SECURITY DEFINER (owner platform_owner): a disabled admin, an admin as the target, an inactive target and a row that is not born open are refused (23514, the constraint names are in the function).';
REVOKE ALL ON FUNCTION platform.impersonations_guard_insert() FROM PUBLIC;
CREATE TRIGGER impersonations_guard_insert BEFORE INSERT ON platform.impersonations FOR EACH ROW EXECUTE FUNCTION platform.impersonations_guard_insert();

-- ── what it refuses on UPDATE ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
-- No SECURITY DEFINER: it reads only OLD, NEW and the clock. 23001 (restrict_violation) is the code of platform.reject_mutation for an immutable thing; 23514 for a rule about the clock.
CREATE FUNCTION platform.impersonations_guard_update() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    IF OLD.ended_at IS NOT NULL THEN
        RAISE EXCEPTION 'platform.impersonations: a closed row never changes (it is a record)'
            USING ERRCODE = '23001', CONSTRAINT = 'impersonation_closed_is_immutable';
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id OR NEW.admin_id IS DISTINCT FROM OLD.admin_id OR NEW.user_id IS DISTINCT FROM OLD.user_id
       OR NEW.reason IS DISTINCT FROM OLD.reason OR NEW.started_at IS DISTINCT FROM OLD.started_at OR NEW.expires_at IS DISTINCT FROM OLD.expires_at THEN
        RAISE EXCEPTION 'platform.impersonations: who, whom, why and when never change'
            USING ERRCODE = '23001', CONSTRAINT = 'impersonation_identity_is_immutable';
    END IF;
    IF NEW.requests < OLD.requests THEN
        RAISE EXCEPTION 'platform.impersonations: the count of requests only goes up'
            USING ERRCODE = '23514', CONSTRAINT = 'impersonation_requests_only_grow';
    END IF;
    IF NEW.ended_at IS NULL THEN
        -- an open row: only the counter may move, and only inside the window (a row past its end serves nothing more)
        IF NEW.requests IS DISTINCT FROM OLD.requests AND OLD.expires_at <= now() THEN
            RAISE EXCEPTION 'platform.impersonations: a row past its end serves no more requests'
                USING ERRCODE = '23514', CONSTRAINT = 'impersonation_expired_serves_nothing';
        END IF;
        RETURN NEW;
    END IF;
    -- closing an open row
    IF NEW.ended_by = 'expired' AND OLD.expires_at > now() THEN
        RAISE EXCEPTION 'platform.impersonations: a row is closed as expired only once its end has passed'
            USING ERRCODE = '23514', CONSTRAINT = 'impersonation_expired_only_after_expiry';
    END IF;
    IF NEW.ended_by IS DISTINCT FROM 'expired' AND OLD.expires_at <= now() THEN
        RAISE EXCEPTION 'platform.impersonations: a row past its end is closed as expired, not as ended by the admin'
            USING ERRCODE = '23514', CONSTRAINT = 'impersonation_ends_inside_the_window';
    END IF;
    IF NEW.ended_by IS DISTINCT FROM 'expired' AND NEW.ended_at IS DISTINCT FROM now() THEN
        RAISE EXCEPTION 'platform.impersonations: a row is ended at the database clock''s now(), not at a time a caller names'
            USING ERRCODE = '23514', CONSTRAINT = 'impersonation_ended_by_the_database_clock';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.impersonations_guard_update() IS 'A closed row is immutable; identity columns never change; the counter only grows inside the window; a row is closed expired only after its end (at its end instant) and ended by admin only inside the window at now() (the database clock).';
REVOKE ALL ON FUNCTION platform.impersonations_guard_update() FROM PUBLIC;
CREATE TRIGGER impersonations_guard_update BEFORE UPDATE ON platform.impersonations FOR EACH ROW EXECUTE FUNCTION platform.impersonations_guard_update();

-- a record: nothing is deleted or truncated, by any role
CREATE TRIGGER impersonations_no_delete BEFORE DELETE ON platform.impersonations FOR EACH ROW EXECUTE FUNCTION platform.reject_mutation();
CREATE TRIGGER impersonations_no_truncate BEFORE TRUNCATE ON platform.impersonations FOR EACH STATEMENT EXECUTE FUNCTION platform.reject_mutation();

-- ── every expired row ends with exactly one end row in the audit log ────────────────────────────────────────────────────────────────────────────────────────────
-- Called by the admin store (lazily, before it decides anything about an admin's impersonation, and when a request carries the header of an expired one) and by the periodic sweep (p_admin NULL). Idempotent: a
-- closed row is not selected again, a row another closer holds is skipped (SKIP LOCKED) and met at the next call. Per row, in a sub-transaction: the close and its audit row stand or fall together.
CREATE FUNCTION platform.impersonation_close_expired(p_admin uuid) RETURNS TABLE (closed integer, skipped integer)
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
DECLARE
    r record;
    v_constraint text;
BEGIN
    closed := 0;
    skipped := 0;
    FOR r IN
        SELECT i.id, i.admin_id, i.user_id, i.requests, i.expires_at
        FROM platform.impersonations i
        WHERE i.ended_at IS NULL AND i.expires_at <= now() AND (p_admin IS NULL OR i.admin_id = p_admin)
        ORDER BY i.expires_at, i.id
        FOR UPDATE OF i SKIP LOCKED
    LOOP
        BEGIN
            UPDATE platform.impersonations SET ended_at = r.expires_at, ended_by = 'expired' WHERE id = r.id AND ended_at IS NULL;
            INSERT INTO platform.admin_audit (admin_id, entry_type, action, target_type, target_id, target_user_id, reason, details)
            VALUES (r.admin_id, 'action', 'impersonation.end', 'impersonation', r.id::text, r.user_id, 'impersonation expired',
                    jsonb_build_object('impersonation_id', r.id, 'requests', r.requests, 'ended_by', 'expired'));
            closed := closed + 1;
        EXCEPTION WHEN check_violation THEN
            GET STACKED DIAGNOSTICS v_constraint = CONSTRAINT_NAME;
            IF v_constraint IS DISTINCT FROM 'admin_is_active' THEN
                RAISE;   -- anything but "the admin has been disabled" is a fault, not a row to skip
            END IF;
            skipped := skipped + 1;
        END;
    END LOOP;
    RETURN NEXT;
END
$fn$;
COMMENT ON FUNCTION platform.impersonation_close_expired(uuid) IS 'SECURITY DEFINER (owner platform_owner): closes every open impersonation whose end has passed (one admin''s, or all when NULL) with ended_by expired and writes its impersonation.end audit row, per row in one sub-transaction. Returns how many it closed and how many it skipped (a disabled admin cannot be named in the audit log).';
REVOKE ALL ON FUNCTION platform.impersonation_close_expired(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform.impersonation_close_expired(uuid) TO platform_app;

-- ── privileges ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
-- platform_app inserts a row and may update exactly the three columns that close it and count it; nothing is deleted. platform_admin (break-glass) reads.
GRANT SELECT, INSERT ON platform.impersonations TO platform_app;
GRANT UPDATE (ended_at, ended_by, requests) ON platform.impersonations TO platform_app;
GRANT SELECT ON platform.impersonations TO platform_admin;

INSERT INTO platform.schema_migrations (version) VALUES ('0023');
