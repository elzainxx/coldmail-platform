package breakglass

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// The module 3 client over a real HTTP server: what it sends (the operator key as the Bearer token, the three fields, the path), what it refuses (every answer that is not the documented one) and what the
// errors it makes carry (a word of the closed set, never the key, the URL or the module's text).

const m3Token = "operator-key-for-the-fake-module-3"

type fakeM3 struct {
	srv   *httptest.Server
	mu    sync.Mutex
	reqs  []seenRequest
	serve func(w http.ResponseWriter, r *http.Request, n int)
}

type seenRequest struct {
	Method, Path, Auth, ContentType string
	Body                            string
}

func newFakeM3(t *testing.T, serve func(w http.ResponseWriter, r *http.Request, n int)) *fakeM3 {
	t.Helper()
	f := &fakeM3{serve: serve}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, seenRequest{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), string(b)})
		n := len(f.reqs)
		f.mu.Unlock()
		f.serve(w, r, n)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeM3) seen() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenRequest(nil), f.reqs...)
}

func jsonReply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

const (
	envNotFound    = `{"error":{"code":"not_found","message":"no such account","request_id":"req_0123456789abcdef0123456789abcdef"}}`
	envUnauth      = `{"error":{"code":"unauthenticated","message":"bad key","request_id":"req_0123456789abcdef0123456789abcdef"}}`
	envUnavailable = `{"error":{"code":"unavailable","message":"not ready","request_id":"req_0123456789abcdef0123456789abcdef"}}`
)

