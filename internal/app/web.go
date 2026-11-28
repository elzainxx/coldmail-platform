package app

import (
	"log/slog"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/httpapi"
	"github.com/coldmail-platform/platform/internal/webapp"
)

// newWebApp builds the web app (Phase 6 A2) when PLATFORM_WEB_DIR is set, and nothing when it is not: the nil interface and a no-op close, so that the handler serves no app and every request is
// answered exactly as it was before the dial existed. It runs at start-up, before the database pool is opened: a directory that is missing or has no index.html is a *config.Error (exit status 2) that
// names the dial, never a value. The sign-in dials it needs (PLATFORM_GOTRUE_URL and the anon key) are required by the configuration itself (config.Load, exit status 2) and are used by the session routes
// (session.go), not by the app: since Phase 7 the browser is given neither (there is no /config.json). The one log line says the app is served and where its dial is, and holds no directory.
func newWebApp(cfg config.Config, log *slog.Logger) (httpapi.WebHandler, func(), error) {
	if cfg.WebDir == "" {
		return nil, func() {}, nil
	}
	a, err := webapp.New(webapp.Options{Dir: cfg.WebDir})
	if err != nil {
		return nil, nil, err
	}
	log.Info("web app is served from this process", "set", config.VarWebDir)
	return a, func() { _ = a.Close() }, nil
}
