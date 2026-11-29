// Package session is the platform's backend-for-frontend session (Phase 7, chunk C1; Docs/phase-7-spec.md, Part 0; reference: Docs/session-api.md, which a test holds to this package).
//
// WHAT IT IS FOR. The browser never talks to GoTrue (Supabase Auth). Every sign-in step is a request to one of the routes below, on the platform's own origin; the platform calls GoTrue server to
// server (internal/gotrue). The browser holds NO key at all, and the Content-Security-Policy says `connect-src 'self'`.
//
// THE SESSION. The refresh token lives in ONE cookie, `__Host-coldmail_rt`: HttpOnly (no script reads it), Secure, SameSite=Strict, Path=/, no Domain. The access token is in the body of the answers
// and in the page's memory only; a reload asks POST /session/refresh and gets a new one, so it does not sign the user out. Logging out revokes the session at GoTrue (the old refresh token is refused
// afterwards) and clears the cookie.
//
// THE ROUTES. Two are cookie routes (/session/refresh and /session/logout): they are behind the three CSRF walls (csrf.go). The others take no cookie and no CSRF wall: the sign-in and
// recovery routes carry their credentials in the body, and the ones that act for a signed-in user (/session/password, /session/mfa/*) need `Authorization: Bearer <access token>`, which is handed
// to GoTrue unchanged (GoTrue verifies it) and which is NEVER replaced by the cookie.
//
// WHAT NEVER HAPPENS. GoTrue's own words never reach the browser (internal/gotrue maps every answer to a closed set of classes; the envelope and the copy catalogue carry the wording). Nothing
// secret is logged: not an access or refresh token, not a password, not a code, not the cookie, not the TOTP secret, URI or QR code. A refusal of a cookie route touches no cookie and calls no one.
package session

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/coldmail-platform/platform/internal/gotrue"
	"github.com/coldmail-platform/platform/internal/logging"
	"github.com/coldmail-platform/platform/internal/ratelimit"
)

// Auth is what the session routes ask of the sign-in service. *gotrue.Client satisfies it.
type Auth interface {
	PasswordLogin(ctx context.Context, email, password string) (gotrue.TokenSet, error)
	Refresh(ctx context.Context, refreshToken string) (gotrue.TokenSet, error)
	Logout(ctx context.Context, accessToken string) error
	Recover(ctx context.Context, email, redirectTo string) error
	UpdatePassword(ctx context.Context, accessToken, password string) error
	MFAEnroll(ctx context.Context, accessToken string) (gotrue.Enrollment, error)
	MFAVerify(ctx context.Context, accessToken, factorID, code string) (gotrue.TokenSet, error)
}

var _ Auth = (*gotrue.Client)(nil)

// The bounds of the cookie's lifetime, in days (config: PLATFORM_SESSION_MAX_DAYS).
const (
	MinMaxAgeDays = 1
	MaxMaxAgeDays = 90
)

// Config is what the service is built from.
type Config struct {
	Auth   Auth
	Logger *slog.Logger
	// PublicBaseURL is PLATFORM_PUBLIC_BASE_URL: the address the platform is reached at. Its origin is the one an `Origin` header must carry on a cookie route, and the address the recovery link
	// ends at. "" means not configured: the origin is then the request's own, and the recovery link ends at GoTrue's own site address.
	PublicBaseURL string
	// MaxAge is how long the cookie lasts (PLATFORM_SESSION_MAX_DAYS days), renewed at every rotation.
	MaxAge time.Duration

	// Phase 8 (A2, A3): the platform's own half of an administrator's second factor (adminside.go). Verifier and Admins come together or not at all: without them the platform cannot tell who holds a token, nobody
	// is enrolled (403 enrol_forbidden), `GET /session/me` says nobody is an administrator and no administrator session is ever recorded, so no admin route opens.
	Verifier TokenVerifier // verifies the caller's access token (internal/auth)
	Admins   AdminSide     // the platform's record of administrators' factors and sessions (*admin.Enrolment)
	// AdminSessionTTL is how long a verified administrator session counts (PLATFORM_ADMIN_SESSION_HOURS, 1 to 168 hours).
	AdminSessionTTL time.Duration
	// EnrolAttempts is how many refused enrolment codes lock an administrator and an address for AttemptWindow (PLATFORM_ADMIN_ENROL_ATTEMPTS, 1 to 100).
	EnrolAttempts int
	// ClientIP says which address a request counts against; nil means Limits.ClientKey when Limits is set (the trusted-proxy-aware one of internal/clientip) and the connection's own otherwise
	// (defaultClientIP).
	ClientIP func(*http.Request) string
	// Limits is the platform's rate limiter (Phase 8 B4: internal/ratelimit; the classes are in limits.go). nil limits nothing.
	Limits *ratelimit.Set
	// Now is the clock of the attempt limit; nil means time.Now.
	Now func() time.Time
}

