// The module operations and the break-glass screens, held to the accessibility and copy rules (Phase 7, chunk C13, specs part 4; the chunk's "screenshots of every admin screen" and the web rules of Docs/phase-7-spec.md):
//
//   1 and 2  axe (WCAG 2 A and AA, contrast included) finds no violation on each section of /admin/modules (health, stuck jobs, accounts and pools of module 2, the accounts of module 3, module 1's nodes, the
//            settings) and on the open dial editor, in the LIGHT theme and then in the DARK one (the theme button of the page); every field has a name; every screen is photographed (`admin-modules-<section>`,
//            and `-dark`); and the readable text of every screen holds no raw JSON, no stack, no `[object` and no sentence a module writes. A screen that fails does not stop the tour: all failures are reported at the end
//   3        the break-glass screen BEFORE, READY (the four steps given) and AFTER the reveal, light and dark; the picture of the revealed screen is taken with the password field painted over (and the field
//            draws dots in any case)
//   4        the whole admin shell at a phone's width (375 px): no horizontal scroll on any screen of the area, axe, and pictures
//   5        the tabs by keyboard alone: the Tab key reaches the selected tab, the arrow keys, Home and End move between the five and select them, the focus ring is drawn, and Tab goes into the panel
//   6        the break-glass steps by keyboard alone, from the empty form to Done, in the order of the page; the focus goes to the credentials' heading when they appear
//   7        the copy of a module error: a reveal for an account module 3 does not have, and a list filtered by an id the module refuses, show THE PLATFORM'S sentence and none of the module's own
//
// The admin screens use operator vocabulary (module names, ids): the user-screen deny-list of internal words is NOT applied to them (decision 18 of Docs/phase-7-spec.md). What they must not show is raw text and a module's
// own words, which is what `rawTextProblems` (support/modules-ui.ts) looks for; the table of settings, which is the modules' own words by design (a setting's description, a value that is JSON), is left out of that one check.
//
// This file makes a module 3 account that holds the run's break-glass canary and reveals it three times, so its traces and failure pictures are OFF; the pictures that show the revealed screen are made with the password
// field masked. The administrator is `a`, signed in once for the file (and once more for the phone-sized window).
import { expect, test, type APIRequestContext, type Locator } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { adminApi, freshCode, needSecret, type AdminApi } from './support/admin.ts'
import { auditMark, auditRows } from './support/audit.ts'
import { expectNoA11yViolations } from './support/axe.ts'
import { expectEveryControlNamed, focusStop, hasVisibleRing } from './support/cross-a11y.ts'
import { escapeRe, tabTo } from './support/cross-ui.ts'
import { runId } from './support/flows-data.ts'
import { h1 } from './support/flows-ui.ts'
import { canaryPassword, createCanaryAccount, removeCanaryAccount, type CanaryAccount } from './support/modules.ts'
import {
  BREAKGLASS_PATH,
  MODULE_SENTENCES,
  SECTIONS,
  type OpenPage,
  type Section,
  bg,
  chooseTheme,
  dialogNamed,
  documentHolds,
  enterFreshCode,
  fillSteps,
  openAdminArea,
  openApi,
  openPage,
  openSection,
  pageErrorCode,
  pressReveal,
  rawTextProblems,
  readableText,
  sectionHeading,
  sectionTab,
  settledModules,
  shotMasked,
  showAccounts,
  themeOf,
} from './support/modules-ui.ts'
import { shot } from './support/shots.ts'

test.use({ trace: 'off', screenshot: 'off', video: 'off' })
test.describe.configure({ mode: 'serial', timeout: 240_000 })

const RUN = runId()
type Theme = 'light' | 'dark'

let win: OpenPage
let apiCtx: APIRequestContext
let adm: AdminApi
let account: CanaryAccount
let totp: string

