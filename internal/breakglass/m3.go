package breakglass

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// M3 is the break-glass's client of module 3's admin API (Domain B), built on internal/modclient like every other module call of the platform: the operator key is a config.Secret revealed at one
// place (the Authorization header), redirects are never followed, no proxy, a size limit on every response, and no module text in any error.
//
// IT MAKES TWO CALLS, both with the module 3 operator key (the `PLATFORM_M3_ADMIN_TOKEN` dial):
//
//	GET  /v1/admin/accounts/{id}              what the account is and whose (no secret in it): the existence check and the owner of the audit row. Idempotent, so it is retried like any read.
//	POST /v1/admin/accounts/{id}/break-glass  the credentials. NEVER retried (the module writes an event per call, and a repeat would reveal twice).
//
// The second call's 200 body holds the secret. It is read once, parsed into a Revealed without ever becoming a Go string, and overwritten before this file's function returns.
type M3 struct {
	c *modclient.Client
}

// NewM3 builds the client. baseURL is module 3's control address (PLATFORM_M3_URL) and token its operator key (PLATFORM_M3_ADMIN_TOKEN); hc is the transport (nil gets a fresh one with no proxy) and opts
// the usual module dials (modclient.FromConfig(cfg)). Its errors never contain the URL or the key.
func NewM3(baseURL string, token config.Secret, hc *http.Client, opts modclient.Options) (*M3, error) {
	c, err := modclient.New(modclient.M3, baseURL, token, hc, opts)
	if err != nil {
		return nil, err
	}
	return &M3{c: c}, nil
}

var _ Module = (*M3)(nil)

// accountShape is what the lookup relies on: the account's id and its owner.
var accountShape = modclient.Object(modclient.Req("id", modclient.Str), modclient.Req("user_id", modclient.Str))

// Account implements Module. A 404 that is module 3's own not_found envelope is admin.ErrNotFound; a bare 404 (a wrong address, something in front of module 3) is not "no such account", it is a
// module that did not answer as module 3 would: ReasonContract.
func (m *M3) Account(ctx context.Context, accountID string) (Account, error) {
	resp, err := m.c.Do(ctx, modclient.Request{
		Module:     modclient.M3,
		Route:      "m3.accounts.get",
		Method:     http.MethodGet,
		Path:       "/v1/admin/accounts/" + url.PathEscape(accountID),
		Idempotent: true,
	})
	if err != nil {
		var me *modclient.Error
		if errors.As(err, &me) && me.Kind == modclient.NotFound && me.Enveloped {
			return Account{}, admin.ErrNotFound
		}
		if errors.As(err, &me) && me.Kind == modclient.NotFound {
			return Account{}, moduleError(&modclient.Error{Kind: modclient.Contract, Status: me.Status})
		}
		return Account{}, moduleError(err)
	}
	var w struct {
		ID     string `json:"id"`
		UserID string `json:"user_id"`
	}
	if err := modclient.Decode(resp, &w, accountShape); err != nil {
		return Account{}, moduleError(err)
	}
	return Account{ID: w.ID, UserID: w.UserID}, nil
}

// Reveal implements Module.
func (m *M3) Reveal(ctx context.Context, accountID string, in RevealIn) (*Revealed, error) {
	body := struct {
		Reason        string `json:"reason"`
		RequestedBy   string `json:"requested_by"`
		RequestedByID string `json:"requested_by_id"`
	}{in.Reason, in.RequestedBy, in.RequestedByID}
	resp, err := m.c.Do(ctx, modclient.Request{
		Module: modclient.M3,
		Route:  "m3.accounts.break_glass",
		Method: http.MethodPost,
		Path:   "/v1/admin/accounts/" + url.PathEscape(accountID) + "/break-glass",
		Body:   body,
		// not Idempotent: a second call is a second reveal, and the client must never make one on its own
	})
	if err != nil {
		var me *modclient.Error
		if errors.As(err, &me) && me.Kind == modclient.NotFound {
			// the route is not there (module 3's ADMIN_BREAK_GLASS is off, or it is an older module 3). A module that has the route and does not know the account was ruled out by the lookup that came first.
			return nil, &ModuleError{Reason: ReasonUnsupported, Status: me.Status, Code: me.Code, RequestID: me.RequestID}
		}
		return nil, moduleError(err)
	}
	// resp.Body is the only place besides the Revealed that holds the secret's bytes in this package: it is overwritten whatever happens next.
	defer Wipe(resp.Body)
	rev, ok := parseRevealed(resp.Body)
	if !ok {
		return nil, &ModuleError{Reason: ReasonContract, Status: resp.Status, RequestID: resp.RequestID}
	}
	return rev, nil
}

// moduleError turns what modclient returned into a *ModuleError with a word of the closed set. The error it is given carries facts only (modclient never copies a response body into one).
func moduleError(err error) *ModuleError {
	var me *modclient.Error
	if !errors.As(err, &me) {
		return &ModuleError{Reason: ReasonInternal}
	}
	out := &ModuleError{Status: me.Status, Code: me.Code, RequestID: me.RequestID}
	switch me.Kind {
	case modclient.Unavailable, modclient.Paused, modclient.RateLimited, modclient.Canceled:
		out.Reason = ReasonUnavailable
	case modclient.Timeout:
		out.Reason = ReasonTimeout
	case modclient.Refused:
		out.Reason = ReasonRefused
	case modclient.NotFound, modclient.NotSupported:
		out.Reason = ReasonUnsupported
	case modclient.Contract:
		out.Reason = ReasonContract
	default: // Internal, Invalid (a request the platform could not build) and any kind added later
		out.Reason = ReasonInternal
	}
	return out
}
