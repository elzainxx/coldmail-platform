package config

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// THE SWITCH DIALS (Phase 8 B1; switches.go): their defaults, their edges and the refusals, each with a control. The comparison with Docs/config-reference.md is TestConfigReference_MatchesVars, and the proof that
// every dial has a consumer in Load is TestLoad_EveryVarChangesTheConfig.

func swLoad(extra map[string]string) (Config, error) {
	env := base()
	for k, v := range extra {
		env[k] = v
	}
	return Load(envOf(env))
}

func TestSwitchDials_DefaultsAreTheDocumentedOnes(t *testing.T) {
	c, err := swLoad(nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.SwitchReconcile != 5*time.Second || c.SwitchConvergeAlert != 60*time.Second {
		t.Errorf("defaults: reconcile %s, converge alert %s; the documents say 5 s and 60 s", c.SwitchReconcile, c.SwitchConvergeAlert)
	}
}

func TestSwitchDials_TheIntegerDialsHaveTheirEdgesAndRefuseTheRest(t *testing.T) {
	type dial struct {
		name   string
		lo, hi int
		field  func(Config) int64
		bad    []string
	}
	secs := func(d time.Duration) int64 { return int64(d / time.Second) }
	for _, d := range []dial{
		{VarSwitchReconcileSeconds, 1, 600, func(c Config) int64 { return secs(c.SwitchReconcile) }, []string{"0", "601", "-1"}},
		{VarSwitchConvergeAlertSeconds, 5, 86400, func(c Config) int64 { return secs(c.SwitchConvergeAlert) }, []string{"4", "0", "86401", "-1"}},
	} {
		for _, edge := range []int{d.lo, d.hi} {
			c, err := swLoad(map[string]string{d.name: fmt.Sprint(edge)})
			if err != nil || d.field(c) != int64(edge) {
				t.Errorf("%s=%d: loaded %d, %v", d.name, edge, d.field(c), err)
			}
		}
		for _, bad := range append(d.bad, "1.5", "1e2", "soon-XYZ123", "0x20", "30s") {
			_, err := swLoad(map[string]string{d.name: bad})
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
	// THE CONTROL: the harness does fail. An edge value that is refused would have been reported above; one that a looser bound let through is reported here.
	if _, err := swLoad(map[string]string{VarSwitchReconcileSeconds: "601"}); err == nil {
		t.Error("control: 601 seconds was accepted, so the upper edge of PLATFORM_SWITCH_RECONCILE_SECONDS is not held")
	}
}
