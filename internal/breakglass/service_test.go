package breakglass

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// These tests drive the Service over a fake module 3 and a fake audit writer that share one recorder, so the ORDER of what happened is data. Every refusal is paired with the control beside it (the
// same request with the one cause removed goes through and the module is called exactly once), so a gate that stops refusing, or a refusal that was never about the gate, fails here.

func (r *rig) reveals() int { return r.rec.count("module:reveal") }
func (r *rig) lookups() int { return r.rec.count("module:lookup") }

func wantInvalid(t *testing.T, what string, err error, field string) {
	t.Helper()
	var ve *admin.ValidationError
	if !errors.As(err, &ve) || ve.Field != field {
		t.Errorf("%s: got %v, want a validation error naming %q", what, err, field)
	}
}

// TestReveal_EveryGatePassesTheModuleIsCalledOnceAndTheRowsComeInOrder is the control of the whole file and the proof of the ORDER: the account is looked up, the "requested" row is written, only then does the
// module hand over the credentials, and the "revealed" row is written before they are returned.
func TestReveal_EveryGatePassesTheModuleIsCalledOnceAndTheRowsComeInOrder(t *testing.T) {
	r := newRig(t)
	rev, err := r.svc.Reveal(context.Background(), r.good())
	if err != nil {
		t.Fatalf("Reveal: %v", err)
	}
	defer rev.Wipe()
	want := []string{"module:lookup", "audit:requested", "module:reveal", "audit:revealed"}
	if got := r.rec.got(); !reflect.DeepEqual(got, want) {
		t.Fatalf("the order of events is %v, want %v", got, want)
	}
	if r.reveals() != 1 || r.lookups() != 1 {
		t.Fatalf("the module was asked to reveal %d times and to look up %d times, want 1 and 1", r.reveals(), r.lookups())
	}
	if len(r.aud.rows) != 2 {
		t.Fatalf("%d audit rows, want 2", len(r.aud.rows))
	}
	for i, outcome := range []string{admin.BreakGlassRequested, admin.BreakGlassRevealed} {
		row := r.aud.rows[i]
		if row.Outcome != outcome || row.AccountID != acctID || row.OwnerUserID != ownerID || row.Reason != "customer lost the password of the mailbox" || row.Failure != "" || r.aud.ids[i] != adminID {
			t.Errorf("audit row %d = %+v by %s, want outcome %s for account %s of %s by %s with the administrator's reason", i, row, r.aud.ids[i], outcome, acctID, ownerID, adminID)
		}
	}
	if r.mod.last != (RevealIn{Reason: "customer lost the password of the mailbox", RequestedBy: adminName, RequestedByID: adminID}) {
		t.Errorf("module 3 was sent %+v", r.mod.last)
	}
	var out map[string]any
	if err := json.Unmarshal(rev.JSON(), &out); err != nil || out["smtp_secret"] != r.canary || out["account_id"] != acctID || out["smtp_host"] != smtpHost || out["smtp_username"] != smtpUser || out["smtp_port"] != float64(smtpPort) {
		t.Fatalf("the response body is %s (%v), want the credentials of the fake module", rev.JSON(), err)
	}
}

