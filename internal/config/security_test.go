package config

import (
	"errors"
	"strings"
	"testing"
)

// The security dials (security.go; Phase 8, chunk B4): the defaults, the refusals of a bad value (naming the variable and never the value), and the settings a production service refuses.

// productionEnv is an environment that a production service accepts: every dial productionCrossCheck asks for is set.
func productionEnv() map[string]string {
	e := base()
	for k, v := range map[string]string{
		VarEnv: "production", VarJWTIssuer: "https://abcdefgh.supabase.co/auth/v1", VarJWTSecret: strings.Repeat("jwt-", 11),
		VarPublicBaseURL: "https://app.example.test", VarTrustedProxies: "10.1.0.0/16",
	} {
		e = with(e, k, v)
	}
	return e
}

func problemNames(t *testing.T, err error) []string {
	t.Helper()
	var ce *Error
	if !errors.As(err, &ce) {
		t.Fatalf("not a configuration error: %v", err)
	}
	var out []string
	for _, p := range ce.Problems {
		out = append(out, p.Name)
	}
	return out
}

func TestSecurityDials_DefaultsAreTheDocumentedOnesAndHSTSFollowsTheEnvironment(t *testing.T) {
	c, err := Load(envOf(base()))
	if err != nil {
		t.Fatal(err)
	}
	want := SecurityDials{RateLimitEnabled: true, LoginPerMinuteIP: 10, LoginPerMinuteAccount: 5, RefreshPerMinuteIP: 120, SessionPerMinuteIP: 60, APIPerMinuteUser: 600, APIAnonPerMinuteIP: 30, AdminPerMinute: 300, MaxConcurrentUploads: 2}
	if c.Security != want {
		t.Fatalf("development defaults = %+v, want %+v", c.Security, want)
	}
	// HSTS: off in development, on in production, and an explicit value wins either way
	cases := []struct {
		env  map[string]string
		want bool
		set  bool
	}{
		{base(), false, false},
		{with(base(), VarEnv, "staging"), false, false},
		{productionEnv(), true, false},
		{with(productionEnv(), VarEnv, " Production "), true, false},
		{with(base(), VarHSTS, "on"), true, true},
		{with(base(), VarHSTS, "ON"), true, true},
		{with(productionEnv(), VarHSTS, "off"), false, true},
	}
	for i, tc := range cases {
		got, err := Load(envOf(tc.env))
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if got.Security.HSTS != tc.want || got.Security.HSTSSet != tc.set {
			t.Errorf("case %d: HSTS = %v (set %v), want %v (set %v)", i, got.Security.HSTS, got.Security.HSTSSet, tc.want, tc.set)
		}
	}
}

func TestSecurityDials_ABadValueIsRefusedByNameAndNeverEchoed(t *testing.T) {
	for _, name := range []string{VarRateLoginPerMinuteIP, VarRateLoginPerMinuteAccount, VarRateRefreshPerMinuteIP, VarRateSessionPerMinuteIP, VarRateAPIPerMinuteUser, VarRateAPIAnonPerMinuteIP, VarRateAdminPerMinute} {
		for _, bad := range []string{"0", "-3", "100001", "lots", "1.5"} {
			_, err := Load(envOf(with(base(), name, bad)))
			if err == nil {
				t.Errorf("%s=%s was accepted", name, bad)
				continue
			}
			if got := problemNames(t, err); len(got) != 1 || got[0] != name {
				t.Errorf("%s=%s: problems %v, want just %s", name, bad, got, name)
			}
			if bad == "lots" && strings.Contains(err.Error(), "lots") {
				t.Errorf("%s: the error echoes the value: %v", name, err)
			}
		}
		// the control: the edges of the range are accepted
		for _, ok := range []string{"1", "100000"} {
			if _, err := Load(envOf(with(base(), name, ok))); err != nil {
				t.Errorf("%s=%s was refused: %v", name, ok, err)
			}
		}
	}
	for _, tc := range []struct{ name, bad string }{{VarRateLimitEnabled, "maybe"}, {VarRateLimitEnabled, "1"}, {VarHSTS, "yes"}, {VarHSTS, "maybe"}} {
		_, err := Load(envOf(with(base(), tc.name, tc.bad)))
		if err == nil {
			t.Errorf("%s=%s was accepted", tc.name, tc.bad)
			continue
		}
		if got := problemNames(t, err); len(got) != 1 || got[0] != tc.name || strings.Contains(err.Error(), tc.bad) {
			t.Errorf("%s=%s: problems %v, error %v", tc.name, tc.bad, got, err)
		}
	}
	if c, err := Load(envOf(with(base(), VarRateLimitEnabled, "False"))); err != nil || c.Security.RateLimitEnabled {
		t.Errorf("RATE_LIMIT_ENABLED=False in development: %v %+v", err, c.Security)
	}
}

