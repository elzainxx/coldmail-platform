// The enrolment of an administrator's second factor, and the platform's own record of admin sessions (Phase 8, chunks A2 and A3; Docs/session-api.md, Docs/admin-api.md "Administrators and their enrolment",
// Docs/phase-8-spec.md decisions 2 and 3). The two holes Phase 7 left: whoever knew an administrator's PASSWORD could enrol an authenticator of their own at the login service and be an administrator, and a
// signed-out administrator's token worked until it expired. Everything here is the real stack: a real GoTrue with TOTP, the platform, its database, and a browser for the screens.
//
// THE PROOFS, each with its paired control (the control is named where it is):
//   1  a password alone enrols nothing       (API) an administrator with a password and no code is refused with ONE answer for a missing, an empty, a wrong and a malformed code, `GET /session/me` says
//                                            "enrol", and EVERY route of the admin table refuses its aal1 token with `mfa_required` and writes nothing. Control: the judge flags all of those answers, and an
//                                            administrator whose session the platform holds is answered by the same route
//   2  ... and the screen says so            (UI) the same person is shown the first step of the enrol screen and the one neutral sentence for each wrong code (in two spellings): no picture, no key, no admin area
//   3  a non-administrator is never enrolled `enrol_forbidden` whatever the body, for a plain user and for a disabled administrator, who also have no factor made. Control: an administrator gets the OTHER word
//   4  every refusal of a code is one answer a code made for another administrator, an expired code, a missing and a used one are refused with the very status, word, sentence and details of a wrong one. Control: the word
//                                            for a non-administrator differs; the administrator's own live code enrols, its first verification gives a session the platform holds, and then the code is a used one
//   5  a correct code enrols, in the browser the picture and the key come only after the code; a wrong first code is refused; the right one opens the area and uses the code up (the next sign in is a code screen, and
//                                            the same code is refused as used). Axe on the screen with the picture
//   6  the attacker's path                   with the password alone, an authenticator is enrolled at the login service DIRECTLY and a genuine aal2 token is obtained; every admin route still refuses it with
//                                            `mfa_required`, the platform's own verify route will not take that factor, and nothing was written. Control: the token is aal2 (read from its claims), and the same route answers an administrator
//   7  sign out is immediate                 an administrator signs in with a real second factor, the access token of the page is copied from the network, the person signs out through the screen, and the same token is
//                                            refused at once. Control: it worked a moment before
//   8  a second tab                          the next admin call of a second tab, after the first signed out, shows the sign-in screen and no spinner. Control: the tab worked before
//   9  the console's administrator management (serial, two browser windows): add an existing user (the code is shown ONCE in one read-only box with its end time and a Copy button, and is gone when the box is
//                                            closed: not in the page, the address, the title or a storage), the new administrator enrols with it in a second window and reaches the console, a new code removes their
//                                            authenticator and ends their sessions (their next call is refused and they must enrol again with the new code), a deactivation makes their next call fail, and the audit log shows the three actions under
//                                            the acting administrator with no code in it
//
// WHAT THIS DOES NOT CHECK (the stage prints it too): the lock after PLATFORM_ADMIN_ENROL_ATTEMPTS refused codes (the stack sets the dial to 100 because every request here comes from one address; the lock is the unit and harness
// tests'), the expiry of a code by the clock while a person waits (the expired code is made expired at the stage; the clock itself is the database's), and a real person's phone (the authenticator is this file's own TOTP).
//
// THE CODES ARE CREDENTIALS OF THE RUN. They are never in an assertion message, a log line or a picture: this file takes none (the pages with a code on them are not photographed) and keeps its traces off (a code typed
// into a page would be in the trace of a failed test); the stage reads every log and the run's own output for the codes it minted.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { admin, adminToken, errorCode, finishEnrolment, rememberSecret, sessionMe, signInAs, typeEnrolmentCode, verifyMfa } from './support/admin.ts'
import { expandRoutes } from './support/admin-contract.ts'
import { claimsOf, rowsAfterExceptExpiry } from './support/admin-flows.ts'
import { offenders, reachedHandler, refusedAs, sweep } from './support/admin-sweep.ts'
import { adminNav, codeField, openAdminArea, openPage, secondStepShown, track, wrongCode, type OpenPage } from './support/admin-users-ui.ts'
import { auditMark, auditRows, expectAudit } from './support/audit.ts'
import { expectNoA11yViolations } from './support/axe.ts'
import { fillSignIn, pageHolds } from './support/cross-ui.ts'
import { aal2AtTheLoginService, enrolWith, passwordOnly, randomCode, refusalOf, shownForm } from './support/enrolment.ts'
import { h1, signIn, signOut } from './support/flows-ui.ts'
import { freshCode, normalizeSecret } from './support/totp.ts'
import { appUrl } from './support/env.ts'
import { ready, user } from './support/users.ts'

// no trace, no picture of a failure and no video: a code typed into or shown on a page must not be written to the artifacts
test.use({ trace: 'off', screenshot: 'off', video: 'off' })

const SWEEP = expandRoutes()
const RUN = Date.now().toString(36)
const bearer = (token: string): Record<string, string> => ({ Authorization: `Bearer ${token}` })
const alertWith = (page: Page, text: string) => page.getByRole('alert').filter({ hasText: text })
const enrolmentCodeField = (page: Page) => page.getByLabel(t('auth.mfa.enroll.code.label'), { exact: true })

