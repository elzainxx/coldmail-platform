// What the three specs of the module operations and the break-glass (Phase 7, chunk C13, specs part 4: admin-modules, admin-modules-a11y, admin-breakglass) share on the BROWSER side: a window of the spec's
// own, the way into the admin area, the sections of /admin/modules, the steps of the break-glass screen, and the watchers that prove where a secret went. The API side is support/modules.ts.
//
// WHY A WINDOW OF ITS OWN. An admin sign-in costs one TOTP code (admin.ts: never the same step twice, a fourth code of one secret inside a minute waits for the next step), so a serial spec signs in ONCE, in
// `beforeAll`, and every test of it uses that page. The context is made with the options of the config spelled out (a context a spec makes itself is not given the config's `use`). It has NO TRACE: the
// break-glass specs carry a secret, and a trace records every request and typed value (the specs also say `trace: 'off'` and `screenshot: 'off'` for their tests).
//
// WHICH SECOND-STEP SCREEN. The first helper of a run that needs a second step for an administrator enrols it (admin.ts), through the platform's route (the access sweep) or through the screen, so the
// browser meets either the enrol screen or the code screen; `openAdminArea` asks the screen which it is and answers that one.
//
// NOTHING HERE PRINTS A SECRET, A CODE OR A TOKEN. The watchers answer with booleans, paths and counts, never a body.
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect, type APIRequestContext, type Browser, type BrowserContext, type ConsoleMessage, type Locator, type Page, type PlaywrightWorkerArgs, type Request, type Response, type TestInfo } from '@playwright/test'
import type { AccountVerb, OperatedModule } from '../../src/api/adminTypesModules.ts'
import { t } from '../../src/copy/index.ts'
import { answerMfa, enrolMfa, freshCode, needSecret, signInAs, type AdminTag } from './admin.ts'
import { appUrl, shotsDir } from './env.ts'
import { h1 } from './flows-ui.ts'

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// a window of the spec's own
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export interface OpenPage {
  context: BrowserContext
  page: Page
}

/** A new browser context and page with the options of playwright.config.ts (the self-signed certificate, English, UTC) and its time limits. It records no trace. */
export async function openPage(browser: Browser, viewport?: { width: number; height: number }): Promise<OpenPage> {
  const context = await browser.newContext({ baseURL: appUrl(), ignoreHTTPSErrors: true, locale: 'en-US', timezoneId: 'UTC', acceptDownloads: true, ...(viewport === undefined ? {} : { viewport }) })
  context.setDefaultTimeout(15_000)
  context.setDefaultNavigationTimeout(30_000)
  return { context, page: await context.newPage() }
}