func TestProduction_RefusesEachSettingThatIsOnlyForABenchAndAcceptsTheCompleteEnvironment(t *testing.T) {
	// the control: the complete production environment loads, and is a production one
	c, err := Load(envOf(productionEnv()))
	if err != nil || !c.IsProduction() || !c.Security.RateLimitEnabled {
		t.Fatalf("the complete production environment does not load: %v", err)
	}
	for _, tc := range []struct {
		why  string
		env  map[string]string
		name string // the variable the refusal names
	}{
		{"the rate limiter off", with(productionEnv(), VarRateLimitEnabled, "false"), VarRateLimitEnabled},
		{"no token issuer", with(productionEnv(), VarJWTIssuer, ""), VarJWTIssuer},
		{"no key source at all", with(productionEnv(), VarJWTSecret, ""), VarJWKSURL},
		{"no public address", with(productionEnv(), VarPublicBaseURL, ""), VarPublicBaseURL},
		{"no trusted proxy", with(productionEnv(), VarTrustedProxies, ""), VarTrustedProxies},
	} {
		_, err := Load(envOf(tc.env))
		if err == nil {
			t.Errorf("%s: a production service started", tc.why)
			continue
		}
		got := problemNames(t, err)
		if len(got) != 1 || got[0] != tc.name {
			t.Errorf("%s: problems %v, want just %s", tc.why, got, tc.name)
		}
		if !strings.Contains(err.Error(), "production") {
			t.Errorf("%s: the refusal does not say why: %v", tc.why, err)
		}
		// the same environment as a development one starts (the refusals are about production, and only production)
		dev := with(tc.env, VarEnv, "development")
		if _, err := Load(envOf(dev)); err != nil {
			t.Errorf("%s: the same settings in development were refused: %v", tc.why, err)
		}
	}
	// a JWKS address is a key source too
	e := with(with(productionEnv(), VarJWTSecret, ""), VarJWKSURL, "https://abcdefgh.supabase.co/auth/v1/.well-known/jwks.json")
	if _, err := Load(envOf(e)); err != nil {
		t.Errorf("a JWKS address alone was refused as a key source: %v", err)
	}
	// every refusal at once is every refusal reported (the operator fixes them in one go)
	all := with(with(with(with(with(productionEnv(), VarRateLimitEnabled, "false"), VarJWTIssuer, ""), VarPublicBaseURL, ""), VarTrustedProxies, ""), VarJWTSecret, "")
	_, err = Load(envOf(all))
	if got := problemNames(t, err); len(got) != 5 {
		t.Errorf("five production refusals at once reported %v", got)
	}
}

func TestSecurityDials_TheUploadCapIsOneToSixtyFour(t *testing.T) {
	for _, bad := range []string{"0", "-1", "65", "many", "2.5"} {
		_, err := Load(envOf(with(base(), VarMaxConcurrentUploads, bad)))
		if err == nil {
			t.Errorf("%s=%s was accepted", VarMaxConcurrentUploads, bad)
			continue
		}
		if got := problemNames(t, err); len(got) != 1 || got[0] != VarMaxConcurrentUploads || strings.Contains(err.Error(), "many") {
			t.Errorf("%s=%s: problems %v, error %v", VarMaxConcurrentUploads, bad, got, err)
		}
	}
	for ok, want := range map[string]int{"1": 1, "64": 64, "2": 2} {
		c, err := Load(envOf(with(base(), VarMaxConcurrentUploads, ok)))
		if err != nil || c.Security.MaxConcurrentUploads != want {
			t.Errorf("%s=%s: %v %d", VarMaxConcurrentUploads, ok, err, c.Security.MaxConcurrentUploads)
		}
	}
}
