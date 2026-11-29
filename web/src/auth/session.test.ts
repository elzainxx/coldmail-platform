import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AuthError, type Grant, type SessionClient } from './sessionClient.ts'
import { createSession, jwtExpiryMs, type Session } from './session.ts'
import { fakeClient, fakeGrant, fakeJwt, fakeLinkTokens } from '../test/helpers.tsx'

const START = new Date('2026-12-01T10:00:00Z')
const nowSeconds = () => Math.floor(Date.now() / 1000)

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(START)
})
afterEach(() => {
  vi.useRealTimers()
})

let counter = 0
/** A grant that expires in `seconds`; the token differs every time (the clock is frozen here, so the counter is what tells two of them apart). */
function grantExpiringIn(seconds: number, overrides: Partial<Grant> = {}): Grant {
  return { accessToken: fakeJwt(nowSeconds() + seconds, { n: ++counter }), expiresIn: seconds, aal: 'aal1', factors: [], ...overrides }
}

async function signedIn(expiresInSeconds = 600, overrides: Partial<SessionClient> = {}) {
  const client = fakeClient({ login: vi.fn(async () => grantExpiringIn(expiresInSeconds)), ...overrides })
  const session = createSession({ client })
  await session.signIn('a@b.test', 'pw')
  return { session, client }
}

const SIGNED_OUT = { status: 'signed-out', setupKind: null, endedBecause: null, aal: null, factors: [] }

describe('jwtExpiryMs', () => {
  it('reads exp (seconds) as milliseconds, and is null for anything that is not a readable JWT', () => {
    expect(jwtExpiryMs(fakeJwt(1_800_000_000))).toBe(1_800_000_000_000)
    expect(jwtExpiryMs('not-a-jwt')).toBeNull()
    expect(jwtExpiryMs('a.b.c')).toBeNull()
    expect(jwtExpiryMs(`x.${btoa('{"exp":"soon"}')}.y`)).toBeNull()
  })
})

describe('the first question (boot)', () => {
  it('asks POST /session/refresh once, with nothing in the call (the cookie is the credential), and a 200 is signed in with what the user has proven', async () => {
    const factors = [{ id: 'f1', type: 'totp', status: 'verified' }]
    const client = fakeClient({ refresh: vi.fn(async () => fakeGrant({ aal: 'aal2', factors })) })
    const session = createSession({ client })
    expect(session.isBooted()).toBe(false)
    expect(await session.boot()).toBe('signed-in')
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(client.refresh).toHaveBeenCalledWith()
    expect(session.isBooted()).toBe(true)
    expect(session.getSnapshot()).toEqual({ status: 'signed-in', setupKind: null, endedBecause: null, aal: 'aal2', factors })
    expect(session.getAccessToken()).toMatch(/^ey/)
  })

  it('paired control: "nobody is signed in" (no_session) is signed out and booted, and holds no token', async () => {
    const client = fakeClient({ refresh: vi.fn(async () => Promise.reject(new AuthError('no_session', 401))) })
    const session = createSession({ client })
    expect(await session.boot()).toBe('signed-out')
    expect(session.isBooted()).toBe(true)
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
    expect(session.getAccessToken()).toBeNull()
  })

  it.each(['network', 'auth_unavailable', 'rate_limited', 'csrf_refused', 'unknown'] as const)(
    'an answer that did not come (%s) is "unavailable", NOT signed out: the question is still open and can be asked again',
    async (kind) => {
      const refresh = vi.fn<SessionClient['refresh']>()
      refresh.mockRejectedValueOnce(new AuthError(kind, kind === 'network' ? 0 : 503))
      refresh.mockResolvedValueOnce(fakeGrant())
      const session = createSession({ client: fakeClient({ refresh }) })
      expect(await session.boot()).toBe('unavailable')
      expect(session.isBooted()).toBe(false)
      expect(session.getSnapshot().status).toBe('signed-out') // nothing is held, but the app does not say so: it shows its own screen
      expect(await session.boot()).toBe('signed-in') // the retry asks again
      expect(refresh).toHaveBeenCalledTimes(2)
    },
  )

  it('two callers at once share one call (a second one would rotate the cookie twice)', async () => {
    const client = fakeClient()
    const session = createSession({ client })
    const [a, b] = await Promise.all([session.boot(), session.boot()])
    expect(a).toBe('signed-in')
    expect(b).toBe('signed-in')
    expect(client.refresh).toHaveBeenCalledTimes(1)
  })

  it('plans the next silent refresh from the token it got', async () => {
    const client = fakeClient({ refresh: vi.fn(async () => grantExpiringIn(600)) })
    const session = createSession({ client })
    await session.boot()
    expect(client.refresh).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(540_000)
    expect(client.refresh).toHaveBeenCalledTimes(2)
  })
})

