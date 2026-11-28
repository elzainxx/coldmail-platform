// The users area of the admin console, driven through the REAL screens (Phase 7, chunk C13; decisions 8, 10 and 17 of Docs/phase-7-spec.md): list and search, the invitation, a user's page (credits, ledger, module 3,
// disable and enable). One administrator (`a`, at aal2) in ONE browser window for the whole file (support/admin-users-ui.ts says why), a SERIAL file because each test needs what the one before it left. The user it
// acts on is one this file INVITES (`e2e-users-<run>@example.test`): the stage's users are shared by every spec, so a grant, a disable or a module 3 change here must not touch them.
//
//   1  list and search     a stage user is found by a part of its address (capital letters do not matter, the part is a substring), a part nobody has says so, clearing the box brings the list back
//   2  invite              an empty address, a missing and a short reason are refused INLINE and nothing is sent; a double click is ONE request; the sentence, the row and the invitation mail; `user.invite` in the log
//   3  the invited person  opens the mailed link in a fresh browser, chooses a password and lands signed in (the first proof that a console-made user can use the app); `GET /v1/me` answers them
//   4  the same address    `already_exists` in words, one request, no second row, no second audit row
//   5  the user's page     account, the two balance rows, the ledger, module 3 as wanted against seen, recent jobs
//   6  every form          a missing or short reason is refused inline by every form of the page and sends nothing; the API refuses it too (`reason_required`)
//   7  grant               validation of the amount, a double click is ONE request, the sentence, the balance, the ledger row naming the administrator, `credits.grant`; on module 2 too
//   8  remove credits      the sentence, the balance, the ledger row, `ledger.adjustment`; asking for more than the balance is refused in words and writes nothing
//   9  module 3            enable with an end date (a past date is refused in the server's words), wanted against seen until it is in step, the sync list, disable, a second disable is a conflict; `m3.enable`, `m3.disable`
//   10 disable and enable  the user cannot use the app (the API answers 401 to the session, the browser ends it), enabled again they can; `user.disable`, `user.enable`
//
// Every ACTION asserts its audit row through support/audit.ts (the named administrator, the action, the target user, the reason); the log is read as administrator `b`. Module 3 is real in this stack, so the
// state words are polled until it has been seen in the wanted state (the reconcile loop runs every two seconds here).
// No assertion message here carries a token, a password, an invite link or an address: booleans and statuses.
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { admin, adminApi, errorCode } from './support/admin.ts'
import {
  adminNav,
  attachPageOnFailure,
  balanceRow,
  kindWord,
  meOf,
  meStatus,
  moduleName,
  openAdminArea,
  openApi,
  openPage,
  pageDate,
  signedNumber,
  track,
  userSignIn,
  valueOf,
  type OpenPage,
} from './support/admin-users-ui.ts'
import { auditMark, detailsHoldNoAddress, expectAudit, expectNoAudit } from './support/audit.ts'
import { escapeRegExp, fmt as formatNumber, runId } from './support/flows-data.ts'
import { h1 } from './support/flows-ui.ts'
import { actionLink, mailCount } from './support/mail.ts'
import { user } from './support/users.ts'

const RUN = runId()

/** The shared state of the serial tests: the administrator's window, the user this file invites, and that user's own window and API session. */
let win: OpenPage | undefined
let page: Page
let invited: { id: string; email: string; password: string; link: string } | undefined
let userWin: OpenPage | undefined
let userApi: APIRequestContext | undefined

const USERS_POST = /^\/v1\/admin\/users$/
const ANY_ADMIN_POST = /^\/v1\/admin\//

function invitedUser(): { id: string; email: string; password: string; link: string } {
  if (invited === undefined) throw new Error('the invitation test of this file did not pass: the tests after it act on the user it made')
  return invited
}

const alertIn = (scope: Locator, text: string) => scope.getByRole('alert').filter({ hasText: text })

/** The users list (a click on the admin navigation: a client-side move), settled. */
async function openList(): Promise<void> {
  await adminNav(page).getByRole('link', { name: t('admin.nav.users'), exact: true }).click()
  await expect(h1(page, t('admin.users.title'))).toBeVisible()
  await expect(page.getByRole('region', { name: t('admin.users.list.caption') })).toBeVisible()
  await expect(page.getByTestId(/^admin-user-row-/).first()).toBeVisible()
}

const searchBox = () => page.getByRole('searchbox', { name: t('admin.users.search.label'), exact: true })

/** The page of one user, reached the way a person does: the list, a search for the address, the link of the row. */
async function openDetail(email: string, id: string): Promise<void> {
  await openList()
  await searchBox().fill(email)
  const row = page.getByTestId(`admin-user-row-${id}`)
  await expect(row).toBeVisible()
  await row.getByRole('link', { name: email, exact: true }).click()
  await expect(h1(page, t('admin.users.detail.heading', { email }))).toBeVisible()
  await expect(page.getByTestId('admin-balance-row-m1')).toBeVisible()
  await expect(page.getByRole('status').filter({ hasText: t('common.loading') })).toHaveCount(0)
}

