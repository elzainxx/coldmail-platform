package api

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/coldmail-platform/platform/internal/jobs"
)

// THE PANIC SWITCH IN THE USER API (Phase 8 B1): what a user is told when the platform has paused new work. Two things, and only these: GET /v1/me says WHETHER and WHICH module is halted (never why, never who),
// and a confirm or a resume the store refuses as halted is a 503 `platform_halted` that names no switch.

type fakeHalt struct {
	mu   sync.Mutex
	list []string
}

func (f *fakeHalt) HaltedModules() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.list...)
}

func (f *fakeHalt) set(m ...string) {
	f.mu.Lock()
	f.list = m
	f.mu.Unlock()
}

func TestMe_SaysWhetherAndWhichModulesAreHaltedAndNothingMore(t *testing.T) {
	h := &fakeHalt{}
	r := newRig(t, func(c *rigCfg) { c.halted = h })
	r.account.seedTwoUsers()

	resp, body := r.get(loginA, "/v1/me")
	m := r.wantStatus(resp, body, 200)
	if m["halted"] != false || !strings.Contains(string(body), `"halted_modules":[]`) || len(m) != 4 {
		t.Fatalf("GET /v1/me with nothing halted = %s, want halted false and an EMPTY list (never null)", body)
	}

	h.set("m2")
	resp, body = r.get(loginA, "/v1/me")
	m = r.wantStatus(resp, body, 200)
	if m["halted"] != true || !strings.Contains(string(body), `"halted_modules":["m2"]`) {
		t.Errorf("GET /v1/me with module 2 halted = %s", body)
	}
	h.set("m1", "m2", "m3")
	_, body = r.get(loginB, "/v1/me")
	if !strings.Contains(string(body), `"halted":true`) || !strings.Contains(string(body), `"halted_modules":["m1","m2","m3"]`) {
		t.Errorf("GET /v1/me with the panic = %s: the answer is the same for every user", body)
	}
	for _, leak := range []string{"panic", "kill", "reason", "switch", "engaged", "admin_id", "changed_by"} {
		if strings.Contains(strings.ToLower(strings.ReplaceAll(string(body), "is_admin", "")), leak) {
			t.Errorf("GET /v1/me tells a user %q: %s", leak, body)
		}
	}
	// THE CONTROL: a rig with no halt view reports nothing halted
	plain := newRig(t)
	plain.account.seedTwoUsers()
	_, body = plain.get(loginA, "/v1/me")
	if !strings.Contains(string(body), `"halted":false`) {
		t.Errorf("a service with no switches reports %s", body)
	}
}

func TestPlatformHalted_AConfirmOrAResumeThatTheStoreRefusesAsHaltedIsA503WithNoSwitchNamed(t *testing.T) {
	r := newRig(t)
	fp := strings.Repeat("a", 64)
	for _, c := range []struct{ name, path, body string }{
		{"confirm", "/v1/jobs/" + jobIDA + "/confirm", `{"fingerprint":"` + fp + `"}`},
		{"resume", "/v1/jobs/" + jobIDA + "/resume", ``},
	} {
		method := "Confirm"
		if c.name == "resume" {
			method = "Resume"
		}
		r.store.fail[method] = jobs.ErrHalted
		var resp *http.Response
		var body []byte
		if c.name == "confirm" {
			resp, body = r.post(loginA, c.path, []byte(c.body), http.Header{"Idempotency-Key": {"key-halted"}})
		} else {
			resp, body = r.post(loginA, c.path, nil)
		}
		if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "30" {
			t.Errorf("%s: %d %s (Retry-After %q), want 503 with Retry-After 30", c.name, resp.StatusCode, body, resp.Header.Get("Retry-After"))
			continue
		}
		if !strings.Contains(string(body), `"code":"platform_halted"`) || strings.Contains(strings.ToLower(string(body)), "panic") || strings.Contains(string(body), "kill_") || strings.Contains(string(body), "details") {
			t.Errorf("%s: %s: the answer must carry the code and the fixed message, and no switch, reason or detail", c.name, body)
		}
		delete(r.store.fail, method)
	}
	// THE CONTROL: the same two requests with the store not refusing are accepted (they reach it and are answered by it)
	resp, body := r.post(loginA, "/v1/jobs/"+jobIDA+"/confirm", []byte(`{"fingerprint":"`+fp+`"}`), http.Header{"Idempotency-Key": {"key-halted-2"}})
	if resp.StatusCode == 503 {
		t.Errorf("control: a confirm the store accepts was answered %d %s", resp.StatusCode, body)
	}
}

func TestPlatformHalted_TheMessageIsOneFixedSentenceAndTheCodeIsNotAnyOtherCodes(t *testing.T) {
	m := messages[codePlatformHalted]
	if m == "" || !strings.HasSuffix(m, ".") || strings.ContainsAny(m, "{}%") {
		t.Errorf("the message of platform_halted is %q", m)
	}
	if codePlatformHalted == codeModuleUnavailable || codePlatformHalted == codeBusy {
		t.Error("platform_halted shares a code with another refusal: the web app words each differently")
	}
	if _, err := url.Parse("/" + codePlatformHalted); err != nil {
		t.Error(err)
	}
}
