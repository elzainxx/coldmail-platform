package m3

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coldmail-platform/platform/internal/adapters/sendapi"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// The account surface the user app needs (research m3 section 8; Domain A, under /v1/send-byo/accounts): list, get, create, the test button, bulk add and an account's events. Every
// route is tenant scoped: user_id is in the body of create and bulk add and in the query of everything else, and every account an answer names must be the Client's tenant's.
//
// Delete (the module's SOFT delete, 204) is here since Phase 6 A4 because the accounts screen removes an account; it has no recorded answer yet (UncoveredRoutes says so).
//
// Not covered, deliberately: change (PATCH), the lifecycle verbs (disable, enable, pause, unpause, unquarantine), test-send, settings, usage and notifications. They are
// pass-throughs the user app does not need to SEE account state; the lead adds one when a screen needs it, on the same helpers.

// The route labels of the account surface (the `Route` of a modclient request and of an error).
const (
	routeList   = "m3.accounts.list"
	routeGet    = "m3.accounts.get"
	routeCreate = "m3.accounts.create"
	routeTest   = "m3.accounts.test"
	routeBulk   = "m3.accounts.bulk"
	routeEvents = "m3.accounts.events"
	routeDelete = "m3.accounts.delete"
)

// The routes as the contracts name them: the method and the path template (never a real URL).
const (
	RouteAccountsList   = "GET /v1/send-byo/accounts"
	RouteAccountsGet    = "GET /v1/send-byo/accounts/{id}"
	RouteAccountsCreate = "POST /v1/send-byo/accounts"
	RouteAccountsTest   = "POST /v1/send-byo/accounts/{id}/test"
	RouteAccountsBulk   = "POST /v1/send-byo/accounts/bulk"
	RouteAccountsEvents = "GET /v1/send-byo/accounts/{id}/events"
	// RouteAccountsDelete is the module's soft delete of an account (Phase 6 A4). It has no contract yet: UncoveredRoutes names it with the reason.
	RouteAccountsDelete = "DELETE /v1/send-byo/accounts/{id}"
)

const (
	pathAccounts = "/v1/send-byo/accounts"
	// PageLimit is the page size asked of a list: the module's maximum (it clamps silently above it).
	PageLimit      = 200
	maxCursorBytes = 1024
	// MaxPages bounds a walk of a list: with PageLimit it is two hundred thousand accounts, far above the account count cap; a module whose cursor never ends is a Contract error.
	MaxPages = 1000
)

var (
	// ErrAccountDuplicate: the user already has an account with this host and username (create's 409 that names smtp_username). The first call may have created it: list before retrying.
	ErrAccountDuplicate = errors.New("m3: the user already has an account with this SMTP host and username")
	// ErrActionUnavailable: module 3 answered 409 to the test button or to a bulk add. On those two routes the only cause of a 409 is the user's suspension (the module's one fixed sentence,
	// "not available for your account right now", which deliberately does not say why); the adapter names the route's only cause as "unavailable", not as "suspended".
	ErrActionUnavailable = errors.New("m3: module 3 refuses this account action for this user right now")
	// ErrHostForbidden: the module refused the SMTP host the user named, or the address it resolves to, as a destination it will not connect to (its destination guard, Phase 3 close-out C4: a
	// special-purpose address such as loopback, private, link-local or the cloud metadata address). It is carried by the 400 `validation_failed` whose details name {smtp_host, forbidden_value}
	// (create, and a bulk row through BulkRow.Err) and by VerifyCode.HostRefusal for the code `verify_host_not_allowed` (the same refusal at connect time); both also unwrap to a Refused
	// modclient error. Nothing was created. The module says neither the address nor the range, and neither does this error.
	ErrHostForbidden = errors.New("m3: the module refuses this SMTP host as a destination")
)

// ---- the account object ------------------------------------------------------------------------------------------------

