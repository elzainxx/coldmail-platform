// The client of the /session routes: what it sends (same origin, the cookie routes with the CSRF header, the Bearer routes with the token, JSON bodies of exactly the
// documented members), what it makes of the answers (a closed set of kinds, the server's sentence never kept), and what it never holds (the refresh token).
import { describe, expect, it, vi } from 'vitest'
import { AUTH_ERROR_KINDS, AuthError, classifyAuthFailure, createSessionClient, readGrant, type AuthErrorKind } from './sessionClient.ts'
import { fakeJwt } from '../test/helpers.tsx'

const LEAK = 'LEAK-the-server-sentence'
const ACCESS = fakeJwt(1_900_000_000, { marker: 'ACCESS-MARKER' })

const envelope = (code: string, message = LEAK) => ({ error: { code, message, request_id: 'req_00000000000000000000000000000001' } })

function reply(body: unknown, status = 200): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

const GRANT_BODY = { access_token: ACCESS, expires_in: 3600, aal: 'aal2', factors: [{ id: 'f1', type: 'totp', status: 'verified' }] }

function stub(answer: Response | (() => Response | Promise<Response>) = reply(GRANT_BODY)) {
  const fetchImpl = vi.fn(async (_url: string, _init: RequestInit) => (typeof answer === 'function' ? answer() : answer.clone()))
  return { client: createSessionClient(fetchImpl as unknown as typeof fetch), fetchImpl }
}

function sent(fetchImpl: ReturnType<typeof stub>['fetchImpl'], n = 0) {
  const [url, init] = fetchImpl.mock.calls[n]!
  return { url, init, headers: init.headers as Record<string, string>, body: init.body === undefined ? undefined : (JSON.parse(String(init.body)) as Record<string, unknown>) }
}

