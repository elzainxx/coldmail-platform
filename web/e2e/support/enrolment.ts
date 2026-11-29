// What the proofs of the administrator's second-factor enrolment share (Phase 8, chunk A2; web/e2e/admin-enrolment.spec.ts): how a refusal is compared, a code that is nobody's, the form the platform shows a code in
// and, for the attacker's proof, how a person who knows only an administrator's PASSWORD enrols an authenticator at the login service DIRECTLY and gets a genuine `aal2` token that the platform must not honour.
//
// THE CODES ARE CREDENTIALS OF THE RUN. Nothing here prints one: a refusal is compared as a structure (status, the platform's code word, its fixed sentence), never as text with a value in it, and a failure
// names the administrator's tag and a status, never a code, a secret or a token. The stage reads every log and the run's own output for the codes it minted.
import { randomBytes } from 'node:crypto'
import type { APIRequestContext, APIResponse } from '@playwright/test'
import { errorCode, login, type Who } from './admin.ts'
import { anonKey, authUrl } from './env.ts'
import { freshCode } from './totp.ts'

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

/**
 * THE ATTACKER'S PATH. With an access token of the password alone (aal1), makes a TOTP factor at the LOGIN SERVICE's own routes (GoTrue's factor endpoints, as the hosted service exposes them at its public address),
 * answers its challenge with a code of the secret it gave, and returns the `aal2` token the service issues. This is exactly what the web used to do for any signed-in user, and what Phase 8 closes: the token is
 * genuine and carries `aal2`, and the platform still must refuse it everywhere because it never saw that session verified by the factor IT enrolled.
 */
export async function enrolAtTheLoginService(request: APIRequestContext, aal1AccessToken: string, tag: string): Promise<DirectSession> {
  const base = authUrl()
  const headers = { Authorization: `Bearer ${aal1AccessToken}`, apikey: anonKey() }
  const made = await gotrueJson<FactorAnswer>(
    await request.post(`${base}/factors`, { headers, data: { factor_type: 'totp', friendly_name: `e2e-${randomBytes(4).toString('hex')}` } }),
    `the login service's factor route for '${tag}'`,
  )
  if (typeof made.id !== 'string' || typeof made.totp?.secret !== 'string') throw new Error(`the login service made no factor for '${tag}'`)
  const challenge = await gotrueJson<{ id?: string }>(await request.post(`${base}/factors/${made.id}/challenge`, { headers }), `the challenge of the factor of '${tag}' at the login service`)
  if (typeof challenge.id !== 'string') throw new Error(`the login service opened no challenge for '${tag}'`)
  const verified = await gotrueJson<{ access_token?: string }>(
    await request.post(`${base}/factors/${made.id}/verify`, { headers, data: { challenge_id: challenge.id, code: await freshCode(made.totp.secret) } }),
    `the verification of the factor of '${tag}' at the login service`,
  )
  if (typeof verified.access_token !== 'string' || verified.access_token === '') throw new Error(`the login service gave no token for the verified factor of '${tag}'`)
  return { accessToken: verified.access_token, factorId: made.id }
}
