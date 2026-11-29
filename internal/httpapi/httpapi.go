// Package httpapi is the platform's HTTP surface. Phase 0 serves only the two probe endpoints, but the
// scaffolding every later route inherits is complete: a request id on every response, the coded error
// envelope for unknown paths, wrong verbs and panics, an access log, and panic recovery.
//
//	GET /healthz  200 {"status":"ok","at":...}                      liveness, no checks
//	GET /readyz   200|503 {"status","checks":{"db"},"db","at"}      readiness: database AND not draining
//
// Both probe paths accept any method, like the three modules'.
//
// THE REQUEST ID AND THE ACCESS LOG (Phase 8, chunk B2). Every request gets an id: the inbound X-Request-Id when the connection's peer is one of Deps.TrustedProxies and the header is well formed (ValidRequestID),
// otherwise a fresh one. It is echoed in the response header, carried in the request's context and attached to every log line the request produces through the logger's context (internal/logging). One access-log
// line per request records the method, the ROUTE PATTERN (never the path: the unsubscribe route's path carries a token), the status, the duration, the bytes written and, when a handler authenticated the request, the
// platform's own user id; never the query string, a header, a body, an address or a credential. The metrics of the service (Deps.Observer) are fed from the same place, by the same route label.
//
// THE SECURITY HEADERS (Phase 8, chunk B4). The whole handler is wrapped, outermost, in internal/secheaders: every response (a 404, a 405, a recovered panic, a redirect, every route of every package) carries
// the same set of security headers, and a handler may replace a value only where it is right for its own kind of answer (the web app's policy, the unsubscribe pages' `no-referrer`). Deps.HSTS adds
// Strict-Transport-Security. No Access-Control header ever leaves the service. The table of classes and values is Docs/security-review.md, section 5, held by a test over every class of response.
package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strings"
	"time"

	"github.com/coldmail-platform/platform/internal/logging"
	"github.com/coldmail-platform/platform/internal/secheaders"
)

// Pinger is the one dependency readiness needs. *pgxpool.Pool satisfies it.
type Pinger interface {
	Ping(context.Context) error
}

// Deps are the handler's dependencies. Pinger and a positive ReadyTimeout are required (NewHandler panics
// without them: a missing dependency is a wiring bug and must stop the process at start, not answer
// "not ready" for ever). The rest default: no Logger discards, no Draining never drains, no Now is
// time.Now.
type Deps struct {
	Logger       *slog.Logger
	Pinger       Pinger
	Draining     func() bool
	ReadyTimeout time.Duration
	Now          func() time.Time
	// Mount, when set, registers the routes of another package (the job API, internal/api) on the handler's mux. They sit beneath the same middleware as the probes: a request id on every
	// response, the access log (without the query string) and the panic recovery. nil mounts nothing and the catch-all answers every other path with the 404 envelope, as before. Such a
	// package writes its errors with WriteError so that they have the envelope of this one.
	Mount func(mux *http.ServeMux)
	// Web, when set, is the built web app (internal/webapp, Phase 6 A2): the catch-all offers it every request for a path that is NOT the platform's own (IsPlatformPath) before it answers 404, and
	// it answers (the app serves GET and HEAD only) or says it did not. nil serves no app and every request is answered exactly as it was before this field existed.
	Web WebHandler
	// TrustedProxies are the peers (a proxy in front of the service) whose X-Request-Id header is believed; a request from any other peer gets a fresh id, so a caller cannot forge the correlation of the log. Empty
	// (the default) trusts nobody.
	TrustedProxies []netip.Prefix
	// Observer, when set, is told of every request (the metrics of internal/app). nil observes nothing.
	Observer RequestObserver
	// HSTS adds `Strict-Transport-Security` to every response (PLATFORM_HSTS: the operator says that TLS is ended in front of this service). The other security headers are not a dial: the handler is
	// always wrapped in internal/secheaders, so every answer carries them (Phase 8 B4).
	HSTS bool
}

// RequestObserver is what the middleware tells the service's metrics about every request. Both calls are made on the request's own goroutine and must not block. route is the closed label of routeLabel, never a path.
type RequestObserver interface {
	// RequestStarted is called when a request begins; RequestDone is called exactly once for it, when it ends.
	RequestStarted()
	RequestDone(route string, status int, took time.Duration)
}

// WebHandler is the web app as the catch-all sees it. Serve answers the request and returns true, or writes no body and returns false (it may have set response headers), and the catch-all then gives
// the answer it always gave. *webapp.App satisfies it.
type WebHandler interface {
	Serve(w http.ResponseWriter, r *http.Request) bool
}

type service struct {
	log          *slog.Logger
	pinger       Pinger
	draining     func() bool
	readyTimeout time.Duration
	now          func() time.Time
	web          WebHandler
	trusted      []netip.Prefix
	obs          RequestObserver
}

