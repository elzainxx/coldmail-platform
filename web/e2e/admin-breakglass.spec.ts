// The module 3 credential break-glass, on the real stack (Phase 7, chunk C13, specs part 4; decisions 14 and 16 of Docs/phase-7-spec.md; chunk C9's exit check). The screen is /admin/break-glass: an account, a reason, the
// account id typed again, a code of the authenticator entered a moment ago, and the button. Module 3 runs with `ADMIN_BREAK_GLASS=enabled` in this scope, and the platform's freshness window is 30 SECONDS
// (PLATFORM_ADMIN_MFA_FRESH_SECONDS, the dial's own minimum), so a code is fresh for half a minute.
//
//   1  THE STEPS         the button is off until all four are given; a wrong confirmation is refused with its wording; the API's four gates that come before the audit row (reason, confirmation, id, existence) each refuse and
//                        write NOTHING
//   2  A STALE CODE      a code entered, then 35 seconds, then the button: `mfa_stale`, the screen asks for a new code, nothing is revealed, nothing is written
//   3  THE REVEAL        the secret on screen is the one the account was made with; the answer says `no-store`; the secret is in NO other response, not in the address, the title, the storage or the console
//   4  DONE              the credentials are gone from the text and the DOM; so they are after leaving by Back and coming forward; and after 60 seconds by themselves
//   5  WHO CAN           a plain user and the administrator with no second step cannot reach the screen, and the API refuses them (`forbidden`, `mfa_required`) even for an account that exists
//   6  THE AUDIT         every reveal: the `requested` row then the `revealed` row, naming the administrator, and no row, in the log or in its export, holds the secret
//   7  MODULE 3'S RECORD module 3 wrote its own `credential_revealed` event for each reveal, naming the administrator and never the secret
//
// WHAT THE SECRET IS. The SMTP password of the module 3 account is THE CANARY of the run (support/modules.ts: the stage minted it, masked it, and reads every log and artifact for it afterwards). Nothing here compares it with a matcher that
// prints a value: it is compared as a boolean, and a failure says what the boolean means. This file switches the traces and the failure pictures of its tests OFF (a trace of a failed test holds every request, and the stage would
// empty the artifacts over the one that made the account).
//
// WHAT TIME IS HERE. Two properties ARE a duration: a code stops being fresh after 30 seconds, and the screen lets the credentials go after 60. They cannot be proved faster than the clock, so two tests wait (35 s and about
// 60 s), each says why where it waits, and each has its control (the same flow with no wait reveals; the credentials are still there at 20 s).
//
// THE ADMINISTRATOR is `a`, signed in once in `beforeAll`; every reveal types a code of its factor that no earlier step of the run used (admin.ts `freshCode`: a fourth code inside a minute waits for the next step).
import { expect, test, type APIRequestContext } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { admin as fixtureAdmin, adminApi, adminToken, api, errorCode, freshCode, login, needSecret, signInAs, type AdminApi } from './support/admin.ts'
import { auditMark, auditRows, detailsHoldNoAddress, expectAudit, type AuditEntry } from './support/audit.ts'
import { runId } from './support/flows-data.ts'
import { h1, signIn } from './support/flows-ui.ts'
import { accountEvents, canaryPassword, createCanaryAccount, holdsCanary, removeCanaryAccount, totpAgeSeconds, type CanaryAccount } from './support/modules.ts'
import {
  BREAKGLASS_PATH,
  BREAKGLASS_REVEAL_PATH,
  type OpenPage,
  type RequestLog,
  type SecretWatch,
  bg,
  documentHolds,
  enterFreshCode,
  fillSteps,
  logRequests,
  openAdminArea,
  openApi,
  openHistory,
  openPage,
  openSection,
  pageErrorCode,
  placesHolding,
  pressReveal,
  showAccounts,
  watchSecret,
} from './support/modules-ui.ts'
import { ready, user } from './support/users.ts'

test.use({ trace: 'off', screenshot: 'off', video: 'off' })
test.describe.configure({ mode: 'serial', timeout: 240_000 })

const RUN = runId()
const reason = (what: string): string => `e2e break-glass ${what} ${RUN}`
const sleep = (ms: number): Promise<void> => new Promise((r) => setTimeout(r, ms))
const byId = (a: AuditEntry, b: AuditEntry): number => (BigInt(String(a.id)) < BigInt(String(b.id)) ? -1 : 1)

