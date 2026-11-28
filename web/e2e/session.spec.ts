// The session, end to end (Phase 7, chunk C13; the exit criteria of Part 0.1 of Docs/phase-7-spec.md, decisions 1 to 5, and Docs/session-api.md). login.spec.ts proves the sign-in screens; THIS file proves the
// properties of the session itself on the real stack (GoTrue, the platform, a real browser):
//
//   1  a RELOAD on each of the seven main screens keeps the user on it: the heading is the screen's, the sign-in page never shows, the silent POST /session/refresh answers 200 and ROTATES the cookie, the API answers
//   2  sign out, then Back, then a reload: the sign-in page and NOTHING of the app (no navigation, no sign-out button, no address, no job)
//   3  the STOLEN COOKIE: the refresh cookie is httpOnly, Secure, SameSite=Strict, host-only, for the whole site, and the page cannot read it; a copy replayed from another client after the sign out is `401 no_session`
//   4  CONTROL of 3: the same replay WHILE THE SESSION LIVES is a session (so the 401 above is the sign out's doing and not a malformed request)
//   5  signing out ends the session at the sign-in service itself (its own answer to the old access token), which a refresh-token replay alone cannot tell from a rotation
//   6  CSRF on /session/refresh and /session/logout: a foreign Origin, a wrong scheme, no custom header, a wrong value, `Sec-Fetch-Site` cross-site and same-site are each `403 csrf_refused` ALONE (the other two walls
//      right), the cookie is untouched and the session still works after each; and the three controls pass (all right, same-origin, no Origin at all)
//   7  a GET never serves the app (405, no markup) and an OPTIONS is never a preflight answer (405, no Access-Control header)
//   8  the access token is in memory only: no JWT-shaped string in localStorage, sessionStorage, document.cookie or the markup; the page talks to the platform's own origin and never to the sign-in service
//   9  "Forgot password" gives the same answer for an address that has an account and one that has not, and ONLY the first gets a mail
//
// USERS. The browser flows are user s (nothing it does here changes data another spec reads); the API-driven sessions (the replay control, the CSRF walls, the GoTrue-level logout) are user b, each on a SESSION OF
// ITS OWN made by a fresh login, so a rotation or a logout here ends only the throw-away session it made: nothing burns another spec's session. (GoTrue keeps every sign-in as a session of its own, and a logout
// is `scope=local`.) A refresh ROTATES the token: every control that replays a cookie does it on such a throw-away session and says so.
//
// The refresh token and the access token are secrets of a throw-away stack: nothing here puts one in an assertion message or a log line (booleans, statuses and codes only).
import { expect, test, type APIRequestContext, type APIResponse, type Page, type PlaywrightWorkerArgs, type Response } from '@playwright/test'
import { t, type CopyKey } from '../src/copy/index.ts'
import { endJob } from './support/cross-api.ts'
import { h1, openScreen, pageHolds, signIn, type Screen } from './support/cross-ui.ts'
import { appUrl, authUrl } from './support/env.ts'
import { draftVerification } from './support/flows-api.ts'
import { runId } from './support/flows-data.ts'
import { signOut } from './support/flows-ui.ts'
import { actionLink, mailCount } from './support/mail.ts'
import { shot } from './support/shots.ts'
import { ready, user } from './support/users.ts'

const COOKIE = '__Host-coldmail_rt'
const origin = (): string => new URL(appUrl()).origin

/** The headers a same-site page's own fetch would carry on a cookie route: the custom header and the public origin. */
const goodHeaders = (): Record<string, string> => ({ 'X-Platform-Csrf': '1', Origin: origin() })

/** The platform's refresh cookie in the BROWSER's jar (undefined when there is none): httpOnly, so only the browser itself can show it, never the page. */
async function refreshCookie(page: Page) {
  return (await page.context().cookies()).find((c) => c.name === COOKIE)
}

/** The refresh cookie's value in an API context's jar (the context signed in, so it holds the cookie as a browser would). */
async function cookieValue(ctx: APIRequestContext): Promise<string | undefined> {
  return (await ctx.storageState()).cookies.find((c) => c.name === COOKIE)?.value
}

const setCookies = (res: APIResponse): string[] => res.headersArray().filter((h) => h.name.toLowerCase() === 'set-cookie').map((h) => h.value)

