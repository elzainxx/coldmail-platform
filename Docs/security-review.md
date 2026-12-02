# Security review of the public surfaces (Phase 8, chunk B4)

This is the review of everything a stranger, a customer or an administrator can reach over the network: the sign-in routes, the unsubscribe endpoint, the job API, the admin API, the web app's files and the HTTP server itself. It lists every public route, says what was looked at and what was found, and says what it did **not** look at. The review is held to the code by tests (`internal/securityreview`, the packages named below): a route the document does not list, a finding that names a test that does not exist, or a header that is missing from an answer fails a test, so the document cannot drift from the service.

How to read it: section 1 is the table of routes; section 2 is what was reviewed, area by area; section 3 is the findings (each one fixed, with the test that proves it, or accepted, with the reason and whose it is); section 4 is the rate limits and why the numbers are what they are; section 5 is the response headers; section 6 is the dependency and image scans; section 7 is what the review did not cover; section 8 is what the production edge (`deploy/Caddyfile`) must not duplicate.

**Scope.** The platform's own code and its own web app. The three modules are separate repositories: a finding in one of them is a finding for that repository (section 6 says where the scans of their code and images land). **Severity** is critical, high, medium, low or info. **Everything of medium severity or higher is fixed in code**, with one exception that is not a defect of this code: a setting of the sign-in service, which is the owner's (SR-16, marked OWNER ACTION).

## 1. The inventory of public routes

Every route the service answers, derived from the routers (`api.Routes`, `adminapi.Routes`, `session.Routes`, `endpoint.Routes`) and the three answers no router lists (the two probes, which answer every verb, and the web app, which answers GET and HEAD of every other path). A test (`TestInventory_EveryRouteOfEveryRouterIsInTheReviewAndNothingElseIs`) fails when a route is missing from this table, when a row names a route no router has, or when a row's caller, body cap, rate-limit class or header class differs from what the review says it is.

Columns. **Caller**: `anonymous` (nobody's credential), `user` (a bearer token of a signed-in user, verified), `admin` (a bearer token of an active administrator at the second factor with a live platform session), `cookie` (the session cookie, behind the three CSRF walls), `recipient` (the holder of an unsubscribe token). **Body**: the most the route reads of a request body; anything over is `413` or `400`, and a body is also bounded in time (**Timeout**: the window it has to arrive in, or for a stream the window of each page). **Rate limit**: the classes of section 4 that count the request, `+` meaning both apply (the request is refused when either bucket is empty); `none` for the probes and the app. **Headers**: `api` is the default set of section 5, `app` the web app's page and file set, `unsubscribe-page` the recipient's pages. **Logs**: what the request leaves in the log (the access log of `internal/httpapi` for every one: method, route pattern, status, duration, bytes, the platform's own user id when the request authenticated; never the path of an unsubscribe request, a query, a header, a body or an address).