// Account is one of the user's sender accounts as module 3 reports it. The secret, the ciphertext, the nonce and the key id are never returned by the module, and nothing here could hold
// them: HasCredential is all there is.
type Account struct {
	ID            string
	UserID        string
	SMTPHost      string
	SMTPPort      int
	SMTPUsername  string
	FromAddress   string
	FromName      *string
	HasCredential bool

	Paused bool
	// PauseReason is "daily_limit", "throttle" or "manual" while paused, "" when not paused, "unrecognised" for a word the adapter does not know.
	PauseReason string
	Quarantined bool
	// QuarantineReason is "auth_failure", "consecutive_failures", "failure_rate" or "manual" while quarantined, "" otherwise, "unrecognised" for another word.
	QuarantineReason string
	QuarantinedAt    *time.Time
	Disabled         bool

	Verification  AccountVerification
	FromAlignment AccountAlignment

	DailyLimit int
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// AccountVerification is the credential check of an account.
type AccountVerification struct {
	State      VerificationState
	VerifiedAt *time.Time
	VerifyAt   *time.Time
	// Code says why the last check failed ("" when it did not).
	Code VerifyCode
	// SMTPResponse is the mail provider's own (scrubbed) answer to the last check: the provider's words, not the module's, bounded to MaxProviderTextBytes.
	SMTPResponse *string
}

// AccountAlignment is the From-gate verdict on the account's from address.
type AccountAlignment struct {
	State AlignmentState
	// DMARCPolicy is the policy found ("none", "quarantine", "reject") or "".
	DMARCPolicy string
	CheckedAt   *time.Time
	// Message is the module's user-facing sentence for the verdict (its copy ledger), bounded to MaxProviderTextBytes.
	Message        *string
	AcknowledgedAt *time.Time
}

// MaxProviderTextBytes bounds every piece of free text the adapter carries from the module: the provider's SMTP answer and the module's own user-facing alignment sentence.
const MaxProviderTextBytes = 2000

// accountShape is what an account object is decoded with (single account, a list element, the create answer). It is built from the handlers' own types (accountResource), NOT from
// `describe.schemas`, which declares the account flat where the module nests status, verification and from_alignment.
var accountShape = modclient.Object(
	modclient.Req("id", modclient.Str), modclient.Req("user_id", modclient.Str),
	modclient.Req("smtp_host", modclient.Str), modclient.Req("smtp_port", modclient.Int), modclient.Req("smtp_username", modclient.Str),
	modclient.Req("from_address", modclient.Str), modclient.Req("from_name", modclient.Str.OrNull()), modclient.Req("has_credential", modclient.Bool),
	modclient.Req("status", modclient.Object(
		modclient.Req("paused", modclient.Bool), modclient.Req("pause_reason", modclient.Str.OrNull()), modclient.Req("quarantined", modclient.Bool),
		modclient.Opt("quarantine_reason", modclient.Str.OrNull()), modclient.Opt("quarantined_at", modclient.Str.OrNull()), modclient.Req("disabled", modclient.Bool),
	)),
	modclient.Req("verification", modclient.Object(
		modclient.Req("state", modclient.Str), modclient.Opt("verified_at", modclient.Str.OrNull()), modclient.Opt("verify_at", modclient.Str.OrNull()),
		modclient.Opt("code", modclient.Str.OrNull()), modclient.Opt("smtp_response", modclient.Str.OrNull()),
	)),
	modclient.Req("from_alignment", modclient.Object(
		modclient.Req("state", modclient.Str), modclient.Opt("dmarc_policy", modclient.Str.OrNull()), modclient.Opt("checked_at", modclient.Str.OrNull()),
		modclient.Opt("last_attempt_at", modclient.Str.OrNull()), modclient.Opt("last_attempt_error", modclient.Str.OrNull()), modclient.Opt("message", modclient.Str.OrNull()),
		modclient.Opt("acknowledged_at", modclient.Str.OrNull()),
	)),
	modclient.Req("daily_limit", modclient.Int), modclient.Req("created_at", modclient.Str), modclient.Req("updated_at", modclient.Str),
)

// accountListShape is the list answer: {"items": [...], "next_cursor": ...}.
//
// It is built from the handlers' own types, and since the Phase 3 close-out (C6) describe.schemas agrees with them (the list key is `items`, an account is nested): nothing is special about it any more.
var accountListShape = modclient.Object(
	modclient.Req("items", modclient.ArrayOf(accountShape)),
	modclient.Req("next_cursor", modclient.Str.OrNull()),
)

type wireAccount struct {
	ID            string  `json:"id"`
	UserID        string  `json:"user_id"`
	SMTPHost      string  `json:"smtp_host"`
	SMTPPort      int     `json:"smtp_port"`
	SMTPUsername  string  `json:"smtp_username"`
	FromAddress   string  `json:"from_address"`
	FromName      *string `json:"from_name"`
	HasCredential bool    `json:"has_credential"`
	Status        struct {
		Paused           bool    `json:"paused"`
		PauseReason      *string `json:"pause_reason"`
		Quarantined      bool    `json:"quarantined"`
		QuarantineReason *string `json:"quarantine_reason"`
		QuarantinedAt    *string `json:"quarantined_at"`
		Disabled         bool    `json:"disabled"`
	} `json:"status"`
	Verification struct {
		State        string  `json:"state"`
		VerifiedAt   *string `json:"verified_at"`
		VerifyAt     *string `json:"verify_at"`
		Code         *string `json:"code"`
		SMTPResponse *string `json:"smtp_response"`
	} `json:"verification"`
	FromAlignment struct {
		State          string  `json:"state"`
		DMARCPolicy    *string `json:"dmarc_policy"`
		CheckedAt      *string `json:"checked_at"`
		Message        *string `json:"message"`
		AcknowledgedAt *string `json:"acknowledged_at"`
		// last_attempt_error is NOT read: it holds the From-gate's raw DNS error text, which the adapter never passes on.
	} `json:"from_alignment"`
	DailyLimit int    `json:"daily_limit"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

func at(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// instant reads a timestamp. The module spells its account timestamps to the second ("2026-11-17T12:00:01Z"); an RFC 3339 reader serves with or without a fraction.
func instant(resp *modclient.Response, route, path, key string, s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, contract(resp, route, at(path, key), "the value is not an RFC 3339 instant")
	}
	return t, nil
}

func optInstant(resp *modclient.Response, route, path, key string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	t, err := instant(resp, route, path, key, *s)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// providerText bounds a piece of free text from the module: valid UTF-8, at most MaxProviderTextBytes.
func providerText(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.ToValidUTF8(*s, "")
	if len(v) > MaxProviderTextBytes {
		v = strings.ToValidUTF8(v[:MaxProviderTextBytes], "")
	}
	return &v
}

func word(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// account turns one decoded wire account into an Account, refusing an id that is not a uuid, an account of another tenant and an unreadable timestamp.
func (c *Client) account(resp *modclient.Response, route, path string, w *wireAccount) (Account, error) {
	if !sendapi.CanonicalUUID(w.ID) {
		return Account{}, contract(resp, route, at(path, "id"), "the account id is not a lower-case uuid")
	}
	if !strings.EqualFold(w.UserID, c.UserID()) {
		return Account{}, contract(resp, route, at(path, "user_id"), "the account belongs to another tenant than the one asked for")
	}
	created, err := instant(resp, route, path, "created_at", w.CreatedAt)
	if err != nil {
		return Account{}, err
	}
	updated, err := instant(resp, route, path, "updated_at", w.UpdatedAt)
	if err != nil {
		return Account{}, err
	}
	a := Account{
		ID: w.ID, UserID: w.UserID, SMTPHost: w.SMTPHost, SMTPPort: w.SMTPPort, SMTPUsername: w.SMTPUsername, FromAddress: w.FromAddress, FromName: w.FromName,
		HasCredential: w.HasCredential, Paused: w.Status.Paused, Quarantined: w.Status.Quarantined, Disabled: w.Status.Disabled, DailyLimit: w.DailyLimit,
		CreatedAt: created, UpdatedAt: updated,
	}
	if w.Status.PauseReason != nil {
		a.PauseReason = pauseReason(*w.Status.PauseReason)
	}
	if w.Status.QuarantineReason != nil {
		a.QuarantineReason = quarantineReason(*w.Status.QuarantineReason)
	}
	if a.QuarantinedAt, err = optInstant(resp, route, at(path, "status"), "quarantined_at", w.Status.QuarantinedAt); err != nil {
		return Account{}, err
	}
	// the closed vocabularies of the user surface (Phase 3 close-out C3): a word outside one is a Contract error naming the key, never a guess, and nothing of it is carried
	v := &a.Verification
	var ok bool
	if v.State, ok = verificationState(w.Verification.State); !ok {
		return Account{}, contract(resp, route, at(path, "verification.state"), "the verification state is not one of the module's closed set")
	}
	if v.Code, ok = verifyCode(word(w.Verification.Code)); !ok {
		return Account{}, contract(resp, route, at(path, "verification.code"), "the verification code is not one of the module's closed set")
	}
	v.SMTPResponse = providerText(w.Verification.SMTPResponse)
	if v.VerifiedAt, err = optInstant(resp, route, at(path, "verification"), "verified_at", w.Verification.VerifiedAt); err != nil {
		return Account{}, err
	}
	if v.VerifyAt, err = optInstant(resp, route, at(path, "verification"), "verify_at", w.Verification.VerifyAt); err != nil {
		return Account{}, err
	}
	al := &a.FromAlignment
	if al.State, ok = alignmentState(w.FromAlignment.State); !ok {
		return Account{}, contract(resp, route, at(path, "from_alignment.state"), "the From verdict is not one of the module's closed set")
	}
	al.DMARCPolicy = word(w.FromAlignment.DMARCPolicy)
	al.Message = providerText(w.FromAlignment.Message)
	if al.CheckedAt, err = optInstant(resp, route, at(path, "from_alignment"), "checked_at", w.FromAlignment.CheckedAt); err != nil {
		return Account{}, err
	}
	if al.AcknowledgedAt, err = optInstant(resp, route, at(path, "from_alignment"), "acknowledged_at", w.FromAlignment.AcknowledgedAt); err != nil {
		return Account{}, err
	}
	return a, nil
}

// ---- errors of the account routes --------------------------------------------------------------------------------------

func hasDetail(e *modclient.Error, field, issue string) bool {
	for _, d := range e.Details {
		if d.Field == field && d.Issue == issue {
			return true
		}
	}
	return false
}

// hostForbidden is true when the module refused the SMTP host: a 400 validation_failed whose details name {smtp_host, forbidden_value} (the destination guard, Phase 3 close-out C4).
func hostForbidden(e *modclient.Error) bool {
	return e.Kind == modclient.Refused && e.Status == http.StatusBadRequest && hasDetail(e, "smtp_host", "forbidden_value")
}

// accountErr refines the refusals of an account route, never changes a Kind and never turns an error into a value: a 400 that names {smtp_host, forbidden_value} is ErrHostForbidden, and a
// 409 is what the route's only causes make it.
func accountErr(route string, err error) error {
	var e *modclient.Error
	if !errors.As(err, &e) {
		return err
	}
	if hostForbidden(e) {
		return fmt.Errorf("%w: %w", ErrHostForbidden, err)
	}
	if e.Kind != modclient.Refused || e.Status != http.StatusConflict {
		return err
	}
	switch route {
	case routeCreate:
		if hasDetail(e, "smtp_username", "conflict") {
			return fmt.Errorf("%w: %w", ErrAccountDuplicate, err)
		}
		// MODULE-FORCED(M3-F6): create answers 409 for the account cap and for a suspended user with the same code and no details (only a duplicate names smtp_username), so the adapter can only say "conflict, cause not stated".
		return fmt.Errorf("%w: %w", sendapi.ErrConflictUnexplained, err)
	case routeTest, routeBulk:
		// MODULE-FORCED(M3-F9): the 409 of the test button and of a bulk add is one fixed sentence that deliberately does not say why, and the route has one possible cause (the suspension gate), so the adapter names it "unavailable" and never "suspended".
		return fmt.Errorf("%w: %w", ErrActionUnavailable, err)
	}
	return err
}

// MaybeApplied reports whether err leaves it open that a create, a bulk add or a test button click took effect at the module: the request was sent and no usable answer came back (a
// timeout, an unavailable module, a fault of the module's, an answer that could not be read, a canceled call). It is false for a refusal the module made (nothing was done) and for an
// error raised before anything was sent. Account creation is not idempotent and is never retried by the adapter, so after a true here the caller lists the accounts before it tries again.
func MaybeApplied(err error) bool {
	var e *modclient.Error
	if !errors.As(err, &e) || !e.Sent {
		return false
	}
	switch e.Kind {
	case modclient.Timeout, modclient.Unavailable, modclient.Internal, modclient.Contract, modclient.Canceled:
		return true
	}
	return false
}

// ---- list, get ---------------------------------------------------------------------------------------------------------

// AccountPage is one page of the user's accounts.
type AccountPage struct {
	Items []Account
	// NextCursor is the module's opaque cursor, passed back verbatim; "" on the last page.
	NextCursor string
}

func validCursor(route, cursor string) error {
	if len(cursor) > maxCursorBytes {
		return invalid(route, "the cursor is longer than any cursor the module issues")
	}
	return nil
}

func (c *Client) get(ctx context.Context, route, path string, q url.Values) (*modclient.Response, error) {
	q.Set("user_id", c.UserID())
	return c.Module().Do(ctx, modclient.Request{Module: modclient.M3, Route: route, Method: http.MethodGet, Path: path, Query: q, Idempotent: true})
}

// ListAccounts reads one page of the user's accounts (GET /v1/send-byo/accounts), oldest first. cursor is "" for the first page and otherwise exactly the NextCursor of the page before it.
func (c *Client) ListAccounts(ctx context.Context, cursor string) (AccountPage, error) {
	if err := validCursor(routeList, cursor); err != nil {
		return AccountPage{}, err
	}
	q := url.Values{"limit": {strconv.Itoa(PageLimit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	resp, err := c.get(ctx, routeList, pathAccounts, q)
	if err != nil {
		return AccountPage{}, err
	}
	var w struct {
		Items      []wireAccount `json:"items"`
		NextCursor *string       `json:"next_cursor"`
	}
	if err := modclient.Decode(resp, &w, accountListShape); err != nil {
		return AccountPage{}, err
	}
	if len(w.Items) > PageLimit {
		return AccountPage{}, contract(resp, routeList, "items", "the page holds more accounts than the page size asked")
	}
	next, err := nextCursor(resp, routeList, w.NextCursor, len(w.Items))
	if err != nil {
		return AccountPage{}, err
	}
	p := AccountPage{Items: make([]Account, 0, len(w.Items)), NextCursor: next}
	for i := range w.Items {
		a, err := c.account(resp, routeList, "items["+strconv.Itoa(i)+"]", &w.Items[i])
		if err != nil {
			return AccountPage{}, err
		}
		p.Items = append(p.Items, a)
	}
	return p, nil
}

func nextCursor(resp *modclient.Response, route string, next *string, n int) (string, error) {
	if next == nil {
		return "", nil
	}
	if *next == "" || len(*next) > maxCursorBytes {
		return "", contract(resp, route, "next_cursor", "the cursor is empty or longer than any cursor the module issues")
	}
	if n == 0 {
		return "", contract(resp, route, "next_cursor", "an empty page names a next cursor, so the cursor does not advance")
	}
	return *next, nil
}

// AllAccounts reads every page of the user's accounts and returns the union, or an error and NO accounts: a page that cannot be read means the listing is not complete, and a partial
// listing is never returned as the whole. It refuses what would loop or lie: a cursor that repeats, the same account on two pages, more than MaxPages pages.
func (c *Client) AllAccounts(ctx context.Context) ([]Account, error) {
	var all []Account
	asked := map[string]bool{}
	seen := map[string]bool{}
	cursor := ""
	for pages := 0; ; pages++ {
		if pages >= MaxPages {
			return nil, contract(nil, routeList, "next_cursor", fmt.Sprintf("the listing did not end within %d pages", MaxPages))
		}
		asked[cursor] = true
		p, err := c.ListAccounts(ctx, cursor)
		if err != nil {
			return nil, fmt.Errorf("m3: the listing of the accounts failed on page %d (the listing is NOT complete): %w", pages+1, err)
		}
		for _, a := range p.Items {
			if seen[a.ID] {
				return nil, contract(nil, routeList, "items", "the same account is on two pages, so the cursor does not hold the exact-once order")
			}
			seen[a.ID] = true
		}
		all = append(all, p.Items...)
		if p.NextCursor == "" {
			return all, nil
		}
		if asked[p.NextCursor] {
			return nil, contract(nil, routeList, "next_cursor", "the next cursor was already used, so the cursor does not advance")
		}
		cursor = p.NextCursor
	}
}

// GetAccount reads one account (GET /v1/send-byo/accounts/{id}). A 404 is modclient.NotFound and means the account does not exist, is deleted or is another tenant's: the module
// answers the three the same.
func (c *Client) GetAccount(ctx context.Context, accountID string) (Account, error) {
	if !sendapi.CanonicalUUID(accountID) {
		return Account{}, invalid(routeGet, "the account id is not a lower-case uuid")
	}
	resp, err := c.get(ctx, routeGet, pathAccounts+"/"+url.PathEscape(accountID), url.Values{})
	if err != nil {
		return Account{}, err
	}
	var w wireAccount
	if err := modclient.Decode(resp, &w, accountShape); err != nil {
		return Account{}, err
	}
	a, err := c.account(resp, routeGet, "", &w)
	if err != nil {
		return Account{}, err
	}
	if a.ID != accountID {
		return Account{}, contract(resp, routeGet, "id", "the answer is for another account than the one asked")
	}
	return a, nil
}

// ---- events -------------------------------------------------------------------------------------------------------------

// Flags is an account's flags as an audit row recorded them.
type Flags struct {
	Paused      bool
	PauseReason string
	Quarantined bool
	Disabled    bool
}

// AccountEvent is one row of an account's audit trail. Actor ("dispatcher", "box", "reclaim_loop", "admin", "system", "user") and Action ("created", "verified", "disabled", ...) are the
// module's own fixed words, carried as they are and never branched on here.
type AccountEvent struct {
	ID        string
	AccountID string
	Actor     string
	Action    string
	From      *Flags
	To        *Flags
	// Reason is the note recorded with the action (an operator's or the user's own), bounded to MaxProviderTextBytes.
	Reason    *string
	RequestID string
	CreatedAt time.Time
}

// EventPage is one page of an account's events.
type EventPage struct {
	Items      []AccountEvent
	NextCursor string
}

var flagsShape = modclient.Object(
	modclient.Req("paused", modclient.Bool), modclient.Opt("pause_reason", modclient.Str.OrNull()), modclient.Req("quarantined", modclient.Bool), modclient.Req("disabled", modclient.Bool),
).OrNull()

// eventsShape is the events answer: {"items": [...], "next_cursor": ...}, the same two keys as the account list.
var eventsShape = modclient.Object(
	modclient.Req("items", modclient.ArrayOf(modclient.Object(
		modclient.Req("id", modclient.Str), modclient.Req("account_id", modclient.Str.OrNull()), modclient.Req("user_id", modclient.Str),
		modclient.Req("actor", modclient.Str), modclient.Req("action", modclient.Str),
		modclient.Req("from_flags", flagsShape), modclient.Req("to_flags", flagsShape),
		modclient.Req("reason", modclient.Str.OrNull()), modclient.Req("request_id", modclient.Str.OrNull()), modclient.Req("created_at", modclient.Str),
	))),
	modclient.Req("next_cursor", modclient.Str.OrNull()),
)

type wireFlags struct {
	Paused      bool    `json:"paused"`
	PauseReason *string `json:"pause_reason"`
	Quarantined bool    `json:"quarantined"`
	Disabled    bool    `json:"disabled"`
}

func flagsOf(f *wireFlags) *Flags {
	if f == nil {
		return nil
	}
	return &Flags{Paused: f.Paused, PauseReason: pauseReasonOrNone(f.PauseReason), Quarantined: f.Quarantined, Disabled: f.Disabled}
}

func pauseReasonOrNone(s *string) string {
	if s == nil {
		return ""
	}
	return pauseReason(*s)
}

// AccountEvents reads one page of an account's audit trail (GET /v1/send-byo/accounts/{id}/events), oldest first. An account that is unknown, deleted or another tenant's answers an EMPTY
// page (HTTP 200, no 404: the module does no existence check there), so an empty page says nothing about whether the account exists: ask GetAccount for that.
func (c *Client) AccountEvents(ctx context.Context, accountID, cursor string) (EventPage, error) {
	if !sendapi.CanonicalUUID(accountID) {
		return EventPage{}, invalid(routeEvents, "the account id is not a lower-case uuid")
	}
	if err := validCursor(routeEvents, cursor); err != nil {
		return EventPage{}, err
	}
	q := url.Values{"limit": {strconv.Itoa(PageLimit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	resp, err := c.get(ctx, routeEvents, pathAccounts+"/"+url.PathEscape(accountID)+"/events", q)
	if err != nil {
		return EventPage{}, err
	}
	var w struct {
		Items []struct {
			ID        string     `json:"id"`
			AccountID *string    `json:"account_id"`
			UserID    string     `json:"user_id"`
			Actor     string     `json:"actor"`
			Action    string     `json:"action"`
			FromFlags *wireFlags `json:"from_flags"`
			ToFlags   *wireFlags `json:"to_flags"`
			Reason    *string    `json:"reason"`
			RequestID *string    `json:"request_id"`
			CreatedAt string     `json:"created_at"`
		} `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}
	if err := modclient.Decode(resp, &w, eventsShape); err != nil {
		return EventPage{}, err
	}
	if len(w.Items) > PageLimit {
		return EventPage{}, contract(resp, routeEvents, "items", "the page holds more events than the page size asked")
	}
	next, err := nextCursor(resp, routeEvents, w.NextCursor, len(w.Items))
	if err != nil {
		return EventPage{}, err
	}
	p := EventPage{Items: make([]AccountEvent, 0, len(w.Items)), NextCursor: next}
	for i, it := range w.Items {
		path := "items[" + strconv.Itoa(i) + "]"
		if !strings.EqualFold(it.UserID, c.UserID()) {
			return EventPage{}, contract(resp, routeEvents, at(path, "user_id"), "the event belongs to another tenant than the one asked for")
		}
		if strings.TrimSpace(it.ID) == "" {
			return EventPage{}, contract(resp, routeEvents, at(path, "id"), "the id is blank")
		}
		created, err := instant(resp, routeEvents, path, "created_at", it.CreatedAt)
		if err != nil {
			return EventPage{}, err
		}
		p.Items = append(p.Items, AccountEvent{
			ID: it.ID, AccountID: word(it.AccountID), Actor: fixedWord(it.Actor), Action: fixedWord(it.Action), From: flagsOf(it.FromFlags), To: flagsOf(it.ToFlags),
			Reason: eventReason(it.Action, it.Reason), RequestID: word(it.RequestID), CreatedAt: created,
		})
	}
	return p, nil
}

