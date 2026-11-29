// The app as a user meets it: boot (a reload keeps the session), the guard, sign in, sign out, a session that ends, an invitation link, a reset link. The real router, guard,
// session, API client and pages; only the network (the /session routes and the API) or the client of the session routes is a stub.
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useEffect } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { App } from './App.tsx'
import { api } from './api/client.ts'
import { AuthError } from './auth/sessionClient.ts'
import { session } from './auth/session.ts'
import { t } from './copy/index.ts'
import { PageHeader } from './ui/index.ts'
import { routes } from './routes.ts'
import type { RouteDef } from './router.tsx'
import { fakeClient, fakeGrant, fakeLinkTokens, jsonResponse, mockApi, renderApp, resetForTest, signInForTest } from './test/helpers.tsx'

// Two pages that exist only here: a protected one that counts its mounts, and a protected one that calls the API when it opens.
let secretMounts = 0
function SecretPage() {
  useEffect(() => {
    secretMounts++
  }, [])
  return <PageHeader title="Secret page" />
}
function ProbePage() {
  useEffect(() => {
    api.get('/v1/probe').catch(() => {})
  }, [])
  return <PageHeader title="Probe page" />
}
const TEST_ROUTES: RouteDef[] = [
  { path: '/__test/secret', title: 'common.nav.jobs', element: SecretPage, protected: true },
  { path: '/__test/probe', title: 'common.nav.jobs', element: ProbePage, protected: true },
]

beforeEach(() => {
  routes.push(...TEST_ROUTES)
  secretMounts = 0
  resetForTest()
})
afterEach(() => {
  for (const r of TEST_ROUTES) routes.splice(routes.indexOf(r), 1)
  vi.unstubAllGlobals()
  resetForTest()
})

const signInForm = () => ({
  email: screen.getByLabelText('Email address'),
  password: screen.getByLabelText('Password'),
  submit: screen.getByRole('button', { name: 'Sign in' }),
})

function fill(el: HTMLElement, value: string) {
  fireEvent.change(el, { target: { value } })
}

const noSession = () => jsonResponse({ error: { code: 'no_session', message: 'x', request_id: 'req_1' } }, 401)
const sessionBody = (access = fakeGrant().accessToken) => ({ access_token: access, expires_in: 3600, aal: 'aal1', factors: [] })

/** Records every time an h1 with this text appears in the page, so "never shown" can be asserted for a moment too short to look at. */
function watchHeading(name: string) {
  const seen: boolean[] = []
  const look = () => {
    if ([...document.querySelectorAll('h1')].some((h) => h.textContent === name)) seen.push(true)
  }
  const observer = new MutationObserver(look)
  observer.observe(document.body, { childList: true, subtree: true, characterData: true })
  return { shown: () => (look(), seen.length > 0), stop: () => observer.disconnect() }
}

