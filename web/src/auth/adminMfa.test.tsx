// The state of an administrator's second step (auth/adminMfa.ts): what the platform says (GET /session/me), read once per sign-in, and what happens when an admin call is refused because the platform
// holds no live record of the session: the cookie is asked first (a session ended in another tab sends the person to the sign-in page, never to a code screen that could not work), then the platform is
// asked again where the second step stands. Every case has its control.
import { act, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { noteAdminRefused, reloadAdminMfa, useAdminMfa } from './adminMfa.ts'
import { session } from './session.ts'
import { AuthError, type SessionClient, type SessionMe } from './sessionClient.ts'
import { fakeClient, fakeGrant, jsonResponse, meOk, mockApi, resetForTest, signInForTest } from '../test/helpers.tsx'
import { useAdminStatus } from './useAdmin.ts'

function Probe() {
  const mfa = useAdminMfa()
  return <p data-testid="probe">{mfa.status === 'verify' || mfa.status === 'ok' ? `${mfa.status}:${mfa.factorId}` : mfa.status}</p>
}
const probe = () => screen.getByTestId('probe').textContent

function AdminProbe() {
  const { status, isAdmin } = useAdminStatus()
  return <p data-testid="admin-probe">{isAdmin ? 'admin' : 'not-admin'}/{status}</p>
}

beforeEach(() => {
  resetForTest()
})
afterEach(() => {
  vi.unstubAllGlobals()
  resetForTest()
})

const say = (me: SessionMe) => vi.fn(async () => me)
const VERIFY: SessionMe = { admin: true, adminMfa: 'verify', adminFactorId: 'f-1', aal: 'aal2' }
const ENROL: SessionMe = { admin: true, adminMfa: 'enrol', adminFactorId: '', aal: 'aal2' }

describe('the state, as the platform says it', () => {
  it.each<[string, SessionMe, string]>([
    ['not an administrator', { admin: false, adminMfa: '', adminFactorId: '', aal: 'aal1' }, 'none'],
    ['no registered authenticator', { admin: true, adminMfa: 'enrol', adminFactorId: '', aal: 'aal1' }, 'enrol'],
    ['an authenticator, a session the platform has not verified', { admin: true, adminMfa: 'verify', adminFactorId: 'f-1', aal: 'aal1' }, 'verify:f-1'],
    ['a session the platform holds', meOk('f-2'), 'ok:f-2'],
    ['"verify" with no factor to verify against (an answer that cannot be acted on)', { admin: true, adminMfa: 'verify', adminFactorId: '', aal: 'aal1' }, 'failed'],
    ['"ok" with no factor', { admin: true, adminMfa: 'ok', adminFactorId: '', aal: 'aal2' }, 'failed'],
  ])('%s: the state is "%s"', async (_what, me, want) => {
    await signInForTest(fakeClient({ me: say(me) }))
    render(<Probe />)
    await waitFor(() => expect(probe()).toBe(want))
  })

  it('is asked ONCE however many screens ask, and not at all while nobody is signed in', async () => {
    const client = fakeClient({ me: say(meOk()) })
    session.configure(client)
    render(
      <>
        <Probe />
        <Probe />
      </>,
    )
    expect(screen.getAllByTestId('probe')[0]).toHaveTextContent('idle')
    expect(client.me).not.toHaveBeenCalled()
    await act(async () => {
      await session.signIn('a@b.test', 'pw')
    })
    await waitFor(() => expect(screen.getAllByTestId('probe')[0]).toHaveTextContent('ok:factor-1'))
    expect(client.me).toHaveBeenCalledTimes(1)
  })

  it('a failure to ask is "failed" (never "ok"), and asking again can mend it; signing out forgets the answer', async () => {
    const me = vi.fn<SessionClient['me']>()
    me.mockRejectedValueOnce(new AuthError('auth_unavailable', 503))
    me.mockResolvedValue(meOk())
    await signInForTest(fakeClient({ me }))
    render(<Probe />)
    await waitFor(() => expect(probe()).toBe('failed'))
    act(() => reloadAdminMfa())
    await waitFor(() => expect(probe()).toBe('ok:factor-1'))
    await act(async () => {
      await session.signOut()
    })
    expect(probe()).toBe('idle')
  })
})

describe('an admin call refused because the platform holds no live record of the session', () => {
  it('first asks the cookie: a session that ended elsewhere (a sign out in another tab) ends HERE, and nobody is sent to a code screen', async () => {
    const me = say(meOk())
    const client = fakeClient({ me, refresh: vi.fn(async () => Promise.reject(new AuthError('no_session', 401))) })
    await signInForTest(client)
    render(<Probe />)
    await waitFor(() => expect(probe()).toBe('ok:factor-1'))
    act(() => noteAdminRefused('mfa_required'))
    await waitFor(() => expect(session.getSnapshot().status).toBe('signed-out'))
    expect(session.getSnapshot().endedBecause).toBe('expired') // the sign-in page says the session ended
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(me, 'the platform was not asked a second time: the session is gone').toHaveBeenCalledTimes(1)
    expect(probe()).toBe('idle')
  })

  it('a session that is alive but not recorded goes to the screen the platform names: the code (it ran out, or this is a new sign in), or the enrolment (a new enrolment code removed the authenticator)', async () => {
    const me = vi.fn<SessionClient['me']>()
    me.mockResolvedValueOnce(meOk())
    me.mockResolvedValueOnce(VERIFY)
    me.mockResolvedValueOnce(ENROL)
    const client = fakeClient({ me, refresh: vi.fn(async () => fakeGrant({ aal: 'aal2' })) })
    await signInForTest(client)
    render(<Probe />)
    await waitFor(() => expect(probe()).toBe('ok:factor-1'))
    act(() => noteAdminRefused('mfa_required'))
    await waitFor(() => expect(probe()).toBe('verify:f-1'))
    act(() => noteAdminRefused('mfa_required'))
    await waitFor(() => expect(probe()).toBe('enrol'))
    expect(client.refresh).toHaveBeenCalledTimes(2)
    expect(session.getSnapshot().status).toBe('signed-in')
  })

  it('several refusals at once make ONE reaction (one refresh, one question), and a refusal before the area was ever entered does nothing', async () => {
    const me = say(meOk())
    const client = fakeClient({ me, refresh: vi.fn(async () => fakeGrant({ aal: 'aal2' })) })
    await signInForTest(client)
    // control: nothing was asked yet (idle): the refusal is not this module's business
    noteAdminRefused('mfa_required')
    await new Promise((r) => setTimeout(r, 20))
    expect(client.refresh).not.toHaveBeenCalled()
    render(<Probe />)
    await waitFor(() => expect(probe()).toBe('ok:factor-1'))
    act(() => {
      noteAdminRefused('mfa_required')
      noteAdminRefused('mfa_required')
      noteAdminRefused('forbidden')
    })
    await waitFor(() => expect(client.me).toHaveBeenCalledTimes(2))
    await new Promise((r) => setTimeout(r, 20))
    expect(client.refresh).toHaveBeenCalledTimes(1)
    expect(client.me).toHaveBeenCalledTimes(2)
  })

  it('"forbidden" (no longer an administrator) also asks whether the person is an administrator at all: the answer of GET /v1/me is read again', async () => {
    let admin = true
    const fn = mockApi({ 'GET /v1/me': () => jsonResponse({ email: 'a@b.test', is_admin: admin }) })
    await signInForTest(fakeClient({ me: say(meOk()), refresh: vi.fn(async () => fakeGrant({ aal: 'aal2' })) }))
    render(
      <>
        <Probe />
        <AdminProbe />
      </>,
    )
    await waitFor(() => expect(screen.getByTestId('admin-probe')).toHaveTextContent('admin/ready'))
    await waitFor(() => expect(probe()).toBe('ok:factor-1'))
    admin = false
    act(() => noteAdminRefused('forbidden'))
    await waitFor(() => expect(screen.getByTestId('admin-probe')).toHaveTextContent('not-admin/ready'))
    expect(fn.mock.calls.filter(([input]) => String(input) === '/v1/me')).toHaveLength(2)
  })

  it('paired control: "mfa_required" does NOT ask GET /v1/me again (the person is still an administrator)', async () => {
    const fn = mockApi({ 'GET /v1/me': { email: 'a@b.test', is_admin: true } })
    await signInForTest(fakeClient({ me: say(meOk()), refresh: vi.fn(async () => fakeGrant({ aal: 'aal2' })) }))
    render(
      <>
        <Probe />
        <AdminProbe />
      </>,
    )
    await waitFor(() => expect(screen.getByTestId('admin-probe')).toHaveTextContent('admin/ready'))
    await waitFor(() => expect(probe()).toBe('ok:factor-1'))
    act(() => noteAdminRefused('mfa_required'))
    await waitFor(() => expect(session.getSnapshot().status).toBe('signed-in'))
    await new Promise((r) => setTimeout(r, 20))
    expect(fn.mock.calls.filter(([input]) => String(input) === '/v1/me')).toHaveLength(1)
  })
})
