// The panic switch and the kill switches on the real stack (Phase 8, chunk B1, the console's half). The screens are /admin/switches, the bar on every admin page, and the user app's banner. The modules are the
// REAL ones, and so is the platform's reconcile loop: a switch thrown here halts module 1, module 2 and module 3 through their own operator APIs, and a release puts them back.
//
//   1  QUIET        nothing is engaged: the API and the page agree, every module runs, the controls are there, the page is photographed
//   2  PANIC        ENGAGED through the screen: no reason, no word, the wrong word (any case but capitals) are each refused where they are typed and send NOTHING; then a reason and PANIC: the platform holds the
//                   switch with the administrator's name and reason, and all three modules are HALTED and CONFIRMED (the badge says so, the API says `converged`, and module 1's own setting is at accept_and_defer)
//   3  THE BAR      every page of the admin navigation shows the one bar while the panic switch is engaged
//   4  USER APP     a user who prepares a job sees the calm banner, Start is off, the preview still works; the platform itself refuses a confirm (`503 platform_halted`, Retry-After 30), holds nothing and
//                   leaves the job previewed; GET /v1/me names the three modules
//   5  RELEASE      needs a reason alone (no word); the modules are put back (module 1's override is cleared), the bar goes, and the user app's banner goes by itself and Start is on again
//   6  KILL SWITCH  of module 2 only: the page and the bar name module 2; a send job's confirm is refused while a verification (module 1) is accepted and finishes; GET /v1/me names module 2 alone;
//                   then released
//   7  AUDIT        every engage and release is a row of the audit log under the administrator, with the reason, on the API and on the Audit log screen
//   8  A PLAIN USER sees no Panic switch link, and the address is "not found" (the control: the administrator has both)
//
// THE ADMINISTRATOR is admin `a`, signed in ONCE in `beforeAll` (one code); the user is user `a`, signed in once in a window of its own. Whatever a failed test left engaged is released in `afterAll`, and the
// jobs the spec made are put away.
//
// NOT CHECKED HERE: that a module's pause is lossless (the harness's three scopes prove it at the modules' sinks); the pace of the polling (a unit test of the page does, with a fake clock); a second platform
// instance seeing a switch within a second.
import { expect, test, type APIRequestContext, type APIResponse, type Locator, type Page } from '@playwright/test'
import type { M1DialList } from '../src/api/adminTypesM1.ts'
import type { SwitchesView } from '../src/api/adminTypesSwitches.ts'
import { t } from '../src/copy/index.ts'
import { ADMIN_NAV_ITEMS } from '../src/shell/navItems.ts'
import { admin as fixtureAdmin, adminApi, type AdminApi } from './support/admin.ts'
import { expectAudit } from './support/audit.ts'
import { expectNoA11yViolations } from './support/axe.ts'
import { createSendDraft, createVerifyDraft, endJob, finishedVerifyJob, getBalances, getJob, previewJob } from './support/cross-api.ts'
import { csv, csvFile, recipients } from './support/data.ts'
import { escapeRegExp, runId } from './support/flows-data.ts'
import { chooseCsv, goTo, h1, h2, signIn } from './support/flows-ui.ts'
import { type OpenPage, type RequestLog, chooseTheme, dialogNamed, logRequests, openAdminArea, openApi, openPage } from './support/modules-ui.ts'
import { shot } from './support/shots.ts'
import { bearer, ready, user, type Session } from './support/users.ts'

test.describe.configure({ mode: 'serial', timeout: 300_000 })

const RUN = runId()
const ADMIN = 'E2E Admin A'
const MARKER = `e2e switches ${RUN}`
/** The word typed to engage a switch (the panic switch and every kill switch). */
const WORD = 'PANIC'
const SWITCHES = '/v1/admin/switches'
/** A module halts and confirms within a few passes of the platform's reconcile (5 seconds apart by default); this is generous. */
const CONVERGE_MS = 120_000