// IsPlatformPath says whether a request path is the platform's own and never the web app's, whatever is mounted on it: `/healthz`, `/readyz` and `/metrics` (the metrics are served on a private listener of their own,
// never on this one, and the web app must not answer the path with a page), everything under `/u/` (the public unsubscribe routes),
// everything under `/session/` (the sign-in routes of internal/session: a GET of one is the 405 with its Allow header, never the app's index.html) and everything under `/v1/` or any other API version (`/v2/`, `/v10/` ...). The catch-all never offers such a path to Deps.Web, so an unknown `/v1/...` stays the JSON 404 and a wrong verb on a
// real route stays the 405, byte for byte, with the web app on or off.
func IsPlatformPath(p string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	switch first {
	case "u", "session", "healthz", "readyz", "metrics":
		return true
	}
	if len(first) >= 2 && first[0] == 'v' {
		for i := 1; i < len(first); i++ {
			if first[i] < '0' || first[i] > '9' {
				return false
			}
		}
		return true
	}
	return false
}

// NewHandler returns the platform's handler.
func NewHandler(d Deps) http.Handler { return newHandler(d, nil) }

// newHandler is NewHandler plus a seam for tests: extra registers additional routes on the mux (a
// verb-restricted route to provoke a 405, a route that panics) beneath the same middleware. Production
// code passes nil.
func newHandler(d Deps, extra func(*http.ServeMux)) http.Handler {
	if d.Pinger == nil {
		panic("httpapi: Deps.Pinger is required")
	}
	if d.ReadyTimeout <= 0 {
		panic("httpapi: Deps.ReadyTimeout must be positive")
	}
	s := &service{pinger: d.Pinger, draining: d.Draining, readyTimeout: d.ReadyTimeout, now: d.Now, web: d.Web, trusted: d.TrustedProxies, obs: d.Observer}
	if s.obs == nil {
		s.obs = noObserver{}
	}
	if d.Logger == nil {
		s.log = slog.New(slog.DiscardHandler)
	} else {
		// Whatever logger the caller built, every line a request produces must carry its id.
		s.log = logging.Contextual(d.Logger)
	}
	if s.draining == nil {
		s.draining = func() bool { return false }
	}
	if s.now == nil {
		s.now = time.Now
	}

	mux := http.NewServeMux()
	// No method in the pattern: the probes accept any verb (the modules' behaviour), so a load balancer
	// or a curl -X POST never gets a 405 from them.
	mux.HandleFunc("/healthz", s.healthz)
	mux.HandleFunc("/readyz", s.readyz)
	if d.Mount != nil {
		d.Mount(mux)
	}
	if extra != nil {
		extra(mux)
	}
	// The catch-all. Because "/" matches every method and path, the mux never produces its own plain-text
	// 404 or 405; this handler decides which of the two it is and answers in the envelope.
	mux.HandleFunc("/", s.noRoute(mux))

	// the security headers are the OUTERMOST layer: a 404, a 405, a recovered panic and every route of every package are inside them (internal/secheaders)
	return secheaders.Middleware(secheaders.Config{HSTS: d.HSTS})(s.requestID(s.accessLog(s.recoverer(mux))))
}

// requestID settles the id, exposes it on the response BEFORE anything can fail, and puts it in the context together with the request's scope (internal/logging: what the access log learns from the handlers). The
// id is the inbound X-Request-Id only when the connection's peer is a trusted proxy and the header is one well-formed value; otherwise it is minted. A caller-chosen id from anybody else would be a way to forge log
// correlation.
func (s *service) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := s.inboundRequestID(r)
		if id == "" {
			id = newRequestID()
		}
		w.Header().Set(RequestIDHeader, id)
		ctx, _ := logging.WithScope(logging.WithRequestID(r.Context(), id))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// MaxRequestIDLength is the longest inbound request id that is believed.
const MaxRequestIDLength = 64

// ValidRequestID says whether s is a well-formed request id: 1 to MaxRequestIDLength characters of letters, digits, `.`, `_`, `:` and `-`, starting with a letter or a digit. It fits a UUID, a hexadecimal id, a
// ULID and the platform's own `req_...`, and nothing that could break a log line or a header.
func ValidRequestID(s string) bool {
	if len(s) < 1 || len(s) > MaxRequestIDLength {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if alnum || i > 0 && (c == '.' || c == '_' || c == ':' || c == '-') {
			continue
		}
		return false
	}
	return true
}

// inboundRequestID is the request's own id when it is believed, "" otherwise.
func (s *service) inboundRequestID(r *http.Request) string {
	if len(s.trusted) == 0 {
		return ""
	}
	vals := r.Header.Values(RequestIDHeader)
	if len(vals) != 1 || !ValidRequestID(vals[0]) {
		return ""
	}
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	peer := ap.Addr().Unmap()
	for _, p := range s.trusted {
		if p.Contains(peer) {
			return vals[0]
		}
	}
	return ""
}

type noObserver struct{}

func (noObserver) RequestStarted()                        {}
func (noObserver) RequestDone(string, int, time.Duration) {}