// TestReveal_EachGateRefusesWithItsOwnErrorAndTheModuleIsNeverAskedToReveal: five refusals, each with its own error, each leaving the module without a single reveal call and the audit log without a
// "revealed" row; the paired control is the request with the cause removed.
func TestReveal_EachGateRefusesWithItsOwnErrorAndTheModuleIsNeverAskedToReveal(t *testing.T) {
	type tc struct {
		name    string
		mutate  func(r *rig, in *Request)
		check   func(t *testing.T, err error)
		lookups int // module 3 lookups the refusal needed (the existence gate is the one that asks)
		rows    int
	}
	cases := []tc{
		{"stale MFA: older than the window", func(r *rig, in *Request) { in.TOTPAt = r.clk.now().Add(-121 * time.Second) },
			func(t *testing.T, err error) {
				if !errors.Is(err, ErrMFAStale) {
					t.Errorf("got %v, want ErrMFAStale", err)
				}
			}, 0, 0},
		{"stale MFA: a token with no TOTP entry at all", func(r *rig, in *Request) { in.TOTPAt = time.Time{} },
			func(t *testing.T, err error) {
				if !errors.Is(err, ErrMFAStale) {
					t.Errorf("got %v, want ErrMFAStale", err)
				}
			}, 0, 0},
		{"stale MFA: a time from the future beyond the skew", func(r *rig, in *Request) { in.TOTPAt = r.clk.now().Add(31 * time.Second) },
			func(t *testing.T, err error) {
				if !errors.Is(err, ErrMFAStale) {
					t.Errorf("got %v, want ErrMFAStale", err)
				}
			}, 0, 0},
		{"blank reason", func(r *rig, in *Request) { in.Reason = "   " }, wantReason, 0, 0},
		{"short reason", func(r *rig, in *Request) { in.Reason = " ab " }, wantReason, 0, 0},
		{"long reason", func(r *rig, in *Request) { in.Reason = strings.Repeat("x", 501) }, wantReason, 0, 0},
		{"confirmation empty", func(r *rig, in *Request) { in.Confirm = "" },
			func(t *testing.T, err error) { wantInvalid(t, "empty confirm", err, "confirm") }, 0, 0},
		{"confirmation of another account", func(r *rig, in *Request) { in.Confirm = "cccccccc-cccc-4ccc-8ccc-cccccccccccc" },
			func(t *testing.T, err error) { wantInvalid(t, "other confirm", err, "confirm") }, 0, 0},
		{"confirmation typed in upper case", func(r *rig, in *Request) { in.Confirm = strings.ToUpper(in.AccountID) },
			func(t *testing.T, err error) { wantInvalid(t, "upper-case confirm", err, "confirm") }, 0, 0},
		{"confirmation with a trailing space", func(r *rig, in *Request) { in.Confirm = in.AccountID + " " },
			func(t *testing.T, err error) { wantInvalid(t, "padded confirm", err, "confirm") }, 0, 0},
		{"account id that is not a uuid (confirmed identically)", func(r *rig, in *Request) { in.AccountID, in.Confirm = "not-an-account", "not-an-account" },
			func(t *testing.T, err error) { wantInvalid(t, "malformed id", err, "account_id") }, 0, 0},
		{"account unknown to module 3", func(r *rig, in *Request) { r.mod.accountErr = admin.ErrNotFound },
			func(t *testing.T, err error) {
				if !errors.Is(err, admin.ErrNotFound) {
					t.Errorf("got %v, want admin.ErrNotFound", err)
				}
			}, 1, 0},
		{"the audit row cannot be written", func(r *rig, in *Request) {
			r.aud.fail = func(admin.BreakGlassAudit) error { return errors.New("the database is gone") }
		},
			func(t *testing.T, err error) {
				if !errors.Is(err, admin.ErrAuditUnavailable) {
					t.Errorf("got %v, want admin.ErrAuditUnavailable", err)
				}
			}, 1, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			in := r.good()
			c.mutate(r, &in)
			rev, err := r.svc.Reveal(context.Background(), in)
			if rev != nil || err == nil {
				t.Fatalf("the request was not refused: rev=%v err=%v", rev != nil, err)
			}
			c.check(t, err)
			if r.reveals() != 0 {
				t.Errorf("module 3 was asked to reveal %d times after a refusal, want 0", r.reveals())
			}
			if r.lookups() != c.lookups {
				t.Errorf("module 3 was asked %d lookups, want %d", r.lookups(), c.lookups)
			}
			if len(r.aud.rows) != c.rows || r.rec.count("audit:revealed") != 0 {
				t.Errorf("%d audit rows after the refusal (%v), want %d and no revealed row", len(r.aud.rows), r.rec.got(), c.rows)
			}
			if len(r.mod.issued) != 0 {
				t.Errorf("module 3 handed over credentials in a refused request")
			}
		})
	}
	// the paired control: the request with no cause is served, and the module is asked exactly once
	r := newRig(t)
	rev, err := r.svc.Reveal(context.Background(), r.good())
	if err != nil || r.reveals() != 1 {
		t.Fatalf("control: the clean request gave %v and %d reveals, want success and 1", err, r.reveals())
	}
	rev.Wipe()
}

