//go:build harness

package harness

import (
	"fmt"
	"testing"
)

// GET /v1/me's is_admin against a real database, over the whole stack as the service wires it (app.NewAccountService over the real resolver and stores): it is the platform user's ACTIVE row in
// platform.admins and nothing a token says, it is the principal's alone, and it is a member of the answer for every user.

func TestAdminUsersMe_IsAdminIsTheActiveAdminRowOfThePrincipalAndNothingElse(t *testing.T) {
	e := newJaaEnv(t)
	A, B := mnyUserA, mnyUserB
	me := func(user string) map[string]any {
		t.Helper()
		return e.json(user, "GET", "/v1/me", nil).obj(t, 200)
	}

	// nobody is an administrator yet: the flag is there for every user and is false
	for name, user := range map[string]string{"A": A, "B": B} {
		// Phase 8 added `halted` and `halted_modules` (the panic switch, B1): nothing is halted here; the members are exactly these four
		if m := me(user); m["is_admin"] != false || m["halted"] != false || fmt.Sprint(m["halted_modules"]) != "[]" || len(m) != 4 {
			t.Fatalf("GET /v1/me as %s = %v, want is_admin false, halted false, no halted modules and nothing else but the address", name, m)
		}
	}

	// A becomes an administrator (out of band, as the owner does): A reads true, and B, the normal user, never does
	e.exec("INSERT INTO platform.admins (id, display_name) VALUES ($1, 'Ann Admin')", A)
	if m := me(A); m["is_admin"] != true || m["email"] != "money-a@example.test" {
		t.Fatalf("GET /v1/me as the administrator = %v", m)
	}
	respB := e.json(B, "GET", "/v1/me", nil)
	if m := respB.obj(t, 200); m["is_admin"] != false || m["email"] != "money-b@example.test" {
		t.Fatalf("GET /v1/me as the normal user = %s: a normal user never sees true", respB.Body)
	}

	// a token that CLAIMS to be an administrator, in every place a login service puts a role, changes nothing for a user that is not one
	forged := e.mint.Mint(e.mint.Good(B).With("is_admin", true, "role", "admin", "aal", "aal2",
		"app_metadata", map[string]any{"is_admin": true, "role": "admin", "roles": []string{"admin"}}, "user_metadata", map[string]any{"is_admin": true, "role": "admin"}))
	if m := e.jaaGetWith(forged, "/v1/me").obj(t, 200); m["is_admin"] != false {
		t.Fatalf("a token that claims to be an administrator read %v, want is_admin false", m)
	}

	// the flag follows the admin row at every request: a disabled administrator is no longer one
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", A)
	if m := me(A); m["is_admin"] != false {
		t.Fatalf("GET /v1/me as a DISABLED administrator = %v, want is_admin false", m)
	}
	// and the same row set again (the control that the flag moves with the row and with nothing else)
	e.exec("UPDATE platform.admins SET disabled_at = NULL WHERE id = $1", A)
	if m := me(A); m["is_admin"] != true {
		t.Fatalf("GET /v1/me as the re-enabled administrator = %v", m)
	}
	if m := me(B); m["is_admin"] != false {
		t.Fatalf("B's answer moved with A's row: %v", m)
	}
	// a user that is not in the table at all, with an administrator in it, is still false: the answer is for the principal alone
	if m := me(mnyUserC); m["is_admin"] != false {
		t.Fatalf("a third user reads %v", m)
	}
}
