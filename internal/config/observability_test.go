package config

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// THE OBSERVABILITY DIALS (Phase 8, chunk B2): what each variable may say, that the defaults are the documented ones and reach the Config, that a refusal names the variable and never echoes the value, and that the
// log format follows the environment when it is left alone. The consumers are internal/app's (the wiring tests there prove the values arrive).

func obsLoad(extra map[string]string) (Config, error) {
	env := base()
	for k, v := range extra {
		env[k] = v
	}
	return Load(envOf(env))
}

func TestObservabilityDials_DefaultsAreTheDocumentedOnes(t *testing.T) {
	c, err := obsLoad(nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.LogFormat != "" || c.TrustedProxies != "" || c.MetricsAddr != "" || c.Version != "" || c.BackupMarkerFile != "" {
		t.Errorf("the optional dials did not load as empty: %q %q %q %q %q", c.LogFormat, c.TrustedProxies, c.MetricsAddr, c.Version, c.BackupMarkerFile)
	}
	if c.WatchInterval != 30*time.Second || c.AlertModuleDownProbes != 3 || c.DriftCheck != time.Hour || c.AlertM3Sync != 15*time.Minute || c.AlertNoLeader != 2*time.Minute ||
		c.DiskPath != "/" || c.AlertDiskPercent != 85 || c.AlertDBConnPercent != 80 {
		t.Errorf("defaults = %v %v %v %v %v %q %v %v, want 30s 3 1h 15m 2m / 85 80", c.WatchInterval, c.AlertModuleDownProbes, c.DriftCheck, c.AlertM3Sync, c.AlertNoLeader, c.DiskPath, c.AlertDiskPercent, c.AlertDBConnPercent)
	}
	// the marker text is not a value
	m, err := obsLoad(map[string]string{VarLogFormat: "(by environment)", VarTrustedProxies: "(unset)", VarMetricsAddr: "(unset)", VarVersion: "(unset)", VarBackupMarkerFile: "(unset)"})
	if err != nil || m != c {
		t.Errorf("the markers loaded as values: %v", err)
	}
}

func TestObservabilityDials_TheLogFormatFollowsTheEnvironmentUnlessSet(t *testing.T) {
	for _, c := range []struct {
		env, format, want string
	}{
		{"", "", "text"}, {"development", "", "text"}, {"staging", "", "text"}, {"e2e", "", "text"}, {"production", "", "json"}, {"Production", "", "json"}, {" PRODUCTION ", "", "json"},
		{"production", "text", "text"}, {"development", "json", "json"}, {"development", "JSON", "json"}, {"production", " Text ", "text"},
	} {
		env := map[string]string{VarEnv: c.env, VarLogFormat: c.format}
		if strings.EqualFold(strings.TrimSpace(c.env), "production") { // a production service refuses to start without these (security.go: productionCrossCheck)
			for k, v := range map[string]string{VarJWTIssuer: "https://abcdefgh.supabase.co/auth/v1", VarJWTSecret: strings.Repeat("jwt-", 11), VarPublicBaseURL: "https://app.example.test", VarTrustedProxies: "10.1.0.0/16"} {
				env[k] = v
			}
		}
		cfg, err := obsLoad(env)
		if err != nil {
			t.Fatalf("env %q format %q: %v", c.env, c.format, err)
		}
		if got := cfg.EffectiveLogFormat(); got != c.want {
			t.Errorf("env %q format %q: the format is %q, want %q", c.env, c.format, got, c.want)
		}
	}
	for _, bad := range []string{"yaml", "xml", "JSON5", "plain", "j"} {
		_, err := obsLoad(map[string]string{VarLogFormat: bad})
		var ce *Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != VarLogFormat || strings.Contains(err.Error(), bad) && len(bad) > 3 {
			t.Errorf("format %q: %v, want exactly one problem naming the variable", bad, err)
		}
	}
}

func TestObservabilityDials_TheIntegerDialsHaveTheirEdgesAndRefuseTheRest(t *testing.T) {
	type dial struct {
		name   string
		lo, hi int
		unit   time.Duration
		field  func(Config) int64
		bad    []string
	}
	secs := func(d time.Duration) int64 { return int64(d / time.Second) }
	mins := func(d time.Duration) int64 { return int64(d / time.Minute) }
	for _, d := range []dial{
		{VarWatchIntervalSeconds, 5, 3600, time.Second, func(c Config) int64 { return secs(c.WatchInterval) }, []string{"4", "0", "3601", "-1"}},
		{VarAlertModuleDownProbes, 1, 100, 1, func(c Config) int64 { return int64(c.AlertModuleDownProbes) }, []string{"0", "101", "-1"}},
		{VarDriftCheckMinutes, 1, 1440, time.Minute, func(c Config) int64 { return mins(c.DriftCheck) }, []string{"0", "1441", "-1"}},
		{VarAlertM3SyncMinutes, 1, 1440, time.Minute, func(c Config) int64 { return mins(c.AlertM3Sync) }, []string{"0", "1441", "-1"}},
		{VarAlertNoLeaderSeconds, 10, 3600, time.Second, func(c Config) int64 { return secs(c.AlertNoLeader) }, []string{"9", "0", "3601", "-1"}},
		{VarAlertDiskPercent, 1, 100, 1, func(c Config) int64 { return int64(c.AlertDiskPercent) }, []string{"0", "101", "-1", "85%"}},
		{VarAlertDBConnPercent, 1, 100, 1, func(c Config) int64 { return int64(c.AlertDBConnPercent) }, []string{"0", "101", "-1", "80%"}},
	} {
		for _, edge := range []int{d.lo, d.hi} {
			c, err := obsLoad(map[string]string{d.name: fmt.Sprint(edge)})
			if err != nil || d.field(c) != int64(edge) {
				t.Errorf("%s=%d: loaded %d, %v", d.name, edge, d.field(c), err)
			}
		}
		for _, bad := range append(d.bad, "1.5", "1e2", "often-XYZ123", "0x20", "30s") {
			_, err := obsLoad(map[string]string{d.name: bad})
			var ce *Error
			if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != d.name {
				t.Errorf("%s=%q: Load = %v, want exactly one problem naming the variable", d.name, bad, err)
				continue
			}
			if len(bad) >= 5 && strings.Contains(err.Error(), bad) {
				t.Errorf("%s=%q: the error echoes the value: %v", d.name, bad, err)
			}
		}
	}
	// the watch's lowest interval is a number of this package that internal/watch pins to its own (a test there)
	if MinWatchIntervalSeconds != 5 {
		t.Errorf("MinWatchIntervalSeconds = %d", MinWatchIntervalSeconds)
	}
}

func TestObservabilityDials_ThePathsAndTheVersionAreTextOfAKnownShape(t *testing.T) {
	for _, name := range []string{VarDiskPath, VarBackupMarkerFile} {
		for _, ok := range []string{"/", "/var/lib/data", "/mnt/data/marker", "/path with space/ünï", strings.Repeat("a", 255)} {
			if _, err := obsLoad(map[string]string{name: ok}); err != nil {
				t.Errorf("%s=%q refused: %v", name, ok, err)
			}
		}
		for _, bad := range []string{"line\nbreak-XYZ123", "tab\there-XYZ123", "nul\x00-XYZ123", "del\x7f-XYZ123", strings.Repeat("a", 256), "\xff\xfe-bad-utf8-XYZ123"} {
			_, err := obsLoad(map[string]string{name: bad})
			var ce *Error
			if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != name || strings.Contains(err.Error(), "XYZ123") {
				t.Errorf("%s=%q: %v, want one problem naming the variable and no echo", name, bad, err)
			}
		}
	}
	for _, ok := range []string{"dev", "2026.12.1", "v1.2.3-rc.1+build.5", strings.Repeat("v", 64)} {
		if c, err := obsLoad(map[string]string{VarVersion: ok}); err != nil || c.Version != ok {
			t.Errorf("version %q: %q, %v", ok, c.Version, err)
		}
	}
	for _, bad := range []string{"two words", "tab\tx", "é1", strings.Repeat("v", 65)} {
		if _, err := obsLoad(map[string]string{VarVersion: bad}); err == nil {
			t.Errorf("version %q was accepted", bad)
		}
	}
}

func TestObservabilityDials_TheMetricsAddressIsAListenAddressAndNeverThePublicOne(t *testing.T) {
	for _, ok := range []string{":9100", "127.0.0.1:9100", "0.0.0.0:9100", "[::1]:9100", "metrics.internal:9100", "127.0.0.1:0"} {
		if c, err := obsLoad(map[string]string{VarMetricsAddr: ok}); err != nil || c.MetricsAddr != ok {
			t.Errorf("%q: %q, %v", ok, c.MetricsAddr, err)
		}
	}
	for _, bad := range []string{"9100", "no-port-XYZ123", ":99999", ":http", "http://127.0.0.1:9100"} {
		_, err := obsLoad(map[string]string{VarMetricsAddr: bad})
		var ce *Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != VarMetricsAddr {
			t.Errorf("%q: %v, want one problem naming the variable", bad, err)
		}
	}
	// the same address as the public listener is refused (the public listener has no /metrics and must never be asked to), a different port is fine, and so is the test's port 0 on both
	_, err := obsLoad(map[string]string{VarHTTPAddr: ":8080", VarMetricsAddr: ":8080"})
	var ce *Error
	if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != VarMetricsAddr || !strings.Contains(ce.Problems[0].Reason, VarHTTPAddr) {
		t.Errorf("the public address as the metrics address: %v", err)
	}
	if _, err := obsLoad(map[string]string{VarHTTPAddr: ":8080", VarMetricsAddr: ":9100"}); err != nil {
		t.Errorf("a different port was refused: %v", err)
	}
	if _, err := obsLoad(map[string]string{VarHTTPAddr: "127.0.0.1:0", VarMetricsAddr: "127.0.0.1:0"}); err != nil {
		t.Errorf("port 0 on both was refused: %v", err)
	}
}

func TestParseTrustedProxies_AddressesAndRangesAndNotEverybody(t *testing.T) {
	for in, want := range map[string]string{
		"10.1.0.5":                     "10.1.0.5/32",
		"10.1.0.0/16":                  "10.1.0.0/16",
		"10.1.2.3/16":                  "10.1.0.0/16", // a range is masked
		" 10.1.0.5 , fd00::/8 ":        "10.1.0.5/32,fd00::/8",
		"::1":                          "::1/128",
		"::ffff:10.1.0.5":              "10.1.0.5/32", // an IPv4 address written as IPv6 is the IPv4 one
		"192.0.2.0/24,198.51.100.0/24": "192.0.2.0/24,198.51.100.0/24",
		"2001:db8::/32":                "2001:db8::/32",
	} {
		ps, err := ParseTrustedProxies(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		parts := make([]string, len(ps))
		for i, p := range ps {
			parts[i] = p.String()
		}
		if got := strings.Join(parts, ","); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
	many := make([]string, 33)
	for i := range many {
		many[i] = fmt.Sprintf("10.0.%d.0/24", i)
	}
	for _, bad := range []string{"", ",", "10.1.0.5,", ",10.1.0.5", "10.1.0.5,,10.1.0.6", "0.0.0.0/0", "::/0", "10.1.0.0/33", "not-an-address-XYZ123", "10.1.0.256", "fe80::1%eth0", "10.1.0.5/", strings.Join(many, ",")} {
		ps, err := ParseTrustedProxies(bad)
		if err == nil {
			t.Errorf("%q was accepted as %v", bad, ps)
			continue
		}
		if strings.Contains(err.Error(), "XYZ123") || strings.Contains(err.Error(), "eth0") {
			t.Errorf("%q: the error echoes the entry: %v", bad, err)
		}
	}
	// the control: 32 entries are fine
	if _, err := ParseTrustedProxies(strings.Join(many[:32], ",")); err != nil {
		t.Errorf("32 entries: %v", err)
	}
}

func TestObservabilityDials_TheTrustedProxiesLoadCanonicalAndAreRefusedByName(t *testing.T) {
	c, err := obsLoad(map[string]string{VarTrustedProxies: " 10.1.2.3/16 , ::ffff:192.0.2.7 "})
	if err != nil || c.TrustedProxies != "10.1.0.0/16,192.0.2.7/32" {
		t.Fatalf("loaded %q, %v", c.TrustedProxies, err)
	}
	for _, bad := range []string{"0.0.0.0/0", "everybody-XYZ123", "10.1.0.5,,"} {
		_, err := obsLoad(map[string]string{VarTrustedProxies: bad})
		var ce *Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != VarTrustedProxies || strings.Contains(err.Error(), "XYZ123") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestObservabilityDials_NothingHereIsASecretAndTheConfigRendersThem(t *testing.T) {
	c, err := obsLoad(map[string]string{VarMetricsAddr: "127.0.0.1:9100", VarLogFormat: "json"})
	if err != nil {
		t.Fatal(err)
	}
	s := c.String()
	for _, want := range []string{"log_format=json", "metrics_addr=127.0.0.1:9100", "trusted_proxies=(unset)", "watch_interval=30s", "disk_path=/", "alert_disk_percent=85"} {
		if !strings.Contains(s, want) {
			t.Errorf("the rendering of the Config lacks %q: %s", want, s)
		}
	}
	for _, v := range observabilityVars() {
		if v.Secret || v.Required {
			t.Errorf("%s is declared secret or required", v.Name)
		}
	}
}