test.describe("the module operations and the break-glass screen: accessibility, the keyboard and the copy", () => {
  test.beforeAll(async ({ browser, playwright }) => {
    test.setTimeout(300_000)
    apiCtx = await openApi(playwright)
    win = await openPage(browser)
    await openAdminArea(win.page, 'a', '/admin/modules', t('admin.modules.title'))
    totp = needSecret('a')
    adm = await adminApi(apiCtx, 'a')
    account = await createCanaryAccount(apiCtx, adm, `ax${RUN}`)
  })

  test.afterAll(async () => {
    test.setTimeout(120_000)
    if (account !== undefined) await removeCanaryAccount(apiCtx, account).catch(() => undefined)
    await win?.context.close().catch(() => undefined)
    await apiCtx?.dispose().catch(() => undefined)
  })

  interface AuditOptions {
    /** CSS selectors of subtrees the raw-text check leaves out (a table of a module's own words) */
    skipRaw?: string[]
    /** regions painted over in the picture (a field that holds a secret) */
    masks?: Locator[]
  }

  /** One screen in one state: settled, in the theme it should be in, photographed, axe-clean, every field named, no raw text. A failure is recorded and the tour goes on. */
  async function audit(failures: string[], theme: Theme, name: string, options: AuditOptions = {}): Promise<void> {
    const { page } = win
    const shotName = theme === 'dark' ? `${name}-dark` : name
    await test.step(shotName, async () => {
      try {
        await settledModules(page)
        expect(await themeOf(page), `the page is in the ${theme} theme`).toBe(theme)
        if (options.masks === undefined) await shot(page, shotName)
        else await shotMasked(page, shotName, options.masks)
        await expectNoA11yViolations(page)
        await expectEveryControlNamed(page)
        expect(rawTextProblems(await readableText(page, options.skipRaw ?? [])), 'the screen holds no raw answer and no module sentence').toEqual([])
      } catch (e) {
        failures.push(`${shotName}: ${e instanceof Error ? e.message : 'failed'}`)
      }
    })
  }

  const DIALS_TABLE = ['[data-testid^="admin-config-row-"]']

  /** Every section of /admin/modules in one theme, and the dial editor open. */
  async function modulesTour(theme: Theme): Promise<void> {
    const { page } = win
    const failures: string[] = []
    await page.goto('/admin/modules')
    await expect(h1(page, t('admin.modules.title'))).toBeVisible()
    await chooseTheme(page, theme)

    await openSection(page, 'health')
    await expect(page.getByTestId('admin-module-health-m2')).toBeVisible()
    await expect(page.getByTestId('admin-platform-loops')).toBeVisible()
    await audit(failures, theme, 'admin-modules-health')

    await openSection(page, 'stuck')
    await audit(failures, theme, 'admin-modules-stuck')

    await openSection(page, 'accounts')
    await page.getByLabel(t('admin.modules.accounts.module.label'), { exact: true }).selectOption('m2')
    await settledModules(page)
    await expect(page.getByRole('heading', { name: t('admin.modules.pools.title'), exact: true })).toBeVisible()
    await audit(failures, theme, 'admin-modules-accounts')
    await page.getByLabel(t('admin.modules.accounts.module.label'), { exact: true }).selectOption('m3')
    await settledModules(page)
    await expect(page.getByTestId(`admin-account-row-m3-${account.id}`), 'module 3 lists the account of this file').toBeVisible()
    await audit(failures, theme, 'admin-modules-accounts-m3')

    await openSection(page, 'nodes')
    await expect(page.getByTestId('admin-node-row-e2e-node-active')).toBeVisible()
    await audit(failures, theme, 'admin-modules-nodes')

    await openSection(page, 'dials')
    await page.getByLabel(t('admin.modules.dials.module.label'), { exact: true }).selectOption('m2')
    await settledModules(page)
    await expect(page.getByTestId('admin-config-row-health_metrics_window_sec')).toBeVisible()
    await audit(failures, theme, 'admin-modules-dials', { skipRaw: DIALS_TABLE })
    await page.getByTestId('admin-config-row-health_metrics_window_sec').getByRole('button', { name: t('admin.modules.dials.edit.for', { key: 'health_metrics_window_sec' }), exact: true }).click()
    await expect(dialogNamed(page, t('admin.modules.dials.dialog.title', { key: 'health_metrics_window_sec' }))).toBeVisible()
    await audit(failures, theme, 'admin-modules-dials-editor', { skipRaw: DIALS_TABLE })
    await page.keyboard.press('Escape')
    await expect(dialogNamed(page, t('admin.modules.dials.dialog.title', { key: 'health_metrics_window_sec' }))).toBeHidden()

    expect(failures.length, `${failures.length} screen(s) of the ${theme} theme fail:\n${failures.join('\n')}`).toBe(0)
  }

  test('LIGHT: every section of the module operations and the dial editor have no axe violation, every field a name and no raw text, and each is photographed', async () => {
    await modulesTour('light')
  })

  test('DARK (switched by the theme button): every section of the module operations and the dial editor have no axe violation, every field a name and no raw text, and each is photographed', async () => {
    await modulesTour('dark')
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // the break-glass screen
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('BREAK-GLASS: the screen before, ready and after the reveal has no axe violation in the light and the dark theme, and the picture of the revealed screen has its password painted over', async () => {
    const { page } = win
    const failures: string[] = []
    await page.goto(BREAKGLASS_PATH)
    await expect(h1(page, t('admin.breakglass.title'))).toBeVisible()

    // BEFORE: the empty form, in both themes
    await chooseTheme(page, 'light')
    await audit(failures, 'light', 'admin-breakglass')
    await chooseTheme(page, 'dark')
    await audit(failures, 'dark', 'admin-breakglass')
    await chooseTheme(page, 'light')

    // READY: the four steps given (the pictures and the axe run take a few seconds; the code counts for 30)
    await fillSteps(page, { accountId: account.id, reason: `e2e break-glass a11y ${RUN}` })
    await enterFreshCode(page, totp)
    await audit(failures, 'light', 'admin-breakglass-ready')

    // AFTER: the credentials on the screen. Every picture of this state has the password field painted over (and the field draws dots anyway)
    const res = await pressReveal(page)
    expect(res.status(), 'the platform revealed the credentials').toBe(200)
    await expect(bg.secret(page)).toBeVisible()
    expect(await bg.secret(page).getAttribute('type'), 'the password is drawn as dots').toBe('password')
    await audit(failures, 'light', 'admin-breakglass-revealed', { masks: [bg.secret(page)] })
    await chooseTheme(page, 'dark')
    await audit(failures, 'dark', 'admin-breakglass-revealed', { masks: [bg.secret(page)] })
    await bg.done(page).click()
    await expect(bg.secret(page)).toHaveCount(0)
    expect(await documentHolds(page, canaryPassword()), 'the secret is in no part of the document after Done').toBe(false)
    await chooseTheme(page, 'light')

    expect(failures.length, `${failures.length} state(s) of the break-glass screen fail:\n${failures.join('\n')}`).toBe(0)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // a phone
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('A PHONE (375 px): the admin area has no horizontal scroll on any of its screens, passes axe, and is photographed', async ({ browser }) => {
    const phone = await openPage(browser, { width: 375, height: 812 })
    const failures: string[] = []
    try {
      const { page } = phone
      await openAdminArea(page, 'a', '/admin/modules', t('admin.modules.title'))
      const overflow = async (): Promise<number> => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
      const check = async (name: string, shotName: string | null, run: () => Promise<void>): Promise<void> => {
        await test.step(name, async () => {
          try {
            await run()
            await settledModules(page)
            expect(await overflow(), 'the document is no wider than the screen').toBeLessThanOrEqual(0)
            expect(await page.evaluate(() => window.innerWidth), 'the window is a phone').toBe(375)
            await expectNoA11yViolations(page)
            expect(rawTextProblems(await readableText(page, DIALS_TABLE)), 'no raw text').toEqual([])
            if (shotName !== null) await shot(page, shotName)
          } catch (e) {
            failures.push(`${name}: ${e instanceof Error ? e.message : 'failed'}`)
          }
        })
      }
      // the admin navigation is on the screen, and so are the section tabs
      await expect(page.getByRole('navigation', { name: t('admin.nav.label') }).getByRole('link', { name: t('admin.nav.modules'), exact: true })).toBeVisible()
      const sections: Array<[Section, string | null]> = [['health', 'admin-modules-mobile'], ['stuck', null], ['accounts', 'admin-modules-mobile-accounts'], ['nodes', null], ['dials', 'admin-modules-mobile-dials']]
      for (const [section, picture] of sections) await check(`the ${section} section`, picture, () => openSection(page, section))
      await check('the break-glass screen', 'admin-breakglass-mobile', async () => {
        await page.getByRole('navigation', { name: t('admin.nav.label') }).getByRole('link', { name: t('admin.nav.breakglass'), exact: true }).click()
        await expect(h1(page, t('admin.breakglass.title'))).toBeVisible()
      })
    } finally {
      await phone.context.close()
    }
    expect(failures.length, `${failures.length} screen(s) fail at 375 px:\n${failures.join('\n')}`).toBe(0)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // the keyboard
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('KEYBOARD, the tabs: Tab reaches the selected tab with a visible ring, the arrow keys, Home and End move between the five and select them, and Tab goes into the panel', async () => {
    const { page } = win
    await page.goto('/admin/modules')
    await expect(sectionHeading(page, 'health')).toBeVisible()
    const tab = (s: Section): Locator => sectionTab(page, s)

    await tabTo(page, tab('health'), 60)
    expect(hasVisibleRing(await focusStop(page)), 'the focused tab has a visible ring').toBe(true)
    // the roving tab stop: the selected tab is in the tab order and the others are not
    await expect(tab('health')).toHaveAttribute('tabindex', '0')
    for (const s of SECTIONS.slice(1)) await expect(tab(s)).toHaveAttribute('tabindex', '-1')

    for (let i = 1; i < SECTIONS.length; i++) {
      const s = SECTIONS[i] as Section
      const before = SECTIONS[i - 1] as Section
      await page.keyboard.press('ArrowRight')
      await expect(tab(s), `ArrowRight moves the focus to the ${s} tab`).toBeFocused()
      await expect(tab(s)).toHaveAttribute('aria-selected', 'true')
      await expect(tab(before)).toHaveAttribute('aria-selected', 'false')
      await expect(sectionHeading(page, s), `and the ${s} section opens`).toBeVisible()
      expect(hasVisibleRing(await focusStop(page)), `the ${s} tab has a visible ring`).toBe(true)
    }
    await shot(page, 'admin-modules-keyboard-tabs')
    await page.keyboard.press('ArrowRight')
    await expect(tab('health'), 'ArrowRight from the last tab wraps to the first').toBeFocused()
    await page.keyboard.press('ArrowLeft')
    await expect(tab('dials'), 'ArrowLeft from the first tab wraps to the last').toBeFocused()
    await page.keyboard.press('Home')
    await expect(tab('health')).toBeFocused()
    await expect(sectionHeading(page, 'health')).toBeVisible()
    await page.keyboard.press('End')
    await expect(tab('dials')).toBeFocused()
    await expect(sectionHeading(page, 'dials')).toBeVisible()

    // from a tab, Tab goes into the panel (a panel with nothing else to reach is itself a stop), never to the next tab
    await page.keyboard.press('Tab')
    expect(await page.evaluate(() => document.activeElement?.getAttribute('role')), 'Tab leaves the tab list for the panel').toBe('tabpanel')
  })

  test('KEYBOARD, the break-glass steps: the whole flow with the keyboard alone, in the order of the page, from the empty form to Done', async () => {
    const { page } = win
    await page.goto(BREAKGLASS_PATH)
    await expect(h1(page, t('admin.breakglass.title'))).toBeVisible()

    await tabTo(page, bg.accountId(page), 60)
    expect(hasVisibleRing(await focusStop(page)), 'the account field has a visible ring').toBe(true)
    await page.keyboard.type(account.id)
    // the order of the page: the account, then the finder's two controls, then the reason, then the confirmation
    await page.keyboard.press('Tab')
    await expect(page.getByLabel(t('admin.breakglass.picker.user'), { exact: true })).toBeFocused()
    await page.keyboard.press('Tab')
    await expect(page.getByRole('button', { name: t('admin.breakglass.picker.search'), exact: true })).toBeFocused()
    await page.keyboard.press('Tab')
    await expect(bg.reason(page)).toBeFocused()
    await page.keyboard.type(`e2e break-glass keyboard ${RUN}`)
    await page.keyboard.press('Tab')
    await expect(bg.confirm(page)).toBeFocused()
    await page.keyboard.type(account.id)
    // the code step opens the moment the three are right, and is the next stop
    await page.keyboard.press('Tab')
    await expect(bg.code(page)).toBeFocused()
    await expect(bg.reveal(page), 'with no code the button is still off').toBeDisabled()
    await page.keyboard.type(await freshCode(totp))
    await page.keyboard.press('Enter')
    await expect(page.getByText(t('admin.breakglass.mfa.verified'), { exact: true })).toBeVisible()

    await tabTo(page, bg.reveal(page), 80)
    expect(hasVisibleRing(await focusStop(page)), 'the reveal button has a visible ring').toBe(true)
    const answered = page.waitForResponse((r) => new URL(r.url()).pathname === '/v1/admin/m3/break-glass' && r.request().method() === 'POST', { timeout: 30_000 })
    await page.keyboard.press('Enter')
    expect((await answered).status(), 'the keyboard alone revealed the credentials').toBe(200)
    await expect(page.getByRole('heading', { name: t('admin.breakglass.revealed.title'), exact: true }), 'the focus moves to the heading of the credentials').toBeFocused()

    // the credentials' controls are reachable in order and Done is the keyboard's way out
    await tabTo(page, bg.done(page), 20)
    await page.keyboard.press('Enter')
    await expect(bg.secret(page)).toHaveCount(0)
    expect(await documentHolds(page, canaryPassword()), 'the secret is gone from the document').toBe(false)
    await expect(page.getByText(t('admin.breakglass.gone.done'), { exact: false })).toBeVisible()
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // the copy of a module's error
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test("COPY: an account module 3 does not have, and a filter its list refuses, show the PLATFORM's sentence and none of the module's own", async () => {
    const { page } = win
    const unknown = '0b9f1c2e-1111-4222-8333-444455556666'

    // the module's own words: what module 3 says for a thing it has not got, which must reach no screen (the API is asked for the sentence the module would have said, through the platform's own envelope)
    const asked = await adm.get(`/v1/admin/modules/m3/accounts/${unknown}`)
    const envelope = (await asked.json()) as { error?: { code?: string; message?: string } }
    expect(asked.status() === 404 && envelope.error?.code === 'not_found', 'the platform answers an account the module does not have with 404 not_found').toBe(true)
    // The platform and the modules speak ONE envelope with one sentence per code, so the module's `not_found` sentence IS the platform's own for that code: what must hold is that the message is the platform's fixed one
    // and that no OTHER module sentence (anything specific to what the module was asked) is in it.
    const PLATFORM_NOT_FOUND = 'The requested resource was not found.'
    expect(envelope.error?.message, "the platform's own fixed sentence for not_found").toBe(PLATFORM_NOT_FOUND)
    expect(MODULE_SENTENCES.some((s) => s !== PLATFORM_NOT_FOUND && envelope.error?.message === s), "the platform's envelope does not carry the module's own sentence").toBe(false)

    // 1 the break-glass for that account: the module is asked, says no, and the screen says the platform's sentence
    const mark = await auditMark(apiCtx)
    await page.goto(BREAKGLASS_PATH)
    await expect(h1(page, t('admin.breakglass.title'))).toBeVisible()
    await fillSteps(page, { accountId: unknown, reason: `e2e break-glass unknown ${RUN}` })
    await enterFreshCode(page, totp)
    const res = await pressReveal(page)
    expect(res.status() === 404 && (await pageErrorCode(res)) === 'not_found', 'the platform refuses the account: 404 not_found').toBe(true)
    await expect(page.getByRole('alert').filter({ hasText: t('error.not_found') }), "the screen says the platform's sentence").toBeVisible()
    expect(rawTextProblems(await readableText(page)), 'and no raw answer and none of the module sentences').toEqual([])
    await expect(page.getByText('The requested resource was not found.'), "the module's own sentence is not on the screen").toHaveCount(0)
    await expect(bg.secret(page)).toHaveCount(0)
    await shot(page, 'admin-breakglass-not-found')
    const rows = (await auditRows(apiCtx, { action: 'm3.break_glass.reveal' })).filter((r) => BigInt(String(r.id)) > mark)
    expect(rows.length, 'a refusal before the audit row wrote no row').toBe(0)

    // 2 the accounts list filtered by an id the module refuses: the notice is the platform's sentence
    await page.goto('/admin/modules?section=accounts')
    await openSection(page, 'accounts')
    await showAccounts(page, 'm3', { owner: 'not-an-id' })
    // the platform names what is wrong with the field in one of its own closed sentences (the id is written wrongly), or says the general one
    const sentences = [t('error.validation_failed'), t('error.validation_failed.malformed'), t('error.validation_failed.invalid'), t('error.validation_failed.required'), t('error.validation_failed.out_of_range')]
    const notice = page.getByRole('alert').filter({ hasText: new RegExp(sentences.map(escapeRe).join('|')) })
    await expect(notice, "the list says one of the platform's sentences for a filter that is no id").toBeVisible()
    expect(rawTextProblems(await readableText(page)), 'no raw answer and none of the module sentences').toEqual([])
    for (const sentence of MODULE_SENTENCES) await expect(page.getByText(sentence, { exact: false }), `the module's sentence "${sentence}" is not on the screen`).toHaveCount(0)
    await shot(page, 'admin-modules-accounts-error')
  })
})
