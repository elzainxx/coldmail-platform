// The top of a job page (the way back, the meta line, the title, the file), the four tiles above its results, and which comes first, the summary or the results.
import { fireEvent, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Job, JobResult } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { mockApi, renderApp, resetForTest, signInForTest } from '../../test/helpers.tsx'
import { metaText } from './JobDetailPage.tsx'
import { makeJob, makePreview, makeResult } from './fixtures.ts'
import { formatDateTime } from './format.ts'
import { tilesFor } from './tiles.ts'

vi.mock('../../api/download.ts', () => ({ saveBlob: vi.fn() }))

const ME = { 'GET /v1/me': { email: 'ann@example.test' } }

beforeEach(async () => {
  resetForTest()
  await signInForTest()
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
  resetForTest()
})

function api(job: Job, results: JobResult[], next: string | null = null) {
  return mockApi({
    ...ME,
    [`GET /v1/jobs/${job.id}`]: { job },
    [`GET /v1/jobs/${job.id}/events`]: { events: [], next_after: null },
    [`GET /v1/jobs/${job.id}/results`]: { results, next_cursor: next },
  } as Parameters<typeof mockApi>[0])
}

async function openJob(job: Job) {
  renderApp(`/jobs/${job.id}`)
  await screen.findByTestId(`job-status-${job.id}`)
}

const group = () => screen.getByRole('group', { name: t('jobs.tiles.label') })
/** One tile: its word, its count and the line that says what it means. */
function tile(word: string): { count: string; meaning: string } {
  const dl = within(group()).getByText(word, { selector: 'dt' }).closest('dl') as HTMLElement
  const [count, meaning] = within(dl).getAllByRole('definition')
  return { count: count?.textContent ?? '', meaning: meaning?.textContent ?? '' }
}
const follows = (a: Node, b: Node) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING)

describe('the line above the title of a job', () => {
  it('says its kind, when it finished and how many addresses, joined by a dot', () => {
    const job = makeJob({ module: 'm1', preview: makePreview({ rows: 1204 }) })
    expect(metaText(job)).toBe(`${t('jobs.kind.m1')} · ${t('jobs.meta.finished', { date: formatDateTime(job.finished_at) })} · 1,204 addresses`)
  })

  it('says when it started, or was created, for a job that has not finished', () => {
    expect(metaText(makeJob({ finished_at: null }))).toContain(t('jobs.meta.started', { date: '' }).trim())
    expect(metaText(makeJob({ finished_at: null, started_at: null }))).toContain(t('jobs.meta.created', { date: '' }).trim())
  })

  it('leaves a date it cannot read out, and a job with no preview says it is not counted yet', () => {
    const text = metaText(makeJob({ finished_at: 'not a time', started_at: null, created_at: 'also not', preview: null }))
    expect(text).toBe(`${t('jobs.kind.m1')} · ${t('jobs.count.none')}`)
  })
})

describe('the top of the job page', () => {
  it('has the way back, the meta line above the one title, and the file of the results beside it', async () => {
    const job = makeJob({ module: 'm2', preview: makePreview({ rows: 12 }) })
    api(job, [makeResult(1)])
    await openJob(job)
    const title = screen.getByRole('heading', { level: 1, name: t('jobs.detail.title') })
    const header = title.closest('header') as HTMLElement
    expect(within(header).getByRole('link', { name: t('jobs.detail.back') })).toHaveAttribute('href', '/jobs')
    expect(within(header).getByText(metaText(job))).toBeInTheDocument()
    expect(within(header).getByRole('button', { name: t('jobs.csv.button') })).toBeInTheDocument()
    // the meta line is above the title, the way back above it
    expect(follows(within(header).getByText(metaText(job)), title)).toBe(true)
    expect(follows(within(header).getByRole('link', { name: t('jobs.detail.back') }), within(header).getByText(metaText(job)))).toBe(true)
    // there is one file button on the page, and no action the page did not have before
    expect(screen.getAllByRole('button', { name: t('jobs.csv.button') })).toHaveLength(1)
    expect(screen.queryByRole('button', { name: /send to these/i })).not.toBeInTheDocument()
  })

  it('a draft has no file and no tiles: nothing has been started', async () => {
    const job = makeJob({ status: 'draft', started_at: null, finished_at: null })
    mockApi({ ...ME, [`GET /v1/jobs/${job.id}`]: { job }, [`GET /v1/jobs/${job.id}/events`]: { events: [], next_after: null } } as Parameters<typeof mockApi>[0])
    await openJob(job)
    expect(screen.queryByRole('button', { name: t('jobs.csv.button') })).not.toBeInTheDocument()
    expect(screen.queryByRole('group', { name: t('jobs.tiles.label') })).not.toBeInTheDocument()
  })
})

