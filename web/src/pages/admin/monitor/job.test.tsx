import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { t } from '../../../copy/index.ts'
import { jobStatusText } from '../../../copy/words.ts'
import { mockApi, renderApp, resetForTest, signInForTest } from '../../../test/helpers.tsx'
import { formatDateTime } from './format.ts'
import { ADMIN_ME, ANN, adminClient, advance, bodyOf, callsTo, jobId, makeAdminEvent, makeAdminJob, makeCounts } from './testkit.ts'

beforeEach(async () => {
  resetForTest()
  await signInForTest(adminClient())
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  resetForTest()
})

const detail = (job = makeAdminJob({ id: jobId(1) }), events = [makeAdminEvent(1)], truncated = false) => ({ job, events, events_truncated: truncated })

describe('a job\'s page', () => {
  it('shows its metadata, counts and history, and links back to the list and to the jobs of the same user', async () => {
    const job = makeAdminJob({
      id: jobId(1),
      status: 'running',
      counts: makeCounts({ rows: 40, units: 38, results: 12, charged: 12, by_state: { sent: 10, bounced: 2 } }),
    })
    mockApi({ ...ADMIN_ME, [`GET /v1/admin/jobs/${jobId(1)}`]: detail(job, [makeAdminEvent(1, { kind: 'created', from_status: null, to_status: null, actor_kind: 'user' }), makeAdminEvent(2)]) })
    renderApp(`/admin/jobs/${jobId(1)}`)

    expect(await screen.findByRole('heading', { level: 1, name: t('admin.monitor.job.title') })).toBeInTheDocument()
    expect(await screen.findByTestId(`admin-job-status-${jobId(1)}`)).toHaveTextContent(jobStatusText('running'))
    expect(screen.getByText(jobId(1))).toBeInTheDocument() // the whole id
    expect(screen.getByRole('link', { name: ANN.email })).toHaveAttribute('href', `/admin/jobs?user_id=${ANN.id}`)
    expect(screen.getByRole('link', { name: t('admin.monitor.job.back') })).toHaveAttribute('href', '/admin/jobs')
    expect(screen.getByText(t('admin.monitor.module.m2'))).toBeInTheDocument()
    expect(screen.getAllByText(formatDateTime(job.started_at)).length).toBeGreaterThanOrEqual(1)

    const counts = screen.getByRole('region', { name: t('admin.monitor.job.counts') })
    expect(within(counts).getByText('38')).toBeInTheDocument() // units
    expect(within(counts).getByText(t('admin.monitor.job.stateCount', { state: 'Sent', n: 10 }))).toBeInTheDocument()
    expect(within(counts).getByText(t('admin.monitor.job.stateCount', { state: 'Bounced', n: 2 }))).toBeInTheDocument()
    expect(within(counts).queryByText(t('admin.monitor.job.capped'))).not.toBeInTheDocument() // paired control for the cap sentence below

    // the history: words for the move and for who made it, never the platform's own text
    const history = screen.getByRole('region', { name: t('admin.monitor.events.caption') })
    expect(within(history).getByText(t('admin.monitor.events.moveText', { from: jobStatusText('confirmed'), to: jobStatusText('running') }))).toBeInTheDocument()
    expect(within(history).getByText(t('admin.monitor.event.by.engine'))).toBeInTheDocument()
    expect(within(history).getByText(t('admin.monitor.event.by.user'))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('SERVER-WORDS-NEVER-SHOWN')
  })

  it('says a count that stopped at its cap is counted up to the cap', async () => {
    const job = makeAdminJob({ id: jobId(1), counts: makeCounts({ rows: 200000, results: 100000, results_capped: true, by_state: {}, charged: 0 }) })
    mockApi({ ...ADMIN_ME, [`GET /v1/admin/jobs/${jobId(1)}`]: detail(job) })
    renderApp(`/admin/jobs/${jobId(1)}`)
    const counts = await screen.findByRole('region', { name: t('admin.monitor.job.counts') })
    expect(within(counts).getByText(t('admin.monitor.job.capped'))).toBeInTheDocument()
    expect(within(counts).getByText('100,000')).toBeInTheDocument()
    expect(within(counts).getByText(t('admin.monitor.job.noResults'))).toBeInTheDocument()
  })

  it('names an administrator in the history by display name, and says when only the newest events are shown', async () => {
    mockApi({
      ...ADMIN_ME,
      [`GET /v1/admin/jobs/${jobId(1)}`]: detail(
        makeAdminJob({ id: jobId(1), status: 'paused', paused_from: 'running' }),
        [makeAdminEvent(5, { actor_kind: 'admin', acting_admin: { id: 'a', display_name: 'Root Admin' }, from_status: 'running', to_status: 'paused' })],
        true,
      ),
    })
    renderApp(`/admin/jobs/${jobId(1)}`)
    expect(await screen.findByText(t('admin.monitor.event.by.admin', { name: 'Root Admin' }))).toBeInTheDocument()
    expect(screen.getByText(t('admin.monitor.events.truncated'))).toBeInTheDocument()
    expect(screen.getByText(t('admin.monitor.job.pausedFrom', { status: jobStatusText('running') }))).toBeInTheDocument()
  })

  it('shows an unknown job as the not-found line of the catalogue', async () => {
    mockApi({ ...ADMIN_ME, [`GET /v1/admin/jobs/${jobId(9)}`]: [404, { error: { code: 'not_found', message: 'x', request_id: 'req_1' } }] })
    renderApp(`/admin/jobs/${jobId(9)}`)
    expect(await screen.findByRole('alert')).toHaveTextContent(t('error.not_found'))
  })

  it('offers View as this user, named for the user', async () => {
    mockApi({ ...ADMIN_ME, [`GET /v1/admin/jobs/${jobId(1)}`]: detail() })
    renderApp(`/admin/jobs/${jobId(1)}`)
    expect(await screen.findByRole('button', { name: t('admin.impersonation.open.aria', { email: ANN.email }) })).toHaveTextContent(t('admin.impersonation.open'))
  })

  it('asks again every 3 seconds while its items move and not at all once it is over', async () => {
    vi.useFakeTimers()
    let status = 'running'
    const api = mockApi({ ...ADMIN_ME, [`GET /v1/admin/jobs/${jobId(1)}`]: () => detail(makeAdminJob({ id: jobId(1), status })) })
    renderApp(`/admin/jobs/${jobId(1)}`)
    await advance()
    const path = `/v1/admin/jobs/${jobId(1)}`
    expect(callsTo(api, 'GET', path)).toHaveLength(1)
    await advance(3_100)
    expect(callsTo(api, 'GET', path)).toHaveLength(2)
    status = 'succeeded'
    await advance(3_000)
    expect(callsTo(api, 'GET', path)).toHaveLength(3)
    expect(screen.getByTestId(`admin-job-status-${jobId(1)}`)).toHaveTextContent(jobStatusText('succeeded'))
    await advance(60_000)
    expect(callsTo(api, 'GET', path)).toHaveLength(3) // finished: a finished job is read once
  })
})

describe('acting for a user', () => {
  const path = `/v1/admin/jobs/${jobId(1)}`
  const buttons = () => screen.getByRole('group', { name: t('admin.monitor.act.label') })

  it('offers only the moves the state allows: a running job that sends can be paused or cancelled', async () => {
    mockApi({ ...ADMIN_ME, [`GET ${path}`]: detail(makeAdminJob({ id: jobId(1), status: 'running', module: 'm2' })) })
    renderApp(`/admin/jobs/${jobId(1)}`)
    await screen.findByRole('group', { name: t('admin.monitor.act.label') })
    expect(within(buttons()).getAllByRole('button').map((b) => b.textContent)).toEqual([t('admin.monitor.act.pause.open'), t('admin.monitor.act.cancel.open')])
  })

  it('offers Resume and Cancel job for a paused job, and nothing for a verification job that is running except Cancel job', async () => {
    mockApi({ ...ADMIN_ME, [`GET ${path}`]: detail(makeAdminJob({ id: jobId(1), status: 'paused', paused_from: 'running' })) })
    renderApp(`/admin/jobs/${jobId(1)}`)
    await screen.findByRole('group', { name: t('admin.monitor.act.label') })
    expect(within(buttons()).getAllByRole('button').map((b) => b.textContent)).toEqual([t('admin.monitor.act.resume.open'), t('admin.monitor.act.cancel.open')])
  })

  it('a verification job that is running has no Pause (paired control for the one above)', async () => {
    mockApi({ ...ADMIN_ME, [`GET ${path}`]: detail(makeAdminJob({ id: jobId(1), status: 'running', module: 'm1', kind: 'verify' })) })
    renderApp(`/admin/jobs/${jobId(1)}`)
    await screen.findByRole('group', { name: t('admin.monitor.act.label') })
    expect(within(buttons()).getAllByRole('button').map((b) => b.textContent)).toEqual([t('admin.monitor.act.cancel.open')])
  })

  it('offers nothing for a finished job and says so', async () => {
    mockApi({ ...ADMIN_ME, [`GET ${path}`]: detail(makeAdminJob({ id: jobId(1), status: 'succeeded' })) })
    renderApp(`/admin/jobs/${jobId(1)}`)
    expect(await screen.findByText(t('admin.monitor.act.none'))).toBeInTheDocument()
    expect(screen.queryByRole('group', { name: t('admin.monitor.act.label') })).not.toBeInTheDocument()
  })

  async function openPause() {
    fireEvent.click(await screen.findByRole('button', { name: t('admin.monitor.act.pause.open') }))
    return screen.findByRole('dialog', { name: t('admin.monitor.act.pause.title') })
  }

  it('asks for a reason first: a blank or short reason is refused in the form and nothing is sent', async () => {
    const api = mockApi({ ...ADMIN_ME, [`GET ${path}`]: detail(), [`POST ${path}/pause`]: { job: makeAdminJob({ status: 'paused' }) } })
    renderApp(`/admin/jobs/${jobId(1)}`)
    const dialog = await openPause()
    const confirm = within(dialog).getByRole('button', { name: t('admin.monitor.act.pause.confirm') })
    fireEvent.click(confirm)
    expect(within(dialog).getByText(t('admin.monitor.reason.tooShort'))).toBeInTheDocument()
    expect(within(dialog).getByLabelText(t('admin.monitor.reason.label'))).toBeInvalid()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: '  ab  ' } })
    expect(within(dialog).queryByText(t('admin.monitor.reason.tooShort'))).not.toBeInTheDocument() // typing clears it
    fireEvent.click(confirm)
    expect(within(dialog).getByText(t('admin.monitor.reason.tooShort'))).toBeInTheDocument() // two characters after trimming
    expect(callsTo(api, 'POST', `${path}/pause`)).toHaveLength(0)
  })

  it('counts the characters of the reason as they are typed', async () => {
    mockApi({ ...ADMIN_ME, [`GET ${path}`]: detail() })
    renderApp(`/admin/jobs/${jobId(1)}`)
    const dialog = await openPause()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'stuck for an hour' } })
    expect(within(dialog).getByText(t('admin.monitor.reason.hint', { count: 17, max: 500, min: 3 }))).toBeInTheDocument()
    expect(within(dialog).getByLabelText(t('admin.monitor.reason.label'))).toHaveAttribute('maxlength', '500')
  })

  it('sends the trimmed reason to the route of the action, shows the new status at once, keeps a line that says what was done, and closes the form', async () => {
    // after the move the page reads the job again; here that read never comes back, so what is on screen is what the move answered
    let afterMove = false
    const api = mockApi({
      ...ADMIN_ME,
      [`GET ${path}`]: async () => {
        if (afterMove) await new Promise(() => {})
        return detail(makeAdminJob({ id: jobId(1), status: 'running', counts: makeCounts({ results: 12, by_state: { sent: 12 }, charged: 12 }) }))
      },
      [`POST ${path}/pause`]: () => {
        afterMove = true
        return { job: makeAdminJob({ id: jobId(1), status: 'paused', paused_from: 'running', counts: makeCounts({ results: 12 }) }) }
      },
    })
    renderApp(`/admin/jobs/${jobId(1)}`)
    expect(await screen.findByTestId(`admin-job-status-${jobId(1)}`)).toHaveTextContent(jobStatusText('running'))
    const dialog = await openPause()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: '  customer asked us to hold it  ' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.monitor.act.pause.confirm') }))

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(bodyOf(callsTo(api, 'POST', `${path}/pause`)[0]!)).toEqual({ reason: 'customer asked us to hold it' })
    expect(screen.getByTestId(`admin-job-status-${jobId(1)}`)).toHaveTextContent(jobStatusText('paused'))
    // the line stays on the screen, in a live region
    expect(screen.getByText(t('admin.monitor.act.pause.done')).getAttribute('role')).toBe('status')
    // what the summary answer left out (the outcomes) is kept until the page reads the job again
    expect(screen.getByText(t('admin.monitor.job.stateCount', { state: 'Sent', n: 12 }))).toBeInTheDocument()
    // and the buttons now follow the new state
    expect(within(buttons()).getAllByRole('button').map((b) => b.textContent)).toEqual([t('admin.monitor.act.resume.open'), t('admin.monitor.act.cancel.open')])
    // the page asks for the job again, because the move wrote an event
    await waitFor(() => expect(callsTo(api, 'GET', path).length).toBeGreaterThanOrEqual(2))
  })

  it('Cancel job asks in its own words and posts to the cancel route', async () => {
    let afterMove = false
    const api = mockApi({
      ...ADMIN_ME,
      [`GET ${path}`]: async () => {
        if (afterMove) await new Promise(() => {})
        return detail(makeAdminJob({ id: jobId(1), status: 'running' }))
      },
      [`POST ${path}/cancel`]: () => {
        afterMove = true
        return { job: makeAdminJob({ id: jobId(1), status: 'cancelling' }) }
      },
    })
    renderApp(`/admin/jobs/${jobId(1)}`)
    fireEvent.click(await screen.findByRole('button', { name: t('admin.monitor.act.cancel.open') }))
    const dialog = await screen.findByRole('dialog', { name: t('admin.monitor.act.cancel.title') })
    expect(within(dialog).getByText(t('admin.monitor.act.cancel.description'))).toBeInTheDocument()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'abuse report 4411' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.monitor.act.cancel.confirm') }))
    await waitFor(() => expect(callsTo(api, 'POST', `${path}/cancel`)).toHaveLength(1))
    expect(callsTo(api, 'POST', `${path}/pause`)).toHaveLength(0)
    expect(await screen.findByText(t('admin.monitor.act.cancel.done'))).toBeInTheDocument()
    expect(screen.getByTestId(`admin-job-status-${jobId(1)}`)).toHaveTextContent(jobStatusText('cancelling'))
  })

  it('shows a conflict in the form in the words of its reason, keeps the job as it was, and leaves the form open', async () => {
    mockApi({
      ...ADMIN_ME,
      [`GET ${path}`]: detail(makeAdminJob({ id: jobId(1), status: 'paused', paused_from: 'running' })),
      [`POST ${path}/resume`]: [409, { error: { code: 'conflict', message: 'x', request_id: 'req_1', details: { reason: 'not_paused' } } }],
    })
    renderApp(`/admin/jobs/${jobId(1)}`)
    fireEvent.click(await screen.findByRole('button', { name: t('admin.monitor.act.resume.open') }))
    const dialog = await screen.findByRole('dialog', { name: t('admin.monitor.act.resume.title') })
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'customer is ready' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.monitor.act.resume.confirm') }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(t('error.conflict.not_paused'))
    expect(screen.getByTestId(`admin-job-status-${jobId(1)}`)).toHaveTextContent(jobStatusText('paused'))
    expect(screen.queryByText(t('admin.monitor.act.resume.done'))).not.toBeInTheDocument()
    // a different word is a different sentence
    expect(t('error.conflict.not_paused')).not.toBe(t('error.conflict.start_deadline_passed'))
  })

  it('shows the platform\'s own refusal of a missing reason under the field', async () => {
    mockApi({
      ...ADMIN_ME,
      [`GET ${path}`]: detail(),
      [`POST ${path}/pause`]: [400, { error: { code: 'reason_required', message: 'x', request_id: 'req_1' } }],
    })
    renderApp(`/admin/jobs/${jobId(1)}`)
    const dialog = await openPause()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'because' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.monitor.act.pause.confirm') }))
    await waitFor(() => expect(within(dialog).getByLabelText(t('admin.monitor.reason.label'))).toBeInvalid())
    expect(within(dialog).getByText(t('error.reason_required'))).toBeInTheDocument()
  })

  it('cannot be posted twice: a second click and a second Enter while the first is out send nothing more', async () => {
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    const api = mockApi({
      ...ADMIN_ME,
      [`GET ${path}`]: detail(),
      [`POST ${path}/pause`]: async () => {
        await held
        return { job: makeAdminJob({ id: jobId(1), status: 'paused' }) }
      },
    })
    renderApp(`/admin/jobs/${jobId(1)}`)
    const dialog = await openPause()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'hold it please' } })
    const confirm = within(dialog).getByRole('button', { name: t('admin.monitor.act.pause.confirm') })
    fireEvent.click(confirm)
    await waitFor(() => expect(confirm).toHaveAttribute('aria-busy', 'true'))
    fireEvent.click(confirm)
    fireEvent.submit(dialog.querySelector('form') as HTMLFormElement)
    expect(within(dialog).getByRole('button', { name: t('admin.monitor.reason.back') })).toBeDisabled()
    release()
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(callsTo(api, 'POST', `${path}/pause`)).toHaveLength(1)
  })

  it('closes with Go back and forgets the reason, and Escape does the same', async () => {
    const api = mockApi({ ...ADMIN_ME, [`GET ${path}`]: detail() })
    renderApp(`/admin/jobs/${jobId(1)}`)
    let dialog = await openPause()
    fireEvent.change(within(dialog).getByLabelText(t('admin.monitor.reason.label')), { target: { value: 'something typed' } })
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.monitor.reason.back') }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    dialog = await openPause()
    expect(within(dialog).getByLabelText(t('admin.monitor.reason.label'))).toHaveValue('')
    fireEvent.keyDown(dialog, { key: 'Escape' })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(callsTo(api, 'POST', `${path}/pause`)).toHaveLength(0)
  })
})
