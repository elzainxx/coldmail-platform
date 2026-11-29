package admin

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// The order of a module 1 operation's rows is the property (modules_m1.go), as it is for modules 2 and 3 (modules.go): the request row first, with an id that decides the call's Idempotency-Key, the call, a
// second row that carries module 1's own record. These tests prove it over an in-memory M1RowWriter; the real one (the transaction, the id read back by the nonce, the database's trigger for a disabled administrator)
// is proved on a real database by tests/harness/admin_m1calls_audit_test.go.

type m1Rows struct {
	memRows
	nextID   int64 // the id the next request row gets; 0 is "the id could not be read back"
	fixedID  bool  // every request row gets nextID (an id that repeats: a restored database)
	nonces   []string
	intentAt int
}

func (m *m1Rows) WriteIntent(ctx context.Context, adminID string, e Audit, nonce string) (int64, error) {
	if err := m.WriteRow(ctx, adminID, e); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nonces = append(m.nonces, nonce)
	m.intentAt = len(m.rows)
	id := m.nextID
	if !m.fixedID && id > 0 {
		m.nextID++
	}
	return id, nil
}

func newM1Rows() *m1Rows { return &m1Rows{nextID: 41} }

func nodeCall() M1Call {
	return M1Call{Action: ActionM1NodeDrain, Subject: "node-a", Reason: "  the node is being re-racked  ", Details: map[string]any{"module": "m1", "node": "node-a", "verb": "drain"}}
}

type noChangeErr struct{ code string }

func (e noChangeErr) Error() string        { return "module said: CANARY-MODULE-TEXT sk-live-1234" }
func (e noChangeErr) ModuleReason() string { return e.code }
func (e noChangeErr) NoChange() bool       { return true }

