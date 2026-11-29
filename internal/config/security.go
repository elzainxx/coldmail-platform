package config

import (
	"fmt"
	"strings"
)

// THE SECURITY DIALS (Phase 8, chunk B4; consumers: internal/app, security.go there: the rate limits of internal/ratelimit and the header middleware of internal/secheaders; the review is Docs/security-review.md).
//
// Ten dials: the switch of the rate limiter, one rate for each class of traffic it limits, the cap on big uploads in flight, and the HSTS header. They say HOW MUCH is allowed, never WHO: a client's address is read by internal/clientip from
// PLATFORM_TRUSTED_PROXIES, which this file also makes REQUIRED in production (see productionCrossCheck).
const (
	VarRateLimitEnabled          = "PLATFORM_RATE_LIMIT_ENABLED"
	VarRateLoginPerMinuteIP      = "PLATFORM_RATE_LOGIN_PER_MINUTE_IP"
	VarRateLoginPerMinuteAccount = "PLATFORM_RATE_LOGIN_PER_MINUTE_ACCOUNT"
	VarRateRefreshPerMinuteIP    = "PLATFORM_RATE_REFRESH_PER_MINUTE_IP"
	VarRateSessionPerMinuteIP    = "PLATFORM_RATE_SESSION_PER_MINUTE_IP"
	VarRateAPIPerMinuteUser      = "PLATFORM_RATE_API_PER_MINUTE_USER"
	VarRateAPIAnonPerMinuteIP    = "PLATFORM_RATE_API_ANON_PER_MINUTE_IP"
	VarRateAdminPerMinute        = "PLATFORM_RATE_ADMIN_PER_MINUTE"
	VarHSTS                      = "PLATFORM_HSTS"
	VarMaxConcurrentUploads      = "PLATFORM_MAX_CONCURRENT_UPLOADS"
)

// The bounds of every rate: at least one request a minute (zero would be "refuse everything", which is a switch and not a rate) and at most 100000 (a typo guard, not tuning).
const (
	minRatePerMinute = 1
	maxRatePerMinute = 100000

	// the bounds of the upload cap (internal/api refuses the same range: api.New)
	minUploads = 1
	maxUploads = 64
)

// hstsByEnvironment is the documented default of PLATFORM_HSTS: it stands for "on when PLATFORM_ENV is production, off otherwise" and is not a value (SecurityDials.HSTS holds the answer).
const hstsByEnvironment = "(by environment)"