/** A request context (its own cookie jar) for the platform's origin: the calls a spec makes as a user, and the admin API's. It records no trace either. */
export async function openApi(playwright: PlaywrightWorkerArgs['playwright']): Promise<APIRequestContext> {
  return playwright.request.newContext({ baseURL: appUrl(), ignoreHTTPSErrors: true })
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the way in
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export type SecondStep = 'enrol' | 'verify'

/** The admin area asked for the second step: which of the two screens is it? */
export async function secondStepShown(page: Page): Promise<SecondStep> {
  const enrol = h1(page, t('auth.mfa.enroll.title'))
  const verify = h1(page, t('auth.mfa.verify.title'))
  await expect(enrol.or(verify), 'the admin area asked for the second step').toBeVisible()
  return (await enrol.isVisible()) ? 'enrol' : 'verify'
}

/**
 * Signs the administrator in through the sign-in page, enters the admin area at `path` and passes the second step (the enrol screen when the administrator has no verified factor yet, the code screen when
 * one exists), and waits for the area's own heading.
 */
export async function openAdminArea(page: Page, who: Extract<AdminTag, 'a' | 'b'>, path: string, heading: string): Promise<SecondStep> {
  await signInAs(page, who)
  await page.goto(path)
  const step = await secondStepShown(page)
  if (step === 'enrol') await enrolMfa(page, who)
  else await answerMfa(page, needSecret(who))
  await expect(h1(page, heading), 'the admin area opened after the second step').toBeVisible()
  return step
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the page, its theme, its pictures
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export const themeOf = async (page: Page): Promise<'light' | 'dark'> => ((await page.evaluate(() => document.documentElement.getAttribute('data-theme'))) === 'dark' ? 'dark' : 'light')

/**
 * Waits until no CSS colour transition is still running on the page. A change of theme starts the 150 ms `transition-colors` of every button, and an axe run in the middle of one measures a colour that is
 * between the two themes (the contrast of "Refresh now", "Sign out" and every accent or danger button then reads below the threshold, in a theme where the settled colours pass). Only transitions are
 * waited for, never the infinite animation of a spinner.
 */
export async function transitionsDone(page: Page): Promise<void> {
  await expect
    .poll(() => page.evaluate(() => document.getAnimations().filter((a) => a instanceof CSSTransition && a.playState === 'running').length), { message: 'no colour transition is still running', timeout: 5_000, intervals: [50, 100, 200] })
    .toBe(0)
}

/** Switches the page to the theme with the theme button of the top bar (the button names what it will do), and returns once the colours have settled (`transitionsDone`). */
export async function chooseTheme(page: Page, theme: 'light' | 'dark'): Promise<void> {
  if ((await themeOf(page)) !== theme) {
    await page.getByRole('button', { name: t(theme === 'dark' ? 'common.theme.toDark' : 'common.theme.toLight'), exact: true }).click()
    expect(await themeOf(page), `the page is in the ${theme} theme`).toBe(theme)
  }
  await transitionsDone(page)
}

/** `shot` (shots.ts) with regions painted over (the field that holds a secret). Same naming rule and directory. */
export async function shotMasked(page: Page, name: string, masks: Locator[]): Promise<string> {
  if (!/^[a-z0-9][a-z0-9-]*$/.test(name)) throw new Error(`the screenshot name '${name}' must be lower case letters, digits and hyphens, starting with a letter or a digit`)
  mkdirSync(shotsDir(), { recursive: true })
  const path = join(shotsDir(), `${name}.png`)
  await page.screenshot({ path, fullPage: true, animations: 'disabled', caret: 'hide', mask: masks, maskColor: '#808080' })
  return path
}

/** Nothing on the page says it is loading: no spinner, no busy table. */
export async function settledModules(page: Page): Promise<void> {
  await expect(page.getByRole('status').filter({ hasText: /^Loading/ })).toHaveCount(0)
  await expect(page.locator('table[aria-busy="true"]')).toHaveCount(0)
}

/** A picture of a failed test's page, for a window the runner made no trace of. NEVER for a test that shows a secret: the break-glass specs do not call it. */
export async function attachPageOnFailure(page: Page | undefined, testInfo: TestInfo): Promise<void> {
  if (page === undefined || testInfo.status === testInfo.expectedStatus) return
  try {
    await testInfo.attach('the page at the failure', { body: await page.screenshot({ fullPage: true, animations: 'disabled', caret: 'hide' }), contentType: 'image/png' })
  } catch {
    // the page is gone: the failure message says enough
  }
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// what the page asked, and where a secret went
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export interface Sent {
  method: string
  path: string
  /** milliseconds since the epoch */
  at: number
}

export interface RequestLog {
  /** how many requests of the method went to a path (a string: the path exactly, a RegExp: a match) since the log began */
  count(method: string, path: string | RegExp): number
  /** when each of those requests was sent */
  times(method: string, path: string | RegExp): number[]
  /** every request that is not a read and goes under /v1/admin/ */
  writes(): Sent[]
}

/** Starts counting what the page sends. Nothing is kept but the method, the path and the time: never a body, a header or a query. */
export function logRequests(page: Page): RequestLog {
  const sent: Sent[] = []
  page.on('request', (r) => {
    sent.push({ method: r.method(), path: new URL(r.url()).pathname, at: Date.now() })
  })
  const hit = (s: Sent, method: string, path: string | RegExp): boolean => s.method === method && (typeof path === 'string' ? s.path === path : path.test(s.path))
  return {
    count: (method, path) => sent.filter((s) => hit(s, method, path)).length,
    times: (method, path) => sent.filter((s) => hit(s, method, path)).map((s) => s.at),
    writes: () => sent.filter((s) => s.method !== 'GET' && s.method !== 'HEAD' && s.path.startsWith('/v1/admin/')),
  }
}

export interface SecretWatch {
  /** `METHOD /path` of every response (of any kind: the document, a script, a call) whose BODY holds the needle, in order */
  holders(): Promise<string[]>
  /** a request of the page whose address or body held the needle */
  requestsThatHeldIt(): number
  /** the console messages and page errors that held it */
  consoleHits(): number
  /** stops watching (the listeners of the page are removed; what was counted stays) */
  stop(): void
}

/**
 * Watches EVERY response, request, console message and page error of the page for one string, and answers with counts and paths only (never the string, never a body). `holders()` waits for the bodies it
 * was still reading. A response whose body cannot be read (a redirect, a navigation that was left) holds nothing the page could show.
 */
export function watchSecret(page: Page, needle: string): SecretWatch {
  const holders: string[] = []
  const reading: Array<Promise<void>> = []
  let requests = 0
  let consoles = 0
  const onRequest = (r: Request): void => {
    if (r.url().includes(needle) || (r.postData() ?? '').includes(needle)) requests++
  }
  const onResponse = (r: Response): void => {
    reading.push(
      (async () => {
        try {
          if ((await r.body()).includes(needle)) holders.push(`${r.request().method()} ${new URL(r.url()).pathname}`)
        } catch {
          // no body to read
        }
      })(),
    )
  }
  const onConsole = (m: ConsoleMessage): void => {
    if (m.text().includes(needle)) consoles++
  }
  const onPageError = (e: Error): void => {
    if (`${e.message}\n${e.stack ?? ''}`.includes(needle)) consoles++
  }
  page.on('request', onRequest)
  page.on('response', onResponse)
  page.on('console', onConsole)
  page.on('pageerror', onPageError)
  return {
    holders: async () => {
      await Promise.all(reading)
      return [...holders]
    },
    requestsThatHeldIt: () => requests,
    consoleHits: () => consoles,
    stop: () => {
      page.off('request', onRequest)
      page.off('response', onResponse)
      page.off('console', onConsole)
      page.off('pageerror', onPageError)
    },
  }
}

/** Does anything the page keeps for itself hold the needle: its address, title, storage or cookies? A boolean per place, so that a failure names the place and never the value. */
export async function placesHolding(page: Page, needle: string): Promise<string[]> {
  return page.evaluate((n) => {
    const out: string[] = []
    if (location.href.includes(n)) out.push('the address')
    if (document.title.includes(n)) out.push('the title')
    if (JSON.stringify(Object.entries(localStorage)).includes(n)) out.push('localStorage')
    if (JSON.stringify(Object.entries(sessionStorage)).includes(n)) out.push('sessionStorage')
    if (document.cookie.includes(n)) out.push('document.cookie')
    return out
  }, needle)
}

/** Does the document hold the needle anywhere a person or a script could read it: the markup, the text, or the value of a field? */
export async function documentHolds(page: Page, needle: string): Promise<boolean> {
  return page.evaluate((n) => {
    if (document.documentElement.outerHTML.includes(n)) return true
    if ((document.body.textContent ?? '').includes(n)) return true
    return Array.from(document.querySelectorAll<HTMLInputElement>('input, textarea, select')).some((el) => el.value.includes(n))
  }, needle)
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the text of a screen, for the checks of what must not be on it
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** What a person reads or hears on the page (its text, title and the speakable attributes), leaving out the subtrees the selectors name (a table of a module's own words, for instance). */
export async function readableText(page: Page, skip: string[] = []): Promise<string> {
  return page.evaluate((skipSelectors) => {
    const root = document.body.cloneNode(true) as HTMLElement
    for (const s of ['script', 'style', 'noscript', 'template', 'iframe', ...skipSelectors]) root.querySelectorAll(s).forEach((n) => n.remove())
    const out: string[] = [document.title]
    const walk = (node: Node): void => {
      if (node.nodeType === Node.TEXT_NODE) {
        const text = node.textContent?.trim()
        if (text) out.push(text)
        return
      }
      if (node.nodeType !== Node.ELEMENT_NODE) return
      const el = node as Element
      for (const a of ['aria-label', 'title', 'alt', 'placeholder']) {
        const v = el.getAttribute(a)
        if (v) out.push(v)
      }
      for (const child of Array.from(el.childNodes)) walk(child)
    }
    walk(root)
    return out.join('\n')
  }, skip)
}

export { MODULE_SENTENCES, rawTextProblems } from './modules-text.ts'

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// /admin/modules
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export type Section = 'health' | 'stuck' | 'accounts' | 'nodes' | 'dials'

const SECTION_COPY = {
  health: { tab: 'admin.modules.tab.health', title: 'admin.modules.health.title' },
  stuck: { tab: 'admin.modules.tab.stuck', title: 'admin.modules.stuck.title' },
  accounts: { tab: 'admin.modules.tab.accounts', title: 'admin.modules.accounts.title' },
  nodes: { tab: 'admin.modules.tab.nodes', title: 'admin.modules.nodes.title' },
  dials: { tab: 'admin.modules.tab.dials', title: 'admin.modules.dials.title' },
} as const

export const SECTIONS: readonly Section[] = ['health', 'stuck', 'accounts', 'nodes', 'dials']

export const sectionTab = (page: Page, section: Section): Locator => page.getByRole('tab', { name: t(SECTION_COPY[section].tab), exact: true })
export const sectionHeading = (page: Page, section: Section): Locator => page.getByRole('heading', { level: 2, name: t(SECTION_COPY[section].title), exact: true })

/** Opens a section of the page with its tab (no reload) and waits for its heading and for its data. */
export async function openSection(page: Page, section: Section): Promise<void> {
  await expect(h1(page, t('admin.modules.title'))).toBeVisible()
  await sectionTab(page, section).click()
  await expect(sectionTab(page, section)).toHaveAttribute('aria-selected', 'true')
  await expect(sectionHeading(page, section)).toBeVisible()
  await settledModules(page)
}

/** The page's open dialog by its title. */
export const dialogNamed = (page: Page, name: string): Locator => page.getByRole('dialog', { name, exact: true })

export const accountRow = (page: Page, module: OperatedModule, id: string): Locator => page.getByTestId(`admin-account-row-${module}-${id}`)

/** The name of the button of an account's row that makes a move (the row says the account, the button says what it does to it). */
export const accountButton = (page: Page, verb: AccountVerb | 'history', id: string): Locator =>
  page.getByRole('button', { name: t('admin.modules.accounts.action.for', { action: t(`admin.modules.accounts.action.${verb}`), id }), exact: true })

/** Chooses the module of the accounts section and filters the list down to one owner (module 3) or one pool (module 2); waits for the list. */
export async function showAccounts(page: Page, module: OperatedModule, filter: { owner?: string; pool?: string }): Promise<void> {
  await page.getByLabel(t('admin.modules.accounts.module.label'), { exact: true }).selectOption(module)
  await settledModules(page)
  if (filter.owner !== undefined) await page.getByLabel(t('admin.modules.accounts.filter.user'), { exact: true }).fill(filter.owner)
  if (filter.pool !== undefined) await page.getByLabel(t('admin.modules.accounts.filter.pool'), { exact: true }).fill(filter.pool)
  await page.getByRole('button', { name: t('admin.modules.accounts.filter.apply'), exact: true }).click()
  await settledModules(page)
}

/** Opens the module's own history of an account and returns the dialog. */
export async function openHistory(page: Page, id: string): Promise<Locator> {
  await accountButton(page, 'history', id).click()
  const dialog = dialogNamed(page, t('admin.modules.accounts.events.title', { id }))
  await expect(dialog).toBeVisible()
  await settledModules(page)
  return dialog
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// /admin/break-glass
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export const BREAKGLASS_PATH = '/admin/break-glass'
export const BREAKGLASS_REVEAL_PATH = '/v1/admin/m3/break-glass'

/** The controls of the break-glass screen, found by role and the name of the copy catalogue (the test ids only for what the screen shows once revealed). */
export const bg = {
  accountId: (page: Page): Locator => page.getByLabel(t('admin.breakglass.account.label'), { exact: true }),
  reason: (page: Page): Locator => page.getByLabel(t('admin.modules.reason.label'), { exact: true }),
  confirm: (page: Page): Locator => page.getByLabel(t('admin.breakglass.confirm.label'), { exact: true }),
  code: (page: Page): Locator => page.getByLabel(t('auth.mfa.code.label'), { exact: true }),
  verify: (page: Page): Locator => page.getByRole('button', { name: t('admin.breakglass.mfa.submit'), exact: true }),
  reveal: (page: Page): Locator => page.getByRole('button', { name: t('admin.breakglass.reveal.button'), exact: true }),
  done: (page: Page): Locator => page.getByRole('button', { name: t('admin.breakglass.revealed.done'), exact: true }),
  show: (page: Page): Locator => page.getByRole('button', { name: t('admin.breakglass.revealed.show'), exact: true }),
  hide: (page: Page): Locator => page.getByRole('button', { name: t('admin.breakglass.revealed.hide'), exact: true }),
  secret: (page: Page): Locator => page.getByTestId('secret-value'),
  panel: (page: Page): Locator => page.getByTestId('breakglass-panel'),
}

/** Steps 1 to 3: the account id, the reason and the account id typed again. */
export async function fillSteps(page: Page, input: { accountId: string; reason: string; confirm?: string }): Promise<void> {
  await bg.accountId(page).fill(input.accountId)
  await bg.reason(page).fill(input.reason)
  await bg.confirm(page).fill(input.confirm ?? input.accountId)
}

/** Step 4: a code of the admin's factor that no step of this run has used, checked by the screen; waits for "the code was accepted". */
export async function enterFreshCode(page: Page, secret: string): Promise<void> {
  await expect(bg.code(page), 'the code field is open once steps 1 to 3 are in place').toBeEnabled()
  await bg.code(page).fill(await freshCode(secret))
  await bg.verify(page).click()
  await expect(page.getByText(t('admin.breakglass.mfa.verified'), { exact: true }), 'the screen says the code was accepted').toBeVisible()
}

/** Presses the reveal button and returns the platform's answer to it. */
export async function pressReveal(page: Page): Promise<Response> {
  const answered = page.waitForResponse((r) => new URL(r.url()).pathname === BREAKGLASS_REVEAL_PATH && r.request().method() === 'POST', { timeout: 30_000 })
  await bg.reveal(page).click()
  return answered
}

/** The platform's error code of an answer the page got (undefined when the body is no envelope). */
export async function pageErrorCode(res: Response): Promise<string | undefined> {
  try {
    return ((await res.json()) as { error?: { code?: string } }).error?.code
  } catch {
    return undefined
  }
}