// eventReason is the note of an event as the platform carries it. The note of a `credential_revealed` event (module 3's credential break-glass, Phase 7) is the OPERATOR's own record: the
// administrator's id and name and the reason they typed. It belongs to the audit trail of the operator console, never to the account's owner, so it is dropped here, whoever asks and whatever
// route the events are read for (the user app has no events screen today; this keeps it that way if one is ever added).
func eventReason(action string, reason *string) *string {
	if action == "credential_revealed" {
		return nil
	}
	return providerText(reason)
}

// ---- create, test ---------------------------------------------------------------------------------------------------------

// NewAccount is the account a user adds: an SMTP login and the address mail is sent from.
type NewAccount struct {
	SMTPHost string
	// SMTPPort is the port; 0 leaves the module's default (587; 465 is implicit TLS, anything else STARTTLS).
	SMTPPort     int
	SMTPUsername string
	// SMTPSecret is the SMTP password. It prints as [redacted] in every fmt verb and in every log; it is sent in the request body and nowhere else.
	SMTPSecret  config.Secret
	FromAddress string
	FromName    *string
	// DailyLimit is the account's own daily send limit; 0 leaves the module's default.
	DailyLimit int
	// AcknowledgeAlignmentWarning accepts a From-gate warning for the current verdict (without it the module refuses the account with 422 when the verdict is a warning).
	AcknowledgeAlignmentWarning bool
}