| Route | Caller | Body | Timeout | Rate limit | Headers | Logs |
|---|---|---|---|---|---|---|
| `POST /v1/jobs` | user | 64 MiB | body 2 min | api_user+api_anon | api | access log with the user id |
| `GET /v1/jobs` | user | none | none | api_user+api_anon | api | access log with the user id |
| `GET /v1/jobs/{id}` | user | none | none | api_user+api_anon | api | access log with the user id |
| `POST /v1/jobs/{id}/preview` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/jobs/{id}/confirm` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/jobs/{id}/discard` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/jobs/{id}/reopen` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/jobs/{id}/cancel` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/jobs/{id}/pause` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/jobs/{id}/resume` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `GET /v1/jobs/{id}/events` | user | none | none | api_user+api_anon | api | access log with the user id |
| `GET /v1/jobs/{id}/results` | user | none | none | api_user+api_anon | api | access log with the user id |
| `GET /v1/jobs/{id}/results.csv` | user | none | page 1 min | api_user+api_anon | api | access log with the user id |
| `GET /v1/settings` | user | none | none | api_user+api_anon | api | access log with the user id |
| `PUT /v1/settings` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `GET /v1/me` | user | none | none | api_user+api_anon | api | access log with the user id |
| `GET /v1/balances` | user | none | none | api_user+api_anon | api | access log with the user id |
| `POST /v1/templates/check` | user | 8 MiB | body 2 min | api_user+api_anon | api | access log with the user id |
| `GET /v1/suppressions` | user | none | none | api_user+api_anon | api | access log with the user id |
| `POST /v1/suppressions` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/suppressions/remove` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/suppressions/import` | user | 64 MiB | body 2 min | api_user+api_anon | api | access log with the user id |
| `GET /v1/m3/accounts` | user | none | none | api_user+api_anon | api | access log with the user id |
| `POST /v1/m3/accounts` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/m3/accounts/bulk` | user | 1 MiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/m3/accounts/{id}/test` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `POST /v1/m3/accounts/{id}/remove` | user | 64 KiB | body 15 s | api_user+api_anon | api | access log with the user id |
| `GET /v1/admin/me` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/users` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/users` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/users/{id}` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/users/{id}/disable` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/users/{id}/enable` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/users/{id}/credits/grant` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/users/{id}/credits/adjust` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/users/{id}/ledger` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/users/{id}/m3/enable` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/users/{id}/m3/disable` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/m3/sync` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/unit-costs` | admin | none | none | admin+api_anon | api | access log with the user id |
| `PUT /v1/admin/unit-costs/{unit}` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/unit-costs/{unit}/history` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/audit` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/audit.csv` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/jobs` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/jobs/{id}` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/jobs/{id}/items` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/jobs/{id}/content` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/jobs/{id}/items/{ordinal}/message` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/jobs/{id}/cancel` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/jobs/{id}/pause` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/jobs/{id}/resume` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/impersonations` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/impersonations/current` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/impersonations/{id}/end` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/health` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/ops/stuck-jobs` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/{module}/accounts` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/{module}/accounts/{id}` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/{module}/accounts/{id}/events` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/modules/{module}/accounts/{id}/{verb}` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/m2/pools` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/modules/m2/pools/{id}/enabled` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/{module}/config` | admin | none | none | admin+api_anon | api | access log with the user id |
| `PUT /v1/admin/modules/{module}/config/{key}` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/m1/nodes` | admin | none | none | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/m1/nodes/{id}` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/modules/m1/nodes/{id}/{verb}` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `PUT /v1/admin/modules/m1/nodes/{id}/warmup-cap` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/m1/config` | admin | none | none | admin+api_anon | api | access log with the user id |
| `PUT /v1/admin/modules/m1/config/{key}` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/modules/m1/config/{key}/clear` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/modules/m1/audit` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/m3/break-glass` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/admins` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/admins` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/admins/{id}/enrolment-code` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/admins/{id}/deactivate` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/alerts/test` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `GET /v1/admin/switches` | admin | none | none | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/switches/{name}/engage` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /v1/admin/switches/{name}/release` | admin | 64 KiB | body 15 s | admin+api_anon | api | access log with the user id |
| `POST /session/login` | anonymous | 64 KiB | body 15 s, upstream 25 s | login_ip+login_account | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `POST /session/refresh` | cookie | 64 KiB | body 15 s, upstream 25 s | refresh_ip | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `POST /session/logout` | cookie | 64 KiB | body 15 s, upstream 25 s | session_ip | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `POST /session/forgot` | anonymous | 64 KiB | body 15 s, upstream 25 s | session_ip+forgot_account | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `POST /session/set-password` | anonymous | 64 KiB | body 15 s, upstream 25 s | session_ip | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `POST /session/password` | user | 64 KiB | body 15 s, upstream 25 s | session_ip | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `POST /session/mfa/enroll` | user | 64 KiB | body 15 s, upstream 25 s | session_ip | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `POST /session/mfa/verify` | user | 64 KiB | body 15 s, upstream 25 s | session_ip+mfa_user | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `GET /session/me` | user | none | none | session_ip | api | access log; warn lines name a wall or a reason, never a token, password, code or address |
| `GET /u/{token}` | recipient | none | none | unsubscribe_ip | unsubscribe-page | access log with the pattern `/u/[token]`; a 12-hex item tag on a write; never the token, address or owner |
| `POST /u/{token}` | recipient | 1 KiB | body 15 s | unsubscribe_ip | unsubscribe-page | access log with the pattern `/u/[token]`; a 12-hex item tag on a write; never the token, address or owner |
| `ANY /healthz` | anonymous | none | none | none | api | access log |
| `ANY /readyz` | anonymous | none | none | none | api | access log |
| `GET /` | anonymous | none | none | none | app | access log |

**How each column is held.** The test above checks every row against what the review says each column must be; the tests below hold the code to the same words, so a column cannot be right in the document and wrong in the service. It does not read the body caps out of the handlers (they are unexported constants); each cap has its own test.

| Column | Held by |
|---|---|
| the route list | `TestInventory_EveryRouteOfEveryRouterIsInTheReviewAndNothingElseIs`, `TestInventory_TheInstrumentGoesRedOnEveryKindOfDrift` |
| caller `user` | `TestRoutes_TheTableIsTheWholeSurfaceAndEveryRouteSitsBehindAuthentication` (internal/api: every route refuses a request with no token and reaches no store) |
| caller `admin` | `TestAuth_EveryRouteRefusesEveryCallerThatIsNotAnAdministratorWithASecondFactor`, `TestAuth_ASignedOutAdministratorsTokenIsRefusedOnEveryRouteAtOnce` (internal/adminapi: the whole route table, thirteen kinds of caller) |
| caller `cookie` | `TestCSRF_OnlyTheTwoCookieRoutesHaveTheWallsAndNoOtherRouteTakesTheCookie`, `TestCSRF_EachWallRefusesAloneAndAnyOneIsEnough` (internal/session) |
| caller `recipient` | `TestWrongTokensAreAllTheSame404PageOnGetAndPost`, `TestVerify_EverySingleBitFlipOfTheTextIsRefused` |
| body | `TestBody_TheCapsAre64MiBForACreateAnd64KiBEverywhereElse`, `TestBody_ADeclaredLengthOverTheCapIsRefusedBeforeAnythingIsRead`, `TestBody_UnknownMembersBadJSONAndTrailingDataAreRefusedAndReachNothing`, `TestBody_JSONOnlyCappedUnknownMembersRefusedAndTheControlPasses` (session) |
| rate limit | `TestLimits_EveryRouteIsBehindTheUserLimit`, `TestLimits_EveryAdminRouteIsBehindTheAdministratorLimit` (every route of the two APIs), the limit tests of internal/session (the ones named `Limits_...`), `TestRateLimit_AClientAddressIsHeldToItsBucketBeforeAnyWork` (unsubscribe), `TestInventory_EveryRateLimitClassIsUsedAndOnlyClassesAreNamed` |
| headers | `TestHeaders_EveryClassOfResponseCarriesEveryHeaderWithItsExactValue` (twenty-two classes of response, each header and its exact value, with and without HSTS) |

## 2. What was reviewed

Each part says what was read, what was tried, and the tests that hold it. Findings are numbered SR-nn and are in section 3.

### 2.1 Sign-in, refresh, sign-out and the second factor (`/session/*`)

- **One answer for every wrong sign-in.** A wrong password, an unknown address, an address not confirmed, a banned user and an address the sign-in service refuses are the same `401 invalid_credentials`, byte for byte but for the request id (`TestLogin_EveryWrongCredentialsCauseIsTheSame401AndNothingIsSet`). A recovery request is `202` whatever the sign-in service says about the address (`TestForgot_IsAlways202WhateverGoTrueSaysAboutTheAddressAndRealFailuresAreLogged`). A set-password link that no longer works and an enrolment code that is wrong, used, expired or another administrator's are one answer each. The sign-in service's own words never reach the browser (the canary in every session test).
- **Credential stuffing and guessing** had no limit of the platform's own (SR-02) and now have two: per client address and per account name, taken after the body is judged to be a sign-in, with the token given back when the sign-in worked or the sign-in service had no verdict, so only guesses are counted. The 429 for an account is the same for an account that exists and one that does not (`TestLimits_TheAccountLimitDoesNotRevealWhetherTheAccountExists`). Timing differences inside the sign-in service are not the platform's to remove (SR-15).
- **The cookie** is `__Host-coldmail_rt`: `HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/`, no `Domain` (`TestCookie_HasExactlyTheAttributesOfTheContractAndTheCheckerCanFail`); the access token is never in a cookie; the refresh token is never in a body.
- **CSRF**: the two cookie routes sit behind three independent walls (Origin, Sec-Fetch-Site, a custom header), each tested alone, and the limits are taken only after the walls, so a page of another site cannot spend a signed-in user's allowance by posting at their browser (`TestLimits_RefreshIsLimitedPerAddressAfterTheCSRFWallsSoAPageOfAnotherSiteSpendsNothing`). No preflight is ever answered (`TestCSRF_NoPreflightIsEverAnsweredAndAWrongVerbIsTheCatchAlls405`) and no `Access-Control-*` header is ever sent (SR-12).
- **Open redirects.** The service issues no redirect at all (`http.Redirect` is used nowhere; the one `Location` header is the relative `/v1/jobs/<id>` of a `201`), and the recovery mail's `redirect_to` is the configured public address, never a value the request carried.
- **Origin and Host behind a proxy.** The origin a request must come from is the scheme and host of `PLATFORM_PUBLIC_BASE_URL`, not the request's `Host`; only a service with no such dial falls back to the request's own host (a development setup), and production now refuses to start without the dial (SR-09). The unsubscribe and invitation links are built from the same dial, never from `Host`.
- **The second factor** is a six-digit code: guesses are limited per verified user as well as per address (SR-03). **Enrolment** needs a one-time code (Phase 8 A2) with its own attempt limit, which now counts the client and not the proxy (SR-01).

### 2.2 The unsubscribe endpoint (`/u/{token}`)

- **Token forging.** The token is the item's id and the first 24 bytes of an HMAC-SHA-256 over it under `PLATFORM_UNSUBSCRIBE_SECRET` (at least 32 bytes); it is compared in constant time (`TestVerify_UsesAConstantTimeComparison`), strictly decoded, and every single-bit change of a valid token is refused (`TestVerify_EverySingleBitFlipOfTheTextIsRefused`, `TestVerify_NonCanonicalTailDoesNotAlias`). 192 bits of MAC cannot be guessed.
- **Enumeration.** A token that is too short, in the wrong alphabet, wrongly signed, signed under another secret or signed for an item with no row is the same 404 page with the same status, headers and length (`TestWrongTokensAreAllTheSame404PageOnGetAndPost`); the MAC is computed before the store is asked anything. No page shows an address, a name, a user, a job or a count (`TestPagesAreStaticSelfContainedAndNameNobody`); the answer never says whether an address exists, because a caller who holds a valid token already holds the proof that it does.
- **Replay and semantics.** A GET changes nothing, so a link scanner or a preview unsubscribes nobody (`TestGet_ShowsTheConfirmPageAndChangesNothing`); a POST is idempotent (`TestPost_SuppressesOnceAndARepeatIsTheSameSuccessWithNoSecondRow`); the RFC 8058 one-click POST (`List-Unsubscribe=One-Click`) and the form's POST are one request (`TestPost_TheFormTheOneClickBodyAndAnyOtherBodyAreTheSameRequest`); the body is read to 1 KiB and ignored, so a body cannot name another address or user.
- **Rate limit.** Before any HMAC or database work, per recipient (SR-01: it was one bucket for everybody behind the proxy), with bounded memory and one shared overflow bucket (SR-10).
- **Logs** hold a 12-hex item tag and never the token, the address or the owner (`TestLogs_NeverHoldTheTokenTheAddressTheUserOrTheItem`, `TestAccessLog_TheTokenOfAnUnsubscribePathNeverReachesTheLogWhateverTookTheRequest`).

### 2.3 The job API (`/v1/*`): authorization, IDOR, mass assignment, overflow, uploads

- **Authorization on every object id.** Every route is behind one authentication middleware; the user a store call acts for is the verified principal and nothing else (`TestAuth_NothingInTheRequestNamesTheUserOfAStoreCall`); no path, query, header or body can name a user. A job, an account or a suppression of another user is the same `404` as one that does not exist (`TestErrors_AJobThatCannotExistIs404WithoutAskingTheStoreAndAnotherUsersJobIsTheSameAnswer`, `TestM3Accounts_TheClientIsBuiltForThePrincipalOnlyAndAnotherUsersAccountIsA404ThatTellsNothing`, `TestSuppressions_RemoveSaysOnlyWhetherYourOwnEntryWentAndNeverTellsAnotherUsersFromAbsent`, `TestResultsCSV_ABeforeTheFirstByteFailureIsTheEnvelopeAndOtherUsersJobsAreNotFound`), and every statement of the job store is scoped by the user id (the store's own tests and the harness's real-database tests).
- **Mass assignment.** A JSON body is decoded with unknown members refused at any depth, one value, nothing after it (`TestBody_UnknownMembersBadJSONAndTrailingDataAreRefusedAndReachNothing`); an unknown query parameter is a `400`, because a parameter that is ignored is a parameter a client believes in; `user_id` is refused as an unknown field wherever it is tried.
- **Numeric overflow.** Integers in a query are parsed to a range (`intParam`); a JSON number that is not an integer or does not fit the field's type does not decode; a credit grant is an integer of 1 to 2^53 (`money.MaxAmount`).
- **Content type.** A body is `application/json` or `text/csv` as the route says, else `415` (`TestBody_TheContentTypeIsEnforcedAndACharsetIsAccepted`).
- **Uploads.** A list is capped at 64 MiB and at `PLATFORM_JOB_MAX_ROWS` rows (a longer one is `413` and the rest of the body is not read), the body has a window to arrive in, a field is judged by its column count, and a CSV that has an unexpected shape names a line and never a cell. What none of that bounded was how many such lists are in memory at once (SR-07).
- **Impersonation** (Phase 7) is read-only, for the same administrator at the second factor, and every write path is refused in the store layer; reviewed in Phase 7 and not reopened.

### 2.4 The admin API (`/v1/admin/*`)

Every route needs an active administrator, the second factor in the token and a live platform session row for the token's session, judged on every request and again inside each store call's own transaction (`TestAuth_EveryRouteRefusesEveryCallerThatIsNotAnAdministratorWithASecondFactor`). The search for anything that bypasses them: the routes are registered by one function (`allRoutes`, one `Mount`), through one middleware; the web app's catch-all never answers a `/v1/` path (`IsPlatformPath`); no other package registers a `/v1/admin` pattern; the console's own break-glass and module routes are rows of the same table. Nothing was found. What was missing is rate limiting: a bucket per administrator after the checks, and a bucket per client address for every refused request, a user who is no administrator included (SR-06).

### 2.5 CSV: upload limits and injection on export

The upload limits are in 2.3. The two exports that exist (a job's `results.csv` and the audit log's `audit.csv`) are written through `internal/csvsafe` (a cell that starts with `=`, `+`, `-`, `@`, a tab or a carriage return gets one leading apostrophe; `TestRoundTrip_AwkwardValuesAreExactAndNoCellOpensAsAFormula`, `TestAuditCSV_HasTheColumnsAttachmentHeaderAndNeutralisesFormulas`), and a test now fails if any other file writes a CSV with `encoding/csv` (`TestCSV_NothingWritesACSVExceptThroughTheFormulaSafeWriter`).

### 2.6 SSRF: everything the platform fetches

Nothing the platform fetches is an address a user sends. The addresses are operator dials: the signing keys' JWKS address (https only), the sign-in service, the three modules (private network), the alert webhook (https, or http on a private address; never logged beyond its host). Every outbound client refuses redirects (`TestSSRF_EveryOutboundClientRefusesRedirectsAndNoCodeUsesTheDefaultClient`: nine files build an `http.Client`, every one names `CheckRedirect` or hands its client to `modclient`, which replaces it; none uses `http.DefaultClient` or a package-level `http.Get`). A user's template is rendered, never fetched, and a link in a message is the recipient's browser's business, not the server's.

### 2.7 SQL injection

Every statement is a constant with bind parameters. The places that build SQL from a string at run time are found by an AST scan of `internal/`, `cmd/` and `tests/` and listed with their reasons (`TestSQLBuild_EveryPlaceThatBuildsSQLAtRunTimeIsListedWithItsReason`): `internal/admin/auditlog.go` (only constant fragments, every value a numbered bind parameter), `internal/jobs/retention.go` (the format's only verb is the number of a bind parameter, filled with the literal 1 or 2) and two tools of the test harness that format a schema name from a closed pair. A new place fails the test until it is read and listed. The scan does not see SQL built through `strings.Builder` or `strings.Join` (the one such place, `auditQuery`, was read by hand).

### 2.8 The HTTP server

Timeouts and limits, as built: the header window `PLATFORM_READ_HEADER_TIMEOUT_SEC` (10 s), an idle timeout of 2 minutes and a header cap of 64 KiB (SR-08). There is deliberately no server-wide read or write timeout: net/http cancels a handler's request context when a read deadline runs out, which would end a long upload's work or a results download mid-way; instead every handler that reads a body sets its own window (create, import and the template check 2 minutes, everything else 15 seconds) and clears it when the body is in, and the results stream sets a window on each page it writes. The edge adds its own (Caddy: 10 s header, 2 min body, 2 min idle). A response that net/http itself writes before any handler runs (a request line it cannot parse, headers over the cap) is a plain 400 or 431 with the connection closed and no platform headers (SR-20).

### 2.9 Error hygiene

Every error is the one envelope with a fixed message per code; a store error is mapped in one function and anything unknown is a `500 internal_error` whose text goes to the log under the request id (`TestErrorEnvelope_PanicIs500AndTheDetailStaysInTheLog`); a module's own words are never echoed (a closed `module_failed` reason); no stack trace reaches a client. The only caller-chosen text in an answer is the name of an unknown JSON member when it is a plain identifier (SR-24).

### 2.10 The production posture

`PLATFORM_ENV=production` now refuses to start (exit status 2, naming the variable, never the value) when the rate limiter is off, the token issuer is unset, there is no key source, there is no public address, or no trusted proxy is named (SR-09; `TestProduction_RefusesEachSettingThatIsOnlyForABenchAndAcceptsTheCompleteEnvironment`). **Settings considered and not refused**, with the reason: a database connection without TLS (SR-25), an `http` sign-in address (a self-hosted GoTrue on the bundle's private network is a supported topology), the `debug` log level (nothing secret is logged at any level, below), an unset alert webhook (a decision of the owner: `OWNER-ACTIONS.md`), and the HSTS dial `off` (an operator whose TLS is ended by something that sends the header itself). The fault points are not a setting: they exist only in a binary built with a tag no recipe passes (`check-faultpoints`).

### 2.11 TLS

The platform speaks plain HTTP and expects a proxy that ends TLS in front (the bundle's Caddy). It cannot see whether a browser came over https, so it sends `Strict-Transport-Security` only when told (`PLATFORM_HSTS`, on by default in production) and never `preload`; the session cookie is `Secure`, so a plain-http page cannot hold a session at all.

### 2.12 Secrets in logs

Settled in B2 and cited here: every log attribute named like a secret is redacted at the logger (`TestLogger_TheNetReachesEveryWayAnAttributeCanBeAdded`), the access log writes the route pattern and never the path of an unsubscribe request (`TestAccessLog_TheTokenOfAnUnsubscribePathNeverReachesTheLogWhateverTookTheRequest`), and a canary scan drives every route and failure and reads the whole log (`TestLogScan_NoCanaryOfAnythingTheServiceIsToldReachesItsLog`; the session routes' own `TestSecrets_NothingSecretIsEverLoggedAcrossEveryRouteAndEveryFailure`). The rate limiter logs nothing about a client; its keys exist only in memory (an address as it is, an account name as a 128-bit HMAC under a key made at start).

## 3. Findings

Each row: id, severity, where, what, and the status: **FIXED** with the tests that prove it (a test named here that does not exist fails `TestFindings_EveryRowIsWellFormedEveryFixNamesATestThatExistsAndEveryAcceptanceHasItsReason`), or **ACCEPTED** with the reason and whose it is. A critical or high finding cannot be accepted; a medium one only as an owner action.

| Id | Severity | Where | What | Status |
|---|---|---|---|---|
| SR-01 | high | `internal/unsubscribe/endpoint`, `internal/session` (enrolment attempts), every per-address count | Behind the production proxy the address of every request was the proxy's. The unsubscribe limit (30 a minute) was therefore ONE bucket for every recipient in the world: one attacker could keep every recipient from unsubscribing, which for a sender is both a legal exposure and an abuse path, and the enrolment attempt limit counted the proxy as one address. | FIXED: internal/clientip reads `X-Forwarded-For` only from the proxies the operator names and only as far as the chain goes (`PLATFORM_TRUSTED_PROXIES`, required in production). `TestAddr_AnUntrustedPeerChoosesNothing`, `TestRateLimit_BehindATrustedProxyEveryRecipientHasTheirOwnBucketAndAForgedHeaderFromAnyoneElseChoosesNothing`, `TestLimits_AForgedForwardedForFromAnUntrustedPeerChoosesNoBucketAndATrustedProxyGivesEachClientItsOwn`, `TestClientKey_AForgedForwardedForFromAnUntrustedPeerDoesNotChangeTheBucketAndATrustedProxyGivesEachClientItsOwn` |
| SR-02 | high | `POST /session/login` | No limit of the platform's own: a password could be guessed as fast as the sign-in service answered, and that service counts the platform's one address, not the client's. | FIXED: a bucket per client address and one per account name (hashed in memory), taken before the sign-in service is asked; guesses only are counted. `TestLimits_LoginBitesAtNPlusOnePerAddressAndGoTrueIsNotAskedOnce`, `TestLimits_LoginPerAccountBitesAtNPlusOneFromAnyAddressAndLocksNoOtherAccount`, `TestLimits_TheAccountLimitDoesNotRevealWhetherTheAccountExists`, `TestLimits_SuccessAndAnOutageGiveTheTokensBackSoOnlyGuessesAreCounted` |
| SR-03 | medium | `POST /session/mfa/verify` | A six-digit code could be guessed at the rate the sign-in service allowed, from any number of addresses. | FIXED: a bucket per verified user, whatever address sends the guess, given back when the code was right. `TestLimits_ASecondFactorCodeIsLimitedPerVerifiedUserWhateverAddressItComesFrom` |
| SR-04 | medium | `POST /session/forgot` | A recovery mail could be requested without limit for any address: an inbox could be flooded and the sign-in service's mail quota spent by a stranger. | FIXED: per client address and per account name (its own bucket), the same answer for every name. `TestLimits_ForgotIsLimitedPerAddressAndPerAccountAndAnswersAlikeForAnyName` |
| SR-05 | medium | `POST /session/refresh` and the other `/session/` routes | No limit: the refresh, the password, the second-factor and the `me` routes could be called without bound from any address. | FIXED: per client address, after the CSRF walls so another site cannot spend a user's allowance. `TestLimits_RefreshIsLimitedPerAddressAfterTheCSRFWallsSoAPageOfAnotherSiteSpendsNothing`, `TestLimits_TheOtherSessionRoutesShareTheAddressAllowanceAndASwitchedOffLimiterRefusesNothing` |
| SR-06 | medium | `/v1/*` and `/v1/admin/*` | No limit per user or per administrator, and requests that authentication refused (forged or missing tokens, users probing the admin routes) were free. | FIXED: a bucket per verified user (per administrator after the second factor), and a bucket per client address for refusals, answered 429 instead of the 401 or 403; a signed-in user is never limited by refusals. `TestLimits_EveryRouteIsBehindTheUserLimit`, `TestLimits_RefusedRequestsAreCountedPerAddressAndTheOneOverTheLimitIsA429InsteadOfTheRefusal`, `TestLimits_EveryAdminRouteIsBehindTheAdministratorLimit`, `TestLimits_EveryKindOfRefusalIsCountedPerAddressAndTheOneOverTheLimitIsA429` |
| SR-07 | medium | `POST /v1/jobs`, `POST /v1/suppressions/import` | A list is held in memory while it arrives (up to 64 MiB, and the rows it becomes are several times that). Nothing bounded how many were in the process at once, so one customer, or one script gone wrong, could run the container out of memory for everybody. | FIXED: at most `PLATFORM_MAX_CONCURRENT_UPLOADS` (2) requests with a body of more than 1 MiB are read at once; the next is `429` with `Retry-After` and reads nothing. `TestUploads_TheNextBigUploadIsToldToWaitAndReadsNothingWhileTheSlotsAreFull`, `TestSecurityDials_TheUploadCapIsOneToSixtyFour` |
| SR-08 | medium | the HTTP server | No idle timeout (a connection that said nothing after its first request was held for ever) and net/http's 1 MiB header limit. | FIXED: an idle timeout of 2 minutes and a header cap of 64 KiB. `TestRun_AnIdleKeepAliveConnectionIsClosedAfterTheIdleTimeout`, `TestRun_AHeaderOverTheLimitIsRefusedBeforeAnyHandlerAndTheDefaultIsSet` |
| SR-09 | medium | `PLATFORM_ENV=production` | The service started in production with no token issuer (a token from any project sharing the key was believed), no key source, no public address (the CSRF origin then fell back to the request's own `Host`) or no trusted proxy, and with the limiter off. | FIXED: `config.Load` refuses each of the five in production, naming the variable. `TestProduction_RefusesEachSettingThatIsOnlyForABenchAndAcceptsTheCompleteEnvironment` |
| SR-10 | low | the unsubscribe limiter | Its memory bound was a least-recently-used table: a flood of 10,000 addresses made the limiter forget everybody else, who then started again with a full bucket. | FIXED: one limiter for the platform (internal/ratelimit): idle buckets are dropped only when they are full again (no loss), and a key with no room shares one overflow bucket; the table never grows past its bound. `TestRateLimit_MemoryIsBoundedAFloodOfAddressesCannotGrowTheTableAndSharesOneOverflowBucket`, `TestLimiter_MemoryIsBoundedUnderAFloodOfDistinctKeys`, `TestLimiter_AKeyThatHasNoRoomSharesOneOverflowBucketAndTheFloodCannotTakeMoreThanItsShare` |
| SR-11 | low | response headers | A JSON or CSV answer, an error and a redirect carried no security header; the unsubscribe pages had no `frame-ancestors` or `base-uri`; the app's `Permissions-Policy` named three features; nothing set the cross-origin policies. | FIXED: one middleware, outermost, sets the whole set on every answer and a handler may replace only what is right for its own kind of answer. `TestHeaders_EveryClassOfResponseCarriesEveryHeaderWithItsExactValue`, `TestHeaders_TheCheckerNamesEachMissingHeaderOfAHandlerWithoutTheMiddleware`, `TestEveryResponseCarriesTheFiveHeaders` |
| SR-12 | low | CORS | Nothing kept a route from setting `Access-Control-Allow-Origin` and opening the API to another site. | FIXED: the middleware removes every `Access-Control-*` header when an answer starts. `TestHeaders_NoResponseOfAnyClassSetsAnAccessControlHeader`, `TestMiddleware_NoCORSHeaderLeavesWhateverTheHandlerDoesAndTheControlSendsOne` |
| SR-13 | low | HSTS | Never sent by the service. | FIXED: sent on every answer when `PLATFORM_HSTS` is on (the default in production), never with `preload`. `TestHeaders_HSTSIsSentOnlyWhenTheOperatorSaysTLSIsInFront`, `TestSecurityDials_DefaultsAreTheDocumentedOnesAndHSTSFollowsTheEnvironment` |
| SR-14 | low | the app's Content-Security-Policy | `style-src` allows `'unsafe-inline'`. Scripts get nothing: no inline script, no eval, no hash, no nonce. | ACCEPTED: the sandboxed preview of a user's HTML is a srcdoc frame, which inherits the embedder's policy, and needs its own inline styles; a CSS injection can restyle a page but cannot run code, read a token or send anything (`connect-src 'self'`). The way out is to serve the preview from a route with its own policy (future work). Owner: the platform maintainer. |
| SR-15 | low | `POST /session/login` | Whether an address has an account may show in how long the sign-in service takes to answer. The platform gives one answer in one wording; the time is the sign-in service's. | ACCEPTED: not removable from here; the per-address and per-account limits bound how many probes anybody gets. Owner: the sign-in service (upstream). |
| SR-16 | medium | the sign-in service's own rate limits | The platform calls the sign-in service from its own address, so that service's per-address limits count the platform as one client: somebody who gets past the platform's limits often enough (a spread of addresses) can use up the allowance that every user's sign-in then shares. | ACCEPTED: OWNER ACTION, not a defect of this code: the limit lives in a service the platform does not run. Raise the sign-in, token-refresh, verify and recovery limits of the Supabase project (or `GOTRUE_RATE_LIMIT_*` of a self-hosted one) well above the sum of the platform's own limits for the expected number of customers (`OWNER-ACTIONS.md`). Owner: the owner. |
| SR-17 | low | `POST /session/login` | Somebody who knows an account name can keep that account from signing in for as long as they keep guessing at it (a lock-out by design of any per-account limit). | ACCEPTED: the bucket is small and refills at once, and a sign-in that works gives its token back, so the owner of the account is held up by guessers only while the guessing goes on at the limit; the other accounts of the address are unaffected. The alternative (no per-account limit) is SR-02. Owner: the platform maintainer. |
| SR-18 | low | every limiter | Counting is in the memory of one process: two instances each count (a limit is at worst that many times larger) and a restart forgets. | ACCEPTED: the limits stop floods and guessing, they do not meter; at the size of the limits the factor is not material, and a shared store would be a new dependency of every request. Owner: the platform maintainer. |
| SR-19 | low | per-address buckets | An IPv6 client counts as its /64 (one subscriber has at least one), so an attacker with many /64s has many buckets. | ACCEPTED: the per-account and per-user limits still bind a sign-in, a second factor and every authenticated route whatever address they come from. Owner: the platform maintainer. |
| SR-20 | low | answers written by net/http itself | A request line net/http cannot parse and headers over the cap are answered (400, 431) before any handler runs, with no platform headers and the connection closed. | ACCEPTED: there is no handler to set them, the answers are plain text with no content, and the edge sits in front. Owner: the platform maintainer. |
| SR-21 | low | unknown paths | A request for a path that is not a route (a 404) or a wrong verb (a 405) is not rate limited: it costs an access log line and a fixed JSON answer. | ACCEPTED: no state is touched and no work is done; the edge answers every path it does not list with its own 404 without asking the platform. Owner: the platform maintainer. |
| SR-22 | low | an ordinary user's access token | It is valid until it expires: a signed-out user's token still works for its remaining life (an administrator's does not: Phase 8 A3). | ACCEPTED: a bearer token is checked by its signature, not by a lookup, on purpose; the install guide recommends a 15-minute lifetime. Owner: the owner (the token lifetime is a setting of the sign-in service). |
| SR-23 | low | unsubscribe tokens | They do not expire and cannot be revoked one at a time (only all at once, by changing the secret). | ACCEPTED: a link in an old message must keep working (RFC 8058 senders expect months), and what a token can do is one thing: suppress one address for one sender. Owner: the platform maintainer. |
| SR-24 | info | `400` for an unknown JSON member | The answer names the member when it is a plain identifier of at most 40 characters, so a caller's own text comes back to them. | ACCEPTED: it is the caller's own text, identifier-shaped, and what a developer needs to see; nothing else a caller sent is ever reflected. Owner: the platform maintainer. |
| SR-25 | low | the database connection | A production service may connect with no TLS (`sslmode=disable`). | ACCEPTED: the bundle's default is `require`; a database on the bundle's private network may be reached without, and refusing it would make that topology impossible. Owner: the owner (the connection string is the owner's). |
| SR-26 | low | `/healthz` and `/readyz` | The service answers them to anyone who reaches its port, `/readyz` with the state of the database. | ACCEPTED: the port is on the private network; the edge answers `/readyz` with a 404 and publishes only the fixed liveness answer. Owner: the platform maintainer. |

## 4. The limits

Every limit is a token bucket in the memory of the process (`internal/ratelimit`): it holds as many tokens as its rate and refills evenly, a request takes one or is refused with `429 rate_limited`, a `Retry-After` in whole seconds and the standard envelope (no word about which limit, whose bucket or how many requests). Memory is bounded: a class holds at most 20,000 buckets; a bucket idle for as long as it takes to fill is dropped without loss; when the table is still full, a key with no bucket of its own shares one overflow bucket of ten times the size, so a flood of distinct keys can neither grow the table nor push out the buckets of the keys that already have one. The decisions are metrics (`coldmail_ratelimit_decisions_total`, `coldmail_ratelimit_keys`; closed label sets).

| Class | Counts | Key | Default | Dial |
|---|---|---|---|---|
| `login_ip` | failed sign-ins | client address | 10 a minute | `PLATFORM_RATE_LOGIN_PER_MINUTE_IP` |
| `login_account` | failed sign-ins | account name (HMAC in memory) | 5 a minute | `PLATFORM_RATE_LOGIN_PER_MINUTE_ACCOUNT` |
| `forgot_account` | recovery mails | account name (its own bucket) | the same number as `login_account` | `PLATFORM_RATE_LOGIN_PER_MINUTE_ACCOUNT` |
| `mfa_user` | second-factor codes | verified user | the same number as `login_account` | `PLATFORM_RATE_LOGIN_PER_MINUTE_ACCOUNT` |
| `refresh_ip` | `POST /session/refresh` | client address | 120 a minute | `PLATFORM_RATE_REFRESH_PER_MINUTE_IP` |
| `session_ip` | the other `/session/` routes | client address | 60 a minute | `PLATFORM_RATE_SESSION_PER_MINUTE_IP` |
| `api_user` | `/v1/` requests | verified user | 600 a minute | `PLATFORM_RATE_API_PER_MINUTE_USER` |
| `api_anon` | `/v1/` requests that authentication refused | client address | 30 a minute | `PLATFORM_RATE_API_ANON_PER_MINUTE_IP` |
| `admin` | `/v1/admin/` requests | administrator | 300 a minute | `PLATFORM_RATE_ADMIN_PER_MINUTE` |
| `unsubscribe_ip` | `/u/{token}` | client address | 30 a minute | `PLATFORM_UNSUBSCRIBE_RATE_PER_MIN` |

Why these numbers, for a few hundred hand-picked customers. A person signs in a handful of times a day and the web app refreshes silently once an access token ages, so ten failures a minute for an address (a whole office behind one address included, because successes give their tokens back) and five for an account are far above anything a real person does and far below what a guesser needs: at five a minute, a list of a million passwords takes about four and a half months per account. `api_user` is ten requests a second, which a user clicking through the console and polling a job's progress does not approach; it is there to stop a runaway script, not to meter. `api_anon` counts only refusals, so it never touches a signed-in user and still bounds a flood of forged tokens to thirty a minute per address. The upload cap (2) is sized to the container's memory (768 MiB): two lists of 64 MiB, several times that in rows, with room for the rest.

**Test stacks.** The browser suite and the load test sign in, poll and click from one address and one administrator far faster than any person does, so their stacks (`PLATFORM_ENV` is not `production` there) set these dials high or switch the limiter off with `PLATFORM_RATE_LIMIT_ENABLED=false`; the production bundle never does (the service refuses `false` there). A test of a limit builds its own limiter with small numbers.

**The client address** is the connection's own unless the peer is one of the proxies named in `PLATFORM_TRUSTED_PROXIES`: then it is the address the proxy wrote in `X-Forwarded-For`, read from the right and only as far as the chain of trusted proxies goes (SR-01). A header from any other peer is ignored, so nobody chooses their own bucket (`TestAddr_AnUntrustedPeerChoosesNothing`). Only `X-Forwarded-For` is read.

## 5. The response headers

One middleware (`internal/secheaders`), the outermost layer of the service's handler, sets the whole set on every answer before the handler runs; a handler may replace a value only where the replacement is right for its kind of answer. Exact values (a test holds each):

| Header | Value | Replaced by |
|---|---|---|
| `X-Content-Type-Options` | `nosniff` | nobody |
| `X-Frame-Options` | `DENY` | nobody |
| `Content-Security-Policy` | `default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'` (an API answer is never a page) | the web app's pages and files: `default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; font-src 'self'; connect-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'`; the unsubscribe pages: `default-src 'none'; form-action 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` | `no-referrer` on the web app (a page of it is opened from an invite or recovery link) and on the unsubscribe pages (the address is the token) |
| `Cross-Origin-Opener-Policy` | `same-origin` | nobody |
| `Cross-Origin-Resource-Policy` | `same-origin` | nobody |
| `Permissions-Policy` | `accelerometer=(), bluetooth=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), midi=(), payment=(), serial=(), usb=()` | nobody |
| `Cache-Control` | `no-store` (every API and session answer) | the web app: `public, max-age=31536000, immutable` for a hashed file under `/assets/`, `no-cache` for any other file; `index.html` and the fallback stay `no-store` |
| `Strict-Transport-Security` | `max-age=31536000; includeSubDomains`, only when `PLATFORM_HSTS` is on | nobody |
| `Access-Control-*` | never sent: removed from any answer that tries | nobody |

**The built app against the policy.** The policy was checked against the real build: `web/dist/index.html` holds one script, from this origin, no inline script, no event handler, no `javascript:` address and nothing loaded from another origin, and its stylesheet loads nothing from another origin (`internal/webapp/built_test.go`: read when `PLATFORM_WEB_DIR` names the build, which the `web` workflow does after the build; with the dial unset the test proves its checker on fixtures and says it read no build). The scripts get no inline allowance and no hash or nonce; **styles** get `'unsafe-inline'` for the one reason in SR-14. The Playwright suite is unaffected: it talks to the same service, same-origin, and the cross-origin policies concern only other origins.

## 6. Dependency and image scans

The workflow `.github/workflows/security.yml` (dispatch, a push to `main`, a `phase-*` tag and every Monday; read-only permissions; actions pinned by full commit SHA) has four jobs:

- **`govulncheck`**: `golang.org/x/vuln/cmd/govulncheck` at the pinned version `v1.10.0`, run on the platform and on every Go module of each module repository at the commit `tools/modules.lock` pins (fetched with `tools/fetch-modules.sh --lock`; the harness's own modules under `tests/` are not in any image and are left out), on the newest patch of the Go line `go.mod` names. It fails only on a vulnerability whose function the code can reach (govulncheck's own exit code) and prints its table. It fails if it found fewer than eight Go modules.
- **`npm-audit`**: `npm audit --omit=dev --audit-level=high` for `web/` and, through `scripts/security-npm-audit.sh`, for the Node worker packages of modules 2 and 3 at their pins. Those two packages declare no dependencies and have no lockfile (their no-database, no-key-store boundary is structural): the script says so and passes them; a package with dependencies and no lockfile would be red. The script has a selftest (`gates`).
- **`images`**: the platform's image (the root `Dockerfile`), module 1's control plane (built with the platform-supplied recipe `tests/harness/m1/Dockerfile`) and the control, worker and migration images of modules 2 and 3 are built from source with `--pull --no-cache` and scanned by a pinned Trivy (release 0.76.2, the archive's sha256 checked before it is unpacked) for HIGH and CRITICAL vulnerabilities that have a fix. A first pass without the allowlist writes every finding's id; the second pass is the gate.
- **`allowlist`**: every entry of `.trivyignore` must match a finding of the scan (an entry that matches nothing is a failure). The file's structure (a `# reason:` line right above each entry, a date that has not passed, no duplicate) is the gate `check-scan-allowlist` of the `gates` workflow, with a selftest; the allowlist is empty.

**None of these has run.** They could not be run where this was written (no network, no Docker): **the first runner run is the first scan.** What it finds is fixed (a Go dependency in `go.mod` and `go.sum`, an npm dependency in a lockfile, a base image digest in a Dockerfile and in the digest-pin list of `scripts/check-image-pins.sh`) or listed here with its reason; a finding in a module's code or image is a finding for that module's repository. Not scanned: the Ruby images of module 1's verifier nodes (they are not built here), a vulnerability no database knows, and one with no fix yet (the scan says `--ignore-unfixed`).

## 7. What this review did NOT cover

- **A penetration test.** Nothing was attacked with a tool. The review read the code, ran its tests and wrote new ones; it fuzzed nothing beyond the property tests that already exist.
- **The three modules' own HTTP surfaces and code.** They are separate repositories reached only from the platform over a private network; their findings are theirs. Only the platform's calls to them were reviewed (redirects refused, no user-supplied address).
- **The sign-in service** (Supabase Auth / GoTrue): its configuration (rate limits, password policy, mail templates, the site address and redirect allow-list), its timing and its handling of the second factor are the owner's (SR-15, SR-16).
- **The production edge**: Caddy's real behaviour, its TLS settings, DNS, the host firewall and the container network belong to the deployment bundle and its own gates; only what the platform sends and what the Caddyfile must not contradict (section 8) is covered.
- **Real browsers.** The policies are judged by their text and, in CI, by one Chromium (Playwright); no other browser was tried, and the sandboxed preview frame's behaviour in each is not known.
- **The web app's own code for DOM injection.** The built page was read for compliance with the policy; the app's components were not audited for cross-site scripting beyond the rule that a user's HTML is shown only in a sandboxed frame.
- **Load.** The limits are sized for a few hundred customers and were tested for what they decide, not under load (the load test is chunk B5).
- **The first dependency and image scans** (section 6): no finding is known yet.
- **Business-logic abuse** of credits, the ledger and the charge table, and **the database's own grants**: reviewed in Phases 1 and 2 and not reopened.
- **Message content**: what a customer puts in a template, the renderer's handling of it and what a mail provider does with it.
- **Operations**: the owner's accounts, deploy keys and secrets handling.
- **Side channels** beyond the ones named: the unsubscribe endpoint computes its MAC before it asks the store, and nothing finer than that was measured.

## 8. What the production edge must not duplicate

The platform now sends every header of section 5 on every answer it writes, so the edge (`deploy/Caddyfile`) needs to add nothing for the platform's answers. What it still does for itself: it answers some requests without asking the platform (the `404` for a path it does not list, `/readyz` and `/metrics`, the redirect from port 80), and those answers need their own headers. The rules:

- **Never set a header unconditionally that the platform sends with a stricter value.** `Referrer-Policy` and `Content-Security-Policy` must stay default-only (the `?` prefix in the Caddyfile): an unconditional `Referrer-Policy: strict-origin-when-cross-origin` would replace the unsubscribe page's `no-referrer`, and an unconditional policy would replace the app's. They are now never used for the platform's answers, only for the edge's own.
- **`Strict-Transport-Security`**: the platform sends `max-age=31536000; includeSubDomains` when `PLATFORM_HSTS` is on (the default in production). If the edge also sets it, the value must be exactly the same text, and it replaces the platform's (it must not be added as a second header). One owner is better: either the edge keeps it and the platform's dial is set `off`, or the edge drops it. Never `preload`.
- **`X-Content-Type-Options`**: the same value; harmless as it is.
- **Never `Access-Control-*`, `Cross-Origin-*`, `Permissions-Policy` or `Cache-Control` for the platform's answers** (the platform sets them; the bundle's Caddyfile sets none of them on the platform's answers and only a default-prefixed few on its own 404 answers).
- **`PLATFORM_TRUSTED_PROXIES` must name the edge's address** on the network between them (the bundle's `edge` network holds nothing but the edge and the platform, so its subnet is the right value). The edge must replace, not append to, a client-supplied `X-Forwarded-For` (Caddy does, unless its own `trusted_proxies` names a CDN in front of it).
- **Compression** (`encode`) is applied to JSON that carries an access token: the token is not reflected from the request, so the usual compression-oracle attack has nothing to work with; do not add any endpoint that reflects a request value into a response that holds a secret.

## 7. Advisories published after the build (a time-bound exception, not a finding of the code)

The image scan (`security.yml`) judges what is published today, so a head that was green on 2026-11-30 can be red on 2026-12-02 without a commit: that is why the workflow also runs every Monday. On 2026-12-02 it reported three HIGH advisories that have a fixed version, in the Alpine packages of the pinned base images, in all eight images it builds: CVE-2026-140044 (busybox and ssl_client, fixed in 1.37.0-r32) and CVE-2026-107494 and CVE-2026-124709 (openssl's libcrypto3 and libssl3, fixed in 3.5.10-r0 and 3.5.9-r2). The fix is a new digest of each base image (the platform's `Dockerfile`, the harness recipe of module 1, the three modules' Dockerfiles, and the pin list of `scripts/check-image-pins`), which is the release-day job that the go-live checklist already names (item 46: re-resolve every pinned digest on the day of the release). Until then `.trivyignore` lists the three with their reason and an end date, 2026-12-31: the rule of the scan (a decision somebody wrote down, a reason line, a date, and an entry that matches nothing is itself a failure), so the exception cannot outlive the advisories or the month. It is not a row of the table in section 3, because that table's rule is that a high finding of the code is fixed, never accepted; this one is a base-image package that the operator re-pins, and the scan turns red again on 2026-12-31 if nobody has.