let win: OpenPage
let userWin: OpenPage
let apiCtx: APIRequestContext
let userCtx: APIRequestContext
let adm: AdminApi
let log: RequestLog
let session: Session
/** the jobs the spec made, put away in afterAll */
const jobs: string[] = []

const read = (): Promise<SwitchesView> => adm.getJson<SwitchesView>(SWITCHES)
/** "Module 2 (send through our servers)" and "Module 2". */
const fullName = (m: string): string => t(`admin.modules.name.${m as 'm1'}`)
const shortName = (m: string): string => t(`admin.modules.short.${m as 'm1'}`)

/** The state of one switch as the API holds it. */
async function switchOf(name: string): Promise<SwitchesView['switches'][number]> {
  const row = (await read()).switches.find((s) => s.name === name)
  if (row === undefined) throw new Error(`the platform lists no switch '${name}'`)
  return row
}

/** Waits until nothing is asked of any module any more: no switch engaged, every module back and confirmed. */
async function waitQuiet(): Promise<void> {
  await expect
    .poll(async () => (await read()).modules.every((m) => !m.halted && m.converged), { message: 'every module is put back and confirmed', timeout: CONVERGE_MS, intervals: [1_000, 2_000, 3_000] })
    .toBe(true)
}

/** Module 1's own setting that halts it, as the console's route shows it. */
async function frontdoor(): Promise<{ value: unknown; source: string }> {
  const list = await adm.getJson<M1DialList>('/v1/admin/modules/m1/config')
  const dial = list.items.find((d) => d.key === 'frontdoor_mode')
  if (dial === undefined) throw new Error("module 1's settings have no frontdoor_mode")
  return { value: dial.value, source: dial.source }
}

const panicCard = (page: Page): Locator => page.getByTestId('switch-panic')
const moduleCard = (page: Page, m: string): Locator => page.getByTestId(`switch-module-${m}`)
const summary = (page: Page): Locator => page.getByRole('status', { name: t('admin.switches.summary.region'), exact: true })
const bar = (page: Page): Locator => page.getByTestId('switches-bar')

/**
 * The dialog of a switch move. With `refusals`, first the tries that must be refused where they are typed and send nothing (no reason, no word, a wrong word, a reason of two characters); then the right
 * ones. Returns once the dialog is gone.
 */
async function throwSwitch(page: Page, kind: 'panic' | 'kill', action: 'engage' | 'release', module: string, reason: string, options: { refusals?: boolean } = {}): Promise<void> {
  const short = kind === 'panic' ? '' : shortName(module)
  const label = kind === 'panic' ? t(`admin.switches.${action}.panic`) : t(`admin.switches.${action}.kill`, { module: short })
  await page.getByRole('button', { name: label, exact: true }).click()
  const title = kind === 'panic' ? t(`admin.switches.dialog.${action}.panic`) : t(`admin.switches.dialog.${action}.kill`, { module: short })
  const dialog = dialogNamed(page, title)
  await expect(dialog).toBeVisible()
  const go = dialog.getByRole('button', { name: kind === 'panic' ? t(`admin.switches.go.${action}.panic`) : t(`admin.switches.go.${action}.kill`, { module: short }), exact: true })
  const typed = dialog.getByLabel(t('admin.switches.confirm.label', { word: WORD }), { exact: true })
  const reasonBox = dialog.getByLabel(t('admin.modules.reason.label'), { exact: true })
  const path = new RegExp(`${SWITCHES}/(panic|kill_m[123])/(engage|release)$`)
  const mismatch = dialog.getByText(t('admin.switches.confirm.mismatch', { word: WORD }), { exact: true })
  const tooShort = dialog.getByText(t('admin.modules.reason.tooShort'), { exact: true })
  if (action === 'release') await expect(typed, 'releasing asks for no typed word').toHaveCount(0)
  if (options.refusals === true) {
    const before = log.count('POST', path)
    // nothing at all: the reason is refused (and, for an engage, the word)
    await go.click()
    await expect(tooShort, 'no reason is refused where it is typed').toBeVisible()
    if (action === 'engage') await expect(mismatch, 'no typed word is refused where it is typed').toBeVisible()
    expect(log.count('POST', path), 'nothing was sent without a reason').toBe(before)
    if (action === 'engage') {
      // a good reason and a word that is not PANIC
      await reasonBox.fill(reason)
      for (const wrong of ['panic', 'Panic', 'PANI', 'PANIC!', 'STOP']) {
        await typed.fill(wrong)
        await go.click()
        await expect(mismatch, `"${wrong}" is not the word`).toBeVisible()
        expect(log.count('POST', path), `nothing was sent for the word "${wrong}"`).toBe(before)
      }
      await typed.fill(WORD)
    }
    // a reason of two characters is refused too
    await reasonBox.fill('ab')
    await go.click()
    await expect(tooShort, 'a reason of two characters is refused').toBeVisible()
    expect(log.count('POST', path), 'nothing was sent for a reason of two characters').toBe(before)
  }
  await reasonBox.fill(reason)
  if (action === 'engage') await typed.fill(WORD)
  await go.click()
  await expect(dialog, 'the dialog closed: the platform took the change').toBeHidden()
}

