import { readFileSync } from 'node:fs'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { maybeT, t } from '../../../copy/index.ts'
import { fakeClient, mockApi, renderApp, resetForTest, signInForTest } from '../../../test/helpers.tsx'
import { ADMIN_ME, ANN, adminClient, callsTo, headerOf, makeAuditEntry, queryOf } from '../monitor/testkit.ts'
import { DetailsList, detailItems } from './details.tsx'
import { AUDIT_ACTIONS, ENTRY_TYPES, filtersFromQuery, filtersKey, isUuid, toLocalInput, toRfc3339 } from './filters.ts'

beforeEach(async () => {
  resetForTest()
  await signInForTest(adminClient())
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

const ADMIN_ID = '99999999-9999-4999-8999-999999999999'
const page = (...entries: ReturnType<typeof makeAuditEntry>[]) => ({ entries, next_cursor: '' })
const row = (id: number) => screen.getByTestId(`admin-audit-row-${id}`)
const when = (iso: string) => new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'medium' }).format(new Date(iso))
const lastQuery = (api: ReturnType<typeof mockApi>) => queryOf(callsTo(api, 'GET', '/v1/admin/audit').at(-1)!)

describe('the audit table', () => {
  it('shows time to the second, administrator, action in words and as its code, target, user, reason and details', async () => {
    const entry = makeAuditEntry(7, { created_at: '2026-12-01T09:05:07Z' })
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page(entry) })
    renderApp('/admin/audit')
    expect(await screen.findByRole('heading', { level: 1, name: t('admin.audit.title') })).toBeInTheDocument()
    const r = await screen.findByTestId('admin-audit-row-7')
    expect(within(r).getByText(when(entry.created_at))).toBeInTheDocument()
    expect(within(r).getByText('Root Admin')).toBeInTheDocument()
    expect(within(r).getByText(t('admin.audit.action.credits.grant'))).toBeInTheDocument()
    expect(within(r).getByText('credits.grant')).toBeInTheDocument()
    expect(within(r).getByText('user')).toBeInTheDocument()
    expect(within(r).getByText(ANN.id)).toBeInTheDocument()
    expect(within(r).getByText(ANN.email)).toBeInTheDocument()
    expect(within(r).getByText('welcome credits')).toBeInTheDocument()
    expect(within(r).getByText('amount')).toBeInTheDocument()
    expect(within(r).getByText('500')).toBeInTheDocument()
  })

  it('says a row about no user has none, marks a content view as one, and shows an action it has no words for by its code only', async () => {
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': page(
        makeAuditEntry(1, { target_user: null, action: 'unit_cost.update', details: null }),
        makeAuditEntry(2, { entry_type: 'content_view', action: 'content.items' }),
        makeAuditEntry(3, { action: 'brand.new_action' }),
      ),
    })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    expect(within(row(1)).getByText(t('admin.audit.noUser'))).toBeInTheDocument()
    expect(within(row(1)).getByText(t('admin.audit.details.empty'))).toBeInTheDocument()
    expect(within(row(2)).getByText(t('admin.audit.entryType.content_view'))).toBeInTheDocument()
    expect(within(row(1)).queryByText(t('admin.audit.entryType.content_view'))).not.toBeInTheDocument() // paired control
    expect(within(row(3)).getByText('brand.new_action')).toBeInTheDocument()
    expect(within(row(3)).queryByText(t('admin.audit.action.credits.grant'))).not.toBeInTheDocument()
  })

  it('is a table with a name, column headers and a row header, and says when the log (or the filtered log) is empty', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page() })
    renderApp('/admin/audit')
    expect(await screen.findByText(t('admin.audit.empty.title'))).toBeInTheDocument()
    expect(screen.getByRole('region', { name: t('admin.audit.caption') })).toBeInTheDocument()
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(
      ['time', 'admin', 'action', 'target', 'user', 'reason', 'details'].map((c) => t(`admin.audit.col.${c}` as 'admin.audit.col.time')),
    )
  })

  it('names the filter as the reason when a filtered log is empty', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page() })
    renderApp('/admin/audit?action=credits.grant')
    expect(await screen.findByText(t('admin.audit.empty.filtered'))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.audit.empty.title'))).not.toBeInTheDocument()
  })

  it('shows the catalogue wording of a failure and Try again asks again', async () => {
    let fail = true
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': () => (fail ? new Response(JSON.stringify({ error: { code: 'internal_error', message: 'SERVER-SAID-NO', request_id: 'req_1' } }), { status: 500 }) : page(makeAuditEntry(1))),
    })
    renderApp('/admin/audit')
    expect(await screen.findByRole('alert')).toHaveTextContent(t('error.internal_error'))
    expect(document.body.textContent).not.toContain('SERVER-SAID-NO')
    fail = false
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByTestId('admin-audit-row-1')).toBeInTheDocument()
  })

  it('pages with the cursor of the platform, forward and back, and the empty cursor is the end', async () => {
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': (url: URL) => (url.searchParams.get('cursor') === 'c2' ? page(makeAuditEntry(2)) : { entries: [makeAuditEntry(1)], next_cursor: 'c2' }),
    })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    expect(screen.getByRole('button', { name: t('common.pagination.previous') })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-audit-row-2')
    expect(lastQuery(api)).toEqual({ cursor: 'c2' })
    expect(screen.getByRole('button', { name: t('common.pagination.next') })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.previous') }))
    await screen.findByTestId('admin-audit-row-1')
  })
})

