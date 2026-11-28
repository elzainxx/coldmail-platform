package app

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/gotrue"
	"github.com/coldmail-platform/platform/internal/session"
)

// gotrueClient builds the platform's server-to-server client of GoTrue (internal/gotrue) from the configuration, or returns nil when PLATFORM_GOTRUE_URL is not set (the sign-in service cannot be
// asked: no session route is served and no invitation can be sent). It is the ONE place the client is made: the session routes use it, and so does the admin API's invitation, which takes it as
// its `admin.Inviter` (`*gotrue.Client` satisfies the interface; a nil *Client answers `admin.ErrInviteUnavailable` to Invite, so the lead may pass the result as it is). The dials it reads are
// PLATFORM_GOTRUE_URL, PLATFORM_PUBLIC_SUPABASE_ANON_KEY and PLATFORM_GOTRUE_SERVICE_KEY; the configuration has already judged them, so an error here is a wiring bug and its text names no value.
func gotrueClient(cfg config.Config) (*gotrue.Client, error) {
	if cfg.GoTrueURL == "" {
		return nil, nil
	}
	c, err := gotrue.New(gotrue.Config{BaseURL: cfg.GoTrueURL, AnonKey: cfg.PublicSupabaseAnonKey, ServiceKey: cfg.GoTrueServiceKey})
	if err != nil {
		return nil, fmt.Errorf("build the sign-in client: %w", err)
	}
	return c, nil
}

// newSessionService builds the session routes (internal/session, Docs/session-api.md) over the client, when the web app is served and a client exists: the routes are the app's own sign-in, so a
// service that serves no app mounts none (a request for one is the catch-all's 404). One log line says what is on, with booleans and the cookie's lifetime and no address or key. nil means nothing to mount.
func newSessionService(cfg config.Config, c *gotrue.Client, served bool, log *slog.Logger) (*session.Service, error) {
	if !served || c == nil {
		return nil, nil
	}
	s, err := session.New(session.Config{Auth: c, Logger: log, PublicBaseURL: cfg.PublicBaseURL, MaxAge: cfg.SessionMax})
	if err != nil {
		return nil, fmt.Errorf("build the session routes: %w", err)
	}
	log.Info("session routes mounted", "routes", len(session.Routes()), "cookie_days", int(cfg.SessionMax.Hours()/24),
		"origin_pinned", cfg.PublicBaseURL != "", "invitations", c.HasServiceKey())
	return s, nil
}

// withSession adds the session routes to a mount function (the job API's, or nil): the result mounts both. With no session service it is the function it was given, nil included, so a service that
// serves no app is exactly what it was.
func withSession(mount func(*http.ServeMux), s *session.Service) func(*http.ServeMux) {
	if s == nil {
		return mount
	}
	return func(mux *http.ServeMux) {
		if mount != nil {
			mount(mux)
		}
		s.Mount(mux)
	}
}
