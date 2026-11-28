// The accounts section: the list and its filters, the quarantine list, each of the six actions through a reason form, the closed results (already, a conflict, a refusal of the reason),
// the account's history and module 2's pools. The app is real; the API is a fake that answers like the platform does.
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AccountVerb, ModuleAccount } from '../../../api/adminTypesModules.ts'
import { ApiError } from '../../../api/errors.ts'
import { errorText, t } from '../../../copy/index.ts'
import { resetForTest } from '../../../test/helpers.tsx'
import { fromGateLabel } from '../../accounts/words.ts'
import { ACCOUNT_ID, ACCOUNT_ID_2, OWNER_ID, POOL_ID, makeAccount, makeEvent, makePool } from './fixtures.ts'
import { LEAK, apiError, openAdmin, requests, type Fetch } from './testkit.ts'

beforeEach(() => {
  resetForTest()
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

const LIST_M2 = 'GET /v1/admin/modules/m2/accounts'
const LIST_M3 = 'GET /v1/admin/modules/m3/accounts'
const POOLS = 'GET /v1/admin/modules/m2/pools'
const emptyPage = { items: [], next_cursor: '' }

async function openAccounts(routes: Record<string, unknown> = {}): Promise<Fetch> {
  const { fn } = await openAdmin('/admin/modules?section=accounts', { [LIST_M2]: emptyPage, [POOLS]: emptyPage, ...routes })
  await screen.findByRole('heading', { level: 2, name: t('admin.modules.accounts.title') })
  return fn
}

const row = (module: 'm2' | 'm3', id = ACCOUNT_ID) => within(screen.getByTestId(`admin-account-row-${module}-${id}`))
const rowButton = (verb: string, id = ACCOUNT_ID) => screen.getByRole('button', { name: t('admin.modules.accounts.action.for', { action: t(`admin.modules.accounts.action.${verb}` as 'admin.modules.accounts.action.pause'), id }) })
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const reasonBox = () => screen.getByRole('textbox', { name: new RegExp(`^${t('admin.modules.reason.label')}`) })
const dialog = () => screen.getByRole('dialog')
const listCalls = (fn: Fetch, module: 'm2' | 'm3' = 'm2') => requests(fn, 'GET', `/v1/admin/modules/${module}/accounts`)

describe('the list', () => {
  it('shows each account in words: owner, pool, From address, server, whether a credential is stored, state, the day\'s sending and the last results', async () => {
    const a = makeAccount({ last_success_at: '2026-12-01T08:00:00Z', status_score: 91 })
    const b = makeAccount({ id: ACCOUNT_ID_2, user_id: '00000000-0000-0000-0000-000000000000', pool_id: undefined, has_credential: false, paused: true, pause_reason: 'daily_limit', quarantined: true, quarantine_reason: 'auth_failure', quarantined_at: '2026-12-01T06:00:00Z', disabled: true, sent_today: 500, last_failure_at: '2026-12-01T07:00:00Z' })
    await openAccounts({ [LIST_M2]: { items: [a, b], next_cursor: '' } })
    const first = row('m2')
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    expect(first.getByText('sender@example.test')).toBeInTheDocument()
    expect(first.getByText('smtp.example.test:587')).toBeInTheDocument()
    expect(first.getByText(t('admin.modules.accounts.credential.stored'))).toBeInTheDocument()
    expect(first.getByText(t('admin.modules.accounts.state.active'))).toBeInTheDocument()
    expect(first.getByText(t('admin.modules.accounts.sending.line', { sent: 20, limit: 500 }))).toBeInTheDocument()
    expect(first.getByText(t('admin.modules.accounts.sending.score', { score: 91 }))).toBeInTheDocument()
    const second = row('m2', ACCOUNT_ID_2)
    expect(second.getByText(t('admin.modules.accounts.owner.system'))).toBeInTheDocument()
    expect(second.getByText(t('admin.modules.accounts.credential.missing'))).toBeInTheDocument()
    expect(second.getByText(t('admin.modules.accounts.state.paused'))).toBeInTheDocument()
    expect(second.getByText(t('admin.modules.accounts.pauseReason.daily_limit'))).toBeInTheDocument()
    expect(second.getByText(t('admin.modules.accounts.state.quarantined'))).toBeInTheDocument()
    expect(second.getByText(t('admin.modules.accounts.quarantineReason.auth_failure'))).toBeInTheDocument()
    expect(second.getByText(t('admin.modules.accounts.state.disabled'))).toBeInTheDocument()
    expect(second.queryByText(t('admin.modules.accounts.state.active'))).not.toBeInTheDocument()
    expect(second.getByText(/^Last failure at/)).toBeInTheDocument()
    expect(second.getByText(/^since /)).toBeInTheDocument() // when it was quarantined
    expect(first.getByText(/^Created at/)).toBeInTheDocument()
    expect(first.queryByText(/^since /)).not.toBeInTheDocument()
  })

  it('never renders a member named like a secret, even if the answer carried one', async () => {
    const canary = 'CANARY-never-render-this'
    const leaky = { ...makeAccount(), smtp_password: canary, smtp_secret: canary, password: canary, token: canary, username: canary, credential: canary, api_key: canary }
    await openAccounts({ [LIST_M2]: { items: [leaky], next_cursor: '' } })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    expect(document.body.textContent).not.toContain(canary)
    expect(document.body.innerHTML).not.toContain(canary)
  })

  it('says there is no account when the list is empty', async () => {
    await openAccounts()
    expect(await screen.findByText(t('admin.modules.accounts.empty.title'))).toBeInTheDocument()
  })

  it('shows module 3\'s From address check in words, and has no pool column (module 3 has no pools)', async () => {
    const a = makeAccount({ module: 'm3', pool_id: undefined, from_alignment: 'unaligned_warned' })
    await openAccounts({ [LIST_M3]: { items: [a], next_cursor: '' } })
    const table = (m: string) => within(screen.getByRole('table', { name: t('admin.modules.accounts.caption', { module: m }) }))
    expect(table('Module 2').getByRole('columnheader', { name: t('admin.modules.accounts.col.pool') })).toBeInTheDocument() // control: module 2 has the column
    type(screen.getByRole('combobox', { name: t('admin.modules.accounts.module.label') }), 'm3')
    const r = await screen.findByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)
    expect(within(r).getByText(t('admin.modules.accounts.sending.fromCheck', { state: fromGateLabel('unaligned_warned') }))).toBeInTheDocument()
    expect(table('Module 3').queryByRole('columnheader', { name: t('admin.modules.accounts.col.pool') })).not.toBeInTheDocument()
  })

  it('shows a failed load in words', async () => {
    await openAccounts({ [LIST_M2]: () => apiError('module_unconfigured', 503, { module: 'm2' }) })
    expect(await screen.findByText(errorText(new ApiError({ status: 503, code: 'module_unconfigured' })))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
  })

  it('pages with the cursor', async () => {
    const fn = await openAccounts({
      [LIST_M2]: (url: URL) => (url.searchParams.get('cursor') === 'c2' ? { items: [makeAccount({ id: ACCOUNT_ID_2 })], next_cursor: '' } : { items: [makeAccount()], next_cursor: 'c2' }),
    })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID_2}`)
    expect(listCalls(fn).at(-1)?.query.get('cursor')).toBe('c2')
    expect(screen.queryByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)).not.toBeInTheDocument()
  })
})

describe('the filters and the quarantine list', () => {
  it('asks with the owner, the pool and each flag, only when Apply is pressed', async () => {
    const fn = await openAccounts()
    await screen.findByText(t('admin.modules.accounts.empty.title'))
    const before = listCalls(fn).length
    type(screen.getByRole('textbox', { name: t('admin.modules.accounts.filter.user') }), ` ${OWNER_ID} `)
    type(screen.getByRole('textbox', { name: t('admin.modules.accounts.filter.pool') }), POOL_ID)
    type(screen.getByRole('combobox', { name: t('admin.modules.accounts.filter.paused') }), 'true')
    type(screen.getByRole('combobox', { name: t('admin.modules.accounts.filter.disabled') }), 'false')
    expect(listCalls(fn)).toHaveLength(before) // control: typing asks nothing
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.accounts.filter.apply') }))
    await waitFor(() => expect(listCalls(fn)).toHaveLength(before + 1))
    const q = listCalls(fn).at(-1)!.query
    expect(q.get('user_id')).toBe(OWNER_ID)
    expect(q.get('pool_id')).toBe(POOL_ID)
    expect(q.get('paused')).toBe('true')
    expect(q.get('disabled')).toBe('false')
    expect(q.has('quarantined')).toBe(false) // control: a filter left on "Any" is not sent
  })

  it('Clear filters asks for everything again', async () => {
    const fn = await openAccounts()
    await screen.findByText(t('admin.modules.accounts.empty.title'))
    type(screen.getByRole('combobox', { name: t('admin.modules.accounts.filter.paused') }), 'true')
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.accounts.filter.apply') }))
    await waitFor(() => expect(listCalls(fn).at(-1)!.query.get('paused')).toBe('true'))
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.accounts.filter.clear') }))
    await waitFor(() => expect(listCalls(fn).at(-1)!.query.has('paused')).toBe(false))
    expect(screen.getByRole('combobox', { name: t('admin.modules.accounts.filter.paused') })).toHaveValue('')
  })

  it('the quarantine list is the list with quarantined=true: a toggle that says it is pressed, and a message of its own when nothing is quarantined', async () => {
    const fn = await openAccounts()
    await screen.findByText(t('admin.modules.accounts.empty.title'))
    const quick = screen.getByRole('button', { name: t('admin.modules.accounts.filter.quick') })
    expect(quick).toHaveAttribute('aria-pressed', 'false')
    fireEvent.click(quick)
    await waitFor(() => expect(listCalls(fn).at(-1)!.query.get('quarantined')).toBe('true'))
    expect(quick).toHaveAttribute('aria-pressed', 'true')
    expect(await screen.findByText(t('admin.modules.accounts.empty.quarantine'))).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: t('admin.modules.accounts.filter.quarantined') })).toHaveValue('true')
    fireEvent.click(quick)
    await waitFor(() => expect(listCalls(fn).at(-1)!.query.has('quarantined')).toBe(false))
    expect(quick).toHaveAttribute('aria-pressed', 'false')
  })

  it('shows the quarantined accounts of the answer', async () => {
    await openAccounts({ [LIST_M2]: (url: URL) => ({ items: url.searchParams.get('quarantined') === 'true' ? [makeAccount({ quarantined: true, quarantine_reason: 'failure_rate' })] : [], next_cursor: '' }) })
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.accounts.filter.quick') }))
    const r = await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    expect(within(r).getByText(t('admin.modules.accounts.quarantineReason.failure_rate'))).toBeInTheDocument()
  })

  it('switching to module 3 asks module 3, drops the pool filter and the pools, and starts with no filter', async () => {
    const fn = await openAccounts({ [LIST_M3]: { items: [makeAccount({ module: 'm3', pool_id: undefined })], next_cursor: '' } })
    type(screen.getByRole('combobox', { name: t('admin.modules.accounts.filter.paused') }), 'true')
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.accounts.filter.apply') }))
    expect(screen.getByRole('heading', { level: 3, name: t('admin.modules.pools.title') })).toBeInTheDocument()
    type(screen.getByRole('combobox', { name: t('admin.modules.accounts.module.label') }), 'm3')
    await screen.findByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)
    const q = listCalls(fn, 'm3').at(-1)!.query
    expect(q.has('pool_id')).toBe(false)
    expect(q.has('paused')).toBe(false)
    expect(screen.queryByRole('textbox', { name: t('admin.modules.accounts.filter.pool') })).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: t('admin.modules.pools.title') })).not.toBeInTheDocument()
    expect(screen.queryByRole('columnheader', { name: t('admin.modules.accounts.col.pool') })).not.toBeInTheDocument()
  })
})

describe('the actions', () => {
  // each verb on an account that is in the state that offers it, and the account as the module reports it after
  const CASES: Array<{ verb: AccountVerb; before: Partial<ModuleAccount>; after: Partial<ModuleAccount> }> = [
    { verb: 'quarantine', before: {}, after: { quarantined: true, quarantine_reason: 'manual' } },
    { verb: 'unquarantine', before: { quarantined: true, quarantine_reason: 'manual' }, after: { quarantined: false } },
    { verb: 'pause', before: {}, after: { paused: true, pause_reason: 'manual' } },
    { verb: 'unpause', before: { paused: true, pause_reason: 'manual' }, after: { paused: false } },
    { verb: 'disable', before: {}, after: { disabled: true } },
    { verb: 'enable', before: { disabled: true }, after: { disabled: false } },
  ]

  it.each(CASES)('$verb: asks for a reason, sends it with the account, shows the answer in the row and says it was done', async ({ verb, before, after }) => {
    const fn = await openAccounts({
      [LIST_M2]: { items: [makeAccount(before)], next_cursor: '' },
      [`POST /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/${verb}`]: { account: makeAccount({ ...before, ...after }), already: false },
    })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton(verb))
    expect(dialog()).toHaveAccessibleName(t(`admin.modules.accounts.dialog.${verb}`))
    // no reason: refused here, nothing is sent
    fireEvent.click(within(dialog()).getByRole('button', { name: t(`admin.modules.accounts.confirm.${verb}`) }))
    expect(await within(dialog()).findByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/modules/m2/accounts/${ACCOUNT_ID}/${verb}`)).toHaveLength(0)
    // a reason of two characters is too short too (paired control for the boundary)
    type(reasonBox(), ' ab ')
    fireEvent.click(within(dialog()).getByRole('button', { name: t(`admin.modules.accounts.confirm.${verb}`) }))
    expect(await within(dialog()).findByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/modules/m2/accounts/${ACCOUNT_ID}/${verb}`)).toHaveLength(0)
    type(reasonBox(), '  customer asked us to  ')
    fireEvent.click(within(dialog()).getByRole('button', { name: t(`admin.modules.accounts.confirm.${verb}`) }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const posts = requests(fn, 'POST', `/v1/admin/modules/m2/accounts/${ACCOUNT_ID}/${verb}`)
    expect(posts).toHaveLength(1)
    expect(posts[0]!.body).toEqual({ reason: 'customer asked us to' })
    expect(await screen.findByText(t(`admin.modules.accounts.done.${verb}`, { id: ACCOUNT_ID }))).toBeInTheDocument()
    // the row now shows what the module reports, so the opposite move is the one on offer
    const opposite: Record<AccountVerb, AccountVerb> = { quarantine: 'unquarantine', unquarantine: 'quarantine', pause: 'unpause', unpause: 'pause', disable: 'enable', enable: 'disable' }
    expect(rowButton(opposite[verb])).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: t('admin.modules.accounts.action.for', { action: t(`admin.modules.accounts.action.${verb}`), id: ACCOUNT_ID }) })).not.toBeInTheDocument()
  })

  it('"already" is a success of its own, not an error: "It was already like that", and the row is the account as the module reports it', async () => {
    const fn = await openAccounts({
      [LIST_M2]: { items: [makeAccount()], next_cursor: '' },
      [`POST /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/quarantine`]: { account: makeAccount({ quarantined: true }), already: true },
    })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton('quarantine'))
    type(reasonBox(), 'someone did it first')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.accounts.confirm.quarantine') }))
    expect(await screen.findByText(t('admin.modules.accounts.already', { id: ACCOUNT_ID }))).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.queryByText(t('admin.modules.accounts.done.quarantine', { id: ACCOUNT_ID }))).not.toBeInTheDocument()
    expect(rowButton('unquarantine')).toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/modules/m2/accounts/${ACCOUNT_ID}/quarantine`)).toHaveLength(1)
  })

  it('an unpause of a pause the module set itself is a 409: its own sentence in the dialog, which stays open, and the row is unchanged', async () => {
    const paused = makeAccount({ paused: true, pause_reason: 'daily_limit' })
    await openAccounts({ [LIST_M2]: { items: [paused], next_cursor: '' }, [`POST /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/unpause`]: () => apiError('conflict', 409) })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton('unpause'))
    type(reasonBox(), 'let it send again')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.accounts.confirm.unpause') }))
    expect(await within(dialog()).findByText(t('admin.modules.accounts.unpauseConflict'))).toBeInTheDocument()
    expect(within(dialog()).getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
    expect(row('m2').getByText(t('admin.modules.accounts.state.paused'))).toBeInTheDocument()
    expect(within(dialog()).getByRole('button', { name: t('admin.modules.accounts.confirm.unpause') })).not.toHaveAttribute('aria-disabled', 'true') // it can be tried again or cancelled
  })

  it('paired control: a 409 on a pause is not that sentence, it is the shared one', async () => {
    await openAccounts({ [LIST_M2]: { items: [makeAccount()], next_cursor: '' }, [`POST /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/pause`]: () => apiError('conflict', 409) })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton('pause'))
    type(reasonBox(), 'pause it please')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.accounts.confirm.pause') }))
    expect(await within(dialog()).findByText(errorText(new ApiError({ status: 409, code: 'conflict' })))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.modules.accounts.unpauseConflict'))).not.toBeInTheDocument()
  })

  it('shows the API refusing the reason inline, under the reason box', async () => {
    await openAccounts({ [LIST_M2]: { items: [makeAccount()], next_cursor: '' }, [`POST /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/disable`]: () => apiError('reason_required', 400) })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton('disable'))
    type(reasonBox(), 'a fine reason')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.accounts.confirm.disable') }))
    expect(await within(dialog()).findByText(errorText(new ApiError({ status: 400, code: 'reason_required' })))).toBeInTheDocument()
    expect(reasonBox()).toHaveAttribute('aria-invalid', 'true')
  })

  it.each([
    ['audit_unavailable', 503],
    ['module_failed', 502],
    ['not_found', 404],
    ['forbidden', 403],
  ])('a refusal with the code %s is shown as the shared line, with the reference, and the dialog stays', async (code, status) => {
    await openAccounts({ [LIST_M2]: { items: [makeAccount()], next_cursor: '' }, [`POST /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/quarantine`]: () => apiError(code, status, { module: 'm2', reason: 'unavailable' }) })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton('quarantine'))
    type(reasonBox(), 'looking at it')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.accounts.confirm.quarantine') }))
    expect(await within(dialog()).findByText(errorText(new ApiError({ status, code, details: { module: 'm2', reason: 'unavailable' } })))).toBeInTheDocument()
    expect(within(dialog()).getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
  })

  it('a double press makes one request: the button is busy and the dialog cannot be dismissed while it runs', async () => {
    let release: (v: unknown) => void = () => {}
    const held = new Promise((resolve) => {
      release = resolve
    })
    const fn = await openAccounts({
      [LIST_M2]: { items: [makeAccount()], next_cursor: '' },
      [`POST /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/quarantine`]: async () => {
        await held
        return { account: makeAccount({ quarantined: true }), already: false }
      },
    })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton('quarantine'))
    type(reasonBox(), 'one at a time')
    const confirm = within(dialog()).getByRole('button', { name: t('admin.modules.accounts.confirm.quarantine') })
    fireEvent.click(confirm)
    fireEvent.click(confirm)
    fireEvent.click(confirm)
    await waitFor(() => expect(confirm).toHaveAttribute('aria-busy', 'true'))
    expect(within(dialog()).getByRole('button', { name: t('common.cancel') })).toBeDisabled()
    fireEvent.keyDown(dialog(), { key: 'Escape' })
    expect(screen.getByRole('dialog')).toBeInTheDocument() // control: Escape does nothing while it runs
    release(null)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(requests(fn, 'POST', `/v1/admin/modules/m2/accounts/${ACCOUNT_ID}/quarantine`)).toHaveLength(1)
  })

  it('a dialog opens empty every time, and Cancel sends nothing', async () => {
    const fn = await openAccounts({ [LIST_M2]: { items: [makeAccount()], next_cursor: '' } })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton('pause'))
    type(reasonBox(), 'half written')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('common.cancel') }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    fireEvent.click(rowButton('pause'))
    expect(reasonBox()).toHaveValue('')
    expect(requests(fn, 'POST', `/v1/admin/modules/m2/accounts/${ACCOUNT_ID}/pause`)).toHaveLength(0)
  })

  it('counts the characters of the reason as they are typed', async () => {
    await openAccounts({ [LIST_M2]: { items: [makeAccount()], next_cursor: '' } })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    fireEvent.click(rowButton('pause'))
    expect(within(dialog()).getByText(t('admin.modules.reason.count', { count: 0 }))).toBeInTheDocument()
    type(reasonBox(), 'hello')
    expect(within(dialog()).getByText(t('admin.modules.reason.count', { count: 5 }))).toBeInTheDocument()
    expect(reasonBox()).toHaveAttribute('maxlength', '500')
  })
})