// Service serves the session routes. It holds nothing that changes after New except the single-flight table and the attempt limit, which have their own locks.
type Service struct {
	auth     Auth
	log      *slog.Logger
	origin   string // the public origin, or "" to use the request's own
	redirect string // where a recovery link ends, or "" for GoTrue's site address
	maxAge   time.Duration
	flight   flight

	verifier   TokenVerifier // nil: the platform cannot tell who holds a token (adminside.go)
	admins     AdminSide     // nil: likewise
	sessionTTL time.Duration // how long a verified administrator session counts
	attempts   *attempts     // the limit of the enrolment code
	clientIP   func(*http.Request) string
	limits     *ratelimit.Set // nil limits nothing (limits.go)
}

// New builds the service. A missing dependency or a lifetime outside 1 to 90 days is a wiring bug and an error at start-up, never a route that fails later.
func New(c Config) (*Service, error) {
	switch {
	case c.Auth == nil:
		return nil, errors.New("session.New: no sign-in client")
	case c.MaxAge < MinMaxAgeDays*24*time.Hour || c.MaxAge > MaxMaxAgeDays*24*time.Hour:
		return nil, errors.New("session.New: the cookie lifetime must be 1 to 90 days")
	}
	if p, ok := c.Auth.(*gotrue.Client); ok && p == nil {
		return nil, errors.New("session.New: no sign-in client")
	}
	s := &Service{auth: c.Auth, maxAge: c.MaxAge}
	if c.PublicBaseURL != "" {
		o, ok := originOfBase(c.PublicBaseURL)
		if !ok {
			return nil, errors.New("session.New: the public address is not an http or https URL with a host")
		}
		s.origin, s.redirect = o, c.PublicBaseURL
	}
	if c.Verifier != nil || c.Admins != nil {
		switch {
		case c.Verifier == nil || c.Admins == nil:
			return nil, errors.New("session.New: the token verifier and the administrators' record come together or not at all")
		case c.AdminSessionTTL < MinAdminSessionHours*time.Hour || c.AdminSessionTTL > MaxAdminSessionHours*time.Hour:
			return nil, errors.New("session.New: the administrator session lifetime must be 1 to 168 hours")
		case c.EnrolAttempts < MinEnrolAttempts || c.EnrolAttempts > MaxEnrolAttempts:
			return nil, errors.New("session.New: the enrolment attempt limit must be 1 to 100")
		}
		s.verifier, s.admins, s.sessionTTL = c.Verifier, c.Admins, c.AdminSessionTTL
		s.attempts = newAttempts(c.EnrolAttempts, AttemptWindow, c.Now)
	}
	s.limits = c.Limits
	s.clientIP = c.ClientIP
	if s.clientIP == nil {
		s.clientIP = defaultClientIP
		if c.Limits != nil {
			s.clientIP = c.Limits.ClientKey
		}
	}
	log := c.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s.log = logging.Contextual(log)
	return s, nil
}

// route is one row of the route table: what Mount registers, what Routes returns and what Docs/session-api.md is checked against.
type route struct {
	method, pattern string
	cookie          bool // a cookie route: behind the CSRF walls
	handle          func(s *Service, w http.ResponseWriter, r *http.Request)
}

