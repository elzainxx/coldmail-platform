// New work is paused (Phase 8: the panic switch, or the kill switch of a module): the calm banner on the job screens, Start and Resume switched off for the paused kind of job (drafts, previews,
// "start over", pause and cancel still work), the platform's own refusal (`503 platform_halted`) in words, and the banner going away when the pause is over. GET /v1/me says which kinds of job
// are paused and nothing else. The app is real (router, shell, session); the API is a fake.
import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Job } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { mockApi, renderApp, resetForTest, signInForTest } from '../../test/helpers.tsx'
import { makeJob } from '../jobs/fixtures.ts'
import { HALTED_POLL_MS } from '../jobs/useHalted.ts'
import { confirmResult, csvFile, job } from './testing/fixtures.ts'

beforeEach(async () => {
  resetForTest()
  await signInForTest()
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

type Routes = Record<string, unknown>

/** What `GET /v1/me` answers now: a test changes it to play the platform lifting the pause. */
let me: Record<string, unknown>
const paused = (modules: string[]) => ({ email: 'person@example.test', halted: modules.length > 0, halted_modules: modules })

const posts = (fn: ReturnType<typeof mockApi>, path: string) =>
  (fn.mock.calls as Array<[string, RequestInit]>).filter(([url, init]) => init?.method === 'POST' && new URL(url, 'http://app.test').pathname === path)
const meCalls = (fn: ReturnType<typeof mockApi>) => (fn.mock.calls as Array<[string, RequestInit]>).filter(([url, init]) => (init?.method ?? 'GET') === 'GET' && new URL(url, 'http://app.test').pathname === '/v1/me').length

const LIST = 'Name,work mail,City\nAnn,a@x.test,Paris\nBo,b@x.test,Rome\n'

function platform(over: Routes = {}): Routes {
  return {
    'GET /v1/me': () => me,
    'GET /v1/settings': { vendor_fallback_opt_out: false },
    'POST /v1/jobs': [201, { job: job({ status: 'draft', preview: null }) }],
    'POST /v1/jobs/job-1/preview': { job: job() },
    'POST /v1/jobs/job-1/confirm': () => confirmResult(job()),
    'POST /v1/jobs/job-1/discard': { job: job({ status: 'cancelled' }) },
    ...over,
  }
}

async function toStart(routes: Routes = platform()) {
  const fn = mockApi(routes as Parameters<typeof mockApi>[0])
  renderApp('/new/verify')
  await screen.findByRole('heading', { level: 1, name: t('newjob.verify.title') })
  fireEvent.change(screen.getByLabelText(t('newjob.csv.file')), { target: { files: [csvFile(LIST)] } })
  await screen.findByLabelText(t('newjob.columns.address'))
  fireEvent.click(screen.getByRole('button', { name: t('newjob.verify.check') }))
  await screen.findByRole('heading', { name: t('newjob.preview.title') })
  return fn
}
const start = () => screen.getByRole('button', { name: t('newjob.confirm.submitNow') })

describe('starting a job while new work is paused for its kind', () => {
  it('shows the calm banner, switches Start off, and sends nothing when it is pressed; the preview and "start over" still work', async () => {
    me = paused(['m1'])
    const fn = await toStart()
    const banner = await screen.findByTestId('halted-banner')
    expect(banner).toHaveTextContent(t('jobs.halted.title'))
    expect(banner).toHaveTextContent(t('jobs.halted.prepare'))
    expect(banner).toHaveAttribute('role', 'status')
    expect(start()).toBeDisabled()
    expect(start()).toHaveAttribute('aria-describedby', banner.id)
    fireEvent.click(start())
    expect(posts(fn, '/v1/jobs/job-1/confirm')).toHaveLength(0)
    // what is still possible: the preview is on screen and the draft can be let go
    expect(screen.getByRole('heading', { name: t('newjob.preview.title') })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: t('newjob.csv.change') })).toBeEnabled()
    // never why, never who, never a switch
    expect(document.body.textContent).not.toMatch(/panic|kill switch|halted|platform_halted/i)
  })

  it('shows nothing and starts the job when nothing is paused, or when only another kind of job is (paired controls)', async () => {
    me = paused([])
    let fn = await toStart()
    expect(screen.queryByTestId('halted-banner')).not.toBeInTheDocument()
    expect(start()).toBeEnabled()
    fireEvent.click(start())
    await waitFor(() => expect(posts(fn, '/v1/jobs/job-1/confirm')).toHaveLength(1))
    cleanup()
    resetForTest()
    await signInForTest()
    me = paused(['m2', 'm3']) // a verification job is module 1's
    fn = await toStart()
    expect(screen.queryByTestId('halted-banner')).not.toBeInTheDocument()
    expect(start()).toBeEnabled()
  })

  it('shows nothing when GET /v1/me cannot be read (the platform refuses a paused confirm whatever the screen shows)', async () => {
    const fn = await toStart(platform({ 'GET /v1/me': () => new Response('{}', { status: 500 }) }))
    expect(screen.queryByTestId('halted-banner')).not.toBeInTheDocument()
    expect(start()).toBeEnabled()
    expect(meCalls(fn)).toBeGreaterThan(0)
  })

  it('answers the platform\'s refusal in words, reads GET /v1/me again, and then shows the banner and switches Start off', async () => {
    me = paused([]) // the screen does not know yet
    const fn = await toStart(
      platform({
        'POST /v1/jobs/job-1/confirm': () => {
          me = paused(['m1']) // the switch was thrown a moment ago
          return new Response(JSON.stringify({ error: { code: 'platform_halted', message: 'SERVER-SAID', request_id: 'req_0123456789abcdef0123456789abcdef' } }), { status: 503, headers: { 'Retry-After': '30' } })
        },
      }),
    )
    expect(start()).toBeEnabled()
    const before = meCalls(fn)
    fireEvent.click(start())
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(t('error.platform_halted'))
    expect(document.body.textContent).not.toContain('SERVER-SAID')
    await waitFor(() => expect(meCalls(fn)).toBeGreaterThan(before))
    expect(await screen.findByTestId('halted-banner')).toBeInTheDocument()
    expect(start()).toBeDisabled()
  })

  it('goes away by itself when the pause is over: the banner leaves and Start is on again, without a reload', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    me = paused(['m1'])
    const fn = await toStart()
    await screen.findByTestId('halted-banner')
    expect(HALTED_POLL_MS).toBe(30_000)
    me = paused([])
    const before = meCalls(fn)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(HALTED_POLL_MS - 5_000)
    })
    expect(screen.getByTestId('halted-banner')).toBeInTheDocument() // control: not before the interval
    await act(async () => {
      await vi.advanceTimersByTimeAsync(6_000)
    })
    await waitFor(() => expect(meCalls(fn)).toBeGreaterThan(before))
    await waitFor(() => expect(screen.queryByTestId('halted-banner')).not.toBeInTheDocument())
    expect(start()).toBeEnabled()
  })
})

