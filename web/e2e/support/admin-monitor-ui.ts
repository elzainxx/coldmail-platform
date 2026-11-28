// What the specs of the admin console's MONITORING, AUDIT LOG and IMPERSONATION screens share (Phase 7, chunk C13, specs part 3: admin-monitor, admin-audit, admin-impersonation, admin-monitor-a11y): a
// browser window of the spec's own, entering the admin area through the code screen, the filters and the dialogs of the screens, the checks that the screens' text is clean (no raw JSON, no stack, no
// secret, none of the OPERATOR's deny-list), and the safety check of the sandboxed frame (a script of a user's template did not run).
//
// WHY A WINDOW OF ITS OWN. An admin sign-in costs one TOTP code (admin.ts: never the same step twice, a fourth code of one secret inside a minute waits for the next step), so a serial spec opens ONE window
// in `beforeAll`, signs in once, and every test of it uses that page. It is made with the options of the config spelled out (a context a spec makes itself is not given the config's `use` for certain), and a
// failed test attaches a picture of the page (a window of this kind has no trace of its own).
//
// WHICH SECOND-STEP SCREEN. `enterAdmin` takes the admin's aal2 token through the platform's route FIRST (admin.ts: it enrols the factor when nobody has, and keeps the secret), THEN signs the browser in:
// GoTrue ends a user's other sessions below aal2 when a factor is verified, so the browser's pending aal1 session must not exist yet. The browser then always meets the CODE screen, never the enrol screen.
//
// NOTHING HERE PRINTS A SECRET, A CODE, A TOKEN OR AN ADDRESS: a failed check names what it looked for and how many, never the text of the page.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, type APIRequestContext, type Browser, type BrowserContext, type Locator, type Page, type PlaywrightWorkerArgs, type TestInfo } from '@playwright/test'
import { catalogue, t } from '../../src/copy/index.ts'
import { adminToken, answerMfa, needSecret, signInAs } from './admin.ts'
import { findInternalWords, readablePage } from './copy.ts'
import { appUrl } from './env.ts'
import { escapeRegExp } from './flows-data.ts'
import { h1 } from './flows-ui.ts'

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// a window of the spec's own
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export interface OpenWindow {
  context: BrowserContext
  page: Page
}

/** A new browser context and page with the options of playwright.config.ts (the self-signed certificate, English, UTC: the dates the page writes are then the ones the spec computes) and its time limits. */
export async function openWindow(browser: Browser): Promise<OpenWindow> {
  const context = await browser.newContext({ baseURL: appUrl(), ignoreHTTPSErrors: true, locale: 'en-US', timezoneId: 'UTC', acceptDownloads: true })
  context.setDefaultTimeout(15_000)
  context.setDefaultNavigationTimeout(30_000)
  return { context, page: await context.newPage() }
}

/** A request context (its own cookie jar) for the platform's origin: the calls a spec makes through the API, as a user or as an admin. */
export async function openApi(playwright: PlaywrightWorkerArgs['playwright']): Promise<APIRequestContext> {
  return playwright.request.newContext({ baseURL: appUrl(), ignoreHTTPSErrors: true })
}

