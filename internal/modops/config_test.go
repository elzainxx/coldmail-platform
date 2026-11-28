package modops

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestConfig_ListsEveryDialWithItsTypeAndDefault(t *testing.T) {
	for _, module := range []string{"m2", "m3"} {
		f := newFakeModule(t, module)
		_, ops := opsFor(t, f)
		entries, err := ops.Config(bg)
		if err != nil || len(entries) != len(f.cfg) {
			t.Fatalf("%s: %d entries, %v, want %d", module, len(entries), err, len(f.cfg))
		}
		for i := 1; i < len(entries); i++ {
			if entries[i-1].Key >= entries[i].Key {
				t.Errorf("%s: the list is not ordered by key: %s before %s", module, entries[i-1].Key, entries[i].Key)
			}
		}
		by := map[string]ConfigEntry{}
		for _, e := range entries {
			by[e.Key] = e
		}
		if e := by["status_score_weights"]; e.ValueType != "object" || string(e.Value) != `{"bounce":3,"ok":1}` || e.Description == "" {
			t.Errorf("%s: an object dial is %+v", module, e)
		}
		if e := by["retry_backoff_schedule"]; string(e.Value) != `[5,30,300]` {
			t.Errorf("%s: an array dial is %+v", module, e)
		}
		if e := by["variation_ratio"]; string(e.Value) != `0.25` || string(e.Default) != `0.25` {
			t.Errorf("%s: a number dial is %+v", module, e)
		}
	}
}

// TestConfig_SetPutsThenReadsBackAndReturnsWhatTheModuleHolds is decision 15: the answer is the dial as READ AGAIN. The module is asked exactly once to write and at least once to read after, and
// the value types are the module's own (a scalar, an object, an array), passed through as the module wants them.
func TestConfig_SetPutsThenReadsBackAndReturnsWhatTheModuleHolds(t *testing.T) {
	f := newFakeModule(t, "m3")
	_, ops := opsFor(t, f)
	for _, c := range []struct{ key, value string }{
		{"daily_limit_default", `250`},
		{"dispatch_mode", `"accept_and_defer"`},
		{"status_score_weights", `{"ok":1,"bounce":5}`},
		{"retry_backoff_schedule", `[1, 2,3]`},
		{"variation_ratio", `0.5`},
		{"alert_webhook_url", `"https://hooks.example.test/T000/B000/XXXX"`},
	} {
		t.Run(c.key, func(t *testing.T) {
			putsBefore := f.callCount("PUT")
			got, err := ops.SetConfig(bg, c.key, json.RawMessage(c.value))
			if err != nil {
				t.Fatal(err)
			}
			if f.callCount("PUT")-putsBefore != 1 {
				t.Errorf("the module was asked to write %d times, want once", f.callCount("PUT")-putsBefore)
			}
			if !jsonEqual(got.Value, json.RawMessage(c.value)) || got.Key != c.key {
				t.Errorf("the answer is %+v, want the dial holding %s", got, c.value)
			}
			if !jsonEqual(f.cfg[c.key].value, json.RawMessage(c.value)) {
				t.Errorf("the module holds %s", f.cfg[c.key].value)
			}
		})
	}
	// the order of the calls: the PUT, then a GET of the key (the read back)
	f.mu.Lock()
	calls := append([]string(nil), f.calls...)
	f.mu.Unlock()
	for i, c := range calls {
		if strings.HasPrefix(c, "PUT /v1/admin/config/") {
			if i+1 >= len(calls) || calls[i+1] != "GET "+strings.TrimPrefix(c, "PUT ") {
				t.Errorf("the PUT %q is followed by %q, want the GET of the same key", c, calls[min(i+1, len(calls)-1)])
			}
		}
	}
}

