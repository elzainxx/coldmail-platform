package gotrue

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/config"
)

// ---- construction ----------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestNew_RefusesWhatItCannotCallAndNamesNoValue(t *testing.T) {
	if _, err := New(Config{}); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("an empty address = %v, want ErrNotConfigured", err)
	}
	for _, bad := range []string{
		"ftp://gotrue.example", "gotrue.example:9999", "https://", "http://user-XYZ123:pw-XYZ123@gotrue.example", "http://gotrue.example?a=b", "http://gotrue.example/#f", "mailto:x@y.example", "//gotrue.example",
	} {
		_, err := New(Config{BaseURL: bad, AnonKey: testAnon})
		if err == nil || errors.Is(err, ErrNotConfigured) {
			t.Errorf("New(%q) = %v, want a refusal that is not ErrNotConfigured", bad, err)
			continue
		}
		if strings.Contains(err.Error(), "XYZ123") || strings.Contains(err.Error(), bad) {
			t.Errorf("New(%q) echoes the value: %v", bad, err)
		}
	}
	if _, err := New(Config{BaseURL: "http://gotrue:9999", AnonKey: "two words"}); err == nil {
		t.Error("an anon key with a space was accepted")
	}
	if _, err := New(Config{BaseURL: "http://gotrue:9999", AnonKey: testAnon, ServiceKey: config.Secret("bad key")}); err == nil {
		t.Error("a service key with a space was accepted")
	}
	// the controls: the shapes the dials allow are accepted
	for _, good := range []string{"http://gotrue:9999", "https://abcdefgh.supabase.example/auth/v1", "http://[::1]:9999/", "http://gotrue:9999///"} {
		if _, err := New(Config{BaseURL: good, AnonKey: testAnon}); err != nil {
			t.Errorf("control failed: New(%q) = %v", good, err)
		}
	}
}

func TestNew_TheRouteIsAppendedToTheBaseAsGiven(t *testing.T) {
	f := newFake(t, map[string]rep{"POST /auth/v1/token": {status: 200, body: tokenBody("aal1", "", "rt-1")}})
	c, err := New(Config{BaseURL: f.srv.URL + "/auth/v1//", AnonKey: testAnon}) // trailing slashes are dropped, the path is kept
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.PasswordLogin(t.Context(), "a@example.test", "pw"); err != nil {
		t.Fatal(err)
	}
	if got := f.requests(); len(got) != 1 || got[0].Path != "/auth/v1/token" {
		t.Fatalf("requests = %+v, want one at /auth/v1/token", got)
	}
	// the control: the same fake with a base that has no path misses the route (the answer is GoTrue's 404, which is ErrUnavailable, never a guess)
	c2, _ := New(Config{BaseURL: f.srv.URL, AnonKey: testAnon})
	if _, err := c2.PasswordLogin(t.Context(), "a@example.test", "pw"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("control: a base without the path = %v, want ErrUnavailable", err)
	}
}

func TestNotConfigured_ANilClientAndAClientWithoutAnAnonKeyAnswerErrNotConfigured(t *testing.T) {
	var nilClient *Client
	noKey, err := New(Config{BaseURL: "http://gotrue:9999"})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*Client{"nil": nilClient, "no anon key": noKey} {
		ctx := t.Context()
		calls := map[string]func() error{
			"PasswordLogin":  func() error { _, e := c.PasswordLogin(ctx, "a@example.test", "pw"); return e },
			"Refresh":        func() error { _, e := c.Refresh(ctx, "rt"); return e },
			"Logout":         func() error { return c.Logout(ctx, jwtWith(nil)) },
			"Recover":        func() error { return c.Recover(ctx, "a@example.test", "") },
			"UpdatePassword": func() error { return c.UpdatePassword(ctx, jwtWith(nil), "new-password") },
			"MFAEnroll":      func() error { _, e := c.MFAEnroll(ctx, jwtWith(nil)); return e },
			"MFAVerify":      func() error { _, e := c.MFAVerify(ctx, jwtWith(nil), factorUUID, "123456"); return e },
		}
		for m, call := range calls {
			if err := call(); err != ErrNotConfigured {
				t.Errorf("%s.%s = %v, want ErrNotConfigured", name, m, err)
			}
		}
	}
	// the control: a configured client does not answer ErrNotConfigured
	f := newFake(t, nil)
	if _, err := f.client(t).Refresh(t.Context(), "rt"); errors.Is(err, ErrNotConfigured) {
		t.Error("control failed: a configured client answered ErrNotConfigured")
	}
}

// ---- the wire --------------------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestPasswordLoginAndRefresh_SendTheGrantAndReadTheTokenSet(t *testing.T) {
	factors := map[string]any{"id": factorUUID, "factor_type": "totp", "status": "verified", "friendly_name": "secret-name-XYZ"}
	f := newFake(t, map[string]rep{"POST /token": {status: 200, body: tokenBody("aal2", "", "rt-new", factors)}})
	c := f.client(t)

	ts, err := c.PasswordLogin(t.Context(), "user@example.test", "pw-XYZ123")
	if err != nil {
		t.Fatal(err)
	}
	if ts.RefreshToken != "rt-new" || ts.ExpiresIn != 3600 || ts.AAL != "aal2" || ts.AccessToken == "" {
		t.Errorf("token set = %+v", ts)
	}
	if len(ts.Factors) != 1 || ts.Factors[0] != (Factor{ID: factorUUID, Type: "totp", Status: "verified"}) {
		t.Errorf("factors = %+v, want the one factor with id, type and status only", ts.Factors)
	}
	rq := f.requests()[0]
	if rq.Method != "POST" || rq.Path != "/token" || rq.Query != "grant_type=password" {
		t.Errorf("request = %s %s?%s", rq.Method, rq.Path, rq.Query)
	}
	if rq.Header.Get("apikey") != testAnon || rq.Header.Get("Authorization") != "" {
		t.Errorf("headers: apikey %q, Authorization %q: want the anon key and no bearer", rq.Header.Get("apikey"), rq.Header.Get("Authorization"))
	}
	if body := mustJSON(t, rq.Body); len(body) != 2 || body["email"] != "user@example.test" || body["password"] != "pw-XYZ123" {
		t.Errorf("body = %v", body)
	}

	// the control that makes the table mean something: the refresh grant is another query and another body
	if _, err := c.Refresh(t.Context(), "rt-old"); err != nil {
		t.Fatal(err)
	}
	rq = f.requests()[1]
	if rq.Query != "grant_type=refresh_token" || mustJSON(t, rq.Body)["refresh_token"] != "rt-old" || len(mustJSON(t, rq.Body)) != 1 {
		t.Errorf("refresh request = ?%s %s", rq.Query, rq.Body)
	}
}

func TestTokenSet_TheAALIsReadFromThePayloadWithoutVerifyingAndAnythingElseIsAAL1(t *testing.T) {
	for _, c := range []struct {
		name, access, want string
	}{
		{"aal2", jwtWith(map[string]any{"aal": "aal2"}), "aal2"},
		{"aal1", jwtWith(map[string]any{"aal": "aal1"}), "aal1"},
		{"no aal claim", jwtWith(map[string]any{"sub": "x"}), "aal1"},
		{"an aal that is not one", jwtWith(map[string]any{"aal": "aal9-" + canary}), "aal1"},
		{"a payload that is not JSON", "aaa.bbb.ccc", "aal1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, map[string]rep{"POST /token": {status: 200, body: tokenBody("", c.access, "rt")}})
			ts, err := f.client(t).Refresh(t.Context(), "rt")
			if err != nil || ts.AAL != c.want {
				t.Fatalf("AAL = %q (%v), want %q", ts.AAL, err, c.want)
			}
			// the signature of every token above is not a signature: reading the claim verified nothing, which is the point
			if ts.AccessToken != c.access {
				t.Errorf("the access token was changed")
			}
		})
	}
	// an answer that is not a token set is ErrUnavailable, never a half-built set
	for name, body := range map[string]string{
		"no access token":                   `{"refresh_token":"rt","expires_in":3600}`,
		"no refresh token":                  `{"access_token":"` + jwtWith(nil) + `","expires_in":3600}`,
		"an access token that is not a JWT": `{"access_token":"plain","refresh_token":"rt"}`,
		"not JSON":                          `<html>` + canary,
		"an empty object":                   `{}`,
	} {
		f := newFake(t, map[string]rep{"POST /token": {status: 200, body: body}})
		if _, err := f.client(t).Refresh(t.Context(), "rt"); err != ErrUnavailable {
			t.Errorf("%s: %v, want ErrUnavailable", name, err)
		}
	}
	// the expiry: a missing or absurd value becomes an hour, a plausible one is kept
	for body, want := range map[string]string{
		`{"access_token":"` + jwtWith(nil) + `","refresh_token":"rt","expires_in":120}`:      "120",
		`{"access_token":"` + jwtWith(nil) + `","refresh_token":"rt"}`:                       "3600",
		`{"access_token":"` + jwtWith(nil) + `","refresh_token":"rt","expires_in":-5}`:       "3600",
		`{"access_token":"` + jwtWith(nil) + `","refresh_token":"rt","expires_in":99999999}`: "3600",
	} {
		f := newFake(t, map[string]rep{"POST /token": {status: 200, body: body}})
		ts, err := f.client(t).Refresh(t.Context(), "rt")
		if err != nil || fmt.Sprint(ts.ExpiresIn) != want {
			t.Errorf("expires_in of %s = %d (%v), want %s", body[len(body)-30:], ts.ExpiresIn, err, want)
		}
	}
}

func TestTokenSet_OnlyWellFormedFactorsArePassedOn(t *testing.T) {
	good := map[string]any{"id": factorUUID, "factor_type": "totp", "status": "unverified"}
	bad := []map[string]any{
		{"id": "../../etc", "factor_type": "totp", "status": "verified"},
		{"id": factorUUID, "factor_type": "TOTP " + canary, "status": "verified"},
		{"id": factorUUID, "factor_type": "totp", "status": "<script>"},
	}
	f := newFake(t, map[string]rep{"POST /token": {status: 200, body: tokenBody("aal1", "", "rt", append([]map[string]any{good}, bad...)...)}})
	ts, err := f.client(t).Refresh(t.Context(), "rt")
	if err != nil {
		t.Fatal(err)
	}
	if len(ts.Factors) != 1 || ts.Factors[0].Status != "unverified" {
		t.Errorf("factors = %+v, want only the well-formed one", ts.Factors)
	}
}

func TestLogout_IsAScopeLocalPostWithTheAccessTokenAsBearer(t *testing.T) {
	access := jwtWith(map[string]any{"aal": "aal1"})
	f := newFake(t, map[string]rep{"POST /logout": {status: 204}})
	c := f.client(t)
	if err := c.Logout(t.Context(), access); err != nil {
		t.Fatal(err)
	}
	rq := f.requests()[0]
	if rq.Method != "POST" || rq.Path != "/logout" || rq.Query != "scope=local" || rq.Header.Get("Authorization") != "Bearer "+access || rq.Header.Get("apikey") != testAnon || rq.Body != "" {
		t.Errorf("request = %+v", rq)
	}
	// the controls: no token is not sent at all, and a session that is already gone is the ended-session error
	if err := c.Logout(t.Context(), ""); err != ErrSessionExpired || len(f.requests()) != 1 {
		t.Errorf("an empty token: %v after %d requests, want ErrSessionExpired and no request", err, len(f.requests()))
	}
	f.set("POST /logout", rep{status: 403, body: errBody(403, "session_not_found")})
	if err := c.Logout(t.Context(), access); err != ErrSessionExpired {
		t.Errorf("a revoked session = %v, want ErrSessionExpired", err)
	}
}

func TestRecover_SendsTheAddressAndRedirectToAndTellsNothingAboutTheAddress(t *testing.T) {
	f := newFake(t, map[string]rep{"POST /recover": {status: 200, body: `{}`}})
	c := f.client(t)
	if err := c.Recover(t.Context(), "user@example.test", "https://app.example.test/x?y=1&z=2"); err != nil {
		t.Fatal(err)
	}
	rq := f.requests()[0]
	if rq.Method != "POST" || rq.Path != "/recover" || rq.Header.Get("apikey") != testAnon || rq.Header.Get("Authorization") != "" {
		t.Errorf("request = %+v", rq)
	}
	if body := mustJSON(t, rq.Body); len(body) != 1 || body["email"] != "user@example.test" {
		t.Errorf("body = %v", body)
	}
	if want := "redirect_to=https%3A%2F%2Fapp.example.test%2Fx%3Fy%3D1%26z%3D2"; rq.Query != want {
		t.Errorf("query = %q, want %q (encoded)", rq.Query, want)
	}
	// the control: no redirect means no query at all
	if err := c.Recover(t.Context(), "user@example.test", ""); err != nil || f.requests()[1].Query != "" {
		t.Errorf("without a redirect: %v, query %q", err, f.requests()[1].Query)
	}
	// a redirect that is not an address is refused before anything is sent
	for _, bad := range []string{"javascript:alert(1)", "/relative", "https://", "https://u:p@example.test", "https://x.example test"} {
		before := len(f.requests())
		if err := c.Recover(t.Context(), "user@example.test", bad); err != ErrUnavailable || len(f.requests()) != before {
			t.Errorf("redirect %q: %v, requests %d -> %d; want ErrUnavailable and nothing sent", bad, err, before, len(f.requests()))
		}
	}
}

func TestUpdatePassword_IsAPutOfTheNewPasswordWithTheAccessTokenAsBearer(t *testing.T) {
	access := jwtWith(nil)
	f := newFake(t, map[string]rep{"PUT /user": {status: 200, body: `{"id":"` + userUUID + `"}`}})
	c := f.client(t)
	if err := c.UpdatePassword(t.Context(), access, "new-password-XYZ123"); err != nil {
		t.Fatal(err)
	}
	rq := f.requests()[0]
	if rq.Method != "PUT" || rq.Path != "/user" || rq.Header.Get("Authorization") != "Bearer "+access || rq.Header.Get("apikey") != testAnon {
		t.Errorf("request = %+v", rq)
	}
	if body := mustJSON(t, rq.Body); len(body) != 1 || body["password"] != "new-password-XYZ123" {
		t.Errorf("body = %v", body)
	}
	// the controls: nothing is sent for a token that is not one or a password that is empty
	if err := c.UpdatePassword(t.Context(), "not-a-token", "x"); err != ErrSessionExpired {
		t.Errorf("a token that is not a JWT = %v", err)
	}
	if err := c.UpdatePassword(t.Context(), access, ""); err != ErrWeakPassword {
		t.Errorf("an empty password = %v", err)
	}
	if len(f.requests()) != 1 {
		t.Errorf("%d requests, want the one", len(f.requests()))
	}
}

func TestMFAEnroll_CreatesATOTPFactorWithAUniqueNameAndReturnsWhatAnAuthenticatorNeeds(t *testing.T) {
	access := jwtWith(nil)
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect/></svg>`
	f := newFake(t, map[string]rep{"POST /factors": {status: 200, body: `{"id":"` + factorUUID + `","type":"totp","friendly_name":"x","totp":{"qr_code":"data:image/svg+xml;utf-8,` + strings.ReplaceAll(svg, `"`, `\"`) + `","secret":"JBSWY3DPEHPK3PXP","uri":"otpauth://totp/x?secret=JBSWY3DPEHPK3PXP"}}`}})
	c := f.client(t)
	en, err := c.MFAEnroll(t.Context(), access)
	if err != nil {
		t.Fatal(err)
	}
	if en.FactorID != factorUUID || en.Secret != "JBSWY3DPEHPK3PXP" || en.URI != "otpauth://totp/x?secret=JBSWY3DPEHPK3PXP" || en.QRSVG != svg {
		t.Errorf("enrollment = %+v", en)
	}
	if _, err := c.MFAEnroll(t.Context(), access); err != nil {
		t.Fatal(err)
	}
	r0, r1 := f.requests()[0], f.requests()[1]
	if r0.Method != "POST" || r0.Path != "/factors" || r0.Header.Get("Authorization") != "Bearer "+access {
		t.Errorf("request = %+v", r0)
	}
	b0, b1 := mustJSON(t, r0.Body), mustJSON(t, r1.Body)
	if b0["factor_type"] != "totp" || !strings.HasPrefix(fmt.Sprint(b0["friendly_name"]), "totp-") || len(b0) != 2 {
		t.Errorf("body = %v", b0)
	}
	if b0["friendly_name"] == b1["friendly_name"] { // the control: a fixed name would make the second enrolment of a user a conflict
		t.Errorf("two enrolments used the same friendly name %v", b0["friendly_name"])
	}
	// a QR code that is not an SVG is left out, and the secret and the URI are still there to type
	f.set("POST /factors", rep{status: 200, body: `{"id":"` + factorUUID + `","totp":{"qr_code":"data:text/html,<script>alert(1)</script>","secret":"JBSWY3DPEHPK3PXP","uri":"otpauth://totp/x"}}`})
	if en, err := c.MFAEnroll(t.Context(), access); err != nil || en.QRSVG != "" || en.Secret == "" {
		t.Errorf("a QR code that is not an SVG: %+v (%v)", en, err)
	}
	// an answer without a secret or with an id that is not a UUID is not an enrolment
	f.set("POST /factors", rep{status: 200, body: `{"id":"../x","totp":{"secret":"S","uri":"u"}}`})
	if _, err := c.MFAEnroll(t.Context(), access); err != ErrUnavailable {
		t.Errorf("a bad id = %v", err)
	}
}

func TestSvgOf(t *testing.T) {
	const svg = `<svg xmlns="http://www.w3.org/2000/svg"></svg>`
	for in, want := range map[string]string{
		"data:image/svg+xml;utf-8," + svg:                              svg,
		"data:image/svg+xml;charset=utf-8," + svg:                      svg,
		"data:image/svg+xml;utf-8,%3Csvg%20a%3D%221%22%3E%3C%2Fsvg%3E": `<svg a="1"></svg>`,
		svg: svg,
		"data:image/svg+xml;utf-8,<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" + svg:                                   svg,
		"data:image/svg+xml;utf-8,<?xml version=\"1.0\"?><!DOCTYPE svg PUBLIC \"-//W3C//DTD SVG 1.1//EN\" \"x\">" + svg: svg,
		"<?xml version=\"1.0\"?><html></html>":                                                                          "",
		"<svg xmlns=\"http://www.w3.org/2000/svg\">":                                                                    "",
		"data:image/png;base64,AAAA":                                                                                    "",
		"data:image/svg+xml;utf-8,<script>x</script>":                                                                   "",
		"data:text/html,<svg>":                                                                                          "",
		"":                                                                                                              "",
	} {
		if got := svgOf(in); got != want {
			t.Errorf("svgOf(%.40q) = %q, want %q", in, got, want)
		}
	}
}

func TestMFAVerify_ChallengesThenVerifiesAndReturnsTheNewTokenSet(t *testing.T) {
	access := jwtWith(map[string]any{"aal": "aal1"})
	f := newFake(t, map[string]rep{
		"POST /factors/" + factorUUID + "/challenge": {status: 200, body: `{"id":"` + chalUUID + `","type":"totp","expires_at":1}`},
		"POST /factors/" + factorUUID + "/verify":    {status: 200, body: tokenBody("aal2", "", "rt-aal2")},
	})
	c := f.client(t)
	ts, err := c.MFAVerify(t.Context(), access, factorUUID, "123456")
	if err != nil || ts.AAL != "aal2" || ts.RefreshToken != "rt-aal2" {
		t.Fatalf("MFAVerify = %+v, %v", ts, err)
	}
	reqs := f.requests()
	if len(reqs) != 2 || !strings.HasSuffix(reqs[0].Path, "/challenge") || !strings.HasSuffix(reqs[1].Path, "/verify") {
		t.Fatalf("requests = %+v, want the challenge, then the verify", reqs)
	}
	for _, r := range reqs {
		if r.Header.Get("Authorization") != "Bearer "+access || r.Header.Get("apikey") != testAnon {
			t.Errorf("%s: headers %v", r.Path, r.Header)
		}
	}
	if body := mustJSON(t, reqs[1].Body); len(body) != 2 || body["challenge_id"] != chalUUID || body["code"] != "123456" {
		t.Errorf("verify body = %v", body)
	}

	// what is never sent: an id that is not a UUID (it would be a path), and a code that is empty or has a control character
	before := len(f.requests())
	for _, id := range []string{"../../admin/users", factorUUID + "/../x", "x", "", factorUUID + "?a=b"} {
		if _, err := c.MFAVerify(t.Context(), access, id, "123456"); err != ErrMFACodeInvalid {
			t.Errorf("factor id %q = %v, want ErrMFACodeInvalid", id, err)
		}
	}
	for _, code := range []string{"", "12\n34"} {
		if _, err := c.MFAVerify(t.Context(), access, factorUUID, code); err != ErrMFACodeInvalid {
			t.Errorf("code %q = %v, want ErrMFACodeInvalid", code, err)
		}
	}
	if len(f.requests()) != before {
		t.Errorf("%d requests were sent for input that is never valid", len(f.requests())-before)
	}
}

func TestInvite_UsesTheServiceKeyAndReturnsTheNewLoginsId(t *testing.T) {
	f := newFake(t, map[string]rep{"POST /invite": {status: 200, body: `{"id":"` + strings.ToUpper(userUUID) + `","email":"new@example.test","aud":"authenticated"}`}})
	c := f.client(t)
	id, err := c.Invite(t.Context(), "new@example.test", "https://app.example.test")
	if err != nil || id != userUUID { // lower case, as the platform stores ids
		t.Fatalf("Invite = %q, %v", id, err)
	}
	rq := f.requests()[0]
	if rq.Method != "POST" || rq.Path != "/invite" || rq.Query != "redirect_to=https%3A%2F%2Fapp.example.test" {
		t.Errorf("request = %s %s?%s", rq.Method, rq.Path, rq.Query)
	}
	if rq.Header.Get("Authorization") != "Bearer "+testService || rq.Header.Get("apikey") != testService {
		t.Errorf("the invite must carry the service key, got Authorization %q, apikey %q", rq.Header.Get("Authorization"), rq.Header.Get("apikey"))
	}
	if body := mustJSON(t, rq.Body); len(body) != 1 || body["email"] != "new@example.test" {
		t.Errorf("body = %v", body)
	}
	// the control: the user routes never carry the service key (the table of every other route is above; this is the reverse)
	_, _ = c.Refresh(t.Context(), "rt") // the fake has no /token route: only the headers of the request matter here
	if len(f.requests()) != 2 {
		t.Fatalf("%d requests, want the invite and the refresh", len(f.requests()))
	}
	for _, r := range f.requests()[1:] {
		if contains(fmt.Sprint(r.Header), testService) {
			t.Errorf("a user route carried the service key: %v", r.Header)
		}
	}
}

func TestInvite_ItsFailuresAreTheAdminStoresClasses(t *testing.T) {
	cases := []struct {
		name     string
		rep      rep
		wantIs   error
		wantInvl bool
	}{
		{"an address that is registered", rep{status: 422, body: errBody(422, "email_exists")}, admin.ErrAlreadyExists, false},
		{"the older wording of the same", rep{status: 422, body: `{"msg":"A user with this email address has already been registered ` + canary + `"}`}, admin.ErrAlreadyExists, false},
		{"an address GoTrue refuses", rep{status: 400, body: errBody(400, "validation_failed")}, admin.ErrInvalid, true},
		{"the service key is refused", rep{status: 401, body: errBody(401, "bad_jwt")}, admin.ErrInviteUnavailable, false},
		{"not an admin", rep{status: 403, body: errBody(403, "not_admin")}, admin.ErrInviteUnavailable, false},
		{"GoTrue fails", rep{status: 500, body: errBody(500, "unexpected_failure")}, admin.ErrInviteUnavailable, false},
		{"GoTrue is down", rep{status: 503, body: canary}, admin.ErrInviteUnavailable, false},
		{"rate limited", rep{status: 429, body: errBody(429, "over_email_send_rate_limit")}, admin.ErrInviteUnavailable, false},
		{"a route GoTrue does not have", rep{status: 404, body: errBody(404, "not_found")}, admin.ErrInviteUnavailable, false},
		{"an answer with no user id", rep{status: 200, body: `{"email":"x@example.test"}`}, admin.ErrInviteUnavailable, false},
		{"an answer that is not JSON", rep{status: 200, body: "<html>" + canary}, admin.ErrInviteUnavailable, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, map[string]rep{"POST /invite": c.rep})
			id, err := f.client(t).Invite(t.Context(), "new@example.test", "")
			if id != "" || !errors.Is(err, c.wantIs) {
				t.Fatalf("Invite = %q, %v; want %v", id, err, c.wantIs)
			}
			if strings.Contains(err.Error(), canary) || strings.Contains(err.Error(), testService) {
				t.Errorf("the error carries GoTrue's words or the key: %v", err)
			}
			var ve *admin.ValidationError
			if errors.As(err, &ve) != c.wantInvl {
				t.Errorf("validation error = %v, want %v", errors.As(err, &ve), c.wantInvl)
			}
		})
	}
	// no service key: nothing is sent
	f := newFake(t, map[string]rep{"POST /invite": {status: 200, body: `{"id":"` + userUUID + `"}`}})
	noKey, _ := New(Config{BaseURL: f.srv.URL, AnonKey: testAnon})
	if _, err := noKey.Invite(t.Context(), "new@example.test", ""); !errors.Is(err, admin.ErrInviteUnavailable) || len(f.requests()) != 0 {
		t.Errorf("without a service key: %v after %d requests", err, len(f.requests()))
	}
	var nilClient *Client
	if _, err := nilClient.Invite(t.Context(), "new@example.test", ""); !errors.Is(err, admin.ErrInviteUnavailable) {
		t.Errorf("a nil client = %v", err)
	}
	// the control: with the key it is sent and answers
	if id, err := f.client(t).Invite(t.Context(), "new@example.test", ""); err != nil || id != userUUID || len(f.requests()) != 1 {
		t.Errorf("control: %q, %v, %d requests", id, err, len(f.requests()))
	}
	// an address that cannot be one, and a redirect that is not an address, are refused before anything is sent
	for _, email := range []string{"", "a b@example.test", "a\n@example.test", strings.Repeat("a", 400) + "@example.test"} {
		if _, err := f.client(t).Invite(t.Context(), email, ""); !errors.Is(err, admin.ErrInvalid) {
			t.Errorf("address %.20q = %v, want a validation error", email, err)
		}
	}
	if _, err := f.client(t).Invite(t.Context(), "new@example.test", "javascript:alert(1)"); !errors.Is(err, admin.ErrInviteUnavailable) {
		t.Errorf("a bad redirect = %v", err)
	}
	if len(f.requests()) != 1 {
		t.Errorf("%d requests, want only the control's", len(f.requests()))
	}
	// GoTrue unreachable: the server is closed
	dead := newFake(t, nil)
	c := dead.client(t)
	dead.srv.Close()
	if _, err := c.Invite(t.Context(), "new@example.test", ""); !errors.Is(err, admin.ErrInviteUnavailable) {
		t.Errorf("an unreachable GoTrue = %v, want ErrInviteUnavailable", err)
	}
}

// ---- the closed set of errors ----------------------------------------------------------------------------------------------------------------------------------------------------------

// secretsOfTheCall are the values the calls below put in a request: none of them may come back in an error.
const (
	secretPassword = "pw-secret-canary"
	secretRefresh  = "refresh-secret-XYZ123"
	secretCode     = "654321"
)

func TestErrors_EveryAnswerIsOneOfTheClosedSetAndNothingOfGoTrueOrTheCallerIsInIt(t *testing.T) {
	access := jwtWith(map[string]any{"sub": "access-secret-XYZ123"})
	type call struct {
		name  string
		route string
		do    func(c *Client) error
	}
	calls := []call{
		{"PasswordLogin", "POST /token", func(c *Client) error {
			_, e := c.PasswordLogin(t.Context(), "u@example.test", secretPassword)
			return e
		}},
		{"Refresh", "POST /token", func(c *Client) error { _, e := c.Refresh(t.Context(), secretRefresh); return e }},
		{"Logout", "POST /logout", func(c *Client) error { return c.Logout(t.Context(), access) }},
		{"Recover", "POST /recover", func(c *Client) error { return c.Recover(t.Context(), "u@example.test", "") }},
		{"UpdatePassword", "PUT /user", func(c *Client) error { return c.UpdatePassword(t.Context(), access, secretPassword) }},
		{"MFAEnroll", "POST /factors", func(c *Client) error { _, e := c.MFAEnroll(t.Context(), access); return e }},
		{"MFAVerify", "POST /factors/" + factorUUID + "/challenge", func(c *Client) error {
			_, e := c.MFAVerify(t.Context(), access, factorUUID, secretCode)
			return e
		}},
	}
	closed := []error{ErrInvalidCredentials, ErrSessionExpired, ErrWeakPassword, ErrRateLimited, ErrUnavailable, ErrLinkInvalid, ErrMFACodeInvalid, ErrAlreadyRegistered, ErrNotConfigured}
	isClosed := func(err error) bool {
		for _, e := range closed {
			if err == e { // the sentinel itself, never a wrapper that could carry text
				return true
			}
		}
		return false
	}

	// what each method answers to each GoTrue refusal: the mapping is the contract
	type want struct {
		code   string
		status int
		into   map[string]error
	}
	table := []want{
		{"invalid_credentials", 400, map[string]error{"PasswordLogin": ErrInvalidCredentials, "Refresh": ErrSessionExpired}},
		{"user_not_found", 400, map[string]error{"PasswordLogin": ErrInvalidCredentials}},
		{"email_not_confirmed", 400, map[string]error{"PasswordLogin": ErrInvalidCredentials}},
		{"user_banned", 400, map[string]error{"PasswordLogin": ErrInvalidCredentials, "Refresh": ErrSessionExpired, "Logout": ErrSessionExpired, "MFAEnroll": ErrSessionExpired}},
		{"validation_failed", 400, map[string]error{"PasswordLogin": ErrInvalidCredentials, "Refresh": ErrSessionExpired, "UpdatePassword": ErrWeakPassword, "MFAVerify": ErrMFACodeInvalid, "Recover": ErrInvalidCredentials}},
		{"refresh_token_not_found", 400, map[string]error{"Refresh": ErrSessionExpired}},
		{"refresh_token_already_used", 400, map[string]error{"Refresh": ErrSessionExpired}},
		{"session_not_found", 403, map[string]error{"Refresh": ErrSessionExpired, "Logout": ErrSessionExpired, "UpdatePassword": ErrSessionExpired, "MFAEnroll": ErrSessionExpired, "MFAVerify": ErrSessionExpired}},
		{"bad_jwt", 401, map[string]error{"Logout": ErrSessionExpired, "UpdatePassword": ErrSessionExpired, "MFAEnroll": ErrSessionExpired, "MFAVerify": ErrSessionExpired}},
		{"weak_password", 422, map[string]error{"UpdatePassword": ErrWeakPassword}},
		{"same_password", 422, map[string]error{"UpdatePassword": ErrWeakPassword}},
		{"over_request_rate_limit", 429, map[string]error{"PasswordLogin": ErrRateLimited, "Refresh": ErrRateLimited, "Logout": ErrRateLimited, "Recover": ErrRateLimited, "UpdatePassword": ErrRateLimited, "MFAEnroll": ErrRateLimited, "MFAVerify": ErrRateLimited}},
		{"over_email_send_rate_limit", 429, map[string]error{"Recover": ErrRateLimited}},
		{"mfa_verification_failed", 400, map[string]error{"MFAVerify": ErrMFACodeInvalid}},
		{"mfa_factor_not_found", 404, map[string]error{"MFAVerify": ErrMFACodeInvalid}},
		{"unexpected_failure", 500, map[string]error{"PasswordLogin": ErrUnavailable, "Refresh": ErrUnavailable, "Logout": ErrUnavailable, "Recover": ErrUnavailable, "UpdatePassword": ErrUnavailable, "MFAEnroll": ErrUnavailable, "MFAVerify": ErrUnavailable}},
		{"some_code_nobody_knows", 400, map[string]error{"PasswordLogin": ErrUnavailable, "Refresh": ErrUnavailable, "Logout": ErrUnavailable, "Recover": ErrUnavailable, "UpdatePassword": ErrUnavailable, "MFAEnroll": ErrUnavailable, "MFAVerify": ErrUnavailable}},
		{"some_code_nobody_knows", 404, map[string]error{"PasswordLogin": ErrUnavailable, "Refresh": ErrUnavailable}},
		{"some_code_nobody_knows", 401, map[string]error{"Logout": ErrSessionExpired, "UpdatePassword": ErrSessionExpired, "MFAEnroll": ErrSessionExpired, "MFAVerify": ErrSessionExpired, "PasswordLogin": ErrUnavailable, "Refresh": ErrUnavailable}},
		{"some_code_nobody_knows", 502, map[string]error{"PasswordLogin": ErrUnavailable}},
	}
	checked := 0
	for _, w := range table {
		for _, cl := range calls {
			expected, ok := w.into[cl.name]
			if !ok {
				continue
			}
			route := cl.route
			t.Run(fmt.Sprintf("%s/%s/%d", cl.name, w.code, w.status), func(t *testing.T) {
				f := newFake(t, map[string]rep{route: {status: w.status, body: errBody(w.status, w.code)}})
				err := cl.do(f.client(t))
				if err != expected {
					t.Fatalf("%s answered %v to %d %s, want %v", cl.name, err, w.status, w.code, expected)
				}
				if !isClosed(err) {
					t.Fatalf("%v is not one of the closed set", err)
				}
				// the property: GoTrue's words (the canary is in every body), and every value the call carried, are in nothing the client returns
				for _, leak := range []string{canary, w.code, secretPassword, secretRefresh, secretCode, "access-secret-XYZ123", f.srv.URL, "127.0.0.1"} {
					if strings.Contains(err.Error(), leak) || strings.Contains(fmt.Sprintf("%#v %+v %q", err, err, err), leak) {
						t.Errorf("the error carries %q: %v", leak, err)
					}
				}
			})
			checked++
		}
	}
	if checked < 50 {
		t.Fatalf("only %d cases ran: the table matched too little", checked)
	}
	// the control of the property: a success is nil, so the checks above could have failed
	f := newFake(t, map[string]rep{"POST /logout": {status: 204}, "POST /recover": {status: 200, body: "{}"}})
	if err := calls[2].do(f.client(t)); err != nil {
		t.Errorf("control: a 204 logout = %v", err)
	}
	if err := calls[3].do(f.client(t)); err != nil {
		t.Errorf("control: a 200 recover = %v", err)
	}
}

func TestErrors_TheOlderOAuthShapeAndBareTextAreClassifiedAndStillNotShown(t *testing.T) {
	for _, c := range []struct {
		name string
		rep  rep
		do   func(*Client) error
		want error
	}{
		{"invalid_grant with the credentials text", rep{400, `{"error":"invalid_grant","error_description":"Invalid login credentials ` + canary + `"}`, nil, 0}, func(c *Client) error { _, e := c.PasswordLogin(t.Context(), "u@example.test", "pw"); return e }, ErrInvalidCredentials},
		{"invalid_grant on a refresh", rep{400, `{"error":"invalid_grant","error_description":"Invalid Refresh Token: Already Used ` + canary + `"}`, nil, 0}, func(c *Client) error { _, e := c.Refresh(t.Context(), "rt"); return e }, ErrSessionExpired},
		{"text only: refresh token", rep{400, `{"msg":"Invalid Refresh Token: Refresh Token Not Found ` + canary + `"}`, nil, 0}, func(c *Client) error { _, e := c.Refresh(t.Context(), "rt"); return e }, ErrSessionExpired},
		{"text only: password too weak", rep{422, `{"msg":"Password should be at least 6 characters ` + canary + `"}`, nil, 0}, func(c *Client) error { return c.UpdatePassword(t.Context(), jwtWith(nil), "pw") }, ErrWeakPassword},
		{"text only: wrong code", rep{400, `{"msg":"Invalid TOTP code entered ` + canary + `"}`, nil, 0}, func(c *Client) error { _, e := c.MFAVerify(t.Context(), jwtWith(nil), factorUUID, "123456"); return e }, ErrMFACodeInvalid},
		{"a body that is not JSON", rep{400, canary, nil, 0}, func(c *Client) error { _, e := c.Refresh(t.Context(), "rt"); return e }, ErrUnavailable},
		{"an empty body", rep{400, "", nil, 0}, func(c *Client) error { _, e := c.PasswordLogin(t.Context(), "u@example.test", "pw"); return e }, ErrUnavailable},
		{"a JSON array", rep{400, `["` + canary + `"]`, nil, 0}, func(c *Client) error { _, e := c.PasswordLogin(t.Context(), "u@example.test", "pw"); return e }, ErrUnavailable},
		{"a number for the code", rep{400, `{"code":400,"error_code":42,"msg":"` + canary + `"}`, nil, 0}, func(c *Client) error { _, e := c.PasswordLogin(t.Context(), "u@example.test", "pw"); return e }, ErrUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, map[string]rep{"POST /token": c.rep, "PUT /user": c.rep, "POST /factors/" + factorUUID + "/challenge": rep{status: 200, body: `{"id":"` + chalUUID + `"}`}, "POST /factors/" + factorUUID + "/verify": c.rep})
			if err := c.do(f.client(t)); err != c.want {
				t.Fatalf("answered %v, want %v", err, c.want)
			}
		})
	}
}

// ---- the limits of a call --------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestCalls_TimeOutAfterTheBoundAndReturnUnavailable(t *testing.T) {
	if callTimeout != 10*time.Second {
		t.Fatalf("the call timeout is %v, the contract says ten seconds", callTimeout)
	}
	f := newFake(t, map[string]rep{"POST /token": {status: 200, body: tokenBody("aal1", "", "rt"), delay: 3 * time.Second}})
	c := f.client(t)
	c.http.Timeout = 150 * time.Millisecond // the same mechanism as the real bound, shortened for the test
	start := time.Now()
	if _, err := c.Refresh(t.Context(), "rt"); err != ErrUnavailable {
		t.Fatalf("a slow GoTrue = %v, want ErrUnavailable", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the call took %v: the timeout did not bite", took)
	}
	// the control: the same fake without the delay answers in time
	f.set("POST /token", rep{status: 200, body: tokenBody("aal1", "", "rt")})
	if _, err := c.Refresh(t.Context(), "rt"); err != nil {
		t.Fatalf("control: %v", err)
	}
	if real := f.client(t).http.Timeout; real != callTimeout {
		t.Errorf("the client's timeout is %v, want %v", real, callTimeout)
	}
}

func TestCalls_AResponseOverOneMiBIsRefusedAndOneJustUnderIsRead(t *testing.T) {
	pad := func(n int) string { return strings.Repeat("a", n) }
	mk := func(n int) string {
		return `{"access_token":"` + jwtWith(nil) + `","refresh_token":"rt","expires_in":60,"pad":"` + pad(n) + `"}`
	}
	under := mk(int(maxResponse) - 2048)
	over := mk(int(maxResponse) + 10)
	if int64(len(under)) > maxResponse || int64(len(over)) <= maxResponse {
		t.Fatalf("the fixtures are %d and %d bytes: they must straddle %d", len(under), len(over), maxResponse)
	}
	f := newFake(t, map[string]rep{"POST /token": {status: 200, body: under}})
	c := f.client(t)
	if _, err := c.Refresh(t.Context(), "rt"); err != nil {
		t.Fatalf("a response just under the cap = %v, want it read", err)
	}
	f.set("POST /token", rep{status: 200, body: over})
	if _, err := c.Refresh(t.Context(), "rt"); err != ErrUnavailable {
		t.Fatalf("a response over the cap = %v, want ErrUnavailable", err)
	}
	// an error body over the cap is no more readable
	f.set("POST /token", rep{status: 400, body: `{"error_code":"invalid_credentials","msg":"` + pad(int(maxResponse)+10) + `"}`})
	if _, err := c.PasswordLogin(t.Context(), "u@example.test", "pw"); err != ErrUnavailable {
		t.Fatalf("an error body over the cap = %v, want ErrUnavailable (not a classification of a body that was cut)", err)
	}
}

func TestCalls_ARedirectIsNeverFollowedAndNothingIsSentToWhereItPointed(t *testing.T) {
	hits := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(200)
		_, _ = w.Write([]byte(tokenBody("aal1", "", "rt")))
	}))
	defer target.Close()
	for _, status := range []int{301, 302, 303, 307, 308} {
		f := newFake(t, map[string]rep{"POST /token": {status: status, header: map[string]string{"Location": target.URL + "/token"}}, "POST /logout": {status: status, header: map[string]string{"Location": target.URL}}})
		c := f.client(t)
		if _, err := c.Refresh(t.Context(), "rt"); err != ErrUnavailable {
			t.Errorf("a %d = %v, want ErrUnavailable", status, err)
		}
		if err := c.Logout(t.Context(), jwtWith(nil)); err != ErrUnavailable {
			t.Errorf("a %d on a bearer call = %v, want ErrUnavailable", status, err)
		}
	}
	if hits != 0 {
		t.Fatalf("the redirect target was asked %d times: a redirect was followed (with the bearer token)", hits)
	}
	// the control: the target does answer when it is asked directly, so zero hits mean the client did not follow
	c, _ := New(Config{BaseURL: target.URL, AnonKey: testAnon})
	if _, err := c.Refresh(t.Context(), "rt"); err != nil || hits != 1 {
		t.Fatalf("control: %v, %d hits", err, hits)
	}
}

func TestCalls_TLSVerificationIsOnAndTheClientDoesNotUseAProxy(t *testing.T) {
	srv, pool := tlsFake(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(tokenBody("aal1", "", "rt")))
	})
	c, err := New(Config{BaseURL: srv.URL, AnonKey: testAnon})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(t.Context(), "rt"); err != ErrUnavailable {
		t.Fatalf("a server whose certificate nobody trusts = %v, want ErrUnavailable", err)
	}
	tr := c.http.Transport.(*http.Transport)
	if tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("the transport skips TLS verification")
	}
	if tr.Proxy != nil {
		t.Error("the transport has a proxy function")
	}
	// the control: the same server answers once its certificate is trusted, so the refusal above was the verification
	trusting(c, pool)
	if _, err := c.Refresh(t.Context(), "rt"); err != nil {
		t.Fatalf("control: a trusted certificate = %v", err)
	}
}

func TestCalls_TheCallersCancellationIsTheCallersErrorNotAGoTrueClass(t *testing.T) {
	f := newFake(t, map[string]rep{"POST /token": {status: 200, body: tokenBody("aal1", "", "rt"), delay: 3 * time.Second}})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := f.client(t).Refresh(ctx, "rt"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a cancelled call = %v, want the context's own error", err)
	}
}

func TestCalls_NothingIsSentForInputThatCannotBeRight(t *testing.T) {
	f := newFake(t, map[string]rep{})
	c := f.client(t)
	if _, err := c.PasswordLogin(t.Context(), "", "pw"); err != ErrInvalidCredentials {
		t.Errorf("no address = %v", err)
	}
	if _, err := c.PasswordLogin(t.Context(), "u@example.test", ""); err != ErrInvalidCredentials {
		t.Errorf("no password = %v", err)
	}
	if _, err := c.PasswordLogin(t.Context(), "u@example.test\r\nX: y", "pw"); err != ErrInvalidCredentials {
		t.Errorf("an address with a line break = %v", err)
	}
	if _, err := c.PasswordLogin(t.Context(), "u@example.test", strings.Repeat("p", maxPassword+1)); err != ErrInvalidCredentials {
		t.Errorf("a password over the limit = %v", err)
	}
	if _, err := c.Refresh(t.Context(), ""); err != ErrSessionExpired {
		t.Errorf("no refresh token = %v", err)
	}
	if err := c.Recover(t.Context(), "", ""); err != ErrInvalidCredentials {
		t.Errorf("recover with no address = %v", err)
	}
	if got := len(f.requests()); got != 0 {
		t.Errorf("%d requests were sent", got)
	}
}

func TestSecrets_TheServiceKeyAndTheAnonKeyDoNotPrintFromTheClient(t *testing.T) {
	c, err := New(Config{BaseURL: "http://gotrue:9999", AnonKey: testAnon, ServiceKey: config.Secret(testService)})
	if err != nil {
		t.Fatal(err)
	}
	if !c.HasServiceKey() {
		t.Fatal("the control: the client has a service key")
	}
	if strings.Contains(fmt.Sprintf("%v %+v", c.service, c.service), testService) {
		t.Error("the service key prints")
	}
	var nilClient *Client
	if nilClient.HasServiceKey() {
		t.Error("a nil client has a service key")
	}
}

// endless is a response body that never ends and counts what was read from it.
type endless struct{ n int64 }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	e.n += int64(len(p))
	return len(p), nil
}
func (e *endless) Close() error { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCalls_AnEndlessBodyIsReadNoFurtherThanTheCap(t *testing.T) {
	body := &endless{}
	c, err := New(Config{BaseURL: "http://gotrue.invalid:9999", AnonKey: testAnon})
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: body}, nil
	})
	if _, err := c.Refresh(t.Context(), "rt"); err != ErrUnavailable {
		t.Fatalf("an endless body = %v, want ErrUnavailable", err)
	}
	if body.n > maxResponse+1 || body.n < maxResponse {
		t.Fatalf("%d bytes were read from an endless body, want exactly the cap plus one (%d)", body.n, maxResponse+1)
	}
	// the control: a body that ends is read to its end and understood
	ok := `{"access_token":"` + jwtWith(nil) + `","refresh_token":"rt"}`
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(ok))}, nil
	})
	if _, err := c.Refresh(t.Context(), "rt"); err != nil {
		t.Fatalf("control: %v", err)
	}
}

// A QR code of the size an otpauth address needs is a picture of a few hundred kilobytes (one <rect> per dark module): it is passed on. One far beyond what GoTrue can send is not.
func TestSvgOf_ALargeQRPictureIsPassedOn(t *testing.T) {
	big := `<?xml version="1.0"?>` + "\n<!-- Generated by SVGo -->\n" + `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat(`<rect x="3" y="3" width="3" height="3" style="fill:black"/>`, 6000) + "</svg>\n"
	if len(big) < 300<<10 {
		t.Fatalf("the fixture is only %d bytes: it must be larger than the old cap of 256 KiB", len(big))
	}
	if got := svgOf("data:image/svg+xml;utf-8," + big); !strings.HasPrefix(got, "<svg") || !strings.HasSuffix(strings.TrimSpace(got), "</svg>") {
		t.Fatalf("a %d-byte QR picture was left out", len(big))
	}
	if got := svgOf(big); got == "" {
		t.Fatal("the raw SVG form (what GoTrue sends) was left out")
	}
	tooBig := `<svg xmlns="x">` + strings.Repeat("<rect/>", 200000) + "</svg>"
	if got := svgOf(tooBig); got != "" {
		t.Fatalf("a %d-byte picture was passed on", len(tooBig))
	}
}
