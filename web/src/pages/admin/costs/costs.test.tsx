// The unit costs of the admin console: the table, the edit form (validation, the reason, the vendor rule, the platform's own refusals in words, one send at a time), the history of a unit
// and every state of both. A fake platform stands behind fetch; every property has a paired control.
import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { UnitCost, UnitCostHistoryRow } from '../../../api/adminTypesCosts.ts'
import { t } from '../../../copy/index.ts'
import { jsonResponse, resetForTest } from '../../../test/helpers.tsx'
import { LEAK, adminError, bodyOf, openAdmin, requests, unit, type Fetch } from '../users/adminTestKit.tsx'
import { parseCost } from './CostsPage.tsx'

const LIST = '/v1/admin/unit-costs'
const PUT = (name: string) => `${LIST}/${name}`

const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })

function expectNoServerText() {
  expect(document.body.textContent).not.toContain(LEAK)
}

interface Opened {
  fn: Fetch
  /** what the fake platform holds: a test changes it to say what a change did */
  state: { units: UnitCost[] }
}

async function openCosts(units: UnitCost[] = [unit('m1_own', { cost: 2 }), unit('m1_vendor', { cost: 5, changed_by: null }), unit('m2_send', { cost: 1200 })], routes: Record<string, unknown> | ((state: Opened['state']) => Record<string, unknown>) = {}): Promise<Opened> {
  const state = { units }
  const fn = await openAdmin('/admin/costs', { [`GET ${LIST}`]: () => ({ units: state.units }), ...(typeof routes === 'function' ? routes(state) : routes) }, t('admin.costs.title'))
  return { fn, state }
}

const rowOf = (name: string) => screen.getByTestId(`admin-unit-row-${name}`)
const edit = (name: string) => within(rowOf(name)).getByRole('button', { name: t('admin.costs.editFor', { unit: name }) })
const history = (name: string) => within(rowOf(name)).getByRole('button', { name: t('admin.costs.historyFor', { unit: name }) })
const panel = (name: string, kind: 'edit' | 'history' = 'edit') => screen.getByRole('group', { name: t(kind === 'edit' ? 'admin.costs.edit.title' : 'admin.costs.history.title', { unit: name }) })
const costBox = (name: string) => within(panel(name)).getByLabelText(t('admin.costs.edit.cost'))
const reasonBox = (name: string) => within(panel(name)).getByLabelText(t('admin.users.reason.label'))
const save = (name: string) => fireEvent.click(within(panel(name)).getByRole('button', { name: t('admin.costs.edit.submit') }))
const puts = (fn: Fetch, name: string) => requests(fn, 'PUT', PUT(name))

function openEdit(name: string) {
  const button = edit(name)
  button.focus() // a click moves focus to the button in a browser; fireEvent does not
  fireEvent.click(button)
}

