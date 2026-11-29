// The administrators of the specs (Phase 7): who they are, how a spec signs one in through the screens, how it enrols the second step and answers it, and how it calls the admin API as one.
//
// THE CAST (made by the stage, tests/harness/e2e/stage.sh e2e_admins; described in the fixtures file under `admins`; passwords minted per run). Every admin is a platform user with a GoTrue login, a password
// and (for the active ones) a row in platform.admins. NO TOTP factor exists at the start: the specs enrol one through the enrol screen (or, for the helpers that need an admin without a screen, through the
// platform's own route), and the SECRET of the factor is kept by this file (below).
//
//   a         active   the admin of the screen specs: enrols the second step THROUGH THE ENROL SCREEN (`enrolMfa`), then signs in with a code
//   b         active   the second admin: the one `audit.ts` signs in as to READ the audit log (it enrols through the platform's route when nobody has), and the other admin of "who did it" and "one open
//                      impersonation per admin"
//   nomfa     active   an administrator who never enrols a factor: an aal1 session must be refused the admin area and the admin API (`mfa_required`). No helper ever enrols it (`adminToken` refuses)
//   disabled  disabled an administrator whose row has `disabled_at` set: signs in like any user, is refused everywhere as a non-admin (`forbidden`), is never named by the audit log as acting
//
// PHASE 8 (Docs/session-api.md, Docs/admin-api.md): the web enrols nobody but an administrator with a ONE-TIME CODE, and the platform counts only the sessions it verified itself. The stage therefore writes, for each
// administrator who may enrol, a row of platform.admin_enrolment_codes (the platform keeps only its hash) and puts the code in the fixtures file (`enrolment_code`); `a` and `b` use theirs the first time a helper or
// a screen enrols them (`adminToken`, `enrolMfa`), and four more are for the proofs of web/e2e/admin-enrolment.spec.ts:
//
//   c1, c2    active   a live code each: what a code does (c1 through the screen: the code, the picture, the first code, then it is used) and does not do (c2 is refused c1's code, and its own works)
//   late      active   a code that EXPIRED before the run began: it is refused exactly as a wrong one is
//   att       active   a password and no code at all: the person who knows an administrator's password and enrols an authenticator at the login service DIRECTLY (the platform must not honour it)
//
// A CODE IS A CREDENTIAL OF THE RUN: it is never in an assertion message, a log line or a picture (the stage reads every log and the run's own output for it).
//
// THE REPLAY RULE, TOTP SECRETS AND SESSIONS (read before writing a spec that signs the same admin in twice):
//  * Every code comes from `freshCode(secret)` (totp.ts): a step is never handed out twice for one secret in one process, a fourth code inside a minute waits for the next step. GoTrue v2.198.0 itself accepts a
//    code of the previous, the current and the next step and has no replay check, so this is stricter than it needs to be on purpose.
//  * The secret of an enrolled admin is kept in MEMORY of the process AND in a mode-600 file in the runner container's /tmp (`rememberSecret`): Playwright starts a new worker process after a failed test, and a
//    secret held only in memory would leave every later admin test unable to sign in, so one failure would become twenty. The file is the container's: it is never in the artifacts, and the container is removed
//    when the run ends.
//  * GoTrue ends every OTHER session of a user whose assurance level is below aal2 when that user verifies a factor. So: finish the browser's second step (`answerMfa`) BEFORE you take an API token for the
//    same admin, or the API token's verification ends the browser's pending aal1 session. A session that is already aal2 is never ended by another sign in.
//  * An admin whose access token's last TOTP verification is older than PLATFORM_ADMIN_MFA_FRESH_SECONDS (30 in this stack) is refused the break-glass (`mfa_stale`): wait 35 s, or take the token before.
//
// NOTHING HERE PRINTS A PASSWORD, A TOKEN, A SECRET OR A CODE: errors name the admin's tag, the status and the platform's error code (a word of the API).
import { chmodSync, existsSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { expect, type APIRequestContext, type APIResponse, type Page } from '@playwright/test'
import { t } from '../../src/copy/index.ts'
import { h1, signIn } from './flows-ui.ts'
import { freshCode, normalizeSecret } from './totp.ts'
import { fixtures } from './users.ts'

export { freshCode } from './totp.ts'

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// who they are
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export type AdminTag = 'a' | 'b' | 'nomfa' | 'disabled' | 'c1' | 'c2' | 'late' | 'att'

export interface FixtureAdmin {
  tag: string
  id: string
  email: string
  /** the name platform.admins holds and the audit log shows */
  display_name: string
  password: string
  /** false for the administrator whose `disabled_at` the stage set */
  active: boolean
  /** `enrol`: a spec or a helper may enrol the second step; `never`: nothing may (the admin without a factor) */
  mfa: 'enrol' | 'never'
  /** what the stage wrote for the admin in platform.admin_enrolment_codes (Phase 8): a code that is valid now, one that has already expired, or nothing */
  code: 'live' | 'expired' | 'none'
  /** the code itself as the stage minted it: 32 lower-case hexadecimal characters (the platform's canonical form), or '' when there is none. Never in an assertion message. */
  enrolment_code: string
}

/** The administrators of the fixtures file (the file's `admins`; it is additive to the users, so users.ts's own type does not name it). */
export function admins(): Record<string, FixtureAdmin> {
  const list = (fixtures() as unknown as { admins?: Record<string, FixtureAdmin> }).admins
  if (list === undefined) throw new Error('the fixtures file has no `admins`: the stage that wrote it predates Phase 7 (tests/harness/e2e/stage.sh e2e_admins)')
  return list
}

export function admin(tag: AdminTag): FixtureAdmin {
  const a = admins()[tag]
  if (a === undefined) throw new Error(`the fixtures file has no admin '${tag}'`)
  return a
}

export type Who = AdminTag | FixtureAdmin

const whoOf = (w: Who): FixtureAdmin => (typeof w === 'string' ? admin(w) : w)

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the secrets of the enrolled factors
// ---------------------------------------------------------------------------------------------------------------------------------------------------

const SECRETS_FILE = join(tmpdir(), 'e2e-admin-mfa-secrets.json')
const secretsInMemory = new Map<string, string>()

function loadSecretsFile(): Record<string, string> {
  if (!existsSync(SECRETS_FILE)) return {}
  try {
    const parsed = JSON.parse(readFileSync(SECRETS_FILE, 'utf8')) as unknown
    return typeof parsed === 'object' && parsed !== null ? (parsed as Record<string, string>) : {}
  } catch {
    return {}
  }
}

/** Keeps the secret of an admin's enrolled factor (memory, and the container's /tmp file, mode 600: a restarted worker finds it). */
export function rememberSecret(tag: string, secret: string): void {
  const s = normalizeSecret(secret)
  secretsInMemory.set(tag, s)
  const all = { ...loadSecretsFile(), [tag]: s }
  writeFileSync(SECRETS_FILE, JSON.stringify(all), { mode: 0o600 })
  chmodSync(SECRETS_FILE, 0o600)
}

/** The secret of an admin's factor, or undefined when no helper of this run has enrolled one. */
export function mfaSecret(tag: string): string | undefined {
  return secretsInMemory.get(tag) ?? loadSecretsFile()[tag]
}

/** The secret, or a thrown error that says what to do (never the value). */
export function needSecret(tag: string): string {
  const s = mfaSecret(tag)
  if (s === undefined) {
    throw new Error(`no second-step secret is known for the admin '${tag}': it has not been enrolled in this run (enrolMfa(page, '${tag}') through the screen, or adminToken(request, '${tag}') through the platform's route)`)
  }
  return s
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// through the screens
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** Signs in on the sign-in page with the admin's password and waits for the dashboard (an admin lands where any user lands: the admin area is entered afterwards, and asks its code there). */
export async function signInAs(page: Page, who: Who): Promise<void> {
  const a = whoOf(who)
  await signIn(page, { email: a.email, password: a.password })
}

/** The first step of the enrol screen: the one-time enrolment code is typed as given (any case, with or without the groups) and Continue is pressed. It waits for nothing: the caller says what must follow. */
export async function typeEnrolmentCode(page: Page, code: string): Promise<void> {
  await page.getByLabel(t('auth.mfa.enroll.code.label'), { exact: true }).fill(code)
  await page.getByRole('button', { name: t('auth.mfa.enroll.code.submit'), exact: true }).click()
}

/**
 * The enrol screen is showing (the admin area was entered by an administrator the platform has no registered authenticator for): types the administrator's one-time enrolment code (the fixture's, or `options.code`),
 * reads the secret the screen then shows as text, types the current code, confirms, and waits for the screen to go. Returns the secret (normalised: upper case, no spaces); with `tag` it is also kept
 * (`rememberSecret`) for `signInWithMfa` and `adminToken`.
 */
export async function enrolMfa(page: Page, tag?: AdminTag, options: { code?: string } = {}): Promise<string> {
  await expect(h1(page, t('auth.mfa.enroll.title')), 'the enrol screen of the second step is shown').toBeVisible()
  const code = options.code ?? (tag === undefined ? '' : admin(tag).enrolment_code)
  if (code === '') throw new Error(`the enrol screen needs the one-time code of the administrator${tag === undefined ? '' : ` '${tag}'`}: the fixtures hold none (or it was already used), and the screen would refuse it`)
  await typeEnrolmentCode(page, code)
  return finishEnrolment(page, tag)
}

/**
 * The second step of the enrol screen, after the platform accepted the enrolment code (the picture, the key as text, one field): reads the secret, types the current code, confirms, and waits for the screen to
 * go. Returns the secret (normalised: upper case, no spaces); with `tag` it is also kept (`rememberSecret`).
 */
export async function finishEnrolment(page: Page, tag?: string): Promise<string> {
  const shown = page.getByTestId('mfa-secret')
  await expect(shown, 'the platform accepted the enrolment code: the enrol screen shows the secret as text').toBeVisible()
  const secret = normalizeSecret(await shown.innerText())
  if (tag !== undefined) rememberSecret(tag, secret)
  await typeCode(page, await freshCode(secret))
  await page.getByRole('button', { name: t('auth.mfa.enroll.submit'), exact: true }).click()
  await expect(h1(page, t('auth.mfa.enroll.title')), 'the enrol screen closed: the platform accepted the first code (a refused code leaves it open)').toBeHidden()
  return secret
}

/** The verify screen is showing (a verified factor, an aal1 session): types the current code and confirms; waits for the screen to go. */
export async function answerMfa(page: Page, secret: string): Promise<void> {
  await expect(h1(page, t('auth.mfa.verify.title')), 'the code screen of the second step is shown').toBeVisible()
  await typeCode(page, await freshCode(secret))
  await page.getByRole('button', { name: t('auth.mfa.verify.submit'), exact: true }).click()
  await expect(h1(page, t('auth.mfa.verify.title')), 'the code screen closed: the platform accepted the code (a refused code leaves it open)').toBeHidden()
}

async function typeCode(page: Page, code: string): Promise<void> {
  await page.getByLabel(t('auth.mfa.code.label'), { exact: true }).fill(code)
}

/**
 * Signs the admin in through the sign-in page, enters the admin area (`entry`: a path for `page.goto`, which a reload-proof session survives, or a function that clicks to it) and answers the code screen with
 * a code of the secret the helpers kept for the admin (or the one given). Returns when the code screen has closed.
 */
export async function signInWithMfa(page: Page, who: Who, entry: string | ((page: Page) => Promise<void>), secret?: string): Promise<void> {
  const a = whoOf(who)
  const s = secret ?? needSecret(a.tag)
  await signInAs(page, a)
  if (typeof entry === 'string') await page.goto(entry)
  else await entry(page)
  await answerMfa(page, s)
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// through the API: a session without a screen
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The platform's error envelope as far as a spec reads it: the word (a fixed code per failure), never the message. */
interface Envelope {
  error?: { code?: string }
}

async function describe(res: APIResponse): Promise<string> {
  let code = ''
  try {
    code = ((await res.json()) as Envelope).error?.code ?? ''
  } catch {
    // not JSON: the status says enough
  }
  return `status ${res.status()}${code === '' ? '' : `, code ${code}`}`
}

/** The error code of an answer (undefined when the body is no envelope). */
export async function errorCode(res: APIResponse): Promise<string | undefined> {
  try {
    return ((await res.json()) as Envelope).error?.code
  } catch {
    return undefined
  }
}

async function okJson<T>(res: APIResponse, expected: number | readonly number[], what: string): Promise<T> {
  const want = typeof expected === 'number' ? [expected] : expected
  if (!want.includes(res.status())) throw new Error(`${what} answered ${await describe(res)} (wanted ${want.join(' or ')})`)
  return (await res.json()) as T
}

interface SessionBody {
  access_token?: string
  expires_in?: number
  aal?: string
  factors?: Array<{ id: string; type: string; status: string }>
}

/** `POST /session/login`: the answer's body when the platform accepted the password (a refusal throws, naming the code). The cookie goes into the request context's jar, as a browser's would. */
export async function login(request: APIRequestContext, who: Who): Promise<Required<Pick<SessionBody, 'access_token'>> & SessionBody> {
  const a = whoOf(who)
  const body = await okJson<SessionBody>(await request.post('/session/login', { data: { email: a.email, password: a.password } }), 200, `the sign in of the admin '${a.tag}'`)
  if (typeof body.access_token !== 'string' || body.access_token === '') throw new Error(`the sign in of the admin '${a.tag}' answered no access token`)
  return body as Required<Pick<SessionBody, 'access_token'>> & SessionBody
}

/** `POST /session/mfa/verify`: the access token (aal2) the platform gave for a code of the factor. */
export async function verifyMfa(request: APIRequestContext, accessToken: string, factorId: string, code: string, tag: string): Promise<string> {
  const body = await okJson<SessionBody>(
    await request.post('/session/mfa/verify', { headers: { Authorization: `Bearer ${accessToken}` }, data: { factor_id: factorId, code } }),
    200,
    `the second step of the admin '${tag}'`,
  )
  if (typeof body.access_token !== 'string' || body.aal !== 'aal2') throw new Error(`the second step of the admin '${tag}' did not give an aal2 session`)
  return body.access_token
}

/** What `GET /session/me` says (Docs/session-api.md): which step of the second factor the PLATFORM says this signed-in person is at. */
export interface SessionMe {
  admin: boolean
  /** `enrol` (no registered authenticator: only a code lets them enrol one), `verify` (one is registered, this session is not verified), `ok`, or `''` for a person who is not an active administrator */
  admin_mfa: '' | 'enrol' | 'verify' | 'ok'
  /** the factor the platform enrolled (`''` in the `enrol` state and for anybody else) */
  admin_factor_id: string
  aal: string
}

/** `GET /session/me` with an access token: where the platform says the second step stands. */
export async function sessionMe(request: APIRequestContext, accessToken: string, what = 'the signed-in person'): Promise<SessionMe> {
  return okJson<SessionMe>(await request.get('/session/me', { headers: { Authorization: `Bearer ${accessToken}` } }), 200, `GET /session/me of ${what}`)
}

interface CachedToken {
  accessToken: string
  /** ms since the epoch after which it is not used again (a margin before its real end) */
  until: number
}

const tokens = new Map<string, CachedToken>()

/** Drops the cached token of an admin (after a spec ended or replaced its session on purpose). */
export function forgetToken(tag: string): void {
  tokens.delete(tag)
}

/**
 * An access token of the admin at aal2, WITHOUT a screen: signs in through POST /session/login, asks the platform where the second step stands (`GET /session/me`: the platform's own record, never the list of factors
 * the login service holds) and answers it. When the admin has no registered authenticator yet it enrols one through the platform's own route with the admin's one-time enrolment code
 * (POST /session/mfa/enroll {enrolment_code}) and keeps the secret: only for an admin whose fixture says `mfa: enrol` (an admin that never enrols is never enrolled by a helper: its whole point is that it has none);
 * the first verification uses the code up. Otherwise it answers with a code of the secret the helpers kept, for the factor the platform names. The token is cached for the process until shortly before it ends.
 * See the header on the sessions GoTrue ends.
 */
export async function adminToken(request: APIRequestContext, who: Who, options: { fresh?: boolean } = {}): Promise<string> {
  const a = whoOf(who)
  const cached = tokens.get(a.tag)
  if (options.fresh !== true && cached !== undefined && Date.now() < cached.until) return cached.accessToken
  const session = await login(request, a)
  const me = await sessionMe(request, session.access_token, `the admin '${a.tag}'`)
  let accessToken: string
  if (me.admin_mfa === 'enrol') {
    if (a.mfa === 'never') throw new Error(`the admin '${a.tag}' is one that never has a second step: no helper enrols it, so it has no aal2 token`)
    if (a.enrolment_code === '') throw new Error(`the admin '${a.tag}' has no one-time enrolment code in the fixtures (the stage wrote none), so nothing can enrol it`)
    const enrol = await okJson<{ factor_id?: string; secret?: string }>(
      await request.post('/session/mfa/enroll', { headers: { Authorization: `Bearer ${session.access_token}` }, data: { enrolment_code: a.enrolment_code } }),
      200,
      `the enrolment of the admin '${a.tag}' (its one-time code was refused: used by another helper or screen already, or expired)`,
    )
    if (typeof enrol.factor_id !== 'string' || typeof enrol.secret !== 'string') throw new Error(`the enrolment of the admin '${a.tag}' answered no factor`)
    rememberSecret(a.tag, enrol.secret)
    accessToken = await verifyMfa(request, session.access_token, enrol.factor_id, await freshCode(enrol.secret), a.tag)
  } else if (me.admin_mfa === 'verify') {
    accessToken = await verifyMfa(request, session.access_token, me.admin_factor_id, await freshCode(needSecret(a.tag)), a.tag)
  } else {
    throw new Error(`the platform says the admin '${a.tag}' is at the step '${me.admin_mfa}' (admin: ${String(me.admin)}): there is no second step for a helper to take`)
  }
  tokens.set(a.tag, { accessToken, until: Date.now() + Math.max(60, (session.expires_in ?? 3600) - 300) * 1000 })
  return accessToken
}

export type Query = Record<string, string | number | boolean>

/** The API of the admin console as one admin calls it: every call carries the admin's Bearer token (and the extra headers, e.g. `X-Impersonation`). The `*Json` calls throw, naming the call, the status and the platform's error code, unless the status is the expected one. */
export interface AdminApi {
  get(path: string, query?: Query): Promise<APIResponse>
  post(path: string, data?: unknown): Promise<APIResponse>
  put(path: string, data?: unknown): Promise<APIResponse>
  getJson<T>(path: string, query?: Query, expected?: number | readonly number[]): Promise<T>
  postJson<T>(path: string, data?: unknown, expected?: number | readonly number[]): Promise<T>
  putJson<T>(path: string, data?: unknown, expected?: number | readonly number[]): Promise<T>
}

export function api(request: APIRequestContext, token: string, extraHeaders: Record<string, string> = {}): AdminApi {
  const headers = { Authorization: `Bearer ${token}`, ...extraHeaders }
  const get = (path: string, query?: Query) => request.get(path, { headers, ...(query === undefined ? {} : { params: query }) })
  const post = (path: string, data?: unknown) => request.post(path, { headers, ...(data === undefined ? {} : { data }) })
  const put = (path: string, data?: unknown) => request.put(path, { headers, ...(data === undefined ? {} : { data }) })
  return {
    get,
    post,
    put,
    getJson: async <T>(path: string, query?: Query, expected: number | readonly number[] = 200) => okJson<T>(await get(path, query), expected, `GET ${path}`),
    postJson: async <T>(path: string, data?: unknown, expected: number | readonly number[] = [200, 201]) => okJson<T>(await post(path, data), expected, `POST ${path}`),
    putJson: async <T>(path: string, data?: unknown, expected: number | readonly number[] = 200) => okJson<T>(await put(path, data), expected, `PUT ${path}`),
  }
}

/** The admin API of an admin at aal2 (the token as `adminToken` gives it). */
export async function adminApi(request: APIRequestContext, who: Who, extraHeaders: Record<string, string> = {}): Promise<AdminApi> {
  return api(request, await adminToken(request, who), extraHeaders)
}
