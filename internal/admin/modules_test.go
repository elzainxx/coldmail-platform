package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// The order of a module operation's rows is the property (modules.go): the request row is written and committed BEFORE the module is called, a second row says what came of it, and if the first
// cannot be written the module is not called. These tests prove it over an in-memory RowWriter that counts and can be made to fail; the real writer (one committed transaction per row, the database
// trigger that refuses a disabled admin) is proved on a real database by tests/harness/admin_modules_audit_test.go.

type memRows struct {
	mu      sync.Mutex
	rows    []Audit
	failAt  map[int]error // the n-th write (1-based) fails with this error
	ctxErrs []error       // ctx.Err() of each write, as the writer saw it
}

func (m *memRows) WriteRow(ctx context.Context, adminID string, e Audit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.ctxErrs) + 1
	m.ctxErrs = append(m.ctxErrs, ctx.Err())
	if err := ctx.Err(); err != nil { // a database call on a context that has ended fails, as the real writer's does
		return err
	}
	if err := m.failAt[n]; err != nil {
		return err
	}
	if adminID == "" {
		return ErrNotAdmin
	}
	m.rows = append(m.rows, e)
	return nil
}

func (m *memRows) outcomes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, r := range m.rows {
		out = append(out, fmt.Sprint(r.Details["outcome"]))
	}
	return out
}

const (
	testAdmin = "ad000000-0000-4000-8000-00000000000a"
	testUser  = "a1a1a1a1-0000-4000-8000-000000000001"
	testAcct  = "11111111-1111-4111-8111-111111111111"
)

func accountCall() ModuleCall {
	return ModuleCall{
		Module: "m2", Action: ModuleAccountAction("quarantine"), Subject: testAcct, TargetUserID: testUser, Reason: "  complaints, ticket 4411  ",
		Details: map[string]any{"module": "m2", "id": testAcct, "verb": "quarantine", "from": map[string]any{"quarantined": false}},
	}
}

type closedErr struct{ word string }

func (e closedErr) Error() string        { return "module said: CANARY-MODULE-TEXT sk-live-1234" }
func (e closedErr) ModuleReason() string { return e.word }

// TestModuleCall_TheRequestRowIsCommittedBeforeTheCallAndASecondRowFollows: the call sees ONE row already written (the request), and when it returns there are two. The control is the same
// call made with the request row failing: then the call is never made (next test).
func TestModuleCall_TheRequestRowIsCommittedBeforeTheCallAndASecondRowFollows(t *testing.T) {
	w := &memRows{}
	var seenAtCall []string
	calls := 0
	run, err := RunModuleCall(context.Background(), w, testAdmin, accountCall(), func(ctx context.Context) (ModuleDone, error) {
		calls++
		seenAtCall = w.outcomes()
		return ModuleDone{Details: map[string]any{"to": map[string]any{"quarantined": true}, "already": false}}, nil
	})
	if err != nil || calls != 1 || !run.Called || !run.OutcomeRecorded {
		t.Fatalf("run %+v, err %v, calls %d", run, err, calls)
	}
	if len(seenAtCall) != 1 || seenAtCall[0] != OutcomeRequested {
		t.Fatalf("at the moment of the call the rows were %v, want exactly the request row", seenAtCall)
	}
	if got := w.outcomes(); len(got) != 2 || got[0] != OutcomeRequested || got[1] != OutcomeDone {
		t.Fatalf("the rows are %v, want requested then done", got)
	}
	req, done := w.rows[0], w.rows[1]
	for _, r := range []Audit{req, done} {
		if r.Action != "module.account.quarantine" || r.TargetType != "module" || r.TargetID != "m2/"+testAcct || r.TargetUserID != testUser || r.Reason != "complaints, ticket 4411" || r.Type != "" {
			t.Errorf("a row is %+v", r)
		}
		if r.Details["module"] != "m2" || r.Details["id"] != testAcct || r.Details["verb"] != "quarantine" {
			t.Errorf("the ids of the call are missing from %v", r.Details)
		}
	}
	if _, has := req.Details["to"]; has {
		t.Error("the request row already says what the call came to")
	}
	if done.Details["to"] == nil || done.Details["already"] != false {
		t.Errorf("the done row lacks what the call added: %v", done.Details)
	}
	if _, has := done.Details["module_reason"]; has {
		t.Error("a done row carries a failure reason")
	}
}

