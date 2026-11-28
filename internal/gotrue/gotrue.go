// Package gotrue is the platform's server-to-server client of GoTrue (Supabase Auth), written by hand on the standard library (Phase 7, chunk C1; Docs/phase-7-spec.md, Part 0). The browser no
// longer talks to GoTrue at all: every sign-in step goes through the platform's own /session routes (internal/session), and this package is what those routes call.
//
// WHAT IT CALLS (GoTrue v2.198, the digest the e2e stack runs; the base address is the GoTrue root, `http://gotrue:9999` or a hosted project's `https://<ref>.supabase.co/auth/v1`, and each route is
// appended to it exactly as given):
//
//	POST /token?grant_type=password         PasswordLogin
//	POST /token?grant_type=refresh_token    Refresh
//	POST /logout?scope=local                Logout          (Bearer: the session's access token)
//	POST /recover                           Recover         (redirect_to in the query)
//	PUT  /user                              UpdatePassword  (Bearer)
//	POST /factors                           MFAEnroll       (Bearer; a TOTP factor, with a friendly name that is unique per call)
//	POST /factors/{id}/challenge            MFAVerify       (Bearer; then ...)
//	POST /factors/{id}/verify               ... the same call; the answer is the NEW token set
//	POST /invite                            Invite          (the SERVICE key; redirect_to in the query)
//
// Every call carries `apikey: <the public anon key>` (the service key stands in for it on the invite, as GoTrue's own admin client does); the access token of a user goes in `Authorization: Bearer` and
// nowhere else.
//
// GOTRUE'S WORDS NEVER LEAVE THIS PACKAGE. Every answer is mapped to the closed set of errors below (Err...). The text of GoTrue's error body is read for ONE purpose, to choose the class, and is then
// dropped: it is never returned, wrapped or logged (the package has no logger), and neither is a token, a password, a code or an address. A transport failure is ErrUnavailable and never carries Go's own
// error text (it holds the address that was dialled). Any answer this package does not know (an unknown 4xx, a 5xx, a redirect, a body that is not what it should be) is ErrUnavailable: it is never
// guessed to be something the user did.
//
// HOW IT CALLS. net/http with a ten second timeout over the whole call (the body included), the system's TLS verification (nothing here turns it off), no proxy, no redirect followed (a redirect is
// refused: it would carry a bearer token to wherever the answer pointed), and a response body read up to 1 MiB (a longer one is ErrUnavailable).
//
// WHAT IT DOES NOT DO. It does not verify a token (internal/auth does that, with GoTrue's keys): the only thing read from an access token is its `aal` claim, to put in the answer for the screen.
package gotrue

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/config"
)

// The closed set of what a call can come to. The messages are fixed words: nothing a caller sent and nothing GoTrue said is in them.
var (
	// ErrInvalidCredentials: the address and password are not accepted (a wrong password, an unknown address, an address that is not confirmed or is banned: ONE answer for every cause).
	ErrInvalidCredentials = errors.New("gotrue: the credentials are not accepted")
	// ErrSessionExpired: the session behind the refresh token or the access token has ended (the token is unknown, already used, revoked or expired).
	ErrSessionExpired = errors.New("gotrue: the session has ended")
	// ErrWeakPassword: the new password is not accepted (too short, too weak, or the same as the old one).
	ErrWeakPassword = errors.New("gotrue: the password is not accepted")
	// ErrRateLimited: GoTrue is asking the caller to slow down.
	ErrRateLimited = errors.New("gotrue: too many requests")
	// ErrUnavailable: GoTrue could not be asked, failed, or answered something this package does not know.
	ErrUnavailable = errors.New("gotrue: the sign-in service is unavailable")
	// ErrLinkInvalid: the link (an invite or recovery link, or its tokens) is not valid any more.
	ErrLinkInvalid = errors.New("gotrue: the link is not valid")
	// ErrMFACodeInvalid: the one-time code was not accepted (wrong, expired, or the factor is not the caller's).
	ErrMFACodeInvalid = errors.New("gotrue: the code is not valid")
	// ErrAlreadyRegistered: the address already has a login.
	ErrAlreadyRegistered = errors.New("gotrue: the address is already registered")
	// ErrNotConfigured: the client has no address (or no anon key) to call.
	ErrNotConfigured = errors.New("gotrue: not configured")
)

