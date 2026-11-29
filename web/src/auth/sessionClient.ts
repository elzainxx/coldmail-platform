// The client of the platform's own session routes (Docs/phase-7-spec.md, "Session"). The browser no longer talks to the sign-in service (GoTrue) at all and holds
// no key: every step goes to the platform at its own origin under /session/.
//
//   POST /session/login         { email, password }                                -> the session body, and the refresh cookie
//   POST /session/refresh       (the cookie)    + X-Platform-Csrf: 1               -> the session body (401 no_session: nobody is signed in)
//   POST /session/logout        (the cookie)    + X-Platform-Csrf: 1               -> 204, the cookie cleared
//   POST /session/forgot        { email }                                          -> 202 always (nothing is said about the address)
//   POST /session/set-password  { access_token, refresh_token, password }          -> the session body (the tokens are the invite or reset link's)
//   POST /session/password      { password }    (Bearer)                           -> 204
//   POST /session/mfa/enroll    { enrolment_code }    (Bearer)                     -> { factor_id, secret, uri, qr_svg }   (administrators only, with a one-time code: Phase 8)
//   POST /session/mfa/verify    { factor_id, code }   (Bearer)                     -> the session body, aal2, and a new cookie
//   GET  /session/me            (Bearer)                                           -> { admin, admin_mfa, admin_factor_id, aal }   (which screen the second step shows: Phase 8)
//
// The session body is { access_token, expires_in, aal, factors:[{id,type,status}] }. The REFRESH token is never in a body: it is the httpOnly cookie, which this page
// cannot read, write or send by hand (credentials: 'same-origin' lets the browser attach it to the two routes that take it). The access token is returned to the caller and
// written nowhere here. The two cookie routes carry `X-Platform-Csrf: 1`: a cross-site page cannot add a custom header without a CORS preflight the platform never answers
// (decision 3); the Bearer routes are not cookie routes and carry the access token instead.
//
// The platform's own error envelope is read for its CODE only and then dropped: a failure becomes an AuthError whose `kind` the pages turn into a line of the copy
// catalogue (auth/errors.ts). The sign-in service's words never reach this page (decision 5), and neither do the platform's sentences. The one other thing read from an answer is the `Retry-After` of a
// `429` (every rate limit of the platform sends it: Docs/security-review.md), so that the page can say how long to wait.
import { parseRetryAfter } from '../api/errors.ts'

export type Aal = 'aal1' | 'aal2'

export interface FactorInfo {
  id: string
  type: string
  status: string
}

/** What a sign-in, a refresh, a set-password and a verified code answer with: the access token (memory only), how long it lives, and what the user has proven. */
export interface Grant {
  accessToken: string
  /** seconds, as the platform says */
  expiresIn: number
  aal: Aal
  factors: FactorInfo[]
}

/** The tokens of an invite or reset link (parsed from the URL hash by auth/hash.ts): posted ONCE to /session/set-password with the new password. */
export interface LinkTokens {
  accessToken: string
  refreshToken: string
  /** seconds, as the link says (kept only because the parser reads it; nothing schedules a refresh from a link's tokens) */
  expiresIn: number
}

/** What `admin_mfa` of `GET /session/me` says: the second step an ADMINISTRATOR is at, and '' for anybody else. */
export type AdminMfaWord = 'enrol' | 'verify' | 'ok' | ''

/** `GET /session/me`: who the caller is as an administrator and which screen of the second step they are at. The platform is the judge; the app only shows what it says. */
export interface SessionMe {
  admin: boolean
  adminMfa: AdminMfaWord
  /** the factor to give POST /session/mfa/verify ('' in the `enrol` state and for anybody who is not an administrator) */
  adminFactorId: string
  aal: Aal
}

/** A TOTP factor just created, to be shown once: the QR picture, the same secret as text, and the factor's id for the verify call. */
export interface MfaEnrollment {
  factorId: string
  secret: string
  uri: string
  /** an SVG document or a data URI, as the platform sends it: render it only through auth/mfa.ts qrImageSrc */
  qrSvg: string
}

export type AuthErrorKind =
  | 'invalid_credentials'
  | 'no_session'
  | 'csrf_refused'
  | 'weak_password'
  | 'link_invalid'
  | 'mfa_invalid_code'
  | 'enrol_forbidden'
  | 'enrol_code_invalid'
  | 'rate_limited'
  | 'auth_unavailable'
  | 'network'
  | 'unknown'

export const AUTH_ERROR_KINDS: readonly AuthErrorKind[] = [
  'invalid_credentials',
  'no_session',
  'csrf_refused',
  'weak_password',
  'link_invalid',
  'mfa_invalid_code',
  'enrol_forbidden',
  'enrol_code_invalid',
  'rate_limited',
  'auth_unavailable',
  'network',
  'unknown',
]

