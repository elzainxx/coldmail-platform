package breakglass

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// TestRevealed_NeverRendersItsContent: every way a value can be turned into text by accident prints the redaction and not one byte of the credentials. The control is JSON(), the one deliberate way out,
// which carries all of them: so the search is shown able to see what it looks for.
func TestRevealed_NeverRendersItsContent(t *testing.T) {
	canary := newCanary(t)
	rev, ok := parseRevealed(moduleBody(acctID, ownerID, canary))
	if !ok {
		t.Fatal("the fake body does not parse")
	}
	defer rev.Wipe()
	var buf bytes.Buffer
	lg := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.Level(-8)}))
	lg.Info("pointer", "r", rev)
	lg.Info("value", "r", *rev)
	lg.Info("any", slog.Any("r", rev))
	lg.Info("group", slog.Group("g", slog.Any("r", rev)))
	mj, errJ := json.Marshal(rev)
	mjv, errV := json.Marshal(*rev)
	mjs, errS := json.Marshal(map[string]any{"credentials": rev})
	if errJ != nil || errV != nil || errS != nil {
		t.Fatalf("json.Marshal: %v %v %v", errJ, errV, errS)
	}
	texts := []string{
		buf.String(), string(mj), string(mjv), string(mjs),
		fmt.Sprintf("%v %+v %#v %s %q %x %d %T", rev, rev, rev, rev, rev, rev, rev, rev),
		fmt.Sprintf("%v %+v %#v %s", *rev, *rev, *rev, *rev),
		fmt.Sprint(rev), fmt.Sprintln(rev), errors.New(fmt.Sprint(rev)).Error(), fmt.Errorf("wrapped: %w", errors.New(fmt.Sprintf("%v", rev))).Error(),
		fmt.Sprintf("%v", []*Revealed{rev}), fmt.Sprintf("%+v", struct{ R *Revealed }{rev}), fmt.Sprintf("%+v", map[string]*Revealed{"k": rev}),
	}
	for i, s := range texts {
		for what, needle := range map[string]string{"the canary": canary, "the host": smtpHost, "the username": smtpUser, "the account id": acctID} {
			if strings.Contains(s, needle) {
				t.Errorf("rendering %d contains %s: %s", i, what, s)
			}
		}
		if len(s) == 0 {
			t.Errorf("rendering %d is empty", i)
		}
	}
	// the control
	body := string(rev.JSON())
	for what, needle := range map[string]string{"the canary": canary, "the host": smtpHost, "the username": smtpUser, "the account id": acctID} {
		if !strings.Contains(body, needle) {
			t.Errorf("control: JSON() lacks %s: %s", what, body)
		}
	}
}

// TestRevealed_JSONIsTheDocumentedBodyAtExactlyItsSize: valid JSON with the five keys, the secret as module 3 wrote it (escapes kept), and a capacity equal to the length, so building the body never
// reallocated (a reallocation would leave an unwiped copy of the body behind).
func TestRevealed_JSONIsTheDocumentedBodyAtExactlyItsSize(t *testing.T) {
	// a secret with characters a JSON writer escapes
	raw := `{"account_id":"` + acctID + `","user_id":"` + ownerID + `","smtp_host":"h.example","smtp_port":465,"smtp_username":"u\"ser","smtp_secret":"päss\\\"<&>\n"}`
	rev, ok := parseRevealed([]byte(raw))
	if !ok {
		t.Fatal("did not parse")
	}
	out := rev.JSON()
	if cap(out) != len(out) {
		t.Errorf("capacity %d, length %d: the body was built by appending past its allocation", cap(out), len(out))
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("not JSON: %v: %s", err, out)
	}
	if got["smtp_secret"] != "päss\\\"<&>\n" || got["smtp_username"] != `u"ser` || got["smtp_port"] != float64(465) || got["smtp_host"] != "h.example" || got["account_id"] != acctID || len(got) != 5 {
		t.Errorf("the body is %v, want the five keys of the contract and the secret decoded", got)
	}
	if _, has := got["user_id"]; has {
		t.Errorf("the owner's id is in the body: the contract has five keys")
	}
	if !bytes.HasSuffix(out, []byte("}\n")) {
		t.Errorf("the body does not end with a closing brace and a newline: %q", out[len(out)-4:])
	}
	Wipe(out)
	if !allZero(out) {
		t.Error("Wipe(buf) did not zero the buffer")
	}
}

