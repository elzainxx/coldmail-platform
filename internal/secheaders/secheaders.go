// Package secheaders is the ONE place the platform's security response headers are decided (Phase 8, chunk B4; the reasoning and the table of classes are in Docs/security-review.md).
//
// HOW IT WORKS. Middleware wraps the whole handler (internal/httpapi puts it outermost, so a 404, a 405, a recovered panic and every route of every package are inside it) and sets the DEFAULT
// of every header below BEFORE the handler runs. A handler may then replace a value that is right for its own kind of answer, and only for that: the web app (internal/webapp) replaces the
// Content-Security-Policy, the Referrer-Policy and the Cache-Control of its files; the unsubscribe pages replace the Content-Security-Policy and keep `no-referrer`. A handler that says nothing
// gets the defaults, so a route added tomorrow, and an error written by code that never heard of this package, carry them too.
//
//	X-Content-Type-Options: nosniff                          a browser never guesses a type
//	X-Frame-Options: DENY                                    nobody frames anything the platform serves (the CSP's frame-ancestors says it again for current browsers)
//	Content-Security-Policy: <by kind of answer>             default: `default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'` (a JSON or CSV answer is never a page)
//	Referrer-Policy: strict-origin-when-cross-origin         the default; `no-referrer` where the address of the page carries a token (the unsubscribe pages) and for the web app
//	Cross-Origin-Opener-Policy: same-origin                  no other site's window keeps a handle on ours
//	Cross-Origin-Resource-Policy: same-origin                no other site may embed anything we serve (an image, a script, a download)
//	Permissions-Policy: camera=(), microphone=(), ...        the browser features a page of ours has no use for are off
//	Cache-Control: no-store                                  nothing is cached unless a handler says so (only the web app's hashed files under /assets/ are)
//	Strict-Transport-Security: max-age=31536000; includeSubDomains
//	                                                         ONLY when told (PLATFORM_HSTS): the service speaks plain HTTP behind a proxy that ends TLS, and a browser that is told "https only"
//	                                                         by a service it reached over http would be told something false; the operator says that TLS is in front, and the header is then sent
//
// NO CORS. The platform is one origin (the app and the API are served together) and never answers a preflight, so it sets no `Access-Control-*` header, and the middleware REMOVES any a handler
// tries to set, at the moment the answer starts: a route added by mistake with a wildcard origin cannot open the API to another site.
//
// WHAT IT CANNOT COVER. An answer that net/http itself writes before any handler runs (a request line it cannot parse, headers over the limit: a plain 400 or 431 with the connection closed) has none
// of these headers: there is no handler to set them and no page to protect.
package secheaders

import (
	"net/http"
	"strings"
)

// The values. They are exported so that the packages that replace one (internal/webapp, the unsubscribe endpoint) and the tests that assert them use the same text, not a copy of it.
const (
	NoSniff           = "nosniff"
	FrameOptions      = "DENY"
	COOP              = "same-origin"
	CORP              = "same-origin"
	NoStore           = "no-store"
	ReferrerDefault   = "strict-origin-when-cross-origin"
	ReferrerNone      = "no-referrer"
	HSTSValue         = "max-age=31536000; includeSubDomains"
	DefaultCSP        = "default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	PermissionsPolicy = "accelerometer=(), bluetooth=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), midi=(), payment=(), serial=(), usb=()"
)

// Config is what Middleware is built from.
type Config struct {
	// HSTS sends Strict-Transport-Security on every answer (PLATFORM_HSTS).
	HSTS bool
}

// Header names, for the tests that assert every one of them.
const (
	HeaderNoSniff      = "X-Content-Type-Options"
	HeaderFrame        = "X-Frame-Options"
	HeaderCSP          = "Content-Security-Policy"
	HeaderReferrer     = "Referrer-Policy"
	HeaderCOOP         = "Cross-Origin-Opener-Policy"
	HeaderCORP         = "Cross-Origin-Resource-Policy"
	HeaderPermissions  = "Permissions-Policy"
	HeaderCacheControl = "Cache-Control"
	HeaderHSTS         = "Strict-Transport-Security"
)

// Defaults is the header set Middleware puts on an answer before the handler runs, for a Config. The map is fresh on every call.
func Defaults(c Config) map[string]string {
	h := map[string]string{
		HeaderNoSniff:      NoSniff,
		HeaderFrame:        FrameOptions,
		HeaderCSP:          DefaultCSP,
		HeaderReferrer:     ReferrerDefault,
		HeaderCOOP:         COOP,
		HeaderCORP:         CORP,
		HeaderPermissions:  PermissionsPolicy,
		HeaderCacheControl: NoStore,
	}
	if c.HSTS {
		h[HeaderHSTS] = HSTSValue
	}
	return h
}

// Middleware returns the handler wrapper: the defaults first, the handler second, and no `Access-Control-*` header on the way out.
func Middleware(c Config) func(http.Handler) http.Handler {
	defaults := Defaults(c)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			for k, v := range defaults {
				h.Set(k, v)
			}
			next.ServeHTTP(&guard{ResponseWriter: w}, r)
		})
	}
}

// guard removes CORS headers when the answer starts (WriteHeader, or the first Write, which implies it), and passes everything else through, flushing and unwrapping included.
type guard struct {
	http.ResponseWriter
	started bool
}

func (g *guard) start() {
	if g.started {
		return
	}
	g.started = true
	h := g.ResponseWriter.Header()
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			delete(h, k)
		}
	}
}

func (g *guard) WriteHeader(code int) {
	// an informational answer (103 Early Hints, 100 Continue) is not the start of the final one
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		g.ResponseWriter.WriteHeader(code)
		return
	}
	g.start()
	g.ResponseWriter.WriteHeader(code)
}

func (g *guard) Write(b []byte) (int, error) {
	g.start()
	return g.ResponseWriter.Write(b)
}

func (g *guard) Flush() {
	g.start()
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer (the deadlines the API sets per request go through it).
func (g *guard) Unwrap() http.ResponseWriter { return g.ResponseWriter }
