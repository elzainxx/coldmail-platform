//go:build harness

package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/auth/authtest"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
	"github.com/coldmail-platform/platform/internal/tenant"
)

// THE BREAK-GLASS ROUTE ON A REAL DATABASE (Phase 7, chunk C9). The audit store is the real admin.Store over a pool of platform_app logins on a migrated scratch database; the Service, the module 3 client and the
// route are the real ones; the token is a minted one the real verifier accepts (with an `amr` claim). The only fake is module 3, an httptest server in this process that records what it was asked and, at the
// moment of the break-glass POST, WHAT THE DATABASE HELD (read through a second superuser connection, so only committed rows count). Nothing here needs a module container: these tests run in db-tests.
// Every refusal has its control beside it, and the canary secret exists only for the run.

const (
	bghHost      = "smtp.canary-host.example.test"
	bghUser      = "canary-user@example.test"
	bghModuleKey = "operator-key-of-the-fake-module-3"
)

type bghResolver struct{}

func (bghResolver) ByAuthUser(_ context.Context, id string) (tenant.Tenant, error) {
	switch id {
	case mnyAdminA, mnyAdminB:
		return tenant.Tenant{UserID: id, AuthUserID: id, Active: true}, nil
	}
	return tenant.Tenant{}, tenant.ErrUnknownLogin
}

type bghStack struct {
	t        *testing.T
	e        *mnyEnv
	m        *authtest.Minter
	mux      *http.ServeMux
	svc      *breakglass.Service
	canary   string
	srv      *httptest.Server
	observer *pgx.Conn
	logs     *bytes.Buffer

	mu          sync.Mutex
	gets, posts int
	seenAtPost  string       // the outcomes of the break-glass rows the database held when module 3 was asked, in order
	hookErr     error        // an error of onPost
	onPost      func() error // runs inside module 3's handler of the break-glass POST, after it looked at the database
	postStatus  int          // 0: answer with the credentials
}

func bghCanary(t *testing.T) string {
	t.Helper()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "CANARY-" + hex.EncodeToString(b)
}

func newBghStack(t *testing.T) *bghStack {
	t.Helper()
	s := &bghStack{t: t, e: newMnyEnv(t), canary: bghCanary(t), logs: &bytes.Buffer{}}
	s.observer = s.e.s.admin(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/admin/accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.gets++
		s.mu.Unlock()
		if r.PathValue("id") != bghAccount {
			bghReply(w, 404, `{"error":{"code":"not_found","message":"no such account","request_id":"req_0123456789abcdef0123456789abcdef"}}`)
			return
		}
		bghReply(w, 200, `{"id":"`+bghAccount+`","user_id":"`+mnyUserA+`","smtp_host":"`+bghHost+`","has_credential":true}`)
	})
	mux.HandleFunc("POST /v1/admin/accounts/{id}/break-glass", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		var seen string
		_ = s.observer.QueryRow(r.Context(), `SELECT COALESCE(string_agg(details->>'outcome', ',' ORDER BY id), '') FROM platform.admin_audit WHERE action = 'm3.break_glass.reveal'`).Scan(&seen)
		s.mu.Lock()
		s.posts++
		s.seenAtPost = seen
		hook, status := s.onPost, s.postStatus
		s.mu.Unlock()
		if hook != nil {
			if err := hook(); err != nil {
				s.mu.Lock()
				s.hookErr = err
				s.mu.Unlock()
			}
		}
		if status != 0 {
			bghReply(w, status, `{"error":{"code":"not_found","message":"no such route","request_id":"req_0123456789abcdef0123456789abcdef"}}`)
			return
		}
		out, _ := json.Marshal(map[string]any{"account_id": r.PathValue("id"), "user_id": mnyUserA, "smtp_host": bghHost, "smtp_port": 587, "smtp_username": bghUser, "smtp_secret": s.canary})
		bghReply(w, 200, string(out))
	})
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)

	store := admin.New(s.e.pool)
	m3, err := breakglass.NewM3(s.srv.URL, config.Secret(bghModuleKey), nil, modclient.Options{})
	if err != nil {
		t.Fatal(err)
	}
	lg := slog.New(slog.NewJSONHandler(s.logs, &slog.HandlerOptions{Level: slog.Level(-8)}))
	s.svc, err = breakglass.New(breakglass.Config{Module: m3, Audit: store, MFAFresh: 120 * time.Second, Log: lg})
	if err != nil {
		t.Fatal(err)
	}
	s.m = authtest.NewHS256(t)
	api, err := adminapi.New(adminapi.Deps{Verifier: s.m.Verifier(t), Resolver: bghResolver{}, Admins: store, Store: store, Logger: lg, BreakGlass: s.svc})
	if err != nil {
		t.Fatal(err)
	}
	s.mux = http.NewServeMux()
	api.Mount(s.mux)
	return s
}