describe('signing in', () => {
  it('holds the access token in memory and says signed in; the access token is readable, nothing else', async () => {
    const { session, client } = await signedIn()
    expect(session.getSnapshot()).toEqual({ status: 'signed-in', setupKind: null, endedBecause: null, aal: 'aal1', factors: [] })
    expect(session.getAccessToken()).toMatch(/^ey/)
    expect(client.login).toHaveBeenCalledWith('a@b.test', 'pw')
    expect(Object.keys(session).sort()).not.toContain('getRefreshToken') // the refresh token is the cookie: this page has no reader for it
    expect(session.isBooted()).toBe(true)
  })

  it('a refused sign in leaves nobody signed in and rethrows the error', async () => {
    const session = createSession({ client: fakeClient({ login: vi.fn(async () => Promise.reject(new AuthError('invalid_credentials', 401))) }) })
    await expect(session.signIn('a@b.test', 'bad')).rejects.toMatchObject({ kind: 'invalid_credentials' })
    expect(session.getSnapshot().status).toBe('signed-out')
    expect(session.getAccessToken()).toBeNull()
  })

  it('a request that could not be made is "network", not a crash, and signs nobody in', async () => {
    const session = createSession({ client: fakeClient({ login: vi.fn(async () => Promise.reject(new AuthError('network', 0))) }) })
    await expect(session.signIn('a@b.test', 'x')).rejects.toMatchObject({ kind: 'network' })
    expect(session.getSnapshot().status).toBe('signed-out')
  })

  it('tells its subscribers about each change, and stops telling those who left', async () => {
    const session = createSession({ client: fakeClient() })
    const l = vi.fn()
    const off = session.subscribe(l)
    await session.signIn('a@b.test', 'pw')
    expect(l).toHaveBeenCalledTimes(1)
    off()
    session.clear()
    expect(l).toHaveBeenCalledTimes(1)
  })

  it('paired control: a change of what the user has proven (aal) alone is a change the subscribers hear about', async () => {
    const { session } = await signedIn()
    const l = vi.fn()
    session.subscribe(l)
    await session.verifyMfa('f1', '123456')
    expect(l).toHaveBeenCalledTimes(1)
    expect(session.getSnapshot().aal).toBe('aal2')
  })
})