var routes = []route{
	{http.MethodPost, "/session/login", false, (*Service).login},
	{http.MethodPost, "/session/refresh", true, (*Service).refresh},
	{http.MethodPost, "/session/logout", true, (*Service).logout},
	{http.MethodPost, "/session/forgot", false, (*Service).forgot},
	{http.MethodPost, "/session/set-password", false, (*Service).setPassword},
	{http.MethodPost, "/session/password", false, (*Service).password},
	{http.MethodPost, "/session/mfa/enroll", false, (*Service).mfaEnroll},
	{http.MethodPost, "/session/mfa/verify", false, (*Service).mfaVerify},
	{http.MethodGet, "/session/me", false, (*Service).me},
}

// Routes lists the routes as "METHOD /path", in the order they are registered.
func Routes() []string {
	out := make([]string, len(routes))
	for i, r := range routes {
		out[i] = r.method + " " + r.pattern
	}
	return out
}

// CookieRoutes lists the routes behind the CSRF walls, as Routes does.
func CookieRoutes() []string {
	var out []string
	for _, r := range routes {
		if r.cookie {
			out = append(out, r.method+" "+r.pattern)
		}
	}
	return out
}

// Mount registers every route on the mux. It is httpapi.Deps.Mount (or a part of one). Every answer carries `Cache-Control: no-store`; a request for one of these paths with another method is the
// catch-all's 405, and an OPTIONS (a CORS preflight) is that 405 too, with no Access-Control header: the service never answers a preflight.
func (s *Service) Mount(mux *http.ServeMux) {
	for _, rt := range routes {
		mux.HandleFunc(rt.method+" "+rt.pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if rt.cookie {
				if wall, ok := s.csrfWall(r); !ok {
					// the cookie is not read, no Set-Cookie is written and GoTrue is not called; the line names the wall and nothing the request carried
					s.log.WarnContext(r.Context(), "session route: a cookie route was refused", "route", rt.pattern, "wall", wall)
					s.reply(w, r, codeCSRFRefused)
					return
				}
				// the limit comes AFTER the walls: a page of another site cannot spend the signed-in user's own allowance by posting to their browser
				if !s.throttleCookieRoute(w, r, rt.pattern) {
					return
				}
			}
			rt.handle(s, w, r)
		})
	}
}

// ---- the answers -----------------------------------------------------------------------------------------------------------------------------------------------------------------------

type factorBody struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

// sessionBody is the answer of every route that gives a session: the access token (in memory only, in the browser), its life in seconds, its assurance level and the user's factors. The refresh token
// is NOT in it: it is in the cookie and nowhere else.
type sessionBody struct {
	AccessToken string       `json:"access_token"`
	ExpiresIn   int          `json:"expires_in"`
	AAL         string       `json:"aal"`
	Factors     []factorBody `json:"factors"`
}

func bodyOf(ts gotrue.TokenSet) sessionBody {
	b := sessionBody{AccessToken: ts.AccessToken, ExpiresIn: ts.ExpiresIn, AAL: ts.AAL, Factors: make([]factorBody, 0, len(ts.Factors))}
	for _, f := range ts.Factors {
		b.Factors = append(b.Factors, factorBody{ID: f.ID, Type: f.Type, Status: f.Status})
	}
	return b
}

// callTimeout bounds the steps of a route that must not be cut short by the browser going away (a rotation whose cookie is lost is a session that cannot be refreshed, and a logout that stops after
// its refresh leaves the session alive). It is the client's own ten seconds twice over, for the two calls of a logout.
const callTimeout = 25 * time.Second

// detached is a context that outlives the request's cancellation (and keeps its values, the request id of the log lines) for the steps above.
func detached(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), callTimeout)
}

// give answers 200 with a session and sets the cookie from it. A refresh token that cannot be written into a cookie is an internal error: the user is not left with an access token and no way
// to renew it.
func (s *Service) give(w http.ResponseWriter, r *http.Request, route string, ts gotrue.TokenSet) {
	if !s.setCookie(w, ts.RefreshToken) {
		s.log.ErrorContext(r.Context(), "session route failed", "route", route, "reason", "refresh token not storable")
		s.reply(w, r, codeInternal)
		return
	}
	writeJSON(w, http.StatusOK, bodyOf(ts))
}

// ---- the handlers ----------------------------------------------------------------------------------------------------------------------------------------------------------------------

