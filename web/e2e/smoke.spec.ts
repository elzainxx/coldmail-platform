// The smoke spec: it proves the PLUMBING of the e2e scope without any screen. If this is red, no other spec means anything; if the screens change, this does not.
//   1-3  the platform serves the app from one origin: it hands the browser no key (no /config.json, nothing asked of another origin at start), the headers of / (connect-src 'self'), the fallback of the
//        router, the 404 of a missing file
//   4    the API refuses a call with no token
//   5    the chain that every real spec stands on: an invited user's password is set through the platform, the BROWSER signs in at the platform's own /session/login (the refresh token is an httpOnly
//        cookie the page cannot read, the access token is in the body), the API answers 200 to that access token, and the two cookie routes refuse a call without the CSRF header
//   6-9  the two helpers the screens' specs will call (axe, the copy deny-list), each with its PAIRED CONTROL: a helper that cannot fail proves nothing
//   10   the screenshot helper writes a picture where the stage reads it
// No assertion message here carries a token, a key or a password (the stage refuses a run whose output holds one): statuses and booleans only.
import { statSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { expectNoA11yViolations } from './support/axe.ts'
import { expectNoInternalWords, internalWords } from './support/copy.ts'
import { expectedCsp, parseCsp } from './support/csp.ts'
import { appUrl } from './support/env.ts'
import { shot } from './support/shots.ts'
import { bearer, ready, user } from './support/users.ts'

const PLAIN_PAGE = '<!doctype html><html lang="en"><head><title>Plumbing</title></head><body><main><h1>Plumbing</h1><p>Zebra quokka pangolin.</p></main></body></html>'

test.describe('the platform serves the app from one origin', () => {
  test('the browser is given no key: the app asks for no /config.json, and everything it asks for at start is the platform\'s own origin, the first call being POST /session/refresh', async ({ page }) => {
    const asked: Array<{ method: string; url: URL }> = []
    page.on('request', (r) => asked.push({ method: r.method(), url: new URL(r.url()) }))
    await page.goto('/')
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible() // the sign-in page: nobody is signed in in a fresh browser
    const origin = new URL(appUrl()).origin
    expect(asked.length, 'the page asked for things (the control of what follows)').toBeGreaterThan(3)
    expect(asked.every((a) => a.url.origin === origin || a.url.protocol === 'data:'), 'every request of the start is to the platform\'s own origin').toBe(true)
    expect(asked.some((a) => a.url.pathname === '/config.json'), 'the app asks for no config document').toBe(false)
    const first = asked.find((a) => a.url.pathname.startsWith('/session/') || a.url.pathname.startsWith('/v1/'))
    expect(`${first?.method} ${first?.url.pathname}`, 'the first call of the app is the question "is anybody signed in?"').toBe('POST /session/refresh')
    // paired control: the platform no longer serves a document with the sign-in service's address or a key (a 404, or the app's own page: never JSON holding either)
    const res = await page.request.get('/config.json')
    const text = res.status() === 200 ? await res.text() : ''
    expect(/supabase_url|anon_key/.test(text), '/config.json holds neither the sign-in service\'s address nor a key').toBe(false)
  })

  test('/ carries the strict Content-Security-Policy and is never cached', async ({ request }) => {
    const res = await request.get('/')
    expect(res.status()).toBe(200)
    expect(res.headers()['content-type']).toContain('text/html')
    expect(res.headers()['cache-control']).toContain('no-store')
    expect(parseCsp(res.headers()['content-security-policy'])).toEqual(parseCsp(expectedCsp()))
    // connect-src names the page's own origin and nothing else: the browser can reach no other service (the sign-in service is the platform's to call)
    expect(parseCsp(res.headers()['content-security-policy'])['connect-src']).toEqual(["'self'"])
  })

  test('an app route that is no file falls back to the app, and a missing file is a 404', async ({ request }) => {
    const route = await request.get('/jobs/a-route-the-router-owns')
    expect(route.status()).toBe(200)
    expect(route.headers()['content-type']).toContain('text/html')
    expect(route.headers()['cache-control']).toContain('no-store')
    expect(parseCsp(route.headers()['content-security-policy'])).toEqual(parseCsp(expectedCsp()))
    expect((await request.get('/assets/no-such-file.js')).status()).toBe(404)
  })

  test('the API refuses a call with no token', async ({ request }) => {
    const res = await request.get('/v1/jobs')
    expect(res.status()).toBe(401)
    const body = (await res.json()) as { error?: { code?: unknown } }
    expect(typeof body.error?.code, 'the refusal is the API\'s own error envelope').toBe('string')
  })
})

test.describe('the sign-in chain', () => {
  test('an invited user signs in at the platform\'s /session/login from the browser, the refresh token is an httpOnly cookie, and the API accepts the access token', async ({ page, request }) => {
    // the invite is accepted WITHOUT a screen and the password set with the invite's own tokens, through the platform (users.ts); then everything below is the BROWSER's
    const a = user('a')
    const session = await ready(request, 'a')
    await page.goto('/')
    const seen = await page.evaluate(
      async ({ email, password }) => {
        // a same-origin fetch: the page's connect-src is 'self', so this is the only place a page of the app can sign in at
        const grant = await fetch('/session/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ email, password }), credentials: 'same-origin' })
        const body = (await grant.json()) as { access_token?: string; aal?: string; factors?: unknown; refresh_token?: unknown }
        // and the platform's own API from the same page, with the access token the platform just issued
        const api = body.access_token === undefined ? undefined : await fetch('/v1/jobs', { headers: { Authorization: `Bearer ${body.access_token}` } })
        return {
          grantStatus: grant.status,
          hasToken: typeof body.access_token === 'string' && body.access_token !== '',
          aal: body.aal,
          hasFactors: Array.isArray(body.factors),
          bodyHoldsRefreshToken: 'refresh_token' in body,
          apiStatus: api?.status,
          pageSeesCookie: document.cookie.includes('coldmail_rt'),
        }
      },
      { email: a.email, password: a.password },
    )
    expect(seen.grantStatus, 'the browser\'s password sign in at the platform').toBe(200)
    expect(seen.hasToken).toBe(true)
    expect(seen.aal, 'a password alone is aal1').toBe('aal1')
    expect(seen.hasFactors).toBe(true)
    expect(seen.bodyHoldsRefreshToken, 'the refresh token is never in a body').toBe(false)
    expect(seen.apiStatus, 'the browser\'s call of the platform\'s API with that access token').toBe(200)
    expect(seen.pageSeesCookie, 'the page cannot read the refresh cookie').toBe(false)
    // the cookie exists, in the browser's jar, and is the one decision 2 describes
    const cookie = (await page.context().cookies()).find((c) => c.name === '__Host-coldmail_rt')
    expect(cookie !== undefined, 'the refresh cookie is set').toBe(true)
    expect(cookie?.httpOnly, 'the refresh cookie is httpOnly').toBe(true)
    expect(cookie?.secure, 'the refresh cookie is Secure').toBe(true)
    expect(cookie?.sameSite, 'the refresh cookie is SameSite=Strict').toBe('Strict')
    expect(cookie?.path, 'the refresh cookie is for the whole site').toBe('/')
    // and the access token a spec gets without a screen is accepted the same way
    const res = await request.get('/v1/jobs', { headers: bearer(session) })
    expect(res.status(), 'GET /v1/jobs with the access token the platform issued').toBe(200)
  })

  test('the two cookie routes refuse a call without the CSRF header (403), and with it and no cookie say nobody is signed in (401)', async ({ request }) => {
    for (const path of ['/session/refresh', '/session/logout']) {
      const without = await request.post(path)
      expect(without.status(), `POST ${path} without X-Platform-Csrf`).toBe(403)
      expect(((await without.json()) as { error?: { code?: unknown } }).error?.code).toBe('csrf_refused')
    }
    // paired control: the header is the only thing the first answer was about
    const withHeader = await request.post('/session/refresh', { headers: { 'X-Platform-Csrf': '1' } })
    expect(withHeader.status(), 'POST /session/refresh with the header and no cookie').toBe(401)
    expect(((await withHeader.json()) as { error?: { code?: unknown } }).error?.code).toBe('no_session')
  })
})

test.describe('the helpers of the screens\' specs', () => {
  test('axe: a plain page has no violation', async ({ page }) => {
    await page.setContent(PLAIN_PAGE)
    await expectNoA11yViolations(page)
  })

  test('axe CONTROL: a page with an image that has no text alternative is reported, by rule', async ({ page }) => {
    await page.setContent(PLAIN_PAGE.replace('<p>', '<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw="><p>'))
    await expect(expectNoA11yViolations(page)).rejects.toThrow(/image-alt/)
  })

  test('copy: a page with no internal word passes', async ({ page }) => {
    await page.setContent(PLAIN_PAGE)
    await expectNoInternalWords(page)
  })

  test('copy CONTROL: a page that says an internal word is reported, naming it', async ({ page }) => {
    const [word] = internalWords()
    expect(word, 'the deny-list has a first word').toBeTruthy()
    await page.setContent(PLAIN_PAGE.replace('Zebra quokka pangolin.', `Zebra ${word} pangolin.`))
    await expect(expectNoInternalWords(page)).rejects.toThrow(new RegExp(`'${(word ?? '').replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}'`))
  })
})

test.describe('the artifacts', () => {
  test('a screenshot is written where the stage reads it', async ({ page }) => {
    await page.goto(appUrl())
    const path = await shot(page, 'smoke-root')
    expect(statSync(path).size, 'the picture has bytes').toBeGreaterThan(500)
  })
})