describe('the silent refresh', () => {
  it('runs a minute before the token expires, and not before, asking the platform with nothing in the call', async () => {
    const { session, client } = await signedIn(600)
    await vi.advanceTimersByTimeAsync(538_000) // 9 minutes 58 seconds: 2 s short of "a minute before"
    expect(client.refresh).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(2_000)
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(client.refresh).toHaveBeenCalledWith() // the refresh token is the cookie: it is not an argument
    expect(session.getSnapshot().status).toBe('signed-in')
  })

  it('takes the new token and plans the next refresh from it', async () => {
    const { session, client } = await signedIn(600, { refresh: vi.fn(async () => grantExpiringIn(600)) })
    const first = session.getAccessToken()
    await vi.advanceTimersByTimeAsync(540_000)
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(session.getAccessToken()).not.toBe(first)
    await vi.advanceTimersByTimeAsync(540_000)
    expect(client.refresh).toHaveBeenCalledTimes(2)
  })

  it('keeps what the user has proven across a refresh (an aal2 session stays aal2 with its factors)', async () => {
    const factors = [{ id: 'f1', type: 'totp', status: 'verified' }]
    const { session } = await signedIn(600, { refresh: vi.fn(async () => grantExpiringIn(600, { aal: 'aal2', factors })) })
    expect(session.getSnapshot().aal).toBe('aal1')
    expect(await session.refresh()).toBe('refreshed')
    expect(session.getSnapshot()).toMatchObject({ status: 'signed-in', aal: 'aal2', factors })
  })

  it('uses expires_in when the access token carries no readable exp', async () => {
    const client = fakeClient({ login: vi.fn(async () => ({ accessToken: 'opaque', expiresIn: 300, aal: 'aal1' as const, factors: [] })) })
    const session = createSession({ client })
    await session.signIn('a@b.test', 'pw')
    await vi.advanceTimersByTimeAsync(239_000)
    expect(client.refresh).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1_000)
    expect(client.refresh).toHaveBeenCalledTimes(1)
  })

  it('a token that is already inside the last minute is refreshed at once', async () => {
    const { client } = await signedIn(30)
    await vi.advanceTimersByTimeAsync(0)
    expect(client.refresh).toHaveBeenCalledTimes(1)
  })

  it('two refreshes at once are one request (the platform rotates the cookie: a second use of the old one would end the session)', async () => {
    const { session, client } = await signedIn()
    const [a, b] = await Promise.all([session.refresh(), session.refresh()])
    expect(a).toBe('refreshed')
    expect(b).toBe('refreshed')
    expect(client.refresh).toHaveBeenCalledTimes(1)
  })

  it('a refresh the platform refuses (no_session) signs the user out, says why, and tells the API client to drop what is in flight', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.refresh).mockRejectedValueOnce(new AuthError('no_session', 401))
    const cleared = vi.fn()
    session.onCleared(cleared)
    expect(await session.refresh()).toBe('rejected')
    expect(session.getSnapshot()).toEqual({ ...SIGNED_OUT, endedBecause: 'expired' })
    expect(session.getAccessToken()).toBeNull()
    expect(cleared).toHaveBeenCalledTimes(1)
    expect(client.logout).not.toHaveBeenCalled() // the platform already cleared the cookie when it refused
  })

  it.each(['network', 'auth_unavailable', 'rate_limited', 'csrf_refused'] as const)(
    'paired control: a refresh that could not be MADE (%s) keeps the session and tries again in a moment',
    async (kind) => {
      const { session, client } = await signedIn(600)
      vi.mocked(client.refresh).mockRejectedValueOnce(new AuthError(kind, kind === 'network' ? 0 : 503))
      expect(await session.refresh()).toBe('unreachable')
      expect(session.getSnapshot().status).toBe('signed-in')
      expect(session.getAccessToken()).not.toBeNull()
      await vi.advanceTimersByTimeAsync(15_000)
      expect(client.refresh).toHaveBeenCalledTimes(2) // the retry
      expect(session.getSnapshot().status).toBe('signed-in')
    },
  )

  it('a refusal of any other kind ends the session too (it is not a reason to keep a token the platform will not renew)', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.refresh).mockRejectedValueOnce(new AuthError('unknown', 400))
    expect(await session.refresh()).toBe('rejected')
    expect(session.getSnapshot().status).toBe('signed-out')
  })

  it('a refresh with nobody signed in is "rejected" and calls nothing', async () => {
    const client = fakeClient()
    const session = createSession({ client })
    expect(await session.refresh()).toBe('rejected')
    expect(client.refresh).not.toHaveBeenCalled()
  })

  it('an answer that arrives after the user signed out belongs to nobody', async () => {
    let release: (g: Grant) => void = () => {}
    const { session } = await signedIn(600, { refresh: vi.fn(() => new Promise<Grant>((resolve) => (release = resolve))) })
    const pending = session.refresh()
    await session.signOut()
    release(grantExpiringIn(600))
    expect(await pending).toBe('rejected')
    expect(session.getAccessToken()).toBeNull()
    expect(session.getSnapshot().status).toBe('signed-out')
  })
})

describe('signing out', () => {
  it('clears everything FIRST, and only then tells the platform (POST /session/logout, the cookie is the credential)', async () => {
    const { session, client } = await signedIn()
    const tokenBefore = session.getAccessToken()
    let tokenWhenPlatformWasTold: string | null | undefined
    vi.mocked(client.logout).mockImplementation(async () => {
      tokenWhenPlatformWasTold = session.getAccessToken()
    })
    const done = session.signOut()
    expect(session.getSnapshot().status).toBe('signed-out') // before the platform has answered
    expect(session.getAccessToken()).toBeNull()
    await done
    expect(client.logout).toHaveBeenCalledTimes(1)
    // Phase 8: the access token the page held goes WITH the request (an argument, read before the wipe), so the platform ends an administrator's own record of the session first;
    // the page's memory was clear all the same when the request was made
    expect(client.logout).toHaveBeenCalledWith(tokenBefore)
    expect(tokenWhenPlatformWasTold).toBeNull()
  })

  it('paired control: a sign out of nobody asks nothing, and the retry carries the same token as the first ask', async () => {
    const idleClient = fakeClient()
    await createSession({ client: idleClient }).signOut()
    expect(idleClient.logout).not.toHaveBeenCalled()
    const { session, client } = await signedIn()
    const tokenBefore = session.getAccessToken()
    vi.mocked(client.logout).mockRejectedValueOnce(new AuthError('network', 0))
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(1000)
    await done
    expect(vi.mocked(client.logout).mock.calls).toEqual([[tokenBefore], [tokenBefore]])
  })

  it('stops the refresh timer (no request after a sign out)', async () => {
    const { session, client } = await signedIn(600)
    await session.signOut()
    await vi.advanceTimersByTimeAsync(3_600_000)
    expect(client.refresh).not.toHaveBeenCalled()
  })

  it('works even if the platform cannot be told: it resolves (it never rejects), the memory is clear, and the retry a moment later is what settles it', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.logout).mockRejectedValueOnce(new AuthError('network', 0))
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(1_000)
    await expect(done).resolves.toBeUndefined()
    expect(client.logout).toHaveBeenCalledTimes(2)
    expect(session.getSnapshot().status).toBe('signed-out')
    expect(session.getAccessToken()).toBeNull()
  })

  it('remembers why when the cause is an expired session, and forgets it on a plain sign out', async () => {
    const a = await signedIn()
    await a.session.signOut({ because: 'expired' })
    expect(a.session.getSnapshot().endedBecause).toBe('expired')
    const b = await signedIn()
    await b.session.signOut()
    expect(b.session.getSnapshot().endedBecause).toBeNull()
  })

  it('clear() wipes without telling the platform (the page came back from the back-forward cache)', async () => {
    const { session, client } = await signedIn()
    session.clear()
    expect(session.getAccessToken()).toBeNull()
    expect(session.getSnapshot().status).toBe('signed-out')
    expect(client.logout).not.toHaveBeenCalled()
  })

  it('paired control: signing out when nobody is signed in tells nobody', async () => {
    const client = fakeClient()
    await createSession({ client }).signOut()
    expect(client.logout).not.toHaveBeenCalled()
  })
})

