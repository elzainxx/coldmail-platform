// What the screen specs of the admin console's second step, users and unit costs share (Phase 7, chunk C13, specs part 2: admin-mfa, admin-users, admin-costs, admin-users-a11y): a browser window of their own, entering
// the admin area through the second-step screen whichever of the two the platform shows, counting the requests a page makes, reading a definition list, a masked picture, and a few small API reads of the user's side.
// Every control is found by ROLE and the NAME of the copy catalogue (`t()`); the only test ids are the ones the spec of the phase lists (admin-user-row-<id>, admin-unit-row-<unit>, admin-m3sync-row-<id>,
// admin-ledger-row-<id>, admin-balance-row-<m1|m2>, reason-count) and the enrol screen's `mfa-secret`.
//
// WHY A WINDOW OF ITS OWN. An admin sign-in costs one TOTP code (admin.ts: never the same step twice, a fourth code of one secret inside a minute waits for the next step), and a serial spec of ten tests that signed in
// ten times would spend minutes on the clock alone. So a serial spec opens ONE window in `beforeAll`, signs in once, and every test of it uses that page. It is made with the options of the config spelled out
// (a context a spec makes itself is not given the config's `use` for certain), and a failed test attaches a picture of the page (a window of this kind has no trace of its own).
//
// WHICH SECOND-STEP SCREEN. The stage makes the administrators with no factor, and the FIRST helper that needs one enrols it: another spec of the run (the access sweep of the admin API, which sorts before these files)
// takes an aal2 token for admin `a` through the platform's route, and then the browser meets the CODE screen, not the enrol screen. A spec that must pass in either order therefore asks the screen which it is
// (`secondStepShown`) and answers that one. The enrol screen's own content is judged on the administrator who NEVER enrols (`nomfa`), which always shows it.
//
// NOTHING HERE PRINTS A SECRET, A CODE OR A TOKEN. A wrong code is made so that it is none of the codes GoTrue would accept (the five steps around now), never printed.
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect, type APIRequestContext, type Browser, type BrowserContext, type Locator, type Page, type PlaywrightWorkerArgs, type TestInfo } from '@playwright/test'
import { t, type CopyKey } from '../../src/copy/index.ts'
import { answerMfa, enrolMfa, needSecret, signInAs } from './admin.ts'
import { appUrl, shotsDir } from './env.ts'
import { escapeRegExp } from './flows-data.ts'
import { h1 } from './flows-ui.ts'
import { codeForStep, stepOf } from './totp.ts'

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// a window of the spec's own
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export interface OpenPage {
  context: BrowserContext
  page: Page
}

/** A new browser context and page with the options of playwright.config.ts (the self-signed certificate, English, UTC: the dates the page writes are then the ones the spec computes) and its time limits. */
export async function openPage(browser: Browser): Promise<OpenPage> {
  const context = await browser.newContext({ baseURL: appUrl(), ignoreHTTPSErrors: true, locale: 'en-US', timezoneId: 'UTC', acceptDownloads: true })
  context.setDefaultTimeout(15_000)
  context.setDefaultNavigationTimeout(30_000)
  return { context, page: await context.newPage() }
}

/** A request context (its own cookie jar) for the platform's origin, for the calls a spec makes AS a user the browser also signs in. */
export async function openApi(playwright: PlaywrightWorkerArgs['playwright']): Promise<APIRequestContext> {
  return playwright.request.newContext({ baseURL: appUrl(), ignoreHTTPSErrors: true })
}

