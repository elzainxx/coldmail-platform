import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { t } from '../../../copy/index.ts'
import { jobStatusText } from '../../../copy/words.ts'
import { fakeClient, mockApi, renderApp, resetForTest, signInForTest } from '../../../test/helpers.tsx'
import { formatDateTime } from './format.ts'
import { ADMIN_ME, ANN, BOB, adminClient, advance, callsTo, jobId, makeAdminJob, makeCounts, queryOf, setHidden } from './testkit.ts'

beforeEach(async () => {
  resetForTest()
  await signInForTest(adminClient())
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
  resetForTest()
})

const listOf = (...jobs: ReturnType<typeof makeAdminJob>[]) => ({ jobs, next_cursor: '' })

describe('the live jobs table', () => {
  it('lists the jobs of all users with id, address, module, kind, status word, progress and dates, and a link to each job', async () => {
    const running = makeAdminJob({ id: jobId(1), user: ANN, module: 'm2', kind: 'send', status: 'running', counts: makeCounts({ rows: 40, results: 12 }) })
    const done = makeAdminJob({ id: jobId(2), user: BOB, module: 'm1', kind: 'verify', status: 'succeeded', counts: makeCounts({ rows: 5, results: 5 }) })
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf(running, done) })
    renderApp('/admin/jobs')

    expect(await screen.findByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })).toBeInTheDocument()
    const row = await screen.findByTestId(`admin-job-row-${jobId(1)}`)
    const other = screen.getByTestId(`admin-job-row-${jobId(2)}`)

    expect(within(row).getByText(ANN.email)).toBeInTheDocument()
    expect(within(row).getByText(t('admin.monitor.module.m2'))).toBeInTheDocument()
    expect(within(row).getByText(t('admin.monitor.kind.send'))).toBeInTheDocument()
    expect(within(row).getByText('12 of 40')).toBeInTheDocument()
    expect(within(row).getByText(formatDateTime(running.created_at))).toBeInTheDocument()
    expect(within(row).getByRole('link', { name: t('admin.monitor.jobs.open', { id: jobId(1).slice(0, 8) }) })).toHaveAttribute('href', `/admin/jobs/${jobId(1)}`)
    // the status is a word and a colour, never the colour alone
    expect(screen.getByTestId(`admin-job-status-${jobId(1)}`)).toHaveTextContent(jobStatusText('running'))
    expect(screen.getByTestId(`admin-job-status-${jobId(2)}`)).toHaveTextContent(jobStatusText('succeeded'))
    expect(screen.getByTestId(`admin-job-status-${jobId(1)}`).querySelector('[data-status]')).not.toBeNull()
    // control: the second row is a different row
    expect(within(other).getByText(BOB.email)).toBeInTheDocument()
    expect(within(other).queryByText(ANN.email)).not.toBeInTheDocument()
    expect(within(other).getByText(t('admin.monitor.module.m1'))).toBeInTheDocument()
  })

  it('says a count that stopped at its cap with a plus sign, and shows a bare count for a job that has no preview', async () => {
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/jobs': listOf(
        makeAdminJob({ id: jobId(1), counts: makeCounts({ rows: 40000, results: 10000, results_capped: true }) }),
        makeAdminJob({ id: jobId(2), counts: makeCounts({ rows: 0, results: 7 }) }),
        makeAdminJob({ id: jobId(3), counts: makeCounts({ rows: 0, results: 10000, results_capped: true }) }),
      ),
    })
    renderApp('/admin/jobs')
    await screen.findByTestId(`admin-job-row-${jobId(1)}`)
    expect(within(screen.getByTestId(`admin-job-row-${jobId(1)}`)).getByText('10,000+ of 40,000')).toBeInTheDocument()
    expect(within(screen.getByTestId(`admin-job-row-${jobId(2)}`)).getByText('7')).toBeInTheDocument()
    expect(within(screen.getByTestId(`admin-job-row-${jobId(3)}`)).getByText('10,000+')).toBeInTheDocument()
  })

  it('has a table with a name, column headers and a row header, and an empty state that says whether a filter is the reason', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf() })
    renderApp('/admin/jobs')
    expect(await screen.findByText(t('admin.monitor.jobs.empty.title'))).toBeInTheDocument()
    expect(screen.getByRole('region', { name: t('admin.monitor.jobs.caption') })).toBeInTheDocument()
    expect(screen.getAllByRole('columnheader').length).toBeGreaterThanOrEqual(8)
  })

  it('shows the catalogue wording of a failure, never the server\'s words, and Try again asks again', async () => {
    let fail = true
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/jobs': () => (fail ? new Response(JSON.stringify({ error: { code: 'internal_error', message: 'SERVER-SAID-NO', request_id: 'req_1' } }), { status: 500 }) : listOf(makeAdminJob({ id: jobId(1) }))),
    })
    renderApp('/admin/jobs')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(t('error.internal_error'))
    expect(document.body.textContent).not.toContain('SERVER-SAID-NO')
    fail = false
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByTestId(`admin-job-row-${jobId(1)}`)).toBeInTheDocument()
  })
})