describe('the four tiles of a verification', () => {
  const results = [
    makeResult(1, { state: 'valid' }),
    makeResult(2, { state: 'valid' }),
    makeResult(3, { state: 'risky' }),
    makeResult(4, { state: 'invalid' }),
    makeResult(5, { state: 'invalid' }),
    makeResult(6, { state: 'invalid' }),
    makeResult(7, { origin: 'platform', state: 'malformed', reason: 'no_at', decision: 'free', unit: null }),
  ]

  it('counts valid, risky, invalid and unknown from the results, each with the word and a line that says what it means', async () => {
    const job = makeJob({ module: 'm1' })
    api(job, results)
    await openJob(job)
    await screen.findByTestId('results-row-7')
    expect(within(group()).getAllByRole('term').map((el) => el.textContent)).toEqual([t('common.resultState.valid'), t('common.resultState.risky'), t('common.resultState.invalid'), t('common.resultState.unknown')])
    expect(tile('Valid')).toEqual({ count: '2', meaning: t('jobs.tile.valid') })
    expect(tile('Risky')).toEqual({ count: '1', meaning: t('jobs.tile.risky') })
    expect(tile('Invalid')).toEqual({ count: '3', meaning: t('jobs.tile.invalid') })
    expect(tile('Unknown')).toEqual({ count: '0', meaning: t('jobs.tile.unknown') }) // control: a verdict with no result is a zero, not a missing tile
  })

  it('does not change with the filter of the table: the tiles count the page, the filter only narrows the rows', async () => {
    const job = makeJob({ module: 'm1' })
    api(job, results)
    await openJob(job)
    await screen.findByTestId('results-row-7')
    fireEvent.change(screen.getByLabelText(t('jobs.results.filter.label')), { target: { value: 'invalid' } })
    expect(screen.getAllByTestId(/^results-row-/)).toHaveLength(3) // the table narrowed
    expect(tile('Valid').count).toBe('2')
    expect(tile('Invalid').count).toBe('3')
  })

  it('says the counts are for this page when the job has more pages, and says nothing when the page is the whole job', async () => {
    const job = makeJob({ module: 'm1' })
    api(job, results, 'next-page')
    await openJob(job)
    expect(await screen.findByText(t('jobs.tiles.pageNote'))).toBeInTheDocument()
  })

  it('has no such note for a job whose results are all on one page', async () => {
    const job = makeJob({ module: 'm1' })
    api(job, results)
    await openJob(job)
    await screen.findByTestId('results-row-7')
    expect(screen.queryByText(t('jobs.tiles.pageNote'))).not.toBeInTheDocument()
  })

  it('shows a dot of the colour of the verdict beside each word (the word is always there)', async () => {
    const job = makeJob({ module: 'm1' })
    api(job, results)
    await openJob(job)
    await screen.findByTestId('results-row-7')
    const dots = [...group().querySelectorAll('[data-dot]')].map((d) => d.getAttribute('data-dot'))
    expect(dots).toEqual(['valid', 'risky', 'invalid', 'unknown'])
  })
})