func wantReason(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, admin.ErrReasonRequired) {
		t.Errorf("got %v, want admin.ErrReasonRequired", err)
	}
}

// TestReveal_TheGatesRunInTheirOrder: when two things are wrong, the one that comes first is the one reported, and the later ones were never evaluated (module 3 is not asked for a lookup, the audit
// writer is not asked for a row).
func TestReveal_TheGatesRunInTheirOrder(t *testing.T) {
	r := newRig(t)
	in := r.good()
	in.TOTPAt, in.Reason, in.Confirm = time.Time{}, "", "x"
	if _, err := r.svc.Reveal(context.Background(), in); !errors.Is(err, ErrMFAStale) {
		t.Errorf("stale MFA and a blank reason and a wrong confirmation: got %v, want ErrMFAStale", err)
	}
	in = r.good()
	in.Reason, in.Confirm = "", "x"
	if _, err := r.svc.Reveal(context.Background(), in); !errors.Is(err, admin.ErrReasonRequired) {
		t.Errorf("a blank reason and a wrong confirmation: got %v, want ErrReasonRequired", err)
	}
	r.mod.accountErr = admin.ErrNotFound
	in = r.good()
	in.Confirm = "x"
	_, err := r.svc.Reveal(context.Background(), in)
	wantInvalid(t, "a wrong confirmation and an unknown account", err, "confirm")
	if r.lookups() != 0 {
		t.Errorf("the account was looked up (%d) although the confirmation was already wrong", r.lookups())
	}
	r.aud.fail = func(admin.BreakGlassAudit) error { return errors.New("down") }
	if _, err := r.svc.Reveal(context.Background(), r.good()); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("an unknown account and a failing audit writer: got %v, want ErrNotFound", err)
	}
	if n := r.rec.count("audit:"); n != 0 {
		t.Errorf("the audit writer was asked %d times for a request that was refused at the existence gate", n)
	}
}

// TestReveal_TheFreshnessWindowIsInclusiveAndIsTheDial: a code entered exactly Fresh ago is fresh, one second more is stale; the window is the configured one, and a future time is tolerated only up to the skew.
func TestReveal_TheFreshnessWindowIsInclusiveAndIsTheDial(t *testing.T) {
	for _, window := range []time.Duration{30 * time.Second, 120 * time.Second, 600 * time.Second} {
		r := newRig(t)
		svc, err := New(Config{Module: r.mod, Audit: r.aud, MFAFresh: window, Now: r.clk.now})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			age   time.Duration
			fresh bool
		}{{0, true}, {window - time.Second, true}, {window, true}, {window + time.Second, false}, {window + time.Hour, false}, {-30 * time.Second, true}, {-31 * time.Second, false}} {
			in := r.good()
			in.TOTPAt = r.clk.now().Add(-c.age)
			rev, err := svc.Reveal(context.Background(), in)
			rev.Wipe()
			if c.fresh && err != nil {
				t.Errorf("window %s, a code %s old: refused with %v, want served", window, c.age, err)
			}
			if !c.fresh && !errors.Is(err, ErrMFAStale) {
				t.Errorf("window %s, a code %s old: got %v, want ErrMFAStale", window, c.age, err)
			}
		}
	}
}

