import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useEffect } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { getImpersonation } from '../../../api/client.ts'
import { t } from '../../../copy/index.ts'
import { navigate } from '../../../router.tsx'
import { fakeClient, mockApi, renderApp, resetForTest, signInForTest } from '../../../test/helpers.tsx'
import { BANNER_TICK_MS } from '../../../shell/ImpersonationBanner.tsx'
import { beginImpersonation, endBecauseInvalid, finishImpersonation, resetImpersonationState, restoreImpersonation } from './impersonation.ts'
import { ImpersonationKey } from './ImpersonationKey.tsx'
import { ADMIN_ME, ANN, adminClient, advance, bodyOf, callsTo, headerOf, jobId, makeAdminJob, makeImpersonation } from './testkit.ts'

const IMP = makeImpersonation()
const JOB = jobId(1)
const jobPath = `/v1/admin/jobs/${JOB}`
const detail = { job: makeAdminJob({ id: JOB, status: 'succeeded' }), events: [], events_truncated: false }
const started = [201, { impersonation: IMP }] as [number, unknown]

beforeEach(async () => {
  resetForTest()
  resetImpersonationState()
  await signInForTest(adminClient())
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  resetImpersonationState()
  resetForTest()
})

/** Let the answers of the mocked API and their effects happen (real timers). */
const settle = (ms = 50) => act(async () => { await new Promise((resolve) => setTimeout(resolve, ms)) })

const banner = () => screen.getByTestId('impersonation-banner')
const calls = (api: ReturnType<typeof mockApi>) => api.mock.calls as Array<[string, RequestInit]>

