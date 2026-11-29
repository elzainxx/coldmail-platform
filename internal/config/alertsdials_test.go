package config_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/config"
)

// THE ALERT DIALS (Phase 8, chunks A4 and B2): PLATFORM_ALERT_WEBHOOK_URL, PLATFORM_ALERT_WEBHOOK_SECRET, PLATFORM_ALERT_DEDUPE_MINUTES, PLATFORM_ALERT_TIMEOUT_SECONDS,
// PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES and PLATFORM_BREAKGLASS_PROBE_SECONDS. Load reads them into Config; internal/app hands them to internal/alerts and internal/breakglass. What is proved here is what each
// variable may say, that the defaults are the documented ones, that the two secrets never print, that a refusal names the variable and never echoes the value, and that the bounds are the consumers' own.

func alertLoad(extra map[string]string) (config.Config, error) { return config.Load(lockEnv(extra)) }

func alertSecretText(t *testing.T) string {
	t.Helper()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func TestAlertDials_DefaultsAreTheDocumentedOnes(t *testing.T) {
	cfg, err := alertLoad(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AlertWebhookURL != "" || cfg.AlertWebhookSecret != "" {
		t.Errorf("an unset address or secret loaded as %q / %q, want empty (alerts are only logged)", cfg.AlertWebhookURL.Reveal(), cfg.AlertWebhookSecret.Reveal())
	}
	if cfg.AlertDedupe != 30*time.Minute || cfg.AlertTimeout != 5*time.Second || cfg.BreakGlassAlertAfter != 120*time.Minute || cfg.BreakGlassProbe != 60*time.Second {
		t.Errorf("defaults = %v %v %v %v, want 30m 5s 2h 1m", cfg.AlertDedupe, cfg.AlertTimeout, cfg.BreakGlassAlertAfter, cfg.BreakGlassProbe)
	}
	// the defaults are the consumers' own defaults, so a deployment that sets nothing gets what internal/alerts and internal/breakglass call their defaults
	if cfg.AlertDedupe != alerts.DefaultDedupeWindow || cfg.AlertTimeout != alerts.DefaultTimeout || cfg.BreakGlassProbe != breakglass.DefaultWatchEvery {
		t.Errorf("the dials' defaults differ from the consumers': %v %v %v", cfg.AlertDedupe, cfg.AlertTimeout, cfg.BreakGlassProbe)
	}
	// the marker text is not a value
	marker, err := alertLoad(map[string]string{config.VarAlertWebhookURL: "(unset)", config.VarAlertWebhookSecret: "(unset)"})
	if err != nil || marker.AlertWebhookURL != "" || marker.AlertWebhookSecret != "" {
		t.Errorf("(unset) loaded as a value: %v", err)
	}
}

func TestAlertDials_TheIntegerDialsHaveTheirEdgesAndRefuseTheRest(t *testing.T) {
	type dial struct {
		name     string
		lo, hi   int
		unit     time.Duration
		field    func(config.Config) time.Duration
		notOkays []string
	}
	dials := []dial{
		{config.VarAlertDedupeMinutes, 1, 1440, time.Minute, func(c config.Config) time.Duration { return c.AlertDedupe }, []string{"0", "1441", "-1"}},
		{config.VarAlertTimeoutSeconds, 1, 60, time.Second, func(c config.Config) time.Duration { return c.AlertTimeout }, []string{"0", "61", "-1"}},
		{config.VarBreakGlassAlertAfterMinutes, 0, 10080, time.Minute, func(c config.Config) time.Duration { return c.BreakGlassAlertAfter }, []string{"10081", "-1"}},
		{config.VarBreakGlassProbeSeconds, 10, 3600, time.Second, func(c config.Config) time.Duration { return c.BreakGlassProbe }, []string{"9", "0", "3601", "-1"}},
	}
	for _, d := range dials {
		for _, edge := range []int{d.lo, d.hi} {
			cfg, err := alertLoad(map[string]string{d.name: fmt.Sprint(edge)})
			if err != nil || d.field(cfg) != time.Duration(edge)*d.unit {
				t.Errorf("%s=%d: loaded %v, %v; want %v", d.name, edge, d.field(cfg), err, time.Duration(edge)*d.unit)
			}
		}
		if cfg, err := alertLoad(map[string]string{d.name: " " + fmt.Sprint(d.lo+1) + "\t"}); err != nil || d.field(cfg) != time.Duration(d.lo+1)*d.unit {
			t.Errorf("%s padded with space: %v, %v", d.name, d.field(cfg), err)
		}
		for _, bad := range append(d.notOkays, "1.5", "1e2", "an-hour-XYZ123", "0x20", "30m", "+5x") {
			_, err := alertLoad(map[string]string{d.name: bad})
			var ce *config.Error
			if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != d.name {
				t.Errorf("%s=%q: Load = %v, want exactly one problem naming the variable", d.name, bad, err)
				continue
			}
			if len(bad) >= 5 && strings.Contains(err.Error(), bad) {
				t.Errorf("%s=%q: the error echoes the value: %v", d.name, bad, err)
			}
		}
	}
}

func TestAlertDials_TheBoundsAreTheConsumersOwn(t *testing.T) {
	cfg, err := alertLoad(map[string]string{config.VarAlertDedupeMinutes: "1440", config.VarAlertTimeoutSeconds: "60"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AlertDedupe != alerts.MaxDedupeWindow || cfg.AlertTimeout != alerts.MaxTimeout {
		t.Errorf("the dials' tops are %v and %v, internal/alerts takes at most %v and %v", cfg.AlertDedupe, cfg.AlertTimeout, alerts.MaxDedupeWindow, alerts.MaxTimeout)
	}
	// a value the dial takes is one internal/alerts builds a webhook from (the high edges, and the lowest)
	for _, extra := range []map[string]string{
		{config.VarAlertDedupeMinutes: "1440", config.VarAlertTimeoutSeconds: "60"},
		{config.VarAlertDedupeMinutes: "1", config.VarAlertTimeoutSeconds: "1"},
	} {
		c, err := alertLoad(extra)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := alerts.NewWebhook(alerts.WebhookConfig{DedupeWindow: c.AlertDedupe, Timeout: c.AlertTimeout}, nil); err != nil {
			t.Errorf("a webhook was refused for dials the config accepts (%v, %v): %v", c.AlertDedupe, c.AlertTimeout, err)
		}
	}
	// the control: one over the dial's top is refused by internal/alerts too, so the pin can fail
	if _, err := alerts.NewWebhook(alerts.WebhookConfig{DedupeWindow: cfg.AlertDedupe + time.Minute}, nil); err == nil {
		t.Error("control: the consumer takes a window above the dial's top")
	}
	// the lowest probe interval is the watcher's own minimum; one under is refused by both
	if time.Duration(config.MinBreakGlassProbeSeconds)*time.Second != breakglass.MinWatchEvery {
		t.Errorf("the probe dial's lowest is %d s, the watcher's minimum is %v", config.MinBreakGlassProbeSeconds, breakglass.MinWatchEvery)
	}
	if _, err := breakglass.NewWatcher(breakglass.WatchConfig{Prober: breakglass.ProberFunc(func(context.Context) breakglass.ProbeResult { return breakglass.ProbeResult{} }), Every: breakglass.MinWatchEvery - time.Second}); err == nil {
		t.Error("control: the watcher takes an interval under the dial's lowest")
	}
}

func TestAlertDials_TheAddressIsJudgedByTheRulesOfInternalAlerts(t *testing.T) {
	for _, ok := range []string{"https://hooks.example.test/services/abc?token=zzz", "http://127.0.0.1:9000/h", "http://alerts-sink:8080/h", "http://sink.internal/h", "https://203.0.113.9/h"} {
		cfg, err := alertLoad(map[string]string{config.VarAlertWebhookURL: ok})
		if err != nil || cfg.AlertWebhookURL.Reveal() != ok {
			t.Errorf("%q: loaded %q, %v", ok, cfg.AlertWebhookURL.Reveal(), err)
		}
	}
	const token = "TOKEN-VALUE-77123"
	for _, c := range []struct {
		raw  string
		want error
	}{
		{"http://hooks.example.com/" + token, alerts.ErrURLPlainHTTP},
		{"https://ops:" + token + "@hooks.example.test/", alerts.ErrURLCredentials},
		{"https://hooks.example.test/" + token + "#f", alerts.ErrURLFragment},
		{"ftp://hooks.example.test/" + token, alerts.ErrURLScheme},
		{"https://hooks.example.test/" + token + " x", alerts.ErrURLCharacters},
		{"https://hooks.example.test:70000/" + token, alerts.ErrURLPort},
	} {
		_, err := alertLoad(map[string]string{config.VarAlertWebhookURL: c.raw})
		var ce *config.Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != config.VarAlertWebhookURL {
			t.Errorf("%q: Load = %v, want exactly one problem naming the variable", c.raw, err)
			continue
		}
		if ce.Problems[0].Reason != c.want.Error() {
			t.Errorf("%q: the reason is %q, want the rule's own sentence %q", c.raw, ce.Problems[0].Reason, c.want.Error())
		}
		if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "hooks.example") {
			t.Errorf("%q: the error holds the value: %v", c.raw, err)
		}
	}
}

func TestAlertDials_TheSecretHasAShapeAndNeedsTheAddress(t *testing.T) {
	url := "https://hooks.example.test/alerts"
	secret := alertSecretText(t)
	cfg, err := alertLoad(map[string]string{config.VarAlertWebhookURL: url, config.VarAlertWebhookSecret: secret})
	if err != nil || cfg.AlertWebhookSecret.Reveal() != secret {
		t.Fatalf("a good pair: loaded %v", err)
	}
	for _, bad := range []string{"short", strings.Repeat("a", 31), strings.Repeat("a", 257), strings.Repeat("a", 20) + " " + strings.Repeat("b", 20), strings.Repeat("a", 40) + "é"} {
		_, err := alertLoad(map[string]string{config.VarAlertWebhookURL: url, config.VarAlertWebhookSecret: bad})
		var ce *config.Error
		if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != config.VarAlertWebhookSecret {
			t.Errorf("secret of %d bytes: Load = %v, want exactly one problem naming the variable", len(bad), err)
		}
		if err != nil && len(bad) >= 5 && strings.Contains(err.Error(), bad) {
			t.Errorf("the error echoes the secret: %v", err)
		}
	}
	// a secret with no address is the cross-check's refusal, naming the secret
	_, err = alertLoad(map[string]string{config.VarAlertWebhookSecret: secret})
	var ce *config.Error
	if !errors.As(err, &ce) || len(ce.Problems) != 1 || ce.Problems[0].Name != config.VarAlertWebhookSecret || !strings.Contains(ce.Problems[0].Reason, config.VarAlertWebhookURL) {
		t.Errorf("a secret with no address: Load = %v", err)
	}
	if err != nil && strings.Contains(err.Error(), secret) {
		t.Errorf("the cross-check echoes the secret: %v", err)
	}
	// the control: the address alone is fine (unsigned alerts)
	if _, err := alertLoad(map[string]string{config.VarAlertWebhookURL: url}); err != nil {
		t.Errorf("an address with no secret was refused: %v", err)
	}
}

func TestAlertDials_NeitherTheAddressNorTheSecretEverPrints(t *testing.T) {
	secret := alertSecretText(t)
	url := "https://hooks.example.test/services/ADDRESS-TOKEN-0042"
	cfg, err := alertLoad(map[string]string{config.VarAlertWebhookURL: url, config.VarAlertWebhookSecret: secret})
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", "config", cfg, "url", cfg.AlertWebhookURL, "secret", cfg.AlertWebhookSecret)
	for i, out := range []string{
		cfg.String(), cfg.GoString(), fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg), fmt.Sprintf("%v", &cfg), fmt.Sprint(cfg.AlertWebhookURL), fmt.Sprintf("%d", cfg.AlertWebhookSecret), buf.String(),
	} {
		if strings.Contains(out, secret) || strings.Contains(out, "ADDRESS-TOKEN-0042") || strings.Contains(out, "hooks.example.test") {
			t.Errorf("rendering %d of the Config holds the address or the secret", i)
		}
	}
	// the control: the rendering does say they are set, so the check sees the field
	if !strings.Contains(cfg.String(), "alert_webhook_url=[redacted]") || !strings.Contains(cfg.String(), "alert_webhook_secret=[redacted]") {
		t.Errorf("the Config does not say the address and the secret are set: %s", cfg.String())
	}
	unset, _ := alertLoad(nil)
	if !strings.Contains(unset.String(), "alert_webhook_url=(unset)") {
		t.Errorf("an unset address is not rendered as (unset): %s", unset.String())
	}
}
