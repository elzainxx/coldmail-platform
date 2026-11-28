package config

// THE SIGN-IN DIALS (Phase 7, chunk C1; consumers: internal/gotrue and internal/session, built by internal/app). The platform signs its users in by calling GoTrue (Supabase Auth) server to server;
// the browser never does (Docs/session-api.md). PLATFORM_GOTRUE_URL is where GoTrue is; the public anon key it is called with is PLATFORM_PUBLIC_SUPABASE_ANON_KEY (web.go); the service key of the admin
// invitation is PLATFORM_GOTRUE_SERVICE_KEY; and PLATFORM_SESSION_MAX_DAYS is how long the browser's cookie lasts. The first and the anon key are required exactly when the web app is served
// (webCrossCheck); the service key is optional and is refused without the address.
const (
	VarGoTrueURL        = "PLATFORM_GOTRUE_URL"
	VarGoTrueServiceKey = "PLATFORM_GOTRUE_SERVICE_KEY"
	VarSessionMaxDays   = "PLATFORM_SESSION_MAX_DAYS"
)

// The bounds of the sign-in dials: an address of at most 500 characters, and a cookie that lasts from a day to a quarter of a year (internal/session takes the same bounds, pinned equal by a test there).
const (
	maxGoTrueURL     = 500
	minSessionMaxDay = 1
	maxSessionMaxDay = 90
)

const (
	goTrueURLDoc = "Where the sign-in service (GoTrue, Supabase Auth) is, as the platform's own server reaches it: its root, for example `http://gotrue:9999` for a self-hosted GoTrue or `https://<project-ref>.supabase.co/auth/v1` for a hosted project. Each route (`/token`, `/logout`, `/recover`, `/user`, `/factors`, `/invite`) is appended to it exactly as given, so the `/auth/v1` of a hosted project belongs in the value. `http` or `https`, a host (a name, an IPv4 address or a bracketed IPv6 address) and an optional port, an optional path of letters, digits and `._~-/`, no credentials, query or fragment, at most 500 characters; trailing slashes are dropped. The browser never calls it: every sign-in step is a request to the platform's own `/session/` routes (`Docs/session-api.md`), which call this address server to server. **Required when PLATFORM_WEB_DIR is set** (the service refuses to start without it). The default (unset) means no sign-in route is served and no invitation can be sent. Consumed by `internal/app` (`gotrue.New`, which `internal/session` calls)."
	goTrueKeyDoc = "The service key (the `service_role` key) of the Supabase project, which the platform sends to GoTrue's admin route to invite a user by e-mail (`POST /invite`). It is used for nothing else and never sent to the browser, and it opens every user of the project, so keep it out of every other system. Printable ASCII with no spaces, 1 to 2048 characters. The default (unset) means no invitation can be sent: the admin API answers `503 invite_unavailable` and nothing else changes. It works only together with PLATFORM_GOTRUE_URL (set without it, the service refuses to start). Consumed by `internal/app` (`gotrue.New`: the client is the admin API's inviter). Never printed or logged."
	sessionDoc   = "Days the browser's sign-in lasts: the `Max-Age` of the `__Host-coldmail_rt` cookie that holds the refresh token, set again at every rotation, so a user who comes back within this many days stays signed in and one who does not is signed out (the refresh token's own limits at GoTrue still apply). Integer, 1 to 90. Consumed by `internal/app` (`session.Config.MaxAge`)."
)