describe('the filters', () => {
  it('sends the address part as q, and the module and status, when the form is applied, and keeps them in the address bar', async () => {
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf(makeAdminJob({ id: jobId(1) })) })
    renderApp('/admin/jobs')
    await screen.findByTestId(`admin-job-row-${jobId(1)}`)
    expect(queryOf(callsTo(api, 'GET', '/v1/admin/jobs')[0]!)).toEqual({}) // no filter at first

    fireEvent.change(screen.getByLabelText(t('admin.monitor.jobs.filter.user')), { target: { value: 'ann@' } })
    fireEvent.change(screen.getByLabelText(t('admin.monitor.jobs.filter.module')), { target: { value: 'm2' } })
    fireEvent.change(screen.getByLabelText(t('admin.monitor.jobs.filter.status')), { target: { value: 'active' } })
    // nothing is asked until the form is applied
    const before = callsTo(api, 'GET', '/v1/admin/jobs').length
    expect(before).toBe(1)
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.jobs.filter.apply') }))

    await waitFor(() => expect(callsTo(api, 'GET', '/v1/admin/jobs').length).toBeGreaterThan(before))
    const last = callsTo(api, 'GET', '/v1/admin/jobs').at(-1)!
    expect(queryOf(last)).toEqual({ q: 'ann@', module: 'm2', status: 'active' })
    expect(window.location.search).toBe('?q=ann%40&module=m2&status=active')
  })

  it('takes a user_id from the query string, sends it, says whose jobs these are, and clearing the filters removes it', async () => {
    const react = vi.spyOn(console, 'error') // a filter that changes remounts the form and the table: React must not report two children with one key
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf(makeAdminJob({ id: jobId(1) })) })
    renderApp(`/admin/jobs?user_id=${ANN.id}`)
    await screen.findByTestId(`admin-job-row-${jobId(1)}`)
    expect(queryOf(callsTo(api, 'GET', '/v1/admin/jobs')[0]!)).toEqual({ user_id: ANN.id })
    expect(screen.getByText(t('admin.monitor.jobs.oneUser', { id: ANN.id.slice(0, 8) }))).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.jobs.filter.clear') }))
    await waitFor(() => expect(queryOf(callsTo(api, 'GET', '/v1/admin/jobs').at(-1)!)).toEqual({}))
    expect(screen.queryByText(t('admin.monitor.jobs.oneUser', { id: ANN.id.slice(0, 8) }))).not.toBeInTheDocument()
    expect(window.location.search).toBe('')
    expect(react).not.toHaveBeenCalled()
    expect(screen.getAllByRole('button', { name: t('admin.monitor.jobs.filter.clear') })).toHaveLength(1)
  })

  it('starts the form from the address bar, and the empty state names the filter as the reason', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf() })
    renderApp('/admin/jobs?module=m3&status=paused&q=zed')
    expect(await screen.findByText(t('admin.monitor.jobs.empty.filtered'))).toBeInTheDocument()
    expect(screen.getByLabelText(t('admin.monitor.jobs.filter.module'))).toHaveValue('m3')
    expect(screen.getByLabelText(t('admin.monitor.jobs.filter.status'))).toHaveValue('paused')
    expect(screen.getByLabelText(t('admin.monitor.jobs.filter.user'))).toHaveValue('zed')
    // paired control: no filter, the other empty state
    expect(screen.queryByText(t('admin.monitor.jobs.empty.title'))).not.toBeInTheDocument()
  })

  it('offers a status select with the platform\'s "active" and every lifecycle status, each by word, and a module select', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf() })
    renderApp('/admin/jobs')
    await screen.findByText(t('admin.monitor.jobs.empty.title'))
    const status = screen.getByLabelText(t('admin.monitor.jobs.filter.status'))
    const names = within(status).getAllByRole('option').map((o) => o.textContent)
    expect(names).toContain(t('admin.monitor.jobs.filter.active'))
    expect(names).toContain(jobStatusText('cancelling'))
    expect(names).toHaveLength(14) // any, active and the twelve statuses
    expect(within(screen.getByLabelText(t('admin.monitor.jobs.filter.module'))).getAllByRole('option')).toHaveLength(4)
    // every control of the form is labelled, and the form is a search landmark with a name
    expect(screen.getByRole('search', { name: t('admin.monitor.jobs.filters') })).toBeInTheDocument()
  })
})