describe("a sign out the platform never confirmed (the cookie is cleared by the platform's answer and by nothing else)", () => {
  const UNCONFIRMED = { ...SIGNED_OUT, endedBecause: 'signout_unconfirmed' }
  const dropped = () => new AuthError('network', 0)

  it('a confirmed logout (204) says nothing: the platform was asked once and there is no notice', async () => {
    const { session, client } = await signedIn()
    await session.signOut()
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(client.logout).toHaveBeenCalledTimes(1) // and not asked again later
  })

  it('a request that never got there is asked ONCE more after a short delay; the retry 204 confirms it, and the memory was clear the whole time', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.logout).mockRejectedValueOnce(dropped())
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(0)
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(session.getAccessToken()).toBeNull()
    expect(session.getSnapshot()).toEqual(SIGNED_OUT) // not "unconfirmed" yet: the retry is still to come
    await vi.advanceTimersByTimeAsync(999)
    expect(client.logout).toHaveBeenCalledTimes(1) // the delay has not elapsed
    await vi.advanceTimersByTimeAsync(1)
    await done
    expect(client.logout).toHaveBeenCalledTimes(2)
    expect(client.logout).toHaveBeenLastCalledWith(expect.any(String))
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
    expect(session.getAccessToken()).toBeNull()
  })

  it.each([
    ['network', 0],
    ['auth_unavailable', 503],
    ['auth_unavailable', 502],
    ['rate_limited', 429],
  ] as const)('two failures in a row (%s, %i): the snapshot says the sign out was not confirmed, and the platform was asked exactly twice', async (kind, status) => {
    const { session, client } = await signedIn()
    vi.mocked(client.logout).mockRejectedValue(new AuthError(kind, status))
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(5_000)
    await done
    expect(client.logout).toHaveBeenCalledTimes(2)
    expect(session.getSnapshot()).toEqual(UNCONFIRMED)
    expect(session.getAccessToken()).toBeNull() // no token stays whatever the platform said
    await vi.advanceTimersByTimeAsync(60_000)
    expect(client.logout).toHaveBeenCalledTimes(2) // it does not keep trying behind the user's back
    expect(client.refresh).not.toHaveBeenCalled()
  })

  it('a 401 no_session is a confirmed sign out too (there is no session to end): no retry and no notice', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.logout).mockRejectedValue(new AuthError('no_session', 401))
    await session.signOut()
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
  })

  it.each([
    ['csrf_refused', 403],
    ['unknown', 400],
  ] as const)('paired control: an answer that says the platform did NOT do it (%s, %i) is not confirmed, and is not retried (the same request would be refused again)', async (kind, status) => {
    const { session, client } = await signedIn()
    vi.mocked(client.logout).mockRejectedValue(new AuthError(kind, status))
    await session.signOut()
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(session.getSnapshot()).toEqual(UNCONFIRMED)
  })

  it('a first answer that is a 5xx and a retry that is refused for good ends unconfirmed too', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.logout).mockRejectedValueOnce(new AuthError('auth_unavailable', 503)).mockRejectedValueOnce(new AuthError('csrf_refused', 403))
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(1_000)
    await done
    expect(client.logout).toHaveBeenCalledTimes(2)
    expect(session.getSnapshot()).toEqual(UNCONFIRMED)
  })

  it('the delay is the option value', async () => {
    const client = fakeClient({ login: vi.fn(async () => grantExpiringIn(600)), logout: vi.fn().mockRejectedValueOnce(dropped()).mockResolvedValue(undefined) })
    const session = createSession({ client, signOutRetryMs: 5_000 })
    await session.signIn('a@b.test', 'pw')
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(4_999)
    expect(client.logout).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    await done
    expect(client.logout).toHaveBeenCalledTimes(2)
  })

  it('if somebody signs in during the wait the retry is NOT made (the cookie is theirs now) and nothing is said', async () => {
    const { session, client } = await signedIn(600, { login: vi.fn(async () => grantExpiringIn(600)) })
    vi.mocked(client.logout).mockRejectedValue(dropped())
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(0)
    await session.signIn('b@c.test', 'pw')
    await vi.advanceTimersByTimeAsync(5_000)
    await done
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(session.getSnapshot().status).toBe('signed-in')
    expect(session.getSnapshot().endedBecause).toBeNull()
    expect(session.getAccessToken()).not.toBeNull()
  })

  it('signing in removes the notice', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.logout).mockRejectedValue(dropped())
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(5_000)
    await done
    expect(session.getSnapshot()).toEqual(UNCONFIRMED)
    await session.signIn('a@b.test', 'pw')
    expect(session.getSnapshot().endedBecause).toBeNull()
  })

  it('the expired path: a confirmed logout keeps the "expired" notice; one that is not confirmed says the truer thing', async () => {
    const a = await signedIn()
    await a.session.signOut({ because: 'expired' })
    expect(a.session.getSnapshot()).toEqual({ ...SIGNED_OUT, endedBecause: 'expired' })
    const b = await signedIn()
    vi.mocked(b.client.logout).mockRejectedValue(dropped())
    const done = b.session.signOut({ because: 'expired' })
    await vi.advanceTimersByTimeAsync(5_000)
    await done
    expect(b.session.getSnapshot()).toEqual(UNCONFIRMED)
  })

  it('a refusal of the refresh (the platform already cleared the cookie) tells nobody and shows the expired notice, as before', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.refresh).mockRejectedValueOnce(new AuthError('no_session', 401))
    await session.refresh()
    expect(session.getSnapshot()).toEqual({ ...SIGNED_OUT, endedBecause: 'expired' })
    expect(client.logout).not.toHaveBeenCalled()
  })

  it('nobody signed in: signing out tells nobody and shows nothing (paired control)', async () => {
    const client = fakeClient({ logout: vi.fn().mockRejectedValue(dropped()) })
    const session = createSession({ client })
    await session.signOut()
    expect(client.logout).not.toHaveBeenCalled()
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
  })

  it('the page that comes back from the back-forward cache (clear) keeps the notice: the cookie may still be there; any other wipe is as it was', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.logout).mockRejectedValue(dropped())
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(5_000)
    await done
    session.clear()
    expect(session.getSnapshot()).toEqual(UNCONFIRMED)
    expect(session.getAccessToken()).toBeNull()
    // the control: with nothing unconfirmed, clear() wipes everything including an "expired" notice, exactly as before
    const b = await signedIn()
    await b.session.signOut({ because: 'expired' })
    b.session.clear()
    expect(b.session.getSnapshot()).toEqual(SIGNED_OUT)
  })

  it('nothing is remembered across a reload: a new session starts with no notice, and the cookie, if it is still there, signs the user in again (that is the feature)', async () => {
    const first = await signedIn()
    vi.mocked(first.client.logout).mockRejectedValue(dropped())
    const done = first.session.signOut()
    await vi.advanceTimersByTimeAsync(5_000)
    await done
    expect(first.session.getSnapshot()).toEqual(UNCONFIRMED)
    const reloaded = createSession({ client: fakeClient({ refresh: vi.fn(async () => grantExpiringIn(600)) }) })
    expect(reloaded.getSnapshot()).toEqual(SIGNED_OUT)
    expect(await reloaded.boot()).toBe('signed-in')
  })
})

