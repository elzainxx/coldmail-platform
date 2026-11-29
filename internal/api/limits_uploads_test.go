package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The cap on big uploads in flight (uploads.go; Phase 8, chunk B4, SR-10): the slots are the process's, a request whose body is declared small never meets them, and a slot is given back.

// declared sends a request whose Content-Length says n bytes straight into the API's handlers (no network: the body is whatever the test gives, and the declared length is what the slot is judged by).
func declared(r *rig, method, path, login, ctype string, n int64, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	r.api.Mount(mux)
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	q.ContentLength = n
	q.Header.Set("Authorization", "Bearer "+r.token(login))
	q.Header.Set("Content-Type", ctype)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, q)
	return rec
}

func errCode(rec *httptest.ResponseRecorder) string {
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	return e.Error.Code
}

func TestUploads_TheNextBigUploadIsToldToWaitAndReadsNothingWhileTheSlotsAreFull(t *testing.T) {
	r := newRig(t)
	if len(r.api.uploads) != 0 || cap(r.api.uploads) != DefaultMaxConcurrentUploads {
		t.Fatalf("the slots: %d of %d", len(r.api.uploads), cap(r.api.uploads))
	}
	const big = 5 << 20
	jsonBody := `{"module":"m1","rows":[{"email":"a@example.test","fields":{}}]}`
	// the control: with a slot free a big declared upload is read (whatever the answer then is, it is not the 429), and the slot is given back
	if rec := declared(r, "POST", "/v1/jobs", loginA, "application/json", big, jsonBody); rec.Code == http.StatusTooManyRequests {
		t.Fatalf("a big upload with the slots free = %d %s", rec.Code, rec.Body.String())
	}
	if len(r.api.uploads) != 0 {
		t.Fatalf("a finished upload kept its slot: %d held", len(r.api.uploads))
	}
	// an upload whose length is not declared (chunked) is judged big too
	if rec := declared(r, "POST", "/v1/jobs", loginA, "application/json", -1, jsonBody); rec.Code == http.StatusTooManyRequests {
		t.Fatalf("an upload of unknown length with the slots free = %d", rec.Code)
	}
	// the slots are full: two uploads in flight
	for i := 0; i < cap(r.api.uploads); i++ {
		r.api.uploads <- struct{}{}
	}
	r.store.reset()
	rec := declared(r, "POST", "/v1/jobs", loginA, "application/json", big, jsonBody)
	if rec.Code != http.StatusTooManyRequests || errCode(rec) != "rate_limited" || rec.Header().Get("Retry-After") != "5" {
		t.Fatalf("a big create with the slots full = %d %s (Retry-After %q), want 429 rate_limited 5", rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"))
	}
	if n := len(r.store.seen()); n != 0 {
		t.Fatalf("the refused upload reached the store %d times", n)
	}
	if rec := declared(r, "POST", "/v1/jobs", loginA, "application/json", -1, jsonBody); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("an upload of unknown length with the slots full = %d, want 429", rec.Code)
	}
	// the import of a list shares the same slots
	if rec := declared(r, "POST", "/v1/suppressions/import", loginA, "text/csv", big, "email\na@example.test\n"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("a big import with the slots full = %d, want 429", rec.Code)
	}
	// a request with a small declared body never meets the slots, whoever else is uploading, and neither does a read
	if rec := declared(r, "POST", "/v1/jobs", loginB, "application/json", int64(len(jsonBody)), jsonBody); rec.Code == http.StatusTooManyRequests {
		t.Fatalf("a small create was held up by the big ones: %d", rec.Code)
	}
	if resp, _ := r.get(loginA, "/v1/jobs"); resp.StatusCode != http.StatusOK {
		t.Fatalf("a read was held up: %d", resp.StatusCode)
	}
	// a slot given back is a slot again
	<-r.api.uploads
	if rec := declared(r, "POST", "/v1/jobs", loginA, "application/json", big, jsonBody); rec.Code == http.StatusTooManyRequests {
		t.Fatalf("after a slot was freed the upload was still refused: %s", rec.Body.String())
	}
}

func TestNew_RefusesAnUploadCapOutsideItsRange(t *testing.T) {
	r := newRig(t)
	for _, n := range []int{-1, 65} {
		d := Deps{Service: r.store, Verifier: r.mint.Verifier(t), Resolver: r.res, MaxConcurrentUploads: n}
		if _, err := New(d); err == nil {
			t.Errorf("an upload cap of %d was accepted", n)
		}
	}
	if a, err := New(Deps{Service: r.store, Verifier: r.mint.Verifier(t), Resolver: r.res, MaxConcurrentUploads: 7}); err != nil || cap(a.uploads) != 7 {
		t.Errorf("a cap of 7: %v", err)
	}
}