// TestConfig_AWriteTheReadBackDoesNotShowIsNotSaidToHaveTakenEffect: the module answers 200 and keeps the old value (or cannot be read after); the answer is a failure marked Unverified. The
// control is the honest module in the test above.
func TestConfig_AWriteTheReadBackDoesNotShowIsNotSaidToHaveTakenEffect(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	f.dropWrites = true
	_, err := ops.SetConfig(bg, "daily_limit_default", json.RawMessage(`250`))
	var me *Error
	if !errors.As(err, &me) || me.Reason != ReasonFailed || !me.Unverified {
		t.Fatalf("a write the module acknowledged and did not keep: %v, want failed and unverified", err)
	}
	f.dropWrites = false

	f.failReadBack = true
	_, err = ops.SetConfig(bg, "daily_limit_default", json.RawMessage(`260`))
	if !errors.As(err, &me) || !me.Unverified || me.Reason != ReasonFailed {
		t.Fatalf("a write whose read back fails: %v, want unverified", err)
	}
	// the module did keep it, which is exactly why the row must not read as "nothing happened"
	if string(f.cfg["daily_limit_default"].value) != "260" {
		t.Fatalf("the fake did not keep the write: %s", f.cfg["daily_limit_default"].value)
	}
	f.failReadBack = false
	if _, err := ops.SetConfig(bg, "daily_limit_default", json.RawMessage(`260`)); err != nil {
		t.Fatalf("control: %v", err)
	}
}

func TestConfig_RefusalsOfTheModuleKeepTheirKindAndTheOrderingNamesTheKey(t *testing.T) {
	f := newFakeModule(t, "m3")
	_, ops := opsFor(t, f)
	var me *Error
	// out of range
	_, err := ops.SetConfig(bg, "daily_limit_default", json.RawMessage(`5000`))
	if !errors.As(err, &me) || me.Reason != ReasonInvalid || len(me.Fields) != 1 || me.Fields[0] != (FieldIssue{"value", "out_of_range"}) {
		t.Errorf("a value out of range: %v %+v", err, me)
	}
	// the ordering rule: the minimum delay may not pass the maximum
	_, err = ops.SetConfig(bg, "send_delay_min_sec", json.RawMessage(`60`))
	if !errors.As(err, &me) || me.Reason != ReasonInvalid || len(me.Fields) != 1 || me.Fields[0] != (FieldIssue{"send_delay_min_sec", "ordering"}) {
		t.Errorf("an ordering violation: %v %+v, want invalid naming the key with the word ordering", err, me)
	}
	if string(f.cfg["send_delay_min_sec"].value) != "2" {
		t.Error("the refused value was kept")
	}
	// the control: a value that keeps the order is accepted
	if _, err := ops.SetConfig(bg, "send_delay_min_sec", json.RawMessage(`5`)); err != nil {
		t.Errorf("control: %v", err)
	}
	// an unknown key is not found, and a key that is not a dial name is refused before anything is sent
	if _, err := ops.SetConfig(bg, "no_such_dial", json.RawMessage(`1`)); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown dial: %v, want not_found", err)
	}
	puts := f.callCount("PUT")
	for _, key := range []string{"", "Daily-Limit", "../health", "a b", strings.Repeat("a", 101)} {
		if _, err := ops.SetConfig(bg, key, json.RawMessage(`1`)); !errors.Is(err, ErrNotFound) {
			t.Errorf("SetConfig(%q): %v, want not_found", key, err)
		}
		if _, err := ops.GetConfig(bg, key); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetConfig(%q): %v, want not_found", key, err)
		}
	}
	for _, v := range []string{``, `{`, `nope`, `1 2`, strings.Repeat(`1`, maxConfigValueBytes+1)} {
		if _, err := ops.SetConfig(bg, "daily_limit_default", json.RawMessage(v)); !errors.Is(err, ErrInvalid) {
			t.Errorf("SetConfig(value %.20q): %v, want invalid", v, err)
		}
	}
	if f.callCount("PUT") != puts {
		t.Error("a refused request reached the module")
	}
}

