// The look of the dashboard (the reskin): the greeting by the local hour with the date line, the two actions at the right, the balance strip of three cells joined by hairline gutters, the jobs in
// progress as rows of one card and the finished ones as cards. The behaviour of the page (what it loads, what it says of each balance and job, the polling) is dashboard.test.tsx; what a spec of the
// browser suite queries (the h1 named Dashboard, balance-m1 to m3, job-row and job-status ids, the figures and their words) is asserted again here by role, name and test id.
import { screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Balances, Job } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { mockApi, renderApp, resetForTest, signInForTest } from '../../test/helpers.tsx'
import { jobId, makeJob, makePreview } from '../jobs/fixtures.ts'
import { dateLine, greetingKey } from './DashboardPage.tsx'

beforeEach(async () => {
  resetForTest()
  await signInForTest()
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  resetForTest()
})

const BALANCES: Balances = {
  modules: { m1: { available: 1000, reserved: 25 }, m2: { available: 70, reserved: 5 } },
  m3: { enabled: true, until: '2026-12-31T12:00:00Z', state: 'active' },
}

function dashboardApi(opts: { active?: Job[]; newest?: Job[] } = {}) {
  const active = opts.active ?? []
  const newest = opts.newest ?? active
  return mockApi({
    'GET /v1/me': { email: 'ann@example.test' },
    'GET /v1/balances': () => BALANCES,
    'GET /v1/jobs': (url: URL) => ({ jobs: url.searchParams.get('status') === 'active' ? active : newest, next_cursor: null }),
  } as Parameters<typeof mockApi>[0])
}

/** Only the clock's Date is faked: the promises and timers of the page keep running. */
function atLocalHour(hour: number) {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date(2026, 11, 1, hour, 30))
}

describe('the greeting', () => {
  it('is morning from five until noon, afternoon until six in the evening, and evening after that and through the night (the edges both ways)', () => {
    const word = (hour: number) => t(greetingKey(hour))
    expect([4, 5, 11, 12, 17, 18, 23, 0].map(word)).toEqual([
      'Good evening.',
      'Good morning.',
      'Good morning.',
      'Good afternoon.',
      'Good afternoon.',
      'Good evening.',
      'Good evening.',
      'Good evening.',
    ])
  })

  it.each([
    [9, 'Good morning.'],
    [14, 'Good afternoon.'],
    [21, 'Good evening.'],
  ])('the page greets at %i o\'clock with "%s", in the local day, over the date line', async (hour, words) => {
    atLocalHour(hour)
    dashboardApi()
    renderApp('/')
    const greeting = await screen.findByTestId('dashboard-greeting')
    expect(greeting).toHaveTextContent(words)
    expect(greeting.className).toContain('font-serif')
    // the date line is the local day, machine-readable and in words, and the one h1 is still the name of the page
    const main = screen.getByRole('main')
    expect(within(main).getByText('Tuesday, December 1')).toHaveAttribute('datetime', '2026-12-01')
    expect(within(main).getAllByRole('heading', { level: 1 })).toHaveLength(1)
    expect(within(main).getByRole('heading', { level: 1, name: t('dashboard.title') })).toBeInTheDocument()
    // paired control: the other two greetings are not there
    for (const other of ['Good morning.', 'Good afternoon.', 'Good evening.'].filter((w) => w !== words)) expect(main.textContent).not.toContain(other)
  })

  it('writes the local day of the week and the month in words', () => {
    expect(dateLine(new Date(2026, 10, 30, 8))).toBe('Monday, November 30')
    expect(dateLine(new Date(2026, 11, 1, 23, 59))).toBe('Tuesday, December 1')
  })
})

