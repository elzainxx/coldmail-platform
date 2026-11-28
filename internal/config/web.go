package config

import (
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// THE WEB APP'S DIALS (Phase 6 chunk A2, changed by Phase 7 chunk C1; consumer: internal/webapp, built by internal/app). PLATFORM_WEB_DIR names the directory of the built web app (web/dist); with it the one
// service serves the app and the API from one origin. The browser no longer talks to the sign-in service at all (Docs/phase-7-spec.md decision 1): every sign-in step is a request to the platform's own
// /session/ routes (internal/session), which call GoTrue server to server (internal/gotrue) with PLATFORM_GOTRUE_URL and the public key PLATFORM_PUBLIC_SUPABASE_ANON_KEY. So these two are required exactly
// when the app is served (gotrue.go has the GoTrue dials), the browser is given neither (there is no /config.json), and the browser-facing Supabase address, which the browser needed and nothing does now, is
// a removed variable (removed.go). A service with no PLATFORM_WEB_DIR serves nothing of this and behaves as it always did.
const (
	VarWebDir                = "PLATFORM_WEB_DIR"
	VarPublicSupabaseAnonKey = "PLATFORM_PUBLIC_SUPABASE_ANON_KEY"
)

// The bounds of the web dials: a path of at most 4096 bytes, and a key of at most 2048 printable characters (a Supabase anon key is a JWT of a few hundred; a publishable key is shorter).
const (
	maxWebDirBytes  = 4096
	maxAnonKeyBytes = 2048
)

const (
	webDirDoc = "Directory of the built web app (the `web/dist` of the repository; the platform image holds it at `/srv/web`), for example `/srv/web`. With it the service also serves the app from its own origin: every GET or HEAD of a file under it, and `index.html` for every other path that is not the API and has no file extension (the app's own routes); the paths `/v1/`, `/u/`, `/session/`, `/healthz` and `/readyz` keep their handlers. Every answer carries a strict Content-Security-Policy (`connect-src 'self'`: the browser talks to this service and to nothing else), `Cache-Control: no-store` on `index.html` and every fallback and a year of immutable caching on `/assets/`. 1 to 4096 bytes of text with no control character. The directory and its `index.html` must exist when the service starts, or it refuses to start (exit status 2). Requires PLATFORM_GOTRUE_URL and PLATFORM_PUBLIC_SUPABASE_ANON_KEY (the app signs in through the platform's own `/session/` routes, which call the sign-in service). The default (unset) means the app is not served and nothing else changes. Consumed by `internal/app` (`webapp.New`)."
	webKeyDoc = "The public (anon or publishable) key of the Supabase project, which the platform sends to the sign-in service (GoTrue) as `apikey` on every sign-in call: 1 to 2048 characters of printable ASCII with no spaces. It is a publishable key, so it is not a secret and is not redacted, but only the service holds it: the browser is never given it (the platform has nothing to hand it at boot). Never put the project's service-role key or JWT secret here (the service key has its own dial, PLATFORM_GOTRUE_SERVICE_KEY). **Required when PLATFORM_WEB_DIR is set** (the service refuses to start without it). The default (unset) means not configured. Consumed by `internal/app` (`gotrue.New`)."
)

// ValidAnonKey is the rule PLATFORM_PUBLIC_SUPABASE_ANON_KEY (and the service key) is held to, here and in internal/gotrue.New: 1 to 2048 bytes of printable ASCII with no space.
func ValidAnonKey(s string) bool { return validClaimText(s, maxAnonKeyBytes) }

// validWebDir accepts a directory path as text: 1 to maxWebDirBytes bytes of valid UTF-8 and no control character (a NUL would end the path in the operating system, a line break would forge a log
// line). Whether the directory exists is the service's to say at start-up (internal/webapp.New), not Load's: Load reads nothing but getenv.
func validWebDir(s string) bool {
	if len(s) < 1 || len(s) > maxWebDirBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// ParseGoTrueURL judges the address the platform reaches the sign-in service at, and returns it as it is used (trailing slashes dropped). It is the one rule PLATFORM_GOTRUE_URL is held to:
//
//   - `http` or `https`, a host and no credentials, query or fragment (validModuleURL);
//   - the host is a name of letters, digits, dots and hyphens (no label empty, none starting or ending with a hyphen), or a bracketed IPv6 address; the port, when there is one, is a whole number from 1 to 65535;
//   - the path, when there is one, is letters, digits and `._~-/` with no empty segment and no `.` or `..` (a hosted project's `/auth/v1` is such a path);
//   - at most maxGoTrueURL characters.
//
// The alphabet is that narrow on purpose: the address is written into logs and into the request line of every call, and nothing outside it needs escaping anywhere. Routes are appended to what is
// returned exactly as given.
func ParseGoTrueURL(raw string) (string, bool) {
	if len(raw) < 1 || len(raw) > maxGoTrueURL || !validModuleURL(raw) {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	host, port := u.Hostname(), u.Port()
	hostPort := host
	if strings.HasPrefix(u.Host, "[") {
		if !validIPv6Literal(host) {
			return "", false
		}
		hostPort = "[" + host + "]"
	} else if !validHostName(host) {
		return "", false
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || port != strconv.Itoa(n) {
			return "", false
		}
		hostPort += ":" + port
	}
	if hostPort != u.Host { // an empty port ("host:") or anything else the parts above do not account for
		return "", false
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	for i := 0; i < len(path); i++ {
		c := path[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '~' || c == '-' || c == '/') {
			return "", false
		}
	}
	if path != "" {
		for _, seg := range strings.Split(path[1:], "/") {
			if seg == "" || seg == "." || seg == ".." {
				return "", false
			}
		}
	}
	return strings.ToLower(u.Scheme) + "://" + hostPort + path, true
}

// validHostName accepts labels of letters, digits and hyphens, none empty, none longer than 63 bytes, none starting or ending with a hyphen.
func validHostName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// validIPv6Literal accepts the text between the brackets of an IPv6 host: hexadecimal digits, colons and dots (an embedded IPv4 address), at least two colons.
func validIPv6Literal(s string) bool {
	if s == "" || strings.Count(s, ":") < 2 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || c == ':' || c == '.') {
			return false
		}
	}
	return true
}

// publicKeyState is what a Config says about the public anon key: whether it is set, never the key (it is public, but a log line has no use for it).
func publicKeyState(k string) string {
	if k == "" {
		return unsetMarker
	}
	return "(set)"
}

// webCrossCheck is the rule that joins the dials: the app cannot be served without what the platform needs to sign its users in, so PLATFORM_WEB_DIR set while PLATFORM_GOTRUE_URL or the anon key is
// not is a problem that names the missing dial (the service refuses to start, exit status 2). The reverse is not a problem: the sign-in dials alone only describe a project and serve nothing of the app.
// The service key without an address to send the invitation to is a problem too (a dial that does nothing is not accepted in silence).
func webCrossCheck(c Config) []Problem {
	var out []Problem
	if c.WebDir != "" {
		if c.GoTrueURL == "" {
			out = append(out, Problem{Name: VarGoTrueURL, Reason: "is required when " + VarWebDir + " is set: the platform signs its users in at the sign-in service's address"})
		}
		if c.PublicSupabaseAnonKey == "" {
			out = append(out, Problem{Name: VarPublicSupabaseAnonKey, Reason: "is required when " + VarWebDir + " is set: the platform sends the Supabase public key with every sign-in call"})
		}
	}
	if c.GoTrueServiceKey != "" && c.GoTrueURL == "" {
		out = append(out, Problem{Name: VarGoTrueServiceKey, Reason: "is not usable without " + VarGoTrueURL + ": the invitation is sent to the sign-in service's address"})
	}
	return out
}
