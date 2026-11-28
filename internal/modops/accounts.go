package modops

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/coldmail-platform/platform/internal/modclient"
)

// Account is what the console shows of one sending account of module 2 or 3. It is built field by field from the module's account object: a member this type does not name is never copied, and
// the credential is represented ONLY by HasCredential. Deliberately absent: the SMTP username (it can be a provider's access key id), the display name, and every column the modules keep for their
// own scheduling. Module 3's From-alignment verdict is kept as its one fixed state word; its explanatory message and last error text are the module's own words and are not passed on.
type Account struct {
	ID     string `json:"id"`
	Module string `json:"module"`
	// UserID is the owner. For a module 2 account in a shared pool it is the all-zero system user.
	UserID string `json:"user_id"`
	// PoolID is module 2's pool; "" for module 3 (no pools).
	PoolID        string `json:"pool_id,omitempty"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	FromAddress   string `json:"from_address"`
	HasCredential bool   `json:"has_credential"`

	Paused           bool   `json:"paused"`
	PauseReason      string `json:"pause_reason,omitempty"`
	Quarantined      bool   `json:"quarantined"`
	QuarantineReason string `json:"quarantine_reason,omitempty"`
	QuarantinedAt    string `json:"quarantined_at,omitempty"`
	Disabled         bool   `json:"disabled"`

	// FromAlignment is module 3's From-alignment state ("aligned", "blocked", "unaligned_warned", ...), "" for module 2.
	FromAlignment string `json:"from_alignment,omitempty"`

	DailyLimit    int    `json:"daily_limit"`
	SentToday     int    `json:"sent_today"`
	StatusScore   *int   `json:"status_score,omitempty"`
	LastSuccessAt string `json:"last_success_at,omitempty"`
	LastFailureAt string `json:"last_failure_at,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// Flags is the status of an account at one moment, as the audit rows and the events carry it.
type Flags struct {
	Paused      bool   `json:"paused"`
	PauseReason string `json:"pause_reason,omitempty"`
	Quarantined bool   `json:"quarantined"`
	Disabled    bool   `json:"disabled"`
}

// FlagsOf is the status of the account.
func FlagsOf(a Account) Flags {
	return Flags{Paused: a.Paused, PauseReason: a.PauseReason, Quarantined: a.Quarantined, Disabled: a.Disabled}
}

// AccountEvent is one row of an account's history in its module (the module's own record of what changed it). Actor is the module's fixed word (admin, system, user, ...); Reason is the note
// that was given with the change (for a console action: the administrator's own reason), shortened and without control characters.
type AccountEvent struct {
	ID        string `json:"id"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	From      *Flags `json:"from,omitempty"`
	To        *Flags `json:"to,omitempty"`
	Reason    string `json:"reason,omitempty"`
	CreatedAt string `json:"created_at"`
}

// AccountFilter is the filter of the account list. A nil flag is "either". PoolID is module 2's.
type AccountFilter struct {
	UserID      string
	PoolID      string
	Paused      *bool
	Quarantined *bool
	Disabled    *bool
}

// AccountPage is one page of accounts. NextCursor is "" on the last page.
type AccountPage struct {
	Items      []Account `json:"items"`
	NextCursor string    `json:"next_cursor"`
}

// EventPage is one page of an account's events.
type EventPage struct {
	Items      []AccountEvent `json:"items"`
	NextCursor string         `json:"next_cursor"`
}

// ActionResult is what a lifecycle move came to: the account as the module reports it now, and whether it was ALREADY in the wanted state (the module answered 422 conflict on that flag; the
// move changed nothing and the effect is what was asked, so it is a success).
type ActionResult struct {
	Account Account
	Already bool
}

// verb is one lifecycle move: the flag it moves and what the account must read after it.
type verb struct {
	flag string
	want func(Account) bool
}

var verbs = map[string]verb{
	"quarantine":   {"quarantined", func(a Account) bool { return a.Quarantined }},
	"unquarantine": {"quarantined", func(a Account) bool { return !a.Quarantined }},
	"pause":        {"paused", func(a Account) bool { return a.Paused }},
	"unpause":      {"paused", func(a Account) bool { return !a.Paused }},
	"disable":      {"disabled", func(a Account) bool { return a.Disabled }},
	"enable":       {"disabled", func(a Account) bool { return !a.Disabled }},
}

// Verbs lists the lifecycle moves the console may make, in the order the console shows them.
func Verbs() []string {
	return []string{"quarantine", "unquarantine", "pause", "unpause", "disable", "enable"}
}

// ValidVerb reports whether v is one of Verbs.
func ValidVerb(v string) bool { _, ok := verbs[v]; return ok }

// ---- the module's JSON ----------------------------------------------------------------------------------------------------------------------------------------------------

// The shapes demand what a screen cannot do without; a member they do not list is ignored (the modules' changes are additive) and never copied.
var accountShape = modclient.Object(
	modclient.Req("id", modclient.Str),
	modclient.Req("user_id", modclient.Str),
	modclient.Opt("pool_id", modclient.Str.OrNull()),
	modclient.Req("smtp_host", modclient.Str),
	modclient.Opt("smtp_port", modclient.Int),
	modclient.Req("from_address", modclient.Str),
	modclient.Req("has_credential", modclient.Bool),
	modclient.Req("status", modclient.Object(
		modclient.Req("paused", modclient.Bool),
		modclient.Opt("pause_reason", modclient.Str.OrNull()),
		modclient.Req("quarantined", modclient.Bool),
		modclient.Opt("quarantine_reason", modclient.Str.OrNull()),
		modclient.Opt("quarantined_at", modclient.Str.OrNull()),
		modclient.Req("disabled", modclient.Bool),
	)),
	modclient.Opt("from_alignment", modclient.Object(modclient.Opt("state", modclient.Str.OrNull())).OrNull()),
	modclient.Req("daily_limit", modclient.Int),
	modclient.Req("daily_sent_count", modclient.Int),
	modclient.Opt("account_status_score", modclient.Int.OrNull()),
	modclient.Opt("last_success_at", modclient.Str.OrNull()),
	modclient.Opt("last_failure_at", modclient.Str.OrNull()),
	modclient.Req("created_at", modclient.Str),
	modclient.Opt("updated_at", modclient.Str.OrNull()),
)

// wireAccount names ONLY what Account is built from. There is no member for a credential, a username or a ciphertext, so none can be decoded, let alone returned.
type wireAccount struct {
	ID          string  `json:"id"`
	UserID      string  `json:"user_id"`
	PoolID      *string `json:"pool_id"`
	SMTPHost    string  `json:"smtp_host"`
	SMTPPort    int     `json:"smtp_port"`
	FromAddress string  `json:"from_address"`
	HasCred     bool    `json:"has_credential"`
	Status      struct {
		Paused           bool    `json:"paused"`
		PauseReason      *string `json:"pause_reason"`
		Quarantined      bool    `json:"quarantined"`
		QuarantineReason *string `json:"quarantine_reason"`
		QuarantinedAt    *string `json:"quarantined_at"`
		Disabled         bool    `json:"disabled"`
	} `json:"status"`
	FromAlignment *struct {
		State *string `json:"state"`
	} `json:"from_alignment"`
	DailyLimit     int     `json:"daily_limit"`
	DailySentCount int     `json:"daily_sent_count"`
	Score          *int    `json:"account_status_score"`
	LastSuccessAt  *string `json:"last_success_at"`
	LastFailureAt  *string `json:"last_failure_at"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      *string `json:"updated_at"`
}

// word passes on a module's fixed word (a reason, a state, an actor): an identifier or "other". Free text a module might put there is never shown.
func word(s *string) string {
	if s == nil || *s == "" {
		return ""
	}
	if identifier.MatchString(*s) {
		return *s
	}
	return "other"
}

// stamp passes on a timestamp the module wrote in RFC 3339 and drops anything else.
func stamp(s *string) string {
	if s == nil {
		return ""
	}
	if _, err := time.Parse(time.RFC3339Nano, *s); err != nil {
		return ""
	}
	return *s
}

func (o *Ops) account(w wireAccount) (Account, *Error) {
	id, okID := NormalizeID(w.ID)
	user, okUser := NormalizeID(w.UserID)
	created := stamp(&w.CreatedAt)
	if !okID || !okUser || created == "" || w.DailyLimit < 0 || w.DailySentCount < 0 {
		return Account{}, newError(o.module, ReasonFailed)
	}
	a := Account{
		ID: id, Module: string(o.module), UserID: user,
		Host: cleanText(w.SMTPHost, 255), Port: w.SMTPPort, FromAddress: cleanText(w.FromAddress, 320), HasCredential: w.HasCred,
		Paused: w.Status.Paused, PauseReason: word(w.Status.PauseReason),
		Quarantined: w.Status.Quarantined, QuarantineReason: word(w.Status.QuarantineReason), QuarantinedAt: stamp(w.Status.QuarantinedAt),
		Disabled:   w.Status.Disabled,
		DailyLimit: w.DailyLimit, SentToday: w.DailySentCount, StatusScore: w.Score,
		LastSuccessAt: stamp(w.LastSuccessAt), LastFailureAt: stamp(w.LastFailureAt), CreatedAt: created, UpdatedAt: stamp(w.UpdatedAt),
	}
	if w.PoolID != nil {
		if pool, ok := NormalizeID(*w.PoolID); ok {
			a.PoolID = pool
		}
	}
	if w.FromAlignment != nil {
		a.FromAlignment = word(w.FromAlignment.State)
	}
	return a, nil
}

// ---- reads --------------------------------------------------------------------------------------------------------------------------------------------------------------------

// ListAccounts lists the module's accounts (GET /v1/admin/accounts). A quarantine list is ListAccounts with Quarantined set.
func (o *Ops) ListAccounts(ctx context.Context, f AccountFilter, cursor string, limit int) (AccountPage, error) {
	q := url.Values{}
	if f.UserID != "" {
		id, ok := NormalizeID(f.UserID)
		if !ok {
			return AccountPage{}, invalid(o.module, "user_id", "malformed")
		}
		q.Set("user_id", id)
	}
	if f.PoolID != "" {
		id, ok := NormalizeID(f.PoolID)
		switch {
		case o.module != modclient.M2:
			return AccountPage{}, invalid(o.module, "pool_id", "forbidden_value")
		case !ok:
			return AccountPage{}, invalid(o.module, "pool_id", "malformed")
		}
		q.Set("pool_id", id)
	}
	flagQuery(q, "paused", f.Paused)
	flagQuery(q, "quarantined", f.Quarantined)
	flagQuery(q, "disabled", f.Disabled)
	if e := o.pageQuery(q, cursor, limit); e != nil {
		return AccountPage{}, e
	}
	resp, e := o.call(ctx, modclient.Request{Route: o.route("accounts.list"), Method: http.MethodGet, Path: "/v1/admin/accounts", Query: q, Idempotent: true}, false)
	if e != nil {
		return AccountPage{}, e
	}
	var w struct {
		Items      []wireAccount `json:"items"`
		NextCursor *string       `json:"next_cursor"`
	}
	if e := o.decode(resp, &w, modclient.Object(modclient.Req("items", modclient.ArrayOf(accountShape)), modclient.Req("next_cursor", modclient.Str.OrNull()))); e != nil {
		return AccountPage{}, e
	}
	page := AccountPage{Items: make([]Account, 0, len(w.Items))}
	for _, it := range w.Items {
		a, e := o.account(it)
		if e != nil {
			return AccountPage{}, e
		}
		page.Items = append(page.Items, a)
	}
	if page.NextCursor, e = o.nextCursor(w.NextCursor); e != nil {
		return AccountPage{}, e
	}
	return page, nil
}

// GetAccount reads one account (GET /v1/admin/accounts/{id}).
func (o *Ops) GetAccount(ctx context.Context, id string) (Account, error) {
	id, ok := NormalizeID(id)
	if !ok {
		return Account{}, newError(o.module, ReasonNotFound)
	}
	a, e := o.getAccount(ctx, id)
	if e != nil { // a nil *Error must not become a non-nil error
		return Account{}, e
	}
	return a, nil
}

func (o *Ops) getAccount(ctx context.Context, id string) (Account, *Error) {
	resp, e := o.call(ctx, modclient.Request{Route: o.route("accounts.get"), Method: http.MethodGet, Path: "/v1/admin/accounts/" + id, Idempotent: true}, true)
	if e != nil {
		return Account{}, e
	}
	var w wireAccount
	if e := o.decode(resp, &w, accountShape); e != nil {
		return Account{}, e
	}
	a, e := o.account(w)
	if e != nil {
		return Account{}, e
	}
	if a.ID != id { // the module answered for another account: nothing it says is about the one that was asked for
		return Account{}, newError(o.module, ReasonFailed)
	}
	return a, nil
}

var flagsShape = modclient.Object(
	modclient.Opt("paused", modclient.Bool),
	modclient.Opt("pause_reason", modclient.Str.OrNull()),
	modclient.Opt("quarantined", modclient.Bool),
	modclient.Opt("disabled", modclient.Bool),
).OrNull()

type wireFlags struct {
	Paused      bool    `json:"paused"`
	PauseReason *string `json:"pause_reason"`
	Quarantined bool    `json:"quarantined"`
	Disabled    bool    `json:"disabled"`
}

func (w *wireFlags) flags() *Flags {
	if w == nil {
		return nil
	}
	return &Flags{Paused: w.Paused, PauseReason: word(w.PauseReason), Quarantined: w.Quarantined, Disabled: w.Disabled}
}

// AccountEvents reads the module's history of one account (GET /v1/admin/accounts/{id}/events), oldest first as the module orders it.
func (o *Ops) AccountEvents(ctx context.Context, id, cursor string, limit int) (EventPage, error) {
	id, ok := NormalizeID(id)
	if !ok {
		return EventPage{}, newError(o.module, ReasonNotFound)
	}
	q := url.Values{}
	if e := o.pageQuery(q, cursor, limit); e != nil {
		return EventPage{}, e
	}
	resp, e := o.call(ctx, modclient.Request{Route: o.route("accounts.events"), Method: http.MethodGet, Path: "/v1/admin/accounts/" + id + "/events", Query: q, Idempotent: true}, true)
	if e != nil {
		return EventPage{}, e
	}
	var w struct {
		Items []struct {
			ID        string     `json:"id"`
			Actor     *string    `json:"actor"`
			Action    *string    `json:"action"`
			From      *wireFlags `json:"from_flags"`
			To        *wireFlags `json:"to_flags"`
			Reason    *string    `json:"reason"`
			CreatedAt string     `json:"created_at"`
		} `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}
	shape := modclient.Object(
		modclient.Req("items", modclient.ArrayOf(modclient.Object(
			modclient.Req("id", modclient.Str),
			modclient.Req("actor", modclient.Str),
			modclient.Req("action", modclient.Str),
			modclient.Opt("from_flags", flagsShape),
			modclient.Opt("to_flags", flagsShape),
			modclient.Opt("reason", modclient.Str.OrNull()),
			modclient.Req("created_at", modclient.Str),
		))),
		modclient.Req("next_cursor", modclient.Str.OrNull()),
	)
	if e := o.decode(resp, &w, shape); e != nil {
		return EventPage{}, e
	}
	page := EventPage{Items: make([]AccountEvent, 0, len(w.Items))}
	for _, it := range w.Items {
		ev := AccountEvent{ID: cleanText(it.ID, 64), Actor: word(it.Actor), Action: word(it.Action), From: it.From.flags(), To: it.To.flags(), CreatedAt: stamp(&it.CreatedAt)}
		if it.Reason != nil {
			ev.Reason = cleanText(*it.Reason, 500)
		}
		page.Items = append(page.Items, ev)
	}
	if page.NextCursor, e = o.nextCursor(w.NextCursor); e != nil {
		return EventPage{}, e
	}
	return page, nil
}

// ---- the lifecycle ----------------------------------------------------------------------------------------------------------------------------------------------------

// AccountAction makes one lifecycle move of an account: quarantine, unquarantine, pause, unpause, disable or enable (POST /v1/admin/accounts/{id}/{verb}), with the administrator's reason as the
// note the module keeps in the account's history.
//
// WHAT COUNTS AS DONE. A 200 whose account is in the wanted state. A 422 whose detail says `conflict` on the flag the verb moves is the module saying the account ALREADY was in the wanted state
// (its status codes are not idempotent but its effect is): the account is read back, and if it really is in the wanted state the result is a success with Already set; if it is not (the module
// contradicted itself) the answer is a failure. A 200 whose account is NOT in the wanted state, or is another account, is a failure marked Unverified, never a success.
func (o *Ops) AccountAction(ctx context.Context, id, action, reason string) (ActionResult, error) {
	v, ok := verbs[action]
	if !ok {
		return ActionResult{}, invalid(o.module, "verb", "forbidden_value")
	}
	id, ok = NormalizeID(id)
	if !ok {
		return ActionResult{}, newError(o.module, ReasonNotFound)
	}
	var body any
	if reason != "" {
		body = struct {
			Reason string `json:"reason"`
		}{reason}
	}
	req := modclient.Request{Module: o.module, Route: o.route("accounts." + action), Method: http.MethodPost, Path: "/v1/admin/accounts/" + id + "/" + action, Body: body}
	resp, err := o.c.Do(ctx, req)
	if err != nil {
		if details, status, isMod := detailsOf(err); isMod && status == http.StatusUnprocessableEntity && repeatOf(details, v.flag) {
			return o.repeat(ctx, id, v)
		}
		return ActionResult{}, translate(o.module, err, true)
	}
	var w wireAccount
	if e := o.decode(resp, &w, accountShape); e != nil {
		return ActionResult{}, e
	}
	a, e := o.account(w)
	if e != nil {
		return ActionResult{}, e
	}
	if a.ID != id || !v.want(a) {
		e := newError(o.module, ReasonFailed)
		e.Unverified = true
		return ActionResult{}, e
	}
	return ActionResult{Account: a}, nil
}

// repeatOf: the 422's details say the flag the verb moves is already as wanted (and nothing else is the matter).
func repeatOf(details []modclient.Detail, flag string) bool {
	for _, d := range details {
		if d.Field == flag && d.Issue == "conflict" {
			return true
		}
	}
	return false
}

// repeat reads the account back after a 422 repeat and succeeds only if it is in the wanted state.
func (o *Ops) repeat(ctx context.Context, id string, v verb) (ActionResult, error) {
	a, e := o.getAccount(ctx, id)
	if e != nil {
		return ActionResult{}, e
	}
	if !v.want(a) {
		e := newError(o.module, ReasonConflict)
		e.Unverified = true
		return ActionResult{}, e
	}
	return ActionResult{Account: a, Already: true}, nil
}