export class AuthError extends Error {
  readonly kind: AuthErrorKind
  readonly status: number
  /** the seconds the platform asked the caller to wait (the `Retry-After` of a `429`: every rate limit of the platform sends one); undefined when it sent none */
  readonly retryAfterSeconds: number | undefined

  constructor(kind: AuthErrorKind, status: number, retryAfterSeconds?: number) {
    super(kind) // the kind, never a sentence from the server
    this.name = 'AuthError'
    this.kind = kind
    this.status = status
    this.retryAfterSeconds = retryAfterSeconds
  }
}

export function isAuthError(e: unknown): e is AuthError {
  return e instanceof AuthError
}

export interface SessionClient {
  login(email: string, password: string): Promise<Grant>
  /** The cookie and the CSRF header. Rejects with kind `no_session` when nobody is signed in (the cookie is gone, expired or refused). */
  refresh(): Promise<Grant>
  /**
   * The cookie and the CSRF header. The platform revokes the session at the sign-in service and clears the cookie. With the access token the page holds, the platform also ends an
   * administrator's own record of the session FIRST, even when the sign-in service cannot be reached (Docs/session-api.md, `/session/logout`).
   */
  logout(accessToken?: string): Promise<void>
  /** Resolves for every answer that is about the address (the platform says 202 whoever it is); rejects only when the request could not be made or the service failed. */
  forgot(email: string): Promise<void>
  setPassword(link: Pick<LinkTokens, 'accessToken' | 'refreshToken'>, password: string): Promise<Grant>
  changePassword(accessToken: string, password: string): Promise<void>
  /** Administrators only, with the one-time enrolment code (the platform ignores case, hyphens and spaces). Anybody else is `enrol_forbidden`; a refused code is `enrol_code_invalid`. */
  mfaEnroll(accessToken: string, enrolmentCode: string): Promise<MfaEnrollment>
  mfaVerify(accessToken: string, factorId: string, code: string): Promise<Grant>
  me(accessToken: string): Promise<SessionMe>
}

function asRecord(v: unknown): Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v) ? (v as Record<string, unknown>) : {}
}

/**
 * What a failed answer means, from its status and the CODE of the envelope `{"error":{"code",...}}` (the message and the request id are read nowhere). A code that is
 * not one of the session codes is `unknown`, never shown; a 429 and a 5xx are what they say whatever the body.
 */
export function classifyAuthFailure(status: number, body: unknown): AuthErrorKind {
  const code = asRecord(asRecord(body)['error'])['code']
  switch (code) {
    case 'invalid_credentials':
    case 'csrf_refused':
    case 'weak_password':
    case 'link_invalid':
    case 'mfa_invalid_code':
    case 'enrol_forbidden':
    case 'enrol_code_invalid':
    case 'rate_limited':
    case 'auth_unavailable':
    case 'no_session':
      return code
    case 'unauthenticated': // a Bearer route that did not accept the access token: the same thing to this page as having no session
      return 'no_session'
  }
  if (status === 429) return 'rate_limited'
  if (status >= 500) return 'auth_unavailable'
  return 'unknown'
}

function readFactors(v: unknown): FactorInfo[] {
  if (!Array.isArray(v)) return []
  const out: FactorInfo[] = []
  for (const item of v) {
    const f = asRecord(item)
    if (typeof f['id'] === 'string' && f['id'] !== '' && typeof f['type'] === 'string' && typeof f['status'] === 'string') {
      out.push({ id: f['id'], type: f['type'], status: f['status'] })
    }
  }
  return out
}

/** The session body, or null when it holds no access token (an answer this app cannot use). An unreadable `aal` is the lower of the two: nothing is granted by guessing. */
export function readGrant(body: unknown): Grant | null {
  const b = asRecord(body)
  const access = b['access_token']
  if (typeof access !== 'string' || access === '') return null
  const expiresIn = b['expires_in']
  return {
    accessToken: access,
    expiresIn: typeof expiresIn === 'number' && expiresIn > 0 ? expiresIn : 3600,
    aal: b['aal'] === 'aal2' ? 'aal2' : 'aal1',
    factors: readFactors(b['factors']),
  }
}

/** `GET /session/me`, or null when the answer is not the documented one. A word it does not know is "no step": nothing is granted by guessing. */
export function readMe(body: unknown): SessionMe | null {
  const b = asRecord(body)
  const admin = b['admin']
  if (typeof admin !== 'boolean') return null
  const word = b['admin_mfa']
  const adminMfa: AdminMfaWord = admin && (word === 'enrol' || word === 'verify' || word === 'ok') ? word : ''
  const factor = b['admin_factor_id']
  return { admin, adminMfa, adminFactorId: admin && typeof factor === 'string' ? factor : '', aal: b['aal'] === 'aal2' ? 'aal2' : 'aal1' }
}