describe('details', () => {
  it('lists scalar members by name and value, and nested ones only as a count of items', () => {
    expect(detailItems({ module: 'm1', amount: 500, ok: true, off: false, nothing: null, ids: ['a', 'b'], more: { x: 1, y: 2, z: 3 }, one: [1] })).toEqual([
      { key: 'module', text: 'm1', nested: false },
      { key: 'amount', text: '500', nested: false },
      { key: 'ok', text: t('admin.audit.details.yes'), nested: false },
      { key: 'off', text: t('admin.audit.details.no'), nested: false },
      { key: 'nothing', text: t('admin.audit.details.none'), nested: false },
      { key: 'ids', text: '[2 items]', nested: true },
      { key: 'more', text: '[3 items]', nested: true },
      { key: 'one', text: '[1 item]', nested: true },
    ])
  })

  it('shows nothing for no details, and one line for details that are not an object', () => {
    expect(detailItems(null)).toEqual([])
    expect(detailItems(undefined)).toEqual([])
    expect(detailItems({})).toEqual([])
    expect(detailItems([1, 2, 3])).toEqual([{ key: '', text: '[3 items]', nested: true }])
    expect(detailItems('a bare word')).toEqual([{ key: '', text: 'a bare word', nested: false }])
    expect(detailItems(42)).toEqual([{ key: '', text: '42', nested: false }])
  })

  it('cuts a long text, so one row cannot swallow the table', () => {
    const [item] = detailItems({ old: 'x'.repeat(5000) })
    expect(item?.text.length).toBeLessThan(200)
    expect(item?.text.endsWith('…')).toBe(true)
  })

  it('renders a definition list, never a dump of the JSON (paired control: a nested object is not expanded)', () => {
    const { container } = render(<DetailsList details={{ module: 'm2', ids: ['a', 'b'], deep: { secret_looking: 'visible only if expanded' } }} />)
    expect(container.querySelector('dl')).not.toBeNull()
    expect(screen.getByText('module').tagName).toBe('DT')
    expect(screen.getByText('m2').tagName).toBe('DD')
    expect(screen.getAllByText('[2 items]').length).toBe(1)
    expect(screen.getByText('[1 item]')).toBeInTheDocument()
    const text = container.textContent ?? ''
    expect(text).not.toMatch(/[{}"]/)
    expect(text).not.toContain('visible only if expanded')
    expect(text).not.toContain('secret_looking')
  })

  it('renders details that are not an object as one line without a list, and none as the words for none', () => {
    const bare = render(<DetailsList details="a bare word" />)
    expect(bare.container.querySelector('dl')).toBeNull()
    expect(bare.container.textContent).toBe('a bare word')
    bare.unmount()
    render(<DetailsList details={null} />)
    expect(screen.getByText(t('admin.audit.details.empty'))).toBeInTheDocument()
  })
})

describe('the filters', () => {
  it('has a label on every control and one on the form, and a closed list of actions, every one in words', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page() })
    renderApp('/admin/audit')
    await screen.findByText(t('admin.audit.empty.title'))
    expect(screen.getByRole('search', { name: t('admin.audit.filters') })).toBeInTheDocument()
    for (const label of ['admin', 'user', 'action', 'entryType', 'from', 'to'] as const) {
      expect(screen.getByLabelText(t(`admin.audit.filter.${label}` as 'admin.audit.filter.admin')), label).toBeInTheDocument()
    }
    expect(screen.getByLabelText(t('admin.audit.filter.from'))).toHaveAttribute('type', 'datetime-local')
    const actions = within(screen.getByLabelText(t('admin.audit.filter.action'))).getAllByRole('option')
    expect(actions).toHaveLength(AUDIT_ACTIONS.length + 1)
    expect(actions.slice(1).map((o) => o.getAttribute('value'))).toEqual([...AUDIT_ACTIONS])
    for (const action of AUDIT_ACTIONS) expect(maybeT(`admin.audit.action.${action}`), action).not.toBeNull()
    expect(within(screen.getByLabelText(t('admin.audit.filter.entryType'))).getAllByRole('option').map((o) => o.getAttribute('value'))).toEqual(['', ...ENTRY_TYPES])
  })

  it('nothing is asked until Apply, and then the query holds exactly the filters chosen', async () => {
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page(makeAuditEntry(1)) })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    expect(lastQuery(api)).toEqual({})
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.admin')), { target: { value: ADMIN_ID.toUpperCase() } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.user')), { target: { value: ANN.id } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.action')), { target: { value: 'credits.grant' } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.entryType')), { target: { value: 'content_view' } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.from')), { target: { value: '2026-12-01T09:30' } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.to')), { target: { value: '2026-12-02T10:00' } })
    expect(callsTo(api, 'GET', '/v1/admin/audit')).toHaveLength(1) // typing asks for nothing
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.filter.apply') }))

    await waitFor(() => expect(callsTo(api, 'GET', '/v1/admin/audit').length).toBe(2))
    expect(lastQuery(api)).toEqual({
      admin_id: ADMIN_ID,
      user_id: ANN.id,
      action: 'credits.grant',
      entry_type: 'content_view',
      from: new Date('2026-12-01T09:30').toISOString().replace(/\.\d{3}Z$/, 'Z'),
      to: new Date('2026-12-02T10:00').toISOString().replace(/\.\d{3}Z$/, 'Z'),
    })
    // the applied filters are in the address bar, so a reload and a link keep them
    expect(window.location.search).toContain('action=credits.grant')
  })

  it('starts from the address bar: the form shows the filters and the first call carries them (the link from a user screen)', async () => {
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page(makeAuditEntry(1)) })
    renderApp(`/admin/audit?user_id=${ANN.id}&action=job.cancel&from=2026-12-01T09:30:00Z`)
    await screen.findByTestId('admin-audit-row-1')
    expect(lastQuery(api)).toEqual({ user_id: ANN.id, action: 'job.cancel', from: '2026-12-01T09:30:00Z' })
    expect(screen.getByLabelText(t('admin.audit.filter.user'))).toHaveValue(ANN.id)
    expect(screen.getByLabelText(t('admin.audit.filter.action'))).toHaveValue('job.cancel')
    expect(screen.getByLabelText(t('admin.audit.filter.from'))).toHaveValue(toLocalInput('2026-12-01T09:30:00Z'))
  })

  it('Clear filters removes them all, and it is disabled when there are none (paired control)', async () => {
    const react = vi.spyOn(console, 'error') // a filter that changes remounts the form and the table: React must not report two children with one key
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page(makeAuditEntry(1)) })
    renderApp('/admin/audit?action=job.cancel&entry_type=action')
    await screen.findByTestId('admin-audit-row-1')
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.filter.clear') }))
    await waitFor(() => expect(lastQuery(api)).toEqual({}))
    expect(window.location.search).toBe('')
    expect(screen.getByRole('button', { name: t('admin.audit.filter.clear') })).toBeDisabled()
    expect(react).not.toHaveBeenCalled()
  })

  it('looks an address up and filters by the id of the one user that has exactly it', async () => {
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': page(makeAuditEntry(1)),
      'GET /v1/admin/users': { users: [{ id: '55555555-5555-4555-8555-555555555555', email: 'ann@example.test.au' }, { id: ANN.id, email: 'Ann@Example.test' }], next_cursor: '' },
    })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.user')), { target: { value: 'ann@example.test' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.filter.apply') }))
    await waitFor(() => expect(lastQuery(api)).toEqual({ user_id: ANN.id }))
    expect(queryOf(callsTo(api, 'GET', '/v1/admin/users')[0]!)).toEqual({ q: 'ann@example.test', limit: '5' })
  })

  it('refuses an address no user has exactly, with a line under the field and no new query', async () => {
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': page(makeAuditEntry(1)),
      'GET /v1/admin/users': { users: [{ id: ANN.id, email: 'ann@example.test.au' }], next_cursor: '' },
    })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.user')), { target: { value: 'ann@example.test' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.filter.apply') }))
    expect(await screen.findByText(t('admin.audit.filter.userNotFound'))).toBeInTheDocument()
    expect(screen.getByLabelText(t('admin.audit.filter.user'))).toBeInvalid()
    expect(callsTo(api, 'GET', '/v1/admin/audit')).toHaveLength(1)
  })

  it('says so when the address could not be looked up, and changes nothing', async () => {
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': page(makeAuditEntry(1)),
      'GET /v1/admin/users': [500, { error: { code: 'internal_error', message: 'x', request_id: 'req_1' } }],
    })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.user')), { target: { value: 'ann@example.test' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.filter.apply') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('error.internal_error'))
    expect(callsTo(api, 'GET', '/v1/admin/audit')).toHaveLength(1)
  })

  it('refuses what is neither an id nor an address, a bad administrator id, and an end that is not after the start, each under its own field, with no query', async () => {
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page(makeAuditEntry(1)) })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.user')), { target: { value: 'not an id' } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.admin')), { target: { value: '1234' } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.from')), { target: { value: '2026-12-02T10:00' } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.to')), { target: { value: '2026-12-01T10:00' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.filter.apply') }))
    expect(await screen.findByText(t('admin.audit.filter.userInvalid'))).toBeInTheDocument()
    expect(screen.getByText(t('admin.audit.filter.adminInvalid'))).toBeInTheDocument()
    expect(screen.getByText(t('admin.audit.filter.toBeforeFrom'))).toBeInTheDocument()
    expect(screen.getByLabelText(t('admin.audit.filter.to'))).toBeInvalid()
    expect(callsTo(api, 'GET', '/v1/admin/audit')).toHaveLength(1)
    // paired control: the same form with valid values goes through
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.user')), { target: { value: ANN.id } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.admin')), { target: { value: ADMIN_ID } })
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.to')), { target: { value: '2026-12-03T10:00' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.filter.apply') }))
    await waitFor(() => expect(callsTo(api, 'GET', '/v1/admin/audit')).toHaveLength(2))
  })

  it('offers the administrators seen in the rows by name, with their ids as the values', async () => {
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': page(
        makeAuditEntry(1),
        makeAuditEntry(2, { admin: { id: '88888888-8888-4888-8888-888888888888', display_name: 'Second Admin' } }),
        makeAuditEntry(3),
      ),
    })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    const input = screen.getByLabelText(t('admin.audit.filter.admin'))
    const list = document.getElementById(input.getAttribute('list') ?? 'none')
    expect(list?.tagName).toBe('DATALIST')
    // the names are collected from the rows in an effect after they are drawn: asked for until they are there (the same assertion, not a weaker one)
    await waitFor(() =>
      expect([...(list?.querySelectorAll('option') ?? [])].map((o) => [o.getAttribute('value'), o.textContent])).toEqual([
        [ADMIN_ID, 'Root Admin'],
        ['88888888-8888-4888-8888-888888888888', 'Second Admin'],
      ]),
    )
  })
})