describe('"Sign out again"', () => {
  async function unconfirmed(overrides: Partial<SessionClient> = {}) {
    const { session, client } = await signedIn(600, overrides)
    vi.mocked(client.logout).mockRejectedValue(new AuthError('network', 0))
    const done = session.signOut()
    await vi.advanceTimersByTimeAsync(5_000)
    await done
    expect(session.getSnapshot().endedBecause).toBe('signout_unconfirmed')
    vi.mocked(client.logout).mockReset()
    return { session, client }
  }

  it('asks POST /session/logout again (the cookie alone authenticates it: no argument, no token), and a 204 removes the notice', async () => {
    const { session, client } = await unconfirmed()
    vi.mocked(client.logout).mockResolvedValueOnce(undefined)
    expect(await session.signOutAgain()).toBe(true)
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(client.logout).toHaveBeenCalledWith()
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
    expect(session.getAccessToken()).toBeNull()
  })

  it('a 401 no_session removes the notice too (there is no session)', async () => {
    const { session, client } = await unconfirmed()
    vi.mocked(client.logout).mockRejectedValueOnce(new AuthError('no_session', 401))
    expect(await session.signOutAgain()).toBe(true)
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
  })

  it('a request that does not get there keeps the notice and answers false; a later success removes it', async () => {
    const { session, client } = await unconfirmed()
    vi.mocked(client.logout).mockRejectedValueOnce(new AuthError('network', 0)).mockRejectedValueOnce(new AuthError('auth_unavailable', 503)).mockResolvedValueOnce(undefined)
    expect(await session.signOutAgain()).toBe(false)
    expect(session.getSnapshot().endedBecause).toBe('signout_unconfirmed')
    expect(await session.signOutAgain()).toBe(false)
    expect(session.getSnapshot().endedBecause).toBe('signout_unconfirmed')
    expect(client.logout).toHaveBeenCalledTimes(2) // one ask per click: no hidden retry
    expect(await session.signOutAgain()).toBe(true)
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
  })

  it('a refusal (csrf_refused) is not a confirmation', async () => {
    const { session, client } = await unconfirmed()
    vi.mocked(client.logout).mockRejectedValueOnce(new AuthError('csrf_refused', 403))
    expect(await session.signOutAgain()).toBe(false)
    expect(session.getSnapshot().endedBecause).toBe('signout_unconfirmed')
  })

  it('with nothing unconfirmed it asks nobody (paired control: the button exists only while the notice does)', async () => {
    const { session, client } = await signedIn()
    await session.signOut()
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(await session.signOutAgain()).toBe(true)
    expect(client.logout).toHaveBeenCalledTimes(1)
  })

  it('if somebody signed in while the ask was out, the answer does not touch their session', async () => {
    const { session, client } = await unconfirmed({ login: vi.fn(async () => grantExpiringIn(600)) })
    let answer: () => void = () => {}
    vi.mocked(client.logout).mockImplementationOnce(() => new Promise<void>((resolve) => (answer = resolve)))
    const pending = session.signOutAgain()
    await session.signIn('b@c.test', 'pw')
    answer()
    await pending
    expect(session.getSnapshot().status).toBe('signed-in')
    expect(session.getAccessToken()).not.toBeNull()
  })
})

