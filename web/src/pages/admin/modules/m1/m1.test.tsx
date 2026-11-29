// Module 1's console: the nodes (state, eligibility, warm-up, last audit, quarantine) and their actions, the warm-up cap, the settings (editable, restart-only, overridden, hidden), module 1's own
// record, and the platform with no key for module 1. Every action: its reason rule, the request it sends, what the screen shows after (what module 1 answered, never what was clicked) and each
// refusal in words. The app is real (router, shell, session); the API is a fake.
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { M1_NODE_VERBS, type M1ConsoleNode, type M1Dial, type M1NodeVerb } from '../../../../api/adminTypesM1.ts'
import { t } from '../../../../copy/index.ts'
import { resetForTest } from '../../../../test/helpers.tsx'
import { LEAK, apiError, openAdmin, requests, type Fetch } from '../testkit.ts'
import { formatWhen } from '../words.ts'
import { nodeStateText } from './words.ts'
import { drainedNode, heldNode, makeAuditEntry, makeM1Dial, makeM1Node, makeOperation, sickNode, unregisteredNode } from './fixtures.ts'

beforeEach(() => {
  resetForTest()
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

const NODES = 'GET /v1/admin/modules/m1/nodes'
const AUDIT = 'GET /v1/admin/modules/m1/audit'
const CONFIG = 'GET /v1/admin/modules/m1/config'
const NODE_POST = (id: string, verb: string) => `POST /v1/admin/modules/m1/nodes/${id}/${verb}`
const CAP_PUT = (id: string) => `PUT /v1/admin/modules/m1/nodes/${id}/warmup-cap`
const DIAL_PUT = (key: string) => `PUT /v1/admin/modules/m1/config/${key}`
const DIAL_CLEAR = (key: string) => `POST /v1/admin/modules/m1/config/${key}/clear`

const dialog = () => screen.getByRole('dialog')
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const reasonBox = () => within(dialog()).getByRole('textbox', { name: new RegExp(`^${t('admin.modules.reason.label')}`) })
const press = (name: string) => fireEvent.click(within(dialog()).getByRole('button', { name }))
const nodeButton = (verb: M1NodeVerb | 'cap' | 'capClear', id: string) =>
  screen.getByRole('button', { name: t('admin.m1.nodes.action.for', { action: t(`admin.m1.nodes.action.${verb}`), id }) })
const row = (id: string) => within(screen.getByTestId(`admin-m1-node-${id}`))
const noRaw = () => {
  const text = document.body.textContent ?? ''
  expect(text).not.toContain(LEAK)
  expect(text).not.toMatch(/already_in_state|invalid_value|restart_required|module_error|module_unavailable|module_unconfigured/)
}

const page = (items: unknown[]) => ({ items, next_cursor: '' })
const NO_AUDIT = { [AUDIT]: page([]) }

async function openNodes(nodes: unknown = page([makeM1Node()]), extra: Record<string, unknown> = NO_AUDIT): Promise<Fetch> {
  const { fn } = await openAdmin('/admin/modules?section=nodes', { [NODES]: nodes, ...extra })
  await screen.findByRole('heading', { level: 2, name: t('admin.modules.nodes.title') })
  return fn
}

describe('the nodes', () => {
  it('shows each node with its state in a word, whether it takes new checks, today\'s warm-up against the cap that applies, its last audit and its quarantine', async () => {
    await openNodes(page([makeM1Node(), sickNode(), drainedNode({ id: 'node-d' }), heldNode({ id: 'node-h' }), unregisteredNode()]))
    const a = row('node-a')
    expect(a.getByText('First node')).toBeInTheDocument()
    expect(a.getByText(t('admin.m1.state.active'))).toBeInTheDocument()
    expect(a.getByText(t('admin.m1.eligible.yes'))).toBeInTheDocument()
    expect(a.getByText(t('admin.m1.warmup.used', { count: '12', cap: '50' }))).toBeInTheDocument()
    expect(a.getByText(t('admin.m1.warmup.global', { cap: '50' }))).toBeInTheDocument()
    expect(a.getByText(t('admin.m1.audit.pass'))).toBeInTheDocument()
    expect(a.getByText(t('admin.m1.hold.none'))).toBeInTheDocument()

    const b = row('node-b')
    expect(b.getByText(t('admin.m1.state.quarantined'))).toBeInTheDocument()
    expect(b.getByText(t('admin.m1.eligible.no'))).toBeInTheDocument()
    expect(b.getByText(t('admin.m1.blocked.why', { reason: t('admin.m1.blocked.audit_red') }))).toBeInTheDocument()
    expect(b.getByText(t('admin.m1.audit.fail'))).toBeInTheDocument()
    // a failed check it has no words for reads "Another check", never the word
    expect(b.getByText(t('admin.m1.audit.failed', { checks: `${t('admin.m1.check.ptr')}, ${t('admin.m1.check.dns')}, ${t('admin.m1.check.other')}` }))).toBeInTheDocument()
    expect(b.getByText(t('admin.m1.hold.health'))).toBeInTheDocument()
    expect(b.getByText(t('admin.m1.hold.healthNote'))).toBeInTheDocument()

    const d = row('node-d')
    expect(d.getByText(t('admin.m1.state.drained'))).toBeInTheDocument()
    expect(d.getByText(t('admin.m1.state.drainedBy', { name: 'Ada', time: formatWhen('2026-11-29T10:00:00Z') }))).toBeInTheDocument()
    expect(d.getByText(t('admin.m1.state.drainedReason', { reason: 'disk is failing' }))).toBeInTheDocument()
    expect(d.getByText(t('admin.m1.blocked.why', { reason: t('admin.m1.blocked.drained') }))).toBeInTheDocument()

    const h = row('node-h')
    expect(h.getByText(t('admin.m1.hold.operator'))).toBeInTheDocument()
    expect(h.getByText(t('admin.m1.hold.operatorBy', { name: 'Ada', time: formatWhen('2026-11-29T10:30:00Z') }))).toBeInTheDocument()
    expect(h.getByText(t('admin.m1.hold.reason', { reason: 'looks wrong' }))).toBeInTheDocument()

    const c = row('node-c')
    expect(c.getByText(t('admin.m1.state.unregistered'))).toBeInTheDocument()
    expect(c.getByText(t('admin.m1.audit.never'))).toBeInTheDocument()
    noRaw()
    expect(document.body.textContent).not.toContain('something_new')
    expect(document.body.textContent).not.toContain('audit_red')
  })

  it('offers each node the move that is not a repeat of its state, a re-audit and the cap; a node module 1 has not registered offers nothing', async () => {
    await openNodes(page([makeM1Node(), drainedNode({ id: 'node-d' }), heldNode({ id: 'node-h' }), sickNode(), unregisteredNode()]))
    const names = (id: string) => within(screen.getByTestId(`admin-m1-node-${id}`)).queryAllByRole('button').map((b) => b.textContent)
    expect(names('node-a')).toEqual([t('admin.m1.nodes.action.drain'), t('admin.m1.nodes.action.quarantine'), t('admin.m1.nodes.action.reaudit'), t('admin.m1.nodes.action.cap')])
    expect(names('node-d')).toEqual([t('admin.m1.nodes.action.undrain'), t('admin.m1.nodes.action.quarantine'), t('admin.m1.nodes.action.reaudit'), t('admin.m1.nodes.action.cap')])
    expect(names('node-h')).toEqual([t('admin.m1.nodes.action.drain'), t('admin.m1.nodes.action.unquarantine'), t('admin.m1.nodes.action.reaudit'), t('admin.m1.nodes.action.cap')])
    // module 1's own quarantine is not a hold an operator can lift: the move offered is to hold it too
    expect(names('node-b')).toContain(t('admin.m1.nodes.action.quarantine'))
    expect(names('node-b')).not.toContain(t('admin.m1.nodes.action.unquarantine'))
    expect(names('node-c')).toEqual([])
    expect(row('node-c').getByText(t('admin.m1.nodes.unregistered'))).toBeInTheDocument()
  })

  it('shows a node\'s own cap and offers to remove it only then', async () => {
    const own = makeM1Node({ id: 'node-o', warmup: { ...makeM1Node().warmup, cap_override: 25, effective_cap: 25 } })
    await openNodes(page([makeM1Node(), own]))
    expect(row('node-o').getByText(t('admin.m1.warmup.own', { cap: '25' }))).toBeInTheDocument()
    expect(row('node-o').getByText(t('admin.m1.warmup.used', { count: '12', cap: '25' }))).toBeInTheDocument()
    expect(nodeButton('capClear', 'node-o')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: t('admin.m1.nodes.action.for', { action: t('admin.m1.nodes.action.capClear'), id: 'node-a' }) })).not.toBeInTheDocument()
  })

  it('says warm-up is not enforced when the cap that applies is 0, and shows the latest window when today has none', async () => {
    const off = makeM1Node({ warmup: { ...makeM1Node().warmup, effective_cap: 0, global_cap: 0 } })
    const old = makeM1Node({ id: 'node-old', warmup: { ...makeM1Node().warmup, current: false, window_start: '2026-11-20T00:00:00Z' } })
    await openNodes(page([off, old]))
    expect(row('node-a').getByText(t('admin.m1.warmup.off'))).toBeInTheDocument()
    expect(row('node-a').getByText(t('admin.m1.warmup.globalOff'))).toBeInTheDocument()
    expect(row('node-old').getByText(t('admin.m1.warmup.none', { cap: '50' }))).toBeInTheDocument()
    expect(row('node-old').getByText(t('admin.m1.warmup.latest', { time: formatWhen('2026-11-20T00:00:00Z') }))).toBeInTheDocument()
  })

  it('says a re-audit was asked for and not recorded yet', async () => {
    await openNodes(page([makeM1Node({ last_audit: { at: '2026-11-29T09:00:00Z', green: true, failed: [], reaudit_pending: true, reaudit_requested_at: '2026-11-29T09:30:00Z' } })]))
    expect(row('node-a').getByText(t('admin.m1.audit.pending'))).toBeInTheDocument()
  })

  it('shows module 1 has no node when the list is empty, and still shows its own record', async () => {
    await openNodes(page([]))
    expect(await screen.findByText(t('admin.m1.nodes.empty.title'))).toBeInTheDocument()
    expect(await screen.findByText(t('admin.m1.record.empty'))).toBeInTheDocument()
  })

  it('shows a failed load in words with a way to try again, and no table', async () => {
    let fail = true
    await openAdmin('/admin/modules?section=nodes', { [NODES]: () => (fail ? apiError('module_unavailable', 503) : page([makeM1Node()])), ...NO_AUDIT })
    expect(await screen.findByText(t('error.module_unavailable'))).toBeInTheDocument()
    expect(screen.queryByTestId('admin-m1-node-node-a')).not.toBeInTheDocument()
    noRaw()
    fail = false
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByTestId('admin-m1-node-node-a')).toBeInTheDocument()
  })
})