/** A picture of the page at a failure, for a window the runner made no trace of. Call it from `afterEach`. */
export async function attachPageOnFailure(page: Page | undefined, testInfo: TestInfo): Promise<void> {
  if (page === undefined || testInfo.status === testInfo.expectedStatus) return
  try {
    await testInfo.attach('the page at the failure', { body: await page.screenshot({ fullPage: true, animations: 'disabled', caret: 'hide' }), contentType: 'image/png' })
  } catch {
    // the page is gone: the failure message says enough
  }
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// entering the admin area
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export type AdminWho = 'a' | 'b'

/** Signs the administrator in through the sign-in page, goes to `path` and answers the code screen with a code of the secret the helpers kept. Returns when the code screen has closed. */
export async function enterAdmin(page: Page, api: APIRequestContext, who: AdminWho, path: string): Promise<void> {
  await adminToken(api, who) // the factor exists and its secret is kept; BEFORE the browser's own sign in (see the header)
  await signInAs(page, who)
  await page.goto(path)
  await answerMfa(page, needSecret(who))
}

/**
 * Opens `path` in a page of a window that is already signed in (another tab of the same context, or a reload): the session survives a load, so the page comes up as the admin area at once; the code screen
 * is answered if the platform asks for it all the same. Waits for `landed` (the heading of the page asked for).
 */
export async function openAdminPath(page: Page, who: AdminWho, path: string, landed: Locator): Promise<void> {
  await page.goto(path)
  const code = h1(page, t('auth.mfa.verify.title'))
  await expect(landed.or(code), 'the admin page, or the code screen, is shown').toBeVisible()
  if (await code.isVisible()) await answerMfa(page, needSecret(who))
  await expect(landed).toBeVisible()
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// reading a screen
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export const mainNav = (page: Page): Locator => page.getByRole('navigation', { name: t('common.nav.label') })
export const adminNav = (page: Page): Locator => page.getByRole('navigation', { name: t('admin.nav.label') })

/** The value (`dd`) that follows the term (`dt`) with exactly this text, in a definition list of the page or of a region of it. */
export function fieldOf(scope: Page | Locator, term: string): Locator {
  return scope
    .getByRole('term')
    .filter({ hasText: new RegExp(`^${escapeRegExp(term)}$`) })
    .locator('xpath=following-sibling::*[1]')
}

/** The text of the page's own document (not an iframe's, not an attribute): what `document.body.textContent` holds. */
export async function bodyText(page: Page): Promise<string> {
  return page.evaluate(() => document.body.textContent ?? '')
}

/** True when the page's own text holds the needle (a boolean, never the text). */
export async function pageSays(page: Page, needle: string): Promise<boolean> {
  return (await bodyText(page)).includes(needle)
}

/** How many requests of the method went to a path matching the pattern since the watch began (the page's own fetches). */
export interface RequestWatch {
  count(method: string, path: RegExp): number
  documents(): number
}

/** Starts counting what the page asks: by method and path, and how many of them were documents (a reload or a navigation: a page that updates by itself asks for none). */
export function watchRequests(page: Page): RequestWatch {
  const sent: Array<{ method: string; path: string; document: boolean }> = []
  page.on('request', (r) => {
    sent.push({ method: r.method(), path: new URL(r.url()).pathname, document: r.isNavigationRequest() && r.resourceType() === 'document' })
  })
  return {
    count: (method, path) => sent.filter((s) => s.method === method && path.test(s.path)).length,
    documents: () => sent.filter((s) => s.document).length,
  }
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the text of an admin screen is clean (decision 18 of Docs/phase-7-spec.md)
// ---------------------------------------------------------------------------------------------------------------------------------------------------

const COPY_TEST = fileURLToPath(new URL('../../src/copy/copy.test.ts', import.meta.url))

function listIn(source: string, name: string): string[] {
  const m = new RegExp(`const ${name} = \\[([\\s\\S]*?)\\]`).exec(source)
  return m?.[1] === undefined ? [] : [...m[1].matchAll(/'([^']+)'/g)].map((x) => x[1] ?? '').filter((w) => w !== '')
}

/**
 * The deny-list of the ADMIN screens: the user-app list of internal words minus the words an operator uses all day (`INTERNAL_WORDS` and `OPERATOR_WORDS` of web/src/copy/copy.test.ts, read from that file so
 * that the unit test and the browser check can never name different words). The long list of internal-words.json (a user's screens) is NOT applied to an admin page (decision 18).
 */
export function adminDenyWords(): string[] {
  const source = readFileSync(COPY_TEST, 'utf8')
  const internal = listIn(source, 'INTERNAL_WORDS')
  const operator = listIn(source, 'OPERATOR_WORDS')
  if (internal.length < 8 || operator.length < 2) throw new Error('web/src/copy/copy.test.ts no longer has INTERNAL_WORDS and OPERATOR_WORDS as plain lists of words: the admin deny-list cannot be read (a check that denies nothing proves nothing)')
  const words = internal.filter((w) => !operator.includes(w.toLowerCase())).map((w) => w.toLowerCase())
  if (words.length === 0 || words.length === internal.length) throw new Error('the admin deny-list is empty, or it is not shorter than the user-app one: the operator words were not subtracted')
  return words
}

interface RawPattern {
  name: string
  test: RegExp
}

/** What a screen never shows as text: raw JSON, an error's class and its stack, an object printed as a string, an unfilled value, and anything shaped like a secret. */
export const RAW_PATTERNS: readonly RawPattern[] = [
  { name: 'raw JSON (a brace followed by a quote)', test: /\{\s*"/ },
  { name: 'an Error: line', test: /\b[A-Za-z]*Error:/ },
  { name: 'a stack frame', test: /\bat\s+[\w$.<>]+\s*\([^)]*:\d+:\d+\)|\bat\s+\S*\.(?:js|jsx|ts|tsx|mjs):\d+(?::\d+)?/ },
  { name: 'an object printed as a string', test: /\[object\s/i },
  { name: 'an unfilled value (undefined or NaN)', test: /\b(undefined|NaN)\b/ },
  { name: 'a token shaped like a JWT', test: /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\./ },
  { name: 'a Bearer credential', test: /\bBearer\s+[A-Za-z0-9._-]{12,}/ },
  { name: 'a private key block', test: /-----BEGIN [A-Z ]*KEY-----/ },
  { name: 'a long unbroken secret-looking string (44 or more letters, digits and signs)', test: /[A-Za-z0-9+/_-]{44,}/ },
]

/** The names of the raw patterns the text matches (empty when it is clean). The text is never returned. */
export function rawTextProblems(text: string): string[] {
  return RAW_PATTERNS.filter((p) => p.test.test(text)).map((p) => p.name)
}

/**
 * What a person reads or hears on the page (the walk of copy.ts `readablePage`: visible text, the title, the speakable attributes, no script, style or frame) WITHOUT the regions in `except`. The regions are
 * the places a USER'S OWN CONTENT is shown (a message's subject and text part): the platform wrote none of that text, so a link with a long token in it, or a word that looks like a stack frame, is the
 * user's and not the screen's. Everything outside them is read as strictly as before.
 */
async function readableTextExcept(page: Page, except: Locator[]): Promise<string> {
  const handles = await Promise.all(except.map((l) => l.elementHandle()))
  try {
    return await page.evaluate((skipped) => {
      const out: string[] = [document.title]
      const skip = new Set(['SCRIPT', 'STYLE', 'NOSCRIPT', 'TEMPLATE', 'IFRAME'])
      const walk = (node: Node): void => {
        if (node.nodeType === Node.TEXT_NODE) {
          const text = node.textContent?.trim()
          if (text) out.push(text)
          return
        }
        if (node.nodeType !== Node.ELEMENT_NODE) return
        const el = node as Element
        if (skip.has(el.tagName) || (skipped as Element[]).includes(el)) return
        for (const a of ['aria-label', 'title', 'alt', 'placeholder']) {
          const v = el.getAttribute(a)
          if (v) out.push(v)
        }
        for (const child of Array.from(el.childNodes)) walk(child)
      }
      walk(document.body)
      return out.join('\n')
    }, handles)
  } finally {
    await Promise.all(handles.map((h) => h.dispose()))
  }
}

/**
 * The text a person reads or hears on an ADMIN screen is clean: none of the operator's deny-list (whole words) and none of the raw patterns. The sandboxed frame of a user's own HTML is not read
 * (`readablePage` skips frames): it is the user's content, not the app's. `except`: regions that show a user's own content (see readableTextExcept) are left out of both checks, and the rest of the page is judged as always. A failure names the words and the patterns, never the page.
 */
export async function expectAdminTextClean(page: Page, what: string, options: { except?: Locator[] } = {}): Promise<void> {
  const text = options.except !== undefined && options.except.length > 0 ? await readableTextExcept(page, options.except) : await readablePage(page)
  if (text.trim() === '') throw new Error(`${what}: the page holds no readable text: the copy check proved nothing`)
  const found = findInternalWords(text, adminDenyWords()).map((f) => f.word)
  expect(found, `${what}: words of the operator's deny-list reach the page`).toEqual([])
  expect(rawTextProblems(text), `${what}: raw text (JSON, a stack, a secret) reaches the page`).toEqual([])
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// a script of a user's template does not run (the technique of sandbox.spec.ts, for the frames of the admin screens)
// ---------------------------------------------------------------------------------------------------------------------------------------------------

async function appDocument(page: Page) {
  return await page.evaluate(() => ({
    scripts: Array.from(document.scripts).map((s) => s.getAttribute('src') ?? '(inline)'),
    scriptHoldsMessage: Array.from(document.scripts).some((s) => (s.textContent ?? '').includes('__pwned')),
    elementsOfTheMessage: document.querySelectorAll('img[onerror], a[href^="javascript:"], form[action="/v1/jobs"], object, embed').length,
    title: document.title,
    pwned: Reflect.get(window, '__pwned') !== undefined,
  }))
}

export interface SandboxWatch {
  /** Waits a quiet moment (a negative has no event to wait for) and asserts that nothing of the template ran or got into the app's own document. */
  expectNothingRan(what: string): Promise<void>
}

/** Starts watching the page: the app's own scripts and title are noted now, and a dialog, a popup or a navigation of the main frame from now on is counted. Call it once the screen has settled. */
export async function watchSandbox(page: Page): Promise<SandboxWatch> {
  const seen = { dialogs: 0, popups: 0, navigations: 0 }
  page.on('dialog', (d) => {
    seen.dialogs++
    void d.dismiss()
  })
  page.on('popup', () => {
    seen.popups++
  })
  page.on('framenavigated', (f) => {
    if (f === page.mainFrame()) seen.navigations++
  })
  const baseline = await appDocument(page)
  return {
    async expectNothingRan(what: string): Promise<void> {
      await page.waitForTimeout(1500) // a script that could run would have run within this
      const now = await appDocument(page)
      expect(now.pwned, `${what}: window.__pwned is undefined in the app's page`).toBe(false)
      expect(now.title, `${what}: the document title is the one it had`).toBe(baseline.title)
      expect(now.scripts, `${what}: the app's scripts are the same as before (none was added, none is inline)`).toEqual(baseline.scripts)
      expect(now.scriptHoldsMessage, `${what}: no script of the document holds the message`).toBe(false)
      expect(now.elementsOfTheMessage, `${what}: no element of the message is in the app's own document`).toBe(0)
      expect(seen.dialogs, `${what}: no dialog opened`).toBe(0)
      expect(seen.popups, `${what}: no popup opened`).toBe(0)
      expect(seen.navigations, `${what}: the page was not navigated`).toBe(0)
    },
  }
}

/** The frame is the sandbox the platform promises: `sandbox` present and EMPTY (so no `allow-*` token), a `srcdoc`, and no `src`. */
export async function expectSandboxedFrame(frame: Locator, what: string): Promise<void> {
  await expect(frame, `${what}: the frame is on the page`).toHaveCount(1)
  expect(await frame.getAttribute('sandbox'), `${what}: sandbox is present and empty (no allow- token)`).toBe('')
  expect(await frame.getAttribute('src'), `${what}: the frame has no src`).toBeNull()
  expect(await frame.getAttribute('srcdoc'), `${what}: the frame has a srcdoc`).not.toBeNull()
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the dialogs of the screens
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The reason field of an open dialog (its label is the catalogue's). */
export const reasonField = (dialog: Locator): Locator => dialog.getByLabel(t('admin.monitor.reason.label'), { exact: true })

/** The catalogue's lines for a refused move (`409 conflict` and each of its closed words): the ones that need no number. The page shows ONE of them, whichever word the platform gave. */
export function conflictLines(): string[] {
  const lines = Object.entries(catalogue as Record<string, string>)
    .filter(([key, value]) => (key === 'error.conflict' || key.startsWith('error.conflict.')) && !/[{}]/.test(value))
    .map(([, value]) => value)
  if (lines.length < 5) throw new Error('the catalogue has fewer than five lines for a refused move: the conflict check would prove nothing')
  return lines
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the theme, and a view as a user
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The theme in force on the page: 'dark' when the page was switched to it, else 'light'. */
export async function themeOf(page: Page): Promise<'light' | 'dark'> {
  return (await page.evaluate(() => document.documentElement.getAttribute('data-theme'))) === 'dark' ? 'dark' : 'light'
}

/** Switches the page to the theme with the theme button of the top bar (the button names what it will do); the choice is kept by the browser, so it holds for the pages that follow. */
export async function chooseTheme(page: Page, theme: 'light' | 'dark'): Promise<void> {
  if ((await themeOf(page)) === theme) return
  await page.getByRole('button', { name: t(theme === 'dark' ? 'common.theme.toDark' : 'common.theme.toLight'), exact: true }).click()
  expect(await themeOf(page), `the page is in the ${theme} theme`).toBe(theme)
}

/** The banner that stays on every page of a view as a user. */
export const impersonationBanner = (page: Page): Locator => page.getByTestId('impersonation-banner')

/**
 * Starts a view as the owner of a job from the job's page, through the dialog (a reason is typed), and waits for the banner and the user's own dashboard. The window then lasts the stack's 2 minutes
 * (PLATFORM_IMPERSONATION_MINUTES): whoever calls this ends the view before it runs out (the banner's end button, or the API), unless the run out IS what the test is about.
 */
export async function startViewFromJob(page: Page, who: AdminWho, jobId: string, email: string, reason: string): Promise<void> {
  await openAdminPath(page, who, `/admin/jobs/${jobId}`, h1(page, t('admin.monitor.job.title')))
  await page.getByRole('button', { name: t('admin.impersonation.open.aria', { email }), exact: true }).click()
  const dialog = page.getByRole('dialog', { name: t('admin.impersonation.dialog.title', { email }) })
  await reasonField(dialog).fill(reason)
  await dialog.getByRole('button', { name: t('admin.impersonation.dialog.confirm'), exact: true }).click()
  await expect(impersonationBanner(page)).toBeVisible()
  await expect(h1(page, t('dashboard.title'))).toBeVisible()
}
