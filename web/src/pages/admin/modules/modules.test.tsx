// The module operations page: the gate, the sections, health (the modules and the platform loops, the 15 second refresh), stuck jobs and module 1's nodes. The accounts and the settings have
// their own files. The app is real (router, shell, session); the API is a fake.
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../../api/errors.ts'
import { errorText, t } from '../../../copy/index.ts'
import { jobStatusText } from '../../../copy/words.ts'
import { mockApi, renderApp, resetForTest, signInForTest } from '../../../test/helpers.tsx'
import { HEALTH_POLL_MS } from './HealthSection.tsx'
import { makeHealth, makeLoops, makeNode, makeRow, makeStuck } from './fixtures.ts'
import { LEAK, apiError, openAdmin, requests, seen, type Fetch } from './testkit.ts'

beforeEach(() => {
  resetForTest()
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

const HEALTH = 'GET /v1/admin/modules/health'

async function openHealth(health: unknown = makeHealth(), extra: Record<string, unknown> = {}): Promise<Fetch> {
  const { fn } = await openAdmin('/admin/modules', { [HEALTH]: health, ...extra })
  await screen.findByRole('heading', { level: 1, name: t('admin.modules.title') })
  await screen.findByTestId('admin-module-health-m2')
  return fn
}

const card = (m: 'm1' | 'm2' | 'm3') => within(screen.getByTestId(`admin-module-health-${m}`))
const noRawWords = () => {
  const text = document.body.textContent ?? ''
  expect(text).not.toContain(LEAK)
  expect(text).not.toMatch(/module_failed|module_unconfigured|unauthenticated/)
}

describe('the page', () => {
  it('has one h1, a tab list of five sections with their own h2, and opens on health', async () => {
    await openHealth()
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
    const tabs = screen.getByRole('tablist', { name: t('admin.modules.tabs.label') })
    expect(within(tabs).getAllByRole('tab').map((x) => x.textContent)).toEqual([
      t('admin.modules.tab.health'),
      t('admin.modules.tab.stuck'),
      t('admin.modules.tab.accounts'),
      t('admin.modules.tab.nodes'),
      t('admin.modules.tab.dials'),
    ])
    expect(screen.getByRole('tab', { name: t('admin.modules.tab.health') })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('heading', { level: 2, name: t('admin.modules.health.title') })).toBeInTheDocument()
  })

  it('opens the section the address asks for, and falls back to health for a word it does not know', async () => {
    await openAdmin('/admin/modules?section=stuck', { 'GET /v1/admin/ops/stuck-jobs': { items: [], next_cursor: '', threshold_minutes: 30 } })
    expect(await screen.findByRole('heading', { level: 2, name: t('admin.modules.stuck.title') })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: t('admin.modules.tab.stuck') })).toHaveAttribute('aria-selected', 'true')
    resetForTest()
    await openAdmin('/admin/modules?section=nonsense', { [HEALTH]: makeHealth() })
    expect(await screen.findByRole('heading', { level: 2, name: t('admin.modules.health.title') })).toBeInTheDocument()
  })

  it('moves between the sections with the keyboard, each tab showing its own heading', async () => {
    await openHealth(makeHealth(), { 'GET /v1/admin/ops/stuck-jobs': { items: [], next_cursor: '', threshold_minutes: 30 } })
    const health = screen.getByRole('tab', { name: t('admin.modules.tab.health') })
    health.focus()
    fireEvent.keyDown(health, { key: 'ArrowRight' })
    expect(await screen.findByRole('heading', { level: 2, name: t('admin.modules.stuck.title') })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: t('admin.modules.tab.stuck') })).toHaveFocus()
    expect(window.location.search).toBe('?section=stuck')
  })

  it('shows nothing of the area to a user who is not an admin (what an unknown address shows)', async () => {
    await signInForTest()
    const fn = mockApi({ 'GET /v1/me': { email: 'p@example.test', is_admin: false } })
    renderApp('/admin/modules')
    expect(await screen.findByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(screen.queryByText(t('admin.modules.title'))).not.toBeInTheDocument()
    expect(requests(fn, 'GET', '/v1/admin/modules/health')).toHaveLength(0)
  })
})