// TestReveal_TheModuleIsNotCalledWhenTheFirstRowIsNotWritten is the audit-first proof (the brief's (b) and (c) at the Service level): the writer refuses ONLY the "requested" row; the module is never asked.
// The control refuses only the "revealed" row, which comes after the call, to show the same fake does let the module be called when the first row is written.
func TestReveal_TheModuleIsNotCalledWhenTheFirstRowIsNotWritten(t *testing.T) {
	r := newRig(t)
	r.aud.fail = func(e admin.BreakGlassAudit) error {
		if e.Outcome == admin.BreakGlassRequested {
			return errors.New("insert refused")
		}
		return nil
	}
	if _, err := r.svc.Reveal(context.Background(), r.good()); !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("got %v, want ErrAuditUnavailable", err)
	}
	if r.reveals() != 0 || len(r.mod.issued) != 0 {
		t.Fatalf("the module was asked to reveal (%d) with no audit row written", r.reveals())
	}
	want := []string{"module:lookup", "audit:requested:refused"}
	if got := r.rec.got(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	// control: refuse only the second row: the module WAS called (so the fake's refusal of the first row is what stopped it above)
	c := newRig(t)
	c.aud.fail = func(e admin.BreakGlassAudit) error {
		if e.Outcome == admin.BreakGlassRevealed {
			return errors.New("insert refused")
		}
		return nil
	}
	_, _ = c.svc.Reveal(context.Background(), c.good())
	if c.reveals() != 1 {
		t.Fatalf("control: the module was asked %d times when only the second row was refused, want 1", c.reveals())
	}
}

// TestReveal_WhenTheSecondRowCannotBeWrittenTheSecretIsDroppedAndOverwritten is the fail-closed rule: module 3 answered, the trail cannot be completed, the caller gets an error and no Revealed, and the
// bytes the module handed over are zeros. The control is the same run with a working writer, which returns the canary.
func TestReveal_WhenTheSecondRowCannotBeWrittenTheSecretIsDroppedAndOverwritten(t *testing.T) {
	r := newRig(t)
	r.aud.fail = func(e admin.BreakGlassAudit) error {
		if e.Outcome == admin.BreakGlassRevealed {
			return errors.New("insert refused")
		}
		return nil
	}
	rev, err := r.svc.Reveal(context.Background(), r.good())
	if rev != nil || !errors.Is(err, admin.ErrAuditUnavailable) {
		t.Fatalf("got rev=%v err=%v, want no credentials and ErrAuditUnavailable", rev != nil, err)
	}
	if len(r.mod.views) != 1 || !allZero(r.mod.views[0]) {
		t.Fatalf("the secret's bytes were not overwritten after the refusal: %v", r.mod.views)
	}
	if strings.Contains(err.Error(), r.canary) || strings.Contains(r.logs.String(), r.canary) {
		t.Fatalf("the secret reached an error or the log")
	}
	// control
	c := newRig(t)
	rev, err = c.svc.Reveal(context.Background(), c.good())
	if err != nil || !strings.Contains(string(rev.JSON()), c.canary) {
		t.Fatalf("control: %v, body has the canary: %v", err, rev != nil && strings.Contains(string(rev.JSON()), c.canary))
	}
	if allZero(c.mod.views[0]) {
		t.Fatal("control: the secret was overwritten although it was returned")
	}
	rev.Wipe()
	if !allZero(c.mod.views[0]) {
		t.Fatal("control: Wipe did not overwrite the secret")
	}
}