describe('the session of an invitation or reset link', () => {
  function adopted(kind: 'invite' | 'recovery' = 'invite'): { session: Session; client: SessionClient; link: ReturnType<typeof fakeLinkTokens> } {
    const client = fakeClient()
    const session = createSession({ client })
    const link = fakeLinkTokens()
    session.adopt(link, kind)
    return { session, client, link }
  }

  it('is "password required", not signed in, until a password is set; the link\'s tokens are NOT a session for the API', () => {
    const { session } = adopted('recovery')
    expect(session.getSnapshot()).toEqual({ status: 'password-required', setupKind: 'recovery', endedBecause: null, aal: null, factors: [] })
    expect(session.getAccessToken()).toBeNull() // the link's token is held only to be posted once, with the new password
  })

  it('setting the password posts the link\'s two tokens and the password once, and the answer is the real session', async () => {
    const { session, client, link } = adopted()
    await session.setPassword('a brand new long password')
    expect(client.setPassword).toHaveBeenCalledTimes(1)
    expect(client.setPassword).toHaveBeenCalledWith(link, 'a brand new long password')
    expect(session.getSnapshot()).toMatchObject({ status: 'signed-in', setupKind: null, endedBecause: null, aal: 'aal1' })
    expect(session.getAccessToken()).toMatch(/^ey/)
    // the link's tokens are gone: a second try has nothing to post
    await expect(session.setPassword('another long password')).rejects.toMatchObject({ kind: 'link_invalid' })
    expect(client.setPassword).toHaveBeenCalledTimes(1)
  })

  it('paired control: a refused password (too weak) leaves the session waiting for another try, with the link\'s tokens kept', async () => {
    const { session, client } = adopted()
    vi.mocked(client.setPassword).mockRejectedValueOnce(new AuthError('weak_password', 400))
    await expect(session.setPassword('short')).rejects.toMatchObject({ kind: 'weak_password' })
    expect(session.getSnapshot().status).toBe('password-required')
    await session.setPassword('a brand new long password')
    expect(client.setPassword).toHaveBeenCalledTimes(2)
    expect(session.getSnapshot().status).toBe('signed-in')
  })

  it('a link that has died ends the wait: signed out, with no "your session ended" (it was a link, not a session)', async () => {
    const { session, client } = adopted()
    vi.mocked(client.setPassword).mockRejectedValueOnce(new AuthError('link_invalid', 400))
    await expect(session.setPassword('a brand new long password')).rejects.toMatchObject({ kind: 'link_invalid' })
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
  })

  it('a password that was set but whose session could not be started (no_session) ends the wait with "your session ended": the user signs in with the new password', async () => {
    const { session, client } = adopted()
    vi.mocked(client.setPassword).mockRejectedValueOnce(new AuthError('no_session', 401))
    await expect(session.setPassword('a brand new long password')).rejects.toMatchObject({ kind: 'no_session' })
    expect(session.getSnapshot()).toEqual({ ...SIGNED_OUT, endedBecause: 'expired' })
    expect(session.getAccessToken()).toBeNull()
  })

  it('a network failure while posting does not end the wait', async () => {
    const { session, client } = adopted()
    vi.mocked(client.setPassword).mockRejectedValueOnce(new AuthError('network', 0))
    await expect(session.setPassword('a brand new long password')).rejects.toMatchObject({ kind: 'network' })
    expect(session.getSnapshot().status).toBe('password-required')
  })

  it('without a link there is nothing to set a password on', async () => {
    const client = fakeClient()
    const session = createSession({ client })
    await expect(session.setPassword('a brand new long password')).rejects.toMatchObject({ kind: 'link_invalid' })
    expect(client.setPassword).not.toHaveBeenCalled()
  })

  it('is not refreshed: there is no cookie session behind a link, so the timer never calls the platform', async () => {
    const { client } = adopted()
    await vi.advanceTimersByTimeAsync(3_600_000)
    expect(client.refresh).not.toHaveBeenCalled()
  })

  it('a link opened while a session was held replaces it: the memory is the link\'s alone', async () => {
    const { session } = await signedIn()
    expect(session.getAccessToken()).not.toBeNull()
    session.adopt(fakeLinkTokens(), 'invite')
    expect(session.getAccessToken()).toBeNull()
    expect(session.getSnapshot().status).toBe('password-required')
  })

  it('can ask for a reset link', async () => {
    const { session, client } = adopted()
    await session.recover('a@b.test')
    expect(client.forgot).toHaveBeenCalledWith('a@b.test')
  })
})