describe('a platform with no key for module 1', () => {
  it('says so in words and offers nothing to click: no table, no refresh, no retry, no action, and module 1\'s record is not asked', async () => {
    const { fn } = await openAdmin('/admin/modules?section=nodes', { [NODES]: () => apiError('module_unconfigured', 503, { module: 'm1' }), ...NO_AUDIT })
    expect(await screen.findByTestId('admin-m1-unconfigured')).toHaveTextContent(t('admin.m1.unconfigured.body'))
    expect(screen.getByRole('heading', { level: 3, name: t('admin.m1.unconfigured.title') })).toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    const panel = screen.getByRole('tabpanel')
    expect(within(panel).queryAllByRole('button')).toEqual([])
    expect(within(panel).queryAllByRole('link')).toEqual([])
    expect(requests(fn, 'GET', '/v1/admin/modules/m1/audit')).toHaveLength(0)
    noRaw()
  })

  it('says so in the settings too', async () => {
    const { fn } = await openAdmin('/admin/modules?section=dials', { 'GET /v1/admin/modules/m2/config': page([]), [CONFIG]: () => apiError('module_unconfigured', 503, { module: 'm1' }) })
    await screen.findByRole('heading', { level: 2, name: t('admin.modules.dials.title') })
    type(screen.getByRole('combobox', { name: t('admin.modules.dials.module.label') }), 'm1')
    expect(await screen.findByTestId('admin-m1-unconfigured')).toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Edit/ })).not.toBeInTheDocument()
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/queue_drain_batch_size')).toHaveLength(0)
  })
})

