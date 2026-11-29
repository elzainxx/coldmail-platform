// The access sweep of the admin API (Phase 7, chunk C13; the exit criterion of decision 8 of Docs/phase-7-spec.md): EVERY route of the table of Docs/admin-api.md is called by each member of a cast, and each member
// gets the one answer its standing earns. No screen is driven: this is the API on the real stack (GoTrue, the platform, its database), the way a browser or a script would meet it.
//
//   1  the sweep covers the whole table: how many routes, how many requests, and what it does NOT check (printed; a sweep of nothing is red)
//   2  no token, and a token that is no token               every route 401 `unauthenticated`  (this is also the proof that each route EXISTS and stands behind the middleware: a typo would be a 404)
//   3  a plain user (user s) at aal1                        every route 403 `forbidden`        (and never `mfa_required`: a user who is no administrator learns nothing about MFA)
//   4  the disabled administrator, first at aal1, then at   every route 403 `forbidden`        ("whatever its token": a valid aal2 token of a disabled administrator is refused too). Since Phase 8 the
//      aal2 (a genuine token from the login service)                                     platform enrols nobody who is not an active administrator (`enrol_forbidden`, asserted), so the aal2 token is
//                                                                                        the one a person who knows the password makes at the login service directly (support/enrolment.ts)
//   5  the administrator with no factor, at aal1            every route 403 `mfa_required`
//   6  the administrator at aal2 (admin a)                  every route reaches its handler (anything but 401, 403 forbidden / mfa_required, 405 and 500), and the sweep changed nothing (but for the one write
//                                                           a body of {} is enough for, the test alert, which audits and sends a fresh alert)
//
// THE ROUTE TABLE IS A CONSTANT (support/admin-contract.ts) because the runner container mounts `web/` alone, so `Docs/admin-api.md` is not there; admin-contract.test.ts (vitest, the `web` workflow) reads the document
// and fails when the constant differs from it in either direction, and internal/adminapi/docs_test.go holds the document to the Go route table. Code == document == constant == this sweep.
//
// WHY THE AAL2 PASS IS SAFE. Every POST and PUT carries `{}` and every `{id}` is a uuid nobody has (every `{name}` of a switch is one that does not exist, so no switch can be thrown). Each write handler validates
// before it changes anything: a missing reason is `400 reason_required`, a missing field is `400 validation_failed` or `invalid_value`, a missing user, job, unit, account, node, dial or switch is `404 not_found`; the
// break-glass checks the freshness of the second factor, then the reason, then the typed confirmation, and asks module 3 for nothing until its audit row is written (which an empty body never reaches); the
// administrator management and module 1's routes need a reason before they write a row. The test does not take that on trust: it reads the audit log before and after, and the ONLY rows the sweep may have written are
// the `audit.export` row of `GET /v1/admin/audit.csv` (an export is an action), the `alert.test` row of `POST /v1/admin/alerts/test` (the one write that `{}` is a whole request for: no reason is asked, and the route
// audits first and then sends an alert of kind test) and an `impersonation.end` of a window another spec left to run out.
//
// No assertion message here carries a token, an address or a body: a failure names the method and the route's row of the table, the status and the platform's error code (a word of the API).
import { expect, test } from '@playwright/test'
import { admin, adminToken, errorCode, login } from './support/admin.ts'
import { ADMIN_ROUTES, expandRoutes } from './support/admin-contract.ts'
import { claimsOf, rowsAfterExceptExpiry } from './support/admin-flows.ts'
import { histogram, offenders, reachedHandler, refusedAs, sweep } from './support/admin-sweep.ts'
import { auditMark } from './support/audit.ts'
import { aal2AtTheLoginService, enrolWith, randomCode } from './support/enrolment.ts'
import { ready } from './support/users.ts'

/** The documented number of rows at the time of writing: the sweep's own floor (the contract file may grow, never shrink below it). */
const MIN_ROUTES = 55

const SWEEP = expandRoutes()