// login: POST /session/login {email, password} -> the session and the cookie. Every cause of a wrong sign-in is the one `401 invalid_credentials`.
func (s *Service) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if !plainText(req.Email, maxEmailBytes) {
		s.reply(w, r, codeValidationFailed, "field", "email", "why", "invalid")
		return
	}
	if len(req.Password) < 1 || len(req.Password) > maxPasswordBytes {
		s.reply(w, r, codeValidationFailed, "field", "password", "why", "invalid")
		return
	}
	// THE LIMITS OF A SIGN-IN (limits.go): per client address AND per account name, before GoTrue is asked, after the body was judged to be a sign-in (so a request that is not one, a cross-site
	// post among them, spends nobody's allowance). A sign-in that is not a wrong password (it worked, or the sign-in service had no verdict) gives both tokens back: the limit counts guesses.
	ip, acct, ok := s.loginGate(w, r, req.Email)
	if !ok {
		return
	}
	ctx, cancel := detached(r)
	defer cancel()
	ts, err := s.auth.PasswordLogin(ctx, req.Email, req.Password)
	if err != nil {
		if !errors.Is(err, gotrue.ErrInvalidCredentials) {
			s.loginRefund(ip, acct)
		}
		s.fail(w, r, "login", err, nil)
		return
	}
	s.loginRefund(ip, acct)
	s.give(w, r, "login", ts)
}

// refresh: POST /session/refresh (cookie + CSRF) -> the session, with the rotated cookie. A cookie GoTrue refuses is cleared and answered `401 no_session`; a GoTrue that cannot be asked leaves
// the cookie alone (the session may be fine: the browser asks again).
func (s *Service) refresh(w http.ResponseWriter, r *http.Request) {
	if !s.noBody(w, r) {
		return
	}
	rt, ok := cookieToken(r)
	if !ok {
		s.clearCookie(w)
		s.reply(w, r, codeNoSession)
		return
	}
	ts, err := s.rotate(r, rt)
	if err != nil {
		if errors.Is(err, gotrue.ErrSessionExpired) {
			s.clearCookie(w)
		}
		s.fail(w, r, "refresh", err, nil)
		return
	}
	s.give(w, r, "refresh", ts)
}

// rotate exchanges a refresh token, once for every caller that holds the same one at the same moment (single flight), on a context the request's cancellation cannot end.
func (s *Service) rotate(r *http.Request, refreshToken string) (gotrue.TokenSet, error) {
	ctx, cancel := detached(r)
	defer cancel()
	ts, _, err := s.flight.do(ctx, refreshToken, func() (gotrue.TokenSet, error) {
		return s.auth.Refresh(ctx, refreshToken)
	})
	return ts, err
}