// The bounds of a call.
const (
	// callTimeout bounds one whole call to GoTrue, its response body included.
	callTimeout = 10 * time.Second
	// maxResponse is the largest answer read: a token set or an error is a few kilobytes.
	maxResponse int64 = 1 << 20
	// maxToken is the longest token accepted from the caller or from GoTrue (an access token is about a kilobyte).
	maxToken = 8192
	// maxPassword and maxEmail bound what is sent: a password is hashed by bcrypt (72 bytes are used) and an address is at most 254 characters.
	maxPassword = 1024
	maxEmail    = 320
)

// Factor is a second factor of the user, as GoTrue lists it in the user object.
type Factor struct {
	ID     string
	Type   string // "totp"
	Status string // "verified" or "unverified"
}

// TokenSet is what a sign-in, a refresh or an MFA verification gives.
type TokenSet struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int    // seconds, as GoTrue says (3600 when it says nothing usable)
	AAL          string // the `aal` claim of the access token, read WITHOUT verifying it: "aal1" or "aal2" ("aal1" when the token does not say)
	Factors      []Factor
}

// Enrollment is a TOTP factor that was just created and is not verified yet.
type Enrollment struct {
	FactorID string
	Secret   string // the shared secret, for typing into an authenticator
	URI      string // the otpauth:// URI
	QRSVG    string // the QR code as SVG markup (GoTrue's own; its data: URL prefix is removed)
}

// Config is what the client is built from: the three dials, as internal/config loaded them.
type Config struct {
	BaseURL    string        // PLATFORM_GOTRUE_URL
	AnonKey    string        // PLATFORM_PUBLIC_SUPABASE_ANON_KEY (public; sent as `apikey`)
	ServiceKey config.Secret // PLATFORM_GOTRUE_SERVICE_KEY (the invite only); empty means invitations are not available
}

// Client is the GoTrue client. It holds nothing that changes after New, so it is safe for concurrent use.
type Client struct {
	base    string
	anon    string
	service config.Secret
	http    *http.Client
}

// New builds the client. An empty base address is ErrNotConfigured; an address or key the dials' own rules refuse is a plain error that names no value.
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" {
		return nil, ErrNotConfigured
	}
	base, ok := cleanBase(cfg.BaseURL)
	if !ok {
		return nil, errors.New("gotrue: the base address is not an http or https URL with a host and no credentials, query or fragment")
	}
	if cfg.AnonKey != "" && !config.ValidAnonKey(cfg.AnonKey) {
		return nil, errors.New("gotrue: the anon key is not printable ASCII without spaces")
	}
	if k := cfg.ServiceKey.Reveal(); k != "" && !config.ValidAnonKey(k) {
		return nil, errors.New("gotrue: the service key is not printable ASCII without spaces")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // the sign-in service is called directly, as the modules are
	return &Client{
		base:    base,
		anon:    cfg.AnonKey,
		service: cfg.ServiceKey,
		http: &http.Client{
			Timeout:       callTimeout,
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // refused: the 3xx is then an unknown answer
		},
	}, nil
}

// cleanBase accepts an absolute http or https URL with a host and no credentials, query or fragment, and returns it without trailing slashes.
func cleanBase(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Hostname() == "" {
		return "", false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	return strings.TrimRight(raw, "/"), true
}

// HasServiceKey says whether invitations can be sent.
func (c *Client) HasServiceKey() bool { return c != nil && c.service.Reveal() != "" }

var _ admin.Inviter = (*Client)(nil)

// ---- the wire --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

// reply is one answer of GoTrue: its status and its body (at most maxResponse bytes).
type reply struct {
	status int
	body   []byte
}

// request is one call. bearer is the token of the Authorization header ("" for none); apikey is the key of the apikey header.
type request struct {
	method, path string
	query        url.Values
	bearer       string
	apikey       string
	body         any
}

// send makes one call and returns the answer, whatever its status. The only errors are ErrUnavailable (the call could not be made, a redirect, a body over the cap) and the caller's own context error.
func (c *Client) send(ctx context.Context, r request) (reply, error) {
	var rdr io.Reader
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return reply{}, ErrUnavailable // not reachable: the bodies below are strings
		}
		rdr = bytes.NewReader(b)
	}
	target := c.base + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target, rdr)
	if err != nil {
		return reply{}, ErrUnavailable
	}
	req.Header.Set("Accept", "application/json")
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.apikey != "" {
		req.Header.Set("apikey", r.apikey)
	}
	if r.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+r.bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return reply{}, ctx.Err()
		}
		return reply{}, ErrUnavailable // Go's own error holds the address that was dialled: it is dropped here
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || int64(len(body)) > maxResponse {
		return reply{}, ErrUnavailable
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return reply{}, ErrUnavailable // a redirect is never followed, and what it says is not an answer
	}
	return reply{status: resp.StatusCode, body: body}, nil
}