/** Does storage or a cookie the page can read hold anything shaped like a token? (A JWT starts with `eyJ`; both of its first segments are JSON objects.) A boolean: a failure can never quote the page. */
const JWT_SHAPE = /eyJ[A-Za-z0-9_-]{10,}/
async function pageHoldsNoToken(page: Page): Promise<boolean> {
  return page.evaluate((shape) => {
    const dump = JSON.stringify([Object.entries(window.localStorage), Object.entries(window.sessionStorage), document.cookie])
    return !new RegExp(shape).test(dump)
  }, JWT_SHAPE.source)
}

/** What the page shows as text (the DOM's own text, as `document.body.textContent` holds it): for "is the address in it", answered as a boolean. */
async function bodyTextHolds(page: Page, needle: string): Promise<boolean> {
  return page.evaluate((n) => (document.body.textContent ?? '').includes(n), needle)
}

interface Call {
  method: string
  path: string
  status: number
}

/** The answers the page gets from the platform's own routes while a step runs: method, path and status, never a body. */
function watchCalls(page: Page): { calls: Call[]; stop: () => void } {
  const calls: Call[] = []
  const on = (r: Response): void => {
    const u = new URL(r.url())
    if (u.pathname.startsWith('/session/') || u.pathname.startsWith('/v1/')) calls.push({ method: r.request().method(), path: u.pathname, status: r.status() })
  }
  page.on('response', on)
  return { calls, stop: () => page.off('response', on) }
}

/** API contexts the test made (a fresh jar each), disposed together at the end. */
function contexts(playwright: PlaywrightWorkerArgs['playwright']) {
  const made: APIRequestContext[] = []
  return {
    /** A client with no cookie at all: what a thief, or a script, is. */
    async fresh(): Promise<APIRequestContext> {
      const ctx = await playwright.request.newContext({ baseURL: appUrl(), ignoreHTTPSErrors: true })
      made.push(ctx)
      return ctx
    },
    /** A client that has signed in as the user through POST /session/login: its jar holds a session of its own (the refresh cookie) and the access token is returned. */
    async signedIn(request: APIRequestContext, who: 'a' | 'b' | 's'): Promise<{ ctx: APIRequestContext; accessToken: string }> {
      await ready(request, who) // the password exists
      const u = user(who)
      const ctx = await this.fresh()
      const res = await ctx.post('/session/login', { data: { email: u.email, password: u.password } })
      expect(res.status(), `the throw-away session of user ${who}: POST /session/login`).toBe(200)
      const body = (await res.json()) as { access_token?: string }
      expect(typeof body.access_token === 'string' && body.access_token !== '', 'the login answered an access token').toBe(true)
      return { ctx, accessToken: body.access_token ?? '' }
    },
    async disposeAll(): Promise<void> {
      await Promise.all(made.map((c) => c.dispose()))
    },
  }
}

