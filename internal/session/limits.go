package session

import (
	"net/http"

	"github.com/coldmail-platform/platform/internal/ratelimit"
)

// THE RATE LIMITS OF THE SESSION ROUTES (Phase 8, chunk B4; Docs/security-review.md, "The limits"). The limiter is the platform's (internal/ratelimit); this file says WHERE each class is taken, and the rules are:
//
//   - A limit is taken AFTER the cheap judgements that need no allowance (the media type, the shape of the body, a missing Bearer, the CSRF walls) and BEFORE anything that asks the sign-in service. A
//     request that cannot be a real one never spends anybody's allowance, so a page of another site cannot use up the signed-in user's own by posting at their browser (the cross-site post meets the walls
//     or the media type first, and the allowance is the address's, which is the user's).
//   - The 429 is always ratelimit.Reject: the platform's envelope, the one fixed message, Retry-After in whole seconds, nothing about which limit or whose.
//   - SIGN-IN counts guesses. The token of the address and of the account name are given back when the sign-in worked and when the sign-in service had no verdict (it was down, or it was itself rate
//     limiting): so a person behind a shared address is never held up by their colleagues' successes, and an outage is never a way to run an address out of allowance.
//   - THE ACCOUNT NAME IS HASHED (ratelimit.Set.AccountKey) and is counted whether or not the account exists. The answer to an account that has used up its allowance is the same 429 for a name the
//     platform has never heard of, so the limit says nothing about who has an account; and it is a separate bucket from the address's, so an account somebody is guessing at does not lock out the other
//     accounts of the same address beyond the address's own limit.
//   - A SECOND-FACTOR CODE is six digits, so it is limited per signed-in USER as well as per address (ClassMFAUser): only a token the platform itself verified names the user, never one it merely passed on.
//
// A nil limiter (a service built without one: the tests of the other chunks) limits nothing.

// loginGate takes the two tokens of a sign-in attempt. It returns the keys (to give the tokens back) and false after writing the 429.
func (s *Service) loginGate(w http.ResponseWriter, r *http.Request, identifier string) (ipKey, acctKey string, ok bool) {
	ipKey, acctKey = s.clientIP(r), s.limits.AccountKey(identifier)
	if !s.limits.Gate(ratelimit.ClassLoginIP, w, r, ipKey) {
		return "", "", false
	}
	if !s.limits.Gate(ratelimit.ClassLoginAccount, w, r, acctKey) {
		return "", "", false
	}
	return ipKey, acctKey, true
}

// loginRefund gives the two tokens back: the attempt was not a wrong password.
func (s *Service) loginRefund(ipKey, acctKey string) {
	s.limits.Refund(ratelimit.ClassLoginIP, ipKey)
	s.limits.Refund(ratelimit.ClassLoginAccount, acctKey)
}

// forgotGate takes the address's token and the account name's (a bucket of its own, so a run of failed sign-ins does not spend the recovery allowance).
func (s *Service) forgotGate(w http.ResponseWriter, r *http.Request, identifier string) bool {
	return s.limits.Gate(ratelimit.ClassSessionIP, w, r, s.clientIP(r)) && s.limits.Gate(ratelimit.ClassForgotAccount, w, r, s.limits.AccountKey(identifier))
}

// sessionGate takes the address's token for one of the other routes that asks the sign-in service.
func (s *Service) sessionGate(w http.ResponseWriter, r *http.Request) bool {
	return s.limits.Gate(ratelimit.ClassSessionIP, w, r, s.clientIP(r))
}

// throttleCookieRoute takes the token of a cookie route that has passed the CSRF walls: the refresh has its own class (every page load is one), the sign-out shares the other routes'.
func (s *Service) throttleCookieRoute(w http.ResponseWriter, r *http.Request, pattern string) bool {
	if pattern == "/session/refresh" {
		return s.limits.Gate(ratelimit.ClassRefreshIP, w, r, s.clientIP(r))
	}
	return s.sessionGate(w, r)
}

// statusRecorder remembers the status a handler wrote, so that a token taken before the handler can be given back when it succeeded. It passes everything else through (Unwrap for the response
// controller, Flush).
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 && (code < 100 || code >= 200) {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }
