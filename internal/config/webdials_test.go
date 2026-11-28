package config

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// The web app's dials and the sign-in dials (Phase 6 chunk A2, changed by Phase 7 chunk C1; web.go and gotrue.go): PLATFORM_WEB_DIR switches the serving of the built app on, and with it
// PLATFORM_GOTRUE_URL and PLATFORM_PUBLIC_SUPABASE_ANON_KEY are required (the app signs in through the platform's own /session/ routes, which call GoTrue). PLATFORM_GOTRUE_SERVICE_KEY is the optional
// key of the admin invitation and PLATFORM_SESSION_MAX_DAYS is the cookie's lifetime. internal/webapp's, internal/gotrue's and internal/session's own tests prove what the service does with them; these prove
// the dials' own rules. The anon key is a PUBLIC key by design, and every value below that looks like a key is built at run time or is a plain word (a long quoted literal next to the word "key" is what a
// secret scanner flags).

const (
	webURL = "https://abcdefgh.supabase.example/auth/v1"
	webKey = "anon-anon-anon-anon"
	svcKey = "service-service-service"
)

func problemsOf(t *testing.T, err error) []Problem {
	t.Helper()
	var ce *Error
	if !errors.As(err, &ce) {
		t.Fatalf("Load = %v, want *Error", err)
	}
	return ce.Problems
}

func TestWebDials_AreOptionalOffByDefaultAndOnlyTheServiceKeyIsSecret(t *testing.T) {
	byName := map[string]Var{}
	for _, v := range Vars() {
		byName[v.Name] = v
	}
	for name, secret := range map[string]bool{VarWebDir: false, VarPublicSupabaseAnonKey: false, VarGoTrueURL: false, VarGoTrueServiceKey: true} {
		v, ok := byName[name]
		if !ok || v.Required || v.Secret != secret || v.Default != "(unset)" {
			t.Errorf("%s must be declared optional, secret=%v, with the default (unset), got %+v", name, secret, v)
		}
	}
	if v := byName[VarSessionMaxDays]; v.Required || v.Secret || v.Default != "30" {
		t.Errorf("%s must default to 30 and be optional and public, got %+v", VarSessionMaxDays, v)
	}
	// the control the loop above stands on: a dial that IS required or secret fails the same predicate
	if v := byName[VarDatabaseURL]; v.Required && v.Secret && v.Default == "(unset)" {
		t.Fatal("control failed: the predicate cannot tell a required secret from an optional public dial")
	}
	// the browser-facing address is gone from Vars() (removed.go names it; the tests of the removed variables prove that Load ignores it)
	for name := range byName {
		if strings.HasSuffix(name, "SUPABASE_URL") {
			t.Errorf("%s is a browser-facing address and the browser is given none any more", name)
		}
	}

	cfg, err := Load(envOf(base()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebDir != "" || cfg.GoTrueURL != "" || cfg.PublicSupabaseAnonKey != "" || cfg.GoTrueServiceKey != "" || cfg.SessionMax != 30*24*time.Hour {
		t.Fatalf("the app is off by default, but the Config holds %q, %q, %q, %v, %v", cfg.WebDir, cfg.GoTrueURL, cfg.PublicSupabaseAnonKey, cfg.GoTrueServiceKey, cfg.SessionMax)
	}
	// the marker and blank values mean unset, exactly as for every other optional dial
	for _, raw := range []string{"(unset)", "  ", "\n"} {
		env := with(with(with(with(base(), VarWebDir, raw), VarGoTrueURL, raw), VarPublicSupabaseAnonKey, raw), VarGoTrueServiceKey, raw)
		if again, err := Load(envOf(env)); err != nil || again != cfg {
			t.Errorf("%q loaded to %v (%v), want the same Config as the unset environment", raw, again, err)
		}
	}
}

func TestWebDials_TheAppCannotBeServedWithoutWhatThePlatformNeedsToSignUsersIn(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want []string // the dials the problems name, in order
	}{
		{"neither", with(base(), VarWebDir, "/srv/web"), []string{VarGoTrueURL, VarPublicSupabaseAnonKey}},
		{"only the address", with(with(base(), VarWebDir, "/srv/web"), VarGoTrueURL, webURL), []string{VarPublicSupabaseAnonKey}},
		{"only the key", with(with(base(), VarWebDir, "/srv/web"), VarPublicSupabaseAnonKey, webKey), []string{VarGoTrueURL}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(envOf(c.env))
			ps := problemsOf(t, err)
			var got []string
			for _, p := range ps {
				got = append(got, p.Name)
				if !strings.Contains(p.Reason, VarWebDir) || !strings.Contains(p.Reason, "required") {
					t.Errorf("the reason for %s is %q, want it to say it is required when %s is set", p.Name, p.Reason, VarWebDir)
				}
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("problems name %v, want %v", got, c.want)
			}
			if !strings.Contains(err.Error(), c.want[0]) {
				t.Errorf("the message does not name the dial: %v", err)
			}
			if strings.Contains(err.Error(), "/srv/web") || strings.Contains(err.Error(), webKey) || strings.Contains(err.Error(), webURL) {
				t.Errorf("the message echoes a value: %v", err)
			}
		})
	}

	// the twin that differs in exactly this: with both dials the same directory loads, and the values arrive (the address loses its trailing slashes)
	cfg, err := Load(envOf(with(with(with(base(), VarWebDir, "/srv/web"), VarGoTrueURL, webURL+"//"), VarPublicSupabaseAnonKey, webKey)))
	if err != nil {
		t.Fatalf("the complete set was refused: %v", err)
	}
	if cfg.WebDir != "/srv/web" || cfg.GoTrueURL != webURL || cfg.PublicSupabaseAnonKey != webKey {
		t.Fatalf("the complete set loaded as %q, %q, %q", cfg.WebDir, cfg.GoTrueURL, cfg.PublicSupabaseAnonKey)
	}
	// and the other direction is not a problem: the sign-in dials alone describe a project and serve nothing of the app
	only, err := Load(envOf(with(with(base(), VarGoTrueURL, webURL), VarPublicSupabaseAnonKey, webKey)))
	if err != nil || only.WebDir != "" || only.GoTrueURL != webURL {
		t.Fatalf("the sign-in dials without PLATFORM_WEB_DIR: %v (%v)", only, err)
	}
	// a dial that is invalid is reported as invalid, and the cross-check does not pile a second problem on it
	_, err = Load(envOf(with(with(with(base(), VarWebDir, "/srv/web"), VarGoTrueURL, "ftp://x.example"), VarPublicSupabaseAnonKey, webKey)))
	if ps := problemsOf(t, err); len(ps) != 1 || ps[0].Name != VarGoTrueURL || strings.Contains(ps[0].Reason, "required") {
		t.Fatalf("an invalid address with the app switched on gave %+v, want one problem that says it is invalid", ps)
	}
}

func TestGoTrueServiceKey_NeedsTheAddressAndIsNeverPrinted(t *testing.T) {
	_, err := Load(envOf(with(base(), VarGoTrueServiceKey, svcKey)))
	ps := problemsOf(t, err)
	if len(ps) != 1 || ps[0].Name != VarGoTrueServiceKey || !strings.Contains(ps[0].Reason, VarGoTrueURL) {
		t.Fatalf("a service key with no address gave %+v, want one problem that names %s and says why", ps, VarGoTrueURL)
	}
	if strings.Contains(err.Error(), svcKey) {
		t.Errorf("the message echoes the key: %v", err)
	}
	// the twin: with the address it loads, without the app being served
	cfg, err := Load(envOf(with(with(base(), VarGoTrueServiceKey, svcKey), VarGoTrueURL, webURL)))
	if err != nil || cfg.GoTrueServiceKey.Reveal() != svcKey || cfg.WebDir != "" {
		t.Fatalf("the service key with the address: %v (%v)", cfg, err)
	}
	for name, text := range map[string]string{"String": cfg.String(), "GoString": cfg.GoString(), "LogValue": cfg.LogValue().String()} {
		if strings.Contains(text, svcKey) {
			t.Errorf("%s prints the service key: %s", name, text)
		}
	}
	if !strings.Contains(cfg.String(), "gotrue_service_key=[redacted]") {
		t.Errorf("the rendering does not say the key is set: %s", cfg.String())
	}
	if off, _ := Load(envOf(base())); !strings.Contains(off.String(), "gotrue_service_key=(unset)") {
		t.Errorf("an off Config does not say so: %s", off.String())
	}
}

func TestWebDials_ValueRules(t *testing.T) {
	long := strings.Repeat("a", maxWebDirBytes+1)
	for _, c := range []struct {
		name, dial, value, reason string
	}{
		{"a NUL in the path", VarWebDir, "/srv/we\x00b", "directory path"},
		{"a line break in the path", VarWebDir, "/srv/we\nb", "directory path"},
		{"a tab in the path", VarWebDir, "/srv/we\tb", "directory path"},
		{"a path over the limit", VarWebDir, long, "4096"},
		{"bytes that are not text", VarWebDir, "/srv/we\xffb", "directory path"},
		{"a space in the key", VarPublicSupabaseAnonKey, "two words-XYZ123", "printable ASCII"},
		{"a non-ASCII key", VarPublicSupabaseAnonKey, "café-key-XYZ123", "printable ASCII"},
		{"a tab in the key", VarPublicSupabaseAnonKey, "tab\tkey-XYZ123", "printable ASCII"},
		{"a key over the limit", VarPublicSupabaseAnonKey, strings.Repeat("k", maxAnonKeyBytes+1), "2048"},
		{"a bad address", VarGoTrueURL, "ftp://supabase-XYZ123.example", "http or https URL"},
		{"an address with credentials", VarGoTrueURL, "https://user-XYZ123:pw-XYZ123@supabase.example", "no credentials"},
		{"an address with a query", VarGoTrueURL, "https://supabase-XYZ123.example/auth?a=b", "no credentials, query or fragment"},
		{"a space in the service key", VarGoTrueServiceKey, "two words-XYZ123", "printable ASCII"},
		{"a non-ASCII service key", VarGoTrueServiceKey, "café-key-XYZ123", "printable ASCII"},
		{"a service key over the limit", VarGoTrueServiceKey, strings.Repeat("k", maxAnonKeyBytes+1), "2048"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := with(base(), c.dial, c.value)
			if c.dial == VarGoTrueServiceKey {
				env = with(env, VarGoTrueURL, webURL) // judged by its own rule before the cross-check
			}
			if c.dial == VarWebDir { // the directory is judged by its own rule before the cross-check, which is skipped for an invalid dial
				env = with(with(env, VarGoTrueURL, webURL), VarPublicSupabaseAnonKey, webKey)
			}
			_, err := Load(envOf(env))
			ps := problemsOf(t, err)
			if len(ps) != 1 || ps[0].Name != c.dial || !strings.Contains(ps[0].Reason, c.reason) {
				t.Fatalf("problems = %+v, want exactly one naming %s with %q in its reason", ps, c.dial, c.reason)
			}
			if len(c.value) >= 5 && strings.Contains(err.Error(), strings.TrimSpace(c.value)) {
				t.Errorf("the error text echoes the rejected value: %v", err)
			}
		})
	}
	// the twins: the edge just inside each limit, and a path or key with the characters the rules allow
	for name, env := range map[string]map[string]string{
		"a path of exactly the limit":        with(with(with(base(), VarWebDir, strings.Repeat("a", maxWebDirBytes)), VarGoTrueURL, webURL), VarPublicSupabaseAnonKey, webKey),
		"a path with a space and text":       with(with(with(base(), VarWebDir, "/srv/web app/dist"), VarGoTrueURL, webURL), VarPublicSupabaseAnonKey, webKey),
		"a relative path":                    with(with(with(base(), VarWebDir, "web/dist"), VarGoTrueURL, webURL), VarPublicSupabaseAnonKey, webKey),
		"a key of exactly the limit":         with(base(), VarPublicSupabaseAnonKey, strings.Repeat("k", maxAnonKeyBytes)),
		"a JWT-shaped key (dots, dashes)":    with(base(), VarPublicSupabaseAnonKey, "aaaa.bbbb-cccc_dddd.eeee"),
		"a service key of exactly the limit": with(with(base(), VarGoTrueURL, webURL), VarGoTrueServiceKey, strings.Repeat("k", maxAnonKeyBytes)),
	} {
		if _, err := Load(envOf(env)); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
}

func TestSessionMaxDays_IsAWholeNumberOfDaysFromOneToNinety(t *testing.T) {
	for raw, want := range map[string]time.Duration{"1": 24 * time.Hour, "30": 30 * 24 * time.Hour, "90": 90 * 24 * time.Hour, " 7 ": 7 * 24 * time.Hour} {
		cfg, err := Load(envOf(with(base(), VarSessionMaxDays, raw)))
		if err != nil || cfg.SessionMax != want {
			t.Errorf("%s=%q loaded to %v (%v), want %v", VarSessionMaxDays, raw, cfg.SessionMax, err, want)
		}
	}
	for raw, reason := range map[string]string{"0": "between 1 and 90", "91": "between 1 and 90", "-1": "between 1 and 90", "2.5": "integer", "soon-XYZ123": "integer", "99999999999999999999": "integer"} {
		_, err := Load(envOf(with(base(), VarSessionMaxDays, raw)))
		ps := problemsOf(t, err)
		if len(ps) != 1 || ps[0].Name != VarSessionMaxDays || !strings.Contains(ps[0].Reason, reason) || strings.Contains(err.Error(), "XYZ123") {
			t.Errorf("%s=%q gave %+v, want one problem with %q", VarSessionMaxDays, raw, ps, reason)
		}
	}
	// the bounds of the dial are the bounds the session service enforces (internal/session pins its own side of this)
	if minSessionMaxDay != 1 || maxSessionMaxDay != 90 {
		t.Errorf("the bounds are %d to %d, the session service's are 1 to 90", minSessionMaxDay, maxSessionMaxDay)
	}
}

func TestParseGoTrueURL_ShapesAreExactlyTheOnesTheCallsCanCarry(t *testing.T) {
	accepted := []struct{ in, full string }{
		{"https://abcdefgh.supabase.co", "https://abcdefgh.supabase.co"},
		{"https://abcdefgh.supabase.co/", "https://abcdefgh.supabase.co"},
		{"https://abcdefgh.supabase.co///", "https://abcdefgh.supabase.co"},
		{"https://abcdefgh.supabase.co/auth/v1", "https://abcdefgh.supabase.co/auth/v1"},
		{"https://abcdefgh.supabase.co/auth/v1/", "https://abcdefgh.supabase.co/auth/v1"},
		{"http://gotrue:9999", "http://gotrue:9999"},
		{"http://localhost:54321/", "http://localhost:54321"},
		{"HTTPS://Auth.Example.COM", "https://Auth.Example.COM"},
		{"https://auth.example.test/supabase/v1.2/a_b~c-d/", "https://auth.example.test/supabase/v1.2/a_b~c-d"},
		{"http://[::1]:9999", "http://[::1]:9999"},
		{"https://[2001:db8::1]", "https://[2001:db8::1]"},
		{"http://10.0.0.5:8080", "http://10.0.0.5:8080"},
		{"https://xn--bcher-kva.example", "https://xn--bcher-kva.example"},
		{"https://" + strings.Repeat("a", 63) + ".example", "https://" + strings.Repeat("a", 63) + ".example"},
		{"https://example.test:65535", "https://example.test:65535"},
	}
	for _, c := range accepted {
		full, ok := ParseGoTrueURL(c.in)
		if !ok || full != c.full {
			t.Errorf("ParseGoTrueURL(%q) = %q, %v; want %q, true", c.in, full, ok, c.full)
		}
	}
	rejected := []struct{ in, why string }{
		{"", "empty"},
		{"abcdefgh.supabase.co", "no scheme"},
		{"//abcdefgh.supabase.co", "no scheme"},
		{"ftp://abcdefgh.supabase.co", "scheme ftp"},
		{"https://", "no host"},
		{"https:///path", "no host"},
		{"https://user@abcdefgh.supabase.co", "a user name"},
		{"https://user:pw@abcdefgh.supabase.co", "credentials"},
		{"https://abcdefgh.supabase.co?a=b", "a query"},
		{"https://abcdefgh.supabase.co/?", "an empty query"},
		{"https://abcdefgh.supabase.co#f", "a fragment"},
		{"https://abc defgh.supabase.co", "a space in the host"},
		{"https://abcdefgh.supabase.co;x", "a semicolon"},
		{"https://abcdefgh.supabase.co'", "a quote"},
		{"https://abcdefgh.sup\"abase.co", "a double quote"},
		{"https://-abcdefgh.supabase.co", "a label that starts with a hyphen"},
		{"https://abcdefgh-.supabase.co", "a label that ends with a hyphen"},
		{"https://abcdefgh..supabase.co", "an empty label"},
		{"https://abcdefgh.supabase.co.", "a trailing dot"},
		{"https://*.supabase.co", "a wildcard"},
		{"https://" + strings.Repeat("a", 64) + ".example", "a label over 63 bytes"},
		{"https://abcdefgh.supabase.co:0", "port 0"},
		{"https://abcdefgh.supabase.co:65536", "port 65536"},
		{"https://abcdefgh.supabase.co:abc", "a port that is not a number"},
		{"https://abcdefgh.supabase.co:", "an empty port"},
		{"https://abcdefgh.supabase.co:0443", "a port with a leading zero"},
		{"https://abcdefgh.supabase.co/a%20b", "an escape in the path"},
		{"https://abcdefgh.supabase.co/a b", "a space in the path"},
		{"https://abcdefgh.supabase.co/a/../b", "a .. segment"},
		{"https://abcdefgh.supabase.co/a/./b", "a . segment"},
		{"https://abcdefgh.supabase.co/a//b", "an empty segment"},
		{"https://abcdefgh.supabase.co/<x>", "angle brackets"},
		{"http://[zz::1]", "an IPv6 address that is not hexadecimal"},
		{"http://[::1%25eth0]", "an IPv6 zone"},
		{"http://[1]", "an IPv6 literal with no colons"},
		{"https://" + strings.Repeat("a.", 260) + "example", "over the length limit"},
		{" https://abcdefgh.supabase.co", "white space before"},
		{"  https://abcdefgh.supabase.co  ", "white space around (Load trims before it calls; the function itself is strict)"},
	}
	for _, c := range rejected {
		if full, ok := ParseGoTrueURL(c.in); ok {
			t.Errorf("ParseGoTrueURL(%q) accepted %s as %q", c.in, c.why, full)
		}
	}
	// the controls of the table: the bare form of each family of rejection is itself accepted (a table that rejected everything would pass the loop above)
	for _, in := range []string{"https://abcdefgh.supabase.co", "https://abcdefgh.supabase.co:443", "https://abcdefgh.supabase.co/auth", "http://[::1]:9999"} {
		if _, ok := ParseGoTrueURL(in); !ok {
			t.Errorf("control failed: %q was refused", in)
		}
	}
}

func TestWebDials_ARedactedConfigNeverPrintsTheKeyAndSaysWhetherTheAppIsOn(t *testing.T) {
	cfg, err := Load(envOf(with(with(with(base(), VarWebDir, "/srv/web"), VarGoTrueURL, webURL), VarPublicSupabaseAnonKey, webKey)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicSupabaseAnonKey != webKey { // the control: the key really is in the Config, so its absence below is the rendering's doing
		t.Fatal("the key did not load")
	}
	for name, text := range map[string]string{"String": cfg.String(), "GoString": cfg.GoString(), "LogValue": cfg.LogValue().String()} {
		if strings.Contains(text, webKey) {
			t.Errorf("%s prints the key: %s", name, text)
		}
		for _, want := range []string{"web_dir=/srv/web", "gotrue_url=" + webURL, "public_supabase_anon_key=(set)", "session_max=720h0m0s"} {
			if name == "String" && !strings.Contains(text, want) {
				t.Errorf("%s does not say %q: %s", name, want, text)
			}
		}
	}
	if strings.Contains(cfg.String(), "public_supabase_url") {
		t.Errorf("the rendering still has the removed dial: %s", cfg.String())
	}
	off, _ := Load(envOf(base()))
	if s := off.String(); !strings.Contains(s, "web_dir=(unset)") || !strings.Contains(s, "public_supabase_anon_key=(unset)") || !strings.Contains(s, "gotrue_url=(unset)") {
		t.Errorf("an off Config does not say so: %s", s)
	}
}

func TestWebDials_TheMeaningSaysWhatTheOperatorMustKnow(t *testing.T) {
	facts := map[string][]string{
		VarWebDir:                {"`/srv/web`", "index.html", "`/session/`", "Content-Security-Policy", "connect-src 'self'", "no-store", "refuses to start", "exit status 2", "PLATFORM_GOTRUE_URL", "Consumed by `internal/app`"},
		VarPublicSupabaseAnonKey: {"Required when PLATFORM_WEB_DIR is set", "not a secret", "the browser is never given it", "service-role key", "apikey", "Consumed by `internal/app`"},
		VarGoTrueURL:             {"Required when PLATFORM_WEB_DIR is set", "`http://gotrue:9999`", "`/auth/v1`", "exactly as given", "trailing slashes are dropped", "server to server", "Consumed by `internal/app`"},
		VarGoTrueServiceKey:      {"/invite", "`503 invite_unavailable`", "PLATFORM_GOTRUE_URL", "refuses to start", "never sent to the browser", "Never printed or logged", "Consumed by `internal/app`"},
		VarSessionMaxDays:        {"__Host-coldmail_rt", "Max-Age", "Integer, 1 to 90", "Consumed by `internal/app`"},
	}
	byName := map[string]Var{}
	for _, v := range Vars() {
		byName[v.Name] = v
	}
	seen := 0
	for name, list := range facts {
		for _, f := range list {
			seen++
			if !strings.Contains(strings.ReplaceAll(byName[name].Doc, "**", ""), f) {
				t.Errorf("the meaning of %s does not say %q", name, f)
			}
		}
	}
	if seen < 30 {
		t.Fatalf("checked %d facts: the instrument matched too little", seen)
	}
	if strings.Contains(byName[VarWebDir].Doc, "never printed") || strings.Contains(byName[VarWebDir].Doc, "/config.json") {
		t.Error("control failed: the matcher finds a phrase that is not there, or the web dial still speaks of /config.json")
	}
	for _, v := range Vars() {
		if strings.Contains(v.Doc, "/config.json") {
			t.Errorf("the meaning of %s still names /config.json, which is gone", v.Name)
		}
	}
}