describe('what it sends', () => {
  it('login: POST /session/login at the page\'s own origin, JSON with the email and the password, the cookie allowed (same origin), no CSRF header, no token', async () => {
    const { client, fetchImpl } = stub()
    await client.login('a@b.test', 'pw')
    const s = sent(fetchImpl)
    expect(s.url).toBe('/session/login')
    expect(s.init.method).toBe('POST')
    expect(s.init.credentials).toBe('same-origin')
    expect(s.init.cache).toBe('no-store')
    expect(s.body).toEqual({ email: 'a@b.test', password: 'pw' })
    expect(s.headers['Content-Type']).toBe('application/json')
    expect(s.headers['X-Platform-Csrf']).toBeUndefined()
    expect(s.headers['Authorization']).toBeUndefined()
  })

  it('refresh: the cookie route carries X-Platform-Csrf: 1, no body and no token (the cookie is the credential)', async () => {
    const { client, fetchImpl } = stub()
    await client.refresh()
    const s = sent(fetchImpl)
    expect(s.url).toBe('/session/refresh')
    expect(s.init.method).toBe('POST')
    expect(s.headers['X-Platform-Csrf']).toBe('1')
    expect(s.headers['Authorization']).toBeUndefined()
    expect(s.init.body).toBeUndefined()
    expect(s.init.credentials).toBe('same-origin')
  })

  it('logout: the other cookie route carries X-Platform-Csrf: 1, no body and no token, and an empty 204 is a success', async () => {
    const { client, fetchImpl } = stub(new Response(null, { status: 204 }))
    await expect(client.logout()).resolves.toBeUndefined()
    const s = sent(fetchImpl)
    expect(s.url).toBe('/session/logout')
    expect(s.init.method).toBe('POST')
    expect(s.headers['X-Platform-Csrf']).toBe('1')
    expect(s.headers['Authorization']).toBeUndefined()
    expect(s.init.body).toBeUndefined()
    expect(s.init.credentials).toBe('same-origin')
    expect(s.init.keepalive, 'a sign out must survive the page going away: the browser would cancel it otherwise and the cookie would stay').toBe(true)
  })

  it('paired control: only the logout is keepalive (the other routes are tied to the page that asked)', async () => {
    const { client, fetchImpl } = stub(new Response(JSON.stringify({ access_token: 'a.b.c', expires_in: 3600, aal: 'aal1', factors: [] }), { status: 200 }))
    await client.refresh()
    expect(sent(fetchImpl).init.keepalive).toBeUndefined()
  })

  it('paired control: the routes that are not cookie routes carry NO csrf header (it is the cookie routes\' wall, not a general one), and the Bearer routes carry the token', async () => {
    const calls: Array<[string, (c: ReturnType<typeof createSessionClient>) => Promise<unknown>, boolean]> = [
      ['/session/login', (c) => c.login('a@b.test', 'pw'), false],
      ['/session/forgot', (c) => c.forgot('a@b.test'), false],
      ['/session/set-password', (c) => c.setPassword({ accessToken: 'A', refreshToken: 'R' }, 'a long enough password'), false],
      ['/session/password', (c) => c.changePassword(ACCESS, 'a long enough password'), true],
      ['/session/mfa/enroll', (c) => c.mfaEnroll(ACCESS), true],
      ['/session/mfa/verify', (c) => c.mfaVerify(ACCESS, 'f1', '123456'), true],
    ]
    for (const [path, run, bearer] of calls) {
      const { client, fetchImpl } = stub(path === '/session/mfa/enroll' ? reply({ factor_id: 'f1', secret: 'S', uri: 'u', qr_svg: '<svg/>' }) : path === '/session/password' || path === '/session/forgot' ? new Response(null, { status: 204 }) : reply(GRANT_BODY))
      await run(client)
      const s = sent(fetchImpl)
      expect(s.url, path).toBe(path)
      expect(s.init.method, path).toBe('POST')
      expect(s.init.credentials, path).toBe('same-origin')
      expect(s.headers['X-Platform-Csrf'], path).toBeUndefined()
      expect(s.headers['Authorization'], path).toBe(bearer ? `Bearer ${ACCESS}` : undefined)
    }
  })

  it('set-password posts exactly the link\'s two tokens and the password, in the documented members', async () => {
    const { client, fetchImpl } = stub()
    await client.setPassword({ accessToken: 'LINK-ACCESS', refreshToken: 'LINK-REFRESH' }, 'a long enough password')
    expect(sent(fetchImpl).body).toEqual({ access_token: 'LINK-ACCESS', refresh_token: 'LINK-REFRESH', password: 'a long enough password' })
  })

  it('password, enroll and verify send their documented members and nothing else', async () => {
    const a = stub(new Response(null, { status: 204 }))
    await a.client.changePassword(ACCESS, 'a long enough password')
    expect(sent(a.fetchImpl).body).toEqual({ password: 'a long enough password' })
    const b = stub(reply({ factor_id: 'f1', secret: 'S', uri: 'u', qr_svg: '<svg/>' }))
    await b.client.mfaEnroll(ACCESS)
    expect(sent(b.fetchImpl).init.body).toBeUndefined()
    const c = stub()
    await c.client.mfaVerify(ACCESS, 'f1', '123456')
    expect(sent(c.fetchImpl).body).toEqual({ factor_id: 'f1', code: '123456' })
  })

  it('forgot posts only the address', async () => {
    const { client, fetchImpl } = stub(new Response(null, { status: 202 }))
    await client.forgot('a@b.test')
    expect(sent(fetchImpl).body).toEqual({ email: 'a@b.test' })
  })

  it('every call goes to a path of this origin under /session/ (never an absolute address, never a key)', async () => {
    const { client, fetchImpl } = stub()
    await client.login('a@b.test', 'pw')
    await client.refresh()
    await client.mfaVerify(ACCESS, 'f1', '123456')
    for (const [url, init] of fetchImpl.mock.calls) {
      expect(url).toMatch(/^\/session\/[a-z/-]+$/)
      const headers = Object.keys(init.headers as Record<string, string>).map((h) => h.toLowerCase())
      expect(headers).not.toContain('apikey')
    }
  })

  it('uses the browser\'s fetch when none is given (looked up at the call, so a stub installed later is heard)', async () => {
    const fn = vi.fn(async () => reply(GRANT_BODY))
    vi.stubGlobal('fetch', fn)
    try {
      await createSessionClient().refresh()
      expect(fn).toHaveBeenCalledTimes(1)
    } finally {
      vi.unstubAllGlobals()
    }
  })
})