describe('the filter helpers', () => {
  it('turns a local date and time into an RFC 3339 instant and back, and refuses what is not a time', () => {
    const iso = toRfc3339('2026-12-01T09:30')
    expect(iso).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:00Z$/)
    expect(toLocalInput(iso ?? '')).toBe('2026-12-01T09:30')
    expect(toRfc3339('')).toBeNull()
    expect(toRfc3339('yesterday')).toBeNull()
    expect(toLocalInput('')).toBe('')
    expect(toLocalInput('not a time')).toBe('')
  })

  it('reads only the six filters the API knows from the address bar, and a key that changes when any of them does', () => {
    const q = new URLSearchParams('user_id=u&cursor=zzz&action=a&unknown=1&admin_id=')
    expect(filtersFromQuery(q)).toEqual({ user_id: 'u', action: 'a' })
    expect(filtersKey({ user_id: 'u' })).not.toBe(filtersKey({ admin_id: 'u' }))
    expect(filtersKey({})).toBe(filtersKey({}))
    expect(isUuid(ADMIN_ID)).toBe(true)
    expect(isUuid(`  ${ADMIN_ID.toUpperCase()} `)).toBe(true)
    expect(isUuid('nope')).toBe(false)
  })

  it('knows every action the spec lists (the closed list of Docs/phase-7-spec.md), and the module actions of Docs/admin-api.md', () => {
    const spec = readFileSync('../Docs/phase-7-spec.md', 'utf8').replace(/\r/g, '')
    const start = spec.indexOf('### Audit actions')
    expect(start, 'the section "Audit actions" of the spec was not found: the gate has nothing to check').toBeGreaterThan(-1)
    const section = spec.slice(start, spec.indexOf('\n## ', start))
    const listed = [...section.matchAll(/`([a-z0-9_]+\.[a-z0-9_.]+)`/g)].map((m) => m[1] as string)
    expect(listed.length).toBeGreaterThanOrEqual(15)
    const missing = listed.filter((a) => !(AUDIT_ACTIONS as readonly string[]).includes(a))
    expect(missing, 'an action of the spec that the audit screen cannot filter by').toEqual([])
    const api = readFileSync('../Docs/admin-api.md', 'utf8')
    for (const verb of ['quarantine', 'unquarantine', 'pause', 'unpause', 'disable', 'enable']) {
      expect(api).toContain(`module.account.<verb>`)
      expect(AUDIT_ACTIONS as readonly string[]).toContain(`module.account.${verb}`)
    }
    expect(AUDIT_ACTIONS as readonly string[]).toEqual(expect.arrayContaining(['module.pool.update', 'module.config.update']))
  })

  it('paired control: an action the list does not know is reported', () => {
    expect((AUDIT_ACTIONS as readonly string[]).includes('user.vanish')).toBe(false)
  })
})

