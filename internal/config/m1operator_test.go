package config

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The dial of module 1's operator API (Phase 8, chunk A5): PLATFORM_M1_OPERATOR_KEY, a secret, optional, shape-checked, never printed. The consumer (internal/modops.FromConfig) has its own test; the
// comparison with Docs/config-reference.md is TestConfigReference_MatchesVars.

func TestM1OperatorKey_IsDeclaredOptionalSecretAndUnsetByDefault(t *testing.T) {
	byName := map[string]Var{}
	for _, v := range Vars() {
		byName[v.Name] = v
	}
	v, ok := byName[VarM1OperatorKey]
	if !ok || !v.Secret || v.Required || v.Default != "(unset)" {
		t.Fatalf("%s must be declared optional, Secret, with the default (unset), got %+v", VarM1OperatorKey, v)
	}
	// the control: the dial it must not be mistaken for (the key every user's caller key is derived from) is a different variable, and module 3's operator key stays required
	if VarM1OperatorKey == VarM1KeySecret || !byName[VarM3AdminToken].Required {
		t.Fatalf("control: %s is not distinct from %s, or module 3's key is no longer required", VarM1OperatorKey, VarM1KeySecret)
	}
	cfg, err := Load(envOf(base()))
	if err != nil || cfg.M1OperatorKey.Reveal() != "" {
		t.Fatalf("an environment without the dial loaded as %q (%v), want the empty key: module 1's operator routes are then unconfigured", cfg.M1OperatorKey.Reveal(), err)
	}
}

func TestM1OperatorKey_IsReadAndNeverPrinted(t *testing.T) {
	const canary = "CANARY-m1operator-canary-canary-4417"
	cfg, err := Load(envOf(with(base(), VarM1OperatorKey, canary)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.M1OperatorKey.Reveal() != canary {
		t.Fatalf("the key was not read: %q", cfg.M1OperatorKey.Reveal())
	}
	for _, shown := range []string{fmt.Sprint(cfg), fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg), fmt.Sprintf("%s", cfg), fmt.Sprint(cfg.M1OperatorKey), fmt.Sprintf("%#v", cfg.M1OperatorKey)} {
		if strings.Contains(shown, canary) {
			t.Errorf("the module 1 operator key was printed: %q", shown)
		}
	}
	// the control: the other operator key of the platform's, which this dial must behave like, is read the same way, and the canary check can fail (a Reveal does show it)
	if !strings.Contains(cfg.M1OperatorKey.Reveal(), "CANARY") {
		t.Fatal("control: Reveal does not show the canary, so the checks above could not fail")
	}
}

func TestM1OperatorKey_AShapeThatCannotBeAKeyStopsTheStartNamingTheVariableNotTheValue(t *testing.T) {
	for name, bad := range map[string]string{
		"a space":            strings.Repeat("a", 20) + " " + strings.Repeat("b", 20) + "-XYZ123",
		"a non-ASCII letter": strings.Repeat("a", 40) + "é-XYZ123",
		"a newline":          strings.Repeat("a", 40) + "\n-XYZ123",
		"too short":          "short-XYZ123",
		"too long":           strings.Repeat("x", maxM1OperatorKeyBytes) + "-XYZ123",
	} {
		_, err := Load(envOf(with(base(), VarM1OperatorKey, bad)))
		var ce *Error
		if err == nil || !errors.As(err, &ce) || !strings.Contains(err.Error(), VarM1OperatorKey) || strings.Contains(err.Error(), "XYZ123") {
			t.Errorf("%s: got %v, want a refusal that names the variable and never shows the value", name, err)
		}
	}
	// the control: a key of exactly the shortest length and one of exactly the longest are accepted, so the refusals above are about the shape and not about the dial
	for _, n := range []int{minM1OperatorKeyBytes, maxM1OperatorKeyBytes} {
		if _, err := Load(envOf(with(base(), VarM1OperatorKey, strings.Repeat("k", n)))); err != nil {
			t.Errorf("control: a key of %d characters was refused: %v", n, err)
		}
	}
	// openssl rand -hex 32 is what the document tells an operator to use
	if _, err := Load(envOf(with(base(), VarM1OperatorKey, strings.Repeat("0123456789abcdef", 4)))); err != nil {
		t.Errorf("control: a 64-character hexadecimal key was refused: %v", err)
	}
}