describe('the five moves of a node', () => {
  const MOVED: Record<M1NodeVerb, { before: M1ConsoleNode; after: M1ConsoleNode }> = {
    drain: { before: makeM1Node(), after: drainedNode() },
    undrain: { before: drainedNode(), after: makeM1Node() },
    quarantine: { before: makeM1Node(), after: heldNode() },
    unquarantine: { before: heldNode(), after: makeM1Node() },
    reaudit: { before: makeM1Node(), after: makeM1Node({ last_audit: { at: '2026-11-29T09:00:00Z', green: true, failed: [], reaudit_pending: true, reaudit_requested_at: '2026-11-29T11:00:00Z' } }) },
  }

  it.each(M1_NODE_VERBS)('%s: asks for a reason (3 to 500 characters, nothing sent without one), sends it to the right route, shows the node as module 1 answered, and reads module 1\'s record again', async (verb) => {
    const { before, after } = MOVED[verb]
    const fn = await openNodes(page([before]), { [AUDIT]: page([]), [NODE_POST('node-a', verb)]: { node: after, operation: makeOperation({ action: `node.${verb}` }) } })
    await screen.findByText(t('admin.m1.record.empty'))
    const auditBefore = requests(fn, 'GET', '/v1/admin/modules/m1/audit').length
    fireEvent.click(nodeButton(verb, 'node-a'))
    expect(dialog()).toHaveAccessibleName(t(`admin.m1.nodes.dialog.${verb}`))
    expect(within(dialog()).getByText(t(`admin.m1.nodes.about.${verb}`))).toBeInTheDocument()
    press(t(`admin.m1.nodes.confirm.${verb}`))
    expect(within(dialog()).getByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/modules/m1/nodes/node-a/${verb}`)).toHaveLength(0)
    type(reasonBox(), 'ab')
    press(t(`admin.m1.nodes.confirm.${verb}`))
    expect(within(dialog()).getByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/modules/m1/nodes/node-a/${verb}`)).toHaveLength(0)
    type(reasonBox(), '  the disk is failing  ')
    press(t(`admin.m1.nodes.confirm.${verb}`))
    await waitFor(() => expect(requests(fn, 'POST', `/v1/admin/modules/m1/nodes/node-a/${verb}`)).toHaveLength(1))
    expect(requests(fn, 'POST', `/v1/admin/modules/m1/nodes/node-a/${verb}`)[0]?.body).toEqual({ reason: 'the disk is failing' })
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(await screen.findByText(t(`admin.m1.nodes.done.${verb}`, { id: 'node-a' }))).toBeInTheDocument()
    // the row is the node module 1 answered with
    expect(row('node-a').getByText(nodeStateText(after.state))).toBeInTheDocument()
    await waitFor(() => expect(requests(fn, 'GET', '/v1/admin/modules/m1/audit').length).toBeGreaterThan(auditBefore))
    noRaw()
  })

  it('drain: the chip changes and the buttons turn into the undrain; the record then shows the row it was given', async () => {
    const entry = makeAuditEntry()
    let drained = false
    const fn = await openNodes(page([makeM1Node()]), {
      [AUDIT]: () => page(drained ? [entry] : []),
      [NODE_POST('node-a', 'drain')]: () => {
        drained = true
        return { node: drainedNode(), operation: makeOperation() }
      },
    })
    await screen.findByText(t('admin.m1.record.empty'))
    fireEvent.click(nodeButton('drain', 'node-a'))
    type(reasonBox(), 'disk is failing')
    press(t('admin.m1.nodes.confirm.drain'))
    expect(await row('node-a').findByText(t('admin.m1.state.drained'))).toBeInTheDocument()
    expect(nodeButton('undrain', 'node-a')).toBeInTheDocument()
    const record = within(await screen.findByTestId(`admin-m1-record-${entry.id}`))
    expect(record.getByText(t('admin.m1.record.action.node.drain'))).toBeInTheDocument()
    expect(record.getByText('Ada')).toBeInTheDocument()
    expect(record.getByText('node-a')).toBeInTheDocument()
    expect(record.getByText('disk is failing')).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/modules/m1/nodes/node-a/drain')).toHaveLength(1)
  })

  it('does not send twice when the button is pressed twice', async () => {
    const fn = await openNodes(page([makeM1Node()]), { ...NO_AUDIT, [NODE_POST('node-a', 'drain')]: { node: drainedNode(), operation: makeOperation() } })
    fireEvent.click(nodeButton('drain', 'node-a'))
    type(reasonBox(), 'disk is failing')
    const button = within(dialog()).getByRole('button', { name: t('admin.m1.nodes.confirm.drain') })
    fireEvent.click(button)
    fireEvent.click(button)
    await waitFor(() => expect(requests(fn, 'POST', '/v1/admin/modules/m1/nodes/node-a/drain').length).toBeGreaterThan(0))
    expect(requests(fn, 'POST', '/v1/admin/modules/m1/nodes/node-a/drain')).toHaveLength(1)
  })

  it('Cancel sends nothing and leaves the node as it was', async () => {
    const fn = await openNodes()
    fireEvent.click(nodeButton('drain', 'node-a'))
    press(t('common.cancel'))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/modules/m1/nodes/node-a/drain')).toHaveLength(0)
  })

  describe('and what module 1 says to them', () => {
    async function ask(verb: M1NodeVerb, answer: () => Response, node = makeM1Node()): Promise<Fetch> {
      const fn = await openNodes(page([node]), { ...NO_AUDIT, [NODE_POST(node.id, verb)]: answer })
      fireEvent.click(nodeButton(verb, node.id))
      type(reasonBox(), 'because it is needed')
      press(t(`admin.m1.nodes.confirm.${verb}`))
      return fn
    }

    it.each([
      ['drained', 'admin.m1.already.drained'],
      ['quarantined', 'admin.m1.already.quarantined'],
      ['quarantine_source', 'admin.m1.already.health'],
      ['something_else', 'admin.m1.already'],
    ] as const)('"already in that state" about %s is answered in words that say which flag, and the list is read again', async (field, key) => {
      const fn = await ask('drain', () => apiError('already_in_state', 409, { field, why: 'conflict' }))
      expect(await within(dialog()).findByText(t(key))).toBeInTheDocument()
      await waitFor(() => expect(requests(fn, 'GET', '/v1/admin/modules/m1/nodes').length).toBeGreaterThan(1))
      noRaw()
    })

    it('a re-audit with no health watcher is answered in words', async () => {
      await ask('reaudit', () => apiError('module_unavailable', 503, { module: 'm1' }))
      expect(await within(dialog()).findByText(t('admin.m1.noWatcher'))).toBeInTheDocument()
      noRaw()
    })

    it('a drain that module 1 could not take is answered differently (it is not the health watcher)', async () => {
      await ask('drain', () => apiError('module_unavailable', 503, { module: 'm1' }))
      expect(await within(dialog()).findByText(t('admin.m1.unavailable'))).toBeInTheDocument()
      expect(within(dialog()).queryByText(t('admin.m1.noWatcher'))).not.toBeInTheDocument()
    })

    it.each([
      ['module_error', 502, { module: 'm1', reason: 'unverified' }, 'error.module_error'],
      ['rate_limited', 429, undefined, 'error.rate_limited'],
      ['audit_unavailable', 503, undefined, 'error.audit_unavailable'],
    ] as const)('%s is answered by the shared line, and the dialog stays open', async (code, status, details, key) => {
      await ask('drain', () => apiError(code, status, details as Record<string, unknown> | undefined))
      expect(await within(dialog()).findByText(t(key))).toBeInTheDocument()
      expect(screen.getByRole('dialog')).toBeInTheDocument()
      noRaw()
    })

    it('a node module 1 no longer knows is answered in words and the list is read again', async () => {
      const fn = await ask('drain', () => apiError('not_found', 404))
      expect(await within(dialog()).findByText(t('admin.m1.notFound'))).toBeInTheDocument()
      await waitFor(() => expect(requests(fn, 'GET', '/v1/admin/modules/m1/nodes').length).toBeGreaterThan(1))
    })

    it('shows the platform\'s refusal of a reason in the reason box', async () => {
      await ask('drain', () => apiError('reason_required', 400))
      expect(await within(dialog()).findByText(t('error.reason_required'))).toBeInTheDocument()
    })
  })
})

