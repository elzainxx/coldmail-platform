package session

// THE PLATFORM'S OWN HALF OF AN ADMINISTRATOR'S SECOND FACTOR (Phase 8, A2 and A3; Docs/phase-8-spec.md, decisions 2 and 3; Docs/session-api.md).
//
// Two holes of Phase 7 are closed here. (A2) The web enrolled a first TOTP factor for ANY signed-in user: whoever knew an administrator's password could enrol their own authenticator at the login service, reach
// aal2 and be an administrator. Now `POST /session/mfa/enroll` refuses everyone who is not an ACTIVE administrator, and asks an administrator for a one-time enrolment code another administrator (or the
// operator) gave them. (A3) The admin routes accepted any aal2 token until it expired. Now an administrator's session counts only when the PLATFORM verified the second factor itself: `POST /session/mfa/verify`
// for an administrator checks that the factor is one the platform enrolled for them, has the login service check the code, and only then writes the session's row (platform.admin_sessions); logging out revokes it first.
//
// WHO THE CALLER IS. These routes take a Bearer token like the others, but here the platform must know WHO holds it, so it verifies the token itself (internal/auth: signature, expiry, audience) and reads its
// subject, its session and its assurance level; GoTrue still judges the token too when it is passed on. Without a verifier and the admin store (Config.Verifier, Config.Admins) nobody can be told from anybody: nobody
// enrols (403 enrol_forbidden), `GET /session/me` says nobody is an administrator and `mfa/verify` is the plain pass-through of Phase 7, which writes no session row, so no admin route would open (fail closed).
//
// WHAT IS NEVER LOGGED, here as everywhere in this package: a token, a password, a one-time code, a cookie, the TOTP secret, URI or QR code, the enrolment code, an address. A refusal is logged as the route and one fixed
// word, and the administrator's id when a code was refused (so that someone guessing codes can be seen).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/auth"
)

// TokenVerifier verifies an access token and gives its claims. *auth.Verifier satisfies it.
type TokenVerifier interface {
	Verify(ctx context.Context, bearer string) (auth.Claims, error)
}

var _ TokenVerifier = (*auth.Verifier)(nil)

// AdminSide is what the session routes ask of the platform's own record of administrators' second factors. *admin.Enrolment satisfies it.
type AdminSide interface {
	Standing(ctx context.Context, authUserID, sessionID string) (admin.Standing, error)
	CheckCode(ctx context.Context, adminID, code string) (codeID string, err error)
	RegisterFactor(ctx context.Context, adminID, codeID, factorID string) error
	FactorState(ctx context.Context, adminID, factorID string) (admin.FactorState, error)
	CompleteVerification(ctx context.Context, adminID, factorID, sessionID string, ttl time.Duration) (first bool, err error)
	RevokeSession(ctx context.Context, sessionID string) (int, error)
}

var _ AdminSide = (*admin.Enrolment)(nil)

// The bounds of PLATFORM_ADMIN_SESSION_HOURS (config reads the same; the database refuses more than 7 days).
const (
	MinAdminSessionHours = 1
	MaxAdminSessionHours = 168
)

// adminOn says whether the platform can tell who holds a token and what they are: the verifier and the admin side are both there.
func (s *Service) adminOn() bool { return s.verifier != nil && s.admins != nil }

// verifyBearer verifies the caller's access token. A token the verifier refuses is `401 no_session` (the same word GoTrue's refusal gets); keys that cannot be had are `503 auth_unavailable`.
func (s *Service) verifyBearer(w http.ResponseWriter, r *http.Request, route, access string) (auth.Claims, bool) {
	claims, err := s.verifier.Verify(r.Context(), access)
	if err != nil {
		if errors.Is(err, auth.ErrKeysUnavailable) {
			s.log.WarnContext(r.Context(), "session route: the token's keys could not be had", "route", route)
			s.reply(w, r, codeAuthUnavailable)
			return auth.Claims{}, false
		}
		s.reply(w, r, codeNoSession)
		return auth.Claims{}, false
	}
	return claims, true
}

