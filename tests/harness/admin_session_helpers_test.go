//go:build harness

package harness

import (
	"fmt"
	"strings"
)

// Helpers of the tests of the administrators' sessions and enrolment (Phase 8, A2 and A3: admin_session_*_test.go, admin_enrol_*_test.go).
//
// THE SESSION OF THE HARNESS. Since platform_0024 every call of the admin store and every admin route needs a LIVE row of platform.admin_sessions for the session of the caller (admin.WithSession, the session_id
// claim of the token). The tests that were written before it (and that are about something else: money, users, jobs, the audit log) run as administrators the harness seeds directly, so each such
// administrator is given a row for ONE session, adminTestSession, which testCtx carries and the harness's tokens name. The row is written with the triggers off (session_replication_role = replica, which only
// the superuser may set), because a real row needs a registered authenticator and the enrolment flow; those rules are the subject of admin_enrol_*_test.go, which run the real flow.

// adminTestSession is the session id of every harness context (testCtx) and of the tokens of the harness's administrators.
const adminTestSession = "5e55e550-0000-4000-8000-0000000000a1"

// adminSessionSQL gives each administrator a live row for adminTestSession, as one statement of the superuser's (it has no argument, so the driver sends it as a simple query and the transaction in it is
// honoured).
func adminSessionSQL(adminIDs ...string) string {
	return adminSessionSQLFor(adminTestSession, "6 days", adminIDs...)
}

// adminSessionSQLFor is the same for any session id and any length of life (up to the table's 7 days).
func adminSessionSQLFor(session, life string, adminIDs ...string) string {
	rows := make([]string, len(adminIDs))
	for i, id := range adminIDs {
		rows[i] = fmt.Sprintf("('%s'::uuid, '%s'::uuid, now() + interval '%s')", session, id, life)
	}
	return "BEGIN; SET LOCAL session_replication_role = replica; INSERT INTO platform.admin_sessions (session_id, admin_id, expires_at) VALUES " + strings.Join(rows, ", ") + "; COMMIT;"
}
