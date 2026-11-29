package config

// THE ADMINISTRATOR ENROLMENT DIALS (Phase 8, chunks A2 and A3; Docs/phase-8-spec.md, decisions 2 and 3; consumers: internal/session, internal/adminapi, and internal/migrate for the first administrator's code).
// An administrator's second factor is enrolled only with a one-time code (how long it lasts and how many wrong ones are put up with are dials) and an administrator's session counts only for as long as the
// platform's own record of it says (a dial too). All three have a default that needs no setting; the bounds are the database's (platform_0024 refuses a code that lives over 24 hours and a session that lives
// over 7 days) and the session service's (internal/session pins its own bounds equal by a test).

const (
	// VarAdminSessionHours: how long a session the platform verified for an administrator counts (the row of platform.admin_sessions ends this long after the last code the administrator entered).
	VarAdminSessionHours = "PLATFORM_ADMIN_SESSION_HOURS"
	// VarAdminEnrolCodeMinutes: how long an enrolment code lasts.
	VarAdminEnrolCodeMinutes = "PLATFORM_ADMIN_ENROL_CODE_MINUTES"
	// VarAdminEnrolAttempts: how many refused enrolment codes lock an administrator and an address for fifteen minutes.
	VarAdminEnrolAttempts = "PLATFORM_ADMIN_ENROL_ATTEMPTS"
)

// The defaults and bounds. A session of an hour is the shortest that is not a nuisance and a week is the database's own wall; a code of a minute is the shortest a person can use and a day is the database's wall;
// one refused code is the strictest limit and a hundred the most that still limits anything.
const (
	DefaultAdminSessionHours     = 12
	MinAdminSessionHours         = 1
	MaxAdminSessionHours         = 168
	DefaultAdminEnrolCodeMinutes = 30
	MinAdminEnrolCodeMinutes     = 1
	MaxAdminEnrolCodeMinutes     = 1440
	DefaultAdminEnrolAttempts    = 5
	MinAdminEnrolAttempts        = 1
	MaxAdminEnrolAttempts        = 100
)

const (
	adminSessionHoursDoc  = "How many hours a session counts as an administrator's after the platform verified their second factor (`POST /session/mfa/verify` writes the session's row in `platform.admin_sessions`; every admin route needs a live row, so a signed-out administrator's token and a token the platform never saw are refused at once). The row ends this long after the last six-digit code the administrator entered in that session (a fresh code, for the break-glass for example, extends it); a session whose row ran out needs a code again, though its login-service session lives on. Integer, 1 to 168 (a week, which the table also enforces). Consumed by `internal/app` (`session.Config.AdminSessionTTL`). Keep the login service's own access-token lifetime short as well (`Docs/install.md` recommends 15 minutes): the row is what ends an administrator's access at once, the short token is what ends everybody else's."
	adminEnrolCodeDoc     = "How many minutes an administrator's one-time enrolment code lasts, counted from the moment it is made by `platform-migrate create-first-admin`, `POST /v1/admin/admins` or `POST /v1/admin/admins/{id}/enrolment-code`. The code is 128 bits, shown once, kept only as a hash and used once; it must also still be live when the first six-digit code of the authenticator it authorised is entered (the code is used by that verification, not by the enrolment). One live code per administrator: a new one replaces the old. Integer, 1 to 1440 (a day, which the table also enforces). Consumed by `internal/app` (`adminapi.Deps.EnrolCodeTTL`) and by `platform-migrate` (the same variable, read by `create-first-admin`: `Docs/migrator-reference.md`)."
	adminEnrolAttemptsDoc = "How many refused enrolment codes lock an administrator, and the address the requests came from, for fifteen minutes: that many refusals (a missing, malformed, wrong, used, replaced, expired or another administrator's code, all counted alike) within fifteen minutes and every enrolment request of that administrator or that address is answered `429 rate_limited` with a `Retry-After`, a correct code included, until the window has passed. A correct code starts the administrator's own count again. The count is in the memory of the process (several instances each count; a restart forgets), and behind a reverse proxy the address is the client's as `PLATFORM_TRUSTED_PROXIES` lets the platform read it (the proxy's own address would be one client for everybody). The code is 128 bits, so the limit is not what keeps it safe; it keeps the route from being a free oracle. Integer, 1 to 100. Consumed by `internal/app` (`session.Config.EnrolAttempts`)."
)