func TestConfig_JSONEquality(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{`1`, `1`, true}, {`1`, `1.0`, true}, {`1000`, `1e3`, true}, {`0.25`, `2.5e-1`, true}, {`1`, `2`, false},
		{`"a"`, `"a"`, true}, {`"a"`, `"b"`, false}, {`"1"`, `1`, false},
		{`true`, `true`, true}, {`true`, `false`, false}, {`null`, `null`, true}, {`null`, `0`, false}, {`null`, `""`, false},
		{`{"a":1,"b":[1,2]}`, `{"b":[1,2],"a":1.0}`, true}, {`{"a":1}`, `{"a":1,"b":2}`, false}, {`[1,2]`, `[2,1]`, false}, {`[1]`, `[1,1]`, false},
		{`{"a":{"b":[{"c":1}]}}`, `{"a":{"b":[{"c":1.00}]}}`, true},
		{`1e999999999`, `1e999999999`, true},  // identical text, never parsed
		{`1e999999999`, `1e999999998`, false}, // a number whose exponent would make a huge rational is compared as text and refused as different
		{`{`, `{`, false}, {`1`, `1 2`, false},
	} {
		got := make(chan bool, 1)
		go func() { got <- jsonEqual(json.RawMessage(c.a), json.RawMessage(c.b)) }()
		select {
		case g := <-got:
			if g != c.want {
				t.Errorf("jsonEqual(%s, %s) = %v, want %v", c.a, c.b, g, c.want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("jsonEqual(%s, %s) did not return: a number with a huge exponent must not be expanded", c.a, c.b)
		}
	}
}

// TestConfig_ASecretNamedDialIsStillComparedForRealByTheReadBack: the redaction is the audit store's and the console's; the read back inside modops compares the real values, so a credential dial
// that did not take is caught like any other.
func TestConfig_ASecretNamedDialIsStillComparedForReal(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	f.dropWrites = true
	if _, err := ops.SetConfig(bg, "alert_webhook_url", json.RawMessage(`"https://hooks.example.test/x"`)); err == nil {
		t.Fatal("a url dial that did not take was reported as set")
	}
	f.dropWrites = false
	got, err := ops.SetConfig(bg, "alert_webhook_url", json.RawMessage(`"https://hooks.example.test/x"`))
	if err != nil || string(got.Value) != `"https://hooks.example.test/x"` {
		t.Fatalf("control: %+v, %v", got, err)
	}
}

func TestConfig_ADialOfTypeArrayOfStringIsListed(t *testing.T) {
	// the real modules name their list dials `array<string>`: a type with angle brackets must not make the whole list a failure (the first runner run of the console)
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	f.setFail("GET /v1/admin/config", func(w http.ResponseWriter) {
		writeFake(w, 200, map[string]any{"items": []map[string]any{
			{"key": "a_list", "value": []string{"a"}, "default_value": []string{}, "value_type": "array<string>", "description": "x"},
			{"key": "a_dial", "value": 1, "default_value": 1, "value_type": "integer", "description": "x"},
		}})
	})
	es, err := ops.Config(bg)
	if err != nil || len(es) != 2 || es[0].ValueType != "array<string>" {
		t.Fatalf("the list = %+v, %v", es, err)
	}
	// the control: a type that is a sentence, or a script, is still refused
	for _, bad := range []string{"array<string", "<script>", "array<string><x>", "an integer", "Integer", ""} {
		bad := bad
		f.setFail("GET /v1/admin/config", func(w http.ResponseWriter) {
			writeFake(w, 200, map[string]any{"items": []map[string]any{{"key": "a_dial", "value": 1, "default_value": 1, "value_type": bad}}})
		})
		if _, err := ops.Config(bg); !errors.Is(err, ErrFailed) {
			t.Errorf("the type %q was accepted: %v", bad, err)
		}
	}
}

func TestConfig_TheListRefusesADuplicateOrAMalformedKey(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	f.setFail("GET /v1/admin/config", func(w http.ResponseWriter) {
		writeFake(w, 200, map[string]any{"items": []map[string]any{
			{"key": "a_dial", "value": 1, "default_value": 1, "value_type": "integer", "description": "x"},
			{"key": "a_dial", "value": 2, "default_value": 1, "value_type": "integer", "description": "x"},
		}})
	})
	if _, err := ops.Config(bg); !errors.Is(err, ErrFailed) {
		t.Errorf("a list with a key twice: %v, want failed", err)
	}
	f.setFail("GET /v1/admin/config", func(w http.ResponseWriter) {
		writeFake(w, 200, map[string]any{"items": []map[string]any{{"key": "Not A Key " + canaryText, "value": 1, "default_value": 1, "value_type": "integer"}}})
	})
	if _, err := ops.Config(bg); !errors.Is(err, ErrFailed) {
		t.Errorf("a list with a key that is a sentence: %v, want failed", err)
	}
	f.setFail("GET /v1/admin/config", nil)
	if es, err := ops.Config(bg); err != nil || len(es) == 0 {
		t.Errorf("control: %v", err)
	}
}