// TestReveal_AModuleFailureWritesAFailedRowAndAnswersWithAWordOfTheClosedSet: every reason of the set comes out as itself, an error that is not a *ModuleError becomes `internal` without its text, the
// row says `failed` with the reason, and a writer that cannot write the failed row does not change what the caller is told.
func TestReveal_AModuleFailureWritesAFailedRowAndAnswersWithAWordOfTheClosedSet(t *testing.T) {
	for _, reason := range Reasons() {
		r := newRig(t)
		r.mod.revealErr = &ModuleError{Reason: reason, Status: 500, Code: "internal_error", RequestID: "req_0123456789abcdef"}
		rev, err := r.svc.Reveal(context.Background(), r.good())
		var me *ModuleError
		if rev != nil || !errors.As(err, &me) || me.Reason != reason {
			t.Fatalf("%s: got rev=%v err=%v, want a ModuleError with that reason", reason, rev != nil, err)
		}
		if len(r.aud.rows) != 2 || r.aud.rows[1].Outcome != admin.BreakGlassFailed || r.aud.rows[1].Failure != reason {
			t.Errorf("%s: audit rows %+v, want requested then failed/%s", reason, r.aud.rows, reason)
		}
		if r.reveals() != 1 {
			t.Errorf("%s: the module was asked %d times, want 1 (a failure is never retried here)", reason, r.reveals())
		}
	}
	// an error that is not a ModuleError: its text never reaches the caller
	r := newRig(t)
	r.mod.revealErr = errors.New("boom with " + r.canary)
	_, err := r.svc.Reveal(context.Background(), r.good())
	var me *ModuleError
	if !errors.As(err, &me) || me.Reason != ReasonInternal || strings.Contains(err.Error(), "boom") || strings.Contains(r.logs.String(), r.canary) {
		t.Fatalf("an unclassified module error: got %v (log has the text: %v)", err, strings.Contains(r.logs.String(), r.canary))
	}
	// the failed row cannot be written: the caller still hears the module's failure
	f := newRig(t)
	f.mod.revealErr = &ModuleError{Reason: ReasonUnsupported}
	f.aud.fail = func(e admin.BreakGlassAudit) error {
		if e.Outcome == admin.BreakGlassFailed {
			return errors.New("insert refused")
		}
		return nil
	}
	if _, err := f.svc.Reveal(context.Background(), f.good()); !errors.As(err, &me) || me.Reason != ReasonUnsupported {
		t.Fatalf("with the failed row refused: got %v, want the module's own failure", err)
	}
	if !strings.Contains(f.logs.String(), "break-glass audit row could not be written") {
		t.Errorf("an unwritten failed row left no line in the log")
	}
}

// TestReveal_AnAnswerThatIsNotForThisAccountIsNeverShown: module 3 answers for another account, for another owner, or without a credential: contract, wiped, a failed row.
func TestReveal_AnAnswerThatIsNotForThisAccountIsNeverShown(t *testing.T) {
	other := "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	for name, body := range map[string]func(canary string) []byte{
		"another account": func(c string) []byte { return moduleBody(other, ownerID, c) },
		"another owner":   func(c string) []byte { return moduleBody(acctID, other, c) },
	} {
		r := newRig(t)
		r.mod.badReveal = func() *Revealed {
			rev, ok := parseRevealed(body(r.canary))
			if !ok {
				t.Fatalf("%s: the fake body does not parse", name)
			}
			return rev
		}
		rev, err := r.svc.Reveal(context.Background(), r.good())
		var me *ModuleError
		if rev != nil || !errors.As(err, &me) || me.Reason != ReasonContract {
			t.Fatalf("%s: got rev=%v err=%v, want ReasonContract", name, rev != nil, err)
		}
		if len(r.mod.views) != 1 || !allZero(r.mod.views[0]) {
			t.Errorf("%s: the secret of the wrong answer was not overwritten", name)
		}
		if n := len(r.aud.rows); n != 2 || r.aud.rows[1].Outcome != admin.BreakGlassFailed || r.aud.rows[1].Failure != ReasonContract {
			t.Errorf("%s: audit rows %+v", name, r.aud.rows)
		}
	}
	// a nil answer
	r := newRig(t)
	r.mod.badReveal = func() *Revealed { return nil }
	if _, err := r.svc.Reveal(context.Background(), r.good()); err == nil {
		t.Fatal("a nil answer was served")
	}
	// the lookup lying: the account it names is not the one asked for, or its owner is not a uuid
	for name, a := range map[string]Account{"another id": {ID: other, UserID: ownerID}, "no owner": {ID: acctID}, "an owner that is not a uuid": {ID: acctID, UserID: "x"}} {
		r := newRig(t)
		r.mod.account = a
		if _, err := r.svc.Reveal(context.Background(), r.good()); err == nil || r.reveals() != 0 || len(r.aud.rows) != 0 {
			t.Errorf("%s: err=%v reveals=%d rows=%d, want a refusal before any row or reveal", name, err, r.reveals(), len(r.aud.rows))
		}
	}
}