describe('the warm-up cap', () => {
  const answered = (cap: number | null) => ({ node: makeM1Node({ warmup: { ...makeM1Node().warmup, cap_override: cap, effective_cap: cap ?? 50 } }), operation: makeOperation({ action: cap === null ? 'node.warmup_cap.clear' : 'node.warmup_cap.set' }) })
  const capBox = () => within(dialog()).getByRole('spinbutton', { name: new RegExp(`^${t('admin.m1.cap.label')}`) })

  it('is set within the ceiling: the whole number and the reason go to module 1, and the row shows the cap module 1 answered with', async () => {
    const fn = await openNodes(page([makeM1Node()]), { ...NO_AUDIT, [CAP_PUT('node-a')]: answered(25) })
    fireEvent.click(nodeButton('cap', 'node-a'))
    expect(dialog()).toHaveAccessibleName(t('admin.m1.cap.title'))
    expect(within(dialog()).getByText(t('admin.m1.cap.hint', { ceiling: '5,000' }))).toBeInTheDocument()
    type(capBox(), '25')
    type(reasonBox(), 'warming up slowly')
    press(t('admin.m1.cap.confirm'))
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m1/nodes/node-a/warmup-cap')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/nodes/node-a/warmup-cap')[0]?.body).toEqual({ cap: 25, reason: 'warming up slowly' })
    expect(await screen.findByText(t('admin.m1.cap.done', { id: 'node-a', cap: '25' }))).toBeInTheDocument()
    expect(row('node-a').getByText(t('admin.m1.warmup.own', { cap: '25' }))).toBeInTheDocument()
  })

  it.each(['', '0', '-3', '2.5', 'abc'])('refuses "%s" where it is typed and sends nothing', async (typed) => {
    const fn = await openNodes(page([makeM1Node()]), { ...NO_AUDIT, [CAP_PUT('node-a')]: answered(25) })
    fireEvent.click(nodeButton('cap', 'node-a'))
    type(reasonBox(), 'warming up slowly')
    if (typed !== '') type(capBox(), typed)
    press(t('admin.m1.cap.confirm'))
    expect(within(dialog()).getByText(t('admin.m1.cap.needNumber'))).toBeInTheDocument()
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/nodes/node-a/warmup-cap')).toHaveLength(0)
  })

  it('a number above the ceiling is refused by module 1 and the refusal says the ceiling in words; the row is unchanged', async () => {
    const fn = await openNodes(page([makeM1Node()]), { ...NO_AUDIT, [CAP_PUT('node-a')]: () => apiError('invalid_value', 400, { field: 'cap', why: 'out_of_range' }) })
    fireEvent.click(nodeButton('cap', 'node-a'))
    type(capBox(), '9000')
    type(reasonBox(), 'too much')
    press(t('admin.m1.cap.confirm'))
    expect(await within(dialog()).findByText(t('admin.m1.cap.outOfRange', { ceiling: '5,000' }))).toBeInTheDocument()
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/nodes/node-a/warmup-cap')[0]?.body).toEqual({ cap: 9000, reason: 'too much' })
    expect(row('node-a').getByText(t('admin.m1.warmup.global', { cap: '50' }))).toBeInTheDocument()
    noRaw()
  })

  it('says a cap that is the one in force changed nothing', async () => {
    await openNodes(page([makeM1Node()]), { ...NO_AUDIT, [CAP_PUT('node-a')]: { ...answered(25), operation: makeOperation({ outcome: 'unchanged', id: null, at: null }) } })
    fireEvent.click(nodeButton('cap', 'node-a'))
    type(capBox(), '25')
    type(reasonBox(), 'again')
    press(t('admin.m1.cap.confirm'))
    expect(await screen.findByText(t('admin.m1.cap.unchanged', { id: 'node-a', cap: '25' }))).toBeInTheDocument()
  })

  it('is removed with a reason: null goes to module 1 and the node follows the global limit again', async () => {
    const own = makeM1Node({ warmup: { ...makeM1Node().warmup, cap_override: 25, effective_cap: 25 } })
    const fn = await openNodes(page([own]), { ...NO_AUDIT, [CAP_PUT('node-a')]: answered(null) })
    fireEvent.click(nodeButton('capClear', 'node-a'))
    expect(dialog()).toHaveAccessibleName(t('admin.m1.capClear.title'))
    press(t('admin.m1.capClear.confirm'))
    expect(within(dialog()).getByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/nodes/node-a/warmup-cap')).toHaveLength(0)
    type(reasonBox(), 'warm-up is done')
    press(t('admin.m1.capClear.confirm'))
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m1/nodes/node-a/warmup-cap')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/nodes/node-a/warmup-cap')[0]?.body).toEqual({ cap: null, reason: 'warm-up is done' })
    expect(await screen.findByText(t('admin.m1.capClear.done', { id: 'node-a' }))).toBeInTheDocument()
    expect(row('node-a').getByText(t('admin.m1.warmup.global', { cap: '50' }))).toBeInTheDocument()
  })

  it('opens with the node\'s own cap in the box', async () => {
    const own = makeM1Node({ warmup: { ...makeM1Node().warmup, cap_override: 25, effective_cap: 25 } })
    await openNodes(page([own]))
    fireEvent.click(nodeButton('cap', 'node-a'))
    expect(capBox()).toHaveValue(25)
  })
})