describe('health', () => {
  it('shows a card for each module, with live and ready in words, the checks as a list, and the summary of modules 2 and 3', async () => {
    await openHealth()
    for (const m of ['m1', 'm2', 'm3'] as const) {
      expect(screen.getByRole('heading', { level: 3, name: t(`admin.modules.name.${m}`) })).toBeInTheDocument()
      expect(card(m).getByText(t('admin.modules.health.live.ok'))).toBeInTheDocument()
      expect(card(m).getByText(t('admin.modules.health.ready.ok'))).toBeInTheDocument()
    }
    const m2 = card('m2')
    expect(m2.getByText('Database')).toBeInTheDocument()
    expect(m2.getByText('Singleton lock')).toBeInTheDocument()
    expect(m2.getAllByText(t('admin.modules.health.check.ok'))).toHaveLength(2)
    // configured, and whether the platform holds an operator key: module 2 has one, module 1 has no operator interface
    expect(m2.getAllByText(t('common.yes'))).toHaveLength(1)
    expect(m2.getByText(t('admin.modules.health.operatorKey.set'))).toBeInTheDocument()
    expect(card('m1').getByText(t('admin.modules.health.operatorKey.none'))).toBeInTheDocument()
    // module 1 has a summary of none: the card says why
    expect(card('m1').getByText(t('admin.modules.health.noSummary.m1'))).toBeInTheDocument()
    expect(card('m1').getByText('Pepper')).toBeInTheDocument()
    // the summary of module 2: dispatch, queue, workers, accounts, conditions with a severity in words
    expect(m2.getByText(t('admin.modules.health.dispatch.running'))).toBeInTheDocument()
    expect(m2.getByText(t('admin.modules.health.dispatch.rung', { rung: t('admin.modules.health.rung.serving') }))).toBeInTheDocument()
    expect(m2.getByText(`${t('admin.modules.health.queue.waiting_for_capacity')}: 3`)).toBeInTheDocument()
    expect(m2.getByText(`${t('admin.modules.health.accounts.quarantined')}: 2`)).toBeInTheDocument()
    expect(m2.getByText(t('admin.modules.health.severity.warning'))).toBeInTheDocument()
    expect(m2.getByText('Queue backlog')).toBeInTheDocument()
    noRawWords()
  })

  it('says when dispatch is paused and shows a level it has no words for as "Another level", never as the word', async () => {
    const m2 = makeRow('m2')
    m2.admin!.dispatch = { paused: true, rung: 'brand_new_rung', sends_last_window: 0, send_rate_per_min: 0 }
    await openHealth(makeHealth({ modules: [makeRow('m1'), m2, makeRow('m3')] }))
    expect(card('m2').getByText(t('admin.modules.health.dispatch.paused'))).toBeInTheDocument()
    expect(card('m2').getByText(t('admin.modules.health.dispatch.rung', { rung: t('admin.modules.health.rung.other') }))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('brand_new_rung')
    // paired control: the running state is not shown while it is paused
    expect(card('m2').queryByText(t('admin.modules.health.dispatch.running'))).not.toBeInTheDocument()
  })

  it('shows one module that is down with its error as a plain sentence, the failing check in words, and the other modules untouched', async () => {
    const down = makeRow('m3', { healthz: { ok: false }, readyz: { ready: false, checks: { db: false, singleton_lock: false } }, admin: null, error: 'unavailable' })
    await openHealth(makeHealth({ modules: [makeRow('m1'), makeRow('m2'), down] }))
    const m3 = card('m3')
    expect(m3.getByText(t('admin.modules.health.live.down'))).toBeInTheDocument()
    expect(m3.getByText(t('admin.modules.health.ready.no'))).toBeInTheDocument()
    expect(m3.getByText(t('admin.modules.health.error.unavailable'))).toBeInTheDocument()
    expect(m3.getAllByText(t('admin.modules.health.check.failing'))).toHaveLength(2)
    expect(m3.getByText(t('admin.modules.health.noSummary.failed'))).toBeInTheDocument()
    // control: module 2 is still fine
    expect(card('m2').getByText(t('admin.modules.health.live.ok'))).toBeInTheDocument()
    expect(card('m2').queryByText(t('admin.modules.health.error.unavailable'))).not.toBeInTheDocument()
    noRawWords()
  })

  it('shows every closed error word as its own sentence, and a word it does not know as one generic line, never as the word', async () => {
    const words = ['unconfigured', 'unauthorized', 'not_found', 'conflict', 'invalid', 'unavailable', 'timeout', 'failed'] as const
    const lines = new Set(words.map((w) => t(`admin.modules.health.error.${w}`)))
    expect(lines.size).toBe(words.length) // each word says its own thing
    await openHealth(makeHealth({ modules: [makeRow('m1'), makeRow('m2', { error: 'quota_gremlin' }), makeRow('m3', { error: 'timeout' })] }))
    expect(card('m2').getByText(t('admin.modules.health.error.other'))).toBeInTheDocument()
    expect(card('m3').getByText(t('admin.modules.health.error.timeout'))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('quota_gremlin')
  })

  it('says a module with no address cannot be shown, and one with an address but no operator key shows its probes only', async () => {
    const none = makeRow('m1', { configured: false, admin_configured: false, healthz: { ok: false }, readyz: { ready: false, checks: {} }, error: 'unconfigured' })
    const keyless = makeRow('m2', { admin_configured: false, admin: null })
    await openHealth(makeHealth({ modules: [none, keyless, makeRow('m3')] }))
    expect(card('m1').getByText(t('admin.modules.health.notConfigured'))).toBeInTheDocument()
    expect(card('m1').getByText(t('common.no'))).toBeInTheDocument()
    expect(card('m1').queryByText(t('admin.modules.health.live.ok'))).not.toBeInTheDocument()
    expect(card('m2').getByText(t('admin.modules.health.noSummary.key'))).toBeInTheDocument()
    expect(card('m2').getByText(t('admin.modules.health.operatorKey.notSet'))).toBeInTheDocument()
  })

  it('shows the platform loops: who leads, the engine and the entitlement sync', async () => {
    await openHealth()
    const loops = within(screen.getByTestId('admin-platform-loops'))
    expect(loops.getByText(t('admin.modules.loops.leader.badge.held'))).toBeInTheDocument()
    expect(loops.getByText(/This instance holds the leader lock and runs the loops, since/)).toBeInTheDocument()
    expect(loops.getByText(t('admin.modules.loops.engine.running'))).toBeInTheDocument()
    expect(loops.getByText(t('admin.modules.loops.sync.badge.converged'))).toBeInTheDocument()
    expect(loops.getByText(t('admin.modules.loops.sync.converged'))).toBeInTheDocument()
  })

  it('shows a standby instance, an engine that is off, users not yet converged, an error word and a refused key, each in words', async () => {
    const loops = makeLoops({
      leader: { held: false, decided: true },
      engine: { enabled: false, running: false, ticks: 0, standby_ticks: 0, steps: 0, waits: 0, conflicts: 0, unexpected: 0, panics: 0, refused: 0 },
      entitlement_sync: { unconverged: 3, last_error: 'database', config_fault: true },
    })
    await openHealth(makeHealth({ loops }))
    const l = within(screen.getByTestId('admin-platform-loops'))
    expect(l.getByText(t('admin.modules.loops.leader.badge.standby'))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.leader.standby'))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.engine.disabled'))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.engine.noTick'))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.sync.unconverged', { count: 3 }))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.sync.badge.fault'))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.sync.configFault'))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.sync.lastError', { word: 'database' }))).toBeInTheDocument()
  })

  it('shows a leader decision that has not been made, and a sync that has not run, as "not decided" and "not known"', async () => {
    const loops = makeLoops({ leader: { held: false, decided: false }, entitlement_sync: { unconverged: null, config_fault: false } })
    await openHealth(makeHealth({ loops }))
    const l = within(screen.getByTestId('admin-platform-loops'))
    expect(l.getByText(t('admin.modules.loops.leader.badge.undecided'))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.sync.badge.unknown'))).toBeInTheDocument()
    expect(l.getByText(t('admin.modules.loops.sync.noRun'))).toBeInTheDocument()
  })

  it('says the process reports no loops when the answer has none (loops is null)', async () => {
    await openHealth(makeHealth({ loops: null }))
    expect(screen.getByText(t('admin.modules.loops.none'))).toBeInTheDocument()
    expect(screen.queryByTestId('admin-platform-loops')).not.toBeInTheDocument()
    // control: the module cards are still there
    expect(screen.getByTestId('admin-module-health-m2')).toBeInTheDocument()
  })

  it('shows the failure of the whole call in words, with the reference, and loads again on request', async () => {
    let healthy = false
    await openAdmin('/admin/modules', { [HEALTH]: () => (healthy ? makeHealth() : apiError('internal_error', 500)) })
    expect(await screen.findByText(t('error.internal_error'))).toBeInTheDocument()
    expect(screen.getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
    healthy = true
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByTestId('admin-module-health-m2')).toBeInTheDocument()
  })

  it('Refresh now asks again at once', async () => {
    const fn = await openHealth()
    expect(requests(fn, 'GET', '/v1/admin/modules/health')).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.refresh') }))
    await waitFor(() => expect(requests(fn, 'GET', '/v1/admin/modules/health')).toHaveLength(2))
  })
})