// wireNew is a NewAccount as the module reads it. Only the fields the module knows: its decoder refuses any other, a bulk row refuses user_id, and the secret is the one place Reveal is
// called.
type wireNew struct {
	SMTPHost     string  `json:"smtp_host"`
	SMTPPort     *int    `json:"smtp_port,omitempty"`
	SMTPUsername string  `json:"smtp_username"`
	SMTPSecret   string  `json:"smtp_secret"`
	FromAddress  string  `json:"from_address"`
	FromName     *string `json:"from_name,omitempty"`
	DailyLimit   *int    `json:"daily_limit,omitempty"`
	Acknowledge  bool    `json:"acknowledge_alignment_warning,omitempty"`
}

func (n NewAccount) wire() wireNew {
	w := wireNew{SMTPHost: n.SMTPHost, SMTPUsername: n.SMTPUsername, SMTPSecret: n.SMTPSecret.Reveal(), FromAddress: n.FromAddress, FromName: n.FromName, Acknowledge: n.AcknowledgeAlignmentWarning}
	if n.SMTPPort != 0 {
		p := n.SMTPPort
		w.SMTPPort = &p
	}
	if n.DailyLimit != 0 {
		d := n.DailyLimit
		w.DailyLimit = &d
	}
	return w
}

// check refuses before anything is sent: no secret. The SMTP host is NOT judged here: the module refuses a host that is, or resolves to, a special-purpose address at add time and at every
// connect (Phase 3 close-out C4), and it is the one that can resolve a name; its refusal is ErrHostForbidden.
func (c *Client) check(route string, n NewAccount) error {
	if n.SMTPSecret.Reveal() == "" {
		return invalid(route, "the SMTP secret is empty")
	}
	return nil
}