describe('changing the password of a signed-in user', () => {
  it('sends the new password with the access token in memory', async () => {
    const { session, client } = await signedIn()
    const token = session.getAccessToken()
    await session.changePassword('a brand new long password')
    expect(client.changePassword).toHaveBeenCalledWith(token, 'a brand new long password')
  })

  it('a token the platform refuses gets ONE silent refresh and ONE more try with the new token', async () => {
    const { session, client } = await signedIn(600, { refresh: vi.fn(async () => grantExpiringIn(600)) })
    const stale = session.getAccessToken()
    vi.mocked(client.changePassword).mockRejectedValueOnce(new AuthError('no_session', 401))
    await session.changePassword('a brand new long password')
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(client.changePassword).toHaveBeenCalledTimes(2)
    expect(vi.mocked(client.changePassword).mock.calls[0]![0]).toBe(stale)
    expect(vi.mocked(client.changePassword).mock.calls[1]![0]).toBe(session.getAccessToken())
    expect(session.getAccessToken()).not.toBe(stale)
  })

  it('when the refresh is refused the session has ended and the caller hears the refusal', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.changePassword).mockRejectedValueOnce(new AuthError('no_session', 401))
    vi.mocked(client.refresh).mockRejectedValueOnce(new AuthError('no_session', 401))
    await expect(session.changePassword('a brand new long password')).rejects.toMatchObject({ kind: 'no_session' })
    expect(session.getSnapshot()).toEqual({ ...SIGNED_OUT, endedBecause: 'expired' })
  })

  it('when the NEW token is refused too the session ends (and the platform is told)', async () => {
    const { session, client } = await signedIn(600, { refresh: vi.fn(async () => grantExpiringIn(600)) })
    vi.mocked(client.changePassword).mockRejectedValue(new AuthError('no_session', 401))
    await expect(session.changePassword('a brand new long password')).rejects.toMatchObject({ kind: 'no_session' })
    expect(client.changePassword).toHaveBeenCalledTimes(2)
    expect(session.getSnapshot()).toEqual({ ...SIGNED_OUT, endedBecause: 'expired' })
    await vi.advanceTimersByTimeAsync(0)
    expect(client.logout).toHaveBeenCalledTimes(1)
  })

  it('a refresh that could not be made is a network failure, and signs nobody out', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.changePassword).mockRejectedValueOnce(new AuthError('no_session', 401))
    vi.mocked(client.refresh).mockRejectedValueOnce(new AuthError('network', 0))
    await expect(session.changePassword('a brand new long password')).rejects.toMatchObject({ kind: 'network' })
    expect(session.getSnapshot().status).toBe('signed-in')
  })

  it('paired control: any other refusal (a weak password) is rethrown at once, with no refresh', async () => {
    const { session, client } = await signedIn()
    vi.mocked(client.changePassword).mockRejectedValueOnce(new AuthError('weak_password', 400))
    await expect(session.changePassword('short')).rejects.toMatchObject({ kind: 'weak_password' })
    expect(client.refresh).not.toHaveBeenCalled()
    expect(session.getSnapshot().status).toBe('signed-in')
  })

  it('with nobody signed in there is nothing to send', async () => {
    const client = fakeClient()
    await expect(createSession({ client }).changePassword('a brand new long password')).rejects.toMatchObject({ kind: 'no_session' })
    expect(client.changePassword).not.toHaveBeenCalled()
  })
})