func bghReply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// token is the administrator's access token at aal2 whose latest TOTP verification was `ago` before now (ago < 0: no amr claim).
func (s *bghStack) token(sub string, ago time.Duration) string {
	c := s.m.Good(sub).With("aal", "aal2", "session_id", adminTestSession)
	if ago >= 0 {
		c = c.With("amr", []map[string]any{{"method": "totp", "timestamp": time.Now().Add(-ago).Unix()}})
	}
	return s.m.Mint(c)
}

type bghRequest struct {
	AccountID string `json:"account_id"`
	Reason    string `json:"reason"`
	Confirm   string `json:"confirm"`
}

func bghGoodRequest() bghRequest {
	return bghRequest{AccountID: bghAccount, Reason: bghReason, Confirm: bghAccount}
}

func (s *bghStack) post(bearer string, body bghRequest) *httptest.ResponseRecorder {
	s.t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/m3/break-glass", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec
}

func (s *bghStack) counts() (gets, posts int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets, s.posts
}

func bghCode(rec *httptest.ResponseRecorder) string {
	var e struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	return e.Error.Code
}

// outcomes is the break-glass rows' outcomes as the superuser reads them, in order, comma separated.
func (s *bghStack) outcomes() string {
	return s.e.str(`SELECT COALESCE(string_agg(details->>'outcome', ',' ORDER BY id), '') FROM platform.admin_audit WHERE action = 'm3.break_glass.reveal'`)
}

func (s *bghStack) requireNoLeak(what string, rec *httptest.ResponseRecorder) {
	s.t.Helper()
	all := rec.Body.String()
	for k, v := range rec.Header() {
		all += "\n" + k + ": " + strings.Join(v, ",")
	}
	for name, needle := range map[string]string{"the canary": s.canary, "the SMTP host": bghHost, "the SMTP username": bghUser, "the module's key": bghModuleKey} {
		if strings.Contains(all, needle) {
			s.t.Errorf("%s: the response carries %s", what, name)
		}
	}
}

// bghScan returns the tables of the platform and public schemas that hold the needle in any column of any row (the row as JSON text, searched with LIKE).
func bghScan(t *testing.T, e *mnyEnv, needle string) []string {
	t.Helper()
	tables := e.rows(`SELECT table_schema || '.' || table_name FROM information_schema.tables WHERE table_type = 'BASE TABLE' AND table_schema IN ('platform', 'public') ORDER BY 1`)
	if len(tables) < 10 {
		t.Fatalf("found %d tables in the platform and public schemas: the scan matched nothing", len(tables))
	}
	var hits []string
	for _, tb := range tables {
		parts := strings.SplitN(tb, ".", 2)
		q := fmt.Sprintf("SELECT count(*) FROM %s.%s x WHERE row_to_json(x)::text LIKE $1", pgx.Identifier{parts[0]}.Sanitize(), pgx.Identifier{parts[1]}.Sanitize())
		if n := e.int(q, "%"+needle+"%"); n > 0 {
			hits = append(hits, tb)
		}
	}
	return hits
}