// standing reads who the caller is as an administrator; a failure of the platform's own database is a 500 (logged by route and word, never the error's text).
func (s *Service) standing(w http.ResponseWriter, r *http.Request, ctx context.Context, route string, c auth.Claims) (admin.Standing, bool) {
	st, err := s.admins.Standing(ctx, c.Subject, c.SessionID)
	if err != nil {
		s.log.ErrorContext(r.Context(), "session route failed", "route", route, "reason", "admin_standing_unreadable")
		s.reply(w, r, codeInternal)
		return admin.Standing{}, false
	}
	return st, true
}

// The states of `admin_mfa` in `GET /session/me`.
const (
	mfaEnrol  = "enrol"  // an administrator with no registered authenticator: the only thing they can do is enrol one with a code
	mfaVerify = "verify" // an administrator with a registered authenticator whose session has not been verified by the platform: a code at /session/mfa/verify
	mfaOK     = "ok"     // an administrator at aal2 whose session has a live row
)

type meBody struct {
	Admin         bool   `json:"admin"`
	AdminMFA      string `json:"admin_mfa"`
	AdminFactorID string `json:"admin_factor_id"`
	AAL           string `json:"aal"`
}

// me: GET /session/me (Bearer) -> {admin, admin_mfa, admin_factor_id, aal}. What the shell reads after a sign-in to know which screen to show: for an administrator, `admin_mfa` is `enrol` (no registered
// authenticator), `verify` (one is registered; this session still has to enter a code) or `ok` (aal2 and the platform has the session's row); `admin_factor_id` is the factor to give /session/mfa/verify
// (empty in the `enrol` state). Anybody else gets `admin` false and empty words. It reads, it changes nothing, and it is no oracle: it tells the caller about the caller's own session.
func (s *Service) me(w http.ResponseWriter, r *http.Request) {
	access, ok := bearerOf(r)
	if !ok {
		s.reply(w, r, codeNoSession)
		return
	}
	if !s.sessionGate(w, r) {
		return
	}
	if !s.adminOn() {
		writeJSON(w, http.StatusOK, meBody{})
		return
	}
	claims, ok := s.verifyBearer(w, r, "me", access)
	if !ok {
		return
	}
	ctx, cancel := detached(r)
	defer cancel()
	st, ok := s.standing(w, r, ctx, "me", claims)
	if !ok {
		return
	}
	body := meBody{AAL: claims.AAL}
	if st.AdminID != "" {
		body.Admin = true
		switch {
		case st.FactorID == "":
			body.AdminMFA = mfaEnrol
		case claims.AAL == "aal2" && st.SessionLive:
			body.AdminMFA, body.AdminFactorID = mfaOK, st.FactorID
		default:
			body.AdminMFA, body.AdminFactorID = mfaVerify, st.FactorID
		}
	}
	writeJSON(w, http.StatusOK, body)
}

// enrolRefused logs one refusal of the enrolment route (a word and, when there is one, the administrator's id) and answers it.
func (s *Service) enrolRefused(w http.ResponseWriter, r *http.Request, code, why, adminID string) {
	args := []any{"route", "mfa/enroll", "reason", why}
	if adminID != "" {
		args = append(args, "admin_id", adminID)
	}
	s.log.WarnContext(r.Context(), "session route: an enrolment was refused", args...)
	s.reply(w, r, code)
}

