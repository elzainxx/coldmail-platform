// The second step of the admin area, through the screens (Phase 7, decision 8 and 9 of Docs/phase-7-spec.md; chunk C13; Phase 8, chunk A2): an administrator is somebody with an admin row AND a session that passed the
// second factor THE PLATFORM verified, and the area is closed to the rest. Everything here is the REAL UI against the real stack: a real GoTrue with TOTP, the platform, its database.
//
//   1  THE GATE        the administrator with no one-time enrolment code at all (`nomfa`), who never gets a factor, opens /admin/users and is shown the ENROL screen at its FIRST step: the code field, its help text, and
//                      nothing to scan (no picture, no key). An empty field is not sent; a code that is nobody's is refused in ONE neutral sentence and the field is emptied; no admin table is on the page and no answer
//                      under /v1/admin/ was a 200 (the page's own answers are collected); the paired control: the API refuses the same session with `mfa_required` and the same wrong code with `enrol_code_invalid`, so it is
//                      the platform and not only the page that keeps the data back
//   2  THE ENTRY       administrator `a` signs in, the main navigation offers Admin, the entry leads into the area, the second step is passed (the enrol screen, with `a`'s one-time code, if nobody has enrolled `a` yet in
//                      this run, else the code screen) and the users list shows with the admin navigation; the paired control: the same collector DID see a 200 of the users route
//   3  THE NEXT SIGN IN sign out and sign in again: the CODE screen (one field, no picture, no key), a wrong code is refused, the right one passes
//   4  THE PLAIN USER  a user who is no administrator opens /admin/users and sees exactly what an unknown address shows, the main navigation has no Admin entry and the page asked the admin API nothing
//
// WHICH SCREEN `a` MEETS. The first helper of the run that needs `a` enrols it WITH ITS CODE: the access sweep of the admin API (admin-access.spec.ts) takes `a`'s token through the platform's route and sorts before
// this file, so test 2 usually meets the code screen. It answers whichever it is shown (`openAdminArea`, with the enrol screen's wrong-code checks when it is the enrol screen), and test 1 judges the enrol screen's
// first step on `nomfa`, which always shows it. The second step of the enrol screen (the picture, the key as text, the first code) is judged on `c1`, whom admin-enrolment.spec.ts enrols through the screen.
// A run of this file alone, on a fresh stack, enrols `a` through the screen.
// No assertion message here carries a secret, a code, a token or an address: booleans and statuses.
import { expect, test, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { admin, answerMfa, enrolMfa, errorCode, finishEnrolment, login, needSecret, signInAs, typeEnrolmentCode } from './support/admin.ts'
import { adminNav, ADMIN_NAV_NAMES, codeField, mainNav, secondStepShown, track, wrongCode } from './support/admin-users-ui.ts'
import { signIn as signInUser } from './support/cross-ui.ts'
import { enrolWith, randomCode } from './support/enrolment.ts'
import { h1, signOut } from './support/flows-ui.ts'
import { shot } from './support/shots.ts'
import { normalizeSecret } from './support/totp.ts'

const alertWith = (page: Page, text: string) => page.getByRole('alert').filter({ hasText: text })

/** The field of the first step of the enrol screen (its label is the catalogue's). */
const enrolmentCodeField = (page: Page) => page.getByLabel(t('auth.mfa.enroll.code.label'), { exact: true })

test.describe('the second step of the admin area', () => {
  test('an administrator with no enrolment code is stopped at the first step of the enrol screen (the code, nothing to scan), a wrong code is refused in one neutral sentence, and no admin data reaches the page', async ({ page, request }) => {
    test.setTimeout(120_000)
    const net = track(page)
    await signInAs(page, 'nomfa')
    // the person IS an administrator: the main navigation offers the area (GET /v1/me says so), and the area then asks for the second step
    await expect(mainNav(page).getByRole('link', { name: t('common.nav.admin'), exact: true })).toBeVisible()
    await page.goto('/admin/users')
    expect(await secondStepShown(page), 'an administrator who has no registered authenticator is shown the enrol screen').toBe('enrol')

    await test.step('the first step: the one-time code, its help text and nothing to scan', async () => {
      await expect(page.getByText(t('auth.mfa.enroll.code.intro'), { exact: true })).toBeVisible()
      await expect(enrolmentCodeField(page)).toBeVisible()
      // where the code comes from, that it is used once and that it ends
      await expect(page.getByText(t('auth.mfa.enroll.code.hint'), { exact: true })).toBeVisible()
      await expect(page.getByRole('img', { name: t('auth.mfa.enroll.qrAlt'), exact: true }), 'no picture to scan before a code is accepted').toHaveCount(0)
      await expect(page.getByTestId('mfa-secret'), 'no key as text before a code is accepted').toHaveCount(0)
      await expect(page.getByRole('main').getByRole('textbox'), 'the screen has exactly one field: the code').toHaveCount(1)
      await expect(page.getByRole('button', { name: t('auth.mfa.enroll.code.submit'), exact: true })).toBeVisible()
      await expect(page.getByText(t('auth.mfa.reason.admin'), { exact: true })).toBeVisible()
    })

    await test.step('an empty field is not sent, a code that is nobody\'s is refused in one neutral sentence and the field is emptied', async () => {
      const submit = page.getByRole('button', { name: t('auth.mfa.enroll.code.submit'), exact: true })
      await submit.click()
      await expect(alertWith(page, t('auth.mfa.enroll.code.missing'))).toBeVisible()
      await expect(enrolmentCodeField(page)).toHaveAttribute('aria-invalid', 'true')
      expect(net.requests('POST', /\/session\/mfa\/enroll$/), 'an empty field made no request').toBe(0)

      await enrolmentCodeField(page).fill(randomCode())
      await submit.click()
      await expect(alertWith(page, t('auth.error.enrol_code_invalid')), 'the one sentence for a code that does not work').toBeVisible()
      await expect(enrolmentCodeField(page), 'the code is not kept in the field').toHaveValue('')
      await expect(h1(page, t('auth.mfa.enroll.title')), 'a refused code leaves the enrol screen where it was').toBeVisible()
      await expect(page.getByRole('img', { name: t('auth.mfa.enroll.qrAlt'), exact: true }), 'a refused code shows no picture').toHaveCount(0)
      await expect(page.getByTestId('mfa-secret')).toHaveCount(0)
      expect(net.requests('POST', /\/session\/mfa\/enroll$/), 'the well-formed code was sent once').toBe(1)
      expect(/\b(40[0-9]|50[0-9])\b|mfa_|enrol_|gotrue|supabase|auth_/i.test(await page.getByRole('main').innerText()), 'the page says nothing of the platform\'s or the login service\'s own error').toBe(false)
    })

    await test.step('no admin data: no admin navigation, no table, and no answer of the admin API was a 200', async () => {
      await expect(adminNav(page)).toHaveCount(0)
      await expect(page.getByRole('region', { name: t('admin.users.list.caption') })).toHaveCount(0)
      await expect(page.getByTestId(/^admin-user-row-/)).toHaveCount(0)
      const answers = net.adminAnswers().filter((a) => a.path !== '/v1/admin/me')
      expect(answers.filter((a) => a.status === 200), 'answers of /v1/admin/ other than /v1/admin/me that were a 200').toEqual([])
      // the control of the page's own collector is test 2 (it sees a 200 for an administrator at aal2); the control of the claim is the API itself
      const aal1 = await login(request, 'nomfa')
      const refused = await request.get('/v1/admin/users', { headers: { Authorization: `Bearer ${aal1.access_token}` } })
      expect(refused.status(), 'the API refuses the same administrator at aal1').toBe(403)
      expect(await errorCode(refused), 'with the word of the missing second step').toBe('mfa_required')
      const enrol = await enrolWith(request, aal1.access_token, { enrolment_code: randomCode() })
      expect(enrol.status(), 'the platform refuses the same kind of code the page was refused').toBe(403)
      expect(await errorCode(enrol), 'with its one word for every code that does not work').toBe('enrol_code_invalid')
    })
  })

  test('administrator a signs in, is asked for the second step, passes it and lands on the users with the admin navigation; the main navigation offers Admin', async ({ page }) => {
    test.setTimeout(180_000)
    const net = track(page)
    await signInAs(page, 'a')
    const adminLink = mainNav(page).getByRole('link', { name: t('common.nav.admin'), exact: true })
    await expect(adminLink, 'an administrator sees the Admin entry of the main navigation').toBeVisible()

    // the entry is the link a person would use; the area asks its second step before it shows anything
    await adminLink.click()
    const step = await secondStepShown(page)
    test.info().annotations.push({ type: 'second-step-screen', description: step })
    await expect(adminNav(page), 'nothing of the area is shown before the second step').toHaveCount(0)
    if (step === 'enrol') {
      // nobody has enrolled `a` in this run yet: this is the enrol screen with a real admin. A code that is nobody's is refused in the one neutral sentence; its own code lets it go on to the picture; a wrong
      // first code is refused; and the right one enrols
      await typeEnrolmentCode(page, randomCode())
      await expect(alertWith(page, t('auth.error.enrol_code_invalid'))).toBeVisible()
      await typeEnrolmentCode(page, admin('a').enrolment_code)
      const secret = normalizeSecret(await page.getByTestId('mfa-secret').innerText())
      await codeField(page).fill(wrongCode(secret))
      await page.getByRole('button', { name: t('auth.mfa.enroll.submit'), exact: true }).click()
      await expect(alertWith(page, t('auth.error.mfa_invalid_code'))).toBeVisible()
      await finishEnrolment(page, 'a')
    } else {
      await answerMfa(page, needSecret('a'))
    }

    await expect(h1(page, t('admin.users.title')), 'the Admin entry leads into the area, to the users').toBeVisible()
    await expect(page).toHaveURL(/\/admin\/users$/)
    const nav = adminNav(page)
    await expect(nav).toBeVisible()
    for (const name of ADMIN_NAV_NAMES) await expect(nav.getByRole('link', { name, exact: true }), 'an entry of the admin navigation').toBeVisible()
    await expect(nav.getByRole('link', { name: t('admin.nav.users'), exact: true })).toHaveAttribute('aria-current', 'page')
    await expect(mainNav(page).getByRole('link', { name: t('common.nav.admin'), exact: true })).toBeVisible()
    await expect(page.getByRole('region', { name: t('admin.users.list.caption') })).toBeVisible()
    await expect(page.getByTestId(/^admin-user-row-/).first()).toBeVisible()

    // the control of the collector used by the gate test: it DOES see an admin answer when there is one
    expect(net.adminAnswers().some((a) => a.path === '/v1/admin/users' && a.status === 200), 'the users list was answered with a 200 once the second step was passed').toBe(true)
  })

  test('sign out and sign in again: the code screen (one field), a wrong code is refused, the right one passes', async ({ page }) => {
    test.setTimeout(240_000)
    // this test does not lean on the one before it: if `a` has no factor yet (a run of this file alone), it is enrolled here first and the session is ended
    await signInAs(page, 'a')
    await page.goto('/admin/users')
    if ((await secondStepShown(page)) === 'enrol') {
      await enrolMfa(page, 'a')
      await expect(h1(page, t('admin.users.title'))).toBeVisible()
    }
    await signOut(page)

    await signInAs(page, 'a')
    await page.goto('/admin/users')
    await expect(h1(page, t('auth.mfa.verify.title')), 'a new sign in starts at the first factor again, so the area asks for the code').toBeVisible()
    await expect(page.getByText(t('auth.mfa.reason.admin'), { exact: true })).toBeVisible()
    await expect(codeField(page)).toBeVisible()
    await expect(page.getByRole('main').getByRole('textbox'), 'the screen has exactly one field: the code').toHaveCount(1)
    await expect(page.getByRole('img', { name: t('auth.mfa.enroll.qrAlt'), exact: true }), 'there is no picture to scan: the factor exists').toHaveCount(0)
    await expect(page.getByTestId('mfa-secret'), 'the key is not shown again').toHaveCount(0)
    await expect(adminNav(page)).toHaveCount(0)
    await shot(page, 'admin-mfa-verify')

    const submit = page.getByRole('button', { name: t('auth.mfa.verify.submit'), exact: true })
    await submit.click()
    await expect(alertWith(page, t('auth.mfa.code.missing')), 'an empty field is not sent').toBeVisible()

    await codeField(page).fill(wrongCode(needSecret('a')))
    await submit.click()
    await expect(alertWith(page, t('auth.error.mfa_invalid_code')), 'a wrong code is refused in the catalogue\'s words').toBeVisible()
    await expect(codeField(page)).toHaveValue('')
    await expect(adminNav(page), 'a refused code opens nothing').toHaveCount(0)

    await answerMfa(page, needSecret('a'))
    await expect(h1(page, t('admin.users.title'))).toBeVisible()
    await expect(adminNav(page)).toBeVisible()
    await expect(page.getByRole('region', { name: t('admin.users.list.caption') })).toBeVisible()
  })

  test('a user who is no administrator sees exactly what an unknown address shows, has no Admin entry, is never offered the second step, and the page asks the admin API nothing', async ({ page, request }) => {
    test.setTimeout(120_000)
    const net = track(page)
    await signInUser(page, request, 's', '/admin/users')
    await expect(h1(page, t('common.notFound.title')), 'the admin address shows the not-found page to a user who is no administrator').toBeVisible()
    await expect(mainNav(page).getByRole('link', { name: t('common.nav.dashboard'), exact: true })).toBeVisible()
    await expect(mainNav(page).getByRole('link', { name: t('common.nav.admin'), exact: true }), 'no Admin entry in the main navigation').toHaveCount(0)
    await expect(adminNav(page)).toHaveCount(0)
    await expect(h1(page, t('auth.mfa.enroll.title')), 'a user who is no administrator is never asked for the second step (and never offered to set one up)').toHaveCount(0)
    await expect(h1(page, t('auth.mfa.verify.title'))).toHaveCount(0)
    await expect(enrolmentCodeField(page), 'no field for an enrolment code').toHaveCount(0)
    const hereText = await page.getByRole('main').innerText()
    await shot(page, 'admin-users-not-found')

    // the paired control: an address that is nothing at all shows the very same words, so the page says nothing about the admin area
    await page.goto('/admin/no-such-page-at-all')
    await expect(h1(page, t('common.notFound.title'))).toBeVisible()
    expect(await page.getByRole('main').innerText(), 'the admin address and an unknown one read the same').toBe(hereText)
    await page.goto('/admin/costs')
    await expect(h1(page, t('common.notFound.title'))).toBeVisible()
    expect(net.adminAnswers(), 'a user who is no administrator made no call to /v1/admin/ at all').toEqual([])
  })
})