describe('module 1\'s own record', () => {
  const entries = [
    makeAuditEntry({ id: 'e3', action: 'config.set', target: 'queue_drain_batch_size', requested_by: 'Grace', reason: 'bigger batches', at: '2026-11-29T12:00:00Z' }),
    makeAuditEntry({ id: 'e2', action: 'node.warmup_cap.set', target: 'node-a', requested_by: 'Ada', reason: 'slow warm-up', at: '2026-11-29T11:00:00Z' }),
    makeAuditEntry({ id: 'e1', action: 'something.new', target: 'node-z', requested_by: 'Ada', reason: 'x1y', outcome: 'odd', at: '2026-11-29T10:00:00Z' }),
  ]

  it('lists the changes newest first, each in a sentence, with who, what it was about, the result and the reason; a word it has no line for reads as "Another change"', async () => {
    await openNodes(undefined, { [AUDIT]: page(entries) })
    const first = within(await screen.findByTestId('admin-m1-record-e3'))
    expect(first.getByText(t('admin.m1.record.action.config.set'))).toBeInTheDocument()
    expect(first.getByText('Grace')).toBeInTheDocument()
    expect(first.getByText('queue_drain_batch_size')).toBeInTheDocument()
    expect(first.getByText(t('admin.m1.record.result.applied'))).toBeInTheDocument()
    expect(first.getByText('bigger batches')).toBeInTheDocument()
    expect(within(screen.getByTestId('admin-m1-record-e2')).getByText(t('admin.m1.record.action.node.warmup_cap.set'))).toBeInTheDocument()
    const odd = within(screen.getByTestId('admin-m1-record-e1'))
    expect(odd.getByText(t('admin.m1.record.action.other'))).toBeInTheDocument()
    expect(odd.getByText(t('admin.m1.record.result.other'))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('something.new')
    const rows = screen.getAllByTestId(/^admin-m1-record-/).map((r) => r.getAttribute('data-testid'))
    expect(rows).toEqual(['admin-m1-record-e3', 'admin-m1-record-e2', 'admin-m1-record-e1'])
  })

  it('narrows by the kind of change and by the node or setting, and goes back to the first page when it does', async () => {
    const fn = await openNodes(undefined, { [AUDIT]: page(entries) })
    await screen.findByTestId('admin-m1-record-e3')
    const form = within(screen.getByRole('form', { name: t('admin.m1.record.title') }))
    type(form.getByRole('combobox', { name: t('admin.m1.record.filter.action') }), 'node.drain')
    type(form.getByRole('textbox', { name: t('admin.m1.record.filter.target') }), ' node-a ')
    fireEvent.click(form.getByRole('button', { name: t('admin.m1.record.filter.apply') }))
    await waitFor(() => expect(requests(fn, 'GET', '/v1/admin/modules/m1/audit').some((r) => r.query.get('action') === 'node.drain' && r.query.get('target') === 'node-a')).toBe(true))
    // control: the first request had no filter
    expect(requests(fn, 'GET', '/v1/admin/modules/m1/audit')[0]?.query.get('action')).toBeNull()
  })

  it('pages with the cursor module 1 gave', async () => {
    const fn = await openNodes(undefined, { [AUDIT]: (url: URL) => (url.searchParams.get('cursor') === 'next-1' ? page([entries[2]]) : { items: [entries[0]], next_cursor: 'next-1' }) })
    await screen.findByTestId('admin-m1-record-e3')
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    expect(await screen.findByTestId('admin-m1-record-e1')).toBeInTheDocument()
    expect(requests(fn, 'GET', '/v1/admin/modules/m1/audit').some((r) => r.query.get('cursor') === 'next-1')).toBe(true)
    expect(screen.queryByTestId('admin-m1-record-e3')).not.toBeInTheDocument()
  })

  it('shows a failed read in words', async () => {
    await openNodes(undefined, { [AUDIT]: () => apiError('module_error', 502, { module: 'm1' }) })
    expect(await screen.findByText(t('error.module_error'))).toBeInTheDocument()
    noRaw()
  })
})

describe('the settings of module 1', () => {
  const OVERRIDDEN: Partial<M1Dial> = {
    key: 'frontdoor_mode',
    value: 'accept_and_defer',
    default_value: 'serving',
    env_value: 'serving',
    value_type: 'string',
    allowed: ['serving', 'accept_and_defer', 'reject'],
    source: 'override',
    description: 'Kill-switch rung 4.',
    override: { set_by: 'Ada', set_by_id: '0a000000-0000-4000-8000-000000000009', set_at: '2026-11-29T10:00:00Z', reason: 'the incident', audit_id: null },
  }
  const dials = (): M1Dial[] => [
    makeM1Dial(),
    makeM1Dial(OVERRIDDEN),
    makeM1Dial({ key: 'alerts_on', value: true, default_value: true, env_value: true, value_type: 'boolean', description: 'Raise alerts.' }),
    makeM1Dial({ key: 'smtp_mode', value: 'live', default_value: 'live', value_type: 'string', reloadable: false, restart_reason: 'The SMTP stage is built when module 1 starts.', description: 'The SMTP mode.' }),
    makeM1Dial({ key: 'operator_key_hashes', value: '[set]', default_value: '[unset]', env_value: '[set]', value_type: 'string', reloadable: false, secret: true, hidden: true, description: 'Who may call.' }),
    makeM1Dial({ key: 'external_daily_cap', value: null, default_value: null, env_value: null, description: 'Vendor units per day; unset means not enforced.' }),
  ]

  async function openDials(items: M1Dial[] = dials(), extra: Record<string, unknown> = {}): Promise<Fetch> {
    const { fn } = await openAdmin('/admin/modules?section=dials', { 'GET /v1/admin/modules/m2/config': page([]), [CONFIG]: page(items), ...extra })
    await screen.findByRole('heading', { level: 2, name: t('admin.modules.dials.title') })
    type(screen.getByRole('combobox', { name: t('admin.modules.dials.module.label') }), 'm1')
    await screen.findByTestId('admin-m1-dial-queue_drain_batch_size')
    return fn
  }
  const dialRow = (key: string) => within(screen.getByTestId(`admin-m1-dial-${key}`))
  const edit = (key: string) => fireEvent.click(screen.getByRole('button', { name: t('admin.m1.dials.edit.for', { key }) }))
  const newValue = () => within(dialog()).getByLabelText(new RegExp(`^${t('admin.m1.dials.editor.label')}`))

  it('lists them: the ones module 1 can change live have Edit; the restart-only ones are read only and give the reason; a secret is never shown; an override says who, when and why', async () => {
    await openDials()
    expect(screen.getByRole('heading', { level: 3, name: t('admin.m1.dials.title') })).toBeInTheDocument()
    expect(dialRow('queue_drain_batch_size').getByText('10')).toBeInTheDocument()
    expect(dialRow('queue_drain_batch_size').getByText(t('admin.m1.dials.source.env'))).toBeInTheDocument()
    expect(dialRow('queue_drain_batch_size').getByText(t('admin.m1.dials.rule', { rule: 'integer > 0' }))).toBeInTheDocument()
    expect(screen.getByRole('button', { name: t('admin.m1.dials.edit.for', { key: 'queue_drain_batch_size' }) })).toBeInTheDocument()
    // overridden
    const o = dialRow('frontdoor_mode')
    expect(o.getByText(t('admin.m1.dials.source.override'))).toBeInTheDocument()
    expect(o.getByText(t('admin.m1.dials.override.by', { name: 'Ada', time: formatWhen('2026-11-29T10:00:00Z') }))).toBeInTheDocument()
    expect(o.getByText(t('admin.m1.dials.override.reason', { reason: 'the incident' }))).toBeInTheDocument()
    expect(o.getByText(t('admin.m1.dials.override.back', { value: 'serving' }))).toBeInTheDocument()
    expect(screen.getByRole('button', { name: t('admin.m1.dials.clear.for', { key: 'frontdoor_mode' }) })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: t('admin.m1.dials.clear.for', { key: 'queue_drain_batch_size' }) })).not.toBeInTheDocument()
    // restart-only: no edit control at all, and the reason is shown
    const r = dialRow('smtp_mode')
    expect(r.queryAllByRole('button')).toEqual([])
    expect(r.getByText(t('admin.m1.dials.restartOnly'))).toBeInTheDocument()
    expect(r.getByText(t('admin.m1.dials.restartWhy', { reason: 'The SMTP stage is built when module 1 starts.' }))).toBeInTheDocument()
    // a secret: the platform sends "[set]", the screen shows it, offers nothing
    const k = dialRow('operator_key_hashes')
    expect(k.getByText('[set]')).toBeInTheDocument()
    expect(k.getByText(t('admin.m1.dials.hidden'))).toBeInTheDocument()
    expect(k.queryAllByRole('button')).toEqual([])
    // a dial that is not set
    expect(dialRow('external_daily_cap').getByText(t('admin.m1.dials.value.unset'))).toBeInTheDocument()
    noRaw()
  })

  it('narrows by a search, by "overridden only" and by "changeable only", and says when nothing matches', async () => {
    await openDials()
    expect(screen.getByText(t('admin.m1.dials.count', { shown: 6, total: 6 }))).toBeInTheDocument()
    type(screen.getByRole('searchbox', { name: new RegExp(`^${t('admin.m1.dials.search.label')}`) }), 'smtp')
    expect(screen.getByText(t('admin.m1.dials.count', { shown: 1, total: 6 }))).toBeInTheDocument()
    type(screen.getByRole('searchbox', { name: new RegExp(`^${t('admin.m1.dials.search.label')}`) }), 'nothing like this')
    expect(screen.getByText(t('admin.m1.dials.empty'))).toBeInTheDocument()
    type(screen.getByRole('searchbox', { name: new RegExp(`^${t('admin.m1.dials.search.label')}`) }), '')
    fireEvent.click(screen.getByRole('checkbox', { name: t('admin.m1.dials.onlyOverridden') }))
    expect(screen.getByText(t('admin.m1.dials.count', { shown: 1, total: 6 }))).toBeInTheDocument()
    fireEvent.click(screen.getByRole('checkbox', { name: t('admin.m1.dials.onlyOverridden') }))
    fireEvent.click(screen.getByRole('checkbox', { name: t('admin.m1.dials.onlyChangeable') }))
    expect(screen.getByText(t('admin.m1.dials.count', { shown: 4, total: 6 }))).toBeInTheDocument()
    expect(screen.queryByTestId('admin-m1-dial-smtp_mode')).not.toBeInTheDocument()
  })

  it('edits a whole number with a reason: nothing is sent for a bad number or a missing reason, the value goes as a number, and the row is the dial module 1 answered with (now an override)', async () => {
    const saved = makeM1Dial({ value: 25, source: 'override', override: { set_by: 'Ada', set_by_id: 'x', set_at: '2026-11-29T11:00:00Z', reason: 'bigger batches', audit_id: null } })
    const fn = await openDials(undefined, { [DIAL_PUT('queue_drain_batch_size')]: { config: saved, operation: makeOperation({ action: 'config.set', target: 'queue_drain_batch_size' }) } })
    edit('queue_drain_batch_size')
    expect(dialog()).toHaveAccessibleName(t('admin.m1.dials.dialog.title', { key: 'queue_drain_batch_size' }))
    expect(newValue()).toHaveValue(10)
    type(newValue(), '2.5')
    type(reasonBox(), 'bigger batches')
    press(t('admin.m1.dials.save'))
    expect(within(dialog()).getByText(t('admin.m1.dials.editor.needInteger'))).toBeInTheDocument()
    type(newValue(), '25')
    type(reasonBox(), 'x')
    press(t('admin.m1.dials.save'))
    expect(within(dialog()).getByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/queue_drain_batch_size')).toHaveLength(0)
    type(reasonBox(), 'bigger batches')
    press(t('admin.m1.dials.save'))
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/queue_drain_batch_size')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/queue_drain_batch_size')[0]?.body).toEqual({ value: 25, reason: 'bigger batches' })
    expect(await screen.findByText(t('admin.m1.dials.done.set', { key: 'queue_drain_batch_size', value: '25' }))).toBeInTheDocument()
    const r = dialRow('queue_drain_batch_size')
    expect(r.getByText('25')).toBeInTheDocument()
    expect(r.getByText(t('admin.m1.dials.source.override'))).toBeInTheDocument()
    expect(r.getByText(t('admin.m1.dials.override.reason', { reason: 'bigger batches' }))).toBeInTheDocument()
  })

  it('edits a choice from the words module 1 accepts, and a switch', async () => {
    const fn = await openDials(undefined, {
      [DIAL_PUT('frontdoor_mode')]: { config: makeM1Dial({ ...OVERRIDDEN, value: 'reject' }), operation: makeOperation({ action: 'config.set' }) },
      [DIAL_PUT('alerts_on')]: { config: makeM1Dial({ key: 'alerts_on', value: false, value_type: 'boolean' }), operation: makeOperation({ action: 'config.set' }) },
    })
    edit('frontdoor_mode')
    const select = newValue() as HTMLSelectElement
    expect(within(select).getAllByRole('option').map((o) => o.textContent)).toEqual([t('admin.m1.dials.editor.needChoice'), 'serving', 'accept_and_defer', 'reject'])
    type(select, 'reject')
    type(reasonBox(), 'refuse for now')
    press(t('admin.m1.dials.save'))
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/frontdoor_mode')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/frontdoor_mode')[0]?.body).toEqual({ value: 'reject', reason: 'refuse for now' })
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    edit('alerts_on')
    const box = within(dialog()).getByRole('checkbox', { name: t('admin.m1.dials.editor.boolean') })
    expect(box).toBeChecked()
    fireEvent.click(box)
    type(reasonBox(), 'too noisy')
    press(t('admin.m1.dials.save'))
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/alerts_on')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/alerts_on')[0]?.body).toEqual({ value: false, reason: 'too noisy' })
  })

  it('says a value that is the one in force changed nothing', async () => {
    await openDials(undefined, { [DIAL_PUT('queue_drain_batch_size')]: { config: makeM1Dial(), operation: makeOperation({ outcome: 'unchanged', id: null, at: null }) } })
    edit('queue_drain_batch_size')
    type(reasonBox(), 'the same')
    press(t('admin.m1.dials.save'))
    expect(await screen.findByText(t('admin.m1.dials.done.unchanged', { key: 'queue_drain_batch_size' }))).toBeInTheDocument()
  })

  it('clears an override with a reason, and shows the setting back at its own configuration', async () => {
    const back = makeM1Dial({ ...OVERRIDDEN, value: 'serving', source: 'env', override: null })
    const fn = await openDials(undefined, { [DIAL_CLEAR('frontdoor_mode')]: { config: back, operation: makeOperation({ action: 'config.clear' }) } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.m1.dials.clear.for', { key: 'frontdoor_mode' }) }))
    expect(dialog()).toHaveAccessibleName(t('admin.m1.dials.clearDialog.title', { key: 'frontdoor_mode' }))
    expect(within(dialog()).getByText(t('admin.m1.dials.override.back', { value: 'serving' }))).toBeInTheDocument()
    press(t('admin.m1.dials.clearDialog.confirm'))
    expect(within(dialog()).getByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/modules/m1/config/frontdoor_mode/clear')).toHaveLength(0)
    type(reasonBox(), 'the incident is over')
    press(t('admin.m1.dials.clearDialog.confirm'))
    await waitFor(() => expect(requests(fn, 'POST', '/v1/admin/modules/m1/config/frontdoor_mode/clear')).toHaveLength(1))
    expect(requests(fn, 'POST', '/v1/admin/modules/m1/config/frontdoor_mode/clear')[0]?.body).toEqual({ reason: 'the incident is over' })
    expect(await screen.findByText(t('admin.m1.dials.done.clear', { key: 'frontdoor_mode', value: 'serving' }))).toBeInTheDocument()
    expect(dialRow('frontdoor_mode').getByText(t('admin.m1.dials.source.env'))).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: t('admin.m1.dials.clear.for', { key: 'frontdoor_mode' }) })).not.toBeInTheDocument()
  })

  it.each([
    ['restart_required', 422, undefined, 'error.restart_required'],
    ['invalid_value', 400, { field: 'value', why: 'out_of_range' }, 'error.validation_failed.out_of_range'],
    ['invalid_value', 400, { field: 'value', why: 'malformed' }, 'error.validation_failed.malformed'],
    ['module_error', 502, { module: 'm1', reason: 'unverified' }, 'error.module_error'],
    ['module_unavailable', 503, { module: 'm1' }, 'admin.m1.unavailable'],
    ['already_in_state', 409, { field: 'key', why: 'conflict' }, 'admin.m1.already.noOverride'],
  ] as const)('%s (%s) is answered in words and the dialog stays open', async (code, status, details, key) => {
    await openDials(undefined, { [DIAL_PUT('queue_drain_batch_size')]: () => apiError(code, status, details as Record<string, unknown> | undefined) })
    edit('queue_drain_batch_size')
    type(newValue(), '99999')
    type(reasonBox(), 'bigger batches')
    press(t('admin.m1.dials.save'))
    expect(await within(dialog()).findByText(t(key))).toBeInTheDocument()
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    noRaw()
  })

  it('names the setting an ordering rule is about', async () => {
    await openDials(undefined, { [DIAL_PUT('queue_drain_batch_size')]: () => apiError('invalid_value', 400, { field: 'canary_warmup_cap', why: 'ordering' }) })
    edit('queue_drain_batch_size')
    type(reasonBox(), 'bigger batches')
    press(t('admin.m1.dials.save'))
    expect(await within(dialog()).findByText(t('admin.m1.dials.ordering', { key: 'canary_warmup_cap' }))).toBeInTheDocument()
  })

  it('tells what to do after a result that could not be confirmed', async () => {
    await openDials(undefined, { [DIAL_PUT('queue_drain_batch_size')]: () => apiError('module_error', 502, { module: 'm1', reason: 'unverified' }) })
    edit('queue_drain_batch_size')
    type(reasonBox(), 'bigger batches')
    press(t('admin.m1.dials.save'))
    expect(await within(dialog()).findByText(t('admin.m1.dials.unverifiedHint'))).toBeInTheDocument()
  })

  it('never sends a request for a setting that needs a restart (there is no control to send one)', async () => {
    const fn = await openDials()
    expect(screen.queryByRole('button', { name: t('admin.m1.dials.edit.for', { key: 'smtp_mode' }) })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: t('admin.m1.dials.edit.for', { key: 'operator_key_hashes' }) })).not.toBeInTheDocument()
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/smtp_mode')).toHaveLength(0)
  })

  it('shows a failed read in words with a way to try again', async () => {
    let fail = true
    await openAdmin('/admin/modules?section=dials', { 'GET /v1/admin/modules/m2/config': page([]), [CONFIG]: () => (fail ? apiError('module_unavailable', 503) : page(dials())) })
    await screen.findByRole('heading', { level: 2, name: t('admin.modules.dials.title') })
    type(screen.getByRole('combobox', { name: t('admin.modules.dials.module.label') }), 'm1')
    expect(await screen.findByText(t('error.module_unavailable'))).toBeInTheDocument()
    fail = false
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByTestId('admin-m1-dial-queue_drain_batch_size')).toBeInTheDocument()
  })
})