// TestRevealed_WipeOverwritesTheBytesItHolds: the secret's backing array is all zeros after Wipe, JSON() then yields nothing, and Wipe is idempotent and nil-safe. The control: before Wipe the same bytes
// are not zeros.
func TestRevealed_WipeOverwritesTheBytesItHolds(t *testing.T) {
	canary := newCanary(t)
	rev, _ := parseRevealed(moduleBody(acctID, ownerID, canary))
	view := rev.secret
	if allZero(view) || !bytes.Contains(view, []byte(canary)) {
		t.Fatalf("control: the secret's bytes are %q before Wipe", view)
	}
	rev.Wipe()
	if !allZero(view) {
		t.Errorf("the backing bytes are not zeros after Wipe: %q", view)
	}
	if rev.HasSecret() || rev.JSON() != nil || rev.AccountID != "" || rev.SMTPHost != "" || rev.SMTPUsername != "" {
		t.Errorf("a wiped Revealed still holds something: %+v", rev)
	}
	rev.Wipe()
	var none *Revealed
	none.Wipe()
	if none.HasSecret() || none.JSON() != nil {
		t.Error("a nil Revealed has a secret")
	}
}

// TestParseRevealed_TakesOnlyTheDocumentedAnswer: each refusal is a document that is almost right; the control is the right one. A refusal never keeps a copy of the secret it saw.
func TestParseRevealed_TakesOnlyTheDocumentedAnswer(t *testing.T) {
	good := func(mut func(m map[string]any)) []byte {
		m := map[string]any{"account_id": acctID, "user_id": ownerID, "smtp_host": smtpHost, "smtp_port": 587, "smtp_username": smtpUser, "smtp_secret": "s3cret"}
		if mut != nil {
			mut(m)
		}
		b, _ := json.Marshal(m)
		return b
	}
	del := func(k string) []byte { return good(func(m map[string]any) { delete(m, k) }) }
	set := func(k string, v any) []byte { return good(func(m map[string]any) { m[k] = v }) }
	bad := map[string][]byte{
		"no account_id": del("account_id"), "no user_id": del("user_id"), "no smtp_host": del("smtp_host"), "no smtp_port": del("smtp_port"),
		"no smtp_username": del("smtp_username"), "no smtp_secret": del("smtp_secret"),
		"a null secret": set("smtp_secret", nil), "an empty secret": set("smtp_secret", ""), "a numeric secret": set("smtp_secret", 12345),
		"an object secret": set("smtp_secret", map[string]any{"a": "b"}), "an array secret": set("smtp_secret", []string{"a"}),
		"port 0": set("smtp_port", 0), "port 65536": set("smtp_port", 65536), "a string port": set("smtp_port", "587"), "a fractional port": set("smtp_port", 587.5),
		"a numeric host": set("smtp_host", 7), "a null username": set("smtp_username", nil),
		"not an object": []byte(`["a"]`), "empty body": nil, "not JSON": []byte(`smtp_secret=abc`), "trailing data": append(good(nil), []byte(`{}`)...), "truncated": good(nil)[:40],
	}
	if _, ok := parseRevealed(good(nil)); !ok {
		t.Fatal("control: the documented answer was refused")
	}
	for name, b := range bad {
		if rev, ok := parseRevealed(b); ok {
			t.Errorf("%s: accepted: %+v", name, rev)
		}
	}
	// an extra key is tolerated (module 3's API is additive)
	if _, ok := parseRevealed(set("extra", "x")); !ok {
		t.Error("an extra key was refused")
	}
}