async function codeOf(res: APIResponse): Promise<string | undefined> {
  try {
    return ((await res.json()) as { error?: { code?: string } }).error?.code
  } catch {
    return undefined
  }
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 1  a reload keeps each main screen
// ---------------------------------------------------------------------------------------------------------------------------------------------------

const SCREENS: ReadonlyArray<{ screen: Screen; path: string; title: CopyKey }> = [
  { screen: 'dashboard', path: '/', title: 'dashboard.title' },
  { screen: 'jobs', path: '/jobs', title: 'jobs.title' },
  { screen: 'newVerify', path: '/new/verify', title: 'newjob.verify.title' },
  { screen: 'newSend', path: '/new/send', title: 'newjob.send.title' },
  { screen: 'accounts', path: '/accounts', title: 'accounts.title' },
  { screen: 'suppressions', path: '/suppressions', title: 'suppressions.title' },
  { screen: 'settings', path: '/settings', title: 'settings.title' },
]

test.describe('the session', () => {
  test('a reload on each of the seven main screens keeps the user on it: the heading is the screen\'s, the API answers, and the silent refresh rotated the cookie', async ({ page, request }) => {
    test.setTimeout(240_000)
    await signIn(page, request, 's')
    for (const s of SCREENS) {
      await test.step(`reload on ${s.path}`, async () => {
        await openScreen(page, s.screen)
        await expect(page).toHaveURL((url) => url.pathname === s.path)
        const before = await refreshCookie(page)
        expect(before !== undefined, 'signed in: the refresh cookie is in the browser').toBe(true)

        const watch = watchCalls(page)
        try {
          await page.reload()
          await expect(h1(page, t(s.title)), 'after the reload the page\'s heading is still this screen\'s').toBeVisible()
          await expect(h1(page, t('auth.signIn.title')), 'the sign-in page was never shown').toHaveCount(0)
          await expect(page).toHaveURL((url) => url.pathname === s.path)
          // the API still answers: a call of the screen with the access token the silent refresh gave
          await expect.poll(() => watch.calls.some((c) => c.path.startsWith('/v1/') && c.status === 200), { message: 'the screen\'s own calls of the API answered 200 after the reload' }).toBe(true)
        } finally {
          watch.stop()
        }
        const refreshes = watch.calls.filter((c) => c.method === 'POST' && c.path === '/session/refresh')
        expect(refreshes.length, 'the page asked the platform "is anybody signed in?" at its start').toBeGreaterThanOrEqual(1)
        expect(refreshes.every((c) => c.status === 200), 'every silent refresh of the reload answered 200').toBe(true)
        expect(watch.calls.some((c) => c.status === 401), 'no call of the page was refused as unauthenticated').toBe(false)
        const after = await refreshCookie(page)
        expect(after !== undefined && after.value !== before?.value, 'the reload\'s refresh rotated the token: the cookie\'s value changed').toBe(true)
        if (s.screen === 'jobs') await shot(page, 'session-reload-jobs')
      })
    }
    expect(await pageHoldsNoToken(page), 'after seven reloads storage and cookies the page can read hold no token').toBe(true)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 2  sign out, Back, reload
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('after sign out, Back and then a reload show the sign-in page and nothing of the app', async ({ page, request }) => {
    test.setTimeout(120_000)
    const s = user('s')
    const session = await ready(request, 's')
    // a job of the user's own, so that "no job on the page" has something to be true about (a draft holds nothing and costs nothing; it is let go at the end)
    const draftId = await draftVerification(request, session, `ses-${runId()}@free.example.test`)
    try {
      await signIn(page, request, 's')
      await openScreen(page, 'jobs')

      await test.step('CONTROL: signed in, the page holds the user\'s address, a navigation and the job', async () => {
        await expect(page.getByRole('navigation', { name: t('common.nav.label') })).toBeVisible()
        await expect(page.getByTestId(`job-row-${draftId}`)).toBeVisible()
        expect(await bodyTextHolds(page, s.email), 'while signed in the page\'s text holds the user\'s address').toBe(true)
        expect(await pageHolds(page, draftId), 'while signed in the page\'s markup holds the job').toBe(true)
      })

      const nothingOfTheApp = async (what: string): Promise<void> => {
        await expect(h1(page, t('auth.signIn.title')), `${what}: the sign-in page is showing`).toBeVisible()
        await expect(page.getByRole('navigation', { name: t('common.nav.label') }), `${what}: no main navigation`).toHaveCount(0)
        await expect(page.getByRole('button', { name: t('common.signOut'), exact: true }), `${what}: no sign-out button`).toHaveCount(0)
        await expect(page.getByText(t('common.signedInAs', { email: s.email })), `${what}: no "signed in as"`).toHaveCount(0)
        await expect(page.getByTestId(/^job-row-/), `${what}: no job row`).toHaveCount(0)
        await expect(page.getByTestId('balance-m1'), `${what}: no balance card`).toHaveCount(0)
        expect(await bodyTextHolds(page, s.email), `${what}: the page's text holds no address of the user`).toBe(false)
        expect(await pageHolds(page, draftId), `${what}: the page's markup holds no job of the user`).toBe(false)
      }

      await signOut(page)
      expect((await refreshCookie(page)) === undefined, 'the sign out took the refresh cookie away').toBe(true)

      await page.goBack()
      await nothingOfTheApp('after Back')
      await page.reload()
      await nothingOfTheApp('after Back and a reload')
      await shot(page, 'session-signed-out-after-back')
    } finally {
      await endJob(request, session, draftId)
    }
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 3  the stolen cookie
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('the refresh cookie is httpOnly, Secure, SameSite=Strict and host-only, the page cannot read it, and a copy replayed after sign out is 401 no_session', async ({ page, request, playwright }) => {
    test.setTimeout(120_000)
    const c = contexts(playwright)
    try {
      await signIn(page, request, 's')
      const cookie = await refreshCookie(page)
      expect(cookie !== undefined, 'signed in: the refresh cookie is in the browser').toBe(true)
      const stolen = cookie?.value ?? ''

      await test.step('the cookie is the one decision 2 describes', async () => {
        expect(cookie?.name, 'the cookie\'s name carries the __Host- prefix').toBe(COOKIE)
        expect(cookie?.httpOnly, 'httpOnly').toBe(true)
        expect(cookie?.secure, 'Secure').toBe(true)
        expect(cookie?.sameSite, 'SameSite=Strict').toBe('Strict')
        expect(cookie?.path, 'for the whole site').toBe('/')
        expect(cookie?.domain.startsWith('.') === false, 'host-only: no Domain attribute (the __Host- prefix demands it)').toBe(true)
        const days = ((cookie?.expires ?? 0) - Date.now() / 1000) / 86400
        expect(days > 29 && days <= 31, `a persistent cookie of PLATFORM_SESSION_MAX_DAYS (30 by default): ${days.toFixed(1)} days left`).toBe(true)
      })

      await test.step('the page cannot read it, however it asks', async () => {
        expect(await page.evaluate((v) => document.cookie.includes(v), stolen), 'document.cookie does not hold the value').toBe(false)
        expect(await page.evaluate(() => document.cookie.includes('coldmail_rt')), 'document.cookie does not hold the name').toBe(false)
        const viaStore = await page.evaluate(async (name) => {
          const store = (window as unknown as { cookieStore?: { get(n: string): Promise<unknown> } }).cookieStore
          return store === undefined ? 'no cookie store' : (await store.get(name)) === null ? 'not readable' : 'readable'
        }, COOKIE)
        expect(viaStore === 'not readable' || viaStore === 'no cookie store', 'the cookie store API does not show an httpOnly cookie').toBe(true)
        expect(await pageHoldsNoToken(page), 'storage and the readable cookies hold no token').toBe(true)
      })

      await signOut(page)
      expect((await refreshCookie(page)) === undefined, 'the sign out took the cookie away from the browser').toBe(true)

      await test.step('replayed from another client after the sign out, the copy is a dead session (and the answer clears the cookie)', async () => {
        const thief = await c.fresh()
        const res = await thief.post('/session/refresh', { headers: { ...goodHeaders(), Cookie: `${COOKIE}=${stolen}` } })
        expect(res.status(), 'POST /session/refresh with the stolen cookie, after the sign out').toBe(401)
        expect(await codeOf(res), 'the answer is no_session').toBe('no_session')
        const cleared = setCookies(res).filter((v) => v.startsWith(`${COOKIE}=;`))
        expect(cleared.length === 1 && /max-age=0/i.test(cleared[0] ?? ''), 'the refusal clears the cookie (empty value, Max-Age=0)').toBe(true)
        expect(setCookies(res).some((v) => v.startsWith(`${COOKIE}=`) && !v.startsWith(`${COOKIE}=;`)), 'and sets no new session').toBe(false)
      })
    } finally {
      await c.disposeAll()
    }
  })

  test('CONTROL of the replay: the same replay while the session lives is a session, and it spends the copy', async ({ request, playwright }) => {
    test.setTimeout(120_000)
    const c = contexts(playwright)
    try {
      // a THROW-AWAY session of user b (a login of its own): a refresh rotates the token, so this control never touches the session of the test above
      const { ctx: victim } = await c.signedIn(request, 'b')
      const stolen = (await cookieValue(victim)) ?? ''
      expect(stolen !== '', 'the victim\'s jar holds the refresh cookie').toBe(true)

      const thief = await c.fresh()
      const res = await thief.post('/session/refresh', { headers: { ...goodHeaders(), Cookie: `${COOKIE}=${stolen}` } })
      expect(res.status(), 'POST /session/refresh with a copy of a LIVE session\'s cookie').toBe(200)
      const body = (await res.json()) as { access_token?: string; refresh_token?: unknown }
      expect(typeof body.access_token === 'string' && body.access_token !== '', 'the replay of a live session gets an access token').toBe(true)
      expect('refresh_token' in body, 'the refresh token is never in a body').toBe(false)
      const rotated = setCookies(res).find((v) => v.startsWith(`${COOKIE}=`) && !v.startsWith(`${COOKIE}=;`))
      expect(rotated !== undefined && !rotated.startsWith(`${COOKIE}=${stolen};`), 'the answer rotates the cookie: the copy is spent').toBe(true)
      // cleanup: the thief now holds the live session's rotated cookie in its jar; ending it ends the throw-away session
      const out = await thief.post('/session/logout', { headers: goodHeaders() })
      expect(out.status(), 'the throw-away session is ended').toBe(204)
    } finally {
      await c.disposeAll()
    }
  })

  test('signing out ends the session at the sign-in service itself: its own answer to the old access token changes from 200 to a refusal', async ({ request, playwright }) => {
    test.setTimeout(120_000)
    const c = contexts(playwright)
    try {
      // The replay of a refresh token (the test above) cannot tell a REVOKED session from a ROTATED token: the sign out refreshes first and a refreshed token is spent either way. The access token can: GoTrue
      // judges the session its claims name (`session_id`), so after `scope=local` ended it the same token is refused by GoTrue's own /user, though it is still a well-formed, unexpired token.
      const { ctx, accessToken } = await c.signedIn(request, 'b')
      const ask = async (): Promise<number> => (await ctx.get(`${authUrl()}/user`, { headers: { Authorization: `Bearer ${accessToken}` } })).status()
      expect(await ask(), 'CONTROL: while the session lives, the sign-in service answers the access token').toBe(200)
      const out = await ctx.post('/session/logout', { headers: goodHeaders() })
      expect(out.status(), 'POST /session/logout').toBe(204)
      const after = await ask()
      expect(after === 401 || after === 403, `after the sign out the sign-in service refuses the session (it answered ${after})`).toBe(true)
    } finally {
      await c.disposeAll()
    }
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 6  the three walls
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  for (const route of ['/session/refresh', '/session/logout']) {
    test(`${route}: a cross-site POST is 403 csrf_refused by each wall alone, the cookie is untouched, and the same call with the three walls right works`, async ({ request, playwright }) => {
      test.setTimeout(180_000)
      const c = contexts(playwright)
      try {
        // a THROW-AWAY session of user b; every positive control below rotates its token (each is a refresh), and the jar of this client always holds the newest
        const { ctx } = await c.signedIn(request, 'b')
        const right = goodHeaders()
        const sameSiteOrigin = origin().replace(/^https:/, 'http:')
        const refusals: Array<[string, Record<string, string>]> = [
          ['a foreign Origin (the other two walls right)', { ...right, Origin: 'https://evil.example' }],
          ['the right host with another scheme in Origin', { ...right, Origin: sameSiteOrigin }],
          ['no X-Platform-Csrf header (the Origin right)', { Origin: origin() }],
          ['X-Platform-Csrf with another value', { ...right, 'X-Platform-Csrf': '0' }],
          ['Sec-Fetch-Site: cross-site', { ...right, 'Sec-Fetch-Site': 'cross-site' }],
          ['Sec-Fetch-Site: same-site (a sibling host)', { ...right, 'Sec-Fetch-Site': 'same-site' }],
        ]
        for (const [what, headers] of refusals) {
          await test.step(`${what}: refused, the cookie untouched, the session still works`, async () => {
            const before = await cookieValue(ctx)
            const res = await ctx.post(route, { headers })
            expect(res.status(), `POST ${route} with ${what}`).toBe(403)
            expect(await codeOf(res), `the refusal of ${what} is csrf_refused`).toBe('csrf_refused')
            expect(setCookies(res), `the refusal of ${what} sets and clears no cookie`).toEqual([])
            expect((await cookieValue(ctx)) === before, `the cookie is unchanged after ${what}`).toBe(true)
            // the session still works: the same cookie, the three walls right (a refresh; the answer's cookie replaces the jar's)
            const ok = await ctx.post('/session/refresh', { headers: right })
            expect(ok.status(), `after ${what} the session still refreshes`).toBe(200)
          })
        }

        await test.step('CONTROLS: all three right, Sec-Fetch-Site same-origin, and no Origin at all (the custom header alone) are accepted by a cookie route', async () => {
          for (const [what, headers] of [
            ['all three right', right],
            ['Sec-Fetch-Site: same-origin', { ...right, 'Sec-Fetch-Site': 'same-origin' }],
            ['the custom header alone', { 'X-Platform-Csrf': '1' }],
          ] as Array<[string, Record<string, string>]>) {
            const res = await ctx.post('/session/refresh', { headers })
            expect(res.status(), `POST /session/refresh with ${what}`).toBe(200)
          }
        })

        await test.step('the sign out with the three walls right ends the throw-away session', async () => {
          const out = await ctx.post('/session/logout', { headers: right })
          expect(out.status(), 'POST /session/logout, all three right').toBe(204)
          expect(setCookies(out).some((v) => v.startsWith(`${COOKIE}=;`) && /max-age=0/i.test(v)), 'the sign out clears the cookie').toBe(true)
          const after = await ctx.post('/session/refresh', { headers: right })
          expect(after.status(), 'after the sign out there is no session to refresh').toBe(401)
          expect(await codeOf(after)).toBe('no_session')
        })
      } finally {
        await c.disposeAll()
      }
    })
  }

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 7  a GET, an OPTIONS
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('a GET on a cookie route is 405 and never the app, and an OPTIONS is 405 with no Access-Control header (the service never answers a preflight)', async ({ request, playwright }) => {
    test.setTimeout(120_000)
    const c = contexts(playwright)
    try {
      const { ctx } = await c.signedIn(request, 'b') // a throw-away session: the cookie is sent with every request below, and none of them may use it
      for (const path of ['/session/refresh', '/session/logout']) {
        const get = await ctx.get(path)
        expect(get.status(), `GET ${path}`).toBe(405)
        const markup = /<!doctype|<html|id="root"|<script/i.test(await get.text())
        expect(markup, `GET ${path} serves no page of the app`).toBe(false)
        expect((get.headers()['content-type'] ?? '').includes('text/html'), `GET ${path} is not HTML`).toBe(false)

        const preflight = await ctx.fetch(path, {
          method: 'OPTIONS',
          headers: { Origin: 'https://evil.example', 'Access-Control-Request-Method': 'POST', 'Access-Control-Request-Headers': 'x-platform-csrf' },
        })
        expect(preflight.status(), `OPTIONS ${path} (a preflight from a foreign origin)`).toBe(405)
        expect(Object.keys(preflight.headers()).filter((h) => h.startsWith('access-control-')), `OPTIONS ${path} carries no Access-Control header`).toEqual([])
      }
      // CONTROL: none of that touched the session (a GET or an OPTIONS never reads the cookie): it still refreshes
      const ok = await ctx.post('/session/refresh', { headers: goodHeaders() })
      expect(ok.status(), 'the session still refreshes after the GETs and the preflights').toBe(200)
      expect((await ctx.post('/session/logout', { headers: goodHeaders() })).status()).toBe(204)
    } finally {
      await c.disposeAll()
    }
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 8  the access token is in memory only
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('the access token is in memory only: no token in storage, the cookie jar the page can read or the markup, and the page never talks to the sign-in service', async ({ page, request }) => {
    test.setTimeout(240_000)
    const appHost = new URL(appUrl()).host
    const authHost = new URL(authUrl()).host
    // the context's own request event sees every request of every page of the context (the control below opens a second page)
    const hosts = new Set<string>()
    let total = 0
    page.context().on('request', (r) => {
      total += 1
      const u = new URL(r.url())
      hosts.add(u.protocol === 'data:' || u.protocol === 'blob:' ? u.protocol : u.host)
    })

    await signIn(page, request, 's')
    for (const s of SCREENS) await openScreen(page, s.screen)
    await page.reload()
    await expect(h1(page, t('settings.title'))).toBeVisible()
    const holdsToken = async (): Promise<boolean> => !(await pageHoldsNoToken(page))

    await test.step('after signing in, seven screens and a reload, no token is where a script could read it', async () => {
      expect(await holdsToken(), 'localStorage, sessionStorage and document.cookie hold no JWT-shaped string').toBe(false)
      const markupHoldsToken = await page.evaluate((shape) => new RegExp(shape).test(document.documentElement.outerHTML), JWT_SHAPE.source)
      expect(markupHoldsToken, 'the page\'s markup holds no JWT-shaped string').toBe(false)
    })

    await test.step('the page talked to the platform\'s own origin and to nothing else, and never to the sign-in service', async () => {
      expect(total, 'the collector saw the page\'s requests (the control of what follows)').toBeGreaterThan(10)
      expect(hosts.has(appHost), 'the page talked to the platform').toBe(true)
      expect(hosts.has(authHost), 'the page never talked to the sign-in service').toBe(false)
      expect([...hosts].filter((h) => h !== appHost && h !== 'data:' && h !== 'blob:'), 'every request of the page went to the platform\'s own origin').toEqual([])
    })

    await test.step('CONTROL: the detector sees a token put in storage, and the collector sees a request to the sign-in service', async () => {
      const planted = `eyJ${'x'.repeat(24)}`
      await page.evaluate((v) => window.localStorage.setItem('e2e-control', v), planted)
      expect(await holdsToken(), 'a JWT-shaped string in localStorage is found').toBe(true)
      await page.evaluate(() => window.localStorage.removeItem('e2e-control'))
      expect(await holdsToken(), 'and gone again once removed').toBe(false)

      const second = await page.context().newPage()
      try {
        await second.goto(`${authUrl()}/health`)
      } finally {
        await second.close()
      }
      expect(hosts.has(authHost), 'a navigation to the sign-in service is seen by the collector').toBe(true)
    })
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 9  forgot password
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('"Forgot your password" answers the same for an address that has an account and one that has not, and only the first gets a mail', async ({ page, request }) => {
    test.setTimeout(180_000)
    const known = user('s').email
    const unknown = `nobody-${runId()}@example.test`
    await ready(request, 's') // the account exists and can sign in: it is a real address of a real login

    const ask = async (address: string): Promise<string> => {
      await page.goto('/')
      await expect(h1(page, t('auth.signIn.title'))).toBeVisible()
      await page.getByRole('link', { name: t('auth.signIn.forgot'), exact: true }).click()
      await expect(h1(page, t('auth.forgot.title'))).toBeVisible()
      await page.getByLabel(t('auth.field.email'), { exact: true }).fill(address)
      await page.getByRole('button', { name: t('auth.forgot.submit'), exact: true }).click()
      const confirmation = page.getByRole('status').filter({ hasText: t('auth.forgot.sent') })
      await expect(confirmation).toBeVisible()
      return (await confirmation.innerText()).trim()
    }

    const knownBefore = await mailCount(request, known)
    const unknownBefore = await mailCount(request, unknown)

    // the unknown address FIRST, then the known one: the known one's mail is waited for below, and everything the platform sent before it has reached the mail sink by then
    const forUnknown = await ask(unknown)
    const apiUnknown = await request.post('/session/forgot', { data: { email: unknown } })
    const forKnown = await ask(known)
    await shot(page, 'session-forgot-sent')

    expect(forUnknown, 'the confirmation for an address that has no account is the catalogue\'s line').toBe(t('auth.forgot.sent'))
    expect(forKnown, 'the confirmation for an address that has an account is the same line').toBe(forUnknown)
    expect(forKnown.includes(known) || forUnknown.includes(unknown), 'neither confirmation names the address').toBe(false)

    await test.step('only the known address got a mail: the recovery link', async () => {
      await actionLink(request, known, 'recovery', { after: knownBefore }) // waits for it (throws, naming no body, if it never comes)
      expect(await mailCount(request, unknown), 'the address with no account got no mail').toBe(unknownBefore)
      expect(await mailCount(request, known), 'the address with an account got one').toBeGreaterThan(knownBefore)
    })

    await test.step('the API says the same thing too: 202 and no body, for the known and the unknown address', async () => {
      const apiKnown = await request.post('/session/forgot', { data: { email: known } })
      expect(apiUnknown.status(), 'POST /session/forgot for an address with no account').toBe(202)
      expect(apiKnown.status(), 'POST /session/forgot for an address with an account').toBe(202)
      expect(await apiKnown.text(), 'the answer for the known address is the answer for the unknown one').toBe(await apiUnknown.text())
      expect(await apiUnknown.text(), 'no body at all: nothing to tell the two apart').toBe('')
    })
  })
})