/** The code as the platform keeps it: lower case, no groups (what a code is compared as). */
const canonical = (code: string): string => code.replace(/[\s-]/g, '').toLowerCase()

/** Is any spelling of the code (the platform's, with groups and upper case, or the canonical one) in the document of the page, its attributes or the value of a field? A boolean, never the text. */
async function pageHoldsCode(page: Page, code: string): Promise<boolean> {
  return (await pageHolds(page, canonical(code), true)) || (await pageHolds(page, shownForm(canonical(code)), true))
}

/** Is the code in the address, the title or either storage of the page? A boolean, never the text. */
async function elsewhereHoldsCode(page: Page, code: string): Promise<boolean> {
  return await page.evaluate(
    ({ a, b }) => {
      const where = [location.href, document.title, JSON.stringify({ ...localStorage }), JSON.stringify({ ...sessionStorage })].join('\n')
      return where.includes(a) || where.includes(b)
    },
    { a: canonical(code), b: shownForm(canonical(code)) },
  )
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 1 to 4: what the platform's own routes say
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('a password alone is nothing', () => {
  test('an administrator with a password and no code is refused with ONE answer, is told "enrol" by the platform, and every admin route refuses its aal1 token and writes nothing', async ({ request }) => {
    test.setTimeout(240_000)
    const att = admin('att')
    expect(att.code, 'the fixture says this administrator has a password and no code at all').toBe('none')
    const token = await passwordOnly(request, 'att')
    expect(claimsOf(token).aal, 'a password alone is aal1').toBe('aal1')

    const me = await sessionMe(request, token, 'the administrator with a password only')
    expect(me.admin, 'the platform knows them as an active administrator').toBe(true)
    expect(me.admin_mfa, 'and says the only thing they can do is enrol, which needs a code').toBe('enrol')
    expect(me.admin_factor_id, 'there is no factor of the platform\'s to name').toBe('')

    // a missing, an empty, a wrong and a malformed code, and the spelling the platform shows: one answer
    const bodies: Array<[string, Record<string, unknown>]> = [
      ['no code', {}],
      ['an empty code', { enrolment_code: '' }],
      ['a code that is nobody\'s', { enrolment_code: randomCode() }],
      ['the platform\'s spelling of a code that is nobody\'s', { enrolment_code: shownForm(randomCode()) }],
      ['a malformed code', { enrolment_code: 'this is not a code at all' }],
    ]
    const refusals = []
    for (const [what, body] of bodies) refusals.push({ what, refusal: await refusalOf(await enrolWith(request, token, body)) })
    const first = refusals[0]!.refusal
    expect(first.status, 'the status of the refusal').toBe(403)
    expect(first.code, 'its word').toBe('enrol_code_invalid')
    for (const r of refusals) expect(r.refusal, `${r.what} is refused exactly like no code at all`).toEqual(first)
    // nothing was made: the platform still says "enrol", and still names no factor
    const after = await sessionMe(request, token, 'the administrator with a password only')
    expect(after.admin_mfa).toBe('enrol')
    expect(after.admin_factor_id).toBe('')

    // every route of the table refuses the aal1 token, with the word of the missing second step, and the log is as it was
    const mark = await auditMark(request)
    const hits = await sweep(request, SWEEP, token)
    expect(hits.length, 'the sweep called every request of the table').toBe(SWEEP.length)
    expect(offenders(hits, refusedAs(403, 'mfa_required')), 'routes that did not refuse an aal1 token of an administrator with `mfa_required`').toEqual([])
    // CONTROL: the judge of "a route was reached" flags every one of these answers, so a route that stood open would have been seen, and the sweep is not vacuous
    expect(offenders(hits, reachedHandler), 'the control: no route reached its handler').toHaveLength(hits.length)
    expect(await rowsAfterExceptExpiry(request, mark), 'a sweep of refused requests writes nothing').toEqual([])
    // CONTROL: an administrator whose session the platform holds is answered by the very route that refused this token
    const bToken = await adminToken(request, 'b')
    const control = await request.get('/v1/admin/me', { headers: bearer(bToken) })
    expect(control.status(), 'the same route answers an administrator the platform verified').toBe(200)
    const refused = await request.get('/v1/admin/me', { headers: bearer(token) })
    expect(refused.status()).toBe(403)
    expect(await errorCode(refused)).toBe('mfa_required')
  })

  test('in the browser the same person is shown the first step of the enrol screen: each wrong code (in either spelling) is the one neutral sentence, and there is no picture, no key and nothing of the admin area', async ({ page }) => {
    test.setTimeout(150_000)
    const net = track(page)
    await signInAs(page, 'att')
    await page.goto('/admin/users')
    expect(await secondStepShown(page), 'an administrator the platform has no registered authenticator for is shown the enrol screen').toBe('enrol')
    await expect(enrolmentCodeField(page)).toBeVisible()
    for (const typed of [randomCode(), shownForm(randomCode())]) {
      await enrolmentCodeField(page).fill(typed)
      await page.getByRole('button', { name: t('auth.mfa.enroll.code.submit'), exact: true }).click()
      await expect(alertWith(page, t('auth.error.enrol_code_invalid'))).toBeVisible()
      await expect(enrolmentCodeField(page), 'a refused code is not kept in the field').toHaveValue('')
      await expect(page.getByRole('img', { name: t('auth.mfa.enroll.qrAlt'), exact: true }), 'no picture after a refused code').toHaveCount(0)
      await expect(page.getByTestId('mfa-secret'), 'no key after a refused code').toHaveCount(0)
      await expect(adminNav(page)).toHaveCount(0)
    }
    expect(net.requests('POST', /\/session\/mfa\/enroll$/), 'both well-formed codes were sent').toBe(2)
    expect(net.adminAnswers().filter((a) => a.path !== '/v1/admin/me' && a.status === 200), 'no admin answer was a 200').toEqual([])
    // the sentence does not say which part was wrong
    const sentence = t('auth.error.enrol_code_invalid').toLowerCase()
    for (const word of ['expired', 'used', 'wrong', 'incorrect', 'another administrator\'s', 'attempt']) expect(sentence.includes(word), `the sentence does not say "${word}"`).toBe(false)
  })
})

test.describe('the web enrols nobody who is not an active administrator', () => {
  test('a plain user and a disabled administrator are told `enrol_forbidden` whatever the body, and no factor is made for them; an administrator gets the other word (control)', async ({ request }) => {
    test.setTimeout(150_000)
    const plain = await ready(request, 's')
    const disabledToken = await passwordOnly(request, 'disabled')
    for (const [who, token] of [
      ['the plain user', plain.accessToken],
      ['the disabled administrator', disabledToken],
    ] as const) {
      for (const body of [{}, { enrolment_code: randomCode() }, { enrolment_code: shownForm(randomCode()) }]) {
        const refusal = await refusalOf(await enrolWith(request, token, body))
        expect(refusal.status, `${who}: the status`).toBe(403)
        expect(refusal.code, `${who}: the word`).toBe('enrol_forbidden')
      }
      const me = await sessionMe(request, token, who)
      expect(me.admin, `${who}: not an administrator, for the platform`).toBe(false)
      expect(me.admin_mfa, `${who}: nothing of a second step`).toBe('')
      expect(me.admin_factor_id).toBe('')
    }
    // no authenticator was made at the login service for either (the platform refused before it asked)
    const signedIn = await request.post('/session/login', { data: { email: user('s').email, password: user('s').password } })
    expect(signedIn.status()).toBe(200)
    const factors = ((await signedIn.json()) as { factors?: Array<{ type: string }> }).factors ?? []
    expect(factors.filter((f) => f.type === 'totp'), 'no authenticator was made for the plain user').toEqual([])
    // CONTROL: an administrator with no code is refused with the OTHER word, so the platform tells the two apart, and the comparison above could have failed
    const control = await refusalOf(await enrolWith(request, await passwordOnly(request, 'att'), { enrolment_code: randomCode() }))
    expect(control.code).toBe('enrol_code_invalid')
    expect(control.code).not.toBe('enrol_forbidden')
  })
})

test.describe('a code does one thing, and every way it fails is one answer', () => {
  test('a code made for another administrator, an expired code and a missing one are refused exactly like a wrong one; the right code enrols, its first verification gives a session the platform holds, and then the code is used up', async ({ request }) => {
    test.setTimeout(300_000)
    const c1 = admin('c1')
    const c2 = admin('c2')
    const late = admin('late')
    expect(c1.code).toBe('live')
    expect(c2.code).toBe('live')
    expect(late.code, 'the fixture says this administrator\'s code expired before the run began').toBe('expired')

    const wrong = await refusalOf(await enrolWith(request, await passwordOnly(request, 'att'), { enrolment_code: randomCode() }))
    expect(wrong.status).toBe(403)
    expect(wrong.code).toBe('enrol_code_invalid')

    const c2Token = await passwordOnly(request, 'c2')
    const foreign = await refusalOf(await enrolWith(request, c2Token, { enrolment_code: c1.enrolment_code }))
    const expired = await refusalOf(await enrolWith(request, await passwordOnly(request, 'late'), { enrolment_code: late.enrolment_code }))
    const missing = await refusalOf(await enrolWith(request, c2Token, {}))
    expect(foreign, 'a code made for administrator B is refused for administrator A exactly like a wrong one').toEqual(wrong)
    expect(expired, 'an expired code is refused exactly like a wrong one: the same status, word, sentence and details').toEqual(wrong)
    expect(missing, 'a missing code is refused exactly like a wrong one').toEqual(wrong)
    // CONTROL: the comparison can fail: a non-administrator's refusal is another word
    const other = await refusalOf(await enrolWith(request, (await ready(request, 's')).accessToken, {}))
    expect(other).not.toEqual(wrong)

    // the refusals changed nothing: c2's OWN code enrols now, and c1's code was not spent by being tried for c2 (the next test uses it)
    const made = await enrolWith(request, c2Token, { enrolment_code: c2.enrolment_code })
    expect(made.status(), 'its own code enrols').toBe(200)
    const factor = (await made.json()) as { factor_id?: string; secret?: string; uri?: string; qr_svg?: string }
    expect(typeof factor.factor_id === 'string' && typeof factor.secret === 'string' && typeof factor.uri === 'string', 'the answer holds a factor, its secret and its address').toBe(true)
    // the enrolment alone does not use the code up: a second enrolment with it (a person who lost the page) is accepted until the first code is verified
    const again = await enrolWith(request, c2Token, { enrolment_code: c2.enrolment_code })
    expect(again.status(), 'the code is kept unused until the first verification succeeds').toBe(200)
    const second = (await again.json()) as { factor_id?: string; secret?: string }
    rememberSecret('c2', second.secret ?? '')
    const aal2 = await verifyMfa(request, c2Token, second.factor_id ?? '', await freshCode(second.secret ?? ''), 'c2')
    expect(claimsOf(aal2).aal, 'the first verification gives an aal2 token').toBe('aal2')
    const me = await sessionMe(request, aal2, 'c2 after its first code')
    expect(me.admin_mfa, 'and a session the platform holds').toBe('ok')
    const area = await request.get('/v1/admin/me', { headers: bearer(aal2) })
    expect(area.status(), 'so the admin routes answer').toBe(200)
    // the code is used up: from a new password session it is refused exactly like a wrong one
    const used = await refusalOf(await enrolWith(request, await passwordOnly(request, 'c2'), { enrolment_code: c2.enrolment_code }))
    expect(used, 'a used code is refused exactly like a wrong one').toEqual(wrong)
  })

  test('through the screen: the picture and the key come only after the code, a wrong first code is refused, the right one opens the area and uses the code up', async ({ browser, request }) => {
    test.setTimeout(300_000)
    const c1 = admin('c1')
    const w = await openPage(browser)
    try {
      const p = w.page
      const net = track(p)
      await signInAs(p, c1)
      await p.goto('/admin/users')
      expect(await secondStepShown(p), 'the platform has no authenticator of theirs: the enrol screen').toBe('enrol')
      await expect(p.getByRole('img', { name: t('auth.mfa.enroll.qrAlt'), exact: true })).toHaveCount(0)
      // a code that is nobody's: refused, still no picture (the control of the picture that follows the right code)
      await typeEnrolmentCode(p, randomCode())
      await expect(alertWith(p, t('auth.error.enrol_code_invalid'))).toBeVisible()
      await expect(p.getByRole('img', { name: t('auth.mfa.enroll.qrAlt'), exact: true })).toHaveCount(0)
      // the right code, as the platform writes it (upper case, in groups): accepted
      await typeEnrolmentCode(p, shownForm(c1.enrolment_code))
      const picture = p.getByRole('img', { name: t('auth.mfa.enroll.qrAlt'), exact: true })
      await expect(picture).toBeVisible()
      expect(await picture.evaluate((img) => (img as HTMLImageElement).complete && (img.getAttribute('src') ?? '').startsWith('data:image/svg+xml')), 'the picture is an image of the platform\'s SVG that the browser loaded').toBe(true)
      const secret = normalizeSecret(await p.getByTestId('mfa-secret').innerText())
      expect(/^[A-Z2-7]{16,}$/.test(secret), 'the key shown as text is base32 of a usable length').toBe(true)
      await expect(codeField(p), 'one field for the first code').toBeVisible()
      await expectNoA11yViolations(p)
      // the first code: a wrong one is refused and the screen stays where it was
      await codeField(p).fill(wrongCode(secret))
      await p.getByRole('button', { name: t('auth.mfa.enroll.submit'), exact: true }).click()
      await expect(alertWith(p, t('auth.error.mfa_invalid_code'))).toBeVisible()
      await expect(picture, 'a wrong first code leaves the picture where it was').toBeVisible()
      await expect(adminNav(p)).toHaveCount(0)
      // the right one registers the authenticator and opens the area
      await finishEnrolment(p, 'c1')
      await expect(h1(p, t('admin.users.title'))).toBeVisible()
      await expect(adminNav(p)).toBeVisible()
      expect(net.adminAnswers().some((a) => a.path === '/v1/admin/users' && a.status === 200), 'the users list was answered once the second step was done').toBe(true)
      // the code is used up: another password session is refused with it exactly like a wrong one, and the next sign in asks for a code, not for an enrolment
      const used = await refusalOf(await enrolWith(request, await passwordOnly(request, 'c1'), { enrolment_code: c1.enrolment_code }))
      expect(used.status).toBe(403)
      expect(used.code).toBe('enrol_code_invalid')
      await signOut(p)
      await signInAs(p, c1)
      await p.goto('/admin/users')
      expect(await secondStepShown(p), 'after the first enrolment a sign in is a code, never an enrolment').toBe('verify')
    } finally {
      await w.context.close().catch(() => undefined)
    }
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 6: the attacker
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('the attacker', () => {
  test('an authenticator enrolled at the login service directly gives a genuine aal2 token that every admin route refuses, because the platform never saw that session verified by a factor of its own', async ({ request }) => {
    test.setTimeout(300_000)
    // `att` has no factor anywhere until this test: it enrols one at the login service (and a repeat of the test, or a run of this file alone twice, answers that factor: the service takes one enrolment per login)
    const direct = await aal2AtTheLoginService(request, 'att')
    expect(claimsOf(direct.accessToken).aal, 'the login service really gave an aal2 token: the control of what follows').toBe('aal2')
    expect(claimsOf(direct.accessToken).sub, 'it is this administrator\'s token').toBe(admin('att').id)

    // what the platform says of that session: nothing it knows of
    const me = await sessionMe(request, direct.accessToken, 'the attacker at aal2')
    expect(me.admin_mfa, 'the platform enrolled no factor of theirs').toBe('enrol')
    expect(me.admin_factor_id).toBe('')

    const mark = await auditMark(request)
    const hits = await sweep(request, SWEEP, direct.accessToken)
    expect(offenders(hits, refusedAs(403, 'mfa_required')), 'routes that honoured, or refused with another word, the aal2 token of a session the platform never saw').toEqual([])
    expect(offenders(hits, reachedHandler), 'the control: no route reached its handler').toHaveLength(hits.length)
    expect(await rowsAfterExceptExpiry(request, mark), 'nothing was written').toEqual([])

    // the platform's own verify route will not take the factor the login service made: it is not one the platform enrolled (even with a right code, which this does not send)
    const verify = await request.post('/session/mfa/verify', { headers: bearer(direct.accessToken), data: { factor_id: direct.factorId, code: '000000' } })
    expect(verify.status()).toBe(400)
    expect(await errorCode(verify)).toBe('mfa_invalid_code')
    // CONTROL: an administrator the platform verified is answered by the very route, with a token of the same assurance level
    const bToken = await adminToken(request, 'b')
    expect(claimsOf(bToken).aal).toBe('aal2')
    expect((await request.get('/v1/admin/me', { headers: bearer(bToken) })).status()).toBe(200)
    expect((await request.get('/v1/admin/me', { headers: bearer(direct.accessToken) })).status()).toBe(403)
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 7 and 8: sign out
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('sign out is immediate', () => {
  test('an access token copied from a signed-in administrator is refused the moment they sign out; it worked just before', async ({ browser, request }) => {
    test.setTimeout(300_000)
    const w = await openPage(browser)
    try {
      const p = w.page
      let copied = ''
      p.on('request', (r) => {
        const header = r.headers()['authorization']
        if (new URL(r.url()).pathname.startsWith('/v1/admin/') && header?.startsWith('Bearer ')) copied = header.slice('Bearer '.length)
      })
      await openAdminArea(p, 'a', '/admin/users')
      await expect(h1(p, t('admin.users.title'))).toBeVisible()
      expect(copied !== '', 'the page called the admin API with its access token').toBe(true)
      const token = copied
      expect(claimsOf(token).aal, 'the copied token is aal2').toBe('aal2')
      // CONTROL: before the sign out the very token is accepted
      const before = await request.get('/v1/admin/me', { headers: bearer(token) })
      expect(before.status(), 'the token works while the session is live').toBe(200)

      await signOut(p)
      const after = await request.get('/v1/admin/me', { headers: bearer(token) })
      expect(after.status(), 'the token is refused once the person has signed out').toBe(403)
      expect(await errorCode(after)).toBe('mfa_required')
      const users = await request.get('/v1/admin/users', { headers: bearer(token) })
      expect(users.status(), 'on every route').toBe(403)
      // the token itself has not expired: it is still an aal2 token of the right person, so it is the platform's record of the session that refuses it
      expect((claimsOf(token).exp ?? 0) * 1000, 'the token is not past its own end').toBeGreaterThan(Date.now())
    } finally {
      await w.context.close().catch(() => undefined)
    }
  })

  test('a second tab: its next admin call, after the first tab signed out, shows the sign-in screen and not a spinner', async ({ browser }) => {
    test.setTimeout(300_000)
    const w = await openPage(browser)
    try {
      const tab1 = w.page
      await openAdminArea(tab1, 'a', '/admin/users')
      await expect(h1(tab1, t('admin.users.title'))).toBeVisible()
      // a second tab of the same browser (the platform's cookie is shared) is signed in and has the area
      const tab2 = await w.context.newPage()
      await tab2.goto('/admin/users')
      await expect(h1(tab2, t('admin.users.title')), 'the second tab is signed in and has the admin area (the platform holds the session)').toBeVisible()
      await expect(adminNav(tab2)).toBeVisible()

      await signOut(tab1)

      // the second tab asks for something: the answer is a refusal, the page asks whether the session still exists, and it does not, so the sign-in screen shows
      await adminNav(tab2).getByRole('link', { name: t('admin.nav.audit'), exact: true }).click()
      await expect(h1(tab2, t('auth.signIn.title')), 'the second tab shows the sign-in screen').toBeVisible()
      await expect(tab2.getByRole('status').filter({ hasText: t('common.loading') }), 'and not a spinner').toHaveCount(0)
      await expect(adminNav(tab2)).toHaveCount(0)
      await expect(h1(tab2, t('admin.audit.title'))).toHaveCount(0)
    } finally {
      await w.context.close().catch(() => undefined)
    }
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 9: the console's administrator management
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe.serial('administrator management in the console', () => {
  const N_NAME = 'E2E Admin N'
  const reason = (what: string): string => `e2e enrolment ${RUN} ${what}`
  let aWin: OpenPage | undefined
  let nWin: OpenPage | undefined
  let mark: bigint | undefined
  let code1 = ''
  let code2 = ''
  let nToken = ''

  const aPage = (): Page => {
    if (aWin === undefined) throw new Error('the window of the acting administrator was not opened')
    return aWin.page
  }
  const nPage = (): Page => {
    if (nWin === undefined) throw new Error('the window of the new administrator was not opened: the test that enrols them did not pass')
    return nWin.page
  }
  const rowOf = (page: Page, id: string) => page.getByTestId(`admin-admin-row-${id}`)

  test.beforeAll(async ({ browser }) => {
    aWin = await openPage(browser)
    // the Copy button of the code's box writes to the clipboard: the acting administrator's window may (a window with no such permission would answer "could not be copied", which is not what is under test)
    await aWin.context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: appUrl() })
    nWin = await openPage(browser)
    // the page of the new administrator: the access token its admin calls carry, the latest one (what a copied token would be)
    nWin.page.on('request', (r) => {
      const header = r.headers()['authorization']
      if (new URL(r.url()).pathname.startsWith('/v1/admin/') && header?.startsWith('Bearer ')) nToken = header.slice('Bearer '.length)
    })
  })
  test.afterAll(async () => {
    await aWin?.context.close().catch(() => undefined)
    await nWin?.context.close().catch(() => undefined)
  })

  /** The dialog that is open, and the code of its box, read from the one read-only field. */
  async function readCode(dialog: Locator): Promise<string> {
    const field = dialog.getByTestId('enrolment-code-value')
    await expect(field).toBeVisible()
    expect(await field.getAttribute('readonly'), 'the code is in one read-only field').not.toBeNull()
    return await field.inputValue()
  }

  test('adding an administrator: the code is shown once, in one read-only box with its end time and a Copy button, and it is gone when the box is closed', async ({ request }) => {
    test.setTimeout(300_000)
    const p = aPage()
    const n = user('n')
    const a = admin('a')
    await ready(request, 'n')
    await openAdminArea(p, 'a', '/admin/admins')
    await expect(h1(p, t('admin.admins.title'))).toBeVisible()
    // the list: you are marked and have no action on your own row; a deactivated administrator is shown as such; the person to be added is not there yet
    await expect(rowOf(p, a.id)).toContainText(t('admin.admins.you'))
    await expect(rowOf(p, a.id).getByRole('button'), 'no action on your own row').toHaveCount(0)
    await expect(rowOf(p, admin('disabled').id)).toContainText(t('admin.admins.state.deactivated'))
    await expect(rowOf(p, n.id), 'the person is not an administrator yet').toHaveCount(0)

    mark = await auditMark(request)
    await p.getByRole('button', { name: t('admin.admins.add.button'), exact: true }).click()
    const dialog = p.getByRole('dialog', { name: t('admin.admins.add.title'), exact: true })
    await expect(dialog).toBeVisible()
    // nothing chosen: refused in words
    await dialog.getByRole('button', { name: t('admin.admins.add.submit'), exact: true }).click()
    await expect(dialog.getByText(t('admin.admins.add.pickRequired'), { exact: true })).toBeVisible()
    // find the person by their address, choose them, name them, give a reason
    await dialog.getByLabel(t('admin.admins.add.search.label'), { exact: true }).fill(n.email)
    await dialog.getByRole('button', { name: t('admin.admins.add.search.button'), exact: true }).click()
    await expect(dialog.getByTestId(`admin-add-candidate-${n.id}`)).toBeVisible()
    await dialog.getByRole('button', { name: t('admin.admins.add.chooseFor', { email: n.email }), exact: true }).click()
    await expect(dialog.getByTestId('admin-add-chosen')).toContainText(n.email)
    await dialog.getByLabel(t('admin.admins.add.name.label'), { exact: false }).fill(N_NAME)
    await dialog.getByLabel(t('admin.users.reason.label'), { exact: false }).fill(reason('add'))
    await dialog.getByRole('button', { name: t('admin.admins.add.submit'), exact: true }).click()

    // the code: one box, one read-only field, its end time, the warning that it is shown once, a Copy button
    const box = dialog.getByTestId('enrolment-code-panel')
    await expect(box).toBeVisible()
    code1 = await readCode(dialog)
    expect(/^[0-9A-F]{4}(-[0-9A-F]{4}){7}$/.test(code1), 'the code is shown the way the platform writes it: eight groups of four, upper case').toBe(true)
    await expect(box.getByText(/valid until/)).toBeVisible()
    await expect(box.getByText(t('admin.admins.code.once', { name: N_NAME }), { exact: true })).toBeVisible()
    await box.getByRole('button', { name: new RegExp(t('admin.admins.code.copy')) }).click()
    await expect(box.getByText(t('admin.admins.code.copied'), { exact: true })).toBeVisible()
    // what Copy put on the clipboard is the code (read back when the browser lets the page read it)
    const onClipboard = await p.evaluate(() => navigator.clipboard.readText()).catch(() => undefined)
    if (onClipboard !== undefined) expect(onClipboard === code1, 'Copy put the code on the clipboard').toBe(true)
    // the code is on the page as the value of that field and nowhere else: not in the text, the address, the title or a storage
    expect(await elsewhereHoldsCode(p, code1), 'the code is not in the address, the title or a storage').toBe(false)
    expect((await p.locator('body').innerText()).includes(code1), 'the code is not in the text of the page').toBe(false)
    expect(await pageHoldsCode(p, code1), 'the code is on the page (as the value of its field): the control of the checks that follow the closing of the box').toBe(true)

    // closing the box takes it off the page for good
    await box.getByRole('button', { name: t('admin.admins.code.done'), exact: true }).click()
    await expect(dialog).toBeHidden()
    expect(await pageHoldsCode(p, code1), 'the code is gone from the page once the box is closed').toBe(false)
    expect(await elsewhereHoldsCode(p, code1)).toBe(false)
    // the list shows the person, active, with a code waiting; and a new dialog holds no trace of it
    await expect(rowOf(p, n.id)).toBeVisible()
    await expect(rowOf(p, n.id)).toContainText(N_NAME)
    await expect(rowOf(p, n.id)).toContainText(t('admin.admins.step.pending'))
    await expect(rowOf(p, n.id)).toContainText(t('admin.admins.state.active'))
    await p.getByRole('button', { name: t('admin.admins.add.button'), exact: true }).click()
    const again = p.getByRole('dialog', { name: t('admin.admins.add.title'), exact: true })
    await expect(again).toBeVisible()
    await expect(again.getByTestId('enrolment-code-panel')).toHaveCount(0)
    await expect(again.getByLabel(t('admin.admins.add.search.label'), { exact: true })).toHaveValue('')
    expect(await pageHoldsCode(p, code1)).toBe(false)
    await again.getByRole('button', { name: t('common.cancel'), exact: true }).click()
    await expect(again).toBeHidden()
    // the platform's list holds a code for nobody
    const rows = await request.get('/v1/admin/admins', { headers: bearer(await adminToken(request, 'b')) })
    expect(rows.status()).toBe(200)
    expect(JSON.stringify(await rows.json()).includes(canonical(code1)), 'the list of administrators holds no code').toBe(false)
  })

  test('the new administrator enrols with that code in a second browser window and reaches the console', async () => {
    test.setTimeout(300_000)
    if (code1 === '') throw new Error('the test that adds the administrator did not pass: there is no code to enrol with')
    const p = nPage()
    const n = user('n')
    await signIn(p, n)
    await p.goto('/admin/users')
    expect(await secondStepShown(p), 'a person who just became an administrator is offered the enrol screen').toBe('enrol')
    // the code, as it was shown (upper case, in groups), then the picture, the key and the first code
    const secret = await (async () => {
      await typeEnrolmentCode(p, code1)
      return await finishEnrolment(p)
    })()
    rememberSecret('n', secret)
    await expect(h1(p, t('admin.users.title'))).toBeVisible()
    await expect(adminNav(p)).toBeVisible()
    expect(nToken !== '', 'the new administrator\'s page called the admin API with its access token').toBe(true)
  })

  test('a new code removes the administrator\'s authenticator and ends their sessions: their old token is refused, their next call leaves the area, and they enrol again with the new code', async ({ request }) => {
    test.setTimeout(420_000)
    if (code1 === '' || nToken === '') throw new Error('the tests that add and enrol the administrator did not pass')
    const p = aPage()
    const n = user('n')
    const old = nToken
    // CONTROL: the new administrator's token works before the code is issued
    expect((await request.get('/v1/admin/me', { headers: bearer(old) })).status(), 'their token works while their session is live').toBe(200)

    await p.goto('/admin/admins')
    await expect(h1(p, t('admin.admins.title'))).toBeVisible()
    await expect(rowOf(p, n.id)).toContainText(t('admin.admins.step.registered'))
    await rowOf(p, n.id).getByRole('button', { name: t('admin.admins.issue.buttonFor', { name: N_NAME }), exact: true }).click()
    const dialog = p.getByRole('dialog', { name: t('admin.admins.issue.title'), exact: true })
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText(t('admin.admins.issue.warning', { name: N_NAME }), { exact: true }), 'the dialog warns that it removes the authenticator and signs the person out').toBeVisible()
    // the name typed exactly and a reason: a wrong name sends nothing
    const net = track(p)
    await dialog.getByLabel(t('admin.admins.confirm.label'), { exact: false }).fill('E2E Admin')
    await dialog.getByLabel(t('admin.users.reason.label'), { exact: false }).fill(reason('reissue'))
    await dialog.getByRole('button', { name: t('admin.admins.issue.submit'), exact: true }).click()
    await expect(dialog.getByText(t('admin.admins.confirm.mismatch'), { exact: true })).toBeVisible()
    expect(net.requests('POST', /\/enrolment-code$/), 'a name that is not the name sent nothing').toBe(0)
    await dialog.getByLabel(t('admin.admins.confirm.label'), { exact: false }).fill(N_NAME)
    await dialog.getByRole('button', { name: t('admin.admins.issue.submit'), exact: true }).click()
    const box = dialog.getByTestId('enrolment-code-panel')
    await expect(box).toBeVisible()
    code2 = await readCode(dialog)
    expect(canonical(code2) !== canonical(code1), 'it is a new code').toBe(true)
    await expect(dialog.getByText(/Authenticators removed: 1\./)).toBeVisible()
    await box.getByRole('button', { name: t('admin.admins.code.done'), exact: true }).click()
    await expect(dialog).toBeHidden()
    expect(await pageHoldsCode(p, code2), 'the new code is gone from the page once the box is closed').toBe(false)
    expect(await elsewhereHoldsCode(p, code2)).toBe(false)

    // the old token is refused at once, on every route (their sessions were ended)
    const refused = await request.get('/v1/admin/me', { headers: bearer(old) })
    expect(refused.status(), 'their old token is refused after the code was issued').toBe(403)
    expect(await errorCode(refused)).toBe('mfa_required')
    // their next call from the page leaves the area: the enrol screen (their authenticator is gone), or the sign-in screen when the session itself ended
    const q = nPage()
    await adminNav(q).getByRole('link', { name: t('admin.nav.audit'), exact: true }).click()
    const enrolShown = h1(q, t('auth.mfa.enroll.title'))
    const signInShown = h1(q, t('auth.signIn.title'))
    await expect(enrolShown.or(signInShown), 'their next call leaves the admin area').toBeVisible()
    await expect(adminNav(q)).toHaveCount(0)
    await expect(h1(q, t('admin.audit.title'))).toHaveCount(0)
    // they enrol again, with the new code
    const signedOut = await signInShown.isVisible()
    if (signedOut) {
      await fillSignIn(q, 'n')
      await q.goto('/admin/users')
    }
    expect(await secondStepShown(q), 'the platform has no authenticator of theirs: only a code lets them enrol one').toBe('enrol')
    // the old code is used up: it is refused like any wrong one, and the new one is accepted
    await typeEnrolmentCode(q, code1)
    await expect(alertWith(q, t('auth.error.enrol_code_invalid'))).toBeVisible()
    await typeEnrolmentCode(q, code2)
    rememberSecret('n', await finishEnrolment(q))
    // the area opens where the person was going: the page they had asked for when the platform sent them to the enrol screen (the audit log, which they clicked), or the Users page they were taken to after signing in again
    await expect(h1(q, t(signedOut ? 'admin.users.title' : 'admin.audit.title')), 'after the first verification of the new authenticator the area opens at the page they were on').toBeVisible()
    await expect(q).toHaveURL(signedOut ? /\/admin\/users$/ : /\/admin\/audit$/)
    await expect(adminNav(q)).toBeVisible()
    expect(await pageHoldsCode(q, code2), 'the code they typed is not kept on their page').toBe(false)
  })

  test('deactivating: their next call fails and they are no longer an administrator for the app', async ({ request }) => {
    test.setTimeout(300_000)
    if (nToken === '') throw new Error('the tests that add and enrol the administrator did not pass')
    const p = aPage()
    const n = user('n')
    const live = nToken
    expect((await request.get('/v1/admin/me', { headers: bearer(live) })).status(), 'CONTROL: their token works before they are deactivated').toBe(200)

    await p.goto('/admin/admins')
    await expect(h1(p, t('admin.admins.title'))).toBeVisible()
    await rowOf(p, n.id).getByRole('button', { name: t('admin.admins.deactivate.buttonFor', { name: N_NAME }), exact: true }).click()
    const dialog = p.getByRole('dialog', { name: t('admin.admins.deactivate.title'), exact: true })
    await expect(dialog).toBeVisible()
    await dialog.getByLabel(t('admin.admins.confirm.label'), { exact: false }).fill(N_NAME)
    await dialog.getByLabel(t('admin.users.reason.label'), { exact: false }).fill(reason('deactivate'))
    await dialog.getByRole('button', { name: t('admin.admins.deactivate.submit'), exact: true }).click()
    await expect(dialog.getByText(/was deactivated\./)).toBeVisible()
    await expect(dialog.getByTestId('enrolment-code-panel'), 'deactivating shows no code').toHaveCount(0)
    await dialog.getByRole('button', { name: t('admin.admins.code.done'), exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect(rowOf(p, n.id)).toContainText(t('admin.admins.state.deactivated'))
    await expect(rowOf(p, n.id).getByRole('button'), 'a deactivated administrator has no action').toHaveCount(0)

    // their token is refused at once, with the word of a person who is no administrator
    const refused = await request.get('/v1/admin/me', { headers: bearer(live) })
    expect(refused.status()).toBe(403)
    expect(await errorCode(refused)).toBe('forbidden')
    // their next call from the page fails: the area is gone, and the page shows what an unknown address shows. The call is a page they are NOT on (they ended the last test on the audit log or the users): a click on
    // the link of the page one is on makes no new request
    const q = nPage()
    await adminNav(q).getByRole('link', { name: t('admin.nav.costs'), exact: true }).click()
    await expect(h1(q, t('common.notFound.title')), 'their next call ends in the not-found page: they are no administrator').toBeVisible()
    await expect(adminNav(q)).toHaveCount(0)
    await expect(h1(q, t('admin.costs.title'))).toHaveCount(0)
    await expect(h1(q, t('admin.audit.title'))).toHaveCount(0)
  })

  test('the audit log shows the three actions under the acting administrator, with their reasons, and no code anywhere', async ({ request }) => {
    test.setTimeout(150_000)
    if (mark === undefined || code1 === '' || code2 === '') throw new Error('the tests that add, re-code and deactivate the administrator did not pass')
    const n = user('n')
    const a = admin('a')
    const codes = [canonical(code1), canonical(code2), code1, code2]
    const actions: Array<[string, string]> = [
      ['admin.create', 'add'],
      ['admin.enrolment_code.issue', 'reissue'],
      ['admin.deactivate', 'deactivate'],
    ]
    for (const [action, what] of actions) {
      const rows = await expectAudit(request, { action, admin: 'a', targetUser: n.id, targetId: n.id, reasonContains: reason(what), after: mark })
      expect(rows, `one row for ${action}`).toHaveLength(1)
      const row = rows[0]!
      expect(row.admin.id, 'under the acting administrator').toBe(a.id)
      expect(row.admin.display_name).toBe(a.display_name)
      expect(row.target_type).toBe('admin')
      const text = JSON.stringify(row)
      for (const c of codes) expect(text.includes(c), `the ${action} row holds no code`).toBe(false)
    }
    const created = (await expectAudit(request, { action: 'admin.create', admin: 'a', targetUser: n.id, after: mark }))[0]!
    expect(created.details['reactivated'], 'the person was added, not switched on again').toBe(false)
    const whole = JSON.stringify(await auditRows(request, {}))
    for (const c of codes) expect(whole.includes(c), 'no row of the log holds a code').toBe(false)
  })
})
