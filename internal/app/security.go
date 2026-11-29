package app

import (
	"log/slog"

	"github.com/coldmail-platform/platform/internal/clientip"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/ratelimit"
)

// THE SECURITY WIRING (Phase 8, chunk B4; Docs/security-review.md). Three things come of the security dials and PLATFORM_TRUSTED_PROXIES, and every consumer is named here:
//
//   - the CLIENT ADDRESS (internal/clientip): who a request came from, believed from X-Forwarded-For only when the peer is one of the named proxies. One resolver, shared by every limit below, by the
//     session routes' attempt limit and by the unsubscribe endpoint, so that no part of the service counts a proxy as a client.
//   - the RATE LIMITER (internal/ratelimit): one Set of limiters, handed to the session routes (sign-in, refresh, recovery, second factor), the job API, the admin API and the unsubscribe endpoint, and
//     registered with the metrics registry (coldmail_ratelimit_*).
//   - the HSTS flag of the header middleware (httpapi.Deps.HSTS; the other headers are always on and have no dial).
//
// The headers themselves are not wired here: the middleware is the outermost layer of httpapi.NewHandler and cannot be left out.

// securityKit is what newSecurity builds.
type securityKit struct {
	Limits *ratelimit.Set
	Client *clientip.Resolver
	HSTS   bool
}

// newSecurity builds the client-address reader and the limiter from the configuration, and says in ONE log line what is on (booleans and the rates; nothing secret exists among them). An unusable
// PLATFORM_TRUSTED_PROXIES is a wiring bug here (config.Load has judged it already).
func newSecurity(cfg config.Config, log *slog.Logger) (securityKit, error) {
	proxies, err := trustedProxies(cfg)
	if err != nil {
		return securityKit{}, err
	}
	client := clientip.New(proxies)
	s := cfg.Security
	set, err := ratelimit.NewSet(ratelimit.SetConfig{
		Enabled:               s.RateLimitEnabled,
		LoginPerMinuteIP:      s.LoginPerMinuteIP,
		LoginPerMinuteAccount: s.LoginPerMinuteAccount,
		RefreshPerMinuteIP:    s.RefreshPerMinuteIP,
		SessionPerMinuteIP:    s.SessionPerMinuteIP,
		APIPerMinuteUser:      s.APIPerMinuteUser,
		APIAnonPerMinuteIP:    s.APIAnonPerMinuteIP,
		AdminPerMinute:        s.AdminPerMinute,
		// the unsubscribe endpoint's rate is its own dial (PLATFORM_UNSUBSCRIBE_RATE_PER_MIN); the class is built here so that its decisions are counted with the others
		UnsubscribePerMinuteIP: cfg.UnsubscribeRatePerMin,
		Client:                 client,
	})
	if err != nil {
		return securityKit{}, err
	}
	log.Info("security configured", "rate_limit", s.RateLimitEnabled, "hsts", s.HSTS, "trusted_proxies", len(proxies), "limits", s.String())
	if !s.RateLimitEnabled {
		log.Warn("the rate limiter is OFF", "set", config.VarRateLimitEnabled, "effect", "nothing slows a password guesser down; the service refuses this setting in production")
	}
	if len(proxies) == 0 {
		log.Info("no trusted proxy is configured", "set", config.VarTrustedProxies, "effect", "every client is counted by the address of its own connection, which behind a reverse proxy is the proxy's: every per-address limit is then shared by everybody")
	}
	return securityKit{Limits: set, Client: client, HSTS: s.HSTS}, nil
}
