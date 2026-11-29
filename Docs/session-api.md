# Session API (Phase 7)

Reference of everything under `/session/`: how the browser signs in, stays signed in and signs out. A test (`internal/session/docs_test.go`) holds this document to the code in both directions: the route table below is the route table, and the error table has every code with its status. The contract is decisions 1 to 6 of [`phase-7-spec.md`](phase-7-spec.md).

## The idea

**The browser never talks to the sign-in service (GoTrue, Supabase Auth).** Every step is a request to one of these routes, on the platform's own origin; the platform calls GoTrue server to server (`internal/gotrue`). So the browser holds **no key at all**: no anon key, no `/config.json` (the route is gone), and the Content-Security-Policy says `connect-src 'self'`.

- The **refresh token** lives in one cookie and nowhere else. The **access token** is in the body of the answers and in the page's memory only.
- A **reload** calls `POST /session/refresh` and gets a new access token, so it does not sign the user out. While that one call runs the app shows a neutral loading state, never the sign-in page.
- **Logging out revokes the session at GoTrue**: afterwards every refresh token of that session is refused, so a copy of the cookie is worth nothing.
- **GoTrue's own words never reach the browser.** Every answer of GoTrue is mapped to a closed set of classes, and the envelope below carries the platform's wording.

## The cookie

| Attribute | Value |
|---|---|
| name | `__Host-coldmail_rt` (the `__Host-` prefix makes a browser refuse it unless it has `Secure`, `Path=/` and no `Domain`) |
| value | the refresh token (never in a body, never in a log) |
| flags | `HttpOnly; Secure; SameSite=Strict` |
| `Path` | `/` |
| `Domain` | none |
| `Max-Age` | `PLATFORM_SESSION_MAX_DAYS` days (default 30, 1 to 90), set again at every rotation |

It is set by every route that gives a session, and cleared (same attributes, empty value, `Max-Age=0`) by `/session/logout` and by a refresh GoTrue refuses. It is read by **two routes only**, `/session/refresh` and `/session/logout`; no other route ever accepts it, and the routes that need a Bearer token do not fall back to it. Because it is `Secure`, a browser keeps it only over HTTPS (and on `localhost`).

## The CSRF walls of the cookie routes

`/session/refresh` and `/session/logout` carry the cookie automatically, so each is behind three independent walls (each tested alone with the other two satisfied). Any one failing is `403 csrf_refused`; the cookie is not read or touched and GoTrue is not called.