func ok2xx(status int) bool { return status >= 200 && status < 300 }

// ---- classifying an answer -------------------------------------------------------------------------------------------------------------------------------------------------------------

// kind is what GoTrue's refusal means, before a method decides which of the package's errors it is for that method. It is the only thing kept of an error body.
type kind int

const (
	kUnknown     kind = iota // an answer this package does not know
	kCredentials             // the address or password is wrong, or the address is not confirmed
	kBanned                  // the user is banned
	kSessionGone             // the token (refresh or access) is unknown, used, revoked or expired
	kWeak                    // the password is not acceptable
	kRate                    // slow down
	kLink                    // a one-time link or its flow is spent or expired
	kMFACode                 // the one-time code is wrong or its challenge expired
	kExists                  // the address is registered
	kBad                     // the request was malformed or a field was refused (validation)
	kAuth                    // 401 or 403 with a code this package does not know
	kServer                  // 5xx
)

// classify reads an error answer. The body is looked at for GoTrue's machine code (error_code, or the older `error`) and, when there is none, for a few words of its text; it is never kept.
func classify(status int, body []byte) kind {
	if status >= 500 {
		return kServer
	}
	var m map[string]any
	_ = json.Unmarshal(body, &m) // a body that is not an object is an answer without a code: only its status counts
	str := func(key string) string {
		s, _ := m[key].(string)
		return s
	}
	code := str("error_code")
	legacy := str("error")
	text := strings.ToLower(strings.Join([]string{str("msg"), str("message"), str("error_description")}, " "))

	if status == http.StatusTooManyRequests {
		return kRate
	}
	switch code {
	case "over_request_rate_limit", "over_email_send_rate_limit", "over_sms_send_rate_limit":
		return kRate
	case "invalid_credentials", "user_not_found", "email_not_confirmed", "phone_not_confirmed":
		return kCredentials
	case "user_banned":
		return kBanned
	case "refresh_token_not_found", "refresh_token_already_used", "session_not_found", "session_expired", "bad_jwt", "no_authorization", "not_authenticated", "insufficient_aal":
		return kSessionGone
	case "weak_password", "same_password":
		return kWeak
	case "otp_expired", "otp_disabled", "flow_state_expired", "flow_state_not_found", "bad_oauth_callback", "bad_code_verifier":
		return kLink
	case "mfa_verification_failed", "mfa_verification_rejected", "mfa_challenge_expired", "mfa_factor_not_found", "mfa_ip_address_mismatch":
		return kMFACode
	case "email_exists", "user_already_exists", "phone_exists", "identity_already_exists":
		return kExists
	case "validation_failed", "bad_json", "email_address_invalid", "email_address_not_authorized":
		return kBad
	}
	if code == "" {
		switch legacy {
		case "invalid_grant":
			if strings.Contains(text, "invalid login credentials") {
				return kCredentials
			}
			return kSessionGone
		case "invalid_request", "invalid_json":
			return kBad
		}
		switch {
		case strings.Contains(text, "invalid login credentials"), strings.Contains(text, "email not confirmed"):
			return kCredentials
		case strings.Contains(text, "already been registered"), strings.Contains(text, "already registered"):
			return kExists
		case strings.Contains(text, "refresh token"):
			return kSessionGone
		case strings.Contains(text, "password") && (strings.Contains(text, "weak") || strings.Contains(text, "at least") || strings.Contains(text, "should contain")):
			return kWeak
		case strings.Contains(text, "invalid totp"):
			return kMFACode
		case strings.Contains(text, "rate limit"):
			return kRate
		}
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return kAuth
	}
	return kUnknown
}