var (
	rateLimitEnabledDoc = "Whether the platform limits how often a client may ask (internal/ratelimit): `true` (the default) or `false`. With `false` nothing below applies and nothing is counted, which is for a test bench and for nothing else: **the service refuses to start with `false` when `PLATFORM_ENV` is `production`** (exit status 2). The limits are in the memory of the process: each instance counts for itself and a restart forgets. The answer to a client over a limit is `429 rate_limited` with a `Retry-After` in whole seconds and the platform's error envelope, never a word about which limit or how many requests. Consumed by `internal/app` (`ratelimit.SetConfig.Enabled`)."
	rateLoginIPDoc      = fmt.Sprintf("Failed sign-ins a minute one client address may make at `POST /session/login` (the bucket holds this many and refills evenly; a sign-in that succeeds gives its token back, so a person behind a shared address is not limited by their colleagues' successes). The address is the client's, as `PLATFORM_TRUSTED_PROXIES` lets the platform read it. Integer, %d to %d. Consumed by `internal/app` (`ratelimit.SetConfig.LoginPerMinuteIP`).", minRatePerMinute, maxRatePerMinute)
	rateLoginAccountDoc = fmt.Sprintf("Failed sign-ins a minute one account name may have at `POST /session/login` and, with its own bucket, recovery mails a minute one account name may ask for at `POST /session/forgot`, from anywhere; the same number bounds the wrong second-factor codes a minute one signed-in user may send at `POST /session/mfa/verify` (a six-digit code is guessable, so the guesses at one user are counted whoever sends them). The name is hashed in memory under a key made at start and the answer is the same whether or not the account exists, so the limit says nothing about who has an account; the price of a limit per account is that somebody who knows a name can keep that account from signing in for as long as they keep failing, which is why the number is small and the bucket refills at once. Integer, %d to %d. Consumed by `internal/app` (`ratelimit.SetConfig.LoginPerMinuteAccount`).", minRatePerMinute, maxRatePerMinute)
	rateRefreshIPDoc    = fmt.Sprintf("Requests a minute one client address may make at `POST /session/refresh` (every page load and every silent renewal of a session is one). Integer, %d to %d. Consumed by `internal/app` (`ratelimit.SetConfig.RefreshPerMinuteIP`).", minRatePerMinute, maxRatePerMinute)
	rateSessionIPDoc    = fmt.Sprintf("Requests a minute one client address may make at the other `/session/` routes: forgot password, set password, change password, the authenticator's enrolment and code, and `GET /session/me`. Integer, %d to %d. Consumed by `internal/app` (`ratelimit.SetConfig.SessionPerMinuteIP`).", minRatePerMinute, maxRatePerMinute)
	rateAPIUserDoc      = fmt.Sprintf("Requests a minute one signed-in user may make at the job API (`/v1/`, not `/v1/admin/`): a generous number, there to stop a runaway script and not to meter. The bucket is the user's own (the platform's id, after the token was verified), so one user never uses up another's; an administrator acting as a user is counted as the administrator. Integer, %d to %d. Consumed by `internal/app` (`api.Deps.Limits`).", minRatePerMinute, maxRatePerMinute)
	rateAPIAnonDoc      = fmt.Sprintf("Requests a minute one client address may have REFUSED by authentication at `/v1/` (a missing, malformed, expired or forged token; a login the platform does not know; for the admin API also a user who is no administrator): the over-limit request is answered `429` instead of the `401` or `403`. Requests that authenticate do not count, so a signed-in user is never limited by this. Integer, %d to %d. Consumed by `internal/app` (`api.Deps.Limits`, `adminapi.Deps.Limits`).", minRatePerMinute, maxRatePerMinute)
	rateAdminDoc        = fmt.Sprintf("Requests a minute one administrator may make at the admin API (`/v1/admin/`), counted per administrator after the second factor and the live session were checked. Integer, %d to %d. Consumed by `internal/app` (`adminapi.Deps.Limits`).", minRatePerMinute, maxRatePerMinute)
	uploadsDoc          = fmt.Sprintf("How many requests with a body of more than 1 MiB (a job created from a list, a suppression import) one platform process reads at the same moment: a list is held in memory while it arrives (up to 64 MiB, and the rows it becomes are a few times that), so the cap is what keeps one user, or one script gone wrong, from running the process out of memory for everybody. The next such request is answered `429 rate_limited` with `Retry-After: 5` and reads nothing; a request whose declared length is 1 MiB or less never meets the cap. The default fits the production container's memory limit; raise it only with the limit. Integer, %d to %d. Consumed by `internal/app` (`api.Deps.MaxConcurrentUploads`).", minUploads, maxUploads)
	hstsDoc             = "Whether every response carries `Strict-Transport-Security: max-age=31536000; includeSubDomains`: `on` or `off`. The default (by environment) means `on` when `PLATFORM_ENV` is `production` and `off` for any other value. The platform speaks plain HTTP behind the proxy that ends TLS (the production bundle's Caddy), so it cannot see whether a browser reached it over https: the operator says so with this dial, and `on` is a promise that the address is served over https for good (a browser that has seen the header refuses plain http to the domain and its subdomains for a year). `preload` is never sent. Anything but `on` and `off` stops the service at start-up (exit status 2). Consumed by `internal/app` (`httpapi.Deps.HSTS`)."
)