// CreateAccount adds an account for the tenant (POST /v1/send-byo/accounts) and returns it as the module stored it, verified or not: verify-on-add runs inside the request and a failed or
// missing verification is NOT an error (read Account.Verification). It is not idempotent and is never retried by the adapter: after an error for which MaybeApplied is true, list the
// accounts before trying again (a repeat after a lost answer is a 409 duplicate, ErrAccountDuplicate). It has its own timeout (SlowAccountTimeout).
//
// A host the module's destination guard refuses (loopback, private, link-local including the cloud metadata address, ...: a 400 naming {smtp_host, forbidden_value}) is ErrHostForbidden and
// creates nothing; a name that does not resolve at add time is accepted and judged again at every connect (an account that later resolves into a refused range fails its verification with
// verify_host_not_allowed). A 409 is ErrAccountDuplicate when it names the username, and otherwise sendapi.ErrConflictUnexplained (the account cap and a suspended user answer alike); a 422
// refusal of an unacknowledged From-gate warning is a Refused error whose details name acknowledge_alignment_warning.
func (c *Client) CreateAccount(ctx context.Context, n NewAccount) (Account, error) {
	if err := c.check(routeCreate, n); err != nil {
		return Account{}, err
	}
	body := struct {
		UserID string `json:"user_id"`
		wireNew
	}{c.UserID(), n.wire()}
	resp, err := c.Module().Do(ctx, modclient.Request{
		Module: modclient.M3, Route: routeCreate, Method: http.MethodPost, Path: pathAccounts, Body: body, Timeout: SlowAccountTimeout, Expect: []int{http.StatusCreated},
	})
	if err != nil {
		return Account{}, accountErr(routeCreate, err)
	}
	var w wireAccount
	if err := modclient.Decode(resp, &w, accountShape); err != nil {
		return Account{}, err
	}
	return c.account(resp, routeCreate, "", &w)
}