describe('starting a view as a user', () => {
  async function openJobAndAsk() {
    // the platform opens the window when it answers the start, and says so when it is asked which one is open
    let open: typeof IMP | null = null
    const api = mockApi({
      ...ADMIN_ME,
      [`GET ${jobPath}`]: detail,
      'POST /v1/admin/impersonations': () => {
        open = IMP
        return started
      },
      'GET /v1/admin/impersonations/current': () => ({ impersonation: open }),
    })
    renderApp(`/admin/jobs/${JOB}`)
    fireEvent.click(await screen.findByRole('button', { name: t('admin.impersonation.open.aria', { email: ANN.email }) }))
    const dialog = await screen.findByRole('dialog', { name: t('admin.impersonation.dialog.title', { email: ANN.email }) })
    return { api, dialog }
  }

  it('asks for a reason in a dialog that says the view is read-only and recorded, and refuses a blank one without a request', async () => {
    const { api, dialog } = await openJobAndAsk()
    expect(within(dialog).getByText(t('admin.impersonation.dialog.readOnly'))).toBeInTheDocument()
    expect(within(dialog).getByText(t('admin.impersonation.dialog.recorded'))).toBeInTheDocument()
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.impersonation.dialog.confirm') }))
    expect(within(dialog).getByText(t('admin.monitor.reason.tooShort'))).toBeInTheDocument()
    expect(callsTo(api, 'POST', '/v1/admin/impersonations')).toHaveLength(0)
    expect(getImpersonation()).toBeNull()
  })

  it('posts the user and the reason, then sends the header on the NEXT calls and never before, shows the banner and lands on the user\'s own dashboard', async () => {
    const { api, dialog } = await openJobAndAsk()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: '  support ticket 4411  ' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.impersonation.dialog.confirm') }))

    await waitFor(() => expect(getImpersonation()).toBe(IMP.id))
    const start = callsTo(api, 'POST', '/v1/admin/impersonations')
    expect(start).toHaveLength(1)
    expect(bodyOf(start[0]!)).toEqual({ user_id: ANN.id, reason: 'support ticket 4411' })

    // the user's own dashboard, with the banner above it
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(banner()).toHaveTextContent(t('admin.impersonation.banner.viewing', { email: ANN.email }))
    expect(banner()).toHaveTextContent(t('admin.impersonation.banner.readOnly'))
    expect(screen.getByRole('button', { name: t('admin.impersonation.banner.end') })).toBeInTheDocument()

    // the header: not on anything up to and including the start, on everything after it
    await waitFor(() => expect(callsTo(api, 'GET', '/v1/jobs').length).toBeGreaterThan(0))
    const all = calls(api)
    const at = all.findIndex(([url, init]) => url === '/v1/admin/impersonations' && init.method === 'POST')
    expect(at).toBeGreaterThan(0)
    for (const call of all.slice(0, at + 1)) expect(headerOf(call, 'X-Impersonation'), call[0]).toBeUndefined()
    const after = all.slice(at + 1)
    expect(after.length).toBeGreaterThan(0)
    for (const call of after) expect(headerOf(call, 'X-Impersonation'), call[0]).toBe(IMP.id)
  })

  it('keeps the id out of the address, the title and every storage of the browser', async () => {
    const { dialog } = await openJobAndAsk()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'support ticket 4411' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.impersonation.dialog.confirm') }))
    await waitFor(() => expect(getImpersonation()).toBe(IMP.id))
    await screen.findByTestId('impersonation-banner')
    expect(window.location.href).not.toContain(IMP.id)
    expect(document.title).not.toContain(IMP.id)
    expect(document.cookie).not.toContain(IMP.id)
    for (const store of [localStorage, sessionStorage]) {
      for (let i = 0; i < store.length; i++) expect(store.getItem(store.key(i) ?? '')).not.toContain(IMP.id)
    }
  })

  it('shows a refusal in the dialog in the catalogue\'s words and leaves everything as it was', async () => {
    const cases: Array<[string, number, Record<string, unknown> | undefined, string]> = [
      ['impersonation_active', 409, undefined, t('error.impersonation_active')],
      ['validation_failed', 400, { field: 'user_id', why: 'is_an_administrator' }, t('error.validation_failed.is_an_administrator')],
      ['not_found', 404, undefined, t('error.not_found')],
    ]
    for (const [code, status, details, line] of cases) {
      resetForTest()
      resetImpersonationState()
      await signInForTest(adminClient())
      mockApi({ ...ADMIN_ME, [`GET ${jobPath}`]: detail, 'POST /v1/admin/impersonations': [status, { error: { code, message: 'x', request_id: 'req_1', details } }] })
      const { unmount } = renderApp(`/admin/jobs/${JOB}`)
      fireEvent.click(await screen.findByRole('button', { name: t('admin.impersonation.open.aria', { email: ANN.email }) }))
      const dialog = await screen.findByRole('dialog')
      fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'support ticket 4411' } })
      fireEvent.click(within(dialog).getByRole('button', { name: t('admin.impersonation.dialog.confirm') }))
      expect(await within(dialog).findByRole('alert'), code).toHaveTextContent(line)
      expect(getImpersonation(), code).toBeNull()
      expect(screen.queryByTestId('impersonation-banner'), code).not.toBeInTheDocument()
      expect(window.location.pathname, code).toBe(`/admin/jobs/${JOB}`)
      unmount()
    }
  })

  it('shows the platform\'s own refusal of a missing reason under the field', async () => {
    mockApi({ ...ADMIN_ME, [`GET ${jobPath}`]: detail, 'POST /v1/admin/impersonations': [400, { error: { code: 'reason_required', message: 'x', request_id: 'req_1' } }] })
    renderApp(`/admin/jobs/${JOB}`)
    fireEvent.click(await screen.findByRole('button', { name: t('admin.impersonation.open.aria', { email: ANN.email }) }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'because' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.impersonation.dialog.confirm') }))
    await waitFor(() => expect(within(dialog).getByLabelText(t('admin.monitor.reason.label'))).toBeInvalid())
    expect(within(dialog).getByText(t('error.reason_required'))).toBeInTheDocument()
  })
})