describe('what it makes of the answers', () => {
  it('reads the session body: the access token, how long it lives, aal and the factors; the REFRESH token has no place in it even if a server sent one', async () => {
    const { client } = stub(reply({ ...GRANT_BODY, refresh_token: 'SHOULD-NEVER-BE-KEPT' }))
    const grant = await client.login('a@b.test', 'pw')
    expect(grant).toEqual({ accessToken: ACCESS, expiresIn: 3600, aal: 'aal2', factors: [{ id: 'f1', type: 'totp', status: 'verified' }] })
    expect(JSON.stringify(grant)).not.toContain('SHOULD-NEVER-BE-KEPT')
  })

  it('an aal it does not know is the lower one, a missing expires_in is an hour, and a factor that is not a factor is dropped', () => {
    const grant = readGrant({ access_token: 'A', aal: 'aal9', factors: [{ id: 'f1', type: 'totp', status: 'verified' }, { id: '', type: 'totp', status: 'x' }, 'junk', { id: 'f2' }] })
    expect(grant).toEqual({ accessToken: 'A', expiresIn: 3600, aal: 'aal1', factors: [{ id: 'f1', type: 'totp', status: 'verified' }] })
    expect(readGrant({ access_token: 'A', aal: 'aal2', expires_in: 120 })).toMatchObject({ aal: 'aal2', expiresIn: 120, factors: [] })
  })

  it.each([undefined, {}, { access_token: '' }, { access_token: 7 }, 'text', null])('an answer with no usable access token (%j) is "unknown", never a session', async (body) => {
    const { client } = stub(reply(body))
    await expect(client.refresh()).rejects.toMatchObject({ name: 'AuthError', kind: 'unknown' })
    expect(readGrant(body)).toBeNull()
  })

  it('an answer that is not JSON at all (a proxy\'s page) is "unknown" too, not a crash', async () => {
    const { client } = stub(new Response('<html>bad gateway</html>', { status: 200 }))
    await expect(client.refresh()).rejects.toMatchObject({ kind: 'unknown' })
  })

  it('enroll returns the factor, the secret, the address and the picture, and refuses an answer without a factor or a secret', async () => {
    const a = stub(reply({ factor_id: 'f1', secret: 'JBSWY3DP', uri: 'otpauth://totp/x', qr_svg: '<svg></svg>' }))
    expect(await a.client.mfaEnroll(ACCESS)).toEqual({ factorId: 'f1', secret: 'JBSWY3DP', uri: 'otpauth://totp/x', qrSvg: '<svg></svg>' })
    const b = stub(reply({ factor_id: 'f1', uri: 'u' }))
    await expect(b.client.mfaEnroll(ACCESS)).rejects.toMatchObject({ kind: 'unknown' })
  })
})