let win: OpenPage
let apiCtx: APIRequestContext
let adm: AdminApi
let account: CanaryAccount
let watch: SecretWatch
let log: RequestLog
let totp: string
/** the audit mark at the start of the file: every reveal row of this file is after it */
let mark0: bigint
/** how many reveals of this file worked (each writes two audit rows and one event of module 3's own) */
let reveals = 0

/** The reveal rows of this file's account, oldest first. */
async function revealRows(): Promise<AuditEntry[]> {
  const rows = await auditRows(apiCtx, { action: 'm3.break_glass.reveal', admin_id: fixtureAdmin('a').id })
  return rows.filter((r) => BigInt(String(r.id)) > mark0).sort(byId)
}

/** Opens the screen fresh and fills steps 1 to 3 for the account. */
async function startFlow(why: string): Promise<void> {
  const { page } = win
  await page.goto(BREAKGLASS_PATH)
  await expect(h1(page, t('admin.breakglass.title'))).toBeVisible()
  await fillSteps(page, { accountId: account.id, reason: reason(why) })
}

/** The whole flow to the credentials on screen; returns the platform's answer to the reveal. */
async function revealOnScreen(why: string) {
  const { page } = win
  await startFlow(why)
  await enterFreshCode(page, totp)
  await expect(bg.reveal(page), 'the button is on once all four are in place').toBeEnabled()
  const res = await pressReveal(page)
  expect(res.status(), 'the platform revealed the credentials').toBe(200)
  reveals++
  await expect(bg.secret(page)).toBeVisible()
  return res
}

