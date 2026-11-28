package modops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// TestErrors_EveryModuleFailureIsOneClosedWordAndNoneOfTheModulesText is the table of what a module can answer, each reduced to one word of the closed set, with the module's message (a canary in
// every envelope) and the operator token absent from the error's text, its fields and its %v/%+v/%#v. The two routes are a RESOURCE (an account: a 404 can mean "no such account") and a COLLECTION
// (the account list: a 404 there means something else is answering).
func TestErrors_EveryModuleFailureIsOneClosedWordAndNoneOfTheModulesText(t *testing.T) {
	envelope := func(status int, code string, details ...map[string]string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			env := map[string]any{"code": code, "message": canaryText, "request_id": "req_0123456789abcdef0123456789abcdef"}
			if details != nil {
				env["details"] = details
			}
			writeFake(w, status, map[string]any{"error": env})
		}
	}
	raw := func(status int, ctype, body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", ctype)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	type row struct {
		name     string
		answer   func(http.ResponseWriter)
		resource Reason // what the account route (a resource) must say
		list     Reason // what the account list (a collection) must say
	}
	rows := []row{
		{"401 enveloped", envelope(401, "unauthenticated"), ReasonUnauthorized, ReasonUnauthorized},
		{"403 enveloped", envelope(403, "forbidden"), ReasonUnauthorized, ReasonUnauthorized},
		{"404 enveloped", envelope(404, "not_found"), ReasonNotFound, ReasonFailed},
		{"404 bare (a proxy)", raw(404, "text/plain", "404 page not found "+canaryText), ReasonFailed, ReasonFailed},
		{"409", envelope(409, "conflict"), ReasonConflict, ReasonConflict},
		{"400 with a plain field", envelope(400, "validation_failed", map[string]string{"field": "cursor", "issue": "malformed"}), ReasonInvalid, ReasonInvalid},
		{"400 with a field that is a sentence", envelope(400, "validation_failed", map[string]string{"field": "Bad Field " + canaryText, "issue": "free text " + canaryText}), ReasonInvalid, ReasonInvalid},
		{"413", envelope(413, "payload_too_large"), ReasonInvalid, ReasonInvalid},
		{"422 without a conflict", envelope(422, "unprocessable", map[string]string{"field": "value", "issue": "forbidden_value"}), ReasonInvalid, ReasonInvalid},
		{"422 conflict", envelope(422, "unprocessable", map[string]string{"field": "paused", "issue": "conflict"}), ReasonConflict, ReasonConflict},
		{"429", envelope(429, "rate_limited"), ReasonUnavailable, ReasonUnavailable},
		{"500", envelope(500, "internal_error"), ReasonFailed, ReasonFailed},
		{"502", raw(502, "text/html", "<html>bad gateway "+canaryText+"</html>"), ReasonUnavailable, ReasonUnavailable},
		{"503 unavailable", envelope(503, "unavailable"), ReasonUnavailable, ReasonUnavailable},
		{"503 paused", envelope(503, "paused"), ReasonUnavailable, ReasonUnavailable},
		{"504", raw(504, "text/plain", canaryText), ReasonUnavailable, ReasonUnavailable},
		{"200 that is html", raw(200, "text/html", "<html>"+canaryText+"</html>"), ReasonFailed, ReasonFailed},
		{"200 that is not json under a json type", raw(200, "application/json", "{"+canaryText), ReasonFailed, ReasonFailed},
		{"200 that is a list where an object is due", raw(200, "application/json", `[1,2]`), ReasonFailed, ReasonFailed},
		{"200 that lacks the keys the screen needs", raw(200, "application/json", `{"id":"`+idA+`"}`), ReasonFailed, ReasonFailed},
		{"a redirect", func(w http.ResponseWriter) {
			w.Header().Set("Location", "http://elsewhere.invalid/"+canaryText)
			w.WriteHeader(307)
		}, ReasonFailed, ReasonFailed},
		{"a body that echoes the operator token as its request id", func(w http.ResponseWriter) {
			writeFake(w, 500, map[string]any{"error": map[string]any{"code": "internal_error", "message": operatorToken, "request_id": operatorToken}})
		}, ReasonFailed, ReasonFailed},
	}
	closed := map[Reason]bool{}
	for _, r := range Reasons() {
		closed[r] = true
	}
	for _, c := range rows {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeModule(t, "m3")
			_, ops := opsFor(t, f)
			check := func(what string, err error, want Reason) {
				t.Helper()
				var me *Error
				if !errors.As(err, &me) {
					t.Fatalf("%s: %v is not a *modops.Error", what, err)
				}
				if me.Reason != want {
					t.Errorf("%s: reason %q, want %q", what, me.Reason, want)
				}
				if !closed[me.Reason] {
					t.Errorf("%s: reason %q is not in the closed set", what, me.Reason)
				}
				for _, shown := range []string{err.Error(), fmt.Sprintf("%v|%+v|%#v|%s", err, err, err, err), fmt.Sprintf("%+v", me.Fields)} {
					for _, banned := range []string{canaryText, "CANARY", operatorToken, "sk-live", "Bad Field", f.srv.URL, "127.0.0.1", "free text"} {
						if strings.Contains(shown, banned) {
							t.Errorf("%s: the error shows %q: %s", what, banned, shown)
						}
					}
				}
				for _, fi := range me.Fields {
					if !identifier.MatchString(fi.Field) || !whyWords[fi.Why] {
						t.Errorf("%s: the field %+v is not a plain identifier with a fixed word", what, fi)
					}
				}
			}
			f.setFail("GET /v1/admin/accounts/{id}", c.answer)
			_, err := ops.GetAccount(bg, idA)
			check("the account route", err, c.resource)
			f.setFail("GET /v1/admin/accounts", c.answer)
			_, err = ops.ListAccounts(bg, AccountFilter{}, "", 0)
			check("the account list", err, c.list)
		})
	}
}