// TestResult is the answer of the test button: the credential check and the From-gate re-check, which are independent.
type TestResult struct {
	Verification TestVerification
	Alignment    TestAlignment
}

// TestVerification is the credential check of the test button. A failed credential is still a successful call (State failed, Code says why); State unavailable means the check could not
// run at all (Code verify_error or verification_unavailable).
type TestVerification struct {
	State        VerificationState
	Code         VerifyCode
	SMTPResponse *string
}

// TestAlignment is the From-gate re-check of the test button. State indeterminate means the check could not run (Code says why: the DNS did not answer, or the From domain does not exist):
// nothing was decided and nothing was stored. NotStored is true when the module decided but could not store the verdict (the module's one closed word `from_check_not_saved`; the internal
// reason went to its log). Message is the module's rendered sentence for the verdict: opaque text, never branched on.
type TestAlignment struct {
	State     AlignmentState
	Code      AlignmentCode
	Message   *string
	NotStored bool
}

var testShape = modclient.Object(
	modclient.Req("verification", modclient.Object(modclient.Req("state", modclient.Str), modclient.Opt("smtp_response", modclient.Str.OrNull()), modclient.Opt("code", modclient.Str.OrNull()))),
	modclient.Req("from_alignment", modclient.Object(
		modclient.Req("state", modclient.Str), modclient.Opt("message", modclient.Str.OrNull()), modclient.Opt("code", modclient.Str.OrNull()), modclient.Opt("error", modclient.Str.OrNull()),
	)),
)