describe('health refresh interval', () => {
  const asked = (fn: Fetch) => requests(fn, 'GET', '/v1/admin/modules/health').length

  async function openWithTimers(): Promise<Fetch> {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    return openHealth()
  }

  function setHidden(hidden: boolean) {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => (hidden ? 'hidden' : 'visible') })
    document.dispatchEvent(new Event('visibilitychange'))
  }

  afterEach(() => {
    setHidden(false)
    delete (document as unknown as Record<string, unknown>)['hidden']
    delete (document as unknown as Record<string, unknown>)['visibilityState']
  })

  it('the interval is 15 seconds, the floor the API document names', () => {
    expect(HEALTH_POLL_MS).toBe(15_000)
  })

  it('asks again every 15 seconds while the page is visible, and not before', async () => {
    const fn = await openWithTimers()
    expect(asked(fn)).toBe(1)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(HEALTH_POLL_MS - 3_000)
    })
    expect(asked(fn)).toBe(1) // control: nothing before the interval
    await act(async () => {
      await vi.advanceTimersByTimeAsync(4_000)
    })
    await waitFor(() => expect(asked(fn)).toBe(2))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(HEALTH_POLL_MS + 500)
    })
    await waitFor(() => expect(asked(fn)).toBe(3))
  })

  it('stops while the tab is hidden, and asks once at once when it is shown again after the interval', async () => {
    const fn = await openWithTimers()
    act(() => setHidden(true))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(HEALTH_POLL_MS * 4)
    })
    expect(asked(fn)).toBe(1) // hidden: not asked once in four intervals
    act(() => setHidden(false))
    await waitFor(() => expect(asked(fn)).toBe(2))
  })

  it('does not ask faster than the interval when the tab is hidden and shown again within it', async () => {
    const fn = await openWithTimers()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000)
    })
    act(() => setHidden(true))
    act(() => setHidden(false))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000)
    })
    expect(asked(fn)).toBe(1)
  })
})

