// The session: the access token of the signed-in user, IN MEMORY ONLY, and the state of who is signed in.
//
//   - The refresh token is NOT here. It is the platform's httpOnly cookie (`__Host-coldmail_rt`), which this page cannot read; the platform keeps it and rotates it
//     (decision 2 of Docs/phase-7-spec.md). Nothing is ever written to localStorage, sessionStorage, a cookie of this page or IndexedDB (session.test.ts spies on every one
//     of them, and a source scan in storage.test.ts allows storage in exactly one file: shell/theme.ts, which stores the theme and nothing else).
//   - A RELOAD DOES NOT SIGN THE USER OUT: before any screen is drawn the app asks POST /session/refresh once (`boot`), and the cookie answers with a new access token.
//     While that one call runs the app shows a neutral loading state; the sign-in page appears only when the platform says nobody is signed in (no_session), and an
//     answer that did not come (no network, the sign-in service down) is "unavailable", never "signed out".
//   - The access token is refreshed silently a minute before it expires (the `exp` claim), and once more when the API answers 401 (api/client.ts), through the same route.
//   - A refresh that the platform refuses signs the user out; one that could not be made (no network, the service down) keeps the session and tries again.
//   - Signing out clears the memory first and tells the platform second, and TELLS THE TRUTH about the second: the httpOnly cookie is cleared by the platform's answer and by
//     nothing else, so a logout that never got there (network, a 5xx) is asked once more after a moment, and one that is still not confirmed leaves
//     `endedBecause: 'signout_unconfirmed'` (the sign-in page says so and offers "Sign out again", `signOutAgain`). Confirmed is a 204, or a 401 no_session (there is no
//     session to end). Nothing is stored about it: a reload finds the cookie and the user is simply signed in again (that is the feature); the notice lives in memory and
//     only matters before the reload.
//   - An invite or recovery link gives tokens that may do one thing, choose a password (status 'password-required'); they are held only to be posted once, with the
//     new password, to /session/set-password, which answers with the real session. The app shows nothing else until it is done.
//   - What the user has proven (`aal`: aal1 password only, aal2 password and a TOTP code of this session) and which factors they have are in the snapshot, so a screen can
//     ask for a code (pages/auth/MfaGate.tsx). A verified code replaces the whole token set in memory.
import {
  AuthError,
  createSessionClient,
  isAuthError,
  type Aal,
  type FactorInfo,
  type Grant,
  type LinkTokens,
  type MfaEnrollment,
  type SessionClient,
  type SessionMe,
} from './sessionClient.ts'

export type SessionStatus = 'signed-out' | 'password-required' | 'signed-in'
export type SetupKind = 'invite' | 'recovery'
export type RefreshOutcome = 'refreshed' | 'rejected' | 'unreachable'
/** What the first question of the app, "is anybody signed in?", came to. */
export type BootOutcome = 'signed-in' | 'signed-out' | 'unavailable'
/** Why nobody is signed in, when the sign-in page has something to say about it. */
export type EndedBecause = 'expired' | 'signout_unconfirmed'

export interface SessionSnapshot {
  readonly status: SessionStatus
  /** which link the password is being chosen from, while status is 'password-required' */
  readonly setupKind: SetupKind | null
  /**
   * 'expired' when the session was ended because the platform refused it; 'signout_unconfirmed' when the user signed out here but the platform never confirmed that it ended the
   * session and cleared the cookie (so someone using this browser may still be signed in). The sign-in page says so in both cases.
   */
  readonly endedBecause: EndedBecause | null
  /** what the signed-in user has proven in this session; null when nobody is signed in */
  readonly aal: Aal | null
  /** the second-step factors of the signed-in user (empty when nobody is signed in or none is enrolled) */
  readonly factors: readonly FactorInfo[]
}