// ---- the token set ---------------------------------------------------------------------------------------------------------------------------------------------------------------------

type factorWire struct {
	ID     string `json:"id"`
	Type   string `json:"factor_type"`
	Status string `json:"status"`
}

type tokensWire struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	User         struct {
		Factors []factorWire `json:"factors"`
	} `json:"user"`
}

var (
	uuidRe       = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	factorWordRe = regexp.MustCompile(`^[a-z_]{1,20}$`)
)

// tokenSetOf reads a successful sign-in, refresh or verification. A body that is not a token set (no access token, no refresh token) is ErrUnavailable.
func tokenSetOf(body []byte) (TokenSet, error) {
	var w tokensWire
	if err := json.Unmarshal(body, &w); err != nil {
		return TokenSet{}, ErrUnavailable
	}
	if !plausibleToken(w.AccessToken) || w.RefreshToken == "" || len(w.RefreshToken) > maxToken {
		return TokenSet{}, ErrUnavailable
	}
	ts := TokenSet{AccessToken: w.AccessToken, RefreshToken: w.RefreshToken, ExpiresIn: w.ExpiresIn, AAL: accessTokenAAL(w.AccessToken)}
	if ts.ExpiresIn <= 0 || ts.ExpiresIn > 7*24*3600 {
		ts.ExpiresIn = 3600
	}
	if ts.AAL == "" {
		ts.AAL = "aal1"
	}
	for _, f := range w.User.Factors {
		// only well-formed members are passed on: the screen shows ids and two words, and nothing else of GoTrue's user object
		if uuidRe.MatchString(f.ID) && factorWordRe.MatchString(f.Type) && factorWordRe.MatchString(f.Status) {
			ts.Factors = append(ts.Factors, Factor{ID: f.ID, Type: f.Type, Status: f.Status})
		}
	}
	return ts, nil
}

// plausibleToken says whether s has the shape of a JWT (three dot-separated parts) and a sane size.
func plausibleToken(s string) bool {
	return s != "" && len(s) <= maxToken && strings.Count(s, ".") == 2 && !strings.ContainsAny(s, " \t\r\n")
}