// TestErrors_TheTransportFailuresAreClosedWords: nothing listens (connection refused), the module hangs (timeout), the caller gives up (canceled). None names an address.
func TestErrors_TheTransportFailuresAreClosedWords(t *testing.T) {
	f := newFakeModule(t, "m2")
	a, err := New(Settings{M2URL: f.srv.URL, M2Token: config.Secret(f.token), Options: modclient.Options{Timeout: 200 * time.Millisecond}, SummaryTTL: -1})
	if err != nil {
		t.Fatal(err)
	}
	ops, _ := a.Ops(modclient.M2)

	release := make(chan struct{})
	f.mu.Lock()
	f.hang["GET /v1/admin/accounts/{id}"] = release
	f.mu.Unlock()
	start := time.Now()
	_, gerr := ops.GetAccount(bg, idA)
	close(release)
	if !errors.Is(gerr, ErrTimeout) || time.Since(start) > 3*time.Second {
		t.Errorf("a module that hangs: %v after %v, want timeout within the budget", gerr, time.Since(start))
	}

	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := ops.GetAccount(ctx, idA); ReasonOf(err) != ReasonFailed {
		t.Errorf("a canceled caller: %v, want failed", err)
	}
	dctx, dcancel := context.WithTimeout(bg, time.Nanosecond)
	defer dcancel()
	time.Sleep(time.Millisecond)
	if _, err := ops.GetAccount(dctx, idA); ReasonOf(err) != ReasonTimeout {
		t.Errorf("a caller whose deadline passed: %v, want timeout", err)
	}

	url := f.srv.URL
	f.srv.Close()
	_, err = ops.GetAccount(bg, idA)
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("nothing listening: %v, want unavailable", err)
	}
	for _, banned := range []string{url, "127.0.0.1", f.token} {
		if strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), banned) {
			t.Errorf("the transport error shows %q", banned)
		}
	}
}

// TestErrors_ConfigOrderingIsInvalidWithTheKeyAndTheWordOrdering and the other refusals of a dial keep only plain identifiers.
func TestErrors_InvalidKeepsOnlyPlainFieldNames(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	// a type error: the fake sends one plain field and one that is a sentence; only the plain one survives
	_, err := ops.SetConfig(bg, "daily_limit_default", []byte(`"many"`))
	var me *Error
	if !errors.As(err, &me) || me.Reason != ReasonInvalid {
		t.Fatalf("a string for an integer dial: %v, want invalid", err)
	}
	if len(me.Fields) != 1 || me.Fields[0] != (FieldIssue{"value", "malformed"}) {
		t.Errorf("the fields are %+v, want the one plain field with its fixed word", me.Fields)
	}
	if strings.Contains(fmt.Sprintf("%+v %v", me, err), canaryText) {
		t.Error("the module's text is in the error")
	}
}

func TestErrors_ReasonOfAndTheSentinels(t *testing.T) {
	if ReasonOf(nil) != "" {
		t.Error("ReasonOf(nil) must be empty")
	}
	if ReasonOf(errors.New("anything")) != ReasonFailed || ReasonOf(context.DeadlineExceeded) != ReasonTimeout {
		t.Error("a foreign error is failed, a deadline is timeout")
	}
	for _, r := range Reasons() {
		e := &Error{Module: modclient.M2, Reason: r}
		if ReasonOf(fmt.Errorf("wrapped: %w", e)) != r || e.ModuleReason() != string(r) {
			t.Errorf("reason %q is not recoverable from a wrapped error", r)
		}
	}
	if !errors.Is(&Error{Reason: ReasonConflict}, ErrConflict) || errors.Is(&Error{Reason: ReasonConflict}, ErrNotFound) {
		t.Error("the sentinels must match their own reason and no other")
	}
	if len(Reasons()) != 8 {
		t.Errorf("the closed set has %d words, want 8", len(Reasons()))
	}
	if !regexp.MustCompile(`^[a-z_]{1,32}$`).MatchString(string(ReasonUnauthorized)) {
		t.Error("a reason must be a plain word: the audit store writes it as is")
	}
}
