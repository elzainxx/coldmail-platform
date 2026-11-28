package config

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The two dials of the admin console's module operations (Phase 7 chunk C8): module 2's operator key and the age at which an executing job is called stuck.

func TestModuleOps_TheDialsAreDeclaredAsDocumented(t *testing.T) {
	byName := map[string]Var{}
	for _, v := range Vars() {
		byName[v.Name] = v
	}
	if v, ok := byName[VarM2AdminToken]; !ok || !v.Secret || v.Required || v.Default != "(unset)" {
		t.Errorf("%s must be declared optional, Secret, with the default (unset), got %+v", VarM2AdminToken, v)
	}
	if v, ok := byName[VarStuckJobMinutes]; !ok || v.Secret || v.Required || v.Default != "30" {
		t.Errorf("%s must be declared optional, not secret, with the default 30, got %+v", VarStuckJobMinutes, v)
	}
	// the control: the other operator key is declared the other way (required), so the assertion above is not true of every token
	if v := byName[VarM3AdminToken]; !v.Required {
		t.Errorf("control: %s must stay required, got %+v", VarM3AdminToken, v)
	}
}

func TestModuleOps_DefaultsAndAlternatives(t *testing.T) {
	cfg, err := Load(envOf(base()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.M2AdminToken.Reveal() != "" || cfg.StuckJobAfter != 30*time.Minute {
		t.Fatalf("defaults: M2AdminToken %q, StuckJobAfter %v, want the empty token and 30 minutes", cfg.M2AdminToken.Reveal(), cfg.StuckJobAfter)
	}
	alt, err := Load(envOf(with(with(base(), VarM2AdminToken, "m2-canary-canary"), VarStuckJobMinutes, "45")))
	if err != nil {
		t.Fatal(err)
	}
	if alt.M2AdminToken.Reveal() != "m2-canary-canary" || alt.StuckJobAfter != 45*time.Minute {
		t.Fatalf("alternatives: M2AdminToken %q, StuckJobAfter %v", alt.M2AdminToken.Reveal(), alt.StuckJobAfter)
	}
}

func TestModuleOps_StuckJobMinutesRange(t *testing.T) {
	for _, c := range []struct {
		value string
		ok    bool
		want  time.Duration
	}{
		{"4", false, 0}, {"5", true, 5 * time.Minute}, {"1440", true, 24 * time.Hour}, {"1441", false, 0}, {"0", false, 0}, {"-1", false, 0}, {"1.5", false, 0}, {"soon-XYZ123", false, 0},
	} {
		cfg, err := Load(envOf(with(base(), VarStuckJobMinutes, c.value)))
		switch {
		case c.ok && (err != nil || cfg.StuckJobAfter != c.want):
			t.Errorf("%s=%q: got %v, %v, want %v", VarStuckJobMinutes, c.value, cfg.StuckJobAfter, err, c.want)
		case !c.ok && err == nil:
			t.Errorf("%s=%q was accepted", VarStuckJobMinutes, c.value)
		case !c.ok:
			var ce *Error
			if !errors.As(err, &ce) || !strings.Contains(err.Error(), VarStuckJobMinutes) || strings.Contains(err.Error(), c.value) && c.value == "soon-XYZ123" {
				t.Errorf("%s=%q: the refusal %q must name the variable and never echo the value", VarStuckJobMinutes, c.value, err)
			}
		}
	}
}

func TestModuleOps_TheOperatorKeyIsAShapeCheckedSecretThatNeverPrints(t *testing.T) {
	const canary = "CANARY-m2operator-7731"
	cfg, err := Load(envOf(with(base(), VarM2AdminToken, canary)))
	if err != nil {
		t.Fatal(err)
	}
	for _, shown := range []string{fmt.Sprint(cfg), fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg), fmt.Sprintf("%s", cfg), fmt.Sprint(cfg.M2AdminToken)} {
		if strings.Contains(shown, canary) {
			t.Errorf("the operator key was printed: %q", shown)
		}
	}
	for _, bad := range []string{"two words-XYZ123", "café-token-XYZ123", "inner\ntoken-XYZ123"} {
		_, err := Load(envOf(with(base(), VarM2AdminToken, bad)))
		if err == nil || !strings.Contains(err.Error(), VarM2AdminToken) || !strings.Contains(err.Error(), "printable ASCII") || strings.Contains(err.Error(), "XYZ123") {
			t.Errorf("%s=%q: got %v, want a refusal naming the variable and the rule, without the value", VarM2AdminToken, bad, err)
		}
	}
	// the control: an unset dial is not a secret at all
	if bare, err := Load(envOf(base())); err != nil || bare.M2AdminToken.Reveal() != "" {
		t.Fatalf("control: the unset dial loaded as %q (%v)", bare.M2AdminToken.Reveal(), err)
	}
}
