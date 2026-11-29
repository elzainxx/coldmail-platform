// Helpers for tests of pages and of the foundation. Test files only: no app code imports this.
//
//   await signInForTest()                    the session becomes a signed-in one (a fake client of the /session routes, a token that expires in an hour)
//   resetForTest()                           signed out, nothing stored, connectivity ok, no impersonation, URL "/"
//   mockApi({ 'GET /v1/jobs': {...} })       stubs fetch: each key is "METHOD /path" (no query), each value a JSON body, a number (status with an empty body),
//                                            a [status, body] pair, or a function (url, init) => Response | body. Returns the vi.fn to assert on.
//   renderApp('/jobs')                       the whole app (router, layout, guard, toasts) at that path, ready at once
import { render } from '@testing-library/react'
import { vi } from 'vitest'
import { resetConnectivity } from '../api/connectivity.ts'
import { setImpersonation } from '../api/client.ts'
import { App } from '../App.tsx'
import { resetAdminMfa } from '../auth/adminMfa.ts'
import { resetAdminState } from '../auth/useAdmin.ts'
import { session } from '../auth/session.ts'
import type { Grant, LinkTokens, SessionClient, SessionMe } from '../auth/sessionClient.ts'

function b64url(value: unknown): string {
  return btoa(JSON.stringify(value)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

/** A token that looks like a JWT and expires at `expSeconds` (seconds since 1970). It proves nothing to anybody: the tests use it to schedule the refresh. */
export function fakeJwt(expSeconds: number, extra: Record<string, unknown> = {}): string {
  return `${b64url({ alg: 'none', typ: 'JWT' })}.${b64url({ sub: 'user-1', exp: expSeconds, ...extra })}.sig`
}

let tokenSequence = 0

/** A session body that is different every time (a counter in the token's payload), so a test can tell the token before a refresh from the one after. */
export function fakeGrant(overrides: Partial<Grant> = {}, expiresInSeconds = 3600): Grant {
  return {
    accessToken: fakeJwt(Math.floor(Date.now() / 1000) + expiresInSeconds, { n: ++tokenSequence }),
    expiresIn: expiresInSeconds,
    aal: 'aal1',
    factors: [],
    ...overrides,
  }
}

/** The tokens of an invite or reset link, as auth/hash.ts parses them. */
export function fakeLinkTokens(overrides: Partial<LinkTokens> = {}, expiresInSeconds = 3600): LinkTokens {
  return {
    accessToken: fakeJwt(Math.floor(Date.now() / 1000) + expiresInSeconds, { n: ++tokenSequence }),
    refreshToken: 'link-refresh-1',
    expiresIn: expiresInSeconds,
    ...overrides,
  }
}

/** What `GET /session/me` says for somebody who is no administrator (the default of a fake client: the web enrols and gates nobody). */
export const ME_NOBODY: SessionMe = { admin: false, adminMfa: '', adminFactorId: '', aal: 'aal1' }

/** What `GET /session/me` says for an administrator whose session the platform holds (the admin area opens). */
export function meOk(factorId = 'factor-1'): SessionMe {
  return { admin: true, adminMfa: 'ok', adminFactorId: factorId, aal: 'aal2' }
}

export function fakeClient(overrides: Partial<SessionClient> = {}): SessionClient {
  return {
    login: vi.fn(async () => fakeGrant()),
    refresh: vi.fn(async () => fakeGrant()),
    logout: vi.fn(async () => {}),
    forgot: vi.fn(async () => {}),
    setPassword: vi.fn(async () => fakeGrant()),
    changePassword: vi.fn(async () => {}),
    mfaEnroll: vi.fn(async () => ({ factorId: 'factor-1', secret: 'JBSWY3DPEHPK3PXP', uri: 'otpauth://totp/x?secret=JBSWY3DPEHPK3PXP', qrSvg: '<svg xmlns="http://www.w3.org/2000/svg"></svg>' })),
    mfaVerify: vi.fn(async () => fakeGrant({ aal: 'aal2', factors: [{ id: 'factor-1', type: 'totp', status: 'verified' }] })),
    me: vi.fn(async () => ME_NOBODY),
    ...overrides,
  }
}

export async function signInForTest(client: SessionClient = fakeClient()): Promise<SessionClient> {
  session.configure(client)
  await session.signIn('person@example.test', 'a long enough password')
  return client
}

export function resetForTest(): void {
  session.clear()
  session.configure(null) // not booted: the next App asks its first question again
  resetConnectivity()
  setImpersonation(null)
  resetAdminState()
  resetAdminMfa()
  window.history.replaceState(null, '', '/')
  document.title = ''
}

export function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } })
}

type Handler = unknown | number | [number, unknown] | ((url: URL, init: RequestInit) => Response | unknown)

export function mockApi(routes: Record<string, Handler>) {
  const fn = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, window.location.origin)
    const key = `${(init.method ?? 'GET').toUpperCase()} ${url.pathname}`
    if (!(key in routes)) return jsonResponse({ error: { code: 'not_found', message: 'x', request_id: 'req_test' } }, 404)
    let h = routes[key] as Handler
    if (typeof h === 'function') h = await (h as (u: URL, i: RequestInit) => Response | unknown)(url, init) // a handler may be async (a test that holds an answer back)
    if (h instanceof Response) return h
    if (typeof h === 'number') return new Response(null, { status: h })
    if (Array.isArray(h) && typeof h[0] === 'number') return jsonResponse(h[1], h[0])
    return jsonResponse(h)
  })
  vi.stubGlobal('fetch', fn)
  return fn
}

/** The whole app at `path`, ready at once (the first question is treated as answered: the test decides who is signed in). */
export function renderApp(path = '/') {
  window.history.replaceState(null, '', path)
  if (!session.isBooted()) session.configure(fakeClient())
  return render(<App />)
}