describe('the four tiles of a send', () => {
  it('counts sent, bounced, failed and skipped; a failure of ours counts as failed, and every row that was left out counts as skipped', async () => {
    const job = makeJob({ module: 'm2' })
    api(job, [
      makeResult(1, { state: 'sent' }),
      makeResult(2, { state: 'sent' }),
      makeResult(3, { state: 'sent' }),
      makeResult(4, { state: 'bounced' }),
      makeResult(5, { state: 'failed' }),
      makeResult(6, { state: 'infrastructure_failure' }),
      makeResult(7, { state: 'suppressed' }),
      makeResult(8, { state: 'missing_field', reason: 'first_name' }),
    ])
    await openJob(job)
    await screen.findByTestId('results-row-8')
    expect(within(group()).getAllByRole('term').map((el) => el.textContent)).toEqual([t('common.resultState.sent'), t('common.resultState.bounced'), t('common.resultState.failed'), t('jobs.tile.skippedWord')])
    expect(tile('Sent').count).toBe('3')
    expect(tile('Bounced').count).toBe('1')
    expect(tile('Failed').count).toBe('2')
    expect(tile('Skipped')).toEqual({ count: '2', meaning: t('jobs.tile.skipped') })
  })

  it('tilesFor adds every result to exactly one tile of a send (nothing is counted twice, nothing is lost)', () => {
    const states = ['sent', 'bounced', 'failed', 'infrastructure_failure', 'pool_exhausted', 'smtp_login_rejected', 'suppressed', 'missing_field', 'excluded', 'duplicate', 'malformed', 'cancelled', 'unrenderable']
    const tiles = tilesFor('m3', states.map((state) => ({ state })))
    expect(tiles.reduce((n, tl) => n + tl.count, 0)).toBe(states.length)
    expect(tiles.map((tl) => tl.count)).toEqual([1, 1, 4, 7])
    // paired control: a verification counts only its four verdicts
    expect(tilesFor('m1', states.map((state) => ({ state }))).reduce((n, tl) => n + tl.count, 0)).toBe(0)
  })
})

describe('which comes first, the summary or the results', () => {
  const headings = () => ({
    summary: screen.getByRole('heading', { name: t('jobs.detail.summary') }),
    results: screen.getByRole('heading', { name: t('jobs.results.title') }),
    history: screen.getByRole('heading', { name: t('jobs.history.title') }),
  })

  it('a job that is on its way shows its summary (status, progress, controls) first, then its results, then its history', async () => {
    const job = makeJob({ module: 'm2', status: 'running', finished_at: null })
    api(job, [makeResult(1, { state: 'sent' })])
    await openJob(job)
    const h = headings()
    expect(follows(h.summary, h.results)).toBe(true)
    expect(follows(h.results, h.history)).toBe(true)
  })

  it('a job that is over shows its results (the tiles and the table) first, then its summary, then its history', async () => {
    const job = makeJob({ module: 'm2', status: 'succeeded' })
    api(job, [makeResult(1, { state: 'sent' })])
    await openJob(job)
    await screen.findByTestId('results-row-1')
    const h = headings()
    expect(follows(h.results, h.summary)).toBe(true)
    expect(follows(h.summary, h.history)).toBe(true)
    expect(follows(group(), h.summary)).toBe(true) // and the tiles are at the top of the results
  })

  it('a draft shows its summary and its history only', async () => {
    const job = makeJob({ status: 'draft', started_at: null, finished_at: null })
    mockApi({ ...ME, [`GET /v1/jobs/${job.id}`]: { job }, [`GET /v1/jobs/${job.id}/events`]: { events: [], next_after: null } } as Parameters<typeof mockApi>[0])
    await openJob(job)
    expect(screen.getByRole('heading', { name: t('jobs.detail.summary') })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: t('jobs.results.title') })).not.toBeInTheDocument()
  })
})

describe('the progress of a running job', () => {
  it.each([
    ['m1', 'accent'],
    ['m2', 'graphite'],
    ['m3', 'graphite'],
  ] as const)('is the accent for a verification and graphite for a send (%s: %s)', async (module, tone) => {
    const job = makeJob({ module, status: 'running', finished_at: null, preview: makePreview({ rows: 10 }) })
    api(job, [makeResult(1), makeResult(2)])
    await openJob(job)
    const bar = await screen.findByRole('progressbar', { name: t('jobs.progress.label') })
    expect(bar.firstElementChild).toHaveAttribute('data-tone', tone)
    expect(bar).toHaveAttribute('aria-valuenow', '2')
    expect(bar).toHaveAttribute('aria-valuemax', '10')
  })
})