describe('a job that is already on its way while new work is paused', () => {
  const JOB = (id: string) => `GET /v1/jobs/${id}`

  async function open(over: Partial<Job>, modules: string[]) {
    me = paused(modules)
    const j = makeJob({ finished_at: null, ...over })
    const fn = mockApi({
      'GET /v1/me': () => me,
      [JOB(j.id)]: () => ({ job: j }),
      [`GET /v1/jobs/${j.id}/events`]: { events: [], next_after: null },
      [`GET /v1/jobs/${j.id}/results`]: { results: [], next_cursor: null },
      [`POST /v1/jobs/${j.id}/resume`]: () => new Response(JSON.stringify({ error: { code: 'platform_halted', message: 'SERVER-SAID', request_id: 'req_0123456789abcdef0123456789abcdef' } }), { status: 503, headers: { 'Retry-After': '30' } }),
    } as Parameters<typeof mockApi>[0])
    renderApp(`/jobs/${j.id}`)
    await screen.findByTestId(`job-status-${j.id}`)
    return { fn, j }
  }

  it('a paused job of a paused kind: the banner, Resume off, Cancel still on', async () => {
    const { fn, j } = await open({ status: 'paused', paused_from: 'running', module: 'm2' }, ['m2'])
    const banner = await screen.findByTestId('halted-banner')
    expect(banner).toHaveTextContent(t('jobs.halted.resume'))
    const resume = screen.getByRole('button', { name: t('jobs.control.resume') })
    expect(resume).toBeDisabled()
    expect(resume).toHaveAttribute('aria-describedby', banner.id)
    expect(screen.getByRole('button', { name: t('jobs.control.cancel') })).toBeEnabled()
    fireEvent.click(resume)
    expect(posts(fn, `/v1/jobs/${j.id}/resume`)).toHaveLength(0)
  })

  it('says a job waiting to start will start by itself, and a running job carries on by itself; Pause and Cancel still work', async () => {
    await open({ status: 'scheduled', module: 'm3' }, ['m3'])
    expect(await screen.findByTestId('halted-banner')).toHaveTextContent(t('jobs.halted.waiting'))
    expect(screen.getByRole('button', { name: t('jobs.control.pause') })).toBeEnabled()
    expect(screen.getByRole('button', { name: t('jobs.control.cancel') })).toBeEnabled()
  })

  it('says a running job carries on by itself', async () => {
    await open({ status: 'running', module: 'm2' }, ['m2'])
    expect(await screen.findByTestId('halted-banner')).toHaveTextContent(t('jobs.halted.running'))
    expect(screen.getByRole('button', { name: t('jobs.control.cancel') })).toBeEnabled()
  })

  it('says nothing on a job that has finished, although its kind is paused (the paired controls are the two tests below)', async () => {
    await open({ status: 'succeeded', module: 'm2' }, ['m2'])
    await waitFor(() => expect(screen.queryByTestId('halted-banner')).not.toBeInTheDocument())
  })

  it('shows nothing, and Resume is on, when nothing is paused', async () => {
    await open({ status: 'paused', paused_from: 'running', module: 'm2' }, [])
    expect(screen.queryByTestId('halted-banner')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: t('jobs.control.resume') })).toBeEnabled()
  })

  it('shows nothing for a job of a kind that is not paused', async () => {
    await open({ status: 'paused', paused_from: 'running', module: 'm2' }, ['m1', 'm3'])
    expect(screen.queryByTestId('halted-banner')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: t('jobs.control.resume') })).toBeEnabled()
  })

  it('answers the platform\'s refusal of a resume in words and then shows the banner', async () => {
    const { fn, j } = await open({ status: 'paused', paused_from: 'running', module: 'm2' }, [])
    me = paused(['m2'])
    fireEvent.click(screen.getByRole('button', { name: t('jobs.control.resume') }))
    await waitFor(() => expect(posts(fn, `/v1/jobs/${j.id}/resume`)).toHaveLength(1))
    expect(await screen.findByText(t('error.platform_halted'))).toBeInTheDocument()
    expect(await screen.findByTestId('halted-banner')).toHaveTextContent(t('jobs.halted.resume'))
    expect(document.body.textContent).not.toContain('SERVER-SAID')
    expect(within(screen.getByTestId('halted-banner')).queryByText(/switch/i)).not.toBeInTheDocument()
  })
})