func (f *fakeM3) client(t *testing.T, opts modclient.Options) *M3 {
	t.Helper()
	m, err := NewM3(f.srv.URL, config.Secret(m3Token), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func ctx5(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

func wantReasonOf(t *testing.T, what string, err error, reason string) {
	t.Helper()
	var me *ModuleError
	if !errors.As(err, &me) || me.Reason != reason {
		t.Errorf("%s: got %v, want a ModuleError with the reason %q", what, err, reason)
		return
	}
	if strings.Contains(err.Error(), m3Token) || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "http") {
		t.Errorf("%s: the error text %q carries the key or the address", what, err.Error())
	}
}

func TestM3Account_AnswersWhoOwnsTheAccountAndSendsTheOperatorKey(t *testing.T) {
	f := newFakeM3(t, func(w http.ResponseWriter, r *http.Request, n int) {
		jsonReply(w, 200, `{"id":"`+acctID+`","user_id":"`+ownerID+`","smtp_host":"h","has_credential":true,"extra":1}`)
	})
	got, err := f.client(t, modclient.Options{}).Account(ctx5(t), acctID)
	if err != nil || got != (Account{ID: acctID, UserID: ownerID}) {
		t.Fatalf("Account = %+v, %v", got, err)
	}
	reqs := f.seen()
	if len(reqs) != 1 || reqs[0].Method != "GET" || reqs[0].Path != "/v1/admin/accounts/"+acctID || reqs[0].Auth != "Bearer "+m3Token {
		t.Fatalf("module 3 saw %+v", reqs)
	}
}

func TestM3Account_EveryOtherAnswerIsAClosedReason(t *testing.T) {
	cases := []struct {
		name   string
		serve  func(w http.ResponseWriter, r *http.Request, n int)
		reason string // "" means admin.ErrNotFound
	}{
		{"module 3's own not_found", func(w http.ResponseWriter, r *http.Request, n int) { jsonReply(w, 404, envNotFound) }, ""},
		{"a bare 404 (a proxy, a wrong address)", func(w http.ResponseWriter, r *http.Request, n int) { http.NotFound(w, r) }, ReasonContract},
		{"401: the operator key is wrong", func(w http.ResponseWriter, r *http.Request, n int) { jsonReply(w, 401, envUnauth) }, ReasonRefused},
		{"503 not ready", func(w http.ResponseWriter, r *http.Request, n int) { jsonReply(w, 503, envUnavailable) }, ReasonUnavailable},
		{"500", func(w http.ResponseWriter, r *http.Request, n int) {
			jsonReply(w, 500, `{"error":{"code":"internal_error","message":"x","request_id":"req_0123456789abcdef0123456789abcdef"}}`)
		}, ReasonInternal},
		{"a 200 that is not JSON", func(w http.ResponseWriter, r *http.Request, n int) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>")
		}, ReasonContract},
		{"a 200 without the owner", func(w http.ResponseWriter, r *http.Request, n int) { jsonReply(w, 200, `{"id":"`+acctID+`"}`) }, ReasonContract},
		{"a 200 whose owner is a number", func(w http.ResponseWriter, r *http.Request, n int) {
			jsonReply(w, 200, `{"id":"`+acctID+`","user_id":7}`)
		}, ReasonContract},
		{"a redirect", func(w http.ResponseWriter, r *http.Request, n int) {
			http.Redirect(w, r, "http://127.0.0.1:1/x", http.StatusTemporaryRedirect)
		}, ReasonContract},
	}
	for _, c := range cases {
		f := newFakeM3(t, c.serve)
		_, err := f.client(t, modclient.Options{}).Account(ctx5(t), acctID)
		if c.reason == "" {
			if !errors.Is(err, admin.ErrNotFound) {
				t.Errorf("%s: got %v, want admin.ErrNotFound", c.name, err)
			}
			continue
		}
		wantReasonOf(t, c.name, err, c.reason)
	}
	// a module that is not there at all, and one that is too slow
	f := newFakeM3(t, func(w http.ResponseWriter, r *http.Request, n int) {})
	m := f.client(t, modclient.Options{})
	f.srv.Close()
	_, err := m.Account(ctx5(t), acctID)
	wantReasonOf(t, "a closed port", err, ReasonUnavailable)
	slow := newFakeM3(t, func(w http.ResponseWriter, r *http.Request, n int) {
		time.Sleep(600 * time.Millisecond)
		jsonReply(w, 200, `{}`)
	})
	_, err = slow.client(t, modclient.Options{Timeout: 150 * time.Millisecond}).Account(ctx5(t), acctID)
	wantReasonOf(t, "a slow module", err, ReasonTimeout)
}

// The lookup is a read and is retried like one; the break-glass POST is not: a second POST is a second reveal.
func TestM3_OnlyTheReadIsRetried(t *testing.T) {
	down := func(w http.ResponseWriter, r *http.Request, n int) { jsonReply(w, 503, envUnavailable) }
	opts := modclient.Options{Retries: 2}
	f := newFakeM3(t, down)
	_, err := f.client(t, opts).Account(ctx5(t), acctID)
	wantReasonOf(t, "the lookup against a module that is down", err, ReasonUnavailable)
	if n := len(f.seen()); n != 3 {
		t.Errorf("the lookup made %d attempts, want 3 (the control: reads ARE retried)", n)
	}
	g := newFakeM3(t, down)
	_, err = g.client(t, opts).Reveal(ctx5(t), acctID, RevealIn{Reason: "a reason", RequestedBy: "Ada", RequestedByID: adminID})
	wantReasonOf(t, "the reveal against a module that is down", err, ReasonUnavailable)
	if n := len(g.seen()); n != 1 {
		t.Errorf("the reveal made %d attempts, want exactly 1: a repeated reveal is a second reveal", n)
	}
}

func TestM3Reveal_SendsTheContractedRequestAndReturnsTheCredentials(t *testing.T) {
	canary := newCanary(t)
	f := newFakeM3(t, func(w http.ResponseWriter, r *http.Request, n int) {
		jsonReply(w, 200, string(moduleBody(acctID, ownerID, canary)))
	})
	rev, err := f.client(t, modclient.Options{}).Reveal(ctx5(t), acctID, RevealIn{Reason: "customer lost the password", RequestedBy: "Ada Admin", RequestedByID: adminID})
	if err != nil {
		t.Fatalf("Reveal: %v", err)
	}
	defer rev.Wipe()
	reqs := f.seen()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	r := reqs[0]
	if r.Method != "POST" || r.Path != "/v1/admin/accounts/"+acctID+"/break-glass" || r.Auth != "Bearer "+m3Token || !strings.HasPrefix(r.ContentType, "application/json") {
		t.Errorf("module 3 saw %+v", r)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(r.Body), &sent); err != nil || len(sent) != 3 || sent["reason"] != "customer lost the password" || sent["requested_by"] != "Ada Admin" || sent["requested_by_id"] != adminID {
		t.Errorf("the body is %s, want exactly reason, requested_by and requested_by_id", r.Body)
	}
	if rev.AccountID != acctID || rev.UserID != ownerID || rev.SMTPHost != smtpHost || rev.SMTPPort != smtpPort || rev.SMTPUsername != smtpUser || !strings.Contains(string(rev.JSON()), canary) {
		t.Errorf("the credentials are %+v", rev)
	}
}

func TestM3Reveal_EveryRefusalIsAClosedReasonAndNoErrorCarriesWhatTheModuleSent(t *testing.T) {
	canary := newCanary(t)
	cases := []struct {
		name   string
		status int
		body   string
		ctype  string
		reason string
	}{
		{"404: the route is not there (the flag is off)", 404, envNotFound, "application/json", ReasonUnsupported},
		{"a bare 404", 404, "404 page not found", "text/plain", ReasonUnsupported},
		{"401: the operator key", 401, envUnauth, "application/json", ReasonRefused},
		{"403", 403, `{"error":{"code":"forbidden","message":"x","request_id":"req_0123456789abcdef0123456789abcdef"}}`, "application/json", ReasonRefused},
		{"409: no credential to give", 409, `{"error":{"code":"conflict","message":"x","request_id":"req_0123456789abcdef0123456789abcdef"}}`, "application/json", ReasonRefused},
		{"422", 422, `{"error":{"code":"validation_failed","message":"x","details":[{"field":"reason","issue":"required"}],"request_id":"req_0123456789abcdef0123456789abcdef"}}`, "application/json", ReasonRefused},
		{"429", 429, `{"error":{"code":"rate_limited","message":"x","request_id":"req_0123456789abcdef0123456789abcdef"}}`, "application/json", ReasonUnavailable},
		{"500", 500, `{"error":{"code":"internal_error","message":"x","request_id":"req_0123456789abcdef0123456789abcdef"}}`, "application/json", ReasonInternal},
		{"503", 503, envUnavailable, "application/json", ReasonUnavailable},
		{"204 where a body was owed", 204, "", "", ReasonContract},
		{"a 200 whose secret is missing", 200, `{"account_id":"` + acctID + `","user_id":"` + ownerID + `","smtp_host":"h","smtp_port":25,"smtp_username":"` + canary + `"}`, "application/json", ReasonContract},
		{"a 200 that is not JSON", 200, "smtp_secret=" + canary, "text/plain", ReasonContract},
		{"a 200 truncated in the middle of the secret", 200, `{"account_id":"` + acctID + `","smtp_secret":"` + canary, "application/json", ReasonContract},
	}
	for _, c := range cases {
		f := newFakeM3(t, func(w http.ResponseWriter, r *http.Request, n int) {
			if c.ctype != "" {
				w.Header().Set("Content-Type", c.ctype)
			}
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		})
		rev, err := f.client(t, modclient.Options{}).Reveal(ctx5(t), acctID, RevealIn{Reason: "a reason", RequestedBy: "Ada", RequestedByID: adminID})
		if rev != nil {
			t.Errorf("%s: credentials were returned", c.name)
			continue
		}
		wantReasonOf(t, c.name, err, c.reason)
		if err != nil && strings.Contains(err.Error(), canary) {
			t.Errorf("%s: the error carries what the module sent: %v", c.name, err)
		}
	}
	// a redirect is never followed: the key and the reason are not sent to wherever it points
	hits := 0
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer elsewhere.Close()
	f := newFakeM3(t, func(w http.ResponseWriter, r *http.Request, n int) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	})
	_, err := f.client(t, modclient.Options{}).Reveal(ctx5(t), acctID, RevealIn{Reason: "a reason", RequestedBy: "Ada", RequestedByID: adminID})
	wantReasonOf(t, "a redirect", err, ReasonContract)
	if hits != 0 {
		t.Errorf("the redirect was followed: %d requests reached the other server", hits)
	}
}

