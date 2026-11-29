// What the proofs of the administrator's second-factor enrolment share (Phase 8, chunk A2; web/e2e/admin-enrolment.spec.ts): how a refusal is compared, a code that is nobody's, the form the platform shows a code in
// and, for the attacker's proof, how a person who knows only an administrator's PASSWORD enrols an authenticator at the login service DIRECTLY and gets a genuine `aal2` token that the platform must not honour.
//
// THE CODES ARE CREDENTIALS OF THE RUN. Nothing here prints one: a refusal is compared as a structure (status, the platform's code word, its fixed sentence), never as text with a value in it, and a failure
// names the administrator's tag and a status, never a code, a secret or a token. The stage reads every log and the run's own output for the codes it minted.
import { randomBytes } from 'node:crypto'
import { chmodSync, existsSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import type { APIRequestContext, APIResponse } from '@playwright/test'
import { errorCode, login, type Who } from './admin.ts'
import { anonKey, authUrl } from './env.ts'
import { freshCode, normalizeSecret } from './totp.ts'

// the pure half (a code that is nobody's, the platform's form of a code, a refusal as a structure) is in enrolment-forms.ts, which vitest loads
export { randomCode, refusalOf, shownForm, type Refusal } from './enrolment-forms.ts'

/** `POST /session/mfa/enroll` with the given body and the access token of the caller. The answer is returned as it is: a spec judges the refusal. */
export function enrolWith(request: APIRequestContext, accessToken: string, body: Record<string, unknown>): Promise<APIResponse> {
  return request.post('/session/mfa/enroll', { headers: { Authorization: `Bearer ${accessToken}` }, data: body })
}

/** An administrator's password-only session (aal1): the access token the platform gave for `POST /session/login`. */
export async function passwordOnly(request: APIRequestContext, who: Who): Promise<string> {
  return (await login(request, who)).access_token
}

export interface DirectSession {
  /** the genuine `aal2` access token the login service gave (the platform never saw this session verified) */
  accessToken: string
  /** the factor the login service made (the platform never enrolled it) */
  factorId: string
}

interface FactorAnswer {
  id?: string
  totp?: { secret?: string }
}

async function gotrueJson<T>(res: APIResponse, what: string): Promise<T> {
  if (res.status() < 200 || res.status() > 299) throw new Error(`${what} answered ${res.status()} ${(await errorCode(res)) ?? ''}`.trim())
  return (await res.json()) as T
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the factors the LOGIN SERVICE holds because a spec made them there (the attacker's path)
// ---------------------------------------------------------------------------------------------------------------------------------------------------

// THE LOGIN SERVICE ALLOWS A LOGIN ONE FIRST FACTOR, NOT A SECOND AT aal1: a login that already has a VERIFIED factor can enrol another only at `aal2` (GoTrue answers 403 `insufficient_aal`, "AAL2 required to enroll a new
// factor": found by the first full browser run, run 46257096661, when admin-access.spec.ts and admin-monitor.spec.ts both enrolled the disabled administrator). So a login is enrolled at the login service ONCE per run;
// the factor's id and secret are kept (memory, and a mode-600 file in the container's /tmp, as admin.ts keeps the secrets of the factors the platform enrolled: Playwright starts a new worker after a failed test), and every
// later need of that login's `aal2` token is the ordinary second step of a person who has the authenticator: a challenge and a verification of the known factor, no enrolment.
//
// WHO IS ENROLLED THIS WAY: `disabled` (a genuine aal2 token of a disabled administrator, for the specs that prove it is refused) and `att` (the attacker's own path). Nobody else: every other login of the cast has its
// factor made through the platform (admin.ts) or has none.
const DIRECT_FILE = join(tmpdir(), 'e2e-direct-factors.json')
interface DirectFactor {
  factorId: string
  secret: string
}
const directInMemory = new Map<string, DirectFactor>()

function loadDirect(): Record<string, DirectFactor> {
  if (!existsSync(DIRECT_FILE)) return {}
  try {
    const parsed = JSON.parse(readFileSync(DIRECT_FILE, 'utf8')) as unknown
    return typeof parsed === 'object' && parsed !== null ? (parsed as Record<string, DirectFactor>) : {}
  } catch {
    return {}
  }
}

function rememberDirect(tag: string, factor: DirectFactor): void {
  const kept = { factorId: factor.factorId, secret: normalizeSecret(factor.secret) }
  directInMemory.set(tag, kept)
  writeFileSync(DIRECT_FILE, JSON.stringify({ ...loadDirect(), [tag]: kept }), { mode: 0o600 })
  chmodSync(DIRECT_FILE, 0o600)
}

function knownDirect(tag: string): DirectFactor | undefined {
  return directInMemory.get(tag) ?? loadDirect()[tag]
}

/** The two calls that answer a factor the login service holds: its challenge, then the verification with a code of its secret. The answer is the `aal2` token of that session. */
async function challengeAndVerify(request: APIRequestContext, aal1AccessToken: string, factorId: string, secret: string, tag: string): Promise<string> {
  const base = authUrl()
  const headers = { Authorization: `Bearer ${aal1AccessToken}`, apikey: anonKey() }
  const challenge = await gotrueJson<{ id?: string }>(await request.post(`${base}/factors/${factorId}/challenge`, { headers }), `the challenge of the factor of '${tag}' at the login service`)
  if (typeof challenge.id !== 'string') throw new Error(`the login service opened no challenge for '${tag}'`)
  const verified = await gotrueJson<{ access_token?: string }>(
    await request.post(`${base}/factors/${factorId}/verify`, { headers, data: { challenge_id: challenge.id, code: await freshCode(secret) } }),
    `the verification of the factor of '${tag}' at the login service`,
  )
  if (typeof verified.access_token !== 'string' || verified.access_token === '') throw new Error(`the login service gave no token for the verified factor of '${tag}'`)
  return verified.access_token
}

/**
 * THE ATTACKER'S PATH. With an access token of the password alone (aal1) of a login that has NO factor, makes a TOTP factor at the LOGIN SERVICE's own routes (GoTrue's factor endpoints, as the hosted service exposes them at
 * its public address), answers its challenge with a code of the secret it gave, keeps the factor (see above) and returns the `aal2` token the service issues. This is exactly what the web used to do for any signed-in user,
 * and what Phase 8 closes: the token is genuine and carries `aal2`, and the platform still must refuse it everywhere because it never saw that session verified by the factor IT enrolled. A login that already has a
 * verified factor is refused by the service (403 `insufficient_aal`): use `aal2AtTheLoginService`, which enrols the first time and verifies the known factor every time after.
 */
export async function enrolAtTheLoginService(request: APIRequestContext, aal1AccessToken: string, tag: string): Promise<DirectSession> {
  const base = authUrl()
  const headers = { Authorization: `Bearer ${aal1AccessToken}`, apikey: anonKey() }
  const made = await gotrueJson<FactorAnswer>(
    await request.post(`${base}/factors`, { headers, data: { factor_type: 'totp', friendly_name: `e2e-${randomBytes(4).toString('hex')}` } }),
    `the login service's factor route for '${tag}' (a login that already has a verified factor is refused it: 403 insufficient_aal)`,
  )
  if (typeof made.id !== 'string' || typeof made.totp?.secret !== 'string') throw new Error(`the login service made no factor for '${tag}'`)
  // kept BEFORE the verification: a factor that was made and not verified is still the one to verify next time
  rememberDirect(tag, { factorId: made.id, secret: made.totp.secret })
  return { accessToken: await challengeAndVerify(request, aal1AccessToken, made.id, made.totp.secret, tag), factorId: made.id }
}

/**
 * A genuine `aal2` token of a login whose factor lives at the login service only, for the specs that need one (the disabled administrator's, the attacker's): signs the login in with its password (a NEW aal1 session each
 * time) and then, when a spec of this run already enrolled it (`enrolAtTheLoginService`), answers that factor's challenge with a code of the kept secret: the second step of a person who has the authenticator, no
 * enrolment, so nothing is asked of the service that it refuses a login that has a factor. The first call of the run enrols (a run of one spec alone does the same).
 */
export async function aal2AtTheLoginService(request: APIRequestContext, who: Who): Promise<DirectSession> {
  const tag = typeof who === 'string' ? who : who.tag
  const aal1 = await passwordOnly(request, who)
  const known = knownDirect(tag)
  if (known === undefined) return enrolAtTheLoginService(request, aal1, tag)
  return { accessToken: await challengeAndVerify(request, aal1, known.factorId, known.secret, tag), factorId: known.factorId }
}