func TestModuleCall_IfTheRequestRowCannotBeWrittenTheModuleIsNotCalled(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want error
	}{
		"the database is down":     {errors.New("connection refused to 10.0.0.9:5432 password=hunter2"), ErrAuditUnavailable},
		"the audit insert refused": {ErrAuditUnavailable, ErrAuditUnavailable},
		"the admin was disabled":   {ErrNotAdmin, ErrNotAdmin},
	} {
		w := &memRows{failAt: map[int]error{1: c.err}}
		calls := 0
		run, err := RunModuleCall(context.Background(), w, testAdmin, accountCall(), func(context.Context) (ModuleDone, error) { calls++; return ModuleDone{}, nil })
		if !errors.Is(err, c.want) || calls != 0 || run.Called || len(w.rows) != 0 {
			t.Errorf("%s: err %v, calls %d, run %+v, rows %d: the module must not be called and nothing written", name, err, calls, run, len(w.rows))
		}
		if strings.Contains(fmt.Sprint(err), "hunter2") || strings.Contains(fmt.Sprint(err), "10.0.0.9") {
			t.Errorf("%s: the error carries the database's text: %v", name, err)
		}
	}
	// the control: with the writer working, the call IS made
	w := &memRows{}
	calls := 0
	if _, err := RunModuleCall(context.Background(), w, testAdmin, accountCall(), func(context.Context) (ModuleDone, error) { calls++; return ModuleDone{}, nil }); err != nil || calls != 1 {
		t.Fatalf("control: err %v, calls %d", err, calls)
	}
}

// TestModuleCall_AFailedCallLeavesBothRowsAndTheSecondSaysFailedWithTheClosedReason: the module's text is in no row.
func TestModuleCall_AFailedCallLeavesBothRowsAndTheSecondSaysFailedWithTheClosedReason(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"a closed reason":             {closedErr{"unavailable"}, "unavailable"},
		"wrapped":                     {fmt.Errorf("while quarantining: %w", closedErr{"conflict"}), "conflict"},
		"a reason that is a sentence": {closedErr{"the module said CANARY-MODULE-TEXT"}, "failed"},
		"an empty reason":             {closedErr{""}, "failed"},
		"an error with no reason":     {errors.New("pq: password authentication failed for user platform CANARY-MODULE-TEXT"), "failed"},
	} {
		w := &memRows{}
		run, err := RunModuleCall(context.Background(), w, testAdmin, accountCall(), func(context.Context) (ModuleDone, error) {
			return ModuleDone{Details: map[string]any{"verified": false}}, c.err
		})
		if err != c.err || !run.Called || !run.OutcomeRecorded {
			t.Errorf("%s: err %v, run %+v, want the call's own error returned and the outcome recorded", name, err, run)
		}
		if got := w.outcomes(); len(got) != 2 || got[0] != OutcomeRequested || got[1] != OutcomeFailed {
			t.Errorf("%s: rows %v, want requested then failed", name, got)
			continue
		}
		if got := w.rows[1].Details["module_reason"]; got != c.want {
			t.Errorf("%s: module_reason %v, want %q", name, got, c.want)
		}
		if w.rows[1].Details["verified"] != false {
			t.Errorf("%s: the details the call gave with its failure are lost: %v", name, w.rows[1].Details)
		}
		b, _ := json.Marshal(w.rows)
		for _, banned := range []string{"CANARY", "sk-live", "password", "hunter2"} {
			if strings.Contains(string(b), banned) {
				t.Errorf("%s: a row holds %q: %s", name, banned, b)
			}
		}
	}
}