func TestNewM3_RefusesWhatItCannotUse(t *testing.T) {
	for name, c := range map[string]struct {
		url   string
		token string
	}{"no key": {"http://m3.example:8080", ""}, "a key with a newline": {"http://m3.example:8080", "abc\n"}, "no URL": {"", m3Token}, "a URL with a credential": {"http://u:p@m3.example", m3Token}, "a file URL": {"file:///x", m3Token}} {
		if _, err := NewM3(c.url, config.Secret(c.token), nil, modclient.Options{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := NewM3("http://m3.example:8080", config.Secret(m3Token), nil, modclient.Options{}); err != nil {
		t.Errorf("control: %v", err)
	}
}

// moduleError keeps the facts (status, the module's code, its request id) for the log, never as text of the error.
func TestModuleError_KeepsFactsForTheLogAndFixedTextForTheCaller(t *testing.T) {
	me := moduleError(&modclient.Error{Kind: modclient.Refused, Status: 401, Code: "unauthenticated", RequestID: "req_0123456789abcdef", Message: "the module refused the request (HTTP 401)"})
	if me.Reason != ReasonRefused || me.Status != 401 || me.Code != "unauthenticated" || me.RequestID != "req_0123456789abcdef" {
		t.Fatalf("%+v", me)
	}
	if me.Error() != "breakglass: module 3 could not do this (refused)" {
		t.Errorf("the text is %q", me.Error())
	}
	if got := moduleError(errors.New("something else")); got.Reason != ReasonInternal {
		t.Errorf("an error that is not modclient's: %+v", got)
	}
	for kind, want := range map[modclient.Kind]string{
		modclient.Unavailable: ReasonUnavailable, modclient.Paused: ReasonUnavailable, modclient.RateLimited: ReasonUnavailable, modclient.Canceled: ReasonUnavailable,
		modclient.Timeout: ReasonTimeout, modclient.Refused: ReasonRefused, modclient.NotFound: ReasonUnsupported, modclient.NotSupported: ReasonUnsupported,
		modclient.Contract: ReasonContract, modclient.Internal: ReasonInternal, modclient.Invalid: ReasonInternal,
	} {
		if got := moduleError(&modclient.Error{Kind: kind}).Reason; got != want {
			t.Errorf("%s maps to %q, want %q", kind, got, want)
		}
	}
	for _, r := range Reasons() {
		if !validReason(r) {
			t.Errorf("%q is in Reasons() and is not valid", r)
		}
	}
	if len(Reasons()) != 6 {
		t.Errorf("the closed set has %d words, the documentation lists six", len(Reasons()))
	}
}
