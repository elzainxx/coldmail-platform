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
| `POST /session/logout` | cookie + CSRF walls | none | `204`, the cookie cleared, the session revoked at GoTrue. It refreshes first (to hold an access token of the session), then asks GoTrue to end it (`scope=local`). With no cookie, a cookie GoTrue refuses, or a GoTrue that cannot be reached, it still clears the cookie and answers `204` (the last is logged, with no token in the line) |
| `POST /session/forgot` | none | `{"email"}` | `202` with no body **whatever GoTrue says about the address** (unknown, refused, rate limited, or down: the platform tells nothing about whether an address has an account; real failures are logged without the address). The mail's link ends at `PLATFORM_PUBLIC_BASE_URL` |
| `POST /session/set-password` | the link's tokens, in the body | `{"access_token","refresh_token","password"}` | `200` the session body and the cookie; `400 link_invalid`, `400 weak_password`. The app posts the tokens of an invite or recovery link once, after taking them out of the address bar: the password is set with that access token, then the refresh token is rotated. If the password was set but the rotation is refused the answer is `401 no_session` (sign in with the new password) |
| `POST /session/password` | `Authorization: Bearer <access token>` | `{"password"}` | `204`; `400 weak_password`; `401 no_session` (no Bearer, or one GoTrue refuses). The Bearer is passed to GoTrue unchanged |
| `POST /session/mfa/enroll` | `Authorization: Bearer <access token>` | none | `200 {"factor_id","secret","uri","qr_svg"}`: a TOTP factor, not verified yet (`qr_svg` is the QR code as SVG markup: show it as an image, e.g. `<img src="data:image/svg+xml;utf-8,...">`, never as inline markup; it is `""` if GoTrue gave none, and `secret` and `uri` are always there). Nothing of it is logged |
| `POST /session/mfa/verify` | `Authorization: Bearer <access token>` | `{"factor_id","code"}` | `200` the session body with `"aal":"aal2"` and a new cookie; `400 mfa_invalid_code` (a wrong or expired code); `400 validation_failed` (a `factor_id` that is not an id) |

The **session body** (every route that gives a session): `{"access_token","expires_in","aal","factors":[{"id","type","status"}]}`. `expires_in` is seconds; `aal` is `aal1` or `aal2` (read from the access token without verifying it: the platform verifies tokens elsewhere); `factors` lists the user's second factors (`status` `verified` or `unverified`) and is `[]` when there are none. **The refresh token is not in it.**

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
| 415 | `unsupported_media_type` | the body is not `application/json` |
| 429 | `rate_limited` | GoTrue asked the platform to slow down |
| 500 | `internal_error` | anything not listed; the class is in the log under the request id, never sent |
| 503 | `auth_unavailable` | GoTrue could not be asked, failed, or answered something the platform does not know |

## What is never logged

No access or refresh token, no password, no one-time code, no cookie, no TOTP secret, URI or QR code, no address, and none of GoTrue's text. A failure is logged as the route, the step and one fixed word for its class.

## Configuration

| Dial | Meaning here |
|---|---|
| `PLATFORM_GOTRUE_URL` | where GoTrue is: its root, `http://gotrue:9999` or a hosted project's `https://<ref>.supabase.co/auth/v1` (the route is appended as given). Required when the web app is served |
| `PLATFORM_PUBLIC_SUPABASE_ANON_KEY` | the public key sent to GoTrue as `apikey`; it is held by the service alone and is not given to the browser. Required when the web app is served |
| `PLATFORM_GOTRUE_SERVICE_KEY` | the service key for the admin invitation only (`internal/gotrue` `Invite`); not used by these routes |
| `PLATFORM_SESSION_MAX_DAYS` | the cookie's lifetime, 1 to 90 days, default 30 |
| `PLATFORM_PUBLIC_BASE_URL` | the public address: the origin an `Origin` header must carry, and where the recovery link ends |

The full list is in [`config-reference.md`](config-reference.md).