describe('stuck jobs', () => {
  const STUCK = 'GET /v1/admin/ops/stuck-jobs'

  async function openStuck(answer: unknown): Promise<Fetch> {
    const { fn } = await openAdmin('/admin/modules?section=stuck', { [STUCK]: answer })
    await screen.findByRole('heading', { level: 2, name: t('admin.modules.stuck.title') })
    return fn
  }

  it('lists each job with a link to its page, its owner, module, status in words, idle minutes and whether the engine flagged it, and says the threshold', async () => {
    const a = makeStuck()
    const b = makeStuck({ id: '0b000000-0000-4000-8000-000000000002', module: 'm1', status: 'cancelling', idle_minutes: 95, engine_flagged_at: '2026-12-01T08:00:00Z' })
    await openStuck({ items: [a, b], next_cursor: '', threshold_minutes: 45 })
    const first = await screen.findByTestId(`admin-stuck-row-${a.id}`)
    const link = within(first).getByRole('link', { name: a.id })
    expect(link).toHaveAttribute('href', `/admin/jobs/${a.id}`)
    expect(within(first).getByText('owner@example.test')).toBeInTheDocument()
    expect(within(first).getByText('Module 2')).toBeInTheDocument()
    expect(within(first).getByText(jobStatusText('running'))).toBeInTheDocument()
    expect(within(first).getByText(t('admin.modules.stuck.idle', { minutes: 170 }))).toBeInTheDocument()
    expect(within(first).getByText(t('admin.modules.stuck.notFlagged'))).toBeInTheDocument()
    const second = screen.getByTestId(`admin-stuck-row-${b.id}`)
    expect(within(second).getByText(jobStatusText('cancelling'))).toBeInTheDocument()
    expect(within(second).getByText(t('common.yes'))).toBeInTheDocument()
    expect(within(second).queryByText(t('admin.modules.stuck.notFlagged'))).not.toBeInTheDocument()
    expect(screen.getByText(t('admin.modules.stuck.threshold', { minutes: 45 }))).toBeInTheDocument()
    expect(screen.getByRole('table', { name: t('admin.modules.stuck.caption') })).toBeInTheDocument()
  })

  it('says nothing is stuck when the list is empty', async () => {
    await openStuck({ items: [], next_cursor: '', threshold_minutes: 30 })
    expect(await screen.findByText(t('admin.modules.stuck.empty.title'))).toBeInTheDocument()
  })

  it('pages with the cursor: next asks with it, previous goes back', async () => {
    const page = (cursor: string | null) => {
      if (cursor === null) return { items: [makeStuck()], next_cursor: 'c2', threshold_minutes: 30 }
      return { items: [makeStuck({ id: '0b000000-0000-4000-8000-000000000009' })], next_cursor: '', threshold_minutes: 30 }
    }
    const fn = await openStuck((url: URL) => page(url.searchParams.get('cursor')))
    await screen.findByTestId('admin-stuck-row-0b000000-0000-4000-8000-000000000001')
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-stuck-row-0b000000-0000-4000-8000-000000000009')
    expect(requests(fn, 'GET', '/v1/admin/ops/stuck-jobs').at(-1)?.query.get('cursor')).toBe('c2')
    expect(screen.getByRole('button', { name: t('common.pagination.next') })).toBeDisabled() // control: the last page has no next
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.previous') }))
    await screen.findByTestId('admin-stuck-row-0b000000-0000-4000-8000-000000000001')
  })

  it('shows a failed load in words', async () => {
    await openAdmin('/admin/modules?section=stuck', { [STUCK]: () => apiError('internal_error', 500) })
    expect(await screen.findByText(t('error.internal_error'))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
  })
})

describe('module 1 nodes', () => {
  const NODES = 'GET /v1/admin/modules/m1/nodes'

  async function openNodes(answer: unknown): Promise<Fetch> {
    const { fn } = await openAdmin('/admin/modules?section=nodes', { [NODES]: answer })
    await screen.findByRole('heading', { level: 2, name: t('admin.modules.nodes.title') })
    return fn
  }

  const view = (nodes: unknown[], quarantined: string[] = []) => ({ nodes, quarantined, editable: false, note: 'the platform note' })

  it('says module 1 has no operator controls, and offers no control at all', async () => {
    await openNodes(view([makeNode()]))
    await screen.findByTestId('admin-node-row-node-1')
    expect(screen.getByText(t('admin.modules.nodes.note'))).toBeInTheDocument()
    const main = screen.getByRole('main')
    // nothing in the section can change a node: the only button is Refresh and the tabs
    const buttons = within(main).getAllByRole('button').map((b) => b.textContent)
    expect(buttons).toEqual([t('admin.modules.refresh')])
  })

  it('shows a healthy node in words: status, enabled, port 25, the last audit, the warm-up and the promotion', async () => {
    await openNodes(view([makeNode()]))
    const row = within(await screen.findByTestId('admin-node-row-node-1'))
    expect(row.getByText('First node')).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.status.active'))).toBeInTheDocument()
    expect(row.getByText(t('common.yes'))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.port.open'))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.audit.ok'))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.warmup.line', { used: 30, cap: 100 }))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.warmup.today'))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.promotion.promoted'))).toBeInTheDocument()
    expect(screen.getByText(t('admin.modules.nodes.quarantined.none'))).toBeInTheDocument()
  })

  it('shows a quarantined node in the quarantine list and in the table, with its failing checks in words and its audit as the evidence', async () => {
    const bad = makeNode({
      id: 'node-2',
      label: null,
      status: 'quarantined',
      port25_open: null,
      promoted: false,
      last_audit: { at: '2026-12-01T08:00:00Z', ok: false, failed_checks: ['dns', 'ptr', 'weird'] },
      warmup: { window_start: '2026-11-30T00:00:00Z', used: 5, cap: 50, updated_at: '2026-11-30T20:00:00Z', current: false },
    })
    await openNodes(view([makeNode(), bad], ['node-2']))
    const held = within(await screen.findByTestId('admin-node-quarantined-node-2'))
    expect(held.getByText(t('admin.modules.nodes.quarantined.item', { id: 'node-2' }))).toBeInTheDocument()
    expect(held.getByText(t('admin.modules.nodes.status.quarantined'))).toBeInTheDocument()
    expect(held.getByText(t('admin.modules.nodes.audit.failing'))).toBeInTheDocument()
    const checks = `${t('admin.modules.nodes.check.dns')}, ${t('admin.modules.nodes.check.ptr')}, ${t('admin.modules.nodes.check.other')}`
    expect(held.getByText(t('admin.modules.nodes.audit.failed', { checks }))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('weird') // a check with no words reads "Another check"
    const row = within(screen.getByTestId('admin-node-row-node-2'))
    expect(row.getByText(t('admin.modules.nodes.port.unknown'))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.promotion.not'))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.warmup.line', { used: 5, cap: 50 }))).toBeInTheDocument()
    // paired control: the healthy node is not in the quarantine list
    expect(screen.queryByTestId('admin-node-quarantined-node-1')).not.toBeInTheDocument()
    expect(screen.queryByText(t('admin.modules.nodes.quarantined.none'))).not.toBeInTheDocument()
  })

  it('shows a node that was activated by hand, a node with no audit and one with no warm-up window', async () => {
    const n = makeNode({ id: 'node-3', promoted: false, last_audit: null, warmup: null })
    await openNodes(view([n]))
    const row = within(await screen.findByTestId('admin-node-row-node-3'))
    expect(row.getByText(t('admin.modules.nodes.promotion.hand'))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.audit.none'))).toBeInTheDocument()
    expect(row.getByText(t('admin.modules.nodes.warmup.none'))).toBeInTheDocument()
  })

  it('says module 1 has no node when the list is empty', async () => {
    await openNodes(view([]))
    expect(await screen.findByText(t('admin.modules.nodes.empty.title'))).toBeInTheDocument()
    expect(screen.getByText(t('admin.modules.nodes.quarantined.none'))).toBeInTheDocument()
  })

  it('shows the 503 of an install step that was not run with the shared wording and its own explanation', async () => {
    await openNodes(() => apiError('module_unconfigured', 503, { module: 'm1' }))
    const line = errorText(new ApiError({ status: 503, code: 'module_unconfigured' }))
    expect(await screen.findByText(line)).toBeInTheDocument()
    expect(screen.getByText(t('admin.modules.nodes.unconfigured'))).toBeInTheDocument()
    expect(screen.getByRole('alert')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
    expect(screen.queryByTestId('admin-node-row-node-1')).not.toBeInTheDocument()
  })

  it('the five sections ask nothing until they are opened: the nodes are not read while health shows', async () => {
    const fn = await openHealth()
    expect(seen(fn).filter((r) => r.path.includes('/nodes') || r.path.includes('/accounts') || r.path.includes('/config') || r.path.includes('stuck'))).toEqual([])
  })
})