describe('App', () => {
  it('the root element carries min-h-screen (scripts/check-css.mjs looks for this utility in the built CSS)', () => {
    const { container } = renderApp('/sign-in')
    expect(container.firstElementChild).toHaveClass('min-h-screen')
  })

  it('paired control: that root class is not on every element, so the check above is about the root', () => {
    const { container } = renderApp('/sign-in')
    expect(container.querySelectorAll('.min-h-screen')).toHaveLength(1)
  })

  it('shows a neutral loading state while the first question is asked, and nothing of the app: no sign-in page, no shell', () => {
    window.history.replaceState(null, '', '/sign-in')
    expect(session.isBooted()).toBe(false)
    render(<App boot={() => new Promise<never>(() => {})} />)
    expect(screen.getByRole('status')).toHaveTextContent('Loading')
    expect(screen.queryByRole('heading')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()
    expect(screen.queryByRole('banner')).not.toBeInTheDocument() // the top bar of the shell
    expect(screen.queryByRole('button', { name: 'Sign out' })).not.toBeInTheDocument()
  })

  it('once the platform says nobody is signed in the app is ready, on the sign-in page', async () => {
    window.history.replaceState(null, '', '/sign-in')
    render(<App boot={async () => 'signed-out'} />)
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
  })

  it('an answer that did not come gives a calm message and a Try again button that asks again, and is NOT the sign-in page', async () => {
    const ask = vi.fn<() => Promise<'signed-in' | 'signed-out' | 'unavailable'>>()
    ask.mockResolvedValueOnce('unavailable')
    ask.mockResolvedValueOnce('signed-out')
    window.history.replaceState(null, '', '/sign-in')
    render(<App boot={ask} />)
    expect(await screen.findByRole('heading', { level: 1, name: 'The app could not start' })).toBeInTheDocument()
    expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { level: 1, name: 'Sign in' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(ask).toHaveBeenCalledTimes(2)
  })

  it('a first question that throws is the same screen', async () => {
    window.history.replaceState(null, '', '/sign-in')
    render(<App boot={() => Promise.reject(new Error('boom'))} />)
    expect(await screen.findByRole('heading', { level: 1, name: 'The app could not start' })).toBeInTheDocument()
  })
})

describe('boot: a reload does not sign the user out', () => {
  it('asks POST /session/refresh ONCE before any screen; a cookie session shows the app at the address of the reload and the sign-in page is never in the page', async () => {
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    const fn = mockApi({
      'POST /session/refresh': async () => {
        await held
        return sessionBody()
      },
    })
    window.history.replaceState(null, '', '/__test/secret?tab=a')
    const signInShown = watchHeading('Sign in')
    render(<App />)
    // while the call runs: the neutral loading state, nothing else
    expect(screen.getByRole('status')).toHaveTextContent('Loading')
    expect(screen.queryByRole('heading')).not.toBeInTheDocument()
    expect(secretMounts).toBe(0)
    release()
    expect(await screen.findByRole('heading', { level: 1, name: 'Secret page' })).toBeInTheDocument()
    expect(window.location.pathname + window.location.search).toBe('/__test/secret?tab=a')
    expect(signInShown.shown()).toBe(false)
    signInShown.stop()
    expect(secretMounts).toBe(1)
    expect(session.getSnapshot()).toMatchObject({ status: 'signed-in', aal: 'aal1' })
    // exactly one call, the right one, with the CSRF header and no body
    const calls = fn.mock.calls.filter(([input]) => String(input).startsWith('/session/'))
    expect(calls).toHaveLength(1)
    expect(calls[0]![0]).toBe('/session/refresh')
    expect((calls[0]![1]!.headers as Record<string, string>)['X-Platform-Csrf']).toBe('1')
    expect(calls[0]![1]!.body).toBeUndefined()
  })

  it('paired control: with no cookie session (401 no_session) the sign-in page shows, remembering where the user was going', async () => {
    const fn = mockApi({ 'POST /session/refresh': noSession() })
    window.history.replaceState(null, '', '/__test/secret')
    const signInShown = watchHeading('Sign in')
    render(<App />)
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(signInShown.shown()).toBe(true) // control of the watcher above: it does see the sign-in page when it is shown
    signInShown.stop()
    expect(new URLSearchParams(window.location.search).get('next')).toBe('/__test/secret')
    expect(secretMounts).toBe(0)
    expect(fn.mock.calls.filter(([input]) => String(input) === '/session/refresh')).toHaveLength(1)
  })

  it.each([
    [
      'the network is down',
      async (): Promise<Response> => {
        throw new TypeError('Failed to fetch')
      },
    ],
    ['the sign-in service is down (503 auth_unavailable)', async () => jsonResponse({ error: { code: 'auth_unavailable', message: 'x', request_id: 'r' } }, 503)],
    ['the platform is failing (500)', async () => new Response('<html>oops</html>', { status: 500 })],
  ])('paired control: when %s the user sees the "cannot reach" screen and NOT the sign-in page; Try again asks again', async (_name, failure) => {
    let healthy = false
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => (healthy || !String(input).startsWith('/session/refresh') ? jsonResponse(sessionBody()) : failure())),
    )
    window.history.replaceState(null, '', '/__test/secret')
    const signInShown = watchHeading('Sign in')
    render(<App />)
    expect(await screen.findByRole('heading', { level: 1, name: 'The app could not start' })).toBeInTheDocument()
    expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()
    expect(signInShown.shown()).toBe(false)
    expect(window.location.pathname).toBe('/__test/secret') // the address is not sent to sign in
    healthy = true
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Secret page' })).toBeInTheDocument()
    expect(signInShown.shown()).toBe(false)
    signInShown.stop()
  })

  it('a first question the platform answers with 429 and a wait says how long to wait, in words; the same 429 with no wait gets the general line (Phase 8)', async () => {
    let answer: () => Response = () => jsonResponse({ error: { code: 'rate_limited', message: 'x', request_id: 'r' } }, 429, { 'Retry-After': '90' })
    vi.stubGlobal('fetch', vi.fn(async () => answer()))
    window.history.replaceState(null, '', '/__test/secret')
    render(<App />)
    expect(await screen.findByRole('heading', { level: 1, name: 'The app could not start' })).toBeInTheDocument()
    expect(screen.getByText(t('common.boot.waiting', { wait: '2 minutes' }))).toBeInTheDocument() // 90 seconds are rounded UP to whole minutes
    expect(screen.queryByText(t('common.boot.body'))).not.toBeInTheDocument()
    // control: a 429 with no Retry-After is the general line, and a later boot that is not rate limited forgets the wait
    answer = () => jsonResponse({ error: { code: 'rate_limited', message: 'x', request_id: 'r' } }, 429)
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText(t('common.boot.body'))).toBeInTheDocument()
    expect(screen.queryByText(/Wait .* and try again/)).not.toBeInTheDocument()
  })

  it('the app holds no key and never asks for /config.json: the only network calls of a start are to /session/', async () => {
    const fn = mockApi({ 'POST /session/refresh': sessionBody(), 'GET /v1/me': { email: 'person@example.test' } })
    window.history.replaceState(null, '', '/no/such/page')
    render(<App />)
    await screen.findByRole('heading', { level: 1, name: 'Page not found' })
    await screen.findByText('Signed in as person@example.test')
    const urls = fn.mock.calls.map(([input]) => String(input))
    expect(urls).toContain('/session/refresh')
    expect(urls.some((u) => u.includes('config.json'))).toBe(false)
    for (const [input, init] of fn.mock.calls) {
      expect(String(input).startsWith('/session/') || String(input).startsWith('/v1/')).toBe(true) // this origin only
      expect(Object.keys((init?.headers ?? {}) as Record<string, string>).map((h) => h.toLowerCase())).not.toContain('apikey')
    }
  })

  it('an invite link opened on a page that also holds a session cookie goes to the password page (the link wins), after the first question', async () => {
    mockApi({ 'POST /session/refresh': sessionBody() })
    window.history.replaceState(null, '', '/')
    render(<App landing={{ kind: 'session', setup: 'invite', tokens: fakeLinkTokens() }} />)
    expect(await screen.findByRole('heading', { level: 1, name: 'Welcome. Choose your password' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/accept-invite')
    expect(session.getSnapshot().status).toBe('password-required')
    expect(session.getAccessToken()).toBeNull()
  })

  it('a dead link opened with no session goes to sign in with the notice, after the first question', async () => {
    mockApi({ 'POST /session/refresh': noSession() })
    window.history.replaceState(null, '', '/')
    render(<App landing={{ kind: 'error' }} />)
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(screen.getByText(/That link has expired or was already used./)).toBeInTheDocument()
  })
})

describe('the guard, in the whole app', () => {
  it('signed out, a protected address shows the sign-in page, remembers where the user was going, and never creates the protected page', () => {
    renderApp('/__test/secret?tab=a')
    expect(window.location.pathname).toBe('/sign-in')
    expect(new URLSearchParams(window.location.search).get('next')).toBe('/__test/secret?tab=a')
    expect(screen.getByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(screen.queryByText('Secret page')).not.toBeInTheDocument()
    expect(secretMounts).toBe(0)
  })

  it('paired control: signed in, the same address shows the page', async () => {
    await signInForTest()
    renderApp('/__test/secret')
    expect(screen.getByRole('heading', { level: 1, name: 'Secret page' })).toBeInTheDocument()
    expect(secretMounts).toBe(1)
  })

  it('the not-found page is shown to anybody and holds nothing', () => {
    renderApp('/no/such/page')
    expect(screen.getByRole('heading', { level: 1, name: 'Page not found' })).toBeInTheDocument()
  })
})

describe('signing in', () => {
  it('signs in, then goes where the user was going', async () => {
    const client = fakeClient()
    session.configure(client)
    renderApp('/__test/secret')
    const f = signInForm()
    fill(f.email, ' person@example.test ')
    fill(f.password, 'correct horse battery staple')
    fireEvent.click(f.submit)
    expect(await screen.findByRole('heading', { level: 1, name: 'Secret page' })).toBeInTheDocument()
    expect(client.login).toHaveBeenCalledWith('person@example.test', 'correct horse battery staple')
    expect(window.location.pathname).toBe('/__test/secret')
    expect(screen.getByRole('button', { name: 'Sign out' })).toBeInTheDocument()
  })

  it('goes through the real client: POST /session/login with the address and the password, then the app', async () => {
    const fn = mockApi({ 'POST /session/login': sessionBody(), 'GET /v1/me': { email: 'person@example.test' } })
    window.history.replaceState(null, '', '/sign-in')
    render(<App boot={async () => 'signed-out'} />)
    const f = await waitFor(() => signInForm())
    fill(f.email, 'person@example.test')
    fill(f.password, 'correct horse battery staple')
    fireEvent.click(f.submit)
    expect(await screen.findByText('Signed in as person@example.test')).toBeInTheDocument()
    const login = fn.mock.calls.find(([input]) => input === '/session/login')!
    expect(JSON.parse(String(login[1]!.body))).toEqual({ email: 'person@example.test', password: 'correct horse battery staple' })
    expect((login[1]!.headers as Record<string, string>)['X-Platform-Csrf']).toBeUndefined()
  })

  it('a next that points to another site is not followed', async () => {
    session.configure(fakeClient())
    renderApp(`/sign-in?next=${encodeURIComponent('https://evil.example.test/x')}`)
    const f = signInForm()
    fill(f.email, 'person@example.test')
    fill(f.password, 'pw')
    fireEvent.click(f.submit)
    await waitFor(() => expect(session.getSnapshot().status).toBe('signed-in'))
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(window.location.hostname).not.toContain('evil')
  })

  it('a wrong password shows OUR line, never the service\'s, keeps the address and clears the password', async () => {
    session.configure(fakeClient({ login: vi.fn(async () => Promise.reject(new AuthError('invalid_credentials', 401))) }))
    renderApp('/sign-in')
    const f = signInForm()
    fill(f.email, 'person@example.test')
    fill(f.password, 'wrong')
    fireEvent.click(f.submit)
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.invalid_credentials'))
    expect(screen.queryByText(/invalid login credentials/i)).not.toBeInTheDocument()
    expect(f.email).toHaveValue('person@example.test')
    expect(f.password).toHaveValue('')
    expect(window.location.pathname).toBe('/sign-in')
    expect(session.getSnapshot().status).toBe('signed-out')
  })

  it('a rate limit that says how long to wait is said in words on the sign-in page, calmly; one that says nothing is the general line; the address stays (Phase 8)', async () => {
    const login = vi.fn<(e: string, p: string) => Promise<never>>()
    login.mockRejectedValueOnce(new AuthError('rate_limited', 429, 840))
    login.mockRejectedValueOnce(new AuthError('rate_limited', 429))
    session.configure(fakeClient({ login }))
    renderApp('/sign-in')
    const f = signInForm()
    fill(f.email, 'person@example.test')
    fill(f.password, 'x')
    fireEvent.click(f.submit)
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.rate_limited.wait', { wait: '14 minutes' }))
    expect(screen.getByRole('alert')).not.toHaveTextContent('429')
    expect(f.email).toHaveValue('person@example.test')
    fill(screen.getByLabelText('Password'), 'y')
    fireEvent.click(signInForm().submit)
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(t('auth.error.rate_limited')))
    expect(screen.getByRole('alert')).not.toHaveTextContent('14')
  })

  it('every other failure also gets one of our lines (no service, rate limit, the sign-in service down)', async () => {
    const login = vi.fn<(e: string, p: string) => Promise<never>>()
    login.mockRejectedValueOnce(new AuthError('network', 0))
    login.mockRejectedValueOnce(new AuthError('rate_limited', 429))
    login.mockRejectedValueOnce(new AuthError('auth_unavailable', 503))
    session.configure(fakeClient({ login }))
    renderApp('/sign-in')
    const f = signInForm()
    fill(f.email, 'a@b.test')
    fill(f.password, 'x')
    fireEvent.click(f.submit)
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.network'))
    fill(screen.getByLabelText('Password'), 'y')
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(t('auth.error.rate_limited')))
    fill(screen.getByLabelText('Password'), 'z')
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(t('auth.error.auth_unavailable')))
  })

  it('asks for both fields before it asks the platform', () => {
    const client = fakeClient()
    session.configure(client)
    renderApp('/sign-in')
    fireEvent.click(signInForm().submit)
    expect(screen.getByRole('alert')).toHaveTextContent('Enter your email address and your password.')
    expect(client.login).not.toHaveBeenCalled()
  })

  it('has no sign-up page and no link to one', () => {
    renderApp('/sign-in')
    for (const link of screen.queryAllByRole('link')) {
      expect(link.textContent ?? '').not.toMatch(/sign.?up|register|create (an )?account|get started/i)
    }
    expect(routes.every((r) => !/sign-?up|register|join/i.test(r.path))).toBe(true)
    expect(screen.getByRole('link', { name: 'Forgot your password?' })).toHaveAttribute('href', '/forgot-password')
  })
})

