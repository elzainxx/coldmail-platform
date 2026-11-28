package session

import (
	"net/http"
	"net/url"
	"strings"
)

// CSRFHeader and CSRFValue are the custom header every cookie route requires. A cross-site form or a simple fetch cannot add a header like this one without a CORS preflight, which this service never
// answers (an OPTIONS is the catch-all's 405 with no Access-Control header), so a page of another site cannot send it.
const (
	CSRFHeader = "X-Platform-Csrf"
	CSRFValue  = "1"
)

// The three walls in front of the two cookie routes (/session/refresh and /session/logout), judged INDEPENDENTLY, so that each one holds when the other two are satisfied (Docs/phase-7-spec.md decision 3):
//
//  1. Origin: when the header is present it must be the public origin, exactly. A request with no Origin (a same-origin GET never has one; a POST from an old browser may not) passes this wall and is left to the others.
//  2. Sec-Fetch-Site: when the header is present it must be `same-origin` or `none`; `cross-site`, `same-site` (a sibling host) and any word that is not one of the four are refused. Absent passes.
//  3. The custom header X-Platform-Csrf: 1 is always required.
//
// A fourth wall is the cookie's own SameSite=Strict (cookie.go): the browser does not send it from another site at all. A refusal here is `403 csrf_refused`, answered before the cookie is read or
// touched and before GoTrue is called.
//
// WHICH ORIGIN. The public origin is the scheme and host of PLATFORM_PUBLIC_BASE_URL when it is set. When it is not, it is the request's own: `https` when the connection is TLS and `http` when it is not,
// then the Host header. Behind a proxy that ends TLS the service sees `http`, so such a deployment sets PLATFORM_PUBLIC_BASE_URL (it also needs it for the unsubscribe links).
func (s *Service) csrfWall(r *http.Request) (wall string, ok bool) {
	if v := r.Header.Values(CSRFHeader); len(v) != 1 || v[0] != CSRFValue {
		return "header", false
	}
	if v := r.Header.Values("Sec-Fetch-Site"); len(v) > 0 {
		if len(v) != 1 || (v[0] != "same-origin" && v[0] != "none") {
			return "sec_fetch_site", false
		}
	}
	if v := r.Header.Values("Origin"); len(v) > 0 {
		if len(v) != 1 {
			return "origin", false
		}
		got, ok := canonicalOrigin(v[0])
		if !ok || got != s.originOf(r) {
			return "origin", false
		}
	}
	return "", true
}

// originOf is the origin a request must come from.
func (s *Service) originOf(r *http.Request) string {
	if s.origin != "" {
		return s.origin
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	o, _ := canonicalOrigin(scheme + "://" + r.Host) // an unparsable Host is "", which no Origin equals
	return o
}

// canonicalOrigin returns scheme://host[:port] in lower case with the default port left out, for a value that is exactly an origin (no path, query, fragment or credentials).
func canonicalOrigin(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", false
	}
	return originParts(u)
}

// originOfBase returns the origin of a base address that may have a path (PLATFORM_PUBLIC_BASE_URL): the path is dropped.
func originOfBase(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	return originParts(u)
}

func originParts(u *url.URL) (string, bool) {
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
		return "", false
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host, true
}