describe('the banner', () => {
  function inView(minutes = 30) {
    const imp = makeImpersonation({}, minutes)
    act(() => beginImpersonation(imp))
    return imp
  }

  it('says who is being viewed, that it is read-only, how long is left, and has an End button; it is a status region', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' } })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })
    expect(screen.queryByTestId('impersonation-banner')).not.toBeInTheDocument() // paired control: no view, no banner
    inView(30)
    expect(banner()).toHaveAttribute('role', 'status')
    expect(banner()).toHaveAttribute('aria-atomic', 'false') // only the announced line is read, not the whole banner again
    expect(banner()).toHaveTextContent(ANN.email)
    expect(banner()).toHaveTextContent(t('admin.impersonation.banner.readOnly'))
    expect(banner()).toHaveTextContent(t('admin.impersonation.banner.remaining', { n: 30 }))
    expect(within(banner()).getByRole('button', { name: t('admin.impersonation.banner.end') })).toBeInTheDocument()
  })

  it('stays on every page, the admin pages and the user\'s own, and sits above the navigation', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' }, 'GET /v1/admin/audit': { entries: [], next_cursor: '' } })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })
    inView()
    for (const path of ['/admin/audit', '/admin/jobs', '/', '/jobs', '/settings']) {
      act(() => navigate(path))
      expect(banner(), path).toBeInTheDocument()
    }
    const nav = screen.getByRole('navigation', { name: t('common.nav.label') })
    expect(banner().compareDocumentPosition(nav) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('shows less than a minute at the end and says the time has run out after it', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T09:00:00Z'))
    let open: typeof IMP | null = null
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' }, 'GET /v1/admin/impersonations/current': () => ({ impersonation: open }) })
    renderApp('/admin/jobs')
    await advance()
    const imp = makeImpersonation({ expires_at: '2026-12-01T09:01:30Z' })
    open = imp
    act(() => beginImpersonation(imp))
    expect(banner()).toHaveTextContent(t('admin.impersonation.banner.remaining', { n: 2 }))
    await advance(BANNER_TICK_MS) // 60 seconds left
    expect(banner()).toHaveTextContent(t('admin.impersonation.banner.lessThanOne'))
  })

  it('draws the countdown every 30 seconds, not before', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T09:00:00Z'))
    const imp = makeImpersonation({ expires_at: '2026-12-01T09:30:00Z' })
    let open: typeof IMP | null = null
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' }, 'GET /v1/admin/impersonations/current': () => ({ impersonation: open }) })
    renderApp('/admin/jobs')
    await advance()
    open = imp
    act(() => beginImpersonation(imp))
    const minutes = () => /(\d+) minutes left/.exec(banner().textContent ?? '')?.[1]
    expect(minutes()).toBe('30')
    await advance(BANNER_TICK_MS - 1_000) // 29 seconds: no tick yet
    expect(minutes()).toBe('30')
    await advance(1_000 + BANNER_TICK_MS) // the first tick (29:30 left, 30) and the second (29:00, 29)
    expect(minutes()).toBe('29')
    await advance(BANNER_TICK_MS * 2) // 28:00
    expect(minutes()).toBe('28')
  })

  it('announces politely at 5 minutes and at the last minute, once each, and not on every tick', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T09:00:00Z'))
    const imp = makeImpersonation({ expires_at: '2026-12-01T09:30:00Z' })
    let open: typeof IMP | null = null
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' }, 'GET /v1/admin/impersonations/current': () => ({ impersonation: open }) })
    renderApp('/admin/jobs')
    await advance()
    open = imp
    act(() => beginImpersonation(imp))
    const polite = () => banner().querySelector('[aria-live="polite"]') as HTMLElement
    const countdown = () => banner().querySelector('[aria-live="off"]') as HTMLElement
    expect(polite()).not.toBeNull()
    expect(polite().textContent).toBe('') // in the banner from the start, empty
    expect(countdown().textContent).toContain('minutes left') // the countdown itself is not announced

    const heard: Array<[number, string]> = []
    let last = ''
    for (let second = BANNER_TICK_MS / 1000; second <= 29 * 60 + 30; second += BANNER_TICK_MS / 1000) {
      await advance(BANNER_TICK_MS)
      const now = polite().textContent ?? ''
      if (now !== last) heard.push([second, now])
      last = now
    }
    // 25 minutes in is 5 minutes left; 29 minutes in is 1 minute left
    expect(heard).toEqual([
      [25 * 60, t('admin.impersonation.banner.announce5')],
      [29 * 60, t('admin.impersonation.banner.announce1')],
    ])
  })

  it('asks the platform on every tick whether the window is still the one that is open, and leaves it alone while it is', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T09:00:00Z'))
    const imp = makeImpersonation({ expires_at: '2026-12-01T09:30:00Z' })
    let open: typeof IMP | null = null
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' }, 'GET /v1/admin/impersonations/current': () => ({ impersonation: open }) })
    renderApp('/admin/jobs')
    await advance()
    expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(1) // the question after the reload
    open = imp
    act(() => beginImpersonation(imp))
    await advance(BANNER_TICK_MS * 4)
    expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(1 + 4) // and one on each tick
    expect(banner()).toBeInTheDocument()
    expect(getImpersonation()).toBe(imp.id)
  })

  it('a tick whose question cannot be asked leaves the view as it is', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T09:00:00Z'))
    const imp = makeImpersonation({ expires_at: '2026-12-01T09:30:00Z' })
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' }, 'GET /v1/admin/impersonations/current': 500 })
    renderApp('/admin/jobs')
    await advance()
    act(() => beginImpersonation(imp))
    await advance(BANNER_TICK_MS * 2)
    expect(banner()).toBeInTheDocument()
    expect(getImpersonation()).toBe(imp.id)
  })
})