// TestModuleCall_IfTheSecondRowCannotBeWrittenTheAnswerIsStillGiven: the call happened (an admin disabled mid-call, the database gone); the result is returned and the run says the outcome is missing, so
// the caller logs it. The request row stands.
func TestModuleCall_IfTheSecondRowCannotBeWrittenTheAnswerIsStillGiven(t *testing.T) {
	for name, werr := range map[string]error{"the admin was disabled in the meantime": ErrNotAdmin, "the database went away": errors.New("boom")} {
		w := &memRows{failAt: map[int]error{2: werr}}
		run, err := RunModuleCall(context.Background(), w, testAdmin, accountCall(), func(context.Context) (ModuleDone, error) { return ModuleDone{}, nil })
		if err != nil || !run.Called || run.OutcomeRecorded {
			t.Errorf("%s: err %v, run %+v, want the call's success with the outcome unrecorded", name, err, run)
		}
		if got := w.outcomes(); len(got) != 1 || got[0] != OutcomeRequested {
			t.Errorf("%s: rows %v, want only the request row", name, got)
		}
	}
	// a failed call whose failed row cannot be written still returns the call's own error
	w := &memRows{failAt: map[int]error{2: errors.New("boom")}}
	want := closedErr{"timeout"}
	run, err := RunModuleCall(context.Background(), w, testAdmin, accountCall(), func(context.Context) (ModuleDone, error) { return ModuleDone{}, want })
	if err != want || run.OutcomeRecorded {
		t.Errorf("err %v, run %+v", err, run)
	}
}

// TestModuleCall_TheSecondRowIsWrittenEvenWhenTheCallersContextEnded: an administrator who hangs up in the middle of the call must not leave it unrecorded.
func TestModuleCall_TheSecondRowIsWrittenEvenWhenTheCallersContextEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w := &memRows{}
	run, err := RunModuleCall(ctx, w, testAdmin, accountCall(), func(context.Context) (ModuleDone, error) {
		cancel() // the client hangs up while the module is being called
		return ModuleDone{}, nil
	})
	if err != nil || !run.OutcomeRecorded {
		t.Fatalf("err %v, run %+v", err, run)
	}
	if len(w.ctxErrs) != 2 || w.ctxErrs[0] != nil || w.ctxErrs[1] != nil {
		t.Fatalf("the writer saw the contexts' errors %v, want none: the second row must be written on a context that outlives the caller's", w.ctxErrs)
	}
	// the control: the FIRST row is written on the caller's own context, so a caller that is already gone writes nothing and calls nothing
	dead, cancel2 := context.WithCancel(context.Background())
	cancel2()
	w2 := &memRows{}
	if _, err := RunModuleCall(dead, w2, testAdmin, accountCall(), func(context.Context) (ModuleDone, error) {
		t.Error("the call was made for a caller that had gone")
		return ModuleDone{}, nil
	}); !errors.Is(err, ErrAuditUnavailable) || len(w2.rows) != 0 {
		t.Errorf("a caller that had gone: err %v, rows %d, want audit_unavailable and nothing written", err, len(w2.rows))
	}
}

func TestModuleCall_APanickingCallStillLeavesAFailedRow(t *testing.T) {
	w := &memRows{}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		_, _ = RunModuleCall(context.Background(), w, testAdmin, accountCall(), func(context.Context) (ModuleDone, error) { panic("boom CANARY") })
	}()
	if got := w.outcomes(); len(got) != 2 || got[1] != OutcomeFailed {
		t.Fatalf("rows %v, want requested then failed", got)
	}
	if w.rows[1].Details["module_reason"] != "failed" || strings.Contains(fmt.Sprint(w.rows[1].Details), "CANARY") {
		t.Errorf("the failed row of a panic is %v", w.rows[1].Details)
	}
}