// statusWriter records what was written so the access log can report the status and the bytes and the panic recovery
// can tell whether an error envelope can still be sent.
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	// 1xx informational responses are not the final status (101 Switching Protocols is).
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status, w.wrote = http.StatusOK, true
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// accessLog writes one line per request, after the handler has run: method, route (the pattern the mux matched, see routeLabel: never the path), status, duration_ms, bytes written, the request_id (attached by the
// logger from the context) and, when a handler authenticated the request, user_id (logging.SetUser: the platform's own UUID and nothing else). Never the query string, a header, a body, a cookie, an address, and not
// the path, which for the unsubscribe route holds a token. It also tells the Observer, whatever the way the handler ended (a panic that is re-raised included).
func (s *service) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		s.obs.RequestStarted()
		defer func() {
			took := time.Since(start)
			route := routeLabel(r)
			s.obs.RequestDone(route, sw.status, took)
			level := slog.LevelInfo
			if sw.status >= 500 {
				level = slog.LevelWarn
			}
			attrs := []slog.Attr{
				slog.String("method", methodLabel(r.Method)),
				slog.String("route", route),
				slog.Int("status", sw.status),
				slog.Float64("duration_ms", float64(took.Microseconds())/1000),
				slog.Int64("bytes", sw.bytes),
			}
			if u := logging.ScopeFrom(r.Context()).User(); u != "" {
				attrs = append(attrs, slog.String("user_id", u))
			}
			s.log.LogAttrs(r.Context(), level, "http_request", attrs...)
		}()
		next.ServeHTTP(sw, r)
	})
}

// methodLabel is the method as the log names it: one of the standard verbs, or OTHER (a method is free text from the client).
func methodLabel(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return m
	}
	return "OTHER"
}

// The labels routeLabel answers when the request has no usable pattern, and for the unsubscribe route's literal remainder.
const (
	RouteUnmatched = "unmatched" // the mux gave no pattern (a redirect of the mux itself, a request that never reached it)
	RouteOther     = "other"     // a pattern with a character or a length no registered one has
	routeUnsub     = "/u/[token]"
	maxRouteLabel  = 120
)

// routeLabel is the label of the route that served a request: the PATTERN the mux matched (`GET /v1/jobs/{id}`, `/u/{token}`, `/` for the catch-all that answers every path no route took), never the request's path. The
// set of labels is the set of patterns registered, so it is closed and small whatever clients send. A pattern is judged before it is used: it must be short and made of the characters a pattern is written with, and
// after `/u/` it may carry only a wildcard, never a literal (the unsubscribe token): a pattern that breaks either is `other`, or `/u/[token]`.
func routeLabel(r *http.Request) string {
	p := r.Pattern
	if p == "" {
		return RouteUnmatched
	}
	if len(p) > maxRouteLabel {
		return RouteOther
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte(" /{}._~:-*", c) >= 0:
		default:
			return RouteOther
		}
	}
	if i := strings.Index(p, "/u/"); i >= 0 && !strings.HasPrefix(p[i+len("/u/"):], "{") {
		return routeUnsub
	}
	return p
}

// StatusClass is the class of an HTTP status as the metrics label it: `2xx` ... `5xx`, or `other` for a number outside 100 to 599.
func StatusClass(status int) string {
	if status < 100 || status > 599 {
		return "other"
	}
	return string(rune('0'+status/100)) + "xx"
}

// recoverer turns a handler panic into a 500 envelope. The panic value and stack go to the log under the
// request id; the response carries only the fixed message. If the response has already started, no
// envelope can be sent and the status stays as written. http.ErrAbortHandler is re-panicked: it is the
// standard way for a handler to abort a response and net/http handles it silently.
func (s *service) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			ctx := r.Context()
			s.log.ErrorContext(ctx, "panic in handler", "panic", fmt.Sprint(rec), "stack", string(debug.Stack()))
			if sw, ok := w.(*statusWriter); ok && sw.wrote {
				return
			}
			writeError(w, logging.RequestID(ctx), codeInternalError)
		}()
		next.ServeHTTP(w, r)
	})
}

// probeMethods are the verbs tried, in this order, to build an Allow header.
var probeMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
	http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

// noRoute answers a request no real route took: 405 with an Allow header when the path exists for other
// verbs, 404 otherwise. Which verbs a path serves is asked of the mux itself (a probe request per verb,
// a real route being any pattern other than the catch-all), so the answer cannot drift from the routes
// actually registered.
func (s *service) noRoute(mux *http.ServeMux) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// the web app, when there is one, gets only what is not the platform's own; what it does not serve falls through to the answer below, unchanged
		if s.web != nil && !IsPlatformPath(r.URL.Path) && s.web.Serve(w, r) {
			return
		}
		rid := logging.RequestID(r.Context())
		var allowed []string
		for _, m := range probeMethods {
			probe := r.Clone(r.Context())
			probe.Method = m
			if _, pattern := mux.Handler(probe); pattern != "" && pattern != "/" {
				allowed = append(allowed, m)
			}
		}
		if len(allowed) > 0 {
			w.Header().Set("Allow", strings.Join(allowed, ", "))
			writeError(w, rid, codeMethodNotAllowed)
			return
		}
		writeError(w, rid, codeNotFound)
	}
}