// TestAdmin_BreakGlass_TheRowIsCommittedBeforeModule3IsAskedAndNoTableHoldsTheSecret: on the success path, module 3 saw ONE committed row (outcome requested) at the moment it was asked, the response has the
// credentials, and afterwards the database holds exactly requested and revealed rows. Then every table of the platform and public schemas is searched for the canary, the SMTP host, the SMTP username and the
// module's key: none holds one. The control of the search is a table that does.
func TestAdmin_BreakGlass_TheRowIsCommittedBeforeModule3IsAskedAndNoTableHoldsTheSecret(t *testing.T) {
	s := newBghStack(t)
	rec := s.post(s.token(mnyAdminA, 10*time.Second), bghGoodRequest())
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["smtp_secret"] != s.canary || body["smtp_host"] != bghHost || body["smtp_username"] != bghUser || body["account_id"] != bghAccount || len(body) != 5 {
		t.Fatalf("the body is %s (%v)", rec.Body.String(), err)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store, no-cache" || rec.Header().Get("Pragma") != "no-cache" {
		t.Errorf("Cache-Control %q, Pragma %q", cc, rec.Header().Get("Pragma"))
	}
	s.mu.Lock()
	seen := s.seenAtPost
	s.mu.Unlock()
	if seen != "requested" {
		t.Fatalf("when module 3 was asked for the credentials the database held the break-glass rows %q, want exactly the committed `requested`", seen)
	}
	if got := s.outcomes(); got != "requested,revealed" {
		t.Fatalf("after the reveal the rows are %q, want requested,revealed", got)
	}
	for _, row := range bghRows(t, s.e) {
		r := bghParse(t, row)
		if r.AdminID != mnyAdminA || r.TargetUserID != mnyUserA || r.TargetID != bghAccount || r.Reason != bghReason {
			t.Errorf("row %s", row)
		}
	}
	for what, needle := range map[string]string{"the canary": s.canary, "the SMTP host": bghHost, "the SMTP username": bghUser, "the module's key": bghModuleKey} {
		if hits := bghScan(t, s.e, needle); len(hits) != 0 {
			t.Errorf("%s is stored in %v", what, hits)
		}
	}
	if gets, posts := s.counts(); gets != 1 || posts != 1 {
		t.Errorf("module 3 saw %d lookups and %d break-glass requests, want 1 and 1", gets, posts)
	}
	// the control of the scan: a table that holds the canary is found, and is the only one
	s.e.exec("CREATE TABLE public.bgh_control (v text)")
	s.e.exec("INSERT INTO public.bgh_control VALUES ($1)", s.canary)
	if hits := bghScan(t, s.e, s.canary); len(hits) != 1 || hits[0] != "public.bgh_control" {
		t.Errorf("control: the scan found %v, want exactly public.bgh_control", hits)
	}
	// and the reason, which the audit row DOES hold, is found in the audit log (so the search over rows sees what is there)
	if hits := bghScan(t, s.e, bghReason); len(hits) != 1 || hits[0] != "platform.admin_audit" {
		t.Errorf("control: the administrator's reason is in %v, want platform.admin_audit", hits)
	}
}

// TestAdmin_BreakGlass_EveryGateRefusesBeforeTheDatabaseOrModule3IsTouched: a stale token, a token with no TOTP entry, a blank reason, a wrong confirmation and an unknown account write no row and never reach
// module 3's break-glass route; the control is the clean request, which writes two rows and asks module 3 once.
func TestAdmin_BreakGlass_EveryGateRefusesBeforeTheDatabaseOrModule3IsTouched(t *testing.T) {
	s := newBghStack(t)
	good := bghGoodRequest()
	blank, wrongConfirm, unknown := good, good, good
	blank.Reason = " "
	wrongConfirm.Confirm = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaab"
	unknown.AccountID, unknown.Confirm = "cccccccc-cccc-4ccc-8ccc-cccccccccccc", "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	fresh := s.token(mnyAdminA, 5*time.Second)
	for _, c := range []struct {
		name   string
		bearer string
		body   bghRequest
		status int
		code   string
		gets   int
	}{
		{"a code entered 3 minutes ago", s.token(mnyAdminA, 3*time.Minute), good, 403, "mfa_stale", 0},
		{"no amr claim", s.token(mnyAdminA, -1), good, 403, "mfa_stale", 0},
		{"a blank reason", fresh, blank, 400, "reason_required", 0},
		{"a wrong confirmation", fresh, wrongConfirm, 400, "validation_failed", 0},
		{"an unknown account", fresh, unknown, 404, "not_found", 1},
	} {
		before, _ := s.counts()
		rec := s.post(c.bearer, c.body)
		if rec.Code != c.status || bghCode(rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body.String(), c.status, c.code)
		}
		if gets, posts := s.counts(); posts != 0 || gets-before != c.gets {
			t.Errorf("%s: module 3 saw %d new lookups and %d break-glass requests, want %d and 0", c.name, gets-before, posts, c.gets)
		}
		if got := s.outcomes(); got != "" {
			t.Errorf("%s: the database holds break-glass rows %q after a refusal", c.name, got)
		}
		s.requireNoLeak(c.name, rec)
	}
	if rec := s.post(fresh, good); rec.Code != 200 || s.outcomes() != "requested,revealed" {
		t.Fatalf("control: %d and rows %q", rec.Code, s.outcomes())
	}
	if _, posts := s.counts(); posts != 1 {
		t.Fatalf("control: module 3 saw %d break-glass requests", posts)
	}
}

