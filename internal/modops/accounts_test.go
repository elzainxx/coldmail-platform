package modops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

var bg = context.Background()

// ---- the platform type never carries a secret ------------------------------------------------------------------------------------------------------------------------------

// TestAccount_ThePlatformTypeNeverCarriesAModuleSecret feeds a fake module an account whose JSON carries secret-named members at the top level AND inside `status`, and requires none of their
// values in what the console receives, through Get, List and the lifecycle's answer. The control: the same fake's raw body DOES carry the canary, so the test is not passing because the fake
// never sent it.
func TestAccount_ThePlatformTypeNeverCarriesAModuleSecret(t *testing.T) {
	for _, module := range []string{"m2", "m3"} {
		t.Run(module, func(t *testing.T) {
			f := newFakeModule(t, module)
			_, ops := opsFor(t, f)

			// the control: the module's own answer carries the canary (otherwise the assertions below prove nothing)
			raw := f.account(f.accounts[idA])
			rawJSON, _ := json.Marshal(raw)
			for _, member := range []string{"smtp_secret", "password", "credential_ciphertext", "credential_nonce", "key_id", "token", "smtp_password", "smtp_username"} {
				if !strings.Contains(string(rawJSON), member) {
					t.Fatalf("control: the fake module's account has no member %q, so the test would pass for nothing", member)
				}
			}
			if !strings.Contains(string(rawJSON), canarySecret) {
				t.Fatal("control: the fake module's account does not carry the canary")
			}

			got, err := ops.GetAccount(bg, idA)
			if err != nil {
				t.Fatal(err)
			}
			page, err := ops.ListAccounts(bg, AccountFilter{}, "", 0)
			if err != nil {
				t.Fatal(err)
			}
			act, err := ops.AccountAction(bg, idB, "pause", "a reason")
			if err != nil {
				t.Fatal(err)
			}
			for what, v := range map[string]any{"get": got, "list": page, "action": act.Account} {
				b, _ := json.Marshal(v)
				for _, banned := range []string{canarySecret, canaryText, "smtp_secret", "password", "ciphertext", "nonce", "key_id", "smtp_username", "user-" + canarySecret} {
					if strings.Contains(string(b), banned) {
						t.Errorf("%s: the platform account carries %q: %s", what, banned, b)
					}
				}
			}
			if !got.HasCredential {
				t.Error("has_credential is the one credential field and it must survive")
			}
			if module == "m3" && got.FromAlignment != "aligned" {
				t.Errorf("module 3's alignment state is %q, want the fixed word and not the module's message", got.FromAlignment)
			}
		})
	}
}

// TestAccount_NoFieldOfThePlatformTypeIsNamedLikeASecret walks the JSON names of every platform type this package returns: none may be named like a secret (has_credential is the one allowed word).
func TestAccount_NoFieldOfThePlatformTypeIsNamedLikeASecret(t *testing.T) {
	banned := []string{"password", "secret", "token", "ciphertext", "nonce", "key_id", "private", "smtp_username", "username"}
	var names []string
	var walk func(rt reflect.Type)
	seen := map[reflect.Type]bool{}
	walk = func(rt reflect.Type) {
		for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Map {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || seen[rt] {
			return
		}
		seen[rt] = true
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			tag := strings.Split(f.Tag.Get("json"), ",")[0]
			if tag != "" && tag != "-" {
				names = append(names, tag)
			}
			walk(f.Type)
		}
	}
	for _, v := range []any{Account{}, AccountEvent{}, Flags{}, Pool{}, ConfigEntry{}, AdminSummary{}, ModuleHealth{}, AccountPage{}, EventPage{}, PoolPage{}} {
		walk(reflect.TypeOf(v))
	}
	if len(names) < 40 {
		t.Fatalf("the walk found %d JSON names: the instrument matched too little", len(names))
	}
	for _, n := range names {
		for _, b := range banned {
			if strings.Contains(n, b) {
				t.Errorf("the platform type has a field named %q, which looks like a secret (%s)", n, b)
			}
		}
	}
	// the control: the walk does see a name that contains a banned word when one is there
	type leaky struct {
		Secret string `json:"smtp_secret"`
	}
	names = nil
	seen = map[reflect.Type]bool{}
	walk(reflect.TypeOf(leaky{}))
	if len(names) != 1 || !strings.Contains(names[0], "secret") {
		t.Fatalf("control: the walk saw %v in a type that has a secret-named field", names)
	}
}