// adminEnroll is POST /session/mfa/enroll for a caller whose token verified. A user who is not an ACTIVE administrator is refused (the web enrols nobody else: 403 enrol_forbidden). An administrator must bring
// the enrolment code in the body: a missing, malformed, wrong, used, replaced, expired or another administrator's code, and an administrator who already has a registered authenticator, are ONE answer
// (403 enrol_code_invalid, the same status, body and work for every reason); the refusals are counted per administrator and per address and a lock answers 429 without looking at the code. A right code lets the
// login service make the factor, which the platform records (unverified) against the code; the code stays unused until the first verification of that factor.
func (s *Service) adminEnroll(w http.ResponseWriter, r *http.Request, access string, claims auth.Claims) {
	ctx, cancel := detached(r)
	defer cancel()
	st, ok := s.standing(w, r, ctx, "mfa/enroll", claims)
	if !ok {
		return
	}
	if st.AdminID == "" {
		s.enrolRefused(w, r, codeEnrolForbidden, "not_an_administrator", "")
		return
	}
	var req struct {
		EnrolmentCode string `json:"enrolment_code"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	adminKey, ipKey := "admin:"+st.AdminID, "ip:"+s.clientIP(r)
	if allowed, wait := s.attempts.allow(adminKey, ipKey); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		s.log.WarnContext(r.Context(), "session route: an enrolment was refused", "route", "mfa/enroll", "reason", "locked_out", "admin_id", st.AdminID)
		s.reply(w, r, codeRateLimited)
		return
	}
	codeID, err := s.admins.CheckCode(ctx, st.AdminID, req.EnrolmentCode)
	switch {
	case errors.Is(err, admin.ErrEnrolCodeInvalid):
		s.attempts.fail(adminKey, ipKey)
		s.enrolRefused(w, r, codeEnrolCodeInvalid, "code_refused", st.AdminID)
		return
	case errors.Is(err, admin.ErrNotAdmin):
		s.enrolRefused(w, r, codeEnrolForbidden, "not_an_administrator", "")
		return
	case err != nil:
		s.log.ErrorContext(r.Context(), "session route failed", "route", "mfa/enroll", "reason", "code_unreadable")
		s.reply(w, r, codeInternal)
		return
	}
	s.attempts.reset(adminKey) // a right code: the administrator's own count starts again (the address's keeps running)
	en, err := s.auth.MFAEnroll(ctx, access)
	if err != nil {
		s.fail(w, r, "mfa/enroll", err, nil)
		return
	}
	if err := s.admins.RegisterFactor(ctx, st.AdminID, codeID, en.FactorID); err != nil {
		// the factor exists at the login service and the platform could not record it (the code was replaced or ran out in between, or the database failed): it is not a factor the platform knows, so it opens nothing
		if errors.Is(err, admin.ErrEnrolCodeInvalid) {
			s.enrolRefused(w, r, codeEnrolCodeInvalid, "code_stopped_being_live", st.AdminID)
			return
		}
		s.log.ErrorContext(r.Context(), "session route failed", "route", "mfa/enroll", "reason", "factor_not_recorded")
		s.reply(w, r, codeInternal)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		FactorID string `json:"factor_id"`
		Secret   string `json:"secret"`
		URI      string `json:"uri"`
		QRSVG    string `json:"qr_svg"`
	}{en.FactorID, en.Secret, en.URI, en.QRSVG})
}

// adminVerify is POST /session/mfa/verify for an ACTIVE administrator. Only the factor the platform enrolled for them counts (any other id is the wrong-code answer, so that nothing says which factors exist);
// a factor still waiting for its first code needs its enrolment code to be live; the login service checks the code; and only then does the platform, in one transaction, use the code (the first time),
// mark the factor registered and give the NEW token's session its row. The new token must verify and belong to the same login at aal2, or no row is written (the administrator stays signed in and is told).
func (s *Service) adminVerify(w http.ResponseWriter, r *http.Request, access string, claims auth.Claims, st admin.Standing, factorID, code string) {
	ctx, cancel := detached(r)
	defer cancel()
	fs, err := s.admins.FactorState(ctx, st.AdminID, factorID)
	if err != nil {
		s.log.ErrorContext(r.Context(), "session route failed", "route", "mfa/verify", "reason", "factor_unreadable")
		s.reply(w, r, codeInternal)
		return
	}
	switch {
	case !fs.Registered:
		s.log.WarnContext(r.Context(), "session route: a verification was refused", "route", "mfa/verify", "reason", "factor_not_registered", "admin_id", st.AdminID)
		s.reply(w, r, codeMFAInvalidCode)
		return
	case !fs.Verified && !fs.CodeLive:
		s.log.WarnContext(r.Context(), "session route: a verification was refused", "route", "mfa/verify", "reason", "enrolment_code_not_live", "admin_id", st.AdminID)
		s.reply(w, r, codeEnrolCodeInvalid)
		return
	}
	ts, err := s.auth.MFAVerify(ctx, access, factorID, code)
	if err != nil {
		s.fail(w, r, "mfa/verify", err, nil)
		return
	}
	// the login service accepted the code: whatever the platform does next, the session at the login service is aal2 with a new refresh token, so the cookie is the new one on every path below
	nc, verr := s.verifier.Verify(ctx, ts.AccessToken)
	if verr != nil || nc.Subject != claims.Subject || nc.AAL != "aal2" || !admin.ValidSessionID(nc.SessionID) {
		s.log.ErrorContext(r.Context(), "session route failed", "route", "mfa/verify", "reason", "new_token_not_usable")
		s.setCookie(w, ts.RefreshToken)
		s.reply(w, r, codeAuthUnavailable)
		return
	}
	if _, err := s.admins.CompleteVerification(ctx, st.AdminID, factorID, nc.SessionID, s.sessionTTL); err != nil {
		s.setCookie(w, ts.RefreshToken)
		switch {
		case errors.Is(err, admin.ErrEnrolCodeInvalid):
			s.enrolRefused(w, r, codeEnrolCodeInvalid, "code_stopped_being_live", st.AdminID)
		case errors.Is(err, admin.ErrFactorUnknown):
			s.log.WarnContext(r.Context(), "session route: a verification was refused", "route", "mfa/verify", "reason", "factor_removed", "admin_id", st.AdminID)
			s.reply(w, r, codeMFAInvalidCode)
		default:
			s.log.ErrorContext(r.Context(), "session route failed", "route", "mfa/verify", "reason", "session_not_recorded")
			s.reply(w, r, codeInternal)
		}
		return
	}
	s.give(w, r, "mfa/verify", ts)
}

// sessionIDOf reads the `session_id` claim of an access token WITHOUT verifying it, for one purpose: to revoke that session's row. Revoking can only take access away, and the token is the one the login service
// itself just handed this process, so nothing here is granted on an unverified claim. "" when the token has none (or not a canonical uuid).
func sessionIDOf(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var p struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(raw, &p) != nil || !admin.ValidSessionID(p.SessionID) {
		return ""
	}
	return p.SessionID
}

// revokeRows revokes the admin-session rows of the given session ids (the ones that are not empty, once each). ok is false when the database could not be asked: the caller does not end the session at the login
// service then, and tells the browser to try again, because a row that stays live is a signed-out administrator's token that still works.
func (s *Service) revokeRows(ctx context.Context, r *http.Request, ids ...string) (ok bool) {
	if s.admins == nil {
		return true
	}
	seen := map[string]bool{}
	ok = true
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := s.admins.RevokeSession(ctx, id); err != nil {
			s.log.ErrorContext(r.Context(), "session route failed", "route", "logout", "reason", "admin_session_not_revoked")
			ok = false
		}
	}
	return ok
}

// bearerSessionID is the session id of a Bearer the sign-out request carries, when it verifies ("" otherwise: a request without one, or an expired token, is not an error here).
func (s *Service) bearerSessionID(ctx context.Context, r *http.Request) string {
	if s.verifier == nil {
		return ""
	}
	access, ok := bearerOf(r)
	if !ok {
		return ""
	}
	claims, err := s.verifier.Verify(ctx, access)
	if err != nil {
		return ""
	}
	return claims.SessionID
}