// TestAccount runs the module's test button on an account (POST /v1/send-byo/accounts/{id}/test): a credential check through a worker and a re-check of the From address. It is a long
// call (SlowAccountTimeout) and is never retried: every click is a real authentication attempt against the user's mail provider and counts against the module's limits (5 per account and
// 20 per user, rolling 24 hours, shared with create and bulk add; the module's 429 is modclient.RateLimited, with no Retry-After). acknowledge accepts a From-gate warning for the verdict
// the click finds. A 409 is ErrActionUnavailable.
func (c *Client) TestAccount(ctx context.Context, accountID string, acknowledge bool) (TestResult, error) {
	if !sendapi.CanonicalUUID(accountID) {
		return TestResult{}, invalid(routeTest, "the account id is not a lower-case uuid")
	}
	body := struct {
		Acknowledge bool `json:"acknowledge_alignment_warning"`
	}{acknowledge}
	resp, err := c.Module().Do(ctx, modclient.Request{
		Module: modclient.M3, Route: routeTest, Method: http.MethodPost, Path: pathAccounts + "/" + url.PathEscape(accountID) + "/test",
		Query: url.Values{"user_id": {c.UserID()}}, Body: body, Timeout: SlowAccountTimeout,
	})
	if err != nil {
		return TestResult{}, accountErr(routeTest, err)
	}
	var w struct {
		Verification struct {
			State        string  `json:"state"`
			SMTPResponse *string `json:"smtp_response"`
			Code         *string `json:"code"`
		} `json:"verification"`
		FromAlignment struct {
			State   string  `json:"state"`
			Message *string `json:"message"`
			Code    *string `json:"code"`
			Error   *string `json:"error"`
		} `json:"from_alignment"`
	}
	if err := modclient.Decode(resp, &w, testShape); err != nil {
		return TestResult{}, err
	}
	// every state and code of the answer is one of the module's closed sets (Phase 3 close-out C3): a word outside one is a Contract error naming its key, and nothing of it is carried
	var r TestResult
	var ok bool
	if r.Verification.State, ok = testVerificationState(w.Verification.State); !ok {
		return TestResult{}, contract(resp, routeTest, "verification.state", "the verification state is not one of the module's closed set")
	}
	if r.Verification.Code, ok = verifyCode(word(w.Verification.Code)); !ok {
		return TestResult{}, contract(resp, routeTest, "verification.code", "the verification code is not one of the module's closed set")
	}
	r.Verification.SMTPResponse = providerText(w.Verification.SMTPResponse)
	if r.Alignment.State, ok = testAlignmentState(w.FromAlignment.State); !ok {
		return TestResult{}, contract(resp, routeTest, "from_alignment.state", "the From verdict is not one of the module's closed set")
	}
	if r.Alignment.Code, ok = alignmentCode(word(w.FromAlignment.Code)); !ok {
		return TestResult{}, contract(resp, routeTest, "from_alignment.code", "the From check's code is not one of the module's closed set")
	}
	if r.Alignment.NotStored, ok = alignmentError(word(w.FromAlignment.Error)); !ok {
		return TestResult{}, contract(resp, routeTest, "from_alignment.error", "the From check's error is not the module's one closed word")
	}
	r.Alignment.Message = providerText(w.FromAlignment.Message)
	return r, nil
}