/** The user's confirm of a previewed job, made by hand: the answer, whatever it is (the platform's refusal is the rule; the screen's banner is a courtesy). */
async function confirmByHand(jobId: string, fingerprint: string, key: string): Promise<APIResponse> {
  return userCtx.post(`/v1/jobs/${jobId}/confirm`, { headers: { ...bearer(session), 'Idempotency-Key': key }, data: { fingerprint } })
}

async function codeOf(res: APIResponse): Promise<string | undefined> {
  try {
    return ((await res.json()) as { error?: { code?: string } }).error?.code
  } catch {
    return undefined
  }
}

async function meOf(): Promise<{ halted?: boolean; halted_modules?: string[] }> {
  const res = await userCtx.get('/v1/me', { headers: bearer(session) })
  expect(res.status(), 'GET /v1/me answered').toBe(200)
  return (await res.json()) as { halted?: boolean; halted_modules?: string[] }
}

test.describe('the panic switch and the kill switches', () => {
  test.beforeAll(async ({ browser, playwright }) => {
    test.setTimeout(300_000)
    apiCtx = await openApi(playwright)
    userCtx = await openApi(playwright)
    win = await openPage(browser)
    userWin = await openPage(browser)
    log = logRequests(win.page)
    // one sign in and one code for the whole file; then the same administrator's API token (the access token of a session that is already aal2 is never ended by another sign in)
    await openAdminArea(win.page, 'a', '/admin/switches', t('admin.switches.title'))
    adm = await adminApi(apiCtx, 'a')
    session = await ready(userCtx, 'a')
    await signIn(userWin.page, user('a'))
    // a known start: nothing engaged (a stack that was used before this file, or a failed earlier run)
    for (const s of (await read()).switches.filter((x) => x.engaged)) await adm.postJson(`${SWITCHES}/${s.name}/release`, { reason: 'e2e start: put back whatever was left engaged' })
    await waitQuiet()
  })

  test.afterAll(async () => {
    test.setTimeout(240_000)
    const failed: string[] = []
    try {
      for (const s of (await read()).switches.filter((x) => x.engaged)) await adm.postJson(`${SWITCHES}/${s.name}/release`, { reason: 'e2e end: put back what a test left engaged' })
      await waitQuiet()
    } catch {
      failed.push('the switches')
    }
    for (const id of jobs) await endJob(userCtx, session, id)
    await win?.context.close().catch(() => undefined)
    await userWin?.context.close().catch(() => undefined)
    await apiCtx?.dispose().catch(() => undefined)
    await userCtx?.dispose().catch(() => undefined)
    expect(failed, 'everything a test of this file changed was put back').toEqual([])
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 1 quiet
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('1  QUIET: no switch is engaged, the page and the API say the same, every module runs, and the controls are there', async () => {
    const { page } = win
    await expect(h1(page, t('admin.switches.title'))).toBeVisible()
    const api = await read()
    expect(api.switches.map((s) => s.name), 'the four switches that exist for ever').toEqual(['panic', 'kill_m1', 'kill_m2', 'kill_m3'])
    expect(api.switches.every((s) => !s.engaged), 'nothing is engaged').toBe(true)
    expect(api.modules.map((m) => m.module), 'the three modules').toEqual(['m1', 'm2', 'm3'])
    expect(api.modules.every((m) => m.configured && !m.halted && m.converged), 'every module is configured, running and confirmed').toBe(true)
    await expect(summary(page)).toHaveText(t('admin.switches.summary.clear'))
    await expect(panicCard(page).getByText(t('admin.switches.state.off'), { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: t('admin.switches.engage.panic'), exact: true })).toBeEnabled()
    for (const m of ['m1', 'm2', 'm3']) {
      await expect(moduleCard(page, m).getByText(t('admin.switches.module.badge.running'), { exact: true }), `module ${m} is running`).toBeVisible()
      await expect(page.getByRole('button', { name: t('admin.switches.engage.kill', { module: shortName(m) }), exact: true }), `the kill switch of module ${m} is offered`).toBeEnabled()
    }
    await expect(bar(page), 'no bar while nothing is engaged').toHaveCount(0)
    const front = await frontdoor()
    expect(front.value, "module 1's own setting is not at the halting value").not.toBe('accept_and_defer')
    await shot(page, 'admin-switches-quiet')
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 2 the panic switch
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('2  PANIC: engaged with a reason and the typed word (each wrong try refused where it is, nothing sent), held by the platform with the name and the reason, and all three modules halt and confirm', async () => {
    const { page } = win
    const reason = `${MARKER}: a wrong template is going out`
    await throwSwitch(page, 'panic', 'engage', '', reason, { refusals: true })
    await expect(page.getByText(t('admin.switches.done.engage.panic'), { exact: true })).toBeVisible()
    await expect(summary(page)).toHaveText(t('admin.switches.summary.panic'))
    const card = panicCard(page)
    await expect(card.getByText(t('admin.switches.state.engaged'), { exact: true })).toBeVisible()
    await expect(card.getByText(t('admin.switches.state.reason', { reason }), { exact: true }), 'the reason is on the page').toBeVisible()
    await expect(card.getByText(new RegExp(`^${escapeRegExp(t('admin.switches.state.engagedBy', { name: ADMIN, time: '@@' })).replace('@@', '.+')}$`)), 'who engaged it is on the page').toBeVisible()
    await expect(card.getByRole('button', { name: t('admin.switches.release.panic'), exact: true })).toBeVisible()
    await expect(card.getByRole('button', { name: t('admin.switches.engage.panic'), exact: true }), 'the engage button is gone while it is engaged').toHaveCount(0)

    const held = await switchOf('panic')
    expect(held.engaged, 'the platform holds the panic switch').toBe(true)
    expect(held.reason, "with the administrator's reason").toBe(reason)
    expect(held.changed_by_name, "under the administrator's name").toBe(ADMIN)

    // the three modules are halted AND confirmed: the page says so, then the API says so
    for (const m of ['m1', 'm2', 'm3']) {
      await expect(moduleCard(page, m).getByText(t('admin.switches.module.badge.halted'), { exact: true }), `module ${m} is halted and confirmed`).toBeVisible({ timeout: CONVERGE_MS })
      await expect(page.getByTestId(`switch-module-line-${m}`)).toContainText(t('admin.switches.module.line.halted', { module: fullName(m), observed: t('admin.switches.observed.accept_and_defer') }))
    }
    const api = await read()
    expect(api.modules.every((m) => m.halted && m.converged && m.observed === 'accept_and_defer'), 'every module is halted, converged and reads accept_and_defer').toBe(true)
    // module 1's own setting, through the console's own route
    const front = await frontdoor()
    expect(front.value, "module 1's own setting is at the halting value").toBe('accept_and_defer')
    // the kill switches are separate: still off
    expect(api.switches.filter((s) => s.name !== 'panic').every((s) => !s.engaged), 'the three kill switches are still off').toBe(true)
    await shot(page, 'admin-switches-engaged')
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 3 the bar
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('3  THE BAR: every page of the admin navigation shows the one bar while the panic switch is engaged, with who and a way to the page', async () => {
    const { page } = win
    const nav = page.getByRole('navigation', { name: t('admin.nav.label') })
    expect(ADMIN_NAV_ITEMS.length, 'the admin navigation has its entries').toBeGreaterThanOrEqual(8)
    const visited: string[] = []
    for (const item of ADMIN_NAV_ITEMS) {
      await nav.getByRole('link', { name: t(item.label), exact: true }).click()
      await expect(page, `the ${item.to} page opened`).toHaveURL(new RegExp(`${escapeRegExp(item.to)}($|[?#])`))
      await expect(bar(page), `the bar is on ${item.to}`).toBeVisible()
      await expect(bar(page), `exactly one bar is on ${item.to}`).toHaveCount(1)
      await expect(bar(page)).toContainText(t('admin.switches.bar.panic.title'))
      await expect(bar(page)).toContainText(t('admin.switches.bar.panic.body'))
      await expect(bar(page)).toContainText(t('admin.switches.bar.by', { name: ADMIN }))
      visited.push(item.to)
    }
    expect(visited, 'every entry of the navigation was visited').toEqual(ADMIN_NAV_ITEMS.map((i) => i.to))
    await shot(page, 'admin-switches-bar')
    // the bar's link leads to the page
    await bar(page).getByRole('link', { name: t('admin.switches.bar.open'), exact: true }).click()
    await expect(h1(page, t('admin.switches.title'))).toBeVisible()
    // the page and the bar are readable and named in both themes (axe, contrast included: the danger colours are judged by a real browser). chooseTheme returns once the 150 ms colour transitions of the
    // buttons are over: run at once after the switch, axe measured every button between the two themes and reported six of them below the threshold, in a theme whose settled colours pass.
    await chooseTheme(page, 'light')
    await expectNoA11yViolations(page)
    await chooseTheme(page, 'dark')
    await expectNoA11yViolations(page)
    await chooseTheme(page, 'light')
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 4 the user app
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('4  USER APP: the user who prepares a job sees the calm banner and a Start that is off; the platform itself refuses the confirm (503, Retry-After 30), holds nothing and leaves the job previewed', async () => {
    const { page } = userWin
    await goTo(page, 'newVerify')
    await chooseCsv(page, csvFile(`wk-${RUN}.csv`, csv(['email'], recipients(`wk-${RUN}`, 3, 'free.example.test').map((e) => [e]))))
    await page.getByRole('button', { name: t('newjob.verify.check'), exact: true }).click()
    await expect(h2(page, t('newjob.preview.title')), 'a preview still works while new work is paused').toBeVisible()
    const banner = page.getByTestId('halted-banner')
    await expect(banner, 'the banner is on the job screen').toBeVisible()
    await expect(banner).toContainText(t('jobs.halted.title'))
    await expect(banner).toContainText(t('jobs.halted.prepare'))
    const start = page.getByRole('button', { name: t('newjob.confirm.submitNow'), exact: true })
    await expect(start, 'Start is off').toBeDisabled()
    await expect(page.getByRole('button', { name: t('newjob.csv.change'), exact: true }), 'the draft can still be let go').toBeEnabled()
    const text = (await page.locator('main').innerText()).toLowerCase()
    for (const w of ['panic', 'kill switch', 'halted']) expect(text.includes(w), `the screen never says "${w}": never why, who or which switch`).toBe(false)
    await shot(page, 'user-halted-banner')

    // the platform's own answer, by hand: a confirm of a previewed job of a halted module
    const before = await getBalances(userCtx, session)
    const draft = await createVerifyDraft(userCtx, session, recipients(`wk-api-${RUN}`, 2, 'free.example.test'))
    jobs.push(draft.id)
    const previewed = await previewJob(userCtx, session, draft.id)
    const fingerprint = previewed.preview?.fingerprint
    if (fingerprint === undefined) throw new Error('the previewed job has no fingerprint')
    const refused = await confirmByHand(draft.id, fingerprint, `e2e-halted-${RUN}`)
    expect(refused.status(), 'the confirm of a job of a halted module is refused').toBe(503)
    expect(refused.headers()['retry-after'], 'with Retry-After 30').toBe('30')
    expect(await codeOf(refused), 'with the code platform_halted').toBe('platform_halted')
    expect((await getJob(userCtx, session, draft.id)).status, 'the job stays previewed: nothing was started').toBe('previewed')
    expect(await getBalances(userCtx, session), 'nothing was reserved or charged').toEqual(before)

    const me = await meOf()
    expect(me.halted, 'GET /v1/me says new work is paused').toBe(true)
    expect([...(me.halted_modules ?? [])].sort(), 'for all three modules').toEqual(['m1', 'm2', 'm3'])
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 5 release
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test("5  RELEASE: a reason alone releases the panic switch, the modules are put back and confirmed, the bar goes, and the user app's banner goes by itself and Start is on again", async () => {
    const { page } = win
    const reason = `${MARKER}: the template is fixed`
    await throwSwitch(page, 'panic', 'release', '', reason, { refusals: true })
    await expect(page.getByText(t('admin.switches.done.release.panic'), { exact: true })).toBeVisible()
    expect((await switchOf('panic')).engaged, 'the platform says the panic switch is off').toBe(false)
    await expect(summary(page)).toHaveText(t('admin.switches.summary.clear'), { timeout: CONVERGE_MS })
    for (const m of ['m1', 'm2', 'm3']) {
      await expect(moduleCard(page, m).getByText(t('admin.switches.module.badge.running'), { exact: true }), `module ${m} is running again`).toBeVisible({ timeout: CONVERGE_MS })
    }
    await waitQuiet()
    await expect(bar(page), 'the bar is gone').toHaveCount(0)
    const front = await frontdoor()
    expect(front.value, "module 1's own setting is back").not.toBe('accept_and_defer')
    expect(front.source, "module 1's override was cleared: its own configuration is back").toBe('env')
    // the last change of the switch is the release, with its reason
    const last = await switchOf('panic')
    expect(last.reason).toBe(reason)
    expect(last.changed_by_name).toBe(ADMIN)
    await shot(page, 'admin-switches-released')

    // the user app: the banner goes by itself (the app asks again every 30 seconds), and Start is on again
    const u = userWin.page
    await expect(u.getByTestId('halted-banner'), 'the banner went by itself').toBeHidden({ timeout: 60_000 })
    await expect(u.getByRole('button', { name: t('newjob.confirm.submitNow'), exact: true }), 'Start is on again').toBeEnabled()
    expect((await meOf()).halted_modules ?? [], 'GET /v1/me names no module').toEqual([])
    // the draft is let go
    await u.getByRole('button', { name: t('newjob.csv.change'), exact: true }).click()
    await expect(u.getByLabel(t('newjob.csv.file'), { exact: true })).toBeVisible()
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 6 a kill switch
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test("6  KILL SWITCH of module 2: the page and the bar name it, a send job's confirm is refused while a verification (module 1) is accepted and finishes, GET /v1/me names module 2 alone, and the release puts it back", async () => {
    const { page } = win
    const reason = `${MARKER}: module 2 sends a bad batch`
    await throwSwitch(page, 'kill', 'engage', 'm2', reason, { refusals: true })
    await expect(page.getByText(t('admin.switches.done.engage.kill', { module: 'Module 2' }), { exact: true })).toBeVisible()
    await expect(moduleCard(page, 'm2').getByText(t('admin.switches.module.badge.halted'), { exact: true }), 'module 2 is halted and confirmed').toBeVisible({ timeout: CONVERGE_MS })
    for (const m of ['m1', 'm3']) await expect(moduleCard(page, m).getByText(t('admin.switches.module.badge.running'), { exact: true }), `module ${m} runs on`).toBeVisible()
    await expect(summary(page)).toHaveText(t('admin.switches.summary.kill', { modules: 'Module 2' }))
    await expect(bar(page)).toContainText(t('admin.switches.bar.kill.body', { modules: 'Module 2' }))
    expect((await switchOf('panic')).engaged, 'the panic switch was not touched').toBe(false)
    const api = await read()
    expect(api.modules.map((m) => [m.module, m.halted]), 'only module 2 is halted').toEqual([['m1', false], ['m2', true], ['m3', false]])

    // the user's side: GET /v1/me names module 2 alone
    const me = await meOf()
    expect(me.halted_modules, 'GET /v1/me names module 2 alone').toEqual(['m2'])

    // module 2's confirm is refused ...
    const draft = await createSendDraft(userCtx, session, { module: 'm2', addresses: recipients(`wk-send-${RUN}`, 2) })
    jobs.push(draft.id)
    const previewed = await previewJob(userCtx, session, draft.id)
    const fingerprint = previewed.preview?.fingerprint
    if (fingerprint === undefined) throw new Error('the previewed send job has no fingerprint')
    const refused = await confirmByHand(draft.id, fingerprint, `e2e-killed-${RUN}`)
    expect(refused.status(), "the confirm of a module 2 job is refused while module 2's kill switch is engaged").toBe(503)
    expect(await codeOf(refused)).toBe('platform_halted')
    expect((await getJob(userCtx, session, draft.id)).status, 'the send job stays previewed').toBe('previewed')

    // ... and another module's confirm is allowed: a verification (module 1) is accepted and finishes
    const finished = await finishedVerifyJob(userCtx, session, recipients(`wk-ok-${RUN}`, 2, 'free.example.test'))
    expect(finished.status, "module 1's confirm was accepted and the job finished").toBe('succeeded')

    // the screen of the user: a verification shows no banner and its Start is on
    const u = userWin.page
    await goTo(u, 'newVerify')
    const meAsked = u.waitForResponse((r) => r.request().method() === 'GET' && new URL(r.url()).pathname === '/v1/me')
    await chooseCsv(u, csvFile(`wk-ui-${RUN}.csv`, csv(['email'], recipients(`wk-ui-${RUN}`, 2, 'free.example.test').map((e) => [e]))))
    await u.getByRole('button', { name: t('newjob.verify.check'), exact: true }).click()
    await expect(h2(u, t('newjob.preview.title'))).toBeVisible()
    await meAsked // the screen has asked which kinds of job are paused, and the answer says module 1 is not one of them
    await expect(u.getByRole('button', { name: t('newjob.confirm.submitNow'), exact: true }), "module 1's Start is on while module 2 is halted").toBeEnabled()
    await expect(u.getByTestId('halted-banner'), 'no banner on a verification while only module 2 is halted').toHaveCount(0)
    await u.getByRole('button', { name: t('newjob.csv.change'), exact: true }).click()

    // release
    await throwSwitch(page, 'kill', 'release', 'm2', `${MARKER}: the batch is removed`)
    await expect(page.getByText(t('admin.switches.done.release.kill', { module: 'Module 2' }), { exact: true })).toBeVisible()
    await waitQuiet()
    await expect(summary(page)).toHaveText(t('admin.switches.summary.clear'), { timeout: CONVERGE_MS })
    await expect(bar(page)).toHaveCount(0)
    expect((await switchOf('kill_m2')).engaged).toBe(false)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 7 the audit log
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('7  AUDIT: every engage and every release is a row of the audit log under the administrator, with its reason, on the API and on the Audit log screen', async () => {
    const { page } = win
    const wanted: Array<{ action: 'switch.engage' | 'switch.release'; target: string; engaged: boolean }> = [
      { action: 'switch.engage', target: 'panic', engaged: true },
      { action: 'switch.release', target: 'panic', engaged: false },
      { action: 'switch.engage', target: 'kill_m2', engaged: true },
      { action: 'switch.release', target: 'kill_m2', engaged: false },
    ]
    const ids = new Map<string, string>()
    for (const w of wanted) {
      const row = (await expectAudit(apiCtx, { action: w.action, admin: 'a', targetId: w.target, reasonContains: MARKER }))[0]
      if (row === undefined) throw new Error('no row')
      expect(row.admin.id, 'the row names the administrator who acted').toBe(fixtureAdmin('a').id)
      expect(row.admin.display_name).toBe(ADMIN)
      expect(row.target_type, 'the row is about a switch').toBe('switch')
      expect(row.details['switch'], 'its details name the switch').toBe(w.target)
      expect(row.details['engaged'], 'and say which way it went').toBe(w.engaged)
      expect(JSON.stringify(row.details), 'the details hold no address and no typed word').not.toMatch(/@|PANIC/)
      ids.set(`${w.action}/${w.target}`, String(row.id))
    }
    // the screen: filter by the action and find the rows
    await page.getByRole('navigation', { name: t('admin.nav.label') }).getByRole('link', { name: t('admin.nav.audit'), exact: true }).click()
    await expect(h1(page, t('admin.audit.title'))).toBeVisible()
    const form = page.getByRole('search', { name: t('admin.audit.filters') })
    for (const action of ['switch.engage', 'switch.release'] as const) {
      await form.getByLabel(t('admin.audit.filter.action'), { exact: true }).selectOption({ label: t(`admin.audit.action.${action}`) })
      await form.getByRole('button', { name: t('admin.audit.filter.apply'), exact: true }).click()
      for (const w of wanted.filter((x) => x.action === action)) {
        const shown = page.getByTestId(`admin-audit-row-${ids.get(`${action}/${w.target}`)}`)
        await expect(shown, `the screen shows the ${action} row of ${w.target}`).toBeVisible()
        await expect(shown).toContainText(ADMIN)
        await expect(shown).toContainText(MARKER)
        await expect(shown).toContainText(w.target)
      }
    }
    // the refused tries (no reason, no word, the wrong word) wrote nothing: two engages and two releases under this run's marker, no more
    const engages = (await expectAudit(apiCtx, { action: 'switch.engage', admin: 'a', reasonContains: MARKER })).length
    const releases = (await expectAudit(apiCtx, { action: 'switch.release', admin: 'a', reasonContains: MARKER })).length
    expect([engages, releases], 'the refused tries wrote no row: two engages and two releases, no more').toEqual([2, 2])
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 8 a plain user
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('8  A PLAIN USER sees no Panic switch link and the address is "not found" (the control: the administrator has the link)', async ({ browser }) => {
    await expect(win.page.getByRole('navigation', { name: t('admin.nav.label') }).getByRole('link', { name: t('admin.nav.switches'), exact: true }), 'the administrator sees the Panic switch link').toBeVisible()
    const plain = await openPage(browser)
    try {
      const seen = logRequests(plain.page)
      await ready(apiCtx, 's')
      await signIn(plain.page, user('s'))
      await plain.page.goto('/admin/switches')
      await expect(h1(plain.page, t('common.notFound.title')), 'the admin address is "not found" for a plain user').toBeVisible()
      await expect(plain.page.getByRole('link', { name: t('admin.nav.switches'), exact: true })).toHaveCount(0)
      await expect(plain.page.getByTestId('switches-bar')).toHaveCount(0)
      expect(seen.count('GET', /\/v1\/admin\/switches/), 'the page asked no switches route').toBe(0)
    } finally {
      await plain.context.close()
    }
  })
})
