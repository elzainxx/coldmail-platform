import { act, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { session } from './session.ts'
import { useAdminStatus, useIsAdmin } from './useAdmin.ts'
import { useAal } from './useSession.ts'
import { fakeClient, fakeGrant, jsonResponse, mockApi, resetForTest, signInForTest } from '../test/helpers.tsx'

function Probe() {
  const isAdmin = useIsAdmin()
  const { status } = useAdminStatus()
  const aal = useAal()
  return (
    <p data-testid="probe">
      {isAdmin ? 'admin' : 'not-admin'}/{status}/{aal ?? 'none'}
    </p>
  )
}

beforeEach(() => {
  resetForTest()
})
afterEach(() => {
  vi.unstubAllGlobals()
  resetForTest()
})

const probe = () => screen.getByTestId('probe').textContent

describe('useIsAdmin', () => {
  it('is true when GET /v1/me says is_admin, and the answer is read once however many screens ask', async () => {
    await signInForTest()
    const fn = mockApi({ 'GET /v1/me': { email: 'a@b.test', is_admin: true } })
    render(
      <>
        <Probe />
        <Probe />
      </>,
    )
    await waitFor(() => expect(screen.getAllByTestId('probe')[0]).toHaveTextContent('admin/ready'))
    expect(screen.getAllByTestId('probe')[1]).toHaveTextContent('admin/ready')
    expect(fn.mock.calls.filter(([input]) => String(input) === '/v1/me')).toHaveLength(1)
  })

  it('paired control: false when the field is false, and false when it is missing (a service that does not send it yet)', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'a@b.test', is_admin: false } })
    const { unmount } = render(<Probe />)
    await waitFor(() => expect(probe()).toBe('not-admin/ready/aal1'))
    unmount()
    session.clear()
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'a@b.test' } })
    render(<Probe />)
    await waitFor(() => expect(probe()).toBe('not-admin/ready/aal1'))
  })

  it('anything that is not exactly true is false', async () => {
    for (const value of ['true', 1, null, 'yes']) {
      resetForTest()
      await signInForTest()
      mockApi({ 'GET /v1/me': { email: 'a@b.test', is_admin: value } })
      const { unmount } = render(<Probe />)
      await waitFor(() => expect(probe()).toBe('not-admin/ready/aal1'))
      unmount()
    }
  })

  it('a failure to ask is "failed" and not admin, and it asks again the next time a screen mounts', async () => {
    await signInForTest()
    let healthy = false
    const fn = mockApi({ 'GET /v1/me': () => (healthy ? { email: 'a@b.test', is_admin: true } : jsonResponse({ error: { code: 'internal_error', message: 'x', request_id: 'r' } }, 500)) })
    const first = render(<Probe />)
    await waitFor(() => expect(probe()).toBe('not-admin/failed/aal1'))
    first.unmount()
    healthy = true
    render(<Probe />)
    await waitFor(() => expect(probe()).toBe('admin/ready/aal1'))
    expect(fn.mock.calls.filter(([input]) => String(input) === '/v1/me')).toHaveLength(2)
  })

  it('does not ask while nobody is signed in', async () => {
    const fn = mockApi({ 'GET /v1/me': { email: 'a@b.test', is_admin: true } })
    render(<Probe />)
    await act(async () => {
      await Promise.resolve()
    })
    expect(probe()).toBe('not-admin/idle/none')
    expect(fn).not.toHaveBeenCalled()
  })

  it('forgets the answer when the session is wiped: the next person to sign in is not an admin because the last one was', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'a@b.test', is_admin: true } })
    render(<Probe />)
    await waitFor(() => expect(probe()).toBe('admin/ready/aal1'))
    await act(async () => {
      await session.signOut()
    })
    expect(probe()).toBe('not-admin/idle/none')
    mockApi({ 'GET /v1/me': { email: 'b@b.test', is_admin: false } })
    await act(async () => {
      await signInForTest(fakeClient({ login: vi.fn(async () => fakeGrant()) }))
    })
    await waitFor(() => expect(probe()).toBe('not-admin/ready/aal1'))
  })
})

describe('useAal', () => {
  it('follows the session: none, aal1 after a sign in, aal2 after a verified code', async () => {
    render(<Probe />)
    expect(probe()).toBe('not-admin/idle/none')
    mockApi({ 'GET /v1/me': { email: 'a@b.test' } })
    await act(async () => {
      await signInForTest()
    })
    expect(probe()).toContain('/aal1')
    await act(async () => {
      await session.verifyMfa('factor-1', '123456')
    })
    expect(probe()).toContain('/aal2')
  })
})
