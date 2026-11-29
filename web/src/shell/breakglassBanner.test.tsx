// The break-glass bar of the admin pages (Phase 8, chunk A4): on EVERY admin page while the platform says module 3's credential reveal is on, never for "off", never for "not known" (which is never
// shown as "off" either), asked again every minute while the tab is visible, and in no page that is not an admin page. A fake platform stands behind fetch. Every property has a paired control.
import { act, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { t } from '../copy/index.ts'
import { resetForTest } from '../test/helpers.tsx'
import { openAdmin, requests, signInAdmin, type Fetch } from '../pages/admin/modules/testkit.ts'
import { mockApi, renderApp } from '../test/helpers.tsx'
import { BREAKGLASS_POLL_MS } from './BreakGlassBanner.tsx'

const ME = 'GET /v1/admin/me'
const me = (break_glass?: { state: string; since: string | null }) => ({ admin: { id: '11111111-1111-4111-8111-111111111111', display_name: 'Ada Admin' }, aal: 'aal2', ...(break_glass === undefined ? {} : { break_glass }) })
const ON = { state: 'on', since: '2026-12-01T09:30:00Z' }

beforeEach(() => {
  resetForTest()
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

// the admin pages that need nothing but an empty list; each is a different area of the console
const PAGES: Array<[string, string, Record<string, unknown>]> = [
  ['/admin/users', t('admin.users.title'), { 'GET /v1/admin/users': { users: [], next_cursor: '' }, 'GET /v1/admin/m3/sync': { users: [], next_cursor: '' } }],
  ['/admin/audit', t('admin.audit.title'), { 'GET /v1/admin/audit': { entries: [], next_cursor: '' } }],
  ['/admin/admins', t('admin.admins.title'), { 'GET /v1/admin/admins': { admins: [] } }],
  ['/admin/costs', t('admin.costs.title'), { 'GET /v1/admin/unit-costs': { units: [] } }],
]

describe('the bar', () => {
  it.each(PAGES)('is on %s while break-glass is on: one bar, the sentence of the catalogue, since when', async (path, heading, routes) => {
    await openAdmin(path, { [ME]: me(ON), ...routes })
    await screen.findByRole('heading', { level: 1, name: heading })
    const bar = await screen.findByTestId('breakglass-banner')
    expect(bar).toHaveTextContent(t('admin.banner.breakglass.title'))
    expect(bar).toHaveTextContent(t('admin.banner.breakglass.body'))
    expect(bar.textContent).toMatch(/It has been on since/)
    expect(screen.getAllByTestId('breakglass-banner')).toHaveLength(1)
    // it sits in a polite live region that is in the page from the start
    expect(screen.getByTestId('breakglass-banner-region')).toHaveAttribute('aria-live', 'polite')
  })

  it.each([
    ['off', me({ state: 'off', since: '2026-12-01T09:00:00Z' })],
    ['unknown (no probe has answered yet)', me({ state: 'unknown', since: null })],
    ['not said at all (a platform that predates the watch)', me()],
  ])('is not there when break-glass is %s, and "unknown" is not written as "off" anywhere in the bar', async (_name, answer) => {
    await openAdmin('/admin/admins', { [ME]: answer, 'GET /v1/admin/admins': { admins: [] } })
    await screen.findByRole('heading', { level: 1, name: t('admin.admins.title') })
    await waitFor(() => expect(screen.getByTestId('breakglass-banner-region')).toBeInTheDocument())
    expect(screen.queryByTestId('breakglass-banner')).not.toBeInTheDocument()
    expect(screen.getByTestId('breakglass-banner-region')).toBeEmptyDOMElement()
  })

  it('a call that fails shows no bar and no error (the bar never makes a page fail)', async () => {
    await openAdmin('/admin/admins', { [ME]: () => new Response('boom', { status: 500 }), 'GET /v1/admin/admins': { admins: [] } })
    await screen.findByRole('heading', { level: 1, name: t('admin.admins.title') })
    expect(screen.queryByTestId('breakglass-banner')).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('is asked again every minute while the tab is visible: it appears when break-glass is switched on and goes when it is switched off, without a reload', async () => {
    let state: { state: string; since: string | null } = { state: 'off', since: null }
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const fn: Fetch = (await openAdmin('/admin/admins', { [ME]: () => me(state), 'GET /v1/admin/admins': { admins: [] } })).fn
    await screen.findByRole('heading', { level: 1, name: t('admin.admins.title') })
    await waitFor(() => expect(requests(fn, 'GET', '/v1/admin/me').length).toBeGreaterThanOrEqual(1))
    expect(screen.queryByTestId('breakglass-banner')).not.toBeInTheDocument()
    expect(BREAKGLASS_POLL_MS).toBe(60_000)
    state = ON
    await act(async () => {
      await vi.advanceTimersByTimeAsync(BREAKGLASS_POLL_MS + 500)
    })
    expect(await screen.findByTestId('breakglass-banner')).toBeInTheDocument()
    state = { state: 'off', since: null }
    await act(async () => {
      await vi.advanceTimersByTimeAsync(BREAKGLASS_POLL_MS + 500)
    })
    await waitFor(() => expect(screen.queryByTestId('breakglass-banner')).not.toBeInTheDocument())
  })
})

describe('where it is not', () => {
  it('a page of the user app has no bar and never asks the admin API for it, even for an administrator', async () => {
    await signInAdmin()
    const fn = mockApi({ 'GET /v1/me': { email: 'admin@example.test', is_admin: true }, [ME]: me(ON) })
    renderApp('/settings')
    await screen.findByRole('heading', { level: 1 })
    expect(screen.queryByTestId('breakglass-banner')).not.toBeInTheDocument()
    expect(requests(fn, 'GET', '/v1/admin/me')).toHaveLength(0)
  })

  it('a person who is no administrator sees what an unknown address shows, and no bar', async () => {
    await signInAdmin({ me: vi.fn(async () => ({ admin: false, adminMfa: '' as const, adminFactorId: '', aal: 'aal1' as const })) })
    mockApi({ 'GET /v1/me': { email: 'person@example.test', is_admin: false }, [ME]: me(ON) })
    renderApp('/admin/audit')
    expect(await screen.findByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(screen.queryByTestId('breakglass-banner')).not.toBeInTheDocument()
  })
})