test.describe('the access sweep of the admin API', () => {
  test.describe.configure({ timeout: 180_000 })

  test('the sweep covers every route of the table, and says what it does not check', async () => {
    expect(ADMIN_ROUTES.length, 'the sweep has routes (a sweep of nothing is red)').toBeGreaterThanOrEqual(MIN_ROUTES)
    expect(SWEEP.length, 'the {module} rows are swept for module 2 and for module 3').toBeGreaterThan(ADMIN_ROUTES.length)
    const methods = new Set(SWEEP.map((r) => r.method))
    expect([...methods].sort(), 'the table has reads, creations and updates').toEqual(['GET', 'POST', 'PUT'])
    expect(new Set(SWEEP.map((r) => r.template)).size, 'every row of the table is swept').toBe(ADMIN_ROUTES.length)
    const notChecked = [
      'a route that is not in the table (the router\'s catch-all answers it, and the document is held to the Go route table by internal/adminapi/docs_test.go)',
      'HEAD and OPTIONS (the verbs the table does not list)',
      'any body but {} and any placeholder but one fixed id: what a handler DOES is the next spec\'s business (admin-actions-audit)',
      'module 1 under {module} (its rows have their own routes in the table, and the sweep calls them with {} only: what module 1 DOES with a move is the console specs\' business), and a switch that exists (the sweep names one that does not, so that it can never throw one)',
      'a token near its end, a token of another issuer and a token whose user was deleted (the verifier\'s own tests)',
    ]
    console.log(`access sweep: ${ADMIN_ROUTES.length} routes of the table, ${SWEEP.length} requests per credential (${[...methods].sort().join(', ')}); NOT checked: ${notChecked.join('; ')}`)
    test.info().annotations.push({ type: 'not-checked', description: notChecked.join(' | ') })
  })

  test('with no token and with a token that is no token, every route is 401 `unauthenticated` (and so every route exists, behind the middleware)', async ({ request }) => {
    const none = await sweep(request, SWEEP, null)
    expect(offenders(none, refusedAs(401, 'unauthenticated')), 'routes that did not answer 401 unauthenticated to a call with no token').toEqual([])
    const garbage = await sweep(request, SWEEP, 'not-a-token')
    expect(offenders(garbage, refusedAs(401, 'unauthenticated')), 'routes that did not answer 401 unauthenticated to a token that is no token').toEqual([])
    // CONTROL: the judge of the aal2 test ("the handler was reached") flags every one of these answers, so a route that stood open would be seen by it, and the sweep is not vacuous
    expect(offenders(none, reachedHandler), 'the control: every no-token answer is a refusal').toHaveLength(none.length)
    expect(none.length).toBe(SWEEP.length)
    console.log(`access sweep, no credential: ${histogram(none)}; garbage token: ${histogram(garbage)}`)
  })

  test('a plain user at aal1 (user s) is 403 `forbidden` on every route, and is never told about the second step', async ({ request }) => {
    const s = await ready(request, 's')
    expect(claimsOf(s.accessToken).aal, 'the plain user\'s session is aal1: the password alone').toBe('aal1')
    const hits = await sweep(request, SWEEP, s.accessToken)
    expect(offenders(hits, refusedAs(403, 'forbidden')), 'routes that did not answer 403 forbidden to a user who is no administrator').toEqual([])
    expect(hits.some((h) => h.code === 'mfa_required'), 'a user who is no administrator is never told that a second step is missing').toBe(false)
    // CONTROL: the same judge fails when the route answers a handler's word
    expect(offenders(hits, reachedHandler), 'the control: no route reached its handler for a plain user').toHaveLength(hits.length)
    console.log(`access sweep, plain user: ${histogram(hits)}`)
  })

  test('the disabled administrator is 403 `forbidden` on every route, at aal1 and with a valid aal2 token', async ({ request }) => {
    const d = admin('disabled')
    expect(d.active, 'the fixture says this administrator is the disabled one').toBe(false)
    // aal1 FIRST: GoTrue ends a user's other sessions below aal2 when a factor is verified (support/admin.ts), so the password-only session is used before the second step is taken
    const password = await login(request, 'disabled')
    expect(claimsOf(password.access_token).aal, 'a password alone is aal1').toBe('aal1')
    const first = await sweep(request, SWEEP, password.access_token)
    expect(offenders(first, refusedAs(403, 'forbidden')), 'routes that did not answer 403 forbidden to the disabled administrator at aal1').toEqual([])

    // Phase 8: the platform enrols nobody who is not an ACTIVE administrator, so the platform's own routes give the disabled administrator no second step...
    const refusedEnrolment = await enrolWith(request, password.access_token, { enrolment_code: randomCode() })
    expect(refusedEnrolment.status(), 'the platform does not enrol a disabled administrator').toBe(403)
    expect(await errorCode(refusedEnrolment), 'with the word of an enrolment the web does not do for this person').toBe('enrol_forbidden')
    // ...but a person who knows the password can still make a GENUINE aal2 token, at the login service directly: the platform must refuse it whatever it says. The login service takes ONE enrolment of a login at aal1
    // (a second is 403 insufficient_aal), and admin-monitor.spec.ts needs this very token too: this is the spec that enrols it (the first of the run), and the helper answers the kept factor every time after
    const second = (await aal2AtTheLoginService(request, 'disabled')).accessToken
    expect(claimsOf(second).aal, 'the token of the disabled administrator really is aal2 (the control of what follows)').toBe('aal2')
    const hits = await sweep(request, SWEEP, second)
    expect(offenders(hits, refusedAs(403, 'forbidden')), 'routes that did not answer 403 forbidden to the disabled administrator at aal2').toEqual([])
    console.log(`access sweep, disabled administrator: aal1 ${histogram(first)}; aal2 ${histogram(hits)}`)
  })

  test('the administrator who has no second step is 403 `mfa_required` on every route', async ({ request }) => {
    const n = admin('nomfa')
    expect(n.active, 'the fixture says this administrator is an active one').toBe(true)
    const session = await login(request, 'nomfa')
    expect(claimsOf(session.access_token).aal, 'a password alone is aal1').toBe('aal1')
    // VERIFIED factors only: an unverified factor gives no second step (since Phase 8 the enrol screen makes none before a code is accepted, and this administrator has no code)
    expect((session.factors ?? []).filter((f) => f.status === 'verified'), 'this administrator never has a verified second factor').toEqual([])
    const hits = await sweep(request, SWEEP, session.access_token)
    expect(offenders(hits, refusedAs(403, 'mfa_required')), 'routes that did not answer 403 mfa_required to an administrator at aal1').toEqual([])
    // CONTROL: it is a refusal of the SESSION and not of the person: the same administrator would be an administrator (the next test has one at aal2 reaching every handler)
    expect(offenders(hits, refusedAs(403, 'forbidden')), 'the control: the refusal says mfa_required, not forbidden').toHaveLength(hits.length)
    console.log(`access sweep, administrator without a second step: ${histogram(hits)}`)
  })

  test('the administrator at aal2 reaches the handler of every route, and the sweep changed nothing', async ({ request }) => {
    const a = admin('a')
    const token = await adminToken(request, 'a')
    expect(claimsOf(token).aal, 'the administrator\'s token is aal2').toBe('aal2')
    const mark = await auditMark(request)

    const hits = await sweep(request, SWEEP, token)
    expect(offenders(hits, reachedHandler), 'routes whose handler was not reached by an administrator at aal2 (401, 403 forbidden or mfa_required, 405 or 500)').toEqual([])
    // CONTROL: the judge of the refusal tests fails every one of these answers (nothing an administrator gets is a plain refusal), so the pass above is not the 401 sweep run twice
    expect(offenders(hits, refusedAs(401, 'unauthenticated')), 'the control: no answer is 401').toHaveLength(hits.length)

    const me = hits.find((h) => h.template === 'GET /v1/admin/me')
    expect(me?.status, 'GET /v1/admin/me answers the administrator').toBe(200)

    // the sweep changed nothing: the log holds the export's own row, the test alert's (when the route answered 200: an alert engine is there) and nothing else (module health reads, accounts reads, and every other `{}`
    // write refused before it did anything)
    const written = await rowsAfterExceptExpiry(request, mark)
    const exports = SWEEP.filter((r) => r.template === 'GET /v1/admin/audit.csv').length
    const alerts = hits.filter((h) => h.template === 'POST /v1/admin/alerts/test' && h.status === 200).length
    expect(SWEEP.filter((r) => r.template === 'POST /v1/admin/alerts/test'), 'the table has the test alert once').toHaveLength(1)
    expect(written.filter((r) => r.action !== 'audit.export' && r.action !== 'alert.test').map((r) => r.action), 'audit rows the sweep wrote beyond the export\'s and the test alert\'s: an empty body must write nothing').toEqual([])
    expect(written.filter((r) => r.action === 'audit.export'), 'the export is an action: one row for the one export').toHaveLength(exports)
    expect(written.filter((r) => r.action === 'alert.test'), 'the test alert audits first: one row when it was accepted, none when the process has no alert engine').toHaveLength(alerts)
    expect(written.every((r) => r.admin.id === a.id && r.admin.display_name === a.display_name), 'the rows name the administrator who called').toBe(true)
    console.log(`access sweep, administrator at aal2: ${histogram(hits)}; audit rows written by the sweep: ${written.length}`)
  })
})