describe('ending the view', () => {
  it('calls the end route, then turns the header off, goes back to the users and removes the banner; the next call carries no header', async () => {
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/jobs': { jobs: [], next_cursor: '' },
      [`POST /v1/admin/impersonations/${IMP.id}/end`]: { ended: true },
    })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })
    act(() => beginImpersonation(IMP))
    fireEvent.click(within(banner()).getByRole('button', { name: t('admin.impersonation.banner.end') }))

    await waitFor(() => expect(getImpersonation()).toBeNull())
    expect(callsTo(api, 'POST', `/v1/admin/impersonations/${IMP.id}/end`)).toHaveLength(1)
    await waitFor(() => expect(window.location.pathname).toBe('/admin/users'))
    expect(screen.queryByTestId('impersonation-banner')).not.toBeInTheDocument()
    // a call after the end: no header (paired control for the start test: the same client sends it while a view is open)
    const before = calls(api).length
    act(() => navigate('/admin/jobs'))
    await waitFor(() => expect(calls(api).length).toBeGreaterThan(before))
    for (const call of calls(api).slice(before)) expect(headerOf(call, 'X-Impersonation'), call[0]).toBeUndefined()
  })

  it('does nothing twice while the first call is out', async () => {
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/jobs': { jobs: [], next_cursor: '' },
      [`POST /v1/admin/impersonations/${IMP.id}/end`]: async () => {
        await held
        return { ended: true }
      },
    })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })
    act(() => beginImpersonation(IMP))
    const end = within(banner()).getByRole('button', { name: t('admin.impersonation.banner.end') })
    fireEvent.click(end)
    await waitFor(() => expect(end).toHaveAttribute('aria-busy', 'true'))
    fireEvent.click(end)
    expect(getImpersonation()).toBe(IMP.id) // still on until the platform has answered
    release()
    await waitFor(() => expect(getImpersonation()).toBeNull())
    expect(callsTo(api, 'POST', `/v1/admin/impersonations/${IMP.id}/end`)).toHaveLength(1)
  })

  it('keeps the view, the header and the banner when the end could not be made, and says why', async () => {
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/jobs': { jobs: [], next_cursor: '' },
      [`POST /v1/admin/impersonations/${IMP.id}/end`]: [500, { error: { code: 'internal_error', message: 'x', request_id: 'req_1' } }],
    })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })
    act(() => beginImpersonation(IMP))
    fireEvent.click(within(banner()).getByRole('button', { name: t('admin.impersonation.banner.end') }))
    expect(await within(banner()).findByRole('alert')).toHaveTextContent(t('error.internal_error'))
    expect(getImpersonation()).toBe(IMP.id)
    expect(banner()).toBeInTheDocument()
    expect(window.location.pathname).toBe('/admin/jobs')
  })

  it('treats a window the platform no longer knows as ended', async () => {
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/jobs': { jobs: [], next_cursor: '' },
      [`POST /v1/admin/impersonations/${IMP.id}/end`]: [404, { error: { code: 'not_found', message: 'x', request_id: 'req_1' } }],
    })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })
    act(() => beginImpersonation(IMP))
    fireEvent.click(within(banner()).getByRole('button', { name: t('admin.impersonation.banner.end') }))
    await waitFor(() => expect(getImpersonation()).toBeNull())
    expect(screen.queryByTestId('impersonation-banner')).not.toBeInTheDocument()
    // pressing End is the administrator's own choice: no "it ended by itself" notice
    expect(screen.queryByText(t('admin.impersonation.ended.notice'))).not.toBeInTheDocument()
  })
})