// logout: POST /session/logout (cookie + CSRF) -> 204, the cookie cleared, the session revoked at GoTrue. It refreshes first (so that it holds an access token of that session), then asks GoTrue to
// end the session (scope=local), then clears the cookie. Whatever happens the user is signed out HERE: a cookie that is missing or that GoTrue refuses, and a GoTrue that cannot be reached, all
// clear the cookie and answer 204 (the last is logged, with no token in the line, because the session then still exists at GoTrue until it expires).
//
// THE ADMINISTRATOR'S ROW COMES FIRST (Phase 8, A3). The platform's own record of the session (platform.admin_sessions) is revoked BEFORE GoTrue is asked to end the session, so that a signed-out
// administrator's token is refused by every admin route at once, whatever GoTrue then does. The session is named by the access token the browser sends along (an optional Authorization header: its row is
// revoked before anything else, and it needs no GoTrue call) and by the access token the refresh just gave (the same session). If the row cannot be revoked (the database is down) the answer is `503
// auth_unavailable` with the rotated cookie set, GoTrue is not asked to end the session, and the browser tries again: a row that stays live is a token that still works.
func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	if !s.noBody(w, r) {
		return
	}
	done := true // the user is signed out here: the cookie is cleared and the answer is 204 unless the row could not be revoked
	defer func() {
		if done {
			s.clearCookie(w)
			w.WriteHeader(http.StatusNoContent)
		}
	}()
	ctx, cancel := detached(r)
	defer cancel()
	first := ""
	if s.admins != nil {
		first = s.bearerSessionID(ctx, r)
		if !s.revokeRows(ctx, r, first) {
			done = false
			s.reply(w, r, codeAuthUnavailable) // nothing else was done: the cookie is still the one that works, and the browser asks again
			return
		}
	}
	rt, ok := cookieToken(r)
	if !ok {
		return
	}
	ts, err := s.rotate(r, rt)
	if err != nil {
		if !errors.Is(err, gotrue.ErrSessionExpired) { // an ended session is already signed out; anything else is a session that may live on
			s.log.WarnContext(r.Context(), "session route: the session could not be revoked at the sign-in service", "route", "logout", "step", "refresh", "reason", reasonOf(err))
		}
		return
	}
	if !s.revokeRows(ctx, r, first, sessionIDOf(ts.AccessToken)) { // the row first, then GoTrue
		done = false
		s.setCookie(w, ts.RefreshToken) // the session lives on at GoTrue and the old cookie value is spent: the new one is how the retry finds it again
		s.reply(w, r, codeAuthUnavailable)
		return
	}
	if err := s.auth.Logout(ctx, ts.AccessToken); err != nil && !errors.Is(err, gotrue.ErrSessionExpired) {
		s.log.WarnContext(r.Context(), "session route: the session could not be revoked at the sign-in service", "route", "logout", "step", "revoke", "reason", reasonOf(err))
	}
}