// TestReveal_ADisabledAdministratorIsRefusedAtOnceAndAtTheSecondRow: the writer answers admin.ErrNotAdmin (the store checks the admin row inside its own transaction): at the first row the module is not
// asked; at the second the secret is dropped.
func TestReveal_ADisabledAdministratorIsRefusedAtOnceAndAtTheSecondRow(t *testing.T) {
	r := newRig(t)
	r.aud.fail = func(admin.BreakGlassAudit) error { return admin.ErrNotAdmin }
	if _, err := r.svc.Reveal(context.Background(), r.good()); !errors.Is(err, admin.ErrNotAdmin) || r.reveals() != 0 {
		t.Fatalf("got %v with %d reveals, want ErrNotAdmin and none", err, r.reveals())
	}
	l := newRig(t)
	l.aud.fail = func(e admin.BreakGlassAudit) error {
		if e.Outcome == admin.BreakGlassRevealed {
			return admin.ErrNotAdmin
		}
		return nil
	}
	rev, err := l.svc.Reveal(context.Background(), l.good())
	if rev != nil || !errors.Is(err, admin.ErrNotAdmin) || !allZero(l.mod.views[0]) {
		t.Fatalf("an administrator disabled between the rows: rev=%v err=%v, want no credentials, ErrNotAdmin and zeroed bytes", rev != nil, err)
	}
	if _, err := l.svc.Reveal(context.Background(), Request{}); !errors.Is(err, admin.ErrNotAdmin) {
		t.Errorf("a request with no administrator: %v, want ErrNotAdmin", err)
	}
}

// TestReveal_ACallerThatWentAwayIsNeverShownTheSecret: the context ends while module 3 is answering. The secret is dropped and zeroed and the row says failed/canceled; the control is the same request on a context that lives.
func TestReveal_ACallerThatWentAwayIsNeverShownTheSecret(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	r.mod.beforeReturn = cancel
	rev, err := r.svc.Reveal(ctx, r.good())
	if rev != nil || err == nil || !allZero(r.mod.views[0]) {
		t.Fatalf("rev=%v err=%v: the secret was returned to a caller that is gone", rev != nil, err)
	}
	last := r.aud.rows[len(r.aud.rows)-1]
	if last.Outcome != admin.BreakGlassFailed || last.Failure != "canceled" {
		t.Errorf("the last row is %+v, want failed/canceled (written although the caller's context is over)", last)
	}
	c := newRig(t)
	rev, err = c.svc.Reveal(context.Background(), c.good())
	if err != nil {
		t.Fatalf("control: %v", err)
	}
	rev.Wipe()
}