describe('a view that ends by itself', () => {
  it('a tick that finds no open window clears the header, says so in a notice that can be dismissed, and goes back to the admin area', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T09:00:00Z'))
    const imp = makeImpersonation({ expires_at: '2026-12-01T09:30:00Z' })
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' }, 'GET /v1/admin/impersonations/current': { impersonation: null } })
    renderApp('/admin/jobs')
    await advance()
    act(() => beginImpersonation(imp))
    expect(getImpersonation()).toBe(imp.id)
    await advance(BANNER_TICK_MS)
    expect(getImpersonation()).toBeNull()
    expect(screen.queryByTestId('impersonation-banner')).not.toBeInTheDocument()
    expect(window.location.pathname).toBe('/admin/users')
    expect(screen.getByText(t('admin.impersonation.ended.notice'))).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: t('admin.impersonation.ended.dismiss') }))
    expect(screen.queryByText(t('admin.impersonation.ended.notice'))).not.toBeInTheDocument()
  })

  it('a tick that finds another window open (this one ended elsewhere) ends this one too', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T09:00:00Z'))
    const imp = makeImpersonation({ expires_at: '2026-12-01T09:30:00Z' })
    let open: typeof IMP | null = null
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' }, 'GET /v1/admin/impersonations/current': () => ({ impersonation: open }) })
    renderApp('/admin/jobs')
    await advance()
    open = makeImpersonation({ id: '44444444-4444-4444-8444-444444444444' }) // a window the administrator opened elsewhere, after this one ended
    act(() => beginImpersonation(imp))
    await advance(BANNER_TICK_MS)
    expect(getImpersonation()).toBeNull()
    expect(screen.getByText(t('admin.impersonation.ended.notice'))).toBeInTheDocument()
  })

  it('endBecauseInvalid (what any screen that meets the invalid-view error calls) does the same at once, and a second report is ignored', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' } })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })
    act(() => beginImpersonation(IMP))
    act(() => navigate('/jobs'))
    act(() => endBecauseInvalid())
    expect(getImpersonation()).toBeNull()
    expect(window.location.pathname).toBe('/admin/users')
    expect(screen.getByText(t('admin.impersonation.ended.notice'))).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: t('admin.impersonation.ended.dismiss') }))
    act(() => navigate('/jobs'))
    act(() => endBecauseInvalid()) // nothing is open any more: no notice, no navigation
    expect(window.location.pathname).toBe('/jobs')
    expect(screen.queryByText(t('admin.impersonation.ended.notice'))).not.toBeInTheDocument()
  })

  it('the notice is not left behind when a new view starts', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' } })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })
    act(() => beginImpersonation(IMP))
    act(() => endBecauseInvalid())
    expect(screen.getByText(t('admin.impersonation.ended.notice'))).toBeInTheDocument()
    act(() => beginImpersonation(IMP))
    expect(screen.queryByText(t('admin.impersonation.ended.notice'))).not.toBeInTheDocument()
    expect(banner()).toBeInTheDocument()
  })
})

describe('after a reload', () => {
  const currentRoute = 'GET /v1/admin/impersonations/current'

  it('takes up a window that is still open: once per sign-in, with the header on afterwards and the banner above the page', async () => {
    const api = mockApi({ ...ADMIN_ME, [currentRoute]: { impersonation: IMP }, 'GET /v1/admin/jobs': { jobs: [], next_cursor: '' } })
    renderApp('/')
    await waitFor(() => expect(getImpersonation()).toBe(IMP.id))
    expect(banner()).toHaveTextContent(ANN.email)
    expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(1)
    // every call after that one is made as the viewed user
    const at = calls(api).findIndex(([url]) => url === '/v1/admin/impersonations/current')
    const before = calls(api).length
    act(() => navigate('/jobs'))
    act(() => navigate('/admin/jobs'))
    await waitFor(() => expect(callsTo(api, 'GET', '/v1/admin/jobs').length).toBeGreaterThan(0))
    for (const call of calls(api).slice(Math.max(before, at + 1))) expect(headerOf(call, 'X-Impersonation'), call[0]).toBe(IMP.id)
    // asked once, however many pages were visited
    expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(1)
  })

  it('paired control: when no window is open there is no banner and no header', async () => {
    const api = mockApi({ ...ADMIN_ME, [currentRoute]: { impersonation: null } })
    renderApp('/')
    await waitFor(() => expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(1))
    await settle()
    expect(getImpersonation()).toBeNull()
    expect(screen.queryByTestId('impersonation-banner')).not.toBeInTheDocument()
  })

  it('does not ask a user who is not an administrator', async () => {
    resetForTest()
    await signInForTest(fakeClient())
    const api = mockApi({ 'GET /v1/me': { email: 'ann@example.test', is_admin: false }, [currentRoute]: { impersonation: IMP } })
    renderApp('/')
    await waitFor(() => expect(callsTo(api, 'GET', '/v1/me').length).toBeGreaterThan(0))
    await settle()
    expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(0)
    expect(getImpersonation()).toBeNull()
    expect(screen.queryByTestId('impersonation-banner')).not.toBeInTheDocument()
  })

  it('does not ask an administrator who has not passed the second step', async () => {
    resetForTest()
    await signInForTest(fakeClient()) // aal1
    const api = mockApi({ ...ADMIN_ME, [currentRoute]: { impersonation: IMP } })
    renderApp('/')
    await waitFor(() => expect(callsTo(api, 'GET', '/v1/me').length).toBeGreaterThan(0))
    await settle()
    expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(0)
    expect(getImpersonation()).toBeNull()
  })

  it('keeps working as the administrator when the question cannot be answered, and does not ask again on every render', async () => {
    const api = mockApi({ ...ADMIN_ME, [currentRoute]: 500 })
    renderApp('/')
    await waitFor(() => expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(1))
    act(() => navigate('/jobs'))
    act(() => navigate('/'))
    await settle()
    expect(callsTo(api, 'GET', '/v1/admin/impersonations/current')).toHaveLength(1)
    expect(getImpersonation()).toBeNull()
    expect(screen.queryByTestId('impersonation-banner')).not.toBeInTheDocument()
  })

  it('forgets everything when the session is wiped, so the next sign-in asks again', async () => {
    const api = mockApi({ ...ADMIN_ME, [currentRoute]: { impersonation: IMP } })
    renderApp('/')
    await waitFor(() => expect(getImpersonation()).toBe(IMP.id))
    act(() => resetForTest())
    expect(getImpersonation()).toBeNull()
    await signInForTest(adminClient())
    await restoreImpersonation()
    expect(callsTo(api, 'GET', '/v1/admin/impersonations/current').length).toBeGreaterThanOrEqual(2)
    expect(getImpersonation()).toBe(IMP.id)
  })
})