function readEnrollment(body: unknown): MfaEnrollment | null {
  const b = asRecord(body)
  const { factor_id: factorId, secret, uri, qr_svg: qrSvg } = b
  if (typeof factorId !== 'string' || factorId === '' || typeof secret !== 'string' || secret === '') return null
  return { factorId, secret, uri: typeof uri === 'string' ? uri : '', qrSvg: typeof qrSvg === 'string' ? qrSvg : '' }
}

export function createSessionClient(fetchImpl?: typeof fetch): SessionClient {
  // The fetch is looked up at the moment of the call, so a test that stubs the global one after this module loaded is heard.
  const doFetch = (input: string, init: RequestInit) => (fetchImpl ?? globalThis.fetch)(input, init)

  async function call(path: string, opts: { method?: 'GET' | 'POST'; body?: unknown; bearer?: string; csrf?: boolean; keepalive?: boolean } = {}): Promise<{ status: number; body: unknown }> {
    const headers: Record<string, string> = { Accept: 'application/json' }
    if (opts.body !== undefined) headers['Content-Type'] = 'application/json'
    if (opts.bearer !== undefined) headers['Authorization'] = `Bearer ${opts.bearer}`
    if (opts.csrf === true) headers['X-Platform-Csrf'] = '1'
    let res: Response
    try {
      res = await doFetch(path, {
        method: opts.method ?? 'POST',
        headers,
        body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
        cache: 'no-store',
        // A sign out must reach the platform even when the page goes away or navigates in the same moment (the user closes the tab, a link is followed, a reload): without this the browser cancels the
        // request, the platform never clears the cookie and revokes nothing, and the next visit signs the person straight back in. `keepalive` lets the request outlive the page; the answer is still applied.
        ...(opts.keepalive === true ? { keepalive: true } : {}),
        // the page's own origin only: the browser attaches the httpOnly refresh cookie to /session/refresh and /session/logout and never lets this code see it
        credentials: 'same-origin',
      })
    } catch {
      throw new AuthError('network', 0)
    }
    let body: unknown
    try {
      const text = await res.text()
      body = text === '' ? undefined : JSON.parse(text)
    } catch {
      body = undefined
    }
    if (!res.ok) throw new AuthError(classifyAuthFailure(res.status, body), res.status, parseRetryAfter(res.headers?.get('Retry-After') ?? null))
    return { status: res.status, body }
  }

  async function grantFrom(res: { status: number; body: unknown }): Promise<Grant> {
    const grant = readGrant(res.body)
    if (grant === null) throw new AuthError('unknown', res.status)
    return grant
  }

  return {
    async login(email, password) {
      try {
        return await grantFrom(await call('/session/login', { body: { email, password } }))
      } catch (e) {
        // A malformed address or an empty field is the same answer to the user as a wrong password (the platform says one thing for every cause of a refusal).
        if (isAuthError(e) && e.kind === 'unknown' && e.status === 400) throw new AuthError('invalid_credentials', 400)
        throw e
      }
    },
    async refresh() {
      return grantFrom(await call('/session/refresh', { csrf: true }))
    },
    async logout(accessToken) {
      await call('/session/logout', { csrf: true, keepalive: true, ...(accessToken === undefined ? {} : { bearer: accessToken }) })
    },
    async forgot(email) {
      try {
        await call('/session/forgot', { body: { email } })
      } catch (e) {
        // The page says the same thing whether or not the address has an account, so an answer that is about the address (a 4xx) is not told. Only "could not ask"
        // (no network), "asked too often" and "the service failed" are real failures: none of them says anything about the address.
        if (isAuthError(e) && e.kind !== 'network' && e.kind !== 'auth_unavailable' && e.kind !== 'rate_limited') return
        throw e
      }
    },
    async setPassword(link, password) {
      return grantFrom(await call('/session/set-password', { body: { access_token: link.accessToken, refresh_token: link.refreshToken, password } }))
    },
    async changePassword(accessToken, password) {
      await call('/session/password', { body: { password }, bearer: accessToken })
    },
    async mfaEnroll(accessToken, enrolmentCode) {
      const res = await call('/session/mfa/enroll', { body: { enrolment_code: enrolmentCode }, bearer: accessToken })
      const enrollment = readEnrollment(res.body)
      if (enrollment === null) throw new AuthError('unknown', res.status)
      return enrollment
    },
    async mfaVerify(accessToken, factorId, code) {
      return grantFrom(await call('/session/mfa/verify', { body: { factor_id: factorId, code }, bearer: accessToken }))
    },
    async me(accessToken) {
      const res = await call('/session/me', { method: 'GET', bearer: accessToken })
      const me = readMe(res.body)
      if (me === null) throw new AuthError('unknown', res.status)
      return me
    },
  }
}