// TestReveal_NothingIsCachedBetweenRequests: a success does not make the next request easier. After the window the same request is stale; with a fresh code but a wrong confirmation it is refused; with both
// right it is a second, full reveal (a second lookup, two more rows, a second module call).
func TestReveal_NothingIsCachedBetweenRequests(t *testing.T) {
	r := newRig(t)
	first := r.good()
	rev, err := r.svc.Reveal(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	rev.Wipe()
	r.clk.advance(121 * time.Second)
	if _, err := r.svc.Reveal(context.Background(), first); !errors.Is(err, ErrMFAStale) {
		t.Fatalf("the same request after the window: %v, want ErrMFAStale", err)
	}
	second := first
	second.TOTPAt = r.clk.now().Add(-5 * time.Second)
	second.Confirm = ""
	_, err = r.svc.Reveal(context.Background(), second)
	wantInvalid(t, "a fresh code with no confirmation", err, "confirm")
	second.Confirm = acctID
	rev, err = r.svc.Reveal(context.Background(), second)
	if err != nil {
		t.Fatalf("the second, complete request: %v", err)
	}
	rev.Wipe()
	if r.reveals() != 2 || r.lookups() != 2 || len(r.aud.rows) != 4 {
		t.Fatalf("after two reveals: %d module reveals, %d lookups and %d audit rows, want 2, 2 and 4 (%v)", r.reveals(), r.lookups(), len(r.aud.rows), r.rec.got())
	}
}

// TestReveal_NoLogLineNoErrorAndNoAuditRowCarriesTheSecret runs every path of the Service with a debug-level JSON logger and asserts that the canary, the SMTP host and the SMTP username are in none of
// the lines, none of the errors' texts, none of the audit rows. The instrument is shown to be able to see: the response body (the one place the canary belongs) carries all three, and the log is not empty.
func TestReveal_NoLogLineNoErrorAndNoAuditRowCarriesTheSecret(t *testing.T) {
	r := newRig(t)
	var texts []string
	record := func(rev *Revealed, err error) {
		if err != nil {
			texts = append(texts, err.Error(), fmt.Sprintf("%v|%+v|%#v|%q", err, err, err, err))
		}
		if rev != nil {
			texts = append(texts, fmt.Sprintf("%v|%+v|%#v|%s", rev, rev, rev, rev))
			texts = append(texts, fmt.Sprintf("%v|%+v", *rev, *rev))
			rev.Wipe()
		}
	}
	// success
	rev, err := r.svc.Reveal(context.Background(), r.good())
	body := string(rev.JSON())
	record(rev, err)
	// every gate
	for _, mut := range []func(in *Request){
		func(in *Request) { in.TOTPAt = time.Time{} },
		func(in *Request) { in.Reason = "" },
		func(in *Request) { in.Confirm = "x" },
		func(in *Request) { in.AccountID, in.Confirm = "x", "x" },
	} {
		in := r.good()
		mut(&in)
		record(r.svc.Reveal(context.Background(), in))
	}
	// unknown account, module failures at both steps, the audit failing at each row, a wrong answer
	r.mod.accountErr = admin.ErrNotFound
	record(r.svc.Reveal(context.Background(), r.good()))
	r.mod.accountErr = &ModuleError{Reason: ReasonTimeout, Status: 504}
	record(r.svc.Reveal(context.Background(), r.good()))
	r.mod.accountErr = nil
	r.mod.revealErr = &ModuleError{Reason: ReasonRefused, Status: 401, Code: "unauthenticated"}
	record(r.svc.Reveal(context.Background(), r.good()))
	r.mod.revealErr = nil
	for _, outcome := range []string{admin.BreakGlassRequested, admin.BreakGlassRevealed} {
		outcome := outcome
		r.aud.fail = func(e admin.BreakGlassAudit) error {
			if e.Outcome == outcome {
				return errors.New("insert refused")
			}
			return nil
		}
		record(r.svc.Reveal(context.Background(), r.good()))
	}
	r.aud.fail = nil
	r.mod.badReveal = func() *Revealed {
		rev, _ := parseRevealed(moduleBody("dddddddd-dddd-4ddd-8ddd-dddddddddddd", ownerID, r.canary))
		return rev
	}
	record(r.svc.Reveal(context.Background(), r.good()))

	rows, _ := json.Marshal(r.aud.rows)
	haystacks := map[string]string{"log": r.logs.String(), "errors and renderings": strings.Join(texts, "\n"), "audit rows": string(rows)}
	for name, h := range haystacks {
		for what, needle := range map[string]string{"the canary": r.canary, "the SMTP host": smtpHost, "the SMTP username": smtpUser} {
			if strings.Contains(h, needle) {
				t.Errorf("%s: %s is in %s", name, what, name)
			}
		}
	}
	// the instrument can see: the response body has all three, and the log has lines
	for what, needle := range map[string]string{"the canary": r.canary, "the SMTP host": smtpHost, "the SMTP username": smtpUser} {
		if !strings.Contains(body, needle) {
			t.Errorf("control: %s is not in the response body, so the search above proves nothing", what)
		}
	}
	if n := strings.Count(r.logs.String(), "\n"); n < 8 || !strings.Contains(r.logs.String(), "break-glass refused") || !strings.Contains(r.logs.String(), "break-glass module call failed") {
		t.Errorf("the log has %d lines, want the refusals and the failures: the log proves nothing otherwise\n%s", n, r.logs.String())
	}
	// the control of the control: a logger that is handed the canary does print it
	probe := &logBuf{}
	probe.logger().Info("probe", "x", r.canary)
	if !strings.Contains(probe.String(), r.canary) {
		t.Fatal("control: the capturing logger does not print what it is given")
	}
}

// TestNew_RefusesWhatItCannotRun: a missing dependency (also a typed nil) and a window outside the dial's bounds are start-up errors; zero means the default.
func TestNew_RefusesWhatItCannotRun(t *testing.T) {
	rec := &recorder{}
	mod, aud := newFakeModule(rec, "x"), &fakeAudit{rec: rec}
	var nilM3 *M3
	var nilStore *admin.Store
	for name, c := range map[string]Config{
		"no module":              {Audit: aud},
		"no audit":               {Module: mod},
		"a typed nil module":     {Module: nilM3, Audit: aud},
		"a typed nil audit":      {Module: mod, Audit: nilStore},
		"a window of 29 seconds": {Module: mod, Audit: aud, MFAFresh: 29 * time.Second},
		"a window of 601":        {Module: mod, Audit: aud, MFAFresh: 601 * time.Second},
		"a negative window":      {Module: mod, Audit: aud, MFAFresh: -time.Second},
	} {
		if _, err := New(c); err == nil {
			t.Errorf("%s: New accepted it", name)
		}
	}
	s, err := New(Config{Module: mod, Audit: aud})
	if err != nil || s.MFAFresh() != DefaultMFAFresh || DefaultMFAFresh != 120*time.Second {
		t.Fatalf("the default window: %v %v", s, err)
	}
	for _, w := range []time.Duration{MinMFAFresh, MaxMFAFresh} {
		if _, err := New(Config{Module: mod, Audit: aud, MFAFresh: w}); err != nil {
			t.Errorf("the edge %s was refused: %v", w, err)
		}
	}
}

func TestDisplayName_IsCutToTheModulesLimitWithoutBreakingACharacter(t *testing.T) {
	long := strings.Repeat("é", 150)
	got := displayName(long, adminID)
	if n := len([]rune(got)); n != 100 || strings.ContainsRune(got, '�') {
		t.Errorf("a 150-character name came out with %d characters: %q", n, got)
	}
	if got := displayName("  ", adminID); got != adminID {
		t.Errorf("a blank name is sent as %q, want the administrator's id", got)
	}
	if got := displayName(" Ada ", adminID); got != "Ada" {
		t.Errorf("a short name is sent as %q", got)
	}
	if got := displayName("Ada\nAdmin\t", adminID); got != "Ada Admin" {
		t.Errorf("a name with control characters is sent as %q, want one clean line", got)
	}
	if got := displayName("\n\t", adminID); got != adminID {
		t.Errorf("a name of control characters only is sent as %q, want the administrator's id", got)
	}
}