// SecurityDials is what the dials above load into (Config.Security). Comparable on purpose: the dial test compares whole Configs.
type SecurityDials struct {
	RateLimitEnabled bool

	LoginPerMinuteIP      int
	LoginPerMinuteAccount int
	RefreshPerMinuteIP    int
	SessionPerMinuteIP    int
	APIPerMinuteUser      int
	APIAnonPerMinuteIP    int
	AdminPerMinute        int

	// MaxConcurrentUploads is the cap on big list uploads in flight in one process (PLATFORM_MAX_CONCURRENT_UPLOADS; internal/api uploads.go).
	MaxConcurrentUploads int

	// HSTS is the dial resolved: true when PLATFORM_HSTS is on, or left alone in production.
	HSTS bool
	// HSTSSet says the dial was given (the value is then HSTS), so a log line can tell a default from a decision.
	HSTSSet bool
}

// securityVars are the Vars() entries of these dials, in documentation order. The defaults are chosen for a few hundred hand-picked customers (Docs/security-review.md, "The limits").
func securityVars() []Var {
	return []Var{
		{Name: VarRateLimitEnabled, Default: "true", Doc: rateLimitEnabledDoc},
		{Name: VarRateLoginPerMinuteIP, Default: "10", Doc: rateLoginIPDoc},
		{Name: VarRateLoginPerMinuteAccount, Default: "5", Doc: rateLoginAccountDoc},
		{Name: VarRateRefreshPerMinuteIP, Default: "120", Doc: rateRefreshIPDoc},
		{Name: VarRateSessionPerMinuteIP, Default: "60", Doc: rateSessionIPDoc},
		{Name: VarRateAPIPerMinuteUser, Default: "600", Doc: rateAPIUserDoc},
		{Name: VarRateAPIAnonPerMinuteIP, Default: "30", Doc: rateAPIAnonDoc},
		{Name: VarRateAdminPerMinute, Default: "300", Doc: rateAdminDoc},
		{Name: VarMaxConcurrentUploads, Default: "2", Doc: uploadsDoc},
		{Name: VarHSTS, Default: hstsByEnvironment, Doc: hstsDoc},
	}
}

// loadSecurity reads one of the dials above into c. It reports false when the value was refused (the reason is recorded through fail, and never holds the value). The HSTS default needs the environment, so
// it is settled afterwards (settleSecurity).
func (c *Config) loadSecurity(name, raw string, intIn func(name, raw string, lo, hi int) (int, bool), fail func(name, reason string)) bool {
	rate := func(dst *int) bool {
		n, ok := intIn(name, raw, minRatePerMinute, maxRatePerMinute)
		if ok {
			*dst = n
		}
		return ok
	}
	switch name {
	case VarRateLimitEnabled:
		switch strings.ToLower(raw) {
		case "true":
			c.Security.RateLimitEnabled = true
		case "false":
			c.Security.RateLimitEnabled = false
		default:
			fail(name, "must be true or false")
			return false
		}
	case VarRateLoginPerMinuteIP:
		return rate(&c.Security.LoginPerMinuteIP)
	case VarRateLoginPerMinuteAccount:
		return rate(&c.Security.LoginPerMinuteAccount)
	case VarRateRefreshPerMinuteIP:
		return rate(&c.Security.RefreshPerMinuteIP)
	case VarRateSessionPerMinuteIP:
		return rate(&c.Security.SessionPerMinuteIP)
	case VarRateAPIPerMinuteUser:
		return rate(&c.Security.APIPerMinuteUser)
	case VarRateAPIAnonPerMinuteIP:
		return rate(&c.Security.APIAnonPerMinuteIP)
	case VarMaxConcurrentUploads:
		n, ok := intIn(name, raw, minUploads, maxUploads)
		if ok {
			c.Security.MaxConcurrentUploads = n
		}
		return ok
	case VarRateAdminPerMinute:
		return rate(&c.Security.AdminPerMinute)
	case VarHSTS:
		switch strings.ToLower(raw) {
		case hstsByEnvironment:
			c.Security.HSTSSet = false
		case "on":
			c.Security.HSTS, c.Security.HSTSSet = true, true
		case "off":
			c.Security.HSTS, c.Security.HSTSSet = false, true
		default:
			fail(name, "must be on or off")
			return false
		}
	}
	return true
}