describe('the history of an account', () => {
  const EVENTS = `GET /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/events`

  async function openHistory(answer: unknown): Promise<Fetch> {
    const fn = await openAccounts({ [LIST_M2]: { items: [makeAccount()], next_cursor: '' }, [EVENTS]: answer })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    const opener = screen.getByRole('button', { name: t('admin.modules.accounts.action.for', { action: t('admin.modules.accounts.action.history'), id: ACCOUNT_ID }) })
    opener.focus() // a click moves focus in a browser; fireEvent does not
    fireEvent.click(opener)
    return fn
  }

  it('shows the events oldest first with who, what and which flag changed, and the operator\'s own note', async () => {
    const fn = await openHistory({
      items: [
        makeEvent({ id: 'e1' }),
        makeEvent({ id: 'e2', actor: 'system', action: 'pause', from: { paused: false, quarantined: true, disabled: false }, to: { paused: true, quarantined: true, disabled: false }, reason: 'daily_limit' }),
      ],
      next_cursor: '',
    })
    const d = dialog()
    expect(d).toHaveAccessibleName(t('admin.modules.accounts.events.title', { id: ACCOUNT_ID }))
    await within(d).findByText(t('admin.modules.accounts.events.actor.admin'))
    expect(within(d).getByText(t('admin.modules.accounts.events.action.quarantine'))).toBeInTheDocument()
    expect(within(d).getByText(t('admin.modules.accounts.events.flagChange', { flag: t('admin.modules.accounts.events.flag.quarantined'), from: t('common.no'), to: t('common.yes') }))).toBeInTheDocument()
    expect(within(d).getByText('checking it')).toBeInTheDocument()
    expect(within(d).getByText(t('admin.modules.accounts.events.actor.system'))).toBeInTheDocument()
    expect(within(d).getByText(t('admin.modules.accounts.events.flagChange', { flag: t('admin.modules.accounts.events.flag.paused'), from: t('common.no'), to: t('common.yes') }))).toBeInTheDocument()
    // the module's own note is a fixed word: shown through its line
    expect(within(d).getByText(t('admin.modules.accounts.pauseReason.daily_limit'))).toBeInTheDocument()
    expect(requests(fn, 'GET', `/v1/admin/modules/m2/accounts/${ACCOUNT_ID}/events`)).toHaveLength(1)
  })

  it('never shows a free sentence of the module as a note, and shows a word it has no line for as "Another change"', async () => {
    await openHistory({ items: [makeEvent({ actor: 'system', action: 'brand_new_action', reason: 'The upstream said: LEAK-module-text because of reasons', from: undefined, to: undefined })], next_cursor: '' })
    const d = dialog()
    await within(d).findByText(t('admin.modules.accounts.events.action.other'))
    expect(d.textContent).not.toContain('LEAK-module-text')
    expect(d.textContent).not.toContain('brand_new_action')
    expect(within(d).getByText(t('admin.modules.accounts.events.noChange'))).toBeInTheDocument()
  })

  it('says there is no history yet', async () => {
    await openHistory({ items: [], next_cursor: '' })
    expect(await within(dialog()).findByText(t('admin.modules.accounts.events.empty'))).toBeInTheDocument()
  })

  it('loads more events with the cursor and keeps the ones it has', async () => {
    const fn = await openHistory((url: URL) =>
      url.searchParams.get('cursor') === 'c2' ? { items: [makeEvent({ id: 'e2', action: 'unquarantine', from: undefined, to: undefined, reason: 'later' })], next_cursor: '' } : { items: [makeEvent({ id: 'e1' })], next_cursor: 'c2' },
    )
    const d = dialog()
    await within(d).findByText(t('admin.modules.accounts.events.action.quarantine'))
    fireEvent.click(within(d).getByRole('button', { name: t('admin.modules.accounts.events.loadMore') }))
    await within(d).findByText(t('admin.modules.accounts.events.action.unquarantine'))
    expect(within(d).getByText(t('admin.modules.accounts.events.action.quarantine'))).toBeInTheDocument()
    expect(requests(fn, 'GET', `/v1/admin/modules/m2/accounts/${ACCOUNT_ID}/events`).at(-1)?.query.get('cursor')).toBe('c2')
    expect(within(d).queryByRole('button', { name: t('admin.modules.accounts.events.loadMore') })).not.toBeInTheDocument()
  })

  it('shows a failure in words and closes with focus back on the button that opened it', async () => {
    await openHistory(() => apiError('internal_error', 500))
    expect(await within(dialog()).findByText(t('error.internal_error'))).toBeInTheDocument()
    const opener = screen.getByRole('button', { name: t('admin.modules.accounts.action.for', { action: t('admin.modules.accounts.action.history'), id: ACCOUNT_ID }) })
    fireEvent.click(within(dialog()).getAllByRole('button', { name: t('common.close') })[0]!)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    await waitFor(() => expect(opener).toHaveFocus())
  })
})