// TestModuleCall_ABadCallWritesNothingAndCallsNothing: the arguments are checked before anything is written.
func TestModuleCall_ABadCallWritesNothingAndCallsNothing(t *testing.T) {
	good := accountCall()
	bad := map[string]func(c *ModuleCall){
		"module 1":                         func(c *ModuleCall) { c.Module = "m1" },
		"an unknown module":                func(c *ModuleCall) { c.Module = "m9" },
		"an unknown action":                func(c *ModuleCall) { c.Action = "module.account.delete" },
		"the break-glass action":           func(c *ModuleCall) { c.Action = "m3.break_glass.reveal" },
		"an action with no module":         func(c *ModuleCall) { c.Action = "account.pause" },
		"a subject with a slash":           func(c *ModuleCall) { c.Subject = "a/b" },
		"an empty subject":                 func(c *ModuleCall) { c.Subject = "" },
		"a subject with a space":           func(c *ModuleCall) { c.Subject = "a b" },
		"a target user that is not a uuid": func(c *ModuleCall) { c.TargetUserID = "not-a-uuid" },
		"a short reason":                   func(c *ModuleCall) { c.Reason = "ab" },
		"a blank reason":                   func(c *ModuleCall) { c.Reason = "     " },
		"a long reason":                    func(c *ModuleCall) { c.Reason = strings.Repeat("x", 501) },
		"details too large":                func(c *ModuleCall) { c.Details = map[string]any{"blob": strings.Repeat("x", maxRowDetailsBytes)} },
	}
	for name, mutate := range bad {
		c := good
		mutate(&c)
		w := &memRows{}
		calls := 0
		_, err := RunModuleCall(context.Background(), w, testAdmin, c, func(context.Context) (ModuleDone, error) { calls++; return ModuleDone{}, nil })
		if err == nil || calls != 0 || len(w.rows) != 0 {
			t.Errorf("%s: err %v, calls %d, rows %d: want a refusal with nothing written and nothing called", name, err, calls, len(w.rows))
		}
	}
	// every legal action is accepted (the control for the table above)
	actions := []string{ActionModulePoolUpdate, ActionModuleConfigUpdate}
	for _, v := range ModuleAccountVerbs {
		actions = append(actions, ModuleAccountAction(v))
	}
	if len(actions) != 8 {
		t.Fatalf("%d actions, want the six verbs and the two others", len(actions))
	}
	for _, a := range actions {
		c := good
		c.Action = a
		w := &memRows{}
		if _, err := RunModuleCall(context.Background(), w, testAdmin, c, func(context.Context) (ModuleDone, error) { return ModuleDone{}, nil }); err != nil || len(w.rows) != 2 {
			t.Errorf("action %s: err %v, rows %d", a, err, len(w.rows))
		}
	}
}

// TestModuleCall_TheStoresWordsCannotBeForged: details.outcome and details.module_reason are the store's, whatever the caller put in them.
func TestModuleCall_TheStoresWordsCannotBeForged(t *testing.T) {
	c := accountCall()
	c.Details["outcome"] = "done"
	c.Details["module_reason"] = "nothing happened"
	w := &memRows{}
	_, _ = RunModuleCall(context.Background(), w, testAdmin, c, func(context.Context) (ModuleDone, error) {
		return ModuleDone{Details: map[string]any{"outcome": "done", "module_reason": "fine"}}, closedErr{"timeout"}
	})
	if got := w.outcomes(); len(got) != 2 || got[0] != OutcomeRequested || got[1] != OutcomeFailed {
		t.Fatalf("rows %v: a caller's details must not set the outcome", got)
	}
	if _, has := w.rows[0].Details["module_reason"]; has {
		t.Error("the request row carries a module_reason the caller forged")
	}
	if w.rows[1].Details["module_reason"] != "timeout" {
		t.Errorf("the failed row's module_reason is %v, want the call's own closed word", w.rows[1].Details["module_reason"])
	}
}

// TestModuleCall_TheCallersDetailsAreCopiedNotShared: the rows of one call are not changed by a later change of the map the caller built.
func TestModuleCall_TheCallersDetailsAreCopiedNotShared(t *testing.T) {
	c := accountCall()
	w := &memRows{}
	_, _ = RunModuleCall(context.Background(), w, testAdmin, c, func(context.Context) (ModuleDone, error) {
		c.Details["id"] = "changed-after-the-request-row"
		return ModuleDone{}, nil
	})
	if w.rows[0].Details["id"] != testAcct || w.rows[1].Details["id"] != testAcct {
		t.Errorf("the rows' details followed a change of the caller's map: %v and %v", w.rows[0].Details, w.rows[1].Details)
	}
	if _, has := c.Details["outcome"]; has {
		t.Error("the caller's own map was written into")
	}
}

func TestModuleCall_OnlyOneWriterExists(t *testing.T) {
	// the Store satisfies the writer the orchestration needs, and RunModuleCall on the Store is the same function (a compile-time pairing; the database proves the rest)
	var _ RowWriter = (*Store)(nil)
	var s *Store
	if s != nil {
		_, _ = s.RunModuleCall(context.Background(), "", ModuleCall{}, nil)
	}
	if _, err := RunModuleCall(context.Background(), &memRows{}, testAdmin, accountCall(), nil); err == nil {
		t.Error("a nil call was accepted")
	}
}