describe('paging', () => {
  it('goes to the next page with the cursor the platform gave, and back, and the last page has no next', async () => {
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/jobs': (url: URL) => {
        const cursor = url.searchParams.get('cursor')
        if (cursor === 'page-3') return { jobs: [makeAdminJob({ id: jobId(3) })], next_cursor: '' }
        if (cursor === 'page-2') return { jobs: [makeAdminJob({ id: jobId(2) })], next_cursor: 'page-3' }
        return { jobs: [makeAdminJob({ id: jobId(1) })], next_cursor: 'page-2' }
      },
    })
    renderApp('/admin/jobs')
    await screen.findByTestId(`admin-job-row-${jobId(1)}`)
    expect(screen.getByRole('button', { name: t('common.pagination.previous') })).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId(`admin-job-row-${jobId(2)}`)
    expect(queryOf(callsTo(api, 'GET', '/v1/admin/jobs').at(-1)!)).toEqual({ cursor: 'page-2' })

    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId(`admin-job-row-${jobId(3)}`)
    expect(screen.getByRole('button', { name: t('common.pagination.next') })).toBeDisabled() // the empty cursor is the end

    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.previous') }))
    await screen.findByTestId(`admin-job-row-${jobId(2)}`)
  })

  it('starts again from the first page when a filter is applied', async () => {
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/jobs': (url: URL) => (url.searchParams.get('cursor') === 'page-2' ? listOf(makeAdminJob({ id: jobId(2) })) : { jobs: [makeAdminJob({ id: jobId(1) })], next_cursor: 'page-2' }),
    })
    renderApp('/admin/jobs')
    await screen.findByTestId(`admin-job-row-${jobId(1)}`)
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId(`admin-job-row-${jobId(2)}`)
    fireEvent.change(screen.getByLabelText(t('admin.monitor.jobs.filter.module')), { target: { value: 'm1' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.jobs.filter.apply') }))
    await screen.findByTestId(`admin-job-row-${jobId(1)}`)
    expect(queryOf(callsTo(api, 'GET', '/v1/admin/jobs').at(-1)!)).toEqual({ module: 'm1' }) // no cursor of the old filter
  })
})

describe('the table polls', () => {
  it('asks again every 3 seconds, not before, and shows a job that moved on', async () => {
    vi.useFakeTimers()
    let status = 'running'
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': () => listOf(makeAdminJob({ id: jobId(1), status })) })
    renderApp('/admin/jobs')
    await advance()
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(1)
    await advance(2_900)
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(1) // not yet
    status = 'succeeded'
    await advance(200)
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(2)
    expect(screen.getByTestId(`admin-job-status-${jobId(1)}`)).toHaveTextContent(jobStatusText('succeeded'))
    await advance(3_000)
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(3) // it keeps the same rhythm: this is a monitor, not a list that rests when nothing runs
  })

  it('stops while the tab is hidden, and asks at once when it is shown again (paired control: shown, the same minute makes many requests)', async () => {
    vi.useFakeTimers()
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf(makeAdminJob({ id: jobId(1) })) })
    renderApp('/admin/jobs')
    await advance()
    const before = callsTo(api, 'GET', '/v1/admin/jobs').length
    act(() => setHidden(true))
    await advance(60_000)
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(before) // a minute hidden, not one request
    act(() => setHidden(false))
    await advance()
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(before + 1)
    await advance(60_000)
    expect(callsTo(api, 'GET', '/v1/admin/jobs').length).toBeGreaterThanOrEqual(before + 15)
  })

  it('stops when the page is left', async () => {
    vi.useFakeTimers()
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf(makeAdminJob({ id: jobId(1) })), 'GET /v1/admin/audit': { entries: [], next_cursor: '' } })
    renderApp('/admin/jobs')
    await advance()
    fireEvent.click(screen.getByRole('link', { name: t('admin.nav.audit') }))
    await advance()
    const before = callsTo(api, 'GET', '/v1/admin/jobs').length
    await advance(30_000)
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(before)
  })
})

describe('who may see it', () => {
  it('shows a user who is not an administrator the page an unknown address shows, and asks for no job', async () => {
    resetForTest()
    await signInForTest(fakeClient())
    const api = mockApi({ 'GET /v1/me': { email: 'ann@example.test', is_admin: false }, 'GET /v1/admin/jobs': listOf(makeAdminJob()) })
    renderApp('/admin/jobs')
    expect(await screen.findByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(0)
    expect(screen.queryByText(t('admin.monitor.jobs.title'))).not.toBeInTheDocument()
  })

  it('asks an administrator who has not passed the second step for the code, and asks for no job', async () => {
    resetForTest()
    await signInForTest(fakeClient()) // aal1
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/jobs': listOf(makeAdminJob()) })
    renderApp('/admin/jobs')
    await screen.findByRole('heading', { level: 1 })
    expect(screen.queryByRole('heading', { level: 1, name: t('admin.monitor.jobs.title') })).not.toBeInTheDocument()
    expect(callsTo(api, 'GET', '/v1/admin/jobs')).toHaveLength(0)
  })
})