describe('module 2 pools', () => {
  const pool = (over = {}) => makePool(over)

  it('lists the pools and their state in words', async () => {
    await openAccounts({ [POOLS]: { items: [pool(), pool({ id: '0d000000-0000-4000-8000-000000000002', name: 'Owned', kind: 'owned', enabled: false, owner_user_id: OWNER_ID, fallback_pool_id: POOL_ID })], next_cursor: '' } })
    const first = within(await screen.findByTestId(`admin-pool-row-${POOL_ID}`))
    expect(first.getByText('Main pool')).toBeInTheDocument()
    expect(first.getByText(t('admin.modules.pools.enabled'))).toBeInTheDocument()
    expect(first.getByText('Round robin')).toBeInTheDocument()
    const second = within(screen.getByTestId('admin-pool-row-0d000000-0000-4000-8000-000000000002'))
    expect(second.getByText(t('admin.modules.pools.disabled'))).toBeInTheDocument()
  })

  it('says there is no pool when the list is empty', async () => {
    await openAccounts()
    expect(await screen.findByText(t('admin.modules.pools.empty.title'))).toBeInTheDocument()
  })

  it('disables a pool with a reason: only {enabled, reason} is sent, and the row shows what the module reports', async () => {
    const fn = await openAccounts({
      [POOLS]: { items: [pool()], next_cursor: '' },
      [`POST /v1/admin/modules/m2/pools/${POOL_ID}/enabled`]: { pool: pool({ enabled: false }) },
    })
    await screen.findByTestId(`admin-pool-row-${POOL_ID}`)
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.pools.action.for', { action: t('admin.modules.pools.action.disable'), name: 'Main pool' }) }))
    expect(dialog()).toHaveAccessibleName(t('admin.modules.pools.dialog.disable'))
    fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.pools.confirm.disable') }))
    expect(await within(dialog()).findByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    type(reasonBox(), 'the pool is misrouting')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.pools.confirm.disable') }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const posts = requests(fn, 'POST', `/v1/admin/modules/m2/pools/${POOL_ID}/enabled`)
    expect(posts).toHaveLength(1)
    expect(posts[0]!.body).toEqual({ enabled: false, reason: 'the pool is misrouting' })
    expect(await screen.findByText(t('admin.modules.pools.done.disable', { name: 'Main pool' }))).toBeInTheDocument()
    expect(within(screen.getByTestId(`admin-pool-row-${POOL_ID}`)).getByText(t('admin.modules.pools.disabled'))).toBeInTheDocument()
    // and it can be switched on again
    expect(screen.getByRole('button', { name: t('admin.modules.pools.action.for', { action: t('admin.modules.pools.action.enable'), name: 'Main pool' }) })).toBeInTheDocument()
  })

  it('loads more pools with a button, and keeps the ones it has', async () => {
    const second = '0d000000-0000-4000-8000-000000000002'
    const fn = await openAccounts({
      [POOLS]: (url: URL) => (url.searchParams.get('cursor') === 'p2' ? { items: [pool({ id: second, name: 'Second' })], next_cursor: '' } : { items: [pool()], next_cursor: 'p2' }),
    })
    await screen.findByTestId(`admin-pool-row-${POOL_ID}`)
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.pools.loadMore') }))
    await screen.findByTestId(`admin-pool-row-${second}`)
    expect(screen.getByTestId(`admin-pool-row-${POOL_ID}`)).toBeInTheDocument()
    expect(requests(fn, 'GET', '/v1/admin/modules/m2/pools').at(-1)?.query.get('cursor')).toBe('p2')
    expect(screen.queryByRole('button', { name: t('admin.modules.pools.loadMore') })).not.toBeInTheDocument()
  })

  it('enables a disabled pool, and shows a failure of the module in the dialog', async () => {
    const fn = await openAccounts({
      [POOLS]: { items: [pool({ enabled: false })], next_cursor: '' },
      [`POST /v1/admin/modules/m2/pools/${POOL_ID}/enabled`]: () => apiError('module_failed', 502, { module: 'm2', reason: 'failed' }),
    })
    await screen.findByTestId(`admin-pool-row-${POOL_ID}`)
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.pools.action.for', { action: t('admin.modules.pools.action.enable'), name: 'Main pool' }) }))
    type(reasonBox(), 'back in service')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.pools.confirm.enable') }))
    expect(await within(dialog()).findByText(errorText(new ApiError({ status: 502, code: 'module_failed', details: { module: 'm2', reason: 'failed' } })))).toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/modules/m2/pools/${POOL_ID}/enabled`)[0]!.body).toEqual({ enabled: true, reason: 'back in service' })
    expect(within(screen.getByTestId(`admin-pool-row-${POOL_ID}`)).getByText(t('admin.modules.pools.disabled'))).toBeInTheDocument() // the row is not changed by a refusal
  })
})