describe('the CSV export', () => {
  function stubDownload() {
    const created: Blob[] = []
    const names: string[] = []
    URL.createObjectURL = vi.fn((blob: Blob | MediaSource) => {
      created.push(blob as Blob)
      return 'blob:audit'
    })
    URL.revokeObjectURL = vi.fn()
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      names.push(this.download)
    })
    return { created, names }
  }
  const csv = () => new Response('id,created_at\n1,2026-12-01T09:05:07Z\n', { status: 200, headers: { 'Content-Type': 'text/csv' } })

  it('says under the button that the export is itself recorded', async () => {
    mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page() })
    renderApp('/admin/audit')
    await screen.findByText(t('admin.audit.empty.title'))
    expect(screen.getByRole('button', { name: t('admin.audit.export.button') })).toBeInTheDocument()
    expect(screen.getByText(t('admin.audit.export.note'))).toBeInTheDocument()
    expect(t('admin.audit.export.note')).toMatch(/recorded/)
  })

  it('downloads what the APPLIED filters match through the API client (with the Bearer token), as a file named for the day, and says it is done', async () => {
    const { created, names } = stubDownload()
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page(makeAuditEntry(1)), 'GET /v1/admin/audit.csv': csv })
    renderApp('/admin/audit?action=credits.grant&user_id=' + ANN.id)
    await screen.findByTestId('admin-audit-row-1')
    // a choice typed but not applied is not part of the export
    fireEvent.change(screen.getByLabelText(t('admin.audit.filter.entryType')), { target: { value: 'content_view' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.export.button') }))

    await waitFor(() => expect(names).toHaveLength(1))
    const calls = callsTo(api, 'GET', '/v1/admin/audit.csv')
    expect(calls).toHaveLength(1)
    expect(queryOf(calls[0]!)).toEqual({ action: 'credits.grant', user_id: ANN.id })
    expect(headerOf(calls[0]!, 'Authorization')).toMatch(/^Bearer .+/)
    expect(names[0]).toBe(t('admin.audit.export.fileName', { date: new Date().toISOString().slice(0, 10) }))
    expect(created).toHaveLength(1)
    expect(await created[0]!.text()).toContain('id,created_at')
    expect(await screen.findByText(t('admin.audit.export.done'))).toBeInTheDocument()
    expect(screen.getByText(t('admin.audit.export.done')).getAttribute('role')).toBe('status')
  })

  it('an export with no filter asks for none', async () => {
    stubDownload()
    const api = mockApi({ ...ADMIN_ME, 'GET /v1/admin/audit': page(makeAuditEntry(1)), 'GET /v1/admin/audit.csv': csv })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.export.button') }))
    await waitFor(() => expect(callsTo(api, 'GET', '/v1/admin/audit.csv')).toHaveLength(1))
    expect(queryOf(callsTo(api, 'GET', '/v1/admin/audit.csv')[0]!)).toEqual({})
  })

  it('cannot be started twice while the first is out', async () => {
    stubDownload()
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    const api = mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': page(makeAuditEntry(1)),
      'GET /v1/admin/audit.csv': async () => {
        await held
        return csv()
      },
    })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    const button = screen.getByRole('button', { name: t('admin.audit.export.button') })
    fireEvent.click(button)
    await waitFor(() => expect(button).toHaveAttribute('aria-busy', 'true'))
    fireEvent.click(button)
    release()
    await screen.findByText(t('admin.audit.export.done'))
    expect(callsTo(api, 'GET', '/v1/admin/audit.csv')).toHaveLength(1)
  })

  it('shows the refusal in the catalogue\'s words and downloads nothing (the record of the export could not be written)', async () => {
    const { names } = stubDownload()
    mockApi({
      ...ADMIN_ME,
      'GET /v1/admin/audit': page(makeAuditEntry(1)),
      'GET /v1/admin/audit.csv': [503, { error: { code: 'audit_unavailable', message: 'x', request_id: 'req_1' } }],
    })
    renderApp('/admin/audit')
    await screen.findByTestId('admin-audit-row-1')
    fireEvent.click(screen.getByRole('button', { name: t('admin.audit.export.button') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('error.audit_unavailable'))
    expect(names).toHaveLength(0)
    expect(screen.queryByText(t('admin.audit.export.done'))).not.toBeInTheDocument()
  })
})

describe('who may see it', () => {
  it('shows a user who is not an administrator the page an unknown address shows, and asks for no row', async () => {
    resetForTest()
    await signInForTest(fakeClient())
    const api = mockApi({ 'GET /v1/me': { email: 'ann@example.test', is_admin: false }, 'GET /v1/admin/audit': page(makeAuditEntry(1)) })
    renderApp('/admin/audit')
    expect(await screen.findByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(callsTo(api, 'GET', '/v1/admin/audit')).toHaveLength(0)
  })
})

describe('the log is read-only', () => {
  it('the screen and its API module hold no call that writes', () => {
    const sources = import.meta.glob(['/src/pages/admin/audit/*.{ts,tsx}', '/src/api/adminAudit.ts', '!/src/pages/admin/audit/*.test.{ts,tsx}'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>
    const files = Object.keys(sources)
    expect(files.length).toBeGreaterThanOrEqual(5) // the scan found the screen
    for (const [file, text] of Object.entries(sources)) {
      const code = text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/.*$/gm, '$1')
      expect(code, file).not.toMatch(/\bapi\.(post|put|del)\b/)
    }
  })
})
