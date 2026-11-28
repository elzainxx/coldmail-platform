package session

import (
	"net/http"
)

// CookieName is the one cookie of the session: the refresh token. The `__Host-` prefix makes a browser refuse it unless it is Secure, has Path=/ and has NO Domain, so no sibling host can set or shadow it.
const CookieName = "__Host-coldmail_rt"

// maxCookieValue is the longest refresh token the cookie holds (GoTrue's are twelve characters; the room is for a future format).
const maxCookieValue = 512

// setCookie puts the refresh token in the cookie: HttpOnly (no script reads it), Secure, SameSite=Strict (the browser sends it only on same-site requests: the first of the three CSRF walls),
// Path=/, no Domain, and a Max-Age of the configured days (renewed at every rotation, because every rotation sets it again).
func (s *Service) setCookie(w http.ResponseWriter, refreshToken string) bool {
	if !tokenText(refreshToken, maxCookieValue) || !cookieSafe(refreshToken) {
		return false // net/http would silently drop the bytes it does not like: a token that is cut is a session that cannot be refreshed, so none is set
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    refreshToken,
		Path:     "/",
		MaxAge:   int(s.maxAge.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
	return true
}

// clearCookie removes the cookie: the same name and attributes with an empty value and Max-Age=0 (a browser matches the cookie to clear by name, domain and path, and refuses to touch a `__Host-`
// cookie from anything that does not have the same attributes).
func (s *Service) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1, // net/http writes Max-Age=0
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

// cookieSafe says whether every byte of v can be written in a Set-Cookie value as it is: net/http's own rule for a value is printable ASCII without a space, a double quote, a comma, a semicolon or a
// backslash.
func cookieSafe(v string) bool {
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c <= 0x20, c >= 0x7f, c == '"', c == ',', c == ';', c == '\\':
			return false
		}
	}
	return true
}

// cookieToken reads the refresh token of the request's cookie. A request with no such cookie, or with a value that cannot be a token, has none.
func cookieToken(r *http.Request) (string, bool) {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return "", false
	}
	if !tokenText(c.Value, maxCookieValue) || !cookieSafe(c.Value) {
		return "", false
	}
	return c.Value, true
}