export interface SessionOptions {
  now?: () => number
  /** how long before `exp` the silent refresh runs (default one minute) */
  leadMs?: number
  /** how long to wait before trying a refresh again after one that could not be made (default 15 seconds) */
  retryMs?: number
  /** how long to wait before asking the platform to end the session once more, when the first ask did not get there (default one second) */
  signOutRetryMs?: number
  /** the client of the /session routes (default: the real one, same origin) */
  client?: SessionClient
}

export interface Session {
  getSnapshot(): SessionSnapshot
  subscribe(listener: () => void): () => void
  /** Called every time the tokens are wiped (sign out, a refused refresh, bfcache): the API client aborts what is in flight and forgets an impersonation. */
  onCleared(listener: () => void): () => void
  /** Tests: give the session another client of the /session routes (it then counts as booted: the test has decided who is signed in). null takes it away: the real client, and not booted. */
  configure(client: SessionClient | null): void
  /** Has the question "is anybody signed in?" been answered (by `boot`, by a sign in or by a test)? */
  isBooted(): boolean
  /** When the last `boot` was "unavailable" because the platform asked the app to slow down: the seconds it said to wait (a `Retry-After`), else undefined. */
  bootWaitSeconds(): number | undefined
  /** The first call of the app (once; two callers share it): POST /session/refresh. A 200 signs the user in, `no_session` says nobody is, anything else is "unavailable" and can be asked again. */
  boot(): Promise<BootOutcome>
  getAccessToken(): string | null
  signIn(email: string, password: string): Promise<void>
  /** Keep the tokens of an invite or recovery link (parsed from the URL hash by auth/hash.ts) and require a new password. */
  adopt(tokens: LinkTokens, kind: SetupKind): void
  /** Ask for a password-reset email. Resolves for every answer about the address; rejects only when the request could not be made or the service failed. */
  recover(email: string): Promise<void>
  /** Choose the password of an invite or reset link: the link's tokens and the password are posted once, and the answer is the real session. */
  setPassword(password: string): Promise<void>
  /** Change the password of the signed-in user (Bearer). */
  changePassword(password: string): Promise<void>
  /**
   * Create a TOTP factor to be shown once (Bearer), for an ADMINISTRATOR with the one-time enrolment code (Phase 8: nobody else is enrolled by the web). The factor is verified by `verifyMfa`.
   * The code is passed through and kept nowhere here.
   */
  enrollMfa(enrolmentCode: string): Promise<MfaEnrollment>
  /** Check a code of the authenticator app (Bearer). The answer is a new token set, aal2, which REPLACES the one in memory. A wrong code changes nothing. */
  verifyMfa(factorId: string, code: string): Promise<void>
  /** `GET /session/me` (Bearer): which screen of the second step the signed-in person is at (auth/adminMfa.ts reads it). */
  me(): Promise<SessionMe>
  refresh(): Promise<RefreshOutcome>
  /**
   * Wipe the memory at once, then tell the platform (POST /session/logout). A logout that did not get there (no network, a 5xx) is asked ONCE more after a short delay; if it is still not
   * confirmed the snapshot says `endedBecause: 'signout_unconfirmed'`. Resolves when that is settled, and never rejects.
   */
  signOut(opts?: { because?: 'expired' }): Promise<void>
  /**
   * "Sign out again" (the sign-in page, while it says the sign out was not confirmed): one more POST /session/logout, which the cookie alone authenticates. Resolves true, and removes
   * the notice, only when the platform confirmed (a 204, or a 401 no_session: there is no session). false when it did not (the notice stays).
   */
  signOutAgain(): Promise<boolean>
  /** Wipe everything now, without telling anybody (the page came back from the back-forward cache). A sign out that was never confirmed stays unconfirmed: the cookie may still be there. */
  clear(): void
}

interface Held {
  access: string
  expMs: number
}

const SIGNED_OUT: SessionSnapshot = { status: 'signed-out', setupKind: null, endedBecause: null, aal: null, factors: [] }
const MAX_TIMER_MS = 2 ** 31 - 1

