-- platform_0024_admin_sessions_and_enrolment.up.sql — Phase 8, chunks A2 and A3: an administrator's second factor is enrolled only with a one-time code, and an administrator's session counts
-- only when the PLATFORM itself verified that administrator's second factor (Docs/phase-8-spec.md, decisions 2 and 3; Docs/admin-api.md; Docs/session-api.md).
--
-- THE TWO HOLES THIS CLOSES. (A2) The web enrolled a first TOTP factor for ANY signed-in user, an administrator included: whoever knew an administrator's PASSWORD could enrol their own authenticator at the
-- login service, reach aal2 and be an administrator. (A3) The admin routes checked an aal2 token only; the token lives about an hour, so a signed-out administrator's token still worked until it expired.
--
-- WHAT THIS ADDS. Three tables and two functions; every rule that can be a database rule is one (the Go store is the first wall, these are the second).
--
--   1. platform.admin_enrolment_codes   one code at a time per administrator (a partial unique index), 128 bits generated and shown once by the caller and kept here only as the SHA-256 of its canonical form
--                                       (code_hash: 64 lower-case hexadecimal characters), valid until expires_at, used at most once (used_at) or replaced by a newer one (superseded_at), issued by an administrator or,
--                                       for the first administrator, by `platform-migrate create-first-admin` (issued_by NULL). An administrator never issues their own (CHECK). A row is born live and changes only by being
--                                       used (while it is live, at the database's now()) or superseded (at now()); nothing else about it ever changes, and nothing is deleted.
--   2. platform.admin_factors           the TOTP factors the PLATFORM enrolled for an administrator (not every factor the login service holds for the person): the factor's id at the login service, the code that
--                                       authorised it (the same administrator's: a composite foreign key), created_at, verified_at (set once, at now(), in the SAME transaction that used the code: a trigger demands the code's used_at
--                                       equals now()), removed_at (set when a new code is issued: the recovery path of a lost authenticator). At most one factor is verified and not removed per administrator (a partial unique index);
--                                       a factor is born unverified, for a live code of the same administrator, and only while the administrator has no registered factor.
--   3. platform.admin_sessions          a row exists ONLY when the platform verified the administrator's second factor in that login-service session (POST /session/mfa/verify): the session_id claim of the aal2 token,
--                                       the administrator, created_at, verified_at (the last time the platform verified the factor in this session), expires_at (PLATFORM_ADMIN_SESSION_HOURS after verified_at) and revoked_at.
--                                       The database refuses a row for an administrator who has no registered, verified factor. Every admin route asks for a live row (not revoked, not past expires_at) in the same transaction as the
--                                       administrator check, so a signed-out administrator's token and a token whose session the platform never saw are refused at once. The key is (session_id, admin_id): the login service's session id
--                                       is unique, and the pair is what every check names.
--   4. platform.admin_grant(actor, user, display_name)   SECURITY DEFINER: makes an existing, active user an administrator (or switches a deactivated administrator on again), for an ACTIVE administrator acting.
--      platform.admin_deactivate(actor, admin)           SECURITY DEFINER: switches an administrator off (never oneself). They are the only writers of platform.admins besides `platform-migrate create-first-admin`: platform_app still holds
--                                                        SELECT and nothing else on that table.
--
-- PRIVILEGES. platform_app: SELECT and INSERT on the three tables, and UPDATE of exactly the columns a rule needs (the codes: used_at, superseded_at, so NEVER code_hash; the factors: verified_at, removed_at; the sessions: verified_at,
-- expires_at, revoked_at); EXECUTE of the two functions. platform_admin (the break-glass role): SELECT of the three, like every table of the schema. Nobody deletes or truncates any of them (the same refusal as the audit log, for the owner too).
--
-- NULL TRAP (CLAUDE.md rule 13): every CHECK below is over NOT NULL columns or says IS NULL / IS NOT NULL / IS DISTINCT FROM for the nullable ones.
-- Created AS platform_owner (see platform_0002).

SET LOCAL ROLE platform_owner;

-- ── 1. the enrolment codes ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
CREATE TABLE platform.admin_enrolment_codes (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    admin_id      uuid        NOT NULL,
    code_hash     text        NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    used_at       timestamptz,
    superseded_at timestamptz,
    issued_by     uuid,
    CONSTRAINT admin_enrolment_codes_admin_fk FOREIGN KEY (admin_id) REFERENCES platform.admins (id) ON DELETE RESTRICT,
    CONSTRAINT admin_enrolment_codes_issuer_fk FOREIGN KEY (issued_by) REFERENCES platform.admins (id) ON DELETE RESTRICT,
    CONSTRAINT admin_enrolment_codes_id_admin_key UNIQUE (id, admin_id),
    CONSTRAINT admin_enrolment_codes_hash_shape CHECK (code_hash ~ '^[0-9a-f]{64}$'),
    CONSTRAINT admin_enrolment_codes_window CHECK (expires_at > created_at AND expires_at <= created_at + interval '24 hours'),
    CONSTRAINT admin_enrolment_codes_not_self_issued CHECK (issued_by IS NULL OR issued_by <> admin_id),
    CONSTRAINT admin_enrolment_codes_one_end CHECK (used_at IS NULL OR superseded_at IS NULL)
);
-- one live code per administrator: an unused, unsuperseded code holds the slot (an expired one too, until the next code supersedes it)
CREATE UNIQUE INDEX admin_enrolment_codes_one_live ON platform.admin_enrolment_codes (admin_id) WHERE used_at IS NULL AND superseded_at IS NULL;
CREATE INDEX admin_enrolment_codes_admin_idx ON platform.admin_enrolment_codes (admin_id, created_at DESC);
COMMENT ON TABLE platform.admin_enrolment_codes IS 'One-time codes that let an administrator enrol their first authenticator (Phase 8, decision 3). 128 bits, shown once by the caller, kept only as the SHA-256 of the canonical form. One live code per administrator; used at most once; nothing is deleted.';
COMMENT ON COLUMN platform.admin_enrolment_codes.code_hash IS 'SHA-256 of the canonical code (32 lower-case hexadecimal characters), as 64 lower-case hexadecimal characters. The code itself is never stored, logged or audited. No role may UPDATE this column.';
COMMENT ON COLUMN platform.admin_enrolment_codes.issued_by IS 'The administrator who issued the code; NULL for the first administrator (platform-migrate create-first-admin, run by the operator). Never the administrator the code is for.';

-- a row is born live, for an active administrator, from an active issuer
CREATE FUNCTION platform.admin_enrolment_codes_guard_insert() RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    PERFORM platform.require_active_admin(NEW.admin_id, 'platform.admin_enrolment_codes.admin_id');
    PERFORM platform.require_active_admin(NEW.issued_by, 'platform.admin_enrolment_codes.issued_by');
    IF NEW.used_at IS NOT NULL OR NEW.superseded_at IS NOT NULL THEN
        RAISE EXCEPTION 'platform.admin_enrolment_codes: a code is born live, neither used nor superseded'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_enrolment_code_starts_live';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.admin_enrolment_codes_guard_insert() IS 'SECURITY DEFINER (owner platform_owner): a code is for an active administrator, issued by an active administrator (or by nobody, for the first), and is born neither used nor superseded.';
REVOKE ALL ON FUNCTION platform.admin_enrolment_codes_guard_insert() FROM PUBLIC;
CREATE TRIGGER admin_enrolment_codes_guard_insert BEFORE INSERT ON platform.admin_enrolment_codes FOR EACH ROW EXECUTE FUNCTION platform.admin_enrolment_codes_guard_insert();

-- a code is used while it is live, at the database's clock, or superseded at the database's clock; nothing else about it changes, and a closed one never changes again
CREATE FUNCTION platform.admin_enrolment_codes_guard_update() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    IF NEW.id IS DISTINCT FROM OLD.id OR NEW.admin_id IS DISTINCT FROM OLD.admin_id OR NEW.code_hash IS DISTINCT FROM OLD.code_hash
       OR NEW.created_at IS DISTINCT FROM OLD.created_at OR NEW.expires_at IS DISTINCT FROM OLD.expires_at OR NEW.issued_by IS DISTINCT FROM OLD.issued_by THEN
        RAISE EXCEPTION 'platform.admin_enrolment_codes: what a code is, for whom, from whom and until when never changes'
            USING ERRCODE = '23001', CONSTRAINT = 'admin_enrolment_code_identity_is_immutable';
    END IF;
    IF OLD.used_at IS NOT NULL OR OLD.superseded_at IS NOT NULL THEN
        RAISE EXCEPTION 'platform.admin_enrolment_codes: a used or superseded code never changes again (it is a record)'
            USING ERRCODE = '23001', CONSTRAINT = 'admin_enrolment_code_closed_is_immutable';
    END IF;
    IF NEW.used_at IS NOT NULL AND (NEW.used_at IS DISTINCT FROM now() OR OLD.expires_at <= now()) THEN
        RAISE EXCEPTION 'platform.admin_enrolment_codes: a code is used only while it is live, at the database clock''s now()'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_enrolment_code_used_while_live';
    END IF;
    IF NEW.superseded_at IS NOT NULL AND NEW.superseded_at IS DISTINCT FROM now() THEN
        RAISE EXCEPTION 'platform.admin_enrolment_codes: a code is superseded at the database clock''s now()'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_enrolment_code_superseded_at_now';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.admin_enrolment_codes_guard_update() IS 'A code changes only by being used (while live, at now()) or superseded (at now()); a closed code never changes again; its identity never changes.';
REVOKE ALL ON FUNCTION platform.admin_enrolment_codes_guard_update() FROM PUBLIC;
CREATE TRIGGER admin_enrolment_codes_guard_update BEFORE UPDATE ON platform.admin_enrolment_codes FOR EACH ROW EXECUTE FUNCTION platform.admin_enrolment_codes_guard_update();

CREATE TRIGGER admin_enrolment_codes_no_delete BEFORE DELETE ON platform.admin_enrolment_codes FOR EACH ROW EXECUTE FUNCTION platform.reject_mutation();
CREATE TRIGGER admin_enrolment_codes_no_truncate BEFORE TRUNCATE ON platform.admin_enrolment_codes FOR EACH STATEMENT EXECUTE FUNCTION platform.reject_mutation();

-- ── 2. the factors the platform enrolled ───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
CREATE TABLE platform.admin_factors (
    factor_id   uuid        PRIMARY KEY,
    admin_id    uuid        NOT NULL,
    code_id     uuid        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    verified_at timestamptz,
    removed_at  timestamptz,
    CONSTRAINT admin_factors_admin_fk FOREIGN KEY (admin_id) REFERENCES platform.admins (id) ON DELETE RESTRICT,
    CONSTRAINT admin_factors_code_fk FOREIGN KEY (code_id, admin_id) REFERENCES platform.admin_enrolment_codes (id, admin_id) ON DELETE RESTRICT,
    CONSTRAINT admin_factors_verified_after_created CHECK (verified_at IS NULL OR verified_at >= created_at),
    CONSTRAINT admin_factors_removed_after_created CHECK (removed_at IS NULL OR removed_at >= created_at)
);
-- at most one registered (verified, not removed) factor per administrator
CREATE UNIQUE INDEX admin_factors_one_registered ON platform.admin_factors (admin_id) WHERE verified_at IS NOT NULL AND removed_at IS NULL;
CREATE INDEX admin_factors_admin_idx ON platform.admin_factors (admin_id, created_at DESC);
COMMENT ON TABLE platform.admin_factors IS 'The TOTP factors the PLATFORM enrolled for an administrator (with a one-time code). Only a registered factor (verified, not removed) can open an administrator session. The code is consumed in the same transaction that verifies the factor; issuing a new code removes the registered factors.';
COMMENT ON COLUMN platform.admin_factors.factor_id IS 'The factor''s id at the login service (GoTrue). The platform never holds the secret.';

CREATE FUNCTION platform.admin_factors_guard_insert() RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
DECLARE
    v_one integer;
BEGIN
    PERFORM platform.require_active_admin(NEW.admin_id, 'platform.admin_factors.admin_id');
    IF NEW.verified_at IS NOT NULL OR NEW.removed_at IS NOT NULL THEN
        RAISE EXCEPTION 'platform.admin_factors: a factor is born unverified and not removed'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_factor_starts_unverified';
    END IF;
    IF EXISTS (SELECT 1 FROM platform.admin_factors f WHERE f.admin_id = NEW.admin_id AND f.verified_at IS NOT NULL AND f.removed_at IS NULL) THEN
        RAISE EXCEPTION 'platform.admin_factors: the administrator already has a registered factor (a new code removes it first)'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_has_a_factor';
    END IF;
    -- the code must be this administrator's, unused, not superseded and not expired; FOR SHARE so that a code issued over it at this moment waits for this transaction
    SELECT 1 INTO v_one FROM platform.admin_enrolment_codes c
     WHERE c.id = NEW.code_id AND c.admin_id = NEW.admin_id AND c.used_at IS NULL AND c.superseded_at IS NULL AND c.expires_at > now()
       FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'platform.admin_factors: a factor is enrolled only with a live enrolment code of the same administrator'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_factor_needs_a_live_code';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.admin_factors_guard_insert() IS 'SECURITY DEFINER (owner platform_owner): a factor is born unverified, for an active administrator with no registered factor, with a live code of that administrator.';
REVOKE ALL ON FUNCTION platform.admin_factors_guard_insert() FROM PUBLIC;
CREATE TRIGGER admin_factors_guard_insert BEFORE INSERT ON platform.admin_factors FOR EACH ROW EXECUTE FUNCTION platform.admin_factors_guard_insert();

CREATE FUNCTION platform.admin_factors_guard_update() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    IF NEW.factor_id IS DISTINCT FROM OLD.factor_id OR NEW.admin_id IS DISTINCT FROM OLD.admin_id OR NEW.code_id IS DISTINCT FROM OLD.code_id OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'platform.admin_factors: which factor, whose and enrolled with which code never change'
            USING ERRCODE = '23001', CONSTRAINT = 'admin_factor_identity_is_immutable';
    END IF;
    IF OLD.removed_at IS NOT NULL THEN
        RAISE EXCEPTION 'platform.admin_factors: a removed factor never changes again (it is a record)'
            USING ERRCODE = '23001', CONSTRAINT = 'admin_factor_removed_is_immutable';
    END IF;
    IF NEW.verified_at IS DISTINCT FROM OLD.verified_at THEN
        IF OLD.verified_at IS NOT NULL THEN
            RAISE EXCEPTION 'platform.admin_factors: a factor is verified once'
                USING ERRCODE = '23001', CONSTRAINT = 'admin_factor_verified_once';
        END IF;
        IF NEW.verified_at IS DISTINCT FROM now() OR NEW.removed_at IS NOT NULL THEN
            RAISE EXCEPTION 'platform.admin_factors: a factor is verified at the database clock''s now(), and not while it is being removed'
                USING ERRCODE = '23514', CONSTRAINT = 'admin_factor_verified_at_now';
        END IF;
        -- the code is consumed in the SAME transaction (its used_at is this transaction's now()): a factor never becomes registered while its code is still unused
        IF NOT EXISTS (SELECT 1 FROM platform.admin_enrolment_codes c WHERE c.id = NEW.code_id AND c.used_at = now()) THEN
            RAISE EXCEPTION 'platform.admin_factors: a factor is verified in the same transaction that uses its enrolment code'
                USING ERRCODE = '23514', CONSTRAINT = 'admin_factor_verified_with_its_code';
        END IF;
    END IF;
    IF NEW.removed_at IS NOT NULL AND NEW.removed_at IS DISTINCT FROM now() THEN
        RAISE EXCEPTION 'platform.admin_factors: a factor is removed at the database clock''s now()'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_factor_removed_at_now';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.admin_factors_guard_update() IS 'A factor is verified once, at now(), in the transaction that used its code; removed once, at now(); a removed factor never changes; its identity never changes.';
REVOKE ALL ON FUNCTION platform.admin_factors_guard_update() FROM PUBLIC;
CREATE TRIGGER admin_factors_guard_update BEFORE UPDATE ON platform.admin_factors FOR EACH ROW EXECUTE FUNCTION platform.admin_factors_guard_update();

CREATE TRIGGER admin_factors_no_delete BEFORE DELETE ON platform.admin_factors FOR EACH ROW EXECUTE FUNCTION platform.reject_mutation();
CREATE TRIGGER admin_factors_no_truncate BEFORE TRUNCATE ON platform.admin_factors FOR EACH STATEMENT EXECUTE FUNCTION platform.reject_mutation();

-- ── 3. the sessions the platform verified ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
CREATE TABLE platform.admin_sessions (
    session_id  uuid        NOT NULL,
    admin_id    uuid        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    verified_at timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    revoked_at  timestamptz,
    CONSTRAINT admin_sessions_pk PRIMARY KEY (session_id, admin_id),
    CONSTRAINT admin_sessions_admin_fk FOREIGN KEY (admin_id) REFERENCES platform.admins (id) ON DELETE RESTRICT,
    CONSTRAINT admin_sessions_window CHECK (expires_at > verified_at AND expires_at <= verified_at + interval '7 days'),
    CONSTRAINT admin_sessions_revoked_after_created CHECK (revoked_at IS NULL OR revoked_at >= created_at)
);
CREATE INDEX admin_sessions_live_idx ON platform.admin_sessions (admin_id) WHERE revoked_at IS NULL;
COMMENT ON TABLE platform.admin_sessions IS 'The login-service sessions in which the PLATFORM verified an administrator''s second factor (POST /session/mfa/verify). Every admin route needs a live row (not revoked, not past expires_at) for the token''s session_id, checked in the transaction of the administrator check. Logging out, a new enrolment code and deactivation revoke rows.';
COMMENT ON COLUMN platform.admin_sessions.session_id IS 'The session_id claim of the aal2 access token (the login service''s session; a refresh keeps it). Unique per session; the pair (session_id, admin_id) is what every check names.';

CREATE FUNCTION platform.admin_sessions_guard_insert() RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    PERFORM platform.require_active_admin(NEW.admin_id, 'platform.admin_sessions.admin_id');
    IF NEW.revoked_at IS NOT NULL THEN
        RAISE EXCEPTION 'platform.admin_sessions: a session row is born live'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_session_starts_live';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM platform.admin_factors f WHERE f.admin_id = NEW.admin_id AND f.verified_at IS NOT NULL AND f.removed_at IS NULL) THEN
        RAISE EXCEPTION 'platform.admin_sessions: a session counts only for an administrator with a registered, verified factor'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_session_needs_a_registered_factor';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.admin_sessions_guard_insert() IS 'SECURITY DEFINER (owner platform_owner): a session row is for an active administrator who has a registered, verified factor, and is born live.';
REVOKE ALL ON FUNCTION platform.admin_sessions_guard_insert() FROM PUBLIC;
CREATE TRIGGER admin_sessions_guard_insert BEFORE INSERT ON platform.admin_sessions FOR EACH ROW EXECUTE FUNCTION platform.admin_sessions_guard_insert();

-- Revoking is a plain UPDATE at now(). Bringing a revoked or expired row back to life, or moving its end, is a NEW verification of the second factor: verified_at moves to now() in the same update and a registered factor must exist.
CREATE FUNCTION platform.admin_sessions_guard_update() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $fn$
BEGIN
    IF NEW.session_id IS DISTINCT FROM OLD.session_id OR NEW.admin_id IS DISTINCT FROM OLD.admin_id OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'platform.admin_sessions: which session, whose and since when never change'
            USING ERRCODE = '23001', CONSTRAINT = 'admin_session_identity_is_immutable';
    END IF;
    IF NEW.verified_at IS DISTINCT FROM OLD.verified_at THEN
        IF NEW.verified_at IS DISTINCT FROM now() THEN
            RAISE EXCEPTION 'platform.admin_sessions: the second factor is verified at the database clock''s now()'
                USING ERRCODE = '23514', CONSTRAINT = 'admin_session_verified_at_now';
        END IF;
        IF NOT EXISTS (SELECT 1 FROM platform.admin_factors f WHERE f.admin_id = NEW.admin_id AND f.verified_at IS NOT NULL AND f.removed_at IS NULL) THEN
            RAISE EXCEPTION 'platform.admin_sessions: a session counts only for an administrator with a registered, verified factor'
                USING ERRCODE = '23514', CONSTRAINT = 'admin_session_needs_a_registered_factor';
        END IF;
    ELSIF NEW.expires_at IS DISTINCT FROM OLD.expires_at THEN
        RAISE EXCEPTION 'platform.admin_sessions: a session''s end moves only with a new verification of the second factor'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_session_end_needs_a_verification';
    END IF;
    IF OLD.revoked_at IS NOT NULL AND NEW.revoked_at IS DISTINCT FROM OLD.revoked_at THEN
        IF NEW.revoked_at IS NOT NULL OR NEW.verified_at IS DISTINCT FROM now() THEN
            RAISE EXCEPTION 'platform.admin_sessions: a revoked session is brought back only by a new verification of the second factor'
                USING ERRCODE = '23514', CONSTRAINT = 'admin_session_revoked_needs_a_verification';
        END IF;
    ELSIF OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL AND NEW.revoked_at IS DISTINCT FROM now() THEN
        RAISE EXCEPTION 'platform.admin_sessions: a session is revoked at the database clock''s now()'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_session_revoked_at_now';
    END IF;
    RETURN NEW;
END
$fn$;
COMMENT ON FUNCTION platform.admin_sessions_guard_update() IS 'A session is revoked at now(); it is brought back to life, or its end moved, only by a new verification (verified_at = now() with a registered factor); its identity never changes.';
REVOKE ALL ON FUNCTION platform.admin_sessions_guard_update() FROM PUBLIC;
CREATE TRIGGER admin_sessions_guard_update BEFORE UPDATE ON platform.admin_sessions FOR EACH ROW EXECUTE FUNCTION platform.admin_sessions_guard_update();

CREATE TRIGGER admin_sessions_no_delete BEFORE DELETE ON platform.admin_sessions FOR EACH ROW EXECUTE FUNCTION platform.reject_mutation();
CREATE TRIGGER admin_sessions_no_truncate BEFORE TRUNCATE ON platform.admin_sessions FOR EACH STATEMENT EXECUTE FUNCTION platform.reject_mutation();

-- ── 4. the two writers of platform.admins that the service may call ──────────────────────────────────────────────────────────────────────────────────────────────
-- Both take LOCK TABLE platform.admins IN SHARE ROW EXCLUSIVE MODE FIRST (the mode create-first-admin takes: two of them at once take turns), then judge the actor under the lock, so that an administrator who has been
-- switched off a moment ago cannot act and two administrators cannot switch each other off. They return what the caller needs to write the rest (the audit row, the codes) in the same transaction.
CREATE FUNCTION platform.admin_grant(p_actor uuid, p_user uuid, p_display_name text) RETURNS boolean
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
DECLARE
    v_disabled timestamptz;
    v_found    boolean;
BEGIN
    LOCK TABLE platform.admins IN SHARE ROW EXCLUSIVE MODE;
    IF NOT EXISTS (SELECT 1 FROM platform.admins a WHERE a.id = p_actor AND a.disabled_at IS NULL) THEN
        RAISE EXCEPTION 'platform.admin_grant: the actor is not an active administrator'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_is_active';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id = p_user AND u.is_active AND u.id <> '00000000-0000-0000-0000-000000000000'::uuid) THEN
        RAISE EXCEPTION 'platform.admin_grant: the user does not exist or is not active'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_grant_user_is_active';
    END IF;
    SELECT a.disabled_at INTO v_disabled FROM platform.admins a WHERE a.id = p_user;
    v_found := FOUND;
    IF v_found AND v_disabled IS NULL THEN
        RAISE EXCEPTION 'platform.admin_grant: the user is already an active administrator'
            USING ERRCODE = '23505', CONSTRAINT = 'admins_pkey';
    END IF;
    IF v_found THEN
        UPDATE platform.admins SET disabled_at = NULL, display_name = p_display_name WHERE id = p_user;
        RETURN true;
    END IF;
    INSERT INTO platform.admins (id, display_name) VALUES (p_user, p_display_name);
    RETURN false;
END
$fn$;
COMMENT ON FUNCTION platform.admin_grant(uuid, uuid, text) IS 'SECURITY DEFINER (owner platform_owner): an ACTIVE administrator makes an existing, active user an administrator (returns false) or switches a deactivated administrator on again (returns true). The caller removes the factors of a reactivated administrator and issues the code in the same transaction.';
REVOKE ALL ON FUNCTION platform.admin_grant(uuid, uuid, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform.admin_grant(uuid, uuid, text) TO platform_app;

CREATE FUNCTION platform.admin_deactivate(p_actor uuid, p_admin uuid) RETURNS void
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $fn$
DECLARE
    v_disabled timestamptz;
BEGIN
    LOCK TABLE platform.admins IN SHARE ROW EXCLUSIVE MODE;
    IF NOT EXISTS (SELECT 1 FROM platform.admins a WHERE a.id = p_actor AND a.disabled_at IS NULL) THEN
        RAISE EXCEPTION 'platform.admin_deactivate: the actor is not an active administrator'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_is_active';
    END IF;
    IF p_actor = p_admin THEN
        RAISE EXCEPTION 'platform.admin_deactivate: an administrator does not switch themselves off'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_deactivate_not_oneself';
    END IF;
    SELECT a.disabled_at INTO v_disabled FROM platform.admins a WHERE a.id = p_admin;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'platform.admin_deactivate: no such administrator'
            USING ERRCODE = 'P0002';
    END IF;
    IF v_disabled IS NOT NULL THEN
        RAISE EXCEPTION 'platform.admin_deactivate: the administrator is already inactive'
            USING ERRCODE = '23514', CONSTRAINT = 'admin_already_inactive';
    END IF;
    UPDATE platform.admins SET disabled_at = now() WHERE id = p_admin;
END
$fn$;
COMMENT ON FUNCTION platform.admin_deactivate(uuid, uuid) IS 'SECURITY DEFINER (owner platform_owner): an ACTIVE administrator switches another administrator off (never themselves; the actor stays active, so one active administrator always remains). The caller revokes the sessions in the same transaction.';
REVOKE ALL ON FUNCTION platform.admin_deactivate(uuid, uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform.admin_deactivate(uuid, uuid) TO platform_app;

-- ── privileges ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
-- The application records and consumes; the column lists are exactly what the rules above need, so code_hash can never be UPDATEd (and nothing is deleted).
GRANT SELECT, INSERT ON platform.admin_enrolment_codes TO platform_app;
GRANT UPDATE (used_at, superseded_at) ON platform.admin_enrolment_codes TO platform_app;
GRANT SELECT, INSERT ON platform.admin_factors TO platform_app;
GRANT UPDATE (verified_at, removed_at) ON platform.admin_factors TO platform_app;
GRANT SELECT, INSERT ON platform.admin_sessions TO platform_app;
GRANT UPDATE (verified_at, expires_at, revoked_at) ON platform.admin_sessions TO platform_app;
-- the break-glass role reads (like every table of the schema): who is registered, which sessions are live and which codes were issued and used; a hash is a SHA-256 of 128 random bits, which says nothing of the code
GRANT SELECT ON platform.admin_enrolment_codes TO platform_admin;
GRANT SELECT ON platform.admin_factors TO platform_admin;
GRANT SELECT ON platform.admin_sessions TO platform_admin;

INSERT INTO platform.schema_migrations (version) VALUES ('0024');