describe('the second step (MFA)', () => {
  const VERIFIED = [{ id: 'factor-1', type: 'totp', status: 'verified' }]

  it('enrolling asks the platform with the access token and returns what to show', async () => {
    const { session, client } = await signedIn()
    const token = session.getAccessToken()
    const enrollment = await session.enrollMfa('a'.repeat(32))
    expect(client.mfaEnroll).toHaveBeenCalledWith(token, 'a'.repeat(32))
    expect(enrollment).toMatchObject({ factorId: 'factor-1', secret: expect.any(String) })
  })

  it('me asks the platform with the access token (GET /session/me) and gives what it said, and nothing is kept', async () => {
    const { session, client } = await signedIn()
    const token = session.getAccessToken()
    expect(await session.me()).toEqual({ admin: false, adminMfa: '', adminFactorId: '', aal: 'aal1' })
    expect(client.me).toHaveBeenCalledWith(token)
  })

  it('me with nobody signed in asks nothing', async () => {
    const client = fakeClient()
    const session = createSession({ client })
    await expect(session.me()).rejects.toMatchObject({ kind: 'no_session' })
    expect(client.me).not.toHaveBeenCalled()
  })

  it('a verified code REPLACES the token set in memory: a new access token, aal2, the factors', async () => {
    const { session, client } = await signedIn()
    const before = session.getAccessToken()
    await session.verifyMfa('factor-1', '123456')
    expect(client.mfaVerify).toHaveBeenCalledWith(before, 'factor-1', '123456')
    expect(session.getAccessToken()).not.toBe(before)
    expect(session.getSnapshot()).toMatchObject({ status: 'signed-in', aal: 'aal2', factors: VERIFIED })
  })

  it('paired control: a wrong code changes nothing (same token, still aal1) and the caller hears mfa_invalid_code', async () => {
    const { session, client } = await signedIn()
    const before = session.getAccessToken()
    vi.mocked(client.mfaVerify).mockRejectedValueOnce(new AuthError('mfa_invalid_code', 400))
    await expect(session.verifyMfa('factor-1', '000000')).rejects.toMatchObject({ kind: 'mfa_invalid_code' })
    expect(session.getAccessToken()).toBe(before)
    expect(session.getSnapshot().aal).toBe('aal1')
    expect(client.refresh).not.toHaveBeenCalled()
  })

  it('an answer that arrives after the user signed out belongs to nobody', async () => {
    let release: (g: Grant) => void = () => {}
    const { session } = await signedIn(600, { mfaVerify: vi.fn(() => new Promise<Grant>((resolve) => (release = resolve))) })
    const pending = session.verifyMfa('factor-1', '123456')
    await session.signOut()
    release(fakeGrant({ aal: 'aal2' }))
    await pending
    expect(session.getAccessToken()).toBeNull()
    expect(session.getSnapshot()).toEqual(SIGNED_OUT)
  })

  it('a stale access token gets one refresh and one more try, as every Bearer route does', async () => {
    const { session, client } = await signedIn(600, { refresh: vi.fn(async () => grantExpiringIn(600)) })
    vi.mocked(client.mfaVerify).mockRejectedValueOnce(new AuthError('no_session', 401))
    await session.verifyMfa('factor-1', '123456')
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(client.mfaVerify).toHaveBeenCalledTimes(2)
    expect(session.getSnapshot().aal).toBe('aal2')
  })

  it('with nobody signed in it asks nothing', async () => {
    const client = fakeClient()
    const session = createSession({ client })
    await expect(session.enrollMfa('a'.repeat(32))).rejects.toMatchObject({ kind: 'no_session' })
    await expect(session.verifyMfa('f', '123456')).rejects.toMatchObject({ kind: 'no_session' })
    expect(client.mfaEnroll).not.toHaveBeenCalled()
    expect(client.mfaVerify).not.toHaveBeenCalled()
  })
})