/** The `exp` claim of a JWT in milliseconds, or null when the token does not carry a readable one. Used only to schedule the refresh, never to trust the token. */
export function jwtExpiryMs(token: string): number | null {
  const part = token.split('.')[1]
  if (part === undefined) return null
  try {
    const b64 = part.replace(/-/g, '+').replace(/_/g, '/')
    const json = atob(b64.padEnd(Math.ceil(b64.length / 4) * 4, '='))
    const exp = (JSON.parse(json) as { exp?: unknown }).exp
    return typeof exp === 'number' && Number.isFinite(exp) ? exp * 1000 : null
  } catch {
    return null
  }
}

function sameFactors(a: readonly FactorInfo[], b: readonly FactorInfo[]): boolean {
  return a.length === b.length && a.every((f, i) => f.id === b[i]?.id && f.type === b[i]?.type && f.status === b[i]?.status)
}

/** A refresh that failed for a reason that says nothing about the session itself: the user keeps it and the app asks again in a moment. */
function couldNotAsk(e: unknown): boolean {
  return isAuthError(e) && (e.kind === 'network' || e.kind === 'auth_unavailable' || e.kind === 'rate_limited' || e.kind === 'csrf_refused')
}

export function createSession(options: SessionOptions = {}): Session {
  const now = options.now ?? (() => Date.now())
  const leadMs = options.leadMs ?? 60_000
  const retryMs = options.retryMs ?? 15_000
  const signOutRetryMs = options.signOutRetryMs ?? 1_000
  const realClient = options.client ?? createSessionClient()

  let client: SessionClient = realClient
  let booted = false
  let bootWait: number | undefined // the seconds the platform asked the first call to wait (a rate limit), while the last boot says "unavailable" for that reason
  let booting: Promise<BootOutcome> | null = null
  let held: Held | null = null
  let link: LinkTokens | null = null
  let snapshot: SessionSnapshot = SIGNED_OUT
  let timer: ReturnType<typeof setTimeout> | null = null
  let refreshing: Promise<RefreshOutcome> | null = null
  /** Bumped every time the person behind the memory may have changed (a wipe, a link, a sign in): an answer that comes back after one belongs to nobody. */
  let epoch = 0
  const listeners = new Set<() => void>()
  const clearedListeners = new Set<() => void>()

  function setSnapshot(next: SessionSnapshot): void {
    if (
      next.status === snapshot.status &&
      next.setupKind === snapshot.setupKind &&
      next.endedBecause === snapshot.endedBecause &&
      next.aal === snapshot.aal &&
      sameFactors(next.factors, snapshot.factors)
    ) {
      return
    }
    snapshot = next
    for (const l of [...listeners]) l()
  }

  function stopTimer(): void {
    if (timer !== null) clearTimeout(timer)
    timer = null
  }

  function scheduleAt(delayMs: number): void {
    stopTimer()
    timer = setTimeout(() => {
      timer = null
      void refresh()
    }, Math.min(Math.max(0, delayMs), MAX_TIMER_MS))
  }

  function scheduleRefresh(): void {
    if (held === null) return
    scheduleAt(held.expMs - leadMs - now())
  }

  /** Take a grant: the access token in memory, the refresh planned from it, and the state (who has proven what) in the snapshot. */
  function hold(grant: Grant): void {
    held = { access: grant.accessToken, expMs: jwtExpiryMs(grant.accessToken) ?? now() + grant.expiresIn * 1000 }
    link = null
    scheduleRefresh()
    setSnapshot({ status: 'signed-in', setupKind: null, endedBecause: null, aal: grant.aal, factors: grant.factors })
  }

  function wipe(because: EndedBecause | null): void {
    epoch++
    held = null
    link = null
    stopTimer()
    setSnapshot(because === null ? SIGNED_OUT : { ...SIGNED_OUT, endedBecause: because })
    for (const l of [...clearedListeners]) l()
  }

  function refresh(): Promise<RefreshOutcome> {
    // One refresh at a time: the platform rotates the refresh token, so a second use of the old one would end the session (and the platform shares one call between two
    // that arrive together all the same: two tabs).
    if (refreshing !== null) return refreshing
    const current = held
    if (current === null) return Promise.resolve('rejected')
    const run = (async (): Promise<RefreshOutcome> => {
      try {
        const next = await client.refresh()
        if (held !== current) return 'rejected' // signed out, or signed in again, while the request was out: this answer belongs to nobody
        hold(next)
        return 'refreshed'
      } catch (e) {
        if (held !== current) return 'rejected'
        if (couldNotAsk(e)) {
          scheduleAt(retryMs) // could not ask: keep the session, ask again
          return 'unreachable'
        }
        wipe('expired')
        return 'rejected'
      }
    })()
    refreshing = run
    void run.finally(() => {
      if (refreshing === run) refreshing = null
    })
    return run
  }

  function boot(): Promise<BootOutcome> {
    if (booting !== null) return booting
    const run = (async (): Promise<BootOutcome> => {
      bootWait = undefined
      try {
        const grant = await client.refresh()
        booted = true
        hold(grant)
        return 'signed-in'
      } catch (e) {
        if (isAuthError(e) && e.kind === 'no_session') {
          booted = true
          setSnapshot(SIGNED_OUT)
          return 'signed-out'
        }
        if (isAuthError(e) && e.kind === 'rate_limited') bootWait = e.retryAfterSeconds
        return 'unavailable' // not booted: the app shows its "cannot reach the service" screen and asks again on request
      }
    })()
    booting = run
    void run.finally(() => {
      if (booting === run) booting = null
    })
    return run
  }

  /**
   * One ask of POST /session/logout (the cookie is the credential). 'confirmed': the platform ended the session and cleared the cookie (a 204), or said there is none (no_session).
   * 'again': it did not get there, for a reason that may pass (no network, a 5xx, asked too often). 'failed': it answered and did not do it (csrf_refused leaves the cookie; any
   * other refusal too).
   */
  async function askLogout(c: SessionClient, accessToken?: string): Promise<'confirmed' | 'again' | 'failed'> {
    try {
      await (accessToken === undefined ? c.logout() : c.logout(accessToken))
      return 'confirmed'
    } catch (e) {
      if (!isAuthError(e)) return 'failed'
      if (e.kind === 'no_session') return 'confirmed'
      if (e.kind === 'network' || e.kind === 'auth_unavailable' || e.kind === 'rate_limited' || (e.kind === 'unknown' && e.status >= 500)) return 'again'
      return 'failed'
    }
  }

  async function signOut(opts?: { because?: 'expired' }): Promise<void> {
    const wasSignedIn = held !== null
    // The access token goes along with the sign out (read BEFORE the wipe, used for this request and its one retry, then dropped): the platform ends an administrator's own record of the session
    // from it FIRST, so the token is refused at once even when the sign-in service cannot be reached.
    const access = held?.access
    wipe(opts?.because ?? null) // the memory first: no token stays, whatever the platform says next
    if (!wasSignedIn) return
    const c = client
    let answer = await askLogout(c, access)
    if (answer === 'again') {
      await new Promise<void>((resolve) => setTimeout(resolve, signOutRetryMs))
      // Someone signed in during the wait: the cookie is THEIR session's now, and asking again would end it. The old one is gone from this browser either way.
      if (held !== null) return
      answer = await askLogout(c, access)
    }
    if (answer === 'confirmed') return
    // The platform never confirmed: the cookie may be alive, and a reload would sign the user straight back in. Say so (unless somebody signed in, or a link took the page, meanwhile).
    if (held === null && snapshot.status === 'signed-out') setSnapshot({ ...SIGNED_OUT, endedBecause: 'signout_unconfirmed' })
  }

  async function signOutAgain(): Promise<boolean> {
    if (snapshot.endedBecause !== 'signout_unconfirmed') return true // nothing is waiting to be confirmed
    if ((await askLogout(client)) !== 'confirmed') return false
    if (held === null && snapshot.endedBecause === 'signout_unconfirmed') setSnapshot(SIGNED_OUT)
    return true
  }

  const refused = (e: unknown): boolean => isAuthError(e) && e.kind === 'no_session'

  /**
   * A call with the access token (a Bearer route). A token the platform refuses gets ONE silent refresh and ONE more try, as the API client does; a fresh token that is
   * refused too ends the session (and the sign-in page says why).
   */
  async function withToken<T>(call: (token: string) => Promise<T>): Promise<T> {
    const current = held
    if (current === null) throw new AuthError('no_session', 401)
    try {
      return await call(current.access)
    } catch (e) {
      if (!refused(e) || held !== current) throw e
      const outcome = await refresh()
      if (outcome === 'unreachable') throw new AuthError('network', 0)
      const fresh = held
      if (outcome !== 'refreshed' || fresh === null) throw e // the refresh was refused: the session has ended itself
      try {
        return await call(fresh.access)
      } catch (again) {
        if (refused(again) && held === fresh) void signOut({ because: 'expired' })
        throw again
      }
    }
  }

  return {
    getSnapshot: () => snapshot,
    subscribe(listener) {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
    onCleared(listener) {
      clearedListeners.add(listener)
      return () => {
        clearedListeners.delete(listener)
      }
    },
    configure(next) {
      client = next ?? realClient
      booted = next !== null
      if (snapshot.endedBecause === 'signout_unconfirmed') setSnapshot(SIGNED_OUT) // a test starting again: the notice of the one before is not its business
    },
    isBooted: () => booted,
    boot,
    bootWaitSeconds: () => bootWait,
    getAccessToken: () => held?.access ?? null,

    async signIn(email, password) {
      const grant = await client.login(email, password)
      epoch++
      booted = true
      hold(grant)
    },

    adopt(tokens, kind) {
      epoch++
      held = null // a session this page held before is not the one the link is about
      stopTimer()
      link = tokens
      setSnapshot({ status: 'password-required', setupKind: kind, endedBecause: null, aal: null, factors: [] })
    },

    async setPassword(password) {
      const current = link
      if (current === null) throw new AuthError('link_invalid', 401)
      let grant: Grant
      try {
        grant = await client.setPassword(current, password)
      } catch (e) {
        // A link that has died ends here: the sign-in page says so (the notice about a link, not about a session). `no_session` is the platform's answer when the password WAS set but the
        // session could not be started after it (Docs/session-api.md): the user signs in again, with the new password, and the page says their session ended.
        if (link === current && isAuthError(e)) {
          if (e.kind === 'link_invalid') wipe(null)
          else if (e.kind === 'no_session') wipe('expired')
        }
        throw e
      }
      if (link !== current) return // left, or signed out, while the request was out
      epoch++
      booted = true
      hold(grant)
    },

    changePassword: (password) => withToken((token) => client.changePassword(token, password)),

    async recover(email) {
      await client.forgot(email)
    },

    enrollMfa: (enrolmentCode) => withToken((token) => client.mfaEnroll(token, enrolmentCode)),

    me: () => withToken((token) => client.me(token)),

    async verifyMfa(factorId, code) {
      const before = epoch
      const grant = await withToken((token) => client.mfaVerify(token, factorId, code))
      // The new token set REPLACES the old one, unless the user signed out (or came in some other way) while the code was being checked.
      if (epoch === before && held !== null) hold(grant)
    },

    refresh,

    signOut,
    signOutAgain,

    clear() {
      wipe(snapshot.endedBecause === 'signout_unconfirmed' ? 'signout_unconfirmed' : null)
    },
  }
}

/** The one session of the running app. */
export const session: Session = createSession()