describe('signing out', () => {
  it('goes to the sign-in page with nothing of the user left, and the back button cannot bring the page back', async () => {
    const client = await signInForTest()
    renderApp('/__test/secret')
    expect(secretMounts).toBe(1)
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/sign-in')
    expect(session.getAccessToken()).toBeNull()
    expect(screen.queryByText('Secret page')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sign out' })).not.toBeInTheDocument()
    expect(client.logout).toHaveBeenCalledTimes(1)

    // the back button: the address of the protected page comes back, the guard answers again
    act(() => {
      window.history.pushState(null, '', '/__test/secret')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    expect(window.location.pathname).toBe('/sign-in')
    expect(secretMounts).toBe(1) // not mounted a second time
    expect(screen.queryByText('Secret page')).not.toBeInTheDocument()
  })

  it('the sign out goes through the real client as POST /session/logout with the CSRF header, after the memory is clear', async () => {
    const fn = mockApi({ 'POST /session/refresh': sessionBody(), 'POST /session/logout': 204, 'GET /v1/me': { email: 'person@example.test' } })
    window.history.replaceState(null, '', '/__test/secret')
    render(<App />)
    await screen.findByRole('heading', { level: 1, name: 'Secret page' })
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(session.getAccessToken()).toBeNull()
    await waitFor(() => expect(fn.mock.calls.some(([input]) => input === '/session/logout')).toBe(true))
    const logout = fn.mock.calls.find(([input]) => input === '/session/logout')!
    expect(logout[1]!.method).toBe('POST')
    expect((logout[1]!.headers as Record<string, string>)['X-Platform-Csrf']).toBe('1')
    expect(screen.queryByText('Secret page')).not.toBeInTheDocument()
  })

  it('a page restored from the back-forward cache shows the sign-in page and nothing else', async () => {
    await signInForTest()
    renderApp('/__test/secret')
    expect(screen.getByRole('heading', { level: 1, name: 'Secret page' })).toBeInTheDocument()
    const e = new Event('pageshow')
    Object.defineProperty(e, 'persisted', { value: true })
    act(() => {
      window.dispatchEvent(e)
    })
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(screen.queryByText('Secret page')).not.toBeInTheDocument()
    expect(session.getAccessToken()).toBeNull()
  })
})

describe('a session that ends while the user works', () => {
  it('a 401 whose refresh is refused sends the user to the sign-in page, which says why', async () => {
    const client = await signInForTest(fakeClient({ refresh: vi.fn(async () => Promise.reject(new AuthError('no_session', 401))) }))
    mockApi({ 'GET /v1/probe': [401, { error: { code: 'unauthenticated', message: 'x', request_id: 'req_1' } }] })
    renderApp('/__test/probe')
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(screen.getByText('Your session ended. Sign in again to continue.')).toBeInTheDocument()
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(session.getAccessToken()).toBeNull()
    expect(screen.queryByText('Probe page')).not.toBeInTheDocument()
  })

  it('paired control: when the refresh works, the request is made again with the new token and the user stays', async () => {
    const client = await signInForTest()
    const auths: Array<string | undefined> = []
    mockApi({
      'GET /v1/probe': (_url: URL, init: RequestInit) => {
        auths.push((init.headers as Record<string, string>)['Authorization'])
        return auths.length === 1 ? new Response(JSON.stringify({ error: { code: 'unauthenticated', message: 'x', request_id: 'r' } }), { status: 401 }) : { ok: true }
      },
    })
    const before = session.getAccessToken()
    renderApp('/__test/probe')
    await waitFor(() => expect(auths).toHaveLength(2))
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(auths[0]).toBe(`Bearer ${before}`)
    expect(auths[1]).toBe(`Bearer ${session.getAccessToken()}`)
    expect(screen.getByRole('heading', { level: 1, name: 'Probe page' })).toBeInTheDocument()
    expect(session.getSnapshot().status).toBe('signed-in')
  })
})

describe('an invitation link', () => {
  const landing = () => ({ kind: 'session' as const, setup: 'invite' as const, tokens: fakeLinkTokens({ refreshToken: 'invite-refresh' }) })

  function open(kind: 'invite' | 'recovery' = 'invite') {
    const client = fakeClient()
    session.configure(client)
    window.history.replaceState(null, '', '/')
    const l = landing()
    render(<App landing={{ ...l, setup: kind }} />)
    return { client, tokens: l.tokens }
  }

  it('lands on the page that chooses the password, with the rule stated, and the rest of the app closed', async () => {
    open()
    expect(await screen.findByRole('heading', { level: 1, name: 'Welcome. Choose your password' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/accept-invite')
    expect(screen.getByLabelText('New password')).toHaveAccessibleDescription(/Use 12 to 72 characters/)
    expect(session.getSnapshot().status).toBe('password-required')
    // every protected address leads back here
    act(() => navigateTo('/__test/secret'))
    expect(window.location.pathname).toBe('/accept-invite')
    expect(secretMounts).toBe(0)
  })

  it('a reset link says "Choose a new password" instead', async () => {
    open('recovery')
    expect(await screen.findByRole('heading', { level: 1, name: 'Choose a new password' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/reset-password')
  })

  it('refuses a short password and a mismatch without asking the platform, with the rule in the message', async () => {
    const { client } = open()
    await screen.findByRole('heading', { level: 1, name: 'Welcome. Choose your password' })
    fill(screen.getByLabelText('New password'), 'short')
    fill(screen.getByLabelText('Confirm the new password'), 'short')
    fireEvent.click(screen.getByRole('button', { name: 'Save the password and continue' }))
    expect(screen.getByRole('alert')).toHaveTextContent('The password needs at least 12 characters.')
    fill(screen.getByLabelText('New password'), 'a long enough passphrase')
    fill(screen.getByLabelText('Confirm the new password'), 'a different passphrase')
    fireEvent.click(screen.getByRole('button', { name: 'Save the password and continue' }))
    expect(screen.getByRole('alert')).toHaveTextContent('The two passwords do not match.')
    expect(client.setPassword).not.toHaveBeenCalled()
  })

  it('sets the password with the tokens of the link, once, then opens the app (no call to the sign-in service from the page)', async () => {
    const { client, tokens } = open()
    await screen.findByRole('heading', { level: 1, name: 'Welcome. Choose your password' })
    fill(screen.getByLabelText('New password'), 'a long enough passphrase')
    fill(screen.getByLabelText('Confirm the new password'), 'a long enough passphrase')
    fireEvent.click(screen.getByRole('button', { name: 'Save the password and continue' }))
    await waitFor(() => expect(session.getSnapshot().status).toBe('signed-in'))
    expect(client.setPassword).toHaveBeenCalledTimes(1)
    expect(client.setPassword).toHaveBeenCalledWith(tokens, 'a long enough passphrase')
    await waitFor(() => expect(window.location.pathname).toBe('/'))
  })

  it('goes through the real client: POST /session/set-password with the two tokens of the link and the password, and ends signed in', async () => {
    const fn = mockApi({ 'POST /session/refresh': noSession(), 'POST /session/set-password': sessionBody(), 'GET /v1/me': { email: 'person@example.test' } })
    window.history.replaceState(null, '', '/')
    const l = landing()
    render(<App landing={l} />)
    await screen.findByRole('heading', { level: 1, name: 'Welcome. Choose your password' })
    fill(screen.getByLabelText('New password'), 'a long enough passphrase')
    fill(screen.getByLabelText('Confirm the new password'), 'a long enough passphrase')
    fireEvent.click(screen.getByRole('button', { name: 'Save the password and continue' }))
    expect(await screen.findByText('Signed in as person@example.test')).toBeInTheDocument()
    const post = fn.mock.calls.find(([input]) => input === '/session/set-password')!
    expect(JSON.parse(String(post[1]!.body))).toEqual({ access_token: l.tokens.accessToken, refresh_token: 'invite-refresh', password: 'a long enough passphrase' })
    expect(fn.mock.calls.filter(([input]) => input === '/session/set-password')).toHaveLength(1)
  })

  it('a refusal by the platform (too weak) is shown as our line, and the user can try again', async () => {
    const { client } = open()
    vi.mocked(client.setPassword).mockRejectedValueOnce(new AuthError('weak_password', 400))
    await screen.findByRole('heading', { level: 1, name: 'Welcome. Choose your password' })
    fill(screen.getByLabelText('New password'), 'aaaaaaaaaaaaaaaa')
    fill(screen.getByLabelText('Confirm the new password'), 'aaaaaaaaaaaaaaaa')
    fireEvent.click(screen.getByRole('button', { name: 'Save the password and continue' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.weak_password'))
    expect(session.getSnapshot().status).toBe('password-required')
    expect(screen.getByRole('button', { name: 'Save the password and continue' })).not.toHaveAttribute('aria-busy')
  })

  it('a link that has died by the time the password is sent goes to sign in with the notice about a link', async () => {
    const { client } = open()
    vi.mocked(client.setPassword).mockRejectedValueOnce(new AuthError('link_invalid', 400))
    await screen.findByRole('heading', { level: 1, name: 'Welcome. Choose your password' })
    fill(screen.getByLabelText('New password'), 'a long enough passphrase')
    fill(screen.getByLabelText('Confirm the new password'), 'a long enough passphrase')
    fireEvent.click(screen.getByRole('button', { name: 'Save the password and continue' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(screen.getByText(/That link has expired or was already used./)).toBeInTheDocument()
    expect(screen.queryByText('Your session ended. Sign in again to continue.')).not.toBeInTheDocument()
  })

  it('a link that did not give a session (expired, used) goes to sign in with the notice', async () => {
    session.configure(fakeClient())
    window.history.replaceState(null, '', '/')
    render(<App landing={{ kind: 'error' }} />)
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
    expect(screen.getByText(/That link has expired or was already used./)).toBeInTheDocument()
  })

  it('paired control: opening the invite page with no link at all (a reload) goes to sign in with the same notice', () => {
    renderApp('/accept-invite')
    expect(window.location.pathname).toBe('/sign-in')
    expect(screen.getByText(/That link has expired or was already used./)).toBeInTheDocument()
  })
})

function navigateTo(path: string) {
  window.history.pushState(null, '', path)
  window.dispatchEvent(new PopStateEvent('popstate'))
}

describe('forgot password', () => {
  it('says the same thing for any address, and asks the platform', async () => {
    const client = fakeClient()
    session.configure(client)
    const said: string[] = []
    for (const address of ['real@example.test', 'nobody@example.test']) {
      const { unmount } = renderApp('/forgot-password')
      fill(screen.getByLabelText('Email address'), address)
      fireEvent.click(screen.getByRole('button', { name: 'Send the reset link' }))
      const sent = await screen.findByText(t('auth.forgot.sent'))
      said.push(sent.textContent ?? '')
      expect(screen.queryByLabelText('Email address')).not.toBeInTheDocument() // the form is replaced by the confirmation
      unmount()
    }
    expect(said[0]).toBe(said[1])
    expect(said[0]).not.toContain('@')
    expect(client.forgot).toHaveBeenCalledWith('real@example.test')
    expect(client.forgot).toHaveBeenCalledWith('nobody@example.test')
  })

  it('goes through the real client: POST /session/forgot with the address and nothing else', async () => {
    const fn = mockApi({ 'POST /session/forgot': 202 })
    session.configure(null)
    window.history.replaceState(null, '', '/forgot-password')
    render(<App boot={async () => 'signed-out'} />)
    fill(await screen.findByLabelText('Email address'), 'real@example.test')
    fireEvent.click(screen.getByRole('button', { name: 'Send the reset link' }))
    expect(await screen.findByText(t('auth.forgot.sent'))).toBeInTheDocument()
    const post = fn.mock.calls.find(([input]) => input === '/session/forgot')!
    expect(JSON.parse(String(post[1]!.body))).toEqual({ email: 'real@example.test' })
  })

  it('paired control: a request that could not be made is reported, and is NOT the confirmation', async () => {
    session.configure(fakeClient({ forgot: vi.fn(async () => Promise.reject(new AuthError('network', 0))) }))
    renderApp('/forgot-password')
    fill(screen.getByLabelText('Email address'), 'a@b.test')
    fireEvent.click(screen.getByRole('button', { name: 'Send the reset link' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.network'))
    expect(screen.queryByText(t('auth.forgot.sent'))).not.toBeInTheDocument()
  })

  it('asks for an address first', () => {
    const client = fakeClient()
    session.configure(client)
    renderApp('/forgot-password')
    fireEvent.click(screen.getByRole('button', { name: 'Send the reset link' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Enter the email address of your account.')
    expect(client.forgot).not.toHaveBeenCalled()
  })
})

describe('the frame around the pages', () => {
  it('the first stop for the keyboard is the skip link, and it moves focus to the page', () => {
    renderApp('/sign-in')
    const skip = screen.getByRole('link', { name: 'Skip to the main content' })
    expect(skip).toHaveAttribute('href', '#main')
    fireEvent.click(skip)
    expect(document.getElementById('main')).toHaveFocus()
    expect(window.location.hash).toBe('')
  })

  it('every page has exactly one h1', async () => {
    for (const path of ['/sign-in', '/forgot-password', '/no/such/page']) {
      const { unmount } = renderApp(path)
      expect(screen.getAllByRole('heading', { level: 1 }), path).toHaveLength(1)
      unmount()
    }
  })
})