test.describe("the module 3 credential break-glass", () => {
  test.beforeAll(async ({ browser, playwright }) => {
    test.setTimeout(300_000)
    apiCtx = await openApi(playwright)
    win = await openPage(browser)
    // the watchers are attached BEFORE the first page: they see every response, request and console message of the window
    watch = watchSecret(win.page, canaryPassword())
    log = logRequests(win.page)
    await openAdminArea(win.page, 'a', BREAKGLASS_PATH, t('admin.breakglass.title'))
    totp = needSecret('a')
    adm = await adminApi(apiCtx, 'a')
    account = await createCanaryAccount(apiCtx, adm, `bg${RUN}`)
    mark0 = await auditMark(apiCtx)
  })

  test.afterAll(async () => {
    test.setTimeout(120_000)
    if (account !== undefined) await removeCanaryAccount(apiCtx, account).catch(() => undefined)
    await win?.context.close().catch(() => undefined)
    await apiCtx?.dispose().catch(() => undefined)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 1 the steps
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('THE STEPS: the button stays off until the account, the reason, the typed id and a fresh code are all given; a wrong confirmation is refused in its words; the gates before the audit row write nothing', async () => {
    const { page } = win
    await page.goto(BREAKGLASS_PATH)
    await expect(h1(page, t('admin.breakglass.title'))).toBeVisible()
    const rowsBefore = (await revealRows()).length
    const other = account.id.slice(0, -1) + (account.id.endsWith('0') ? '1' : '0')

    // nothing given: the button is off and the code step is locked behind the other three
    await expect(bg.reveal(page)).toBeDisabled()
    await expect(page.getByText(t('admin.breakglass.mfa.locked'), { exact: true })).toBeVisible()
    await expect(bg.code(page)).toBeDisabled()

    // each of the first three missing or wrong, the other two right: the code step stays locked and the button stays off
    const wrong: Array<{ name: string; account: string; reason: string; confirm: string }> = [
      { name: 'no account', account: '', reason: reason('steps'), confirm: account.id },
      { name: 'no reason', account: account.id, reason: '', confirm: account.id },
      { name: 'a reason of two characters', account: account.id, reason: 'ab', confirm: account.id },
      { name: 'no confirmation', account: account.id, reason: reason('steps'), confirm: '' },
      { name: 'a confirmation that is another account id', account: account.id, reason: reason('steps'), confirm: other },
    ]
    for (const c of wrong) {
      await bg.accountId(page).fill(c.account)
      await bg.reason(page).fill(c.reason)
      await bg.confirm(page).fill(c.confirm)
      await expect(bg.code(page), `with ${c.name} the code step is locked`).toBeDisabled()
      await expect(bg.reveal(page), `with ${c.name} the button is off`).toBeDisabled()
    }
    // the wrong confirmation is refused in the screen's words, beside its field
    await expect(page.getByText(t('admin.breakglass.confirm.mismatch'), { exact: true }), 'a confirmation that is another id is refused in words').toBeVisible()
    expect(log.count('POST', BREAKGLASS_REVEAL_PATH), 'nothing was sent to the platform').toBe(0)

    // the three right, no code yet: the code step opens, the button is still off. (The control of everything above: this is the state the first three unlock.)
    await bg.accountId(page).fill(account.id)
    await bg.reason(page).fill(reason('steps'))
    await bg.confirm(page).fill(account.id)
    await expect(bg.code(page), 'with the first three right the code step opens').toBeEnabled()
    await expect(bg.reveal(page), 'with no code the button is still off').toBeDisabled()
    await expect(page.getByText(t('admin.breakglass.mfa.locked'), { exact: true })).toHaveCount(0)

    // THE API, with a code entered a moment ago, for the four gates that come BEFORE the audit row: each refuses, in its own word, and writes nothing
    const fresh = api(apiCtx, await adminToken(apiCtx, 'a', { fresh: true }))
    const ask = async (body: Record<string, string>) => {
      const res = await fresh.post(BREAKGLASS_REVEAL_PATH, body)
      const envelope = (await res.json()) as { error?: { code?: string; details?: Record<string, unknown> } }
      return { status: res.status(), code: envelope.error?.code, field: envelope.error?.details?.['field'], cache: res.headers()['cache-control'] ?? '' }
    }
    const unknown = '0b9f1c2e-aaaa-4bbb-8ccc-ddddeeeeffff'
    const refusals = [
      { what: 'a missing reason', got: await ask({ account_id: account.id, reason: 'x', confirm: account.id }), want: { status: 400, code: 'reason_required' } },
      { what: 'a confirmation that is another id', got: await ask({ account_id: account.id, reason: reason('api'), confirm: other }), want: { status: 400, code: 'validation_failed', field: 'confirm' } },
      { what: 'an account id that is not in the canonical lower-case form', got: await ask({ account_id: account.id.toUpperCase(), reason: reason('api'), confirm: account.id.toUpperCase() }), want: { status: 400, code: 'validation_failed', field: 'account_id' } },
      { what: 'an account that module 3 does not have', got: await ask({ account_id: unknown, reason: reason('api'), confirm: unknown }), want: { status: 404, code: 'not_found' } },
    ]
    for (const r of refusals) {
      expect(r.got.status === r.want.status && r.got.code === r.want.code, `${r.what} is refused with ${r.want.status} ${r.want.code}`).toBe(true)
      if ('field' in r.want) expect(r.got.field, `${r.what}: the answer names its field`).toBe(r.want.field)
      expect(r.got.cache, `${r.what}: the refusal cannot be cached either`).toContain('no-store')
    }
    expect((await revealRows()).length, 'the four gates before the audit row wrote no row').toBe(rowsBefore)
    expect(await watch.holders(), 'nothing of this test carried the secret').toEqual([])
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 2 a code that is too old
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('A CODE THAT IS TOO OLD: 35 seconds after it was entered the platform answers mfa_stale, the screen asks for a new code, nothing is revealed and nothing is written', async () => {
    const { page } = win
    const rowsBefore = (await revealRows()).length
    await startFlow('stale')
    await enterFreshCode(page, totp)
    await expect(bg.reveal(page), 'the code was accepted: the button is on').toBeEnabled()

    // THE CLOCK IS THE PROPERTY. The platform lets a code count for PLATFORM_ADMIN_MFA_FRESH_SECONDS (30 in this scope), and the screen's own idea of "fresh" is longer (60), so the only judge of a code that is
    // too old is the platform, and the only way to make one is to let more than 30 seconds go by with the form complete. (CONTROL: test 3 does the same flow and presses the button at once: it reveals.)
    await page.waitForTimeout(35_000)

    const res = await pressReveal(page)
    expect(res.status(), 'the platform refused the reveal').toBe(403)
    expect(await pageErrorCode(res), 'it said the code is too old').toBe('mfa_stale')
    await expect(page.getByRole('alert').filter({ hasText: t('error.mfa_stale') }), 'the screen says so in its words').toBeVisible()
    await expect(bg.code(page), 'the screen asks for a new code').toBeEnabled()
    await expect(bg.reveal(page), 'and the button is off until it has one').toBeDisabled()
    await expect(bg.secret(page), 'nothing was revealed').toHaveCount(0)
    expect((await revealRows()).length, 'a refusal before the audit row writes no row').toBe(rowsBefore)
    expect(await watch.holders(), 'no answer holds the secret').toEqual([])

    // the new code is taken: the screen is back to "ready" without a reload (not pressed: that is a reveal, and the next test makes one)
    await bg.code(page).fill(await freshCode(totp))
    await bg.verify(page).click()
    await expect(page.getByText(t('admin.breakglass.mfa.verified'), { exact: true })).toBeVisible()
    await expect(bg.reveal(page)).toBeEnabled()
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 3 the reveal
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('THE REVEAL: the credentials are shown once, the secret is the one the account was made with, the answer cannot be cached, and the secret is in no other place', async () => {
    const { page } = win
    const mark = await auditMark(apiCtx)
    await page.goto(BREAKGLASS_PATH)
    await expect(h1(page, t('admin.breakglass.title'))).toBeVisible()

    // step 1 the way an operator does it: find the account of its owner, narrow by From address, select it
    await page.getByLabel(t('admin.breakglass.picker.user'), { exact: true }).fill(account.ownerId)
    await page.getByRole('button', { name: t('admin.breakglass.picker.search'), exact: true }).click()
    await page.getByLabel(t('admin.breakglass.picker.filter'), { exact: true }).fill(account.fromAddress)
    await expect(page.getByTestId(`admin-account-row-m3-${account.id}`)).toBeVisible()
    await page.getByRole('button', { name: t('admin.breakglass.picker.selectFor', { id: account.id }), exact: true }).click()
    await expect(bg.accountId(page)).toHaveValue(account.id)
    await expect(page.getByText(t('admin.breakglass.account.chosen', { address: account.fromAddress }), { exact: false })).toBeVisible()
    await bg.reason(page).fill(reason('reveal'))
    await bg.confirm(page).fill(account.id)
    await enterFreshCode(page, totp)
    const res = await pressReveal(page)
    reveals++

    // THE ANSWER: 200, never cached, and holding the credentials of the account (compared as booleans: the canary is never put in a message)
    expect(res.status()).toBe(200)
    const headers = res.headers()
    expect(headers['cache-control'] ?? '', 'the answer says it cannot be stored').toContain('no-store')
    expect(headers['pragma'] ?? '', 'and the old header says it too').toBe('no-cache')
    const body = (await res.json()) as Record<string, unknown>
    expect(Object.keys(body).sort(), 'the answer is the five members of the document and nothing more').toEqual(['account_id', 'smtp_host', 'smtp_port', 'smtp_secret', 'smtp_username'])
    expect(body['smtp_secret'] === canaryPassword(), 'the secret in the answer is the one the account was made with').toBe(true)
    expect(body['account_id'] === account.id && body['smtp_host'] === account.host && body['smtp_port'] === account.port && body['smtp_username'] === account.username, 'the answer names the account, its host, its port and its username').toBe(true)

    // THE SCREEN: the account, host, port and username in clear, the password in ONE field that shows dots until it is asked to show it, and the sentence that it will not be shown again
    await expect(page.getByRole('heading', { name: t('admin.breakglass.revealed.title'), exact: true })).toBeVisible()
    await expect(page.getByText(t('admin.breakglass.revealed.once'), { exact: true }), 'the screen says it is shown once').toBeVisible()
    await expect(page.getByText(t('admin.breakglass.revealed.timer'), { exact: true })).toBeVisible()
    await expect(page.getByTestId('secret-account')).toHaveText(account.id)
    await expect(page.getByTestId('secret-host')).toHaveText(account.host)
    await expect(page.getByTestId('secret-port')).toHaveText(String(account.port))
    await expect(page.getByTestId('secret-username')).toHaveText(account.username)
    const field = bg.secret(page)
    expect(await field.getAttribute('type'), 'the password is drawn as dots').toBe('password')
    expect((await field.inputValue()) === canaryPassword(), 'the password on the screen is the one the account was made with').toBe(true)
    // CONTROL of the checks after Done and after Back: while the credentials ARE on the page, the check that looks for them in the document finds them (so a "not found" later means they are gone)
    expect(await documentHolds(page, canaryPassword()), 'CONTROL: the document check finds the secret while it is on the screen').toBe(true)
    await bg.show(page).click()
    try {
      expect(await field.getAttribute('type'), 'Show draws it as text').toBe('text')
      expect((await field.inputValue()) === canaryPassword(), 'and it is the same password').toBe(true)
    } finally {
      await bg.hide(page).click()
    }
    expect(await field.getAttribute('type'), 'Hide draws the dots again').toBe('password')

    // THE SECRET TRAVELLED IN ONE RESPONSE AND RESTS NOWHERE ELSE: no other response of the page (documents, scripts, calls), not the address, the title, the storage, the cookie, the console, a request
    expect(await watch.holders(), 'the secret is in one response of the page: the reveal').toEqual([`POST ${BREAKGLASS_REVEAL_PATH}`])
    expect(await placesHolding(page, canaryPassword()), 'the page keeps the secret in no place of its own (address, title, local and session storage, cookie)').toEqual([])
    expect(watch.requestsThatHeldIt(), 'no request of the page carried the secret').toBe(0)
    expect(watch.consoleHits(), 'no console message or page error carried the secret').toBe(0)

    // THE AUDIT of this reveal: the request, then the revealed row, ids and the outcome only
    const rows = (await expectAudit(apiCtx, { action: 'm3.break_glass.reveal', admin: 'a', targetId: account.id, after: mark })).sort(byId)
    expect(rows.map((r) => r.details['outcome']), 'the request row first, the revealed row after it').toEqual(['requested', 'revealed'])
    for (const r of rows) {
      expect(r.admin.id === fixtureAdmin('a').id && r.admin.display_name === 'E2E Admin A', 'the row names the administrator').toBe(true)
      expect(r.target_type === 'm3_account' && r.target_user?.id === account.ownerId && r.entry_type === 'action', 'the row is about the account and its owner').toBe(true)
      expect(r.reason, "the row carries the administrator's reason").toBe(reason('reveal'))
      expect(Object.keys(r.details).sort().join() === 'account_id,outcome' && r.details['account_id'] === account.id, 'the details are the account id and the outcome, and nothing else').toBe(true)
      expect(detailsHoldNoAddress(r), 'the details hold no address').toBe(true)
    }
    expect(holdsCanary(JSON.stringify(rows)), 'the rows hold no secret').toBe(false)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 4 done, leaving, time
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('DONE: pressing it removes the credentials from the text and from the DOM entirely, and the screen is the empty form again', async () => {
    const { page } = win
    await revealOnScreen('done')
    await bg.done(page).click()
    await expect(bg.secret(page), 'the password field is gone from the DOM').toHaveCount(0)
    for (const id of ['secret-account', 'secret-host', 'secret-port', 'secret-username']) await expect(page.getByTestId(id), `${id} is gone`).toHaveCount(0)
    expect(await documentHolds(page, canaryPassword()), 'the secret is in neither the markup, the text, nor the value of any field').toBe(false)
    await expect(page.getByText(t('admin.breakglass.gone.done'), { exact: false }), 'the screen says the credentials were removed').toBeVisible()
    await expect(bg.accountId(page), 'the form starts over: no account').toHaveValue('')
    await expect(bg.reveal(page), 'and the button is off').toBeDisabled()
    expect(await placesHolding(page, canaryPassword()), 'and no place of the page keeps it').toEqual([])
  })

  test('LEAVING: going Back removes the credentials, and coming forward to the screen shows none', async () => {
    const { page } = win
    await page.goto('/admin/modules')
    await expect(h1(page, t('admin.modules.title'))).toBeVisible()
    await page.getByRole('navigation', { name: t('admin.nav.label') }).getByRole('link', { name: t('admin.nav.breakglass'), exact: true }).click()
    await expect(h1(page, t('admin.breakglass.title'))).toBeVisible()
    await fillSteps(page, { accountId: account.id, reason: reason('leave') })
    await enterFreshCode(page, totp)
    const res = await pressReveal(page)
    expect(res.status()).toBe(200)
    reveals++
    await expect(bg.secret(page)).toBeVisible()

    await page.goBack()
    await expect(h1(page, t('admin.modules.title')), 'Back leaves the screen').toBeVisible()
    expect(await documentHolds(page, canaryPassword()), 'the page Back came to holds no secret').toBe(false)
    await page.goForward()
    await expect(h1(page, t('admin.breakglass.title')), 'forward returns to the screen').toBeVisible()
    await expect(bg.secret(page), 'the credentials are not there when the screen comes back').toHaveCount(0)
    expect(await documentHolds(page, canaryPassword()), 'and nothing of it is in the document').toBe(false)
    await expect(bg.accountId(page), 'the form is empty: a new reveal needs a new reason, confirmation and code').toHaveValue('')
  })

  test('THE TIMER: the credentials are on the page at 20 seconds and have removed themselves by 62 seconds, and the screen says why they went', async () => {
    const { page } = win
    await revealOnScreen('timer')
    const shownAt = Date.now()
    // THE CLOCK IS THE PROPERTY. The screen holds the credentials for 60 seconds at most and lets them go on its own; nothing else can show that but waiting. The control is the first wait: at 20 seconds they are still
    // there (a screen that wiped at once would fail it), and the second is a wait for the field to go, which the test gives until 62 seconds.
    await page.waitForTimeout(Math.max(0, shownAt + 20_000 - Date.now()))
    await expect(bg.secret(page), 'the credentials are still on the page at 20 seconds').toBeVisible()
    await expect(bg.secret(page), 'the credentials removed themselves within 62 seconds of the reveal').toBeHidden({ timeout: Math.max(1_000, shownAt + 62_000 - Date.now()) })
    const lived = Date.now() - shownAt
    expect(lived, 'they stayed until about the 60 seconds the screen promises, not less').toBeGreaterThanOrEqual(55_000)
    expect(await documentHolds(page, canaryPassword()), 'the secret is in no part of the document').toBe(false)
    await expect(page.getByText(t('admin.breakglass.gone.timeout'), { exact: false })).toBeVisible()
    await expect(bg.secret(page)).toHaveCount(0)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 5 who can
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('WHO CAN: a plain user and the administrator with no second step cannot reach the screen, and the API refuses them even for an account that exists; an old code meets the gate after theirs', async ({ browser }) => {
    const rowsBefore = (await revealRows()).length
    const ask = (token: string) => api(apiCtx, token).post(BREAKGLASS_REVEAL_PATH, { account_id: account.id, reason: reason('refused'), confirm: account.id })

    // THE API
    const plain = await ask((await ready(apiCtx, 's')).accessToken)
    expect(plain.status() === 403 && (await errorCode(plain)) === 'forbidden', 'a plain user is refused: 403 forbidden').toBe(true)
    expect(plain.headers()['cache-control'] ?? '', 'the refusal cannot be cached').toContain('no-store')
    const noSecondStep = await ask((await login(apiCtx, 'nomfa')).access_token)
    expect(noSecondStep.status() === 403 && (await errorCode(noSecondStep)) === 'mfa_required', 'an administrator with no second step is refused: 403 mfa_required').toBe(true)
    // the control: the same body, from an administrator whose second step is OLD, passes both of those gates and meets the next (so the body is one the platform would take, and only the standing differs)
    const old = await adminToken(apiCtx, 'a')
    const wait = 31 - totpAgeSeconds(old)
    if (wait > 0) await sleep(wait * 1000)
    const stale = await ask(old)
    expect(stale.status() === 403 && (await errorCode(stale)) === 'mfa_stale', 'an administrator whose code is old gets as far as the freshness gate: 403 mfa_stale').toBe(true)
    expect((await revealRows()).length, 'none of the three wrote a row').toBe(rowsBefore)

    // THE SCREEN, for a plain user: the address is "not found" and nothing of the screen is on it
    const plainWin = await openPage(browser)
    try {
      const seen = logRequests(plainWin.page)
      await signIn(plainWin.page, user('s'))
      await plainWin.page.goto(BREAKGLASS_PATH)
      await expect(h1(plainWin.page, t('common.notFound.title')), 'the screen is "not found" for a plain user').toBeVisible()
      await expect(h1(plainWin.page, t('admin.breakglass.title'))).toHaveCount(0)
      await expect(bg.panel(plainWin.page)).toHaveCount(0)
      await expect(bg.accountId(plainWin.page)).toHaveCount(0)
      expect(seen.count('POST', BREAKGLASS_REVEAL_PATH) + seen.count('GET', /\/v1\/admin\/modules\/m3/), 'the page asked the platform for nothing of the break-glass').toBe(0)
    } finally {
      await plainWin.context.close()
    }

    // THE SCREEN, for the administrator with no second step: the gate asks it to set one up, and the screen is not behind it
    const noFactor = await openPage(browser)
    try {
      const seen = logRequests(noFactor.page)
      await signInAs(noFactor.page, 'nomfa')
      await noFactor.page.goto(BREAKGLASS_PATH)
      await expect(h1(noFactor.page, t('auth.mfa.enroll.title')), 'the gate asks for the second step to be set up').toBeVisible()
      await expect(h1(noFactor.page, t('admin.breakglass.title'))).toHaveCount(0)
      await expect(bg.panel(noFactor.page)).toHaveCount(0)
      await expect(bg.accountId(noFactor.page)).toHaveCount(0)
      expect(seen.count('POST', BREAKGLASS_REVEAL_PATH) + seen.count('GET', /\/v1\/admin\/modules\/m3/), 'the page asked the platform for nothing of the break-glass').toBe(0)
    } finally {
      await noFactor.context.close()
    }
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 6 the audit
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('THE AUDIT: each reveal has its request row and its revealed row in order, the refusals wrote nothing, and no row of the log or of its export holds the secret', async () => {
    expect(reveals, 'the file revealed four times: the reveal, Done, Back and the timer').toBe(4)
    const rows = await revealRows()
    const pairs: string[] = []
    for (let i = 0; i < reveals; i++) pairs.push('requested', 'revealed')
    expect(rows.map((r) => r.details['outcome']), 'the log holds, in order, a request and a revealed row for each reveal and nothing else (the refused attempts of this file wrote no row)').toEqual(pairs)
    expect(rows.every((r) => r.target_id === account.id && r.admin.id === fixtureAdmin('a').id), 'every row is this account, this administrator').toBe(true)
    expect(rows.filter((r) => r.details['outcome'] === 'failed').length, 'no reveal failed').toBe(0)

    // the log as JSON, the log of this action, and the export: none holds the secret
    expect(holdsCanary(JSON.stringify(rows)), 'the rows of the action hold no secret').toBe(false)
    expect(holdsCanary(JSON.stringify(await auditRows(apiCtx))), 'no row of the whole log holds the secret').toBe(false)
    const csv = await adm.get('/v1/admin/audit.csv')
    expect(csv.status(), 'the export is served').toBe(200)
    expect(holdsCanary(await csv.text()), 'the export holds no secret').toBe(false)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 7 module 3's own record
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test("MODULE 3'S OWN RECORD: module 3 wrote a credential_revealed event for each reveal, naming the administrator and never the secret, and the console's history says so in words", async () => {
    const { page } = win
    const events = await accountEvents(adm, 'm3', account.id)
    const revealed = events.filter((e) => e.action === 'credential_revealed')
    expect(revealed.length, "module 3's history has one credential_revealed event for each reveal").toBe(reveals)
    expect(revealed.every((e) => (e.reason ?? '').includes(fixtureAdmin('a').id)), "each event's reason names the administrator by id").toBe(true)
    expect(holdsCanary(JSON.stringify(events)), "module 3's own history holds no secret").toBe(false)

    // the console's history dialog for the account
    await page.goto('/admin/modules?section=accounts')
    await openSection(page, 'accounts')
    await showAccounts(page, 'm3', { owner: account.ownerId })
    const dialog = await openHistory(page, account.id)
    await expect(dialog.getByText(t('admin.modules.accounts.events.action.credential_revealed'), { exact: true }), 'the history says "credential revealed" for each reveal').toHaveCount(reveals)
    expect(await documentHolds(page, canaryPassword()), 'and the page holds no secret').toBe(false)
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()

    // the end of the file: the secret rested in no response but the reveals', and in no place of the page
    expect(await watch.holders(), 'over the whole file the secret was in the answers of the reveals and in no other response').toEqual(Array<string>(reveals).fill(`POST ${BREAKGLASS_REVEAL_PATH}`))
    expect(watch.requestsThatHeldIt(), 'no request carried it').toBe(0)
    expect(watch.consoleHits(), 'no console message or page error carried it').toBe(0)
  })
})