// ---- what an audit row or an answer may show of a dial -------------------------------------------------------------------------------------------------------------------------

func TestRedactConfigValue(t *testing.T) {
	for _, c := range []struct {
		key, value string
		want       string
	}{
		{"daily_limit_default", `250`, `250`},
		{"daily_limit_default", ` 250 `, `250`},
		{"dispatch_mode", `"stopped"`, `"stopped"`},
		{"status_score_weights", `{ "ok": 1,   "bounce": 3 }`, `{"ok":1,"bounce":3}`},
		{"retry_backoff_schedule", `[5, 30]`, `[5,30]`},
		{"alert_webhook_url", `"https://hooks.example.test/T000/B000/SECRETPATH"`, `"[set]"`},
		{"alert_webhook_url", `""`, `"[unset]"`},
		{"alert_webhook_url", `null`, `"[unset]"`},
		{"variation_unique_url_params", `["utm_x","ref"]`, `"[set]"`},
		{"some_api_token", `"abc"`, `"[set]"`},
		{"Some_Secret", `"abc"`, `"[set]"`},
		{"smtp_password", `"abc"`, `"[set]"`},
		{"signing_key_id", `"abc"`, `"[set]"`},
		{"credential_ttl", `5`, `"[set]"`},
		{"daily_limit_default", `{`, `"[unreadable]"`},
	} {
		got, _ := json.Marshal(RedactConfigValue(c.key, json.RawMessage(c.value)))
		if string(got) != c.want {
			t.Errorf("RedactConfigValue(%q, %s) = %s, want %s", c.key, c.value, got, c.want)
		}
	}
	// a value too large to show is a note with its size, not the value
	big := json.RawMessage(`"` + strings.Repeat("x", maxShownValueBytes) + `"`)
	got, _ := json.Marshal(RedactConfigValue("some_text", big))
	if !strings.Contains(string(got), "too large to show") || strings.Contains(string(got), "xxxx") {
		t.Errorf("a large value is shown as %.80s", got)
	}
	// the control: a name with none of the words shows its value even when the value looks like a secret (the decision is the NAME's)
	if got, _ := json.Marshal(RedactConfigValue("harmless_text", json.RawMessage(`"sk-live-123"`))); string(got) != `"sk-live-123"` {
		t.Errorf("the name decides, not the value: %s", got)
	}
	for _, k := range []string{"daily_limit_default", "dispatch_mode", "send_delay_min_sec", "health_metrics_window_sec", "status_score_weights", "retry_backoff_schedule"} {
		if SensitiveConfigKey(k) {
			t.Errorf("%s is an ordinary dial and must be shown", k)
		}
	}
}

// ---- the stuck-jobs cursor ----------------------------------------------------------------------------------------------------------------------------------------------------------

func TestStuckCursorRoundTripsAndRefusesGarbage(t *testing.T) {
	since := time.Date(2030, 5, 6, 7, 8, 9, 123456000, time.UTC)
	next := encodeStuckCursor(since, testAcct)
	at, id, ok := parseStuckCursor(next)
	if !ok || !at.Equal(since) || id != testAcct {
		t.Fatalf("the cursor %q parsed to %v %q %v", next, at, id, ok)
	}
	for _, bad := range []string{"!!!", "", "YWJj", encodeStuckCursor(since, "not-a-uuid"), "MjAzMC0wNS0wNnw" /* truncated */} {
		if _, _, ok := parseStuckCursor(bad); ok && bad != "" {
			t.Errorf("the cursor %q was accepted", bad)
		}
	}
	// the store refuses what it cannot read before any query (a store with no pool never reaches one)
	s := &Store{}
	if _, _, err := s.StuckJobs(context.Background(), testAdmin, time.Minute, "!!!", 10); !errors.Is(err, ErrInvalid) {
		t.Errorf("a bad cursor: %v, want a validation error", err)
	}
	if _, _, err := s.StuckJobs(context.Background(), testAdmin, 0, "", 10); !errors.Is(err, ErrInvalid) {
		t.Errorf("a zero age: %v, want a validation error", err)
	}
	if _, _, err := s.StuckJobs(context.Background(), testAdmin, time.Minute, "", 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("a zero limit: %v, want a validation error", err)
	}
}