// settleSecurity resolves what depends on another dial: HSTS left alone follows PLATFORM_ENV.
func (c *Config) settleSecurity() {
	if !c.Security.HSTSSet {
		c.Security.HSTS = c.IsProduction()
	}
}

// IsProduction says whether PLATFORM_ENV is `production` (any letter case, white space around it ignored): the one test every production-only rule uses.
func (c Config) IsProduction() bool {
	return strings.EqualFold(strings.TrimSpace(c.Env), ProductionEnv)
}

// productionCrossCheck is the list of settings a production service REFUSES (the service does not start, exit status 2, and the message names the variable and never a value). Each is a setting that is
// right for a bench or a developer's machine and wrong where strangers can reach the service:
//
//   - PLATFORM_RATE_LIMIT_ENABLED=false: nothing would slow a password guesser down.
//   - PLATFORM_JWT_ISSUER unset: a token would be judged by its signature, audience and times alone, so a token from any other project that shares the signing key would be believed.
//   - neither PLATFORM_JWT_SECRET nor PLATFORM_JWKS_URL: the platform could not tell who holds a token (the API, the admin console and the administrator's second factor would all be off), which
//     is a service that is up and does nothing, not a deployment.
//   - PLATFORM_PUBLIC_BASE_URL unset (the dial itself accepts only https): the session cookie is `Secure` and the unsubscribe links, the invitation links and the origin the CSRF wall compares with are built from it.
//   - PLATFORM_TRUSTED_PROXIES unset: the service is behind a proxy in production (it speaks plain HTTP), so without the proxy's address every per-address limit, the unsubscribe bucket and the
//     enrolment attempt limit would count the proxy as one client, and one attacker could lock everybody out.
//
// NOT REFUSED, on purpose, and listed in Docs/security-review.md with the reasons: a database connection string without TLS (a database on the private network of the bundle), an `http` sign-in service
// address (a self-hosted GoTrue on that network), the debug log level (nothing secret is logged at any level: B2's canary scan), an unset alert webhook (a decision for the owner, in OWNER-ACTIONS.md).
func productionCrossCheck(c Config) []Problem {
	if !c.IsProduction() {
		return nil
	}
	var out []Problem
	add := func(name, reason string) {
		out = append(out, Problem{Name: name, Reason: reason + " (PLATFORM_ENV is production)"})
	}
	if !c.Security.RateLimitEnabled {
		add(VarRateLimitEnabled, "must not be false: the rate limiter cannot be switched off in production")
	}
	if c.JWTIssuer == "" {
		add(VarJWTIssuer, "is required: without it a token is not checked for who issued it")
	}
	if c.JWTSecret == "" && c.JWKSURL == "" {
		add(VarJWKSURL, "or "+VarJWTSecret+" is required: without a key source the platform cannot tell who holds a token")
	}
	if c.PublicBaseURL == "" {
		add(VarPublicBaseURL, "is required: the session cookie, the unsubscribe and invitation links and the origin check are built from it")
	}
	if c.TrustedProxies == "" {
		add(VarTrustedProxies, "is required: the service sits behind a proxy and every per-address limit would otherwise count the proxy as one client")
	}
	return out
}

// String is the one log attribute of the dials: what is on and the rates, no value of any secret (there is none among them).
func (s SecurityDials) String() string {
	state := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	return fmt.Sprintf("rate_limit=%s login_ip=%d login_account=%d refresh_ip=%d session_ip=%d api_user=%d api_anon_ip=%d admin=%d uploads=%d hsts=%s",
		state(s.RateLimitEnabled), s.LoginPerMinuteIP, s.LoginPerMinuteAccount, s.RefreshPerMinuteIP, s.SessionPerMinuteIP, s.APIPerMinuteUser, s.APIAnonPerMinuteIP, s.AdminPerMinute, s.MaxConcurrentUploads, state(s.HSTS))
}