// TestAdmin_BreakGlass_ADisabledAdminIsRefusedByTheMiddlewareAndByTheStore: (1) the disabled admin's token is refused as a non-admin (403 forbidden) with module 3 untouched; (2) an admin disabled AFTER the
// middleware let the request through (the Service called directly) is refused by the store's own transaction: ErrNotAdmin, no row, module 3's break-glass never asked. The control is the other administrator.
func TestAdmin_BreakGlass_ADisabledAdminIsRefusedByTheMiddlewareAndByTheStore(t *testing.T) {
	s := newBghStack(t)
	s.e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminA)
	rec := s.post(s.token(mnyAdminA, 5*time.Second), bghGoodRequest())
	if rec.Code != 403 || bghCode(rec) != "forbidden" {
		t.Fatalf("a disabled administrator's token: %d %s, want 403 forbidden", rec.Code, rec.Body.String())
	}
	if gets, posts := s.counts(); gets != 0 || posts != 0 || s.outcomes() != "" {
		t.Fatalf("the middleware let it through: %d lookups, %d requests, rows %q", gets, posts, s.outcomes())
	}
	// past the middleware: the store
	rev, err := s.svc.Reveal(context.Background(), breakglass.Request{AdminID: mnyAdminA, AdminName: "Money Admin A", AccountID: bghAccount, Confirm: bghAccount, Reason: bghReason, TOTPAt: time.Now().Add(-5 * time.Second)})
	if rev != nil || !errors.Is(err, admin.ErrNotAdmin) {
		t.Fatalf("a disabled administrator past the middleware: rev=%v err=%v, want admin.ErrNotAdmin", rev != nil, err)
	}
	if _, posts := s.counts(); posts != 0 || s.outcomes() != "" {
		t.Fatalf("module 3 saw %d break-glass requests and the database holds %q after the store refused", posts, s.outcomes())
	}
	// the control: the other administrator is served
	rec = s.post(s.token(mnyAdminB, 5*time.Second), bghGoodRequest())
	if rec.Code != 200 || s.outcomes() != "requested,revealed" {
		t.Fatalf("control: %d and rows %q", rec.Code, s.outcomes())
	}
	if got := s.e.str(`SELECT string_agg(DISTINCT admin_id::text, ',') FROM platform.admin_audit WHERE action = 'm3.break_glass.reveal'`); got != mnyAdminB {
		t.Fatalf("the rows are the administrator's %q, want %s", got, mnyAdminB)
	}
}