1. **`SameSite=Strict`**: the browser does not send the cookie from another site at all.
2. **`Origin` and `Sec-Fetch-Site`**: an `Origin` header, when present, must be the public origin (the scheme and host of `PLATFORM_PUBLIC_BASE_URL`; when that is not set, the request's own scheme and host, `https` over TLS and `http` otherwise: **behind a proxy that ends TLS, set `PLATFORM_PUBLIC_BASE_URL`**). A `Sec-Fetch-Site` header, when present, must be `same-origin` or `none` (`cross-site`, `same-site` and any other word are refused). A header that is absent passes: older browsers send neither, and the third wall covers them.
3. **`X-Platform-Csrf: 1`** is always required. A cross-site form or a simple fetch cannot add it without a CORS preflight, and the service never answers a preflight (an `OPTIONS` is the catch-all's `405` with no `Access-Control-*` header).

The routes that take a Bearer token or carry their credentials in the body are not cookie routes and have no such wall.

## One call per refresh token

GoTrue rotates the refresh token at every use and ends the session when a spent one comes back (outside a short reuse window). Two tabs, or a reload during a silent refresh, send the same cookie at the same moment, so the service makes **one** GoTrue call for all the refreshes of one token that are in flight together, and every one of them gets the answer (and the same new cookie).

## Routes

Every answer of these routes carries `Cache-Control: no-store` (a wrong verb is the catch-all's `405`, which has no body of ours). A request body is `application/json`, at most 64 KiB, one object; an unknown member is a `400 bad_request`. A route that takes no body ignores one up to that size.

| Route | Auth | Request | Response |
|---|---|---|---|
| `POST /session/login` | none | `{"email","password"}` | `200` the session body and the cookie; **one** `401 invalid_credentials` for every wrong-credentials cause (a wrong password, an unknown address, an address not confirmed, a banned user); `429 rate_limited`; `503 auth_unavailable` |
| `POST /session/refresh` | cookie + CSRF walls | none | `200` the session body and the rotated cookie; `401 no_session` (no cookie, or one GoTrue refuses) and the cookie is cleared; `429 rate_limited` and `503 auth_unavailable` leave the cookie alone |
| `POST /session/logout` | cookie + CSRF walls | none | `204`, the cookie cleared, the session revoked at GoTrue. It refreshes first (to hold an access token of the session), then asks GoTrue to end it (`scope=local`). With no cookie, a cookie GoTrue refuses, or a GoTrue that cannot be reached, it still clears the cookie and answers `204` (the last is logged, with no token in the line). **An administrator's row comes first** (Phase 8): the platform's own record of the session (`platform.admin_sessions`) is revoked BEFORE GoTrue is asked, named by the access token the browser may send along in an `Authorization: Bearer` header (an optional addition: the row is then revoked even when GoTrue cannot be reached, and with no cookie at all) and by the access token the refresh gives; if the row cannot be revoked (the database is down) the answer is `503 auth_unavailable`, the cookie is the rotated one (the old value is spent) and GoTrue is not asked, so the browser sends the same request again; a row that stays live is a signed-out token that still works |
| `POST /session/forgot` | none | `{"email"}` | `202` with no body **whatever GoTrue says about the address** (unknown, refused, rate limited, or down: the platform tells nothing about whether an address has an account; real failures are logged without the address). The mail's link ends at `PLATFORM_PUBLIC_BASE_URL` |
| `POST /session/set-password` | the link's tokens, in the body | `{"access_token","refresh_token","password"}` | `200` the session body and the cookie; `400 link_invalid`, `400 weak_password`. The app posts the tokens of an invite or recovery link once, after taking them out of the address bar: the password is set with that access token, then the refresh token is rotated. If the password was set but the rotation is refused the answer is `401 no_session` (sign in with the new password) |
| `POST /session/password` | `Authorization: Bearer <access token>` | `{"password"}` | `204`; `400 weak_password`; `401 no_session` (no Bearer, or one GoTrue refuses). The Bearer is passed to GoTrue unchanged |
| `POST /session/mfa/enroll` | `Authorization: Bearer <access token>` | `{"enrolment_code"}` | **Administrators only, with a one-time code** (Phase 8, see "The administrator's second factor"): `200 {"factor_id","secret","uri","qr_svg"}`: a TOTP factor, not verified yet (`qr_svg` is the QR code as SVG markup: show it as an image, e.g. `<img src="data:image/svg+xml;utf-8,...">`, never as inline markup; it is `""` if GoTrue gave none, and `secret` and `uri` are always there). Nothing of it is logged. A user who is not an active administrator: `403 enrol_forbidden` (whatever the body: the web enrols nobody else). A missing, malformed, wrong, used, replaced, expired or another administrator's code, and an administrator who already has a registered authenticator: ONE answer, `403 enrol_code_invalid` (the same status and body for every reason); too many refused codes: `429 rate_limited` with `Retry-After` |
| `POST /session/mfa/verify` | `Authorization: Bearer <access token>` | `{"factor_id","code"}` | `200` the session body with `"aal":"aal2"` and a new cookie; `400 mfa_invalid_code` (a wrong or expired code); `400 validation_failed` (a `factor_id` that is not an id). **For an administrator** (Phase 8) only the factor the platform enrolled for them counts (any other id is `400 mfa_invalid_code`, and the login service is not asked), a factor still waiting for its first code needs its enrolment code to be live (`403 enrol_code_invalid` otherwise), and on success the platform, in one transaction, uses the code (the first time), marks the factor registered and writes the session's row (`platform.admin_sessions`, for the NEW token's `session_id`; a fresh code on the same session extends it). Anyone else: the plain pass-through of Phase 7, which writes no row and opens no admin route |
| `GET /session/me` | `Authorization: Bearer <access token>` | none | `200 {"admin","admin_mfa","admin_factor_id","aal"}`: what the shell reads after a sign-in to know which screen to show. `admin` is true for an ACTIVE administrator; `admin_mfa` is `"enrol"` (no registered authenticator: the only thing to do is enrol one with a code), `"verify"` (one is registered; this session has not been verified by the platform: ask for a code at `/session/mfa/verify` with `admin_factor_id`) or `"ok"` (`aal2` and the platform has the session's row), and `""` for anyone else; `admin_factor_id` is the registered factor (`""` in the `enrol` state and for anyone else); `aal` is the token's. `401 no_session` for no Bearer or one the platform cannot verify; `503 auth_unavailable` when the signing keys cannot be had |

The **session body** (every route that gives a session): `{"access_token","expires_in","aal","factors":[{"id","type","status"}]}`. `expires_in` is seconds; `aal` is `aal1` or `aal2` (read from the access token without verifying it: the platform verifies tokens elsewhere); `factors` lists the user's second factors (`status` `verified` or `unverified`) and is `[]` when there are none. **The refresh token is not in it.**

## The administrator's second factor (Phase 8)

Two holes of Phase 7 are closed in these routes (`Docs/phase-8-spec.md`, decisions 2 and 3; the admin side is in [`admin-api.md`](admin-api.md)).

- **The web enrols nobody but an administrator with a code.** Before, any signed-in user could enrol an authenticator, so whoever knew an administrator's password could enrol their own, reach `aal2` and be an administrator. Now `POST /session/mfa/enroll` refuses everyone who is not an ACTIVE administrator (`403 enrol_forbidden`) and asks an administrator for the one-time code another administrator (or `platform-migrate create-first-admin`, for the first one) gave them: 128 bits, shown once, kept only as a hash, valid `PLATFORM_ADMIN_ENROL_CODE_MINUTES`, single use. The code is **kept unused until the first verification of the factor it authorised succeeds**; that verification uses it, marks the factor registered and writes the session's row in one transaction. An administrator who already has a registered authenticator cannot enrol another (a new code from another administrator removes the old one first).
- **The platform counts only the sessions it verified itself.** An administrator's session counts only when `POST /session/mfa/verify` accepted the code of a factor the platform enrolled for them: it writes a row keyed by the `session_id` claim of the NEW token (a token refresh keeps the session id, so the same row). Every admin route needs `aal2` AND a live row, so a signed-out administrator's token is refused at once and so is the `aal2` token of an authenticator someone enrolled at the login service directly. `/session/logout` revokes the row before it asks GoTrue.

**The one refusal, and the attempt limit.** A missing, malformed, wrong, used, replaced, expired or another administrator's code, and an administrator who already has a registered authenticator, are the **same answer** (`403 enrol_code_invalid`: the same status, body and work for every reason; the hash is compared in constant time, against a value no code has when there is nothing to compare with). The refusals are counted against the administrator and against the address the connection came from: **`PLATFORM_ADMIN_ENROL_ATTEMPTS` (default 5) refusals within 15 minutes lock both for 15 minutes** (the lock does not stretch with the requests that meet it). While a key is locked every enrolment request of it is `429 rate_limited` with a `Retry-After` and the code is not even looked at, so a correct code is refused too and a lock tells an attacker nothing about a guess. A correct code starts the administrator's own count again; the address's keeps running. The count is in the memory of the process (several instances each count; a restart forgets), and the address is the client's as `PLATFORM_TRUSTED_PROXIES` lets the platform read it (Phase 8, B4: behind a proxy that names the proxy, the count per address is the real client's).

**What the shell reads.** After a sign-in, `GET /session/me` says which screen to show: `admin` false (the user app), `admin_mfa` `"enrol"` (the enrolment screen: enter the code, scan the QR, enter the first code), `"verify"` (a code, with `admin_factor_id` as the `factor_id`) or `"ok"` (the admin area). `POST /session/mfa/verify` for an administrator must be given `admin_factor_id`: the factors the login service lists in the session body can include ones the platform does not know.

## Errors

The one envelope of the platform, `{"error":{"code","message","request_id"}}` (`validation_failed` adds `details.field` and `details.why`, never the value). The messages are the platform's own words and never GoTrue's.

| Status | Code | When |
|---|---|---|
| 400 | `bad_request` | the body could not be read as one JSON object (including one over 64 KiB), or has an unknown member |
| 400 | `link_invalid` | the tokens of an invite or recovery link are no longer accepted |
| 400 | `mfa_invalid_code` | the one-time code is wrong, expired, or not a code |
| 400 | `validation_failed` | a field is missing or malformed (`details.field`, `details.why`) |
| 400 | `weak_password` | GoTrue will not take the new password |
| 401 | `invalid_credentials` | the address or the password is not right (one answer for every cause) |
| 401 | `no_session` | there is no session: no cookie or Bearer, or GoTrue no longer accepts it |
| 403 | `csrf_refused` | a cookie route failed one of the three walls |
| 403 | `enrol_forbidden` | the caller is not an active administrator, so the web does not enrol an authenticator for them |
| 403 | `enrol_code_invalid` | the enrolment code does not let the administrator enrol or finish enrolling: missing, wrong, used, replaced, expired, another administrator's, or they already have a registered authenticator (one answer for every reason) |
| 415 | `unsupported_media_type` | the body is not `application/json` |
| 429 | `rate_limited` | GoTrue asked the platform to slow down, too many enrolment codes were refused (`Retry-After`, see below), or one of the platform's own limits was reached: failed sign-ins per address and per account, recovery mails, second-factor codes per user, refreshes and the other routes per address ([`security-review.md`](security-review.md), section 4; `Retry-After` in whole seconds, the same answer for an account that exists and one that does not) |
| 500 | `internal_error` | anything not listed; the class is in the log under the request id, never sent |
| 503 | `auth_unavailable` | GoTrue could not be asked, failed, or answered something the platform does not know |

## What is never logged

No access or refresh token, no password, no one-time code, no enrolment code (or its hash), no cookie, no TOTP secret, URI or QR code, no address, and none of GoTrue's text. A failure is logged as the route, the step and one fixed word for its class (a refused enrolment code also names the administrator, so that someone guessing codes can be seen).

## Configuration

| Dial | Meaning here |
|---|---|
| `PLATFORM_GOTRUE_URL` | where GoTrue is: its root, `http://gotrue:9999` or a hosted project's `https://<ref>.supabase.co/auth/v1` (the route is appended as given). Required when the web app is served |
| `PLATFORM_PUBLIC_SUPABASE_ANON_KEY` | the public key sent to GoTrue as `apikey`; it is held by the service alone and is not given to the browser. Required when the web app is served |
| `PLATFORM_GOTRUE_SERVICE_KEY` | the service key for the admin invitation only (`internal/gotrue` `Invite`); not used by these routes |
| `PLATFORM_SESSION_MAX_DAYS` | the cookie's lifetime, 1 to 90 days, default 30 |
| `PLATFORM_ADMIN_SESSION_HOURS` | how long a session the platform verified for an administrator counts, 1 to 168 hours, default 12 (from the last verified code; the row is what every admin route asks for) |
| `PLATFORM_ADMIN_ENROL_CODE_MINUTES` | how long an enrolment code lasts, 1 to 1440 minutes, default 30 (read by the admin API and by `platform-migrate create-first-admin`) |
| `PLATFORM_ADMIN_ENROL_ATTEMPTS` | how many refused enrolment codes lock an administrator and an address for 15 minutes, 1 to 100, default 5 |
| `PLATFORM_PUBLIC_BASE_URL` | the public address: the origin an `Origin` header must carry, and where the recovery link ends |

The full list is in [`config-reference.md`](config-reference.md).
