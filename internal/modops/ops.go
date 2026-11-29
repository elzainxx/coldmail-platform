// Package modops drives the OPERATOR APIs of module 1 (Phase 8), module 2 and module 3 from the Go server, for the admin console (Phase 7, chunk C8), and reads the three modules' anonymous health and readiness.
//
// WHY ONE PACKAGE FOR TWO MODULES. Module 3 is a fork of module 2 and the two admin domains are the same code for everything this package touches: the same bearer scheme (a bcrypt-hashed key the
// operator holds, a different credential from the service token), the same error envelope, the same `{items, next_cursor}` lists, the same account lifecycle and the same config dials. Only the
// pools (module 2 alone), a few fields of the account object and the health summary differ, and the differences are handled where they arise. Module 1's operator API (Phase 8, ADR-0026) is another shape
// and has a client of its own (m1ops.go); the three modules' anonymous /healthz and /readyz are read here.
//
// THE OPERATOR TOKENS NEVER LEAVE THIS PACKAGE. Each module's operator token is a config.Secret held by a modclient.Client, revealed at exactly one place (the Authorization header). Nothing this
// package returns carries one, and a response a module sends cannot put one into an error (modclient drops any field that contains it).
//
// WHAT AN ADMINISTRATOR IS TOLD ABOUT A FAILURE. One closed word (Reason) and, for a refused value, the plain field names (Error.Fields). The module's message, details, request id and body are read
// and dropped here; nothing of them is returned, logged or stored (Docs/phase-7-spec.md decision 14).
//
// WHAT AN ADMINISTRATOR SEES OF A MODULE'S DATA. Platform types with the fields the screens need (Account, Pool, ConfigEntry, AdminSummary): each is built field by field from the module's JSON, so a
// member the type does not name (a credential, a ciphertext, anything a module might add) is never copied. A test feeds a fake module an account with secret-named members and requires them
// absent from the platform type's JSON.
//
// WRITES ARE VERIFIED BY READING BACK. A lifecycle move checks the flag it moved in the module's answer, a repeat of a move (the module's 422 conflict on that flag) is read back and reported as
// `already`, a pool switch and a config dial are read again with a GET and compared with what was sent before the answer says they took effect (decision 15).
package modops

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coldmail-platform/platform/internal/modclient"
)

// Page limits of every list (the modules' own: default 50, at most 200).
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// The size bounds of what is read from a module: a dial's value or default is at most this many bytes, a list of dials has at most this many entries.
const (
	maxConfigValueBytes = 64 << 10
	maxConfigEntries    = 500
)

// DefaultSummaryTTL is how long the module's authenticated health summary is kept: the module's GET /v1/admin/health fires its alert webhook on a rising edge, so the console's polling is
// bounded here, once per module, whoever asks and however often. It is a pacing limit, not a dial.
const DefaultSummaryTTL = 10 * time.Second

// Ops is the operator client of ONE module (m2 or m3). Build it with Admin.Ops. It is safe for concurrent use.
type Ops struct {
	module   modclient.Module
	c        *modclient.Client
	hasAdmin bool // false for module 1: its operator client is Admin.M1 (m1ops.go), this one makes the anonymous probes only

	ttl   time.Duration
	now   func() time.Time
	cache *summaryCache
}

// summaryCache holds the last good health summary (see DefaultSummaryTTL). It lives behind a pointer so that Ops itself holds no lock and can render itself by value.
type summaryCache struct {
	mu  sync.Mutex
	sum *AdminSummary
	at  time.Time
}

// Format, String, GoString and LogValue render an Ops without anything it holds: fmt does not call methods on an UNEXPORTED field, so a struct that merely held a client would print the client's
// operator token through reflection (the test TestAdmin_TheOperatorTokenIsOnTheWireAndNowhereElse prints it with every verb and requires the token absent).
func (o Ops) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, o.String()) }
func (o Ops) String() string {
	return "modops.Ops{module: " + string(o.module) + ", token: [redacted]}"
}
func (o Ops) GoString() string     { return o.String() }
func (o Ops) LogValue() slog.Value { return slog.StringValue(o.String()) }

// Module is the module this client talks to.
func (o *Ops) Module() modclient.Module { return o.module }

var (
	uuidRe   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	cursorRe = regexp.MustCompile(`^[A-Za-z0-9_=.-]{1,512}$`)
	keyRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,99}$`)
)

// NormalizeID lower-cases an id and reports whether it is a canonical uuid (what the modules mint). The callers refuse anything else as "not found" before sending a byte.
func NormalizeID(id string) (string, bool) {
	id = strings.ToLower(id)
	return id, uuidRe.MatchString(id)
}

// ValidKey reports whether key can name a config dial (lower-case words and underscores, at most 100 characters: every seeded dial does).
func ValidKey(key string) bool { return keyRe.MatchString(key) }

// route builds a stable label for modclient: "m2.admin.accounts.list".
func (o *Ops) route(name string) string { return string(o.module) + ".admin." + name }

// call makes one request to the module. resource says whether a 404 can mean "no such thing" (see translate). The response is non-nil only on success.
func (o *Ops) call(ctx context.Context, req modclient.Request, resource bool) (*modclient.Response, *Error) {
	req.Module = o.module
	resp, err := o.c.Do(ctx, req)
	if err != nil {
		return nil, translate(o.module, err, resource)
	}
	return resp, nil
}

// decode checks the body against the shape and unmarshals it into v; a body that breaks the shape is ReasonFailed (the contract), never a zero value that reads as an answer.
func (o *Ops) decode(resp *modclient.Response, v any, shape modclient.Shape) *Error {
	if err := modclient.Decode(resp, v, shape); err != nil {
		return newError(o.module, ReasonFailed)
	}
	return nil
}

// pageQuery validates the paging parameters and puts them in a query: the cursor is the module's opaque one (a short token of the base64 alphabet) and is checked only for that shape, so a client
// cannot smuggle anything else into the request.
func (o *Ops) pageQuery(q url.Values, cursor string, limit int) *Error {
	if cursor != "" {
		if !cursorRe.MatchString(cursor) {
			return invalid(o.module, "cursor", "malformed")
		}
		q.Set("cursor", cursor)
	}
	switch {
	case limit == 0:
		limit = DefaultLimit
	case limit < 1 || limit > MaxLimit:
		return invalid(o.module, "limit", "out_of_range")
	}
	q.Set("limit", strconv.Itoa(limit))
	return nil
}

// flagQuery puts a boolean filter in the query ("true" or "false", as the modules read them).
func flagQuery(q url.Values, name string, v *bool) {
	if v == nil {
		return
	}
	if *v {
		q.Set(name, "true")
	} else {
		q.Set(name, "false")
	}
}

// nextCursor reads the module's next_cursor (null at the end) and refuses one that is not the module's opaque shape.
func (o *Ops) nextCursor(p *string) (string, *Error) {
	if p == nil || *p == "" {
		return "", nil
	}
	if !cursorRe.MatchString(*p) {
		return "", newError(o.module, ReasonFailed)
	}
	return *p, nil
}
