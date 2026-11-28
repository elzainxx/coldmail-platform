package gotrue

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/config"
)

// A fake GoTrue for the tests of this package: an httptest server that answers by "METHOD /path" with the reply a test gave it and records every request. No real network is used, and nothing here is a
// real credential: the tokens are made up at run time and the keys are plain words.

const (
	// canary is a string every error body of the fakes carries. The property under test: it appears nowhere in what the client returns (GoTrue's words never leave the package).
	canary = "CANARY-gotrue-words-XYZ789"

	testAnon    = "anon-anon-anon-anon"
	testService = "service-service-service"

	factorUUID = "0b000000-0000-4000-8000-0000000000f1"
	userUUID   = "0b000000-0000-4000-8000-0000000000a1"
	chalUUID   = "0b000000-0000-4000-8000-0000000000c1"
)

// jwtWith builds something with the SHAPE of an access token: header, the given claims, and a signature that is not one (the client never verifies).
func jwtWith(claims map[string]any) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(map[string]string{"alg": "HS256", "typ": "JWT"}) + "." + enc(claims) + "." + base64.RawURLEncoding.EncodeToString([]byte("not-a-signature"))
}

// tokenBody is a successful token answer with the given AAL and factors.
func tokenBody(aal, access, refresh string, factors ...map[string]any) string {
	claims := map[string]any{"sub": userUUID, "role": "authenticated"}
	if aal != "" {
		claims["aal"] = aal
	}
	if access == "" {
		access = jwtWith(claims)
	}
	if factors == nil {
		factors = []map[string]any{}
	}
	b, _ := json.Marshal(map[string]any{
		"access_token": access, "token_type": "bearer", "expires_in": 3600, "refresh_token": refresh,
		"user": map[string]any{"id": userUUID, "email": "someone@example.test", "factors": factors},
	})
	return string(b)
}

// errBody is an error answer of GoTrue's current shape, with the canary in its text.
func errBody(status int, code string) string {
	b, _ := json.Marshal(map[string]any{"code": status, "error_code": code, "msg": canary + " " + code})
	return string(b)
}

type rep struct {
	status int
	body   string
	header map[string]string
	delay  time.Duration
}

type seen struct {
	Method, Path, Query string
	Header              http.Header
	Body                string
}

type fakeGoTrue struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []seen
	by   map[string]rep
}

// newFake starts a fake that answers each "METHOD /path" with the reply in routes; any other route is GoTrue's own 404. The server is closed when the test ends.
func newFake(t *testing.T, routes map[string]rep) *fakeGoTrue {
	t.Helper()
	f := &fakeGoTrue{by: routes}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGoTrue) serve(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<21))
	f.mu.Lock()
	f.reqs = append(f.reqs, seen{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: string(b)})
	rp, ok := f.by[r.Method+" "+r.URL.Path]
	f.mu.Unlock()
	if !ok {
		rp = rep{status: 404, body: errBody(404, "not_found")}
	}
	if rp.delay > 0 {
		select {
		case <-time.After(rp.delay):
		case <-r.Context().Done():
			return
		}
	}
	for k, v := range rp.header {
		w.Header().Set(k, v)
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(rp.status)
	_, _ = io.WriteString(w, rp.body)
}

func (f *fakeGoTrue) set(route string, r rep) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.by[route] = r
}

func (f *fakeGoTrue) requests() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.reqs...)
}

func (f *fakeGoTrue) client(t *testing.T) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: f.srv.URL, AnonKey: testAnon, ServiceKey: config.Secret(testService)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// tlsFake is a fake over TLS with a certificate no system trusts, and the pool that would trust it (for the control).
func tlsFake(t *testing.T, h http.HandlerFunc) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	s := httptest.NewTLSServer(h)
	t.Cleanup(s.Close)
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return s, pool
}

func trusting(c *Client, pool *x509.CertPool) {
	c.http.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

func mustJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("not a JSON object: %q (%v)", s, err)
	}
	return m
}

func contains(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