// TestAdmin_BreakGlass_WhenTheDatabaseCannotTakeTheFirstRowModule3IsNeverAsked: the INSERT privilege of platform_app on the audit log is taken away (a real database failure on the real path): 503
// audit_unavailable, no credentials in the answer, module 3's break-glass route never called. The control is the same request once the privilege is back.
func TestAdmin_BreakGlass_WhenTheDatabaseCannotTakeTheFirstRowModule3IsNeverAsked(t *testing.T) {
	s := newBghStack(t)
	s.e.exec("REVOKE INSERT ON platform.admin_audit FROM platform_app")
	rec := s.post(s.token(mnyAdminA, 5*time.Second), bghGoodRequest())
	if rec.Code != 503 || bghCode(rec) != "audit_unavailable" {
		t.Fatalf("got %d %s, want 503 audit_unavailable", rec.Code, rec.Body.String())
	}
	s.requireNoLeak("the first row refused", rec)
	if gets, posts := s.counts(); posts != 0 || gets != 1 {
		t.Fatalf("module 3 saw %d lookups and %d break-glass requests, want 1 and 0", gets, posts)
	}
	s.e.exec("GRANT INSERT ON platform.admin_audit TO platform_app")
	rec = s.post(s.token(mnyAdminA, 5*time.Second), bghGoodRequest())
	if rec.Code != 200 {
		t.Fatalf("control: %d %s", rec.Code, rec.Body.String())
	}
	if _, posts := s.counts(); posts != 1 {
		t.Fatalf("control: module 3 saw %d break-glass requests, want 1", posts)
	}
}

// TestAdmin_BreakGlass_WhenTheDatabaseCannotTakeTheSecondRowTheSecretIsNotShown: module 3 answers with the credentials and, while it does, the audit log stops accepting rows. The response is 503
// audit_unavailable with no credentials in it, and the database holds only the `requested` row. (The control is the first test: the same route with a working log shows them.)
func TestAdmin_BreakGlass_WhenTheDatabaseCannotTakeTheSecondRowTheSecretIsNotShown(t *testing.T) {
	s := newBghStack(t)
	s.mu.Lock()
	s.onPost = func() error {
		_, err := s.observer.Exec(context.Background(), "REVOKE INSERT ON platform.admin_audit FROM platform_app")
		return err
	}
	s.mu.Unlock()
	rec := s.post(s.token(mnyAdminA, 5*time.Second), bghGoodRequest())
	s.mu.Lock()
	hookErr := s.hookErr
	s.mu.Unlock()
	if hookErr != nil {
		t.Fatalf("the test's own REVOKE failed: %v", hookErr)
	}
	if rec.Code != 503 || bghCode(rec) != "audit_unavailable" {
		t.Fatalf("got %d %s, want 503 audit_unavailable", rec.Code, rec.Body.String())
	}
	s.requireNoLeak("the second row refused", rec)
	if _, posts := s.counts(); posts != 1 {
		t.Errorf("module 3 saw %d break-glass requests, want 1 (so it is the second row that stopped the secret)", posts)
	}
	if got := s.outcomes(); got != "requested" {
		t.Errorf("the database holds the rows %q, want the first alone", got)
	}
	if hits := bghScan(t, s.e, s.canary); len(hits) != 0 {
		t.Errorf("the canary is stored in %v", hits)
	}
	if strings.Contains(s.logs.String(), s.canary) {
		t.Errorf("the canary is in the log")
	}
}

// TestAdmin_BreakGlass_AModuleFailureLeavesARequestedAndAFailedRowWithOneWord: module 3 has no such route (404): 502 module_failed `unsupported`, and the rows are requested then failed with the same word.
func TestAdmin_BreakGlass_AModuleFailureLeavesARequestedAndAFailedRowWithOneWord(t *testing.T) {
	s := newBghStack(t)
	s.mu.Lock()
	s.postStatus = 404
	s.mu.Unlock()
	rec := s.post(s.token(mnyAdminA, 5*time.Second), bghGoodRequest())
	var env struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	if rec.Code != 502 || env.Error.Code != "module_failed" || env.Error.Details["module"] != "m3" || env.Error.Details["reason"] != "unsupported" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	s.requireNoLeak("a module failure", rec)
	if got := s.outcomes(); got != "requested,failed" {
		t.Fatalf("the rows are %q, want requested,failed", got)
	}
	rows := bghRows(t, s.e)
	if failed := bghParse(t, rows[1]); failed.Details["failure"] != "unsupported" || failed.Details["account_id"] != bghAccount || len(failed.Details) != 3 {
		t.Errorf("the failed row's details are %v", failed.Details)
	}
}