/** A picture of the page at a failure, for a window the runner made no trace of (a test of a serial spec that shares one page). Call it from `afterEach`. */
export async function attachPageOnFailure(page: Page | undefined, testInfo: TestInfo, name = 'the page at the failure'): Promise<void> {
  if (page === undefined || testInfo.status === testInfo.expectedStatus) return
  try {
    await testInfo.attach(name, { body: await page.screenshot({ fullPage: true, animations: 'disabled', caret: 'hide' }), contentType: 'image/png' })
  } catch {
    // the page is gone: the failure message says enough
  }
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the navigations
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export const mainNav = (page: Page): Locator => page.getByRole('navigation', { name: t('common.nav.label') })
export const adminNav = (page: Page): Locator => page.getByRole('navigation', { name: t('admin.nav.label') })

/** The admin navigation's entries, in the order the shell shows them (the names are the catalogue's). */
export const ADMIN_NAV_NAMES = [t('admin.nav.users'), t('admin.nav.costs'), t('admin.nav.jobs'), t('admin.nav.audit'), t('admin.nav.modules'), t('admin.nav.admins'), t('admin.nav.breakglass')] as const

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the second step
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export type SecondStep = 'enrol' | 'verify'

/** The admin area asked for the second step: which of the two screens is it (the enrol screen of an administrator with no verified factor, or the code screen)? */
export async function secondStepShown(page: Page): Promise<SecondStep> {
  const enrol = h1(page, t('auth.mfa.enroll.title'))
  const verify = h1(page, t('auth.mfa.verify.title'))
  await expect(enrol.or(verify), 'the admin area asked for the second step').toBeVisible()
  return (await enrol.isVisible()) ? 'enrol' : 'verify'
}

/** The code field of either screen (one field: its label is the catalogue's). */
export const codeField = (page: Page): Locator => page.getByLabel(t('auth.mfa.code.label'), { exact: true })

/** A six-digit code that GoTrue would refuse: none of the codes of the five steps around now for the secret (GoTrue accepts three; two more are margin). Never printed. */
export function wrongCode(secret: string): string {
  const step = stepOf(Date.now())
  const accepted = new Set([-2, -1, 0, 1, 2].map((d) => codeForStep(secret, step + d)))
  for (let n = 0; n < 1_000_000; n += 111_111) {
    const code = String(n).padStart(6, '0')
    if (!accepted.has(code)) return code
  }
  throw new Error('no code of the candidate list is outside the accepted ones')
}

/**
 * Signs the administrator in through the sign-in page, enters the admin area at `path` and passes the second step: through the ENROL screen when the administrator has no verified factor yet (the secret is
 * read from the screen and kept, as admin.ts documents), through the CODE screen when one exists. Returns which screen it was.
 */
export async function openAdminArea(page: Page, who: 'a' | 'b', path = '/admin/users'): Promise<SecondStep> {
  await signInAs(page, who)
  await page.goto(path)
  const step = await secondStepShown(page)
  if (step === 'enrol') await enrolMfa(page, who)
  else await answerMfa(page, needSecret(who))
  return step
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// what the page asked, and what it was answered
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export interface AdminAnswer {
  method: string
  path: string
  status: number
}

export interface Tracker {
  /** how many requests of the method went to a path matching the pattern since the tracker began (the page's own fetches: a request that was refused before it was sent is not counted) */
  requests(method: string, path: RegExp): number
  /** every answer under /v1/admin/ the page got, in order */
  adminAnswers(): AdminAnswer[]
}

/** Starts counting what the page asks and what the platform answers under /v1/admin/. Nothing is recorded but the method, the path and the status: never a body, a header or a query. */
export function track(page: Page): Tracker {
  const sent: Array<{ method: string; path: string }> = []
  const answers: AdminAnswer[] = []
  page.on('request', (r) => {
    sent.push({ method: r.method(), path: new URL(r.url()).pathname })
  })
  page.on('response', (r) => {
    const path = new URL(r.url()).pathname
    if (path.startsWith('/v1/admin/')) answers.push({ method: r.request().method(), path, status: r.status() })
  })
  return {
    requests: (method, path) => sent.filter((s) => s.method === method && path.test(s.path)).length,
    adminAnswers: () => [...answers],
  }
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// reading a screen
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The value (`dd`) that follows the term (`dt`) with exactly this text, in a definition list of the page or of a region of it. */
export function valueOf(scope: Page | Locator, term: string): Locator {
  return scope
    .getByRole('term')
    .filter({ hasText: new RegExp(`^${escapeRegExp(term)}$`) })
    .locator('xpath=following-sibling::*[1]')
}

/** "Module 1": the name the users screens give a module (the catalogue's; a module the catalogue does not know is its id). */
export function moduleName(module: string): string {
  return t(`admin.users.module.${module}` as CopyKey) || module
}

/** What a ledger row of this kind is called on the page ("Grant", "Credits removed", "Module 3 enabled"). */
export function kindWord(kind: string): string {
  return t(`admin.users.kind.${kind}` as CopyKey)
}

/** A change of a balance as the ledger writes it: "+1,200", "-400", "0". */
export function signedNumber(n: number): string {
  const nf = new Intl.NumberFormat('en-US')
  if (n > 0) return `+${nf.format(n)}`
  if (n < 0) return `-${nf.format(-n)}`
  return '0'
}

/** A time as the page writes it: the app's own format (en-US, medium date, short time) in the browser's own zone, asked of the browser so that no other ICU version can differ. */
export async function pageDate(page: Page, iso: string): Promise<string> {
  return page.evaluate((v) => new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(v)), iso)
}

/** The theme in force on the page: 'dark' when the page was switched to it, else 'light'. */
export async function themeOf(page: Page): Promise<'light' | 'dark'> {
  return (await page.evaluate(() => document.documentElement.getAttribute('data-theme'))) === 'dark' ? 'dark' : 'light'
}

/** Switches the page to the theme with the theme button of the top bar (the button names what it will do). */
export async function chooseTheme(page: Page, theme: 'light' | 'dark'): Promise<void> {
  if ((await themeOf(page)) === theme) return
  await page.getByRole('button', { name: t(theme === 'dark' ? 'common.theme.toDark' : 'common.theme.toLight'), exact: true }).click()
  expect(await themeOf(page), `the page is in the ${theme} theme`).toBe(theme)
}

/** The two numbers of a balance row of the user's page (`admin-balance-row-m1`): available and reserved, as the page shows them. */
export async function balanceRow(page: Page, module: 'm1' | 'm2'): Promise<{ available: number; reserved: number }> {
  const cells = page.getByTestId(`admin-balance-row-${module}`).getByRole('cell')
  await expect(cells).toHaveCount(2)
  const [available, reserved] = await cells.allInnerTexts()
  return { available: Number((available ?? '').replace(/[^\d]/g, '')), reserved: Number((reserved ?? '').replace(/[^\d]/g, '')) }
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// a picture with the secrets of the enrol screen hidden
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/**
 * `shot` (shots.ts), with the regions in `masks` painted over. The enrol screen shows a TOTP secret as text and as a QR picture: the secret of a throw-away stack's factor that is never verified, but the
 * pictures are uploaded as an artifact of a public repository, so the two regions are not in them. Same naming rule and directory as `shot`.
 */
export async function shotMasked(page: Page, name: string, masks: Locator[]): Promise<string> {
  if (!/^[a-z0-9][a-z0-9-]*$/.test(name)) throw new Error(`the screenshot name '${name}' must be lower case letters, digits and hyphens, starting with a letter or a digit`)
  mkdirSync(shotsDir(), { recursive: true })
  const path = join(shotsDir(), `${name}.png`)
  await page.screenshot({ path, fullPage: true, animations: 'disabled', caret: 'hide', mask: masks, maskColor: '#808080' })
  return path
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the user's side, through the API
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The platform's sign in for a user (`POST /session/login`): the status, and the access token when it was a 200. The helper of users.ts throws on a status it does not know; this one reports it. */
export async function userSignIn(request: APIRequestContext, who: { email: string; password: string }): Promise<{ status: number; accessToken: string | null }> {
  const res = await request.post('/session/login', { data: { email: who.email, password: who.password } })
  if (res.status() !== 200) return { status: res.status(), accessToken: null }
  const body = (await res.json()) as { access_token?: unknown }
  return { status: 200, accessToken: typeof body.access_token === 'string' && body.access_token !== '' ? body.access_token : null }
}

/** The status the user API answers to `GET /v1/me` for this access token (200 for a user who may use the app, 401 for one it refuses). */
export async function meStatus(request: APIRequestContext, accessToken: string): Promise<number> {
  return (await request.get('/v1/me', { headers: { Authorization: `Bearer ${accessToken}` } })).status()
}

/** The body of `GET /v1/me` as far as a spec reads it. */
export async function meOf(request: APIRequestContext, accessToken: string): Promise<{ email?: string; is_admin?: boolean }> {
  const res = await request.get('/v1/me', { headers: { Authorization: `Bearer ${accessToken}` } })
  if (res.status() !== 200) throw new Error(`GET /v1/me answered ${res.status()}`)
  return (await res.json()) as { email?: string; is_admin?: boolean }
}