// accessTokenAAL reads the `aal` claim of a JWT's payload WITHOUT verifying the token: the platform verifies tokens elsewhere (internal/auth), and this value is only what the screen is told.
func accessTokenAAL(tok string) string {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var p struct {
		AAL string `json:"aal"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return ""
	}
	switch p.AAL {
	case "aal1", "aal2", "aal3":
		return p.AAL
	}
	return ""
}

// ---- the methods -----------------------------------------------------------------------------------------------------------------------------------------------------------------------

func (c *Client) ready() error {
	if c == nil || c.base == "" || c.anon == "" {
		return ErrNotConfigured
	}
	return nil
}

func validText(s string, limit int) bool {
	if s == "" || len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// tokenCall is the one shape of PasswordLogin and Refresh: a /token grant whose answer is a token set. fail says what a refusal means for that grant.
func (c *Client) tokenCall(ctx context.Context, grant string, body any, fail func(kind) error) (TokenSet, error) {
	r, err := c.send(ctx, request{method: http.MethodPost, path: "/token", query: url.Values{"grant_type": {grant}}, apikey: c.anon, body: body})
	if err != nil {
		return TokenSet{}, err
	}
	if !ok2xx(r.status) {
		return TokenSet{}, fail(classify(r.status, r.body))
	}
	return tokenSetOf(r.body)
}

// PasswordLogin signs in with an address and a password. Every cause of a wrong sign-in is ErrInvalidCredentials; ErrRateLimited and ErrUnavailable are the only other answers.
func (c *Client) PasswordLogin(ctx context.Context, email, password string) (TokenSet, error) {
	if err := c.ready(); err != nil {
		return TokenSet{}, err
	}
	if !validText(email, maxEmail) || password == "" || len(password) > maxPassword {
		return TokenSet{}, ErrInvalidCredentials // never sent: GoTrue would refuse it the same way
	}
	return c.tokenCall(ctx, "password", map[string]string{"email": email, "password": password}, func(k kind) error {
		switch k {
		case kCredentials, kBanned, kBad:
			return ErrInvalidCredentials
		case kRate:
			return ErrRateLimited
		}
		return ErrUnavailable
	})
}

// Refresh exchanges a refresh token for a new token set (GoTrue rotates the refresh token). A token that is unknown, already used, revoked or belongs to a banned user is ErrSessionExpired.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (TokenSet, error) {
	if err := c.ready(); err != nil {
		return TokenSet{}, err
	}
	if refreshToken == "" || len(refreshToken) > maxToken {
		return TokenSet{}, ErrSessionExpired
	}
	return c.tokenCall(ctx, "refresh_token", map[string]string{"refresh_token": refreshToken}, func(k kind) error {
		switch k {
		case kSessionGone, kBanned, kCredentials, kBad, kLink:
			return ErrSessionExpired
		case kRate:
			return ErrRateLimited
		}
		return ErrUnavailable
	})
}

// Logout revokes the session of the access token (scope=local: this session only). A session that is already gone is ErrSessionExpired, which a caller that is signing out treats as done.
func (c *Client) Logout(ctx context.Context, accessToken string) error {
	if err := c.ready(); err != nil {
		return err
	}
	if !plausibleToken(accessToken) {
		return ErrSessionExpired
	}
	r, err := c.send(ctx, request{method: http.MethodPost, path: "/logout", query: url.Values{"scope": {"local"}}, apikey: c.anon, bearer: accessToken})
	if err != nil {
		return err
	}
	if ok2xx(r.status) {
		return nil
	}
	switch classify(r.status, r.body) {
	case kSessionGone, kAuth, kBanned:
		return ErrSessionExpired
	case kRate:
		return ErrRateLimited
	}
	return ErrUnavailable
}

// validRedirect says whether a redirect_to is an absolute http or https URL of a sane size (it is the platform's own address, from its configuration, or the lead's call).
func validRedirect(s string) bool {
	if !validText(s, 2048) || strings.ContainsAny(s, " \t") {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// Recover asks GoTrue to mail a recovery link. redirectTo, when it is not empty, is where the link ends (GoTrue allows only its own configured addresses). GoTrue answers 200 whether or not the address
// has an account; the errors are: ErrInvalidCredentials when GoTrue refuses the address itself (malformed, unknown, banned: the caller must NOT tell the user), ErrRateLimited, ErrUnavailable.
func (c *Client) Recover(ctx context.Context, email, redirectTo string) error {
	if err := c.ready(); err != nil {
		return err
	}
	if !validText(email, maxEmail) {
		return ErrInvalidCredentials
	}
	q := url.Values{}
	if redirectTo != "" {
		if !validRedirect(redirectTo) {
			return ErrUnavailable // the platform's own configured address is wrong: not the user's doing
		}
		q.Set("redirect_to", redirectTo)
	}
	r, err := c.send(ctx, request{method: http.MethodPost, path: "/recover", query: q, apikey: c.anon, body: map[string]string{"email": email}})
	if err != nil {
		return err
	}
	if ok2xx(r.status) {
		return nil
	}
	switch classify(r.status, r.body) {
	case kCredentials, kBanned, kBad, kExists:
		return ErrInvalidCredentials
	case kRate:
		return ErrRateLimited
	}
	return ErrUnavailable
}

// UpdatePassword sets the password of the user the access token belongs to (PUT /user). A password GoTrue will not take is ErrWeakPassword; an access token it does not accept is ErrSessionExpired.
func (c *Client) UpdatePassword(ctx context.Context, accessToken, password string) error {
	if err := c.ready(); err != nil {
		return err
	}
	if !plausibleToken(accessToken) {
		return ErrSessionExpired
	}
	if password == "" || len(password) > maxPassword {
		return ErrWeakPassword
	}
	r, err := c.send(ctx, request{method: http.MethodPut, path: "/user", apikey: c.anon, bearer: accessToken, body: map[string]string{"password": password}})
	if err != nil {
		return err
	}
	if ok2xx(r.status) {
		return nil
	}
	switch classify(r.status, r.body) {
	case kWeak, kBad:
		return ErrWeakPassword
	case kSessionGone, kAuth, kBanned, kLink:
		return ErrSessionExpired
	case kRate:
		return ErrRateLimited
	}
	return ErrUnavailable
}

// randomName returns a name that is unique per call: GoTrue refuses a second factor with the name of one the user already has.
func randomName() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "totp-" + hex.EncodeToString(b[:])
}

// maxQRSVGBytes is the largest SVG picture of a QR code that is passed on. GoTrue draws one <rect> per dark module (SVGo, goqrsvg), so a code of the size an otpauth address needs at error
// correction H is well over a hundred kilobytes: a cap of 256 KiB (the first guess) left the picture out in the first runner run. The reply of GoTrue is itself read to at most 1 MiB.
const maxQRSVGBytes = 900 << 10

// svgOf turns GoTrue's `qr_code` (a `data:image/svg+xml;utf-8,<svg ...>` URL) into the SVG markup, or "" when it is not an SVG document: a screen that cannot show the code still has the secret
// and the URI to type or paste.
func svgOf(qr string) string {
	s := qr
	if strings.HasPrefix(s, "data:") {
		i := strings.IndexByte(s, ',')
		if i < 0 || !strings.Contains(s[:i], "image/svg+xml") {
			return ""
		}
		s = s[i+1:]
		if strings.HasPrefix(s, "%3C") || strings.HasPrefix(s, "%3c") {
			if d, err := url.PathUnescape(s); err == nil {
				s = d
			}
		}
	}
	s = strings.TrimSpace(s)
	// An SVG document may open with an XML declaration or a doctype (the first run against the real GoTrue found its picture empty for that reason): the picture is what starts at <svg, and only
	// when that is all the prolog was. A document that is anything else is still left out.
	if strings.HasPrefix(s, "<?xml") || strings.HasPrefix(s, "<!DOCTYPE") || strings.HasPrefix(s, "<!doctype") {
		if i := strings.Index(s, "<svg"); i > 0 {
			s = s[i:]
		}
	}
	if !strings.HasPrefix(s, "<svg") || !strings.Contains(s, "</svg>") || len(s) > maxQRSVGBytes {
		return ""
	}
	return s
}

// MFAEnroll creates a TOTP factor for the user of the access token and returns what an authenticator needs. The factor stays unverified until MFAVerify succeeds with a code from it.
func (c *Client) MFAEnroll(ctx context.Context, accessToken string) (Enrollment, error) {
	if err := c.ready(); err != nil {
		return Enrollment{}, err
	}
	if !plausibleToken(accessToken) {
		return Enrollment{}, ErrSessionExpired
	}
	r, err := c.send(ctx, request{method: http.MethodPost, path: "/factors", apikey: c.anon, bearer: accessToken,
		body: map[string]string{"factor_type": "totp", "friendly_name": randomName()}})
	if err != nil {
		return Enrollment{}, err
	}
	if !ok2xx(r.status) {
		switch classify(r.status, r.body) {
		case kSessionGone, kAuth, kBanned:
			return Enrollment{}, ErrSessionExpired
		case kRate:
			return Enrollment{}, ErrRateLimited
		}
		return Enrollment{}, ErrUnavailable
	}
	var w struct {
		ID   string `json:"id"`
		TOTP struct {
			QRCode string `json:"qr_code"`
			Secret string `json:"secret"`
			URI    string `json:"uri"`
		} `json:"totp"`
	}
	if json.Unmarshal(r.body, &w) != nil || !uuidRe.MatchString(w.ID) || !validText(w.TOTP.Secret, 512) || !validText(w.TOTP.URI, 2048) {
		return Enrollment{}, ErrUnavailable
	}
	return Enrollment{FactorID: w.ID, Secret: w.TOTP.Secret, URI: w.TOTP.URI, QRSVG: svgOf(w.TOTP.QRCode)}, nil
}

// MFAVerify checks a code of the factor: it opens a challenge and answers it (two calls), and returns the NEW token set, whose access token is aal2. A wrong code, an expired challenge and a factor
// that is not the user's are all ErrMFACodeInvalid.
func (c *Client) MFAVerify(ctx context.Context, accessToken, factorID, code string) (TokenSet, error) {
	if err := c.ready(); err != nil {
		return TokenSet{}, err
	}
	if !plausibleToken(accessToken) {
		return TokenSet{}, ErrSessionExpired
	}
	if !uuidRe.MatchString(factorID) { // the id becomes part of a path: only a UUID gets there
		return TokenSet{}, ErrMFACodeInvalid
	}
	if !validText(code, 16) {
		return TokenSet{}, ErrMFACodeInvalid
	}
	fail := func(k kind) error {
		switch k {
		case kMFACode, kBad:
			return ErrMFACodeInvalid
		case kSessionGone, kAuth, kBanned:
			return ErrSessionExpired
		case kRate:
			return ErrRateLimited
		}
		return ErrUnavailable
	}
	ch, err := c.send(ctx, request{method: http.MethodPost, path: "/factors/" + factorID + "/challenge", apikey: c.anon, bearer: accessToken})
	if err != nil {
		return TokenSet{}, err
	}
	if !ok2xx(ch.status) {
		return TokenSet{}, fail(classify(ch.status, ch.body))
	}
	var cw struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(ch.body, &cw) != nil || !uuidRe.MatchString(cw.ID) {
		return TokenSet{}, ErrUnavailable
	}
	v, err := c.send(ctx, request{method: http.MethodPost, path: "/factors/" + factorID + "/verify", apikey: c.anon, bearer: accessToken,
		body: map[string]string{"challenge_id": cw.ID, "code": code}})
	if err != nil {
		return TokenSet{}, err
	}
	if !ok2xx(v.status) {
		return TokenSet{}, fail(classify(v.status, v.body))
	}
	return tokenSetOf(v.body)
}

// Invite asks GoTrue's admin route to invite an address (it mails the link) and returns the new login's id. It needs the service key: without one, and whenever GoTrue cannot be asked, fails or
// refuses the key, the error is admin.ErrInviteUnavailable; an address that already has a login is admin.ErrAlreadyExists; an address GoTrue refuses as malformed is an admin.ValidationError.
// redirectTo, when it is not empty, is where the invite link ends. Nothing GoTrue said is in an error: only which of these it was (and, for the unavailable ones, a fixed word for why).
func (c *Client) Invite(ctx context.Context, email, redirectTo string) (string, error) {
	if c == nil || c.base == "" || c.service.Reveal() == "" {
		return "", fmt.Errorf("%w: no service key is configured", admin.ErrInviteUnavailable)
	}
	if !validText(email, maxEmail) || strings.ContainsAny(email, " \t") {
		return "", admin.Invalid("email", "invalid")
	}
	q := url.Values{}
	if redirectTo != "" {
		if !validRedirect(redirectTo) {
			return "", fmt.Errorf("%w: the redirect address is not valid", admin.ErrInviteUnavailable)
		}
		q.Set("redirect_to", redirectTo)
	}
	key := c.service.Reveal()
	r, err := c.send(ctx, request{method: http.MethodPost, path: "/invite", query: q, apikey: key, bearer: key, body: map[string]string{"email": email}})
	if err != nil {
		return "", fmt.Errorf("%w: the service could not be reached", admin.ErrInviteUnavailable)
	}
	if !ok2xx(r.status) {
		switch classify(r.status, r.body) {
		case kExists:
			return "", admin.ErrAlreadyExists
		case kBad:
			return "", admin.Invalid("email", "invalid")
		case kAuth, kSessionGone:
			return "", fmt.Errorf("%w: the service key was not accepted", admin.ErrInviteUnavailable)
		case kRate:
			return "", fmt.Errorf("%w: the service is rate limited", admin.ErrInviteUnavailable)
		}
		return "", fmt.Errorf("%w: the service failed", admin.ErrInviteUnavailable)
	}
	var w struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(r.body, &w) != nil || !uuidRe.MatchString(w.ID) {
		return "", fmt.Errorf("%w: the answer has no user id", admin.ErrInviteUnavailable)
	}
	return strings.ToLower(w.ID), nil
}