func TestRunM1Call_TheRequestRowIsFirstAndItsIdAndNonceDecideTheKeyTheCallIsGiven(t *testing.T) {
	w := newM1Rows()
	var seen []string
	var key string
	run, err := RunM1Call(context.Background(), w, testAdmin, nodeCall(), func(ctx context.Context, k string) (M1Done, error) {
		seen, key = w.outcomes(), k
		return M1Done{Details: map[string]any{"operation_id": "op-1", "verified": true, "before": map[string]any{"drained": false}, "after": map[string]any{"drained": true}}}, nil
	})
	if err != nil || !run.Called || !run.OutcomeRecorded || run.RequestID != 41 {
		t.Fatalf("run %+v, err %v", run, err)
	}
	if len(seen) != 1 || seen[0] != OutcomeRequested {
		t.Fatalf("at the moment of the call the rows were %v, want exactly the request row", seen)
	}
	if len(w.nonces) != 1 || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(w.nonces[0]) {
		t.Fatalf("the nonces are %v, want one of 128 bits", w.nonces)
	}
	if want := "plat-41-" + w.nonces[0]; key != want || run.IdempotencyKey != want {
		t.Fatalf("the key is %q (run says %q), want %q: the id of the request row and the nonce it records", key, run.IdempotencyKey, want)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`).MatchString(key) {
		t.Errorf("the key %q is not in module 1's alphabet", key)
	}
	if got := w.outcomes(); len(got) != 2 || got[0] != OutcomeRequested || got[1] != OutcomeDone {
		t.Fatalf("the rows are %v, want requested then done", got)
	}
	req, done := w.rows[0], w.rows[1]
	for _, r := range []Audit{req, done} {
		if r.Action != ActionM1NodeDrain || r.TargetType != "module" || r.TargetID != "m1/node-a" || r.TargetUserID != "" || r.Reason != "the node is being re-racked" || r.Details["intent"] != w.nonces[0] {
			t.Errorf("a row is %+v", r)
		}
		if r.Details["module"] != "m1" || r.Details["node"] != "node-a" || r.Details["verb"] != "drain" {
			t.Errorf("the ids of the call are missing from %v", r.Details)
		}
	}
	for _, k := range []string{"intent_id", "idempotency_key", "operation_id", "verified", "before", "after"} {
		if _, has := req.Details[k]; has {
			t.Errorf("the request row already holds %q, which only the outcome knows", k)
		}
	}
	if done.Details["intent_id"] != int64(41) || done.Details["idempotency_key"] != key || done.Details["operation_id"] != "op-1" || done.Details["verified"] != true || done.Details["before"] == nil {
		t.Errorf("the outcome row = %v", done.Details)
	}
	if _, has := done.Details["module_reason"]; has {
		t.Error("a done row carries a failure reason")
	}
}

func TestRunM1Call_TwoAttemptsNeverShareAKeyEvenWhenTheIdRepeats(t *testing.T) {
	w := newM1Rows()
	w.fixedID = true // a restored database reissues ids: the nonce is what keeps a new attempt from replaying an old answer
	var keys []string
	for i := 0; i < 2; i++ {
		if _, err := RunM1Call(context.Background(), w, testAdmin, nodeCall(), func(_ context.Context, k string) (M1Done, error) { keys = append(keys, k); return M1Done{}, nil }); err != nil {
			t.Fatal(err)
		}
	}
	if len(keys) != 2 || keys[0] == keys[1] || !strings.HasPrefix(keys[0], "plat-41-") || !strings.HasPrefix(keys[1], "plat-41-") {
		t.Fatalf("the keys are %v, want two different keys that both begin with the id", keys)
	}
	// the control: an attempt that is NOT a new attempt has the key of the first (M1IdempotencyKey is a function of the row)
	if M1IdempotencyKey(41, w.nonces[0]) != keys[0] || M1IdempotencyKey(41, w.nonces[0]) != M1IdempotencyKey(41, w.nonces[0]) {
		t.Error("the key is not a function of the row's id and nonce")
	}
}

func TestRunM1Call_IfTheRequestRowCannotBeWrittenTheModuleIsNotCalled(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		noID   bool
		want   error
		exactl bool
	}{
		"the database is down":     {err: errors.New("connection refused to 10.0.0.9:5432 password=hunter2"), want: ErrAuditUnavailable},
		"the audit insert refused": {err: ErrAuditUnavailable, want: ErrAuditUnavailable},
		"the id could not be read": {noID: true, want: ErrAuditUnavailable},
		"the admin was disabled":   {err: ErrNotAdmin, want: ErrNotAdmin, exactl: true},
		"the session was revoked":  {err: ErrNoSession, want: ErrNoSession, exactl: true},
	} {
		w := newM1Rows()
		w.failAt = map[int]error{1: c.err}
		if c.noID {
			w.nextID = 0
		}
		calls := 0
		run, err := RunM1Call(context.Background(), w, testAdmin, nodeCall(), func(context.Context, string) (M1Done, error) { calls++; return M1Done{}, nil })
		if !errors.Is(err, c.want) || calls != 0 || run.Called {
			t.Errorf("%s: err %v, calls %d, run %+v, want %v and no call", name, err, calls, run, c.want)
		}
		if c.exactl && err != c.want {
			t.Errorf("%s: the error was wrapped (%v): the handler maps the sentinel itself", name, err)
		}
		if msg := fmt.Sprint(err); strings.Contains(msg, "hunter2") || strings.Contains(msg, "10.0.0.9") {
			t.Errorf("%s: the error carries the database's text: %s", name, msg)
		}
	}
	// the control: with every write allowed the call is made
	calls := 0
	if _, err := RunM1Call(context.Background(), newM1Rows(), testAdmin, nodeCall(), func(context.Context, string) (M1Done, error) { calls++; return M1Done{}, nil }); err != nil || calls != 1 {
		t.Fatalf("control: err %v, calls %d", err, calls)
	}
}

func TestRunM1Call_ARepeatAndAnUnchangedDialAreUnchangedAndAFailureIsFailedWithAClosedWord(t *testing.T) {
	cases := []struct {
		name        string
		done        M1Done
		err         error
		wantOutcome string
		wantReason  string
	}{
		{"a done call", M1Done{}, nil, OutcomeDone, ""},
		{"a dial set to the value in force", M1Done{Outcome: OutcomeUnchanged, Details: map[string]any{"operation_outcome": "unchanged"}}, nil, OutcomeUnchanged, ""},
		{"a move the module says was already made", M1Done{}, noChangeErr{"already_in_state"}, OutcomeUnchanged, "already_in_state"},
		{"a failure", M1Done{}, closedErr{"module_unavailable"}, OutcomeFailed, "module_unavailable"},
		{"a failure with a word out of alphabet", M1Done{}, closedErr{"Not A Word!"}, OutcomeFailed, "failed"},
		{"a failure with no closed word at all", M1Done{}, errors.New("module said: CANARY-MODULE-TEXT"), OutcomeFailed, "failed"},
		{"a write acknowledged and not shown", M1Done{Details: map[string]any{"verified": false, "acknowledged": true}}, closedErr{"module_error"}, OutcomeFailed, "module_error"},
	}
	for _, c := range cases {
		w := newM1Rows()
		run, err := RunM1Call(context.Background(), w, testAdmin, nodeCall(), func(context.Context, string) (M1Done, error) { return c.done, c.err })
		if !errors.Is(err, c.err) && !(err == nil && c.err == nil) {
			t.Errorf("%s: err %v, want %v", c.name, err, c.err)
		}
		if !run.OutcomeRecorded || len(w.rows) != 2 {
			t.Fatalf("%s: run %+v, %d rows", c.name, run, len(w.rows))
		}
		d := w.rows[1].Details
		if d["outcome"] != c.wantOutcome || fmt.Sprint(d["module_reason"]) != map[bool]string{true: c.wantReason, false: "<nil>"}[c.wantReason != ""] {
			t.Errorf("%s: the outcome row says %v / %v, want %s / %q", c.name, d["outcome"], d["module_reason"], c.wantOutcome, c.wantReason)
		}
		for k, v := range d {
			if s := fmt.Sprint(v); strings.Contains(s, "CANARY") || strings.Contains(s, "sk-live") {
				t.Errorf("%s: the module's words are in the row (%s: %s)", c.name, k, s)
			}
		}
		if c.done.Details["verified"] == false && d["verified"] != false {
			t.Errorf("%s: the unverified mark of the call is not in the row: %v", c.name, d)
		}
	}
}

func TestRunM1Call_TheOutcomeRowOutlivesTheCallersCancellationAndAPanicIsRecorded(t *testing.T) {
	w := newM1Rows()
	ctx, cancel := context.WithCancel(context.Background())
	run, err := RunM1Call(ctx, w, testAdmin, nodeCall(), func(context.Context, string) (M1Done, error) { cancel(); return M1Done{}, nil })
	if err != nil || !run.OutcomeRecorded || len(w.rows) != 2 || w.ctxErrs[1] != nil {
		t.Fatalf("a caller that hangs up mid-call: run %+v, err %v, rows %d, ctx errors %v", run, err, len(w.rows), w.ctxErrs)
	}
	// the control: the request row IS written on the caller's own context, which a hang-up before it stops
	cctx, cc := context.WithCancel(context.Background())
	cc()
	calls := 0
	if _, err := RunM1Call(cctx, newM1Rows(), testAdmin, nodeCall(), func(context.Context, string) (M1Done, error) { calls++; return M1Done{}, nil }); err == nil || calls != 0 {
		t.Errorf("a context that has ended before the request row: err %v, calls %d, want a refusal and no call", err, calls)
	}
	// a panic in the call leaves a failed row, then goes on
	w = newM1Rows()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		_, _ = RunM1Call(context.Background(), w, testAdmin, nodeCall(), func(context.Context, string) (M1Done, error) { panic("boom") })
	}()
	if got := w.outcomes(); len(got) != 2 || got[1] != OutcomeFailed || w.rows[1].Details["module_reason"] != "failed" {
		t.Errorf("the rows after a panic are %v / %v, want requested then failed", got, w.rows)
	}
	// and an outcome row that cannot be written leaves the call's answer alone and says so
	w = newM1Rows()
	w.failAt = map[int]error{2: errors.New("the database went away")}
	run, err = RunM1Call(context.Background(), w, testAdmin, nodeCall(), func(context.Context, string) (M1Done, error) { return M1Done{}, nil })
	if err != nil || !run.Called || run.OutcomeRecorded {
		t.Errorf("the outcome row failed: err %v, run %+v, want the call's own answer and OutcomeRecorded false", err, run)
	}
}

func TestRunM1Call_WhatIsWrongWithTheArgumentsIsRefusedBeforeAnyRowAndTheStoresKeysAreTheStores(t *testing.T) {
	bad := map[string]func(*M1Call){
		"an action that is not module 1's":     func(c *M1Call) { c.Action = "module.account.pause" },
		"no action":                            func(c *M1Call) { c.Action = "" },
		"a subject with a slash":               func(c *M1Call) { c.Subject = "node/a" },
		"an empty subject":                     func(c *M1Call) { c.Subject = "" },
		"a reason that is too short":           func(c *M1Call) { c.Reason = "ab" },
		"a reason of white space":              func(c *M1Call) { c.Reason = "     " },
		"a reason of more than 500 characters": func(c *M1Call) { c.Reason = strings.Repeat("r", 501) },
	}
	for name, mutate := range bad {
		w := newM1Rows()
		c := nodeCall()
		mutate(&c)
		calls := 0
		_, err := RunM1Call(context.Background(), w, testAdmin, c, func(context.Context, string) (M1Done, error) { calls++; return M1Done{}, nil })
		if err == nil || calls != 0 || len(w.rows) != 0 {
			t.Errorf("%s: err %v, calls %d, rows %d, want a refusal, no call, no row", name, err, calls, len(w.rows))
		}
	}
	if _, err := RunM1Call(context.Background(), newM1Rows(), testAdmin, nodeCall(), nil); err == nil {
		t.Error("a nil call was accepted")
	}
	// the caller's details cannot forge what only the store knows
	w := newM1Rows()
	c := nodeCall()
	c.Details = map[string]any{"module": "m1", "outcome": "done", "intent": "forged", "intent_id": 1, "idempotency_key": "forged", "operation_id": "forged", "module_reason": "forged"}
	if _, err := RunM1Call(context.Background(), w, testAdmin, c, func(context.Context, string) (M1Done, error) { return M1Done{}, nil }); err != nil {
		t.Fatal(err)
	}
	req, done := w.rows[0].Details, w.rows[1].Details
	if req["outcome"] != OutcomeRequested || req["intent"] != w.nonces[0] || done["outcome"] != OutcomeDone || done["intent_id"] != int64(41) || done["idempotency_key"] == "forged" || done["operation_id"] != nil || done["module_reason"] != nil {
		t.Errorf("the caller's keys survived: request %v, outcome %v", req, done)
	}
	if _, has := c.Details["intent"]; !has || c.Details["intent"] != "forged" {
		t.Error("the caller's own map was changed")
	}
	// a details document that does not fit is refused as an unwritable row, never truncated
	huge := nodeCall()
	huge.Details = map[string]any{"blob": strings.Repeat("x", maxRowDetailsBytes)}
	calls := 0
	if _, err := RunM1Call(context.Background(), newM1Rows(), testAdmin, huge, func(context.Context, string) (M1Done, error) { calls++; return M1Done{}, nil }); !errors.Is(err, ErrAuditUnavailable) || calls != 0 {
		t.Errorf("an oversize details document: err %v, calls %d", err, calls)
	}
}

func TestM1Actions_AreTheNineAndEveryNodeVerbMapsToOne(t *testing.T) {
	acts := M1Actions()
	if len(acts) != 9 {
		t.Fatalf("the actions are %v, want nine", acts)
	}
	seen := map[string]bool{}
	for _, a := range acts {
		if !strings.HasPrefix(a, "module.m1.") || seen[a] {
			t.Errorf("the action %q is not unique or not under module.m1.", a)
		}
		seen[a] = true
	}
	for _, v := range []string{"drain", "undrain", "quarantine", "unquarantine", "reaudit"} {
		if a := M1NodeVerbAction(v); a != "module.m1.node."+v || !seen[a] {
			t.Errorf("the verb %q maps to %q", v, a)
		}
	}
	for _, v := range []string{"", "Drain", "destroy", "warmup_cap", "pause"} {
		if a := M1NodeVerbAction(v); a != "" {
			t.Errorf("the word %q maps to %q, want none", v, a)
		}
	}
	// the constants are the list: one source for the web contract and the docs
	for _, a := range []string{ActionM1NodeDrain, ActionM1NodeUndrain, ActionM1NodeQuarantine, ActionM1NodeUnquarantine, ActionM1NodeReaudit, ActionM1NodeWarmupCapSet, ActionM1NodeWarmupCapClear, ActionM1ConfigUpdate, ActionM1ConfigClear} {
		if !seen[a] {
			t.Errorf("the constant %q is not in M1Actions", a)
		}
	}
}