// ---- reads ---------------------------------------------------------------------------------------------------------------------------------------------------------------

func TestAccount_ListFiltersAndPagesAndTheQuarantineList(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	f.accounts[idB].Quarantined, f.accounts[idB].QuarantineReason = true, "manual"
	f.accounts[idA].Paused, f.accounts[idA].PauseReason = true, "manual"

	yes, no := true, false
	page, err := ops.ListAccounts(bg, AccountFilter{Quarantined: &yes}, "", 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != idB || !page.Items[0].Quarantined || page.Items[0].QuarantineReason != "" && page.Items[0].QuarantineReason != "manual" {
		t.Fatalf("the quarantine list is %+v (%v), want account B alone", page.Items, err)
	}
	// the control: the unfiltered list has all three, and the opposite filter has the other two
	all, _ := ops.ListAccounts(bg, AccountFilter{}, "", 0)
	notQ, _ := ops.ListAccounts(bg, AccountFilter{Quarantined: &no}, "", 0)
	if len(all.Items) != 3 || len(notQ.Items) != 2 {
		t.Fatalf("control: %d accounts unfiltered and %d not quarantined, want 3 and 2", len(all.Items), len(notQ.Items))
	}
	// filters reach the module as the module reads them
	if _, err := ops.ListAccounts(bg, AccountFilter{UserID: userA, PoolID: poolA, Paused: &yes, Disabled: &no}, "", 7); err != nil {
		t.Fatal(err)
	}
	last := f.queries[len(f.queries)-1]
	for _, want := range []string{"user_id=" + userA, "pool_id=" + poolA, "paused=true", "disabled=false", "limit=7"} {
		if !strings.Contains(last, want) {
			t.Errorf("the module saw the query %q, want %q in it", last, want)
		}
	}
	// paging: pages of one, following the module's own cursor to the end
	var ids []string
	cursor := ""
	for i := 0; i < 5; i++ {
		p, err := ops.ListAccounts(bg, AccountFilter{}, cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range p.Items {
			ids = append(ids, it.ID)
		}
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if strings.Join(ids, ",") != idA+","+idB+","+idC {
		t.Fatalf("paging gave %v, want the three accounts once each in order", ids)
	}
}

func TestAccount_ListRefusesWhatItWouldSendNothingFor(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	before := f.callCount("GET /v1/admin/accounts")
	for name, c := range map[string]struct {
		f      AccountFilter
		cursor string
		limit  int
		field  string
	}{
		"a user id that is not a uuid": {AccountFilter{UserID: "../etc"}, "", 0, "user_id"},
		"a pool id that is not a uuid": {AccountFilter{PoolID: "x"}, "", 0, "pool_id"},
		"a cursor with a space":        {AccountFilter{}, "a b", 0, "cursor"},
		"a cursor with a quote":        {AccountFilter{}, `a"b`, 0, "cursor"},
		"a limit of zero minus one":    {AccountFilter{}, "", -1, "limit"},
		"a limit over 200":             {AccountFilter{}, "", 201, "limit"},
	} {
		_, err := ops.ListAccounts(bg, c.f, c.cursor, c.limit)
		var me *Error
		if !errors.As(err, &me) || me.Reason != ReasonInvalid || len(me.Fields) != 1 || me.Fields[0].Field != c.field {
			t.Errorf("%s: got %v, want invalid naming %q", name, err, c.field)
		}
	}
	if n := f.callCount("GET /v1/admin/accounts"); n != before {
		t.Errorf("a refused request reached the module (%d calls)", n-before)
	}
	// module 3 has no pools, so a pool filter there is refused before anything is sent
	f3 := newFakeModule(t, "m3")
	_, ops3 := opsFor(t, f3)
	if _, err := ops3.ListAccounts(bg, AccountFilter{PoolID: poolA}, "", 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("a pool filter on module 3: %v, want invalid", err)
	}
	// the control: the same filter on module 2 is accepted
	if _, err := ops.ListAccounts(bg, AccountFilter{PoolID: poolA}, "", 0); err != nil {
		t.Errorf("control: the pool filter on module 2 was refused: %v", err)
	}
}

func TestAccount_GetUnknownAndMalformedIdsAreNotFoundAndMalformedSendsNothing(t *testing.T) {
	f := newFakeModule(t, "m3")
	_, ops := opsFor(t, f)
	if _, err := ops.GetAccount(bg, missing); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account: %v, want not_found", err)
	}
	n := f.callCount("GET /v1/admin/accounts/")
	for _, bad := range []string{"", "x", "../../v1/admin/config", idA + "/events", strings.ToUpper(idA) + "x"} {
		if _, err := ops.GetAccount(bg, bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetAccount(%q) = %v, want not_found without a request", bad, err)
		}
	}
	if f.callCount("GET /v1/admin/accounts/") != n {
		t.Error("a malformed id reached the module")
	}
	// the control: upper case is the same id and works
	if a, err := ops.GetAccount(bg, strings.ToUpper(idA)); err != nil || a.ID != idA {
		t.Errorf("control: the upper-case form of a real id: %+v, %v", a, err)
	}
}

func TestAccount_AModuleThatAnswersForAnotherAccountIsNotBelieved(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	f.accounts[idA].extra = map[string]any{"id": idB} // asked for A, the module says it is B
	if _, err := ops.GetAccount(bg, idA); !errors.Is(err, ErrFailed) {
		t.Errorf("an answer naming another account: %v, want failed", err)
	}
	f.accounts[idA].extra = map[string]any{"user_id": "not-a-uuid"}
	if _, err := ops.GetAccount(bg, idA); !errors.Is(err, ErrFailed) {
		t.Errorf("an owner that is not a uuid: %v, want failed", err)
	}
	f.accounts[idA].extra = nil
	if _, err := ops.GetAccount(bg, idA); err != nil {
		t.Errorf("control: the honest answer was refused: %v", err)
	}
}

func TestAccount_FreeTextInAWordFieldIsNeverShown(t *testing.T) {
	f := newFakeModule(t, "m3")
	_, ops := opsFor(t, f)
	f.accounts[idA].PauseReason = "daily limit reached; contact " + canaryText
	f.accounts[idA].Paused = true
	a, err := ops.GetAccount(bg, idA)
	if err != nil {
		t.Fatal(err)
	}
	if a.PauseReason != "other" {
		t.Errorf("a pause reason that is a sentence came out as %q, want the fixed word other", a.PauseReason)
	}
	f.accounts[idA].PauseReason = "daily_limit"
	if a, _ := ops.GetAccount(bg, idA); a.PauseReason != "daily_limit" {
		t.Errorf("control: a fixed word came out as %q", a.PauseReason)
	}
	f.accounts[idA].Host = "smtp.example.test\x1b[31m" + strings.Repeat("x", 600)
	if a, _ := ops.GetAccount(bg, idA); strings.ContainsRune(a.Host, 0x1b) || len(a.Host) > 255 {
		t.Errorf("a host with a terminal escape and 600 bytes came out as %q", a.Host)
	}
}

func TestAccount_Events(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	for _, v := range []string{"pause", "unpause", "quarantine"} {
		if _, err := ops.AccountAction(bg, idA, v, "ticket 4411: "+v); err != nil {
			t.Fatal(err)
		}
	}
	page, err := ops.AccountEvents(bg, idA, "", 2)
	if err != nil || len(page.Items) != 2 || page.NextCursor == "" {
		t.Fatalf("first page: %+v, %v, want two events and a cursor", page, err)
	}
	if e := page.Items[0]; e.Actor != "admin" || e.Action != "pause" || e.From == nil || e.From.Paused || e.To == nil || !e.To.Paused || e.To.PauseReason != "manual" || !strings.Contains(e.Reason, "ticket 4411") {
		t.Errorf("the first event is %+v", e)
	}
	rest, err := ops.AccountEvents(bg, idA, page.NextCursor, 2)
	if err != nil || len(rest.Items) != 1 || rest.Items[0].Action != "quarantine" || rest.NextCursor != "" {
		t.Fatalf("second page: %+v, %v", rest, err)
	}
	if _, err := ops.AccountEvents(bg, missing, "", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("events of an unknown account: %v, want not_found", err)
	}
	// an event whose reason is a long text with a control character is shortened and cleaned
	f.events[idB] = []fakeEvent{{ID: "e1", Actor: "system", Action: "quarantine", Reason: "x\x07" + strings.Repeat("y", 900), At: f.accounts[idB].created}}
	p, _ := ops.AccountEvents(bg, idB, "", 0)
	if len(p.Items) != 1 || strings.ContainsRune(p.Items[0].Reason, 7) || len(p.Items[0].Reason) > 500 {
		t.Errorf("an event reason with a bell and 900 characters came out as %q", p.Items[0].Reason)
	}
}

// ---- the lifecycle ----------------------------------------------------------------------------------------------------------------------------------------------------

func TestAccountAction_EachVerbMovesItsFlagAndAnswersTheAccount(t *testing.T) {
	for _, module := range []string{"m2", "m3"} {
		for _, c := range []struct {
			verb  string
			setup func(a *fakeAccount)
			check func(a Account) bool
		}{
			{"quarantine", func(a *fakeAccount) {}, func(a Account) bool { return a.Quarantined }},
			{"unquarantine", func(a *fakeAccount) { a.Quarantined = true }, func(a Account) bool { return !a.Quarantined }},
			{"pause", func(a *fakeAccount) {}, func(a Account) bool { return a.Paused && a.PauseReason == "manual" }},
			{"unpause", func(a *fakeAccount) { a.Paused, a.PauseReason = true, "manual" }, func(a Account) bool { return !a.Paused && a.PauseReason == "" }},
			{"disable", func(a *fakeAccount) {}, func(a Account) bool { return a.Disabled }},
			{"enable", func(a *fakeAccount) { a.Disabled = true }, func(a Account) bool { return !a.Disabled }},
		} {
			t.Run(module+"/"+c.verb, func(t *testing.T) {
				f := newFakeModule(t, module)
				_, ops := opsFor(t, f)
				c.setup(f.accounts[idA])
				res, err := ops.AccountAction(bg, idA, c.verb, "spam complaints, ticket 99")
				if err != nil || res.Already || !c.check(res.Account) || res.Account.ID != idA {
					t.Fatalf("%s: %+v, %v", c.verb, res, err)
				}
				// the reason reached the module as the note it keeps, and nothing else was sent
				if len(f.bodies) != 1 || f.bodies[0] != `{"reason":"spam complaints, ticket 99"}` {
					t.Errorf("the module was sent %v, want the reason alone", f.bodies)
				}
				ev := f.events[idA]
				if len(ev) != 1 || ev[0].Action != c.verb || ev[0].Reason != "spam complaints, ticket 99" {
					t.Errorf("the module's own history is %+v", ev)
				}
			})
		}
	}
}

// TestAccountAction_ARepeatIsASuccessWithAlready: the module's 422 `conflict` on the flag the verb moves means the account already was as asked; the effect is what was wanted, so it is a success,
// the account is read back to prove it, and the module's history gets no second row. The controls: a first move is NOT already; a 422 on ANOTHER field (an unpause of a pause that is not manual) is
// a conflict, not a repeat; and a repeat whose read back shows the account NOT in the wanted state is refused.
func TestAccountAction_ARepeatIsASuccessWithAlready(t *testing.T) {
	f := newFakeModule(t, "m3")
	_, ops := opsFor(t, f)
	first, err := ops.AccountAction(bg, idA, "quarantine", "first")
	if err != nil || first.Already || !first.Account.Quarantined {
		t.Fatalf("the first quarantine: %+v, %v", first, err)
	}
	again, err := ops.AccountAction(bg, idA, "quarantine", "second")
	if err != nil || !again.Already || !again.Account.Quarantined {
		t.Fatalf("the repeat: %+v, %v, want success with already", again, err)
	}
	if n := len(f.events[idA]); n != 1 {
		t.Errorf("the repeat wrote a second row in the module's history (%d rows)", n)
	}
	// the repeat of the opposite verbs
	if r, err := ops.AccountAction(bg, idB, "unpause", "x"); err != nil || !r.Already || r.Account.Paused {
		t.Errorf("an unpause of an account that is not paused: %+v, %v, want already", r, err)
	}
	if r, err := ops.AccountAction(bg, idB, "enable", "x"); err != nil || !r.Already || r.Account.Disabled {
		t.Errorf("an enable of an account that is not disabled: %+v, %v, want already", r, err)
	}

	// control: a pause that is not manual cannot be lifted here; the module's 422 names pause_reason, which is a refusal and not a repeat
	f.accounts[idC].Paused, f.accounts[idC].PauseReason = true, "daily_limit"
	_, err = ops.AccountAction(bg, idC, "unpause", "x")
	var me *Error
	if !errors.As(err, &me) || me.Reason != ReasonConflict {
		t.Errorf("an unpause of a pause that is not manual: %v, want conflict", err)
	}
	if a, _ := ops.GetAccount(bg, idC); !a.Paused {
		t.Error("the refused unpause changed the account")
	}

	// control: a module that says 422 repeat and then shows the account in the other state is contradicting itself
	f.accounts[idB].Quarantined = false
	f.setFail("POST /v1/admin/accounts/{id}/{verb}", func(w http.ResponseWriter) {
		f.errorBody(w, 422, "unprocessable", []map[string]string{{"field": "quarantined", "issue": "conflict"}})
	})
	_, err = ops.AccountAction(bg, idB, "quarantine", "x")
	if !errors.As(err, &me) || me.Reason != ReasonConflict || !me.Unverified {
		t.Errorf("a repeat the read back does not show: %v, want an unverified conflict", err)
	}
}

// TestAccountAction_A200ThatDidNotMoveTheFlagIsNotASuccess: the module answers 200 and the account is not in the wanted state (a module that lies, or a race): the answer is a failure marked
// unverified, never a success.
func TestAccountAction_A200ThatDidNotMoveTheFlagIsNotASuccess(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	f.accounts[idA].lyingNoOp = true
	_, err := ops.AccountAction(bg, idA, "disable", "x")
	var me *Error
	if !errors.As(err, &me) || me.Reason != ReasonFailed || !me.Unverified {
		t.Fatalf("a move that changed nothing: %v, want failed and unverified", err)
	}
	f.accounts[idA].lyingNoOp = false
	if res, err := ops.AccountAction(bg, idA, "disable", "x"); err != nil || !res.Account.Disabled {
		t.Fatalf("control: the honest module's move: %+v, %v", res, err)
	}
}

func TestAccountAction_RefusesBeforeSending(t *testing.T) {
	f := newFakeModule(t, "m2")
	_, ops := opsFor(t, f)
	if _, err := ops.AccountAction(bg, idA, "delete", "x"); !errors.Is(err, ErrInvalid) {
		t.Errorf("an unknown verb: %v, want invalid", err)
	}
	if _, err := ops.AccountAction(bg, "not-an-id", "pause", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a malformed id: %v, want not_found", err)
	}
	if n := f.callCount("POST"); n != 0 {
		t.Errorf("a refused move reached the module (%d calls)", n)
	}
	if _, err := ops.AccountAction(bg, missing, "pause", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account: %v, want not_found", err)
	}
	if !ValidVerb("pause") || ValidVerb("delete") || len(Verbs()) != 6 {
		t.Errorf("Verbs/ValidVerb disagree with the lifecycle: %v", Verbs())
	}
}