beforeEach(() => {
  resetForTest()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

describe('the table', () => {
  it('shows each unit: its id, its module, what it covers, its cost with separators, who changed it last and when, and a row to find by unit', async () => {
    await openCosts()
    const own = await screen.findByTestId('admin-unit-row-m1_own')
    expect(within(own).getByRole('rowheader', { name: 'm1_own' })).toBeInTheDocument()
    expect(within(own).getByText('Module 1')).toBeInTheDocument()
    expect(within(own).getByText('What m1_own covers')).toBeInTheDocument()
    expect(within(own).getByText('Ada Admin')).toBeInTheDocument()
    expect(own.querySelector('time')?.getAttribute('datetime')).toBe('2026-11-01T08:00:00Z')
    expect(within(rowOf('m2_send')).getByText('Module 2')).toBeInTheDocument()
    expect(within(rowOf('m2_send')).getByText('1,200')).toBeInTheDocument()
    // a unit nobody has changed says so (control: the one that was changed names the administrator instead)
    expect(within(rowOf('m1_vendor')).getByText(t('admin.costs.neverChanged'))).toBeInTheDocument()
    expect(within(own).queryByText(t('admin.costs.neverChanged'))).not.toBeInTheDocument()
    expect(screen.queryByTestId('admin-unit-row-m3_other')).not.toBeInTheDocument()
    expectNoServerText()
  })

  it('has one h1, a table with a caption and scoped headers, and says that a change never touches a job already confirmed', async () => {
    await openCosts()
    const table = await screen.findByRole('table', { name: t('admin.costs.table.caption') })
    expect(within(table).getAllByRole('columnheader').map((h) => h.getAttribute('scope'))).toEqual(Array(7).fill('col'))
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
    expect(screen.getByText(t('admin.costs.intro'))).toBeInTheDocument()
    expect(t('admin.costs.intro')).toMatch(/never to a job that is already confirmed/)
    // both buttons of a row name their unit, so a screen reader can tell eleven of them apart
    expect(edit('m1_own')).toBeInTheDocument()
    expect(edit('m1_own')).not.toBe(edit('m2_send'))
  })

  it('says there are no units, and says it could not load (with a retry) in two different lines', async () => {
    let healthy = false
    await openCosts([], { [`GET ${LIST}`]: () => (healthy ? { units: [unit('m1_own')] } : adminError('internal_error', 500)) })
    expect(await screen.findByText(t('admin.costs.loadError'))).toBeInTheDocument()
    expect(screen.getByText(t('error.internal_error'))).toBeInTheDocument()
    expect(screen.getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expect(screen.queryByText(t('admin.costs.empty'))).not.toBeInTheDocument()
    expectNoServerText()
    healthy = true
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    await screen.findByTestId('admin-unit-row-m1_own')
  })

  it('says there are no units when the platform has none', async () => {
    await openCosts([])
    expect(await screen.findByText(t('admin.costs.empty'))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.costs.loadError'))).not.toBeInTheDocument()
  })
})

describe('the cost as typed', () => {
  it('is a whole number from 1 to 1,000,000 and nothing else', () => {
    for (const ok of ['1', ' 12 ', '1000000', '007']) expect(parseCost(ok), ok).not.toBeNull()
    for (const bad of ['', '0', '-1', '2.5', '1e3', '1,000', '1000001', '+4', 'many', '99999999']) expect(parseCost(bad), bad).toBeNull()
  })
})

describe('the edit form', () => {
  it('opens under the table with the unit named, the current cost, the hint and a reason field; focus goes to it; Cancel closes it and focus goes back to the button', async () => {
    await openCosts()
    await screen.findByTestId('admin-unit-row-m1_own')
    openEdit('m1_own')
    await waitFor(() => expect(panel('m1_own')).toHaveFocus())
    expect(within(panel('m1_own')).getByRole('heading', { level: 2, name: t('admin.costs.edit.title', { unit: 'm1_own' }) })).toBeInTheDocument()
    expect(within(panel('m1_own')).getByText(t('admin.costs.edit.current', { cost: '2' }))).toBeInTheDocument()
    expect(costBox('m1_own')).toHaveAccessibleDescription(t('admin.costs.edit.costHint'))
    expect(reasonBox('m1_own')).toBeInTheDocument()
    fireEvent.click(within(panel('m1_own')).getByRole('button', { name: t('admin.costs.edit.cancel') }))
    await waitFor(() => expect(screen.queryByRole('group', { name: t('admin.costs.edit.title', { unit: 'm1_own' }) })).not.toBeInTheDocument())
    await waitFor(() => expect(edit('m1_own')).toHaveFocus())
  })

  it('refuses a cost that is no whole number from 1 to 1,000,000, the cost the unit has now, and a reason that is too short, without sending anything', async () => {
    const { fn } = await openCosts()
    await screen.findByTestId('admin-unit-row-m1_own')
    openEdit('m1_own')
    for (const bad of ['', '0', '2.5', '-4', '1e3', '1000001']) {
      type(costBox('m1_own'), bad)
      type(reasonBox('m1_own'), 'a good reason')
      save('m1_own')
      expect(await within(panel('m1_own')).findByText(t('admin.costs.edit.invalid')), bad).toBeInTheDocument()
    }
    type(costBox('m1_own'), '2') // the cost it has now
    save('m1_own')
    expect(await within(panel('m1_own')).findByText(t('admin.costs.edit.unchanged'))).toBeInTheDocument()
    expect(costBox('m1_own')).toHaveAttribute('aria-invalid', 'true')
    type(costBox('m1_own'), '4')
    type(reasonBox('m1_own'), 'no')
    save('m1_own')
    expect(await within(panel('m1_own')).findByText(t('admin.users.reason.tooShort'))).toBeInTheDocument()
    expect(within(panel('m1_own')).queryByText(t('admin.costs.edit.unchanged'))).not.toBeInTheDocument() // control: the cost was fine this time
    expect(puts(fn, 'm1_own')).toHaveLength(0)
    type(reasonBox('m1_own'), 'a good reason') // control: the same form sends when it is right
    save('m1_own')
    await waitFor(() => expect(puts(fn, 'm1_own')).toHaveLength(1))
  })

  it('sends the cost as a number with the trimmed reason, says what changed and that later jobs use it, closes, asks for the table again and puts focus back on the button', async () => {
    const { fn } = await openCosts(undefined, (state) => ({
      [`PUT ${PUT('m1_own')}`]: () => {
        state.units = state.units.map((u) => (u.unit === 'm1_own' ? { ...u, cost: 4, changed_by: { id: 'admin-2', display_name: 'Bea Boss' }, updated_at: '2026-11-28T09:00:00Z' } : u))
        return { unit: state.units[0] }
      },
    }))
    await screen.findByTestId('admin-unit-row-m1_own')
    const before = requests(fn, 'GET', LIST).length
    openEdit('m1_own')
    type(costBox('m1_own'), ' 4 ')
    type(reasonBox('m1_own'), '  vendor prices went up ')
    save('m1_own')
    const done = t('admin.costs.edit.done', { unit: 'm1_own', cost: '4' })
    expect(await screen.findByText(done)).toBeInTheDocument()
    const sent = puts(fn, 'm1_own')[0] as { init: RequestInit }
    expect(bodyOf(sent)).toEqual({ cost: 4, reason: 'vendor prices went up' })
    expect(typeof bodyOf(sent)['cost']).toBe('number')
    // the form is gone, the sentence stays in a live region, the table has the new cost and who changed it
    await waitFor(() => expect(screen.queryByRole('group', { name: t('admin.costs.edit.title', { unit: 'm1_own' }) })).not.toBeInTheDocument())
    expect(screen.getByText(done).closest('[role="status"]')).not.toBeNull()
    await waitFor(() => expect(requests(fn, 'GET', LIST).length).toBeGreaterThan(before))
    await waitFor(() => expect(within(rowOf('m1_own')).getByText('Bea Boss')).toBeInTheDocument())
    expect(within(rowOf('m1_own')).getByText('4')).toBeInTheDocument()
    await waitFor(() => expect(edit('m1_own')).toHaveFocus())
    // the next change clears the old sentence
    openEdit('m2_send')
    expect(screen.queryByText(done)).not.toBeInTheDocument()
    expectNoServerText()
  })

  it('keeps the vendor fallback above 1 credit: the form says so before it sends, and the same cost passes for any other unit', async () => {
    const { fn } = await openCosts(undefined, { [`PUT ${PUT('m1_vendor')}`]: { unit: unit('m1_vendor', { cost: 2 }) }, [`PUT ${PUT('m2_send')}`]: { unit: unit('m2_send', { cost: 1 }) } })
    await screen.findByTestId('admin-unit-row-m1_vendor')
    openEdit('m1_vendor')
    expect(costBox('m1_vendor')).toHaveAccessibleDescription(`${t('admin.costs.edit.costHint')} ${t('admin.costs.edit.vendorHint')}`)
    type(costBox('m1_vendor'), '1')
    type(reasonBox('m1_vendor'), 'try the floor')
    save('m1_vendor')
    expect(await within(panel('m1_vendor')).findByText(t('admin.costs.edit.vendorRule'))).toBeInTheDocument()
    expect(puts(fn, 'm1_vendor')).toHaveLength(0)
    type(costBox('m1_vendor'), '2') // the lowest it may be
    save('m1_vendor')
    await waitFor(() => expect(puts(fn, 'm1_vendor')).toHaveLength(1))
    expect(bodyOf(puts(fn, 'm1_vendor')[0] as { init: RequestInit })['cost']).toBe(2)
    // control: another unit may cost 1, and its hint does not talk about the vendor
    await waitFor(() => expect(screen.queryByRole('group', { name: t('admin.costs.edit.title', { unit: 'm1_vendor' }) })).not.toBeInTheDocument())
    openEdit('m2_send')
    expect(costBox('m2_send')).not.toHaveAccessibleDescription(new RegExp(t('admin.costs.edit.vendorHint')))
    type(costBox('m2_send'), '1')
    type(reasonBox('m2_send'), 'cheap now')
    save('m2_send')
    await waitFor(() => expect(puts(fn, 'm2_send')).toHaveLength(1))
  })

  it('says why the platform refused a cost, by the cost box, in the words of its reason (the vendor rule from the platform, the cost it has already)', async () => {
    const answers = [adminError('validation_failed', 400, { field: 'cost', why: 'vendor_must_exceed_one' }), adminError('conflict', 409)]
    await openCosts(undefined, { [`PUT ${PUT('m2_send')}`]: () => answers.shift() })
    await screen.findByTestId('admin-unit-row-m2_send')
    openEdit('m2_send')
    type(costBox('m2_send'), '7')
    type(reasonBox('m2_send'), 'a reason')
    save('m2_send')
    await waitFor(() => expect(costBox('m2_send')).toHaveAttribute('aria-invalid', 'true'))
    expect(within(panel('m2_send')).getByText(t('error.validation_failed.vendor_must_exceed_one'))).toBeInTheDocument()
    expect(within(panel('m2_send')).getAllByRole('alert')).toHaveLength(1) // inline, not also a general alert
    save('m2_send')
    expect(await within(panel('m2_send')).findByText(t('admin.costs.edit.unchanged'))).toBeInTheDocument()
    expect(within(panel('m2_send')).queryByText(t('error.validation_failed.vendor_must_exceed_one'))).not.toBeInTheDocument()
    expect(screen.getByRole('group', { name: t('admin.costs.edit.title', { unit: 'm2_send' }) })).toBeInTheDocument() // the form stays open
    expectNoServerText()
  })

  it('shows the platform refusal of the reason by the reason, and a failure it has no wording for as one general line with the reference', async () => {
    const answers = [adminError('reason_required', 400), adminError('audit_unavailable', 503)]
    await openCosts(undefined, { [`PUT ${PUT('m2_send')}`]: () => answers.shift() })
    await screen.findByTestId('admin-unit-row-m2_send')
    openEdit('m2_send')
    type(costBox('m2_send'), '7')
    type(reasonBox('m2_send'), 'a reason')
    save('m2_send')
    await waitFor(() => expect(reasonBox('m2_send')).toHaveAttribute('aria-invalid', 'true'))
    expect(within(panel('m2_send')).getByText(t('error.reason_required'))).toBeInTheDocument()
    save('m2_send')
    const alert = await within(panel('m2_send')).findByRole('alert')
    expect(alert).toHaveTextContent(t('error.audit_unavailable'))
    expect(alert).toHaveTextContent('Reference req_00000000000000000000000000000001')
    expect(screen.queryByText(t('admin.costs.edit.done', { unit: 'm2_send', cost: '7' }))).not.toBeInTheDocument() // nothing was done
    expectNoServerText()
  })

  it('cannot be sent twice: a second click and a second submit while the first is out send nothing', async () => {
    let release: (r: Response) => void = () => {}
    const held = new Promise<Response>((resolve) => (release = resolve))
    const { fn } = await openCosts(undefined, { [`PUT ${PUT('m2_send')}`]: () => held })
    await screen.findByTestId('admin-unit-row-m2_send')
    openEdit('m2_send')
    type(costBox('m2_send'), '7')
    type(reasonBox('m2_send'), 'a reason')
    const button = within(panel('m2_send')).getByRole('button', { name: t('admin.costs.edit.submit') })
    fireEvent.click(button)
    fireEvent.click(button)
    fireEvent.submit(button.closest('form') as HTMLFormElement)
    await waitFor(() => expect(button).toHaveAttribute('aria-busy', 'true'))
    expect(puts(fn, 'm2_send')).toHaveLength(1)
    expect(within(panel('m2_send')).getByRole('button', { name: t('admin.costs.edit.cancel') })).toBeDisabled() // it cannot be closed under a request
    release(jsonResponse({ unit: unit('m2_send', { cost: 7 }) }))
    await screen.findByText(t('admin.costs.edit.done', { unit: 'm2_send', cost: '7' }))
    expect(puts(fn, 'm2_send')).toHaveLength(1)
  })

  it('shows one form at a time: opening the history of another unit replaces the form, and a form opened again starts empty', async () => {
    await openCosts(undefined, { [`GET ${PUT('m1_own')}/history`]: { history: [] } })
    await screen.findByTestId('admin-unit-row-m1_own')
    openEdit('m1_own')
    type(costBox('m1_own'), '9')
    fireEvent.click(history('m1_own'))
    await screen.findByRole('group', { name: t('admin.costs.history.title', { unit: 'm1_own' }) })
    expect(screen.queryByRole('group', { name: t('admin.costs.edit.title', { unit: 'm1_own' }) })).not.toBeInTheDocument()
    openEdit('m1_own')
    expect(costBox('m1_own')).toHaveValue('')
  })
})

describe('the history of a unit', () => {
  const row = (changed_at: string, old_cost: number | null, new_cost: number, overrides: Partial<UnitCostHistoryRow> = {}): UnitCostHistoryRow => ({
    old_cost,
    new_cost,
    changed_by: { id: 'admin-1', display_name: 'Ada Admin' },
    reason: 'a reason',
    changed_at,
    ...overrides,
  })
  const HISTORY = `${PUT('m1_own')}/history`

  it('lists the changes newest first: when, the old cost (the first value has none), the new cost, who and why', async () => {
    await openCosts(undefined, {
      [`GET ${HISTORY}`]: {
        history: [
          row('2026-11-20T10:00:00Z', 2, 4, { reason: 'vendor prices went up', changed_by: { id: 'admin-2', display_name: 'Bea Boss' } }),
          row('2026-10-01T08:00:00Z', null, 2, { changed_by: null, reason: 'seed' }),
        ],
      },
    })
    await screen.findByTestId('admin-unit-row-m1_own')
    history('m1_own').focus()
    fireEvent.click(history('m1_own'))
    const table = await screen.findByRole('table', { name: t('admin.costs.history.caption', { unit: 'm1_own' }) })
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(2)
    expect(within(rows[0] as HTMLElement).getByText('Bea Boss')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).getByText('vendor prices went up')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).getByText('2')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).getByText('4')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).queryByText(t('admin.costs.history.first'))).not.toBeInTheDocument()
    expect(within(rows[1] as HTMLElement).getByText(t('admin.costs.history.first'))).toBeInTheDocument()
    expect(within(rows[1] as HTMLElement).getByText(t('admin.costs.history.noAdmin'))).toBeInTheDocument()
    expect(within(table).getAllByRole('columnheader').map((h) => h.getAttribute('scope'))).toEqual(Array(5).fill('col'))
    // closing returns the keyboard to the button that opened it
    fireEvent.click(within(panel('m1_own', 'history')).getByRole('button', { name: t('admin.costs.history.close') }))
    await waitFor(() => expect(screen.queryByRole('group', { name: t('admin.costs.history.title', { unit: 'm1_own' }) })).not.toBeInTheDocument())
    await waitFor(() => expect(history('m1_own')).toHaveFocus())
  })

  it('says there is no history, and says it could not load (with a retry), in two different lines', async () => {
    let healthy = false
    await openCosts(undefined, { [`GET ${HISTORY}`]: () => (healthy ? { history: [] } : adminError('internal_error', 500)) })
    await screen.findByTestId('admin-unit-row-m1_own')
    fireEvent.click(history('m1_own'))
    expect(await screen.findByText(t('admin.costs.history.loadError'))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.costs.history.empty'))).not.toBeInTheDocument()
    expectNoServerText()
    healthy = true
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByText(t('admin.costs.history.empty'))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.costs.history.loadError'))).not.toBeInTheDocument()
  })

  it('asks the platform for the history of the unit it was opened for, and of no other', async () => {
    const { fn } = await openCosts(undefined, { [`GET ${PUT('m2_send')}/history`]: { history: [row('2026-11-20T10:00:00Z', 1000, 1200)] } })
    await screen.findByTestId('admin-unit-row-m2_send')
    fireEvent.click(history('m2_send'))
    await screen.findByRole('table', { name: t('admin.costs.history.caption', { unit: 'm2_send' }) })
    expect(requests(fn, 'GET', `${PUT('m2_send')}/history`)).toHaveLength(1)
    expect(requests(fn, 'GET', HISTORY)).toHaveLength(0)
  })
})