// HostRefusal is the typed error of a credential check the module refused as a destination: for the code `verify_host_not_allowed` (the guard's refusal at connect time, on the test button, in
// create's verify-on-add and on a bulk row) a Refused modclient error that errors.Is-finds ErrHostForbidden, the same sentinel the add-time refusal (a 400 naming {smtp_host,
// forbidden_value}) carries; nil for every other code, the empty one included. The check was not made: nothing was sent to the host.
func (c VerifyCode) HostRefusal() error {
	if c != VerifyHostNotAllowed {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrHostForbidden, &modclient.Error{Kind: modclient.Refused, Module: modclient.M3, Route: routeTest, Message: "the module refused the account's SMTP host as a destination at connect time", Sent: true})
}

// ---- delete -------------------------------------------------------------------------------------------------------------

// DeleteAccount removes one of the tenant's accounts (DELETE /v1/send-byo/accounts/{id}?user_id=...): the module's SOFT delete, which answers 204 with no body. The row is kept for the module's
// retention window and the account is at once unusable through every route and out of dispatch. A 404 is modclient.NotFound and says one thing: the account does not exist FOR THIS TENANT (it never did, it is
// deleted already, or it is another tenant's: the module answers the three the same). The request is never retried by the adapter, because the module's answer to a repeat is that 404: after an error for
// which MaybeApplied is true, read the accounts before telling anybody the account is still there. It has the shared budget (the module's database steps are bounded at ten seconds).
func (c *Client) DeleteAccount(ctx context.Context, accountID string) error {
	if !sendapi.CanonicalUUID(accountID) {
		return invalid(routeDelete, "the account id is not a lower-case uuid")
	}
	_, err := c.Module().Do(ctx, modclient.Request{
		Module: modclient.M3, Route: routeDelete, Method: http.MethodDelete, Path: pathAccounts + "/" + url.PathEscape(accountID),
		Query: url.Values{"user_id": {c.UserID()}}, Expect: []int{http.StatusNoContent},
	})
	return err
}