// forgot: POST /session/forgot {email} -> 202 whatever GoTrue says about the address. The platform tells nothing about whether an address has an account: a refusal of the address, a rate limit and
// an outage all answer the same 202, and the real failures (the sign-in service down or answering what the platform does not know) are logged, never with the address.
func (s *Service) forgot(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if !plainText(req.Email, maxEmailBytes) {
		s.reply(w, r, codeValidationFailed, "field", "email", "why", "invalid")
		return
	}
	// a recovery mail is an email sent to somebody: per client address and per account name (limits.go), and the same answer whether or not the account exists
	if !s.forgotGate(w, r, req.Email) {
		return
	}
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.auth.Recover(ctx, req.Email, s.redirect); err != nil {
		switch {
		case errors.Is(err, gotrue.ErrInvalidCredentials), errors.Is(err, gotrue.ErrRateLimited):
			// about the address or the rate: not told
		default:
			s.log.WarnContext(r.Context(), "session route: the recovery mail could not be requested", "route", "forgot", "reason", reasonOf(err))
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

// setPassword: POST /session/set-password {access_token, refresh_token, password}: the tokens of an invite or recovery link, posted once by the app after it has taken them out of the address bar. The
// password is set with that access token, the refresh token is rotated, and the session and cookie are given. A link GoTrue no longer accepts is `400 link_invalid`; a password it will not take is
// `400 weak_password`. If the password was set but the rotation then fails, the answer is `401 no_session`: the password has changed and the user signs in with it.
func (s *Service) setPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		Password     string `json:"password"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	switch {
	case !tokenText(req.AccessToken, maxTokenBytes):
		s.reply(w, r, codeLinkInvalid)
		return
	case !tokenText(req.RefreshToken, maxCookieValue) || !cookieSafe(req.RefreshToken):
		s.reply(w, r, codeLinkInvalid)
		return
	case len(req.Password) < 1 || len(req.Password) > maxPasswordBytes:
		s.reply(w, r, codeValidationFailed, "field", "password", "why", "invalid")
		return
	}
	if !s.sessionGate(w, r) {
		return
	}
	ctx, cancel := detached(r)
	defer cancel()
	// on this route a token GoTrue does not accept is a link that is no longer valid
	linkOver := map[error]string{gotrue.ErrSessionExpired: codeLinkInvalid}
	if err := s.auth.UpdatePassword(ctx, req.AccessToken, req.Password); err != nil {
		s.fail(w, r, "set-password", err, linkOver)
		return
	}
	ts, err := s.rotate(r, req.RefreshToken)
	if err != nil {
		s.fail(w, r, "set-password", err, nil)
		return
	}
	s.give(w, r, "set-password", ts)
}

// password: POST /session/password (Bearer) {password} -> 204. The cookie is never looked at.
func (s *Service) password(w http.ResponseWriter, r *http.Request) {
	access, ok := bearerOf(r)
	if !ok {
		s.reply(w, r, codeNoSession)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if len(req.Password) < 1 || len(req.Password) > maxPasswordBytes {
		s.reply(w, r, codeValidationFailed, "field", "password", "why", "invalid")
		return
	}
	if !s.sessionGate(w, r) {
		return
	}
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.auth.UpdatePassword(ctx, access, req.Password); err != nil {
		s.fail(w, r, "password", err, nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// mfaEnroll: POST /session/mfa/enroll (Bearer) {enrolment_code} -> {factor_id, secret, uri, qr_svg}. The answer is for the caller alone and is never logged: the secret, the URI and the QR code are the factor.
//
// WHO MAY (Phase 8, A2): only an ACTIVE administrator, and only with a one-time enrolment code another administrator (or `platform-migrate create-first-admin`) gave them; everyone else is `403 enrol_forbidden`
// and the web enrols nobody. The checks and the attempt limit are in adminEnroll (adminside.go). A platform that cannot tell who holds the token (no verifier) enrols nobody.
func (s *Service) mfaEnroll(w http.ResponseWriter, r *http.Request) {
	access, ok := bearerOf(r)
	if !ok {
		s.reply(w, r, codeNoSession)
		return
	}
	if !s.sessionGate(w, r) {
		return
	}
	if !s.adminOn() {
		s.enrolRefused(w, r, codeEnrolForbidden, "admin_side_not_configured", "")
		return
	}
	claims, ok := s.verifyBearer(w, r, "mfa/enroll", access)
	if !ok {
		return
	}
	s.adminEnroll(w, r, access, claims)
}

// mfaVerify: POST /session/mfa/verify (Bearer) {factor_id, code} -> the new session (aal2) and a new cookie. A wrong code is `400 mfa_invalid_code`. For an ACTIVE administrator (Phase 8, A3) only the factor
// the platform enrolled counts and the platform writes the session's row itself (adminVerify, adminside.go); for anyone else it is the plain pass-through to GoTrue, which writes no row and opens no admin route.
func (s *Service) mfaVerify(w http.ResponseWriter, r *http.Request) {
	access, ok := bearerOf(r)
	if !ok {
		s.reply(w, r, codeNoSession)
		return
	}
	var req struct {
		FactorID string `json:"factor_id"`
		Code     string `json:"code"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if !uuidRe.MatchString(req.FactorID) {
		s.reply(w, r, codeValidationFailed, "field", "factor_id", "why", "invalid")
		return
	}
	if !plainText(req.Code, 16) {
		s.reply(w, r, codeMFAInvalidCode)
		return
	}
	if !s.sessionGate(w, r) { // a six-digit code is guessable: this is the route a guesser uses
		return
	}
	if s.adminOn() {
		claims, ok := s.verifyBearer(w, r, "mfa/verify", access)
		if !ok {
			return
		}
		// the guesses at ONE user's second factor are limited whoever they come from (limits.go): the user is the one the platform itself just verified, and the token goes back when the code was right
		if !s.limits.Gate(ratelimit.ClassMFAUser, w, r, claims.Subject) {
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		w = rec
		defer func() {
			if rec.status == http.StatusOK {
				s.limits.Refund(ratelimit.ClassMFAUser, claims.Subject)
			}
		}()
		ctx, cancel := detached(r)
		st, ok := s.standing(w, r, ctx, "mfa/verify", claims)
		cancel()
		if !ok {
			return
		}
		if st.AdminID != "" {
			s.adminVerify(w, r, access, claims, st, strings.ToLower(req.FactorID), req.Code)
			return
		}
	}
	ctx, cancel := detached(r)
	defer cancel()
	ts, err := s.auth.MFAVerify(ctx, access, req.FactorID, req.Code)
	if err != nil {
		s.fail(w, r, "mfa/verify", err, nil)
		return
	}
	s.give(w, r, "mfa/verify", ts)
}