describe('the two actions', () => {
  it('are at the top of the page: Verify a list (to the verify screen) and New campaign (to the send screen), in that order, outside every section', async () => {
    dashboardApi()
    renderApp('/')
    const verify = await screen.findByRole('link', { name: t('dashboard.action.verify') })
    const campaign = screen.getByRole('link', { name: t('dashboard.action.campaign') })
    expect(t('dashboard.action.verify')).toBe('Verify a list')
    expect(t('dashboard.action.campaign')).toBe('New campaign')
    expect(verify).toHaveAttribute('href', '/new/verify')
    expect(campaign).toHaveAttribute('href', '/new/send')
    expect(verify.compareDocumentPosition(campaign) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(verify.closest('section'), 'a button of the page header, not of a part of the page').toBeNull()
    expect(campaign.closest('section')).toBeNull()
    // the same two pages the navigation leads to
    const nav = screen.getByRole('navigation', { name: t('common.nav.label') })
    expect(within(nav).getByRole('link', { name: t('common.nav.newVerify') })).toHaveAttribute('href', '/new/verify')
    expect(within(nav).getByRole('link', { name: t('common.nav.newSend') })).toHaveAttribute('href', '/new/send')
  })
})

describe('the balance strip', () => {
  it('is one card of three cells, in the order verification, managed sending, your own accounts, under the Your balances heading', async () => {
    dashboardApi()
    renderApp('/')
    const m1 = await screen.findByTestId('balance-m1')
    const m2 = screen.getByTestId('balance-m2')
    const m3 = screen.getByTestId('balance-m3')
    // one grid holds the three, and the gap between them is 1 px of the hairline colour
    expect(m2.parentElement).toBe(m1.parentElement)
    expect(m3.parentElement).toBe(m1.parentElement)
    expect(m1.parentElement?.className).toContain('gap-px')
    expect(m1.parentElement?.className).toContain('bg-hairline')
    expect([...(m1.parentElement?.children ?? [])]).toEqual([m1, m2, m3])
    const section = screen.getByRole('heading', { level: 2, name: t('dashboard.balances.title') }).closest('section') as HTMLElement
    expect(within(section).getByTestId('balance-m1')).toBe(m1)
    expect(within(section).getByText(t('dashboard.balance.reservedHint'))).toBeInTheDocument()
  })

  it('sets the available credits as a serif figure in tabular numbers, with their word, and what is set aside beneath it', async () => {
    dashboardApi()
    renderApp('/')
    const m1 = await screen.findByTestId('balance-m1')
    const figure = within(m1).getByText('1,000 credits')
    expect(figure.tagName).toBe('DD')
    expect(figure.className).toContain('font-serif')
    expect(figure.className).toContain('tabular-nums')
    // the label sits right before it, and the set-aside line follows, as the specs read the card (a label, then a number of credits)
    expect(m1.innerHTML.indexOf(t('dashboard.balance.available'))).toBeLessThan(m1.innerHTML.indexOf('1,000 credits'))
    expect(m1.innerHTML.indexOf('1,000 credits')).toBeLessThan(m1.innerHTML.indexOf(t('dashboard.balance.reserved')))
    expect(m1.textContent).toMatch(new RegExp(`${t('dashboard.balance.available')}1,000 credits`))
    expect(m1.textContent).toMatch(new RegExp(`${t('dashboard.balance.reserved')}25 credits`))
    expect(within(m1).getByRole('heading', { level: 3, name: t('dashboard.balance.m1') })).toBeInTheDocument()
    expect(within(screen.getByTestId('balance-m2')).getByText('70 credits').className).toContain('font-serif')
  })

  it('says the state of your own accounts with a dot and a word, and the sentence of the entitlement, and no figure of credits', async () => {
    dashboardApi()
    renderApp('/')
    const m3 = await screen.findByTestId('balance-m3')
    const badge = within(m3).getByText(t('dashboard.m3.state.on')).closest('[data-status]') as HTMLElement
    expect(badge.getAttribute('data-status')).toBe('valid')
    expect(badge.querySelector('[data-dot="valid"]'), 'the dot is beside the word').not.toBeNull()
    expect(within(m3).getByRole('heading', { level: 3, name: t('dashboard.balance.m3') })).toBeInTheDocument()
    expect(within(m3).getByText(t('dashboard.m3.noCredits'))).toBeInTheDocument()
    expect(m3.textContent, 'no balance of credits').not.toMatch(/\d credits?/)
  })
})

describe('the jobs', () => {
  it('a job in progress is a row of one card: its name is the link, the line under it says when and how big, the status is a word and a colour, and no progress line is made up', async () => {
    const running = makeJob({ id: jobId(1), module: 'm2', status: 'running', started_at: '2026-12-01T09:02:00Z', finished_at: null, preview: makePreview({ rows: 1200 }) })
    dashboardApi({ active: [running], newest: [running] })
    renderApp('/')
    const row = await screen.findByTestId(`job-row-${jobId(1)}`)
    expect(row.tagName).toBe('LI')
    expect(within(row).getAllByRole('link')).toHaveLength(1)
    expect(within(row).getByTestId(`job-status-${jobId(1)}`)).toHaveTextContent('Running')
    expect(within(row).getByTestId(`job-status-${jobId(1)}`).querySelector('[data-status]')).not.toBeNull()
    // the list of jobs carries no count of rows done: nothing is drawn that would pretend to
    expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
    expect(document.querySelector('[data-segment]')).toBeNull()
    // the same job is never on the page twice
    expect(screen.getAllByTestId(`job-status-${jobId(1)}`)).toHaveLength(1)
  })

  it('a finished job is a card of its own, in a grid, newest first, with its link, its line and its status word', async () => {
    const done = [1, 2, 3].map((n) => makeJob({ id: jobId(10 + n), status: 'succeeded', finished_at: `2026-12-0${n}T10:00:00Z`, created_at: `2026-12-0${n}T08:00:00Z`, preview: makePreview({ rows: 100 * n }) }))
    dashboardApi({ active: [], newest: [...done].reverse() })
    renderApp('/')
    const card = await screen.findByTestId(`job-row-${jobId(13)}`)
    expect(card.tagName).toBe('LI')
    expect(card.className).toContain('hairline-ring')
    expect(card.parentElement?.tagName).toBe('UL')
    expect(card.parentElement?.className).toContain('grid')
    expect(within(card).getByTestId(`job-status-${jobId(13)}`)).toHaveTextContent('Finished')
    expect(within(card).getByText(/300 addresses/)).toBeInTheDocument()
    expect(card.parentElement?.children).toHaveLength(3)
    // paired control: a job in progress is not drawn as one of these cards
    expect(screen.queryByText(t('dashboard.active.empty.title'))).toBeInTheDocument()
  })

  it('the two parts keep their headings and the empty state of each has its way to start a job', async () => {
    dashboardApi()
    renderApp('/')
    const progress = (await screen.findByRole('heading', { level: 2, name: t('dashboard.active.title') })).closest('section') as HTMLElement
    const recent = screen.getByRole('heading', { level: 2, name: t('dashboard.recent.title') }).closest('section') as HTMLElement
    await within(progress).findByText(t('dashboard.active.empty.title'))
    await within(recent).findByText(t('dashboard.recent.empty.title'))
    expect(within(progress).getByRole('link', { name: t('common.nav.newVerify') })).toHaveAttribute('href', '/new/verify')
    expect(within(recent).getByRole('link', { name: t('common.nav.newVerify') })).toHaveAttribute('href', '/new/verify')
    expect(within(recent).getByRole('link', { name: t('dashboard.recent.all') })).toHaveAttribute('href', '/jobs')
  })
})