describe('the kinds of failure', () => {
  const CASES: Array<[string, number, AuthErrorKind]> = [
    ['invalid_credentials', 401, 'invalid_credentials'],
    ['no_session', 401, 'no_session'],
    ['csrf_refused', 403, 'csrf_refused'],
    ['weak_password', 400, 'weak_password'],
    ['link_invalid', 400, 'link_invalid'],
    ['mfa_invalid_code', 400, 'mfa_invalid_code'],
    ['rate_limited', 429, 'rate_limited'],
    ['auth_unavailable', 503, 'auth_unavailable'],
    ['unauthenticated', 401, 'no_session'],
  ]

  it.each(CASES)('the code %s (status %i) is the kind %s, whatever the sentence says', (code, status, kind) => {
    expect(classifyAuthFailure(status, envelope(code))).toBe(kind)
    expect(classifyAuthFailure(status, envelope(code, 'a different sentence'))).toBe(kind)
  })

  it('a status says what it says when the body has no code: 429 is rate limited, a 5xx is the service being unavailable', () => {
    expect(classifyAuthFailure(429, undefined)).toBe('rate_limited')
    expect(classifyAuthFailure(500, undefined)).toBe('auth_unavailable')
    expect(classifyAuthFailure(502, 'bad gateway')).toBe('auth_unavailable')
    expect(classifyAuthFailure(503, envelope('internal_error'))).toBe('auth_unavailable')
  })

  it('paired control: a code this app does not know, or a body that is not an envelope, is "unknown" (one generic line), never the code', () => {
    expect(classifyAuthFailure(400, envelope('brand_new_code'))).toBe('unknown')
    expect(classifyAuthFailure(400, envelope('validation_failed'))).toBe('unknown')
    expect(classifyAuthFailure(400, { error: 'invalid_credentials' })).toBe('unknown')
    expect(classifyAuthFailure(418, undefined)).toBe('unknown')
    expect(classifyAuthFailure(401, null)).toBe('unknown')
  })

  it('the set of kinds is closed, and an AuthError carries the kind and the status, never a sentence', async () => {
    expect(new Set(AUTH_ERROR_KINDS).size).toBe(AUTH_ERROR_KINDS.length)
    expect([...AUTH_ERROR_KINDS].sort()).toEqual(
      ['auth_unavailable', 'csrf_refused', 'invalid_credentials', 'link_invalid', 'mfa_invalid_code', 'network', 'no_session', 'rate_limited', 'unknown', 'weak_password'].sort(),
    )
    const { client } = stub(reply(envelope('invalid_credentials'), 401))
    const err = (await client.login('a@b.test', 'pw').catch((e: unknown) => e)) as AuthError
    expect(err).toBeInstanceOf(AuthError)
    expect(err.kind).toBe('invalid_credentials')
    expect(err.status).toBe(401)
    expect(err.message).toBe('invalid_credentials')
    expect(JSON.stringify({ ...err, message: err.message })).not.toContain(LEAK)
    expect(err.stack ?? '').not.toContain(LEAK)
  })

  it('a request that could not be made at all is "network" (status 0)', async () => {
    const client = createSessionClient((async () => {
      throw new TypeError('Failed to fetch')
    }) as unknown as typeof fetch)
    for (const run of [() => client.login('a@b.test', 'pw'), () => client.refresh(), () => client.logout(), () => client.forgot('a@b.test')]) {
      await expect(run()).rejects.toMatchObject({ kind: 'network', status: 0 })
    }
  })

  it('refresh: a 401 no_session is how the platform says nobody is signed in, and a 403 csrf_refused is a refusal of the REQUEST, not of the session', async () => {
    await expect(stub(reply(envelope('no_session'), 401)).client.refresh()).rejects.toMatchObject({ kind: 'no_session' })
    await expect(stub(reply(envelope('csrf_refused'), 403)).client.refresh()).rejects.toMatchObject({ kind: 'csrf_refused' })
  })

  it('login: a malformed request (400 validation_failed) reads as the same "wrong credentials" a wrong password gets; paired control: the same 400 on refresh stays unknown', async () => {
    await expect(stub(reply(envelope('validation_failed'), 400)).client.login('not-an-address', '')).rejects.toMatchObject({ kind: 'invalid_credentials' })
    await expect(stub(reply(envelope('validation_failed'), 400)).client.refresh()).rejects.toMatchObject({ kind: 'unknown' })
    await expect(stub(reply(envelope('rate_limited'), 429)).client.login('a@b.test', 'pw')).rejects.toMatchObject({ kind: 'rate_limited' })
    await expect(stub(reply(envelope('auth_unavailable'), 503)).client.login('a@b.test', 'pw')).rejects.toMatchObject({ kind: 'auth_unavailable' })
  })
})

describe('forgot password says nothing about the address', () => {
  it('a 202 resolves', async () => {
    await expect(stub(new Response(null, { status: 202 })).client.forgot('a@b.test')).resolves.toBeUndefined()
  })

  it('an answer that is about the address (a 4xx) resolves too: the page says the same thing either way', async () => {
    await expect(stub(reply(envelope('validation_failed'), 400)).client.forgot('nobody')).resolves.toBeUndefined()
    await expect(stub(reply(envelope('invalid_credentials'), 401)).client.forgot('nobody')).resolves.toBeUndefined()
  })

  it('paired control: asking too often, the service failing and no network are reported (none of them says anything about the address)', async () => {
    await expect(stub(reply(envelope('rate_limited'), 429)).client.forgot('a@b.test')).rejects.toMatchObject({ kind: 'rate_limited' })
    await expect(stub(reply(envelope('auth_unavailable'), 503)).client.forgot('a@b.test')).rejects.toMatchObject({ kind: 'auth_unavailable' })
    await expect(stub(reply(undefined, 500)).client.forgot('a@b.test')).rejects.toMatchObject({ kind: 'auth_unavailable' })
    const offline = createSessionClient((async () => {
      throw new TypeError('x')
    }) as unknown as typeof fetch)
    await expect(offline.forgot('a@b.test')).rejects.toMatchObject({ kind: 'network' })
  })
})