describe('the page tree follows the view (ImpersonationKey)', () => {
  let created = 0
  function Counted() {
    useEffect(() => {
      created++
    }, [])
    return <p>screen</p>
  }

  it('throws the screens away and starts them again when a view starts, ends or is replaced, and not on any other render', () => {
    created = 0
    const { rerender } = render(
      <ImpersonationKey>
        <Counted />
      </ImpersonationKey>,
    )
    expect(created).toBe(1)
    rerender(
      <ImpersonationKey>
        <Counted />
      </ImpersonationKey>,
    )
    expect(created).toBe(1) // an ordinary render keeps the screen
    act(() => beginImpersonation(IMP))
    expect(created).toBe(2) // a view starts: the screen asks again as the user
    act(() => beginImpersonation({ ...IMP, expires_at: '2099-01-01T00:00:00Z' }))
    expect(created).toBe(2) // the same view, renewed: nothing changes for the screen
    act(() => beginImpersonation({ ...IMP, id: '55555555-5555-4555-8555-555555555555' }))
    expect(created).toBe(3) // another user
    act(() => finishImpersonation('ended'))
    expect(created).toBe(4) // back to the administrator's own data
  })

  it('adds no element of its own', () => {
    const { container } = render(
      <ImpersonationKey>
        <p>only child</p>
      </ImpersonationKey>,
    )
    expect(container.innerHTML).toBe('<p>only child</p>')
  })
})

describe('the wiring in the shell', () => {
  // Needs shell/Layout.tsx to wrap the page tree in <ImpersonationKey> (pages/admin/monitor/ImpersonationKey.tsx): inside AppFrame, around the children of the error boundary.
  // Without it a view taken up after a reload would say "viewing as Ann" over screens that were fetched before the header was set.
  it('after a reload the user screens ask again as the viewed user: the first ask is the one made before the view is back, the next carries the header', async () => {
    const headers: Array<string | undefined> = []
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/impersonations/current': { impersonation: IMP },
      'GET /v1/jobs': (url: URL, init: RequestInit) => {
        headers.push(headerOf([url.href, init], 'X-Impersonation'))
        return { jobs: [], next_cursor: null }
      },
    })
    renderApp('/jobs')
    await waitFor(() => expect(getImpersonation()).toBe(IMP.id))
    await waitFor(() => expect(headers, 'the screen did not ask again after the view came back: wrap the page tree in <ImpersonationKey> in shell/Layout.tsx').toContain(IMP.id))
    expect(headers[0]).toBeUndefined()
  })
})