const formOf = (title: string) => page.getByRole('form', { name: title, exact: true })

/** The newest row of the ledger is the entry with this id, and it says these things. */
async function expectNewestLedgerRow(entryId: number | string, parts: string[]): Promise<void> {
  const rows = page.getByTestId(/^admin-ledger-row-/)
  await expect(rows.first(), 'the newest row of the ledger is the entry the administrator just made').toHaveAttribute('data-testid', `admin-ledger-row-${String(entryId)}`)
  for (const part of parts) await expect(rows.first()).toContainText(part)
}

/** What the platform says of a user's module 3 (the admin API, read as administrator a): used to wait until module 3 has been seen in the wanted state. */
async function m3Of(request: APIRequestContext, id: string): Promise<{ wanted: string; observed: string; converged: boolean }> {
  const a = await adminApi(request, 'a')
  return (await a.getJson<{ m3: { wanted: string; observed: string; converged: boolean } }>(`/v1/admin/users/${id}`)).m3
}

test.describe.serial('the users area of the admin console', () => {
  test.beforeAll(async ({ browser }) => {
    test.setTimeout(180_000)
    win = await openPage(browser)
    page = win.page
    await openAdminArea(page, 'a')
    await expect(h1(page, t('admin.users.title'))).toBeVisible()
  })

  test.afterEach(async ({}, testInfo) => {
    await attachPageOnFailure(win?.page, testInfo, 'the page of the administrator at the failure')
    await attachPageOnFailure(userWin?.page, testInfo, 'the page of the invited person at the failure')
  })

  test.afterAll(async () => {
    await userApi?.dispose().catch(() => undefined)
    await userWin?.context.close().catch(() => undefined)
    await win?.context.close().catch(() => undefined)
  })

  test('the list finds a user by a part of the address, capital letters do not matter, a part nobody has says so, and clearing the box brings the list back', async () => {
    const s = user('s')
    const local = s.email.split('@')[0] ?? ''
    const table = page.getByRole('region', { name: t('admin.users.list.caption') })
    await expect(table.getByRole('columnheader')).toHaveCount(6)
    for (const key of ['address', 'state', 'm1', 'm2', 'm3', 'jobs'] as const) {
      await expect(table.getByRole('columnheader', { name: t(`admin.users.col.${key}`), exact: true })).toBeVisible()
    }
    const rows = page.getByTestId(/^admin-user-row-/)
    await expect(rows.first()).toBeVisible()
    const all = await rows.count()
    expect(all, 'the list holds more than one user before a search').toBeGreaterThan(1)

    await test.step('the beginning of an address, in capital letters', async () => {
      await searchBox().fill(`${local}@`.toUpperCase())
      await expect(page.getByTestId(`admin-user-row-${s.id}`)).toBeVisible()
      // every row that does not hold the part is gone: this can only pass once the search was applied (the unfiltered list holds other users)
      await expect(rows.filter({ hasNotText: new RegExp(`${local}@`, 'i') })).toHaveCount(0)
      await expect(page.getByTestId(`admin-user-row-${s.id}`).getByText(t('admin.users.state.active'), { exact: true })).toBeVisible()
    })

    await test.step('a part from the middle of an address: the search is a substring', async () => {
      await searchBox().fill(local.slice(2).toUpperCase() + '@EXAM')
      await expect(page.getByTestId(`admin-user-row-${s.id}`)).toBeVisible()
      await expect(rows.filter({ hasNotText: new RegExp(`${local.slice(2)}@exam`, 'i') })).toHaveCount(0)
    })

    await test.step('a part nobody has: the page says which part found nothing', async () => {
      const nothing = `nobody-${RUN}-zzz`
      await searchBox().fill(nothing)
      await expect(page.getByText(t('admin.users.empty.search', { query: nothing }), { exact: true })).toBeVisible()
      await expect(rows).toHaveCount(0)
    })

    await test.step('the box emptied: the list is back', async () => {
      await searchBox().fill('')
      await expect(rows.nth(1), 'more than one user is listed again').toBeVisible()
    })
  })

  test('invite a new address: nothing is sent for an empty address or a missing or short reason; a double click is one request; the sentence, the row and the mail follow, and the log has the row', async ({ request }) => {
    test.setTimeout(180_000)
    const address = `e2e-users-${RUN}@example.test`
    const reasonText = `e2e invite ${RUN}`
    const net = track(page)
    const mark = await auditMark(request)
    const mailBefore = await mailCount(request, address)

    await openList()
    await page.getByRole('button', { name: t('admin.users.invite.button'), exact: true }).click()
    const dialog = page.getByRole('dialog', { name: t('admin.users.invite.title'), exact: true })
    await expect(dialog).toBeVisible()
    const email = dialog.getByLabel(t('admin.users.invite.email'), { exact: true })
    const reason = dialog.getByLabel(t('admin.users.reason.label'), { exact: true })
    const submit = dialog.getByRole('button', { name: t('admin.users.invite.submit'), exact: true })

    await test.step('nothing typed: both lines are shown inline, nothing is sent', async () => {
      await submit.click()
      await expect(alertIn(dialog, t('admin.users.invite.emailRequired'))).toBeVisible()
      await expect(alertIn(dialog, t('admin.users.reason.tooShort'))).toBeVisible()
      await expect(email).toHaveAttribute('aria-invalid', 'true')
      await expect(reason).toHaveAttribute('aria-invalid', 'true')
      await expect(dialog.getByTestId('reason-count')).toHaveText(t('admin.users.reason.count', { n: 0 }))
    })

    await test.step('a reason of two characters is too short: it says so, the counter follows what is typed, nothing is sent', async () => {
      await email.fill(address)
      await reason.fill('ab')
      await expect(dialog.getByTestId('reason-count')).toHaveText(t('admin.users.reason.count', { n: 2 }))
      await submit.click()
      await expect(alertIn(dialog, t('admin.users.reason.tooShort'))).toBeVisible()
      await expect(alertIn(dialog, t('admin.users.invite.emailRequired'))).toHaveCount(0)
      expect(net.requests('POST', USERS_POST), 'nothing was sent for an empty address, an empty reason or a short one').toBe(0)
    })

    await test.step('a valid invitation, confirmed with a double click: one request, the sentence, the row', async () => {
      await reason.fill(reasonText)
      const answered = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/v1/admin/users')
      await submit.dblclick()
      const res = await answered
      expect(res.status(), 'the invitation was accepted').toBe(201)
      const id = ((await res.json()) as { user: { id: string } }).user.id
      await expect(dialog.getByText(t('admin.users.invite.done', { email: address }), { exact: true })).toBeVisible()
      expect(net.requests('POST', USERS_POST), 'the double click made exactly one request').toBe(1)
      await dialog.getByRole('button', { name: t('admin.users.invite.close'), exact: true }).click()
      await expect(dialog).toBeHidden()

      const row = page.getByTestId(`admin-user-row-${id}`)
      await expect(row, 'the new user is in the list').toBeVisible()
      await expect(row.getByRole('link', { name: address, exact: true })).toBeVisible()
      await expect(row.getByText(t('admin.users.state.active'), { exact: true })).toBeVisible()
      invited = { id, email: address, password: `e2e-phrase-${RUN}-long-enough`, link: '' }
    })

    await test.step('the invitation mail arrives, and the log names the administrator and the user', async () => {
      invited = { ...invitedUser(), link: await actionLink(request, address, 'invite', { after: mailBefore }) }
      const rows = await expectAudit(request, { action: 'user.invite', admin: 'a', targetUser: invitedUser().id, reasonContains: reasonText, after: mark })
      expect(rows, 'one invitation, one row (the double click did not invite twice)').toHaveLength(1)
      expect(rows.every(detailsHoldNoAddress), 'the row holds no address').toBe(true)
      expect(rows[0]?.admin.display_name === admin('a').display_name, 'the row names the administrator by their name').toBe(true)
    })
  })

  test('the invited person opens the mailed link in a fresh browser, chooses a password and lands signed in: a user made by the console can use the app', async ({ browser, playwright }) => {
    test.setTimeout(120_000)
    const u = invitedUser()
    userWin = await openPage(browser)
    const p = userWin.page
    await p.goto(u.link)
    await expect(p).toHaveURL(/\/accept-invite$/)
    await expect(h1(p, t('auth.invite.title'))).toBeVisible()
    await p.getByLabel(t('auth.password.new'), { exact: true }).fill(u.password)
    await p.getByLabel(t('auth.password.confirm'), { exact: true }).fill(u.password)
    await p.getByRole('button', { name: t('auth.password.submit'), exact: true }).click()
    await expect(h1(p, t('dashboard.title'))).toBeVisible()
    await expect(p.getByText(t('common.signedInAs', { email: u.email }))).toBeVisible()
    await expect(p.getByTestId('balance-m1'), 'the dashboard shows the balances of a user with no credits').toBeVisible()

    // the same through the API: the platform knows the user, who is no administrator
    userApi = await openApi(playwright)
    const signedIn = await userSignIn(userApi, u)
    expect(signedIn.status, 'the password the invited person chose signs them in').toBe(200)
    expect(signedIn.accessToken !== null, 'and the platform answered an access token').toBe(true)
    const me = await meOf(userApi, signedIn.accessToken ?? '')
    expect(me.email === u.email, 'GET /v1/me names the invited address').toBe(true)
    expect(me.is_admin === true, 'a user the console invites is no administrator').toBe(false)
  })

  test('inviting the same address again says it already exists, in words: one request, no second row, no second record', async ({ request }) => {
    const u = invitedUser()
    const net = track(page)
    const mark = await auditMark(request)
    await openList()
    await page.getByRole('button', { name: t('admin.users.invite.button'), exact: true }).click()
    const dialog = page.getByRole('dialog', { name: t('admin.users.invite.title'), exact: true })
    await dialog.getByLabel(t('admin.users.invite.email'), { exact: true }).fill(u.email)
    await dialog.getByLabel(t('admin.users.reason.label'), { exact: true }).fill(`e2e invite again ${RUN}`)
    await dialog.getByRole('button', { name: t('admin.users.invite.submit'), exact: true }).click()
    await expect(alertIn(dialog, t('admin.users.invite.exists')), 'the page says the address already has an account').toBeVisible()
    await expect(dialog.getByText(t('admin.users.invite.done', { email: u.email }), { exact: true })).toHaveCount(0)
    expect(net.requests('POST', USERS_POST), 'one request was made, and it was refused').toBe(1)
    await expectNoAudit(request, { action: 'user.invite', targetUser: u.id, after: mark })
    await dialog.getByRole('button', { name: t('common.cancel'), exact: true }).click()
    await expect(dialog).toBeHidden()

    await searchBox().fill(`e2e-users-${RUN}`)
    await expect(page.getByTestId(/^admin-user-row-/).filter({ hasText: u.email }), 'the address is listed once').toHaveCount(1)
    await expect(page.getByTestId(/^admin-user-row-/)).toHaveCount(1)
  })

  test('the page of the invited user: account, the two balances, the ledger, module 3 as wanted against seen, and the jobs', async () => {
    const u = invitedUser()
    await openDetail(u.email, u.id)
    await expect(page.getByText(t('admin.users.state.active'), { exact: true }).first()).toBeVisible()
    await expect(page.getByText(/^Created /)).toBeVisible()
    await expect(page.getByRole('region', { name: t('admin.users.balances.caption') })).toBeVisible()
    const m1 = await balanceRow(page, 'm1')
    const m2 = await balanceRow(page, 'm2')
    expect(m1.available + m1.reserved + m2.available + m2.reserved, 'a user the console has just invited holds no credits').toBe(0)
    await expect(page.getByTestId('admin-balance-row-m1')).toContainText(moduleName('m1'))
    await expect(page.getByTestId('admin-balance-row-m2')).toContainText(moduleName('m2'))
    await expect(page.getByRole('region', { name: t('admin.users.ledger.caption') })).toBeVisible()
    await expect(valueOf(page, t('admin.users.m3.status'))).toHaveText(t('admin.users.m3.notEnabled'))
    await expect(valueOf(page, t('admin.users.m3.wanted')).getByText(t('admin.users.m3word.none'), { exact: true })).toBeVisible()
    await expect(valueOf(page, t('admin.users.m3.converged')).getByText(t('admin.users.sync.notInStep'), { exact: true })).toBeVisible()
    await expect(page.getByText(t('admin.users.jobs.empty'), { exact: true })).toBeVisible()
    await expect(page.getByRole('link', { name: t('admin.users.detail.back'), exact: true })).toBeVisible()
  })

  test('every form of the page refuses a missing or a short reason inline and sends nothing, and the API refuses it too', async ({ request }) => {
    test.setTimeout(120_000)
    const u = invitedUser()
    const net = track(page)
    const forms = [
      { title: t('admin.users.grant.title'), submit: t('admin.users.grant.submit'), amount: true },
      { title: t('admin.users.adjust.title'), submit: t('admin.users.adjust.submit'), amount: true },
      { title: t('admin.users.m3.enableTitle'), submit: t('admin.users.m3.enableSubmit'), amount: false },
      { title: t('admin.users.m3.disableTitle'), submit: t('admin.users.m3.disableSubmit'), amount: false },
      { title: t('admin.users.disable.title'), submit: t('admin.users.disable.submit'), amount: false },
    ]
    for (const f of forms) {
      await test.step(`${f.title}: no reason, then two characters`, async () => {
        const form = formOf(f.title)
        await expect(form).toBeVisible()
        if (f.amount) await form.getByLabel(t('admin.users.credits.amount'), { exact: true }).fill('10')
        const reason = form.getByLabel(t('admin.users.reason.label'), { exact: true })
        await reason.fill('')
        await form.getByRole('button', { name: f.submit, exact: true }).click()
        await expect(alertIn(form, t('admin.users.reason.tooShort'))).toBeVisible()
        await expect(reason).toHaveAttribute('aria-invalid', 'true')
        await reason.fill('ab')
        await expect(form.getByTestId('reason-count')).toHaveText(t('admin.users.reason.count', { n: 2 }))
        await form.getByRole('button', { name: f.submit, exact: true }).click()
        await expect(alertIn(form, t('admin.users.reason.tooShort'))).toBeVisible()
        await reason.fill('')
      })
    }
    expect(net.requests('POST', ANY_ADMIN_POST), 'no form sent anything').toBe(0)

    // the page is not the only wall: the platform refuses a reason of two characters as well, and changes nothing
    const mark = await auditMark(request)
    const a = await adminApi(request, 'a')
    const refused = await a.post(`/v1/admin/users/${u.id}/disable`, { reason: 'ab' })
    expect(refused.status(), 'the platform refuses a short reason').toBe(400)
    expect(await errorCode(refused), 'with the word for it').toBe('reason_required')
    await expectNoAudit(request, { action: 'user.disable', targetUser: u.id, after: mark })
  })

  test('grant credits: the amount is checked, a double click is one request, and the sentence, the balance, the ledger row and the log all say what was done', async ({ request }) => {
    test.setTimeout(180_000)
    const u = invitedUser()
    const net = track(page)
    const mark = await auditMark(request)
    const grant = formOf(t('admin.users.grant.title'))
    const amount = grant.getByLabel(t('admin.users.credits.amount'), { exact: true })
    const reason = grant.getByLabel(t('admin.users.reason.label'), { exact: true })
    const submit = grant.getByRole('button', { name: t('admin.users.grant.submit'), exact: true })
    const reasonText = `e2e grant ${RUN}`

    await test.step('amounts the platform would never take are refused inline before anything is sent', async () => {
      await reason.fill(reasonText)
      for (const bad of ['0', '1,500', '12.5', 'many', '']) {
        await amount.fill(bad)
        await submit.click()
        await expect(alertIn(grant, t('admin.users.credits.amountInvalid')), 'a bad amount is explained').toBeVisible()
        await expect(amount).toHaveAttribute('aria-invalid', 'true')
      }
      expect(net.requests('POST', /\/credits\/grant$/), 'nothing was sent').toBe(0)
    })

    const before = await balanceRow(page, 'm1')
    await test.step('1,500 credits on module 1, confirmed with a double click', async () => {
      await amount.fill('1500')
      const answered = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === `/v1/admin/users/${u.id}/credits/grant`)
      await submit.dblclick()
      const res = await answered
      expect([200, 201], 'the grant was accepted').toContain(res.status())
      const body = (await res.json()) as { entry: { id: number | string }; balance: { available: number; reserved: number } }
      expect(body.balance.available, 'the answer holds the new balance').toBe(before.available + 1500)
      await expect(grant.getByRole('status')).toHaveText(
        t('admin.users.grant.done', { amount: formatNumber(1500), module: moduleName('m1'), available: formatNumber(body.balance.available), reserved: formatNumber(body.balance.reserved) }),
      )
      expect(net.requests('POST', /\/credits\/grant$/), 'the double click made exactly one request').toBe(1)
      await expect(page.getByTestId('admin-balance-row-m1').getByRole('cell').first()).toHaveText(formatNumber(before.available + 1500))
      await expectNewestLedgerRow(body.entry.id, [kindWord('grant'), signedNumber(1500), admin('a').display_name, reasonText])
      await expect(amount, 'the form is emptied for the next grant').toHaveValue('')
    })

    await test.step('250 credits on module 2: the module is the one chosen', async () => {
      const m2Before = await balanceRow(page, 'm2')
      await grant.getByLabel(t('admin.users.credits.module'), { exact: true }).selectOption('m2')
      await amount.fill('250')
      await reason.fill(`${reasonText} m2`)
      await submit.click()
      await expect(grant.getByRole('status')).toContainText(moduleName('m2'))
      await expect(page.getByTestId('admin-balance-row-m2').getByRole('cell').first()).toHaveText(formatNumber(m2Before.available + 250))
      expect((await balanceRow(page, 'm1')).available, 'module 1 was not touched by the module 2 grant').toBe(before.available + 1500)
    })

    await test.step('the log has a row per grant, naming the administrator and the user, with no address in it', async () => {
      const rows = await expectAudit(request, { action: 'credits.grant', admin: 'a', targetUser: u.id, reasonContains: reasonText, after: mark })
      expect(rows, 'two grants, two rows').toHaveLength(2)
      expect(rows.map((r) => Number(r.details['credits_added'])).sort((x, y) => y - x), 'the rows say how many credits were added').toEqual([1500, 250])
      expect(rows.every(detailsHoldNoAddress), 'no row holds an address').toBe(true)
      expect(rows.every((r) => r.admin.display_name === admin('a').display_name), 'every row names the administrator by their name').toBe(true)
    })
  })

  test('remove credits: the sentence, the balance, the ledger row and the log say what was removed; asking for more than the balance is refused in words and changes nothing', async ({ request }) => {
    test.setTimeout(180_000)
    const u = invitedUser()
    const net = track(page)
    const mark = await auditMark(request)
    const form = formOf(t('admin.users.adjust.title'))
    const amount = form.getByLabel(t('admin.users.credits.amount'), { exact: true })
    const reason = form.getByLabel(t('admin.users.reason.label'), { exact: true })
    const submit = form.getByRole('button', { name: t('admin.users.adjust.submit'), exact: true })
    const reasonText = `e2e remove ${RUN}`
    const before = await balanceRow(page, 'm1')

    await test.step('400 credits are removed from module 1', async () => {
      await amount.fill('400')
      await reason.fill(reasonText)
      const answered = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === `/v1/admin/users/${u.id}/credits/adjust`)
      await submit.dblclick()
      const res = await answered
      expect([200, 201], 'the removal was accepted').toContain(res.status())
      const body = (await res.json()) as { entry: { id: number | string }; balance: { available: number; reserved: number } }
      await expect(form.getByRole('status')).toHaveText(
        t('admin.users.adjust.done', { amount: formatNumber(400), module: moduleName('m1'), available: formatNumber(before.available - 400), reserved: formatNumber(before.reserved) }),
      )
      expect(net.requests('POST', /\/credits\/adjust$/), 'the double click made exactly one request').toBe(1)
      await expect(page.getByTestId('admin-balance-row-m1').getByRole('cell').first()).toHaveText(formatNumber(before.available - 400))
      await expectNewestLedgerRow(body.entry.id, [kindWord('adjustment'), signedNumber(-400), admin('a').display_name, reasonText])
    })

    await test.step('the log has the row the database writes for a removal', async () => {
      const rows = await expectAudit(request, { action: 'ledger.adjustment', admin: 'a', targetUser: u.id, reasonContains: reasonText, after: mark })
      expect(rows, 'one removal, one row').toHaveLength(1)
      expect(rows.every(detailsHoldNoAddress), 'the row holds no address').toBe(true)
    })

    await test.step('more than the balance: the page says how much the user has, and nothing changes', async () => {
      const available = before.available - 400
      const asked = available + 4000
      const refusedReason = `e2e remove too much ${RUN}`
      const refusedMark = await auditMark(request)
      await amount.fill(String(asked))
      await reason.fill(refusedReason)
      await submit.click()
      // the line with the user's own numbers when the platform gives them (details available and needed), the plain line when it does not: both are the catalogue's
      const withNumbers = escapeRegExp(t('error.conflict.insufficient_credits', { available: '@A@', needed: '@N@' }))
        .replaceAll('@A@', '[\\d,]+')
        .replaceAll('@N@', '[\\d,]+')
      const plain = escapeRegExp(t('error.conflict.insufficient_credits.plain'))
      const refusal = form.getByRole('alert')
      await expect(refusal, 'the refusal is in the catalogue\'s words').toContainText(new RegExp(`${withNumbers}|${plain}`))
      const said = await refusal.innerText()
      if (!said.includes(t('error.conflict.insufficient_credits.plain'))) {
        expect(said.includes(formatNumber(available)) && said.includes(formatNumber(asked)), 'the refusal names what the user has and what was asked').toBe(true)
      }
      expect((await balanceRow(page, 'm1')).available, 'the balance did not move').toBe(available)
      await expectNoAudit(request, { action: 'ledger.adjustment', targetUser: u.id, reasonContains: refusedReason, after: refusedMark })
    })
  })

  test('module 3: enable with an end date, wanted against seen until module 3 is in step, the sync list, disable, and a second disable is a conflict', async ({ request }) => {
    test.setTimeout(300_000)
    const u = invitedUser()
    const mark = await auditMark(request)
    const enable = formOf(t('admin.users.m3.enableTitle'))
    const until = enable.getByLabel(t('admin.users.m3.untilLabel'))
    const reason = enable.getByLabel(t('admin.users.reason.label'), { exact: true })
    const submit = enable.getByRole('button', { name: t('admin.users.m3.enableSubmit'), exact: true })
    const reasonText = `e2e module 3 on ${RUN}`

    await test.step('an end date in the past is refused in the platform\'s words and nothing is enabled', async () => {
      await until.fill('2020-01-01T00:00')
      await reason.fill(`${reasonText} past`)
      await submit.click()
      await expect(enable.getByText(t('error.validation_failed.not_in_the_future'), { exact: true })).toBeVisible()
      await expect(valueOf(page, t('admin.users.m3.status'))).toHaveText(t('admin.users.m3.notEnabled'))
    })
    await expectNoAudit(request, { action: 'm3.enable', targetUser: u.id, after: mark })

    const end = new Date(Date.now() + 30 * 24 * 3600 * 1000)
    end.setUTCSeconds(0, 0)
    const local = end.toISOString().slice(0, 16)
    const endShown = await pageDate(page, `${local}:00Z`)
    await test.step('enabled until a date: the sentence, the entitlement, what is wanted, and the ledger row', async () => {
      await until.fill(local)
      await reason.fill(reasonText)
      await submit.click()
      await expect(enable.getByRole('status')).toHaveText(t('admin.users.m3.enableDoneUntil', { email: u.email, date: endShown }))
      await expect(valueOf(page, t('admin.users.m3.status'))).toContainText(t('admin.users.m3.until', { date: endShown }))
      await expect(valueOf(page, t('admin.users.m3.wanted')).getByText(t('admin.users.m3word.active'), { exact: true })).toBeVisible()
      const rows = page.getByTestId(/^admin-ledger-row-/)
      await expect(rows.first()).toContainText(kindWord('m3_enable'))
      await expect(rows.first()).toContainText(admin('a').display_name)
      await expect(rows.first()).toContainText(reasonText)
    })

    await test.step('module 3 is seen in the wanted state: the page says Active and In step', async () => {
      await expect
        .poll(async () => (await m3Of(request, u.id)).converged, { message: 'module 3 was seen active at the wanted version', timeout: 90_000, intervals: [1000, 2000] })
        .toBe(true)
      await openDetail(u.email, u.id)
      await expect(valueOf(page, t('admin.users.m3.wanted')).getByText(t('admin.users.m3word.active'), { exact: true })).toBeVisible()
      await expect(valueOf(page, t('admin.users.m3.observed')).getByText(t('admin.users.m3word.active'), { exact: true })).toBeVisible()
      await expect(valueOf(page, t('admin.users.m3.converged')).getByText(t('admin.users.sync.inStep'), { exact: true })).toBeVisible()
      await expect(valueOf(page, t('admin.users.m3.status'))).toContainText(t('admin.users.m3.until', { date: endShown }))
    })

    await test.step('the sync list names the user once the box that hides the users in step is cleared', async () => {
      await openList()
      const only = page.getByRole('checkbox', { name: t('admin.users.sync.only'), exact: true })
      await expect(only).toBeChecked()
      await only.uncheck()
      const row = page.getByTestId(`admin-m3sync-row-${u.id}`)
      await expect(row).toBeVisible()
      await expect(row.getByText(t('admin.users.m3word.active'), { exact: true }).first()).toBeVisible()
      await expect(row.getByText(t('admin.users.sync.inStep'), { exact: true })).toBeVisible()
      await only.check()
      await expect(page.getByTestId(`admin-m3sync-row-${u.id}`), 'a user in step is not in the list of those who are not').toHaveCount(0)
    })

    await openDetail(u.email, u.id)
    const disable = formOf(t('admin.users.m3.disableTitle'))
    const disableReason = `e2e module 3 off ${RUN}`
    await test.step('disabled: the sentence, what is wanted, and in step again once module 3 was seen suspended', async () => {
      await disable.getByLabel(t('admin.users.reason.label'), { exact: true }).fill(disableReason)
      await disable.getByRole('button', { name: t('admin.users.m3.disableSubmit'), exact: true }).click()
      await expect(disable.getByRole('status')).toHaveText(t('admin.users.m3.disableDone', { email: u.email }))
      await expect(valueOf(page, t('admin.users.m3.status'))).toHaveText(t('admin.users.m3.notEnabled'))
      await expect(valueOf(page, t('admin.users.m3.wanted')).getByText(t('admin.users.m3word.suspended'), { exact: true })).toBeVisible()
      await expect
        .poll(async () => (await m3Of(request, u.id)).converged, { message: 'module 3 was seen suspended at the wanted version', timeout: 90_000, intervals: [1000, 2000] })
        .toBe(true)
      await openDetail(u.email, u.id)
      await expect(valueOf(page, t('admin.users.m3.observed')).getByText(t('admin.users.m3word.suspended'), { exact: true })).toBeVisible()
      await expect(valueOf(page, t('admin.users.m3.converged')).getByText(t('admin.users.sync.inStep'), { exact: true })).toBeVisible()
    })

    await test.step('a second disable has nothing to disable: the conflict is in words and writes nothing', async () => {
      const again = formOf(t('admin.users.m3.disableTitle'))
      await again.getByLabel(t('admin.users.reason.label'), { exact: true }).fill(`${disableReason} again`)
      await again.getByRole('button', { name: t('admin.users.m3.disableSubmit'), exact: true }).click()
      await expect(alertIn(again, t('admin.users.m3.disableConflict'))).toBeVisible()
    })

    await test.step('the log has one row for each change, naming the administrator and the user', async () => {
      const on = await expectAudit(request, { action: 'm3.enable', admin: 'a', targetUser: u.id, reasonContains: reasonText, after: mark })
      expect(on, 'one enable, one row (the refused one wrote none)').toHaveLength(1)
      const off = await expectAudit(request, { action: 'm3.disable', admin: 'a', targetUser: u.id, reasonContains: disableReason, after: mark })
      expect(off, 'one disable, one row (the conflict wrote none)').toHaveLength(1)
      expect([...on, ...off].every(detailsHoldNoAddress), 'no row holds an address').toBe(true)
    })
  })

  test('disable the user: they cannot use the app any more, the list says so; enable them: they can again', async ({ request, playwright }) => {
    test.setTimeout(300_000)
    const u = invitedUser()
    const uw = userWin
    const uApi = userApi
    if (uw === undefined || uApi === undefined) throw new Error('the invited person\'s window was not opened by the test before: this test needs it')
    const reasonOff = `e2e disable ${RUN}`
    const reasonOn = `e2e enable ${RUN}`

    // the control of what follows: before the disable the user's session is accepted
    const live = await userSignIn(uApi, u)
    expect(live.status, 'the active user signs in').toBe(200)
    expect(await meStatus(uApi, live.accessToken ?? ''), 'and the API accepts the session').toBe(200)

    await openDetail(u.email, u.id)
    const net = track(page)
    const mark = await auditMark(request)

    await test.step('disabled by the administrator: the page shows the state and offers the way back', async () => {
      const off = formOf(t('admin.users.disable.title'))
      await off.getByLabel(t('admin.users.reason.label'), { exact: true }).fill(reasonOff)
      await off.getByRole('button', { name: t('admin.users.disable.submit'), exact: true }).click()
      await expect(formOf(t('admin.users.enable.title')), 'the enable form replaces the disable form').toBeVisible()
      await expect(page.getByText(t('admin.users.state.disabled'), { exact: true }).first()).toBeVisible()
      await expect(formOf(t('admin.users.disable.title'))).toHaveCount(0)
      await expectAudit(request, { action: 'user.disable', admin: 'a', targetUser: u.id, reasonContains: reasonOff, after: mark })
    })

    await test.step('the list says Disabled', async () => {
      await openList()
      await searchBox().fill(u.email)
      await expect(page.getByTestId(`admin-user-row-${u.id}`).getByText(t('admin.users.state.disabled'), { exact: true })).toBeVisible()
    })

    await test.step('the user cannot use the app: the API refuses their session, and the browser ends it', async () => {
      const refusedApi = await openApi(playwright)
      const attempt = await userSignIn(refusedApi, u)
      if (attempt.status === 200) expect(await meStatus(refusedApi, attempt.accessToken ?? ''), 'a disabled user\'s session is refused by the user API').toBe(401)
      else expect(attempt.status, 'or the sign in itself is refused').toBeGreaterThanOrEqual(400)
      // the old session, still held by the page they had open: the next thing the app asks is refused and the app ends the session
      await uw.page.reload()
      await expect(h1(uw.page, t('auth.signIn.title')), 'the app shows the sign-in page, not the user\'s data').toBeVisible()
      await expect(h1(uw.page, t('dashboard.title'))).toHaveCount(0)
      await expect(uw.page.getByText(t('common.signedInAs', { email: u.email }))).toHaveCount(0)
      await expect(uw.page.getByTestId('balance-m1')).toHaveCount(0)
      // signing in again through the screen leads nowhere either
      await uw.page.getByLabel(t('auth.field.email'), { exact: true }).fill(u.email)
      await uw.page.getByLabel(t('auth.field.password'), { exact: true }).fill(u.password)
      const loginAnswer = uw.page.waitForResponse((r) => new URL(r.url()).pathname === '/session/login')
      const refusedByApi = uw.page.waitForResponse((r) => new URL(r.url()).pathname === '/v1/me' && r.status() === 401, { timeout: 30_000 }).then(() => true, () => false)
      await uw.page.getByRole('button', { name: t('auth.signIn.submit'), exact: true }).click()
      const answered = (await loginAnswer).status()
      if (answered === 200) expect(await refusedByApi, 'the API refused the signed-in user\'s first question').toBe(true)
      await expect(uw.page.getByText(t('auth.notice.sessionEnded'), { exact: true }).or(uw.page.getByRole('alert')).first()).toBeVisible()
      await expect(h1(uw.page, t('auth.signIn.title'))).toBeVisible()
      await expect(h1(uw.page, t('dashboard.title'))).toHaveCount(0)
      await refusedApi.dispose()
    })

    await test.step('enable again: a missing reason is refused inline, then the user is active', async () => {
      await openDetail(u.email, u.id)
      const on = formOf(t('admin.users.enable.title'))
      await on.getByRole('button', { name: t('admin.users.enable.submit'), exact: true }).click()
      await expect(alertIn(on, t('admin.users.reason.tooShort'))).toBeVisible()
      expect(net.requests('POST', /\/enable$/), 'the empty reason was not sent').toBe(0)
      await on.getByLabel(t('admin.users.reason.label'), { exact: true }).fill(reasonOn)
      await on.getByRole('button', { name: t('admin.users.enable.submit'), exact: true }).click()
      await expect(formOf(t('admin.users.disable.title')), 'the disable form is back').toBeVisible()
      await expect(formOf(t('admin.users.enable.title'))).toHaveCount(0)
      const rows = await expectAudit(request, { action: 'user.enable', admin: 'a', targetUser: u.id, reasonContains: reasonOn, after: mark })
      expect(rows.every(detailsHoldNoAddress), 'the row holds no address').toBe(true)
    })

    await test.step('the user can use the app again: the API accepts them and the browser signs them in', async () => {
      const back = await userSignIn(uApi, u)
      expect(back.status).toBe(200)
      expect(await meStatus(uApi, back.accessToken ?? ''), 'the API accepts the session again').toBe(200)
      await uw.page.getByLabel(t('auth.field.email'), { exact: true }).fill(u.email)
      await uw.page.getByLabel(t('auth.field.password'), { exact: true }).fill(u.password)
      await uw.page.getByRole('button', { name: t('auth.signIn.submit'), exact: true }).click()
      await expect(h1(uw.page, t('dashboard.title'))).toBeVisible()
      await expect(uw.page.getByText(t('common.signedInAs', { email: u.email }))).toBeVisible()
    })
  })
})
