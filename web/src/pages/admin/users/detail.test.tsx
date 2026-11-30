// One user in the admin console: the page and its sections, grant and remove credits (validation, the reason, the new balance, the idempotency key, every refusal in words), disable and
// enable, module 3 (what is wanted against what was seen, enable with and without an end date, disable), the ledger and its paging. A fake platform stands behind fetch; every property has a
// paired control.
import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AdminUserDetail } from '../../../api/adminTypesUsers.ts'
import { t } from '../../../copy/index.ts'
import { jsonResponse, resetForTest } from '../../../test/helpers.tsx'
import { LEAK, adminError, bodyOf, detailOf, ledgerEntry, m3Detail, openAdmin, requests, user, type Fetch } from './adminTestKit.tsx'
import { untilToInstant } from './ModuleThreeSection.tsx'
import { parseAmount } from './CreditForm.tsx'

const ID = 'u-ann'
const EMAIL = 'ann@example.test'
const DETAIL = `/v1/admin/users/${ID}`
const LEDGER = `${DETAIL}/ledger`

const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const formOf = (name: string) => screen.getByRole('form', { name })
const field = (form: HTMLElement, label: string) => within(form).getByLabelText(label)
const click = (form: HTMLElement, name: string) => fireEvent.click(within(form).getByRole('button', { name }))

function expectNoServerText() {
  expect(document.body.textContent).not.toContain(LEAK)
}

interface Opened {
  fn: Fetch
  /** what the fake platform answers for the user: a test changes it to say what a change did */
  state: { detail: AdminUserDetail }
}

async function openUser(overrides: Partial<AdminUserDetail> = {}, routes: Record<string, unknown> | ((state: Opened['state']) => Record<string, unknown>) = {}): Promise<Opened> {
  const state = { detail: detailOf(user(ID, { email: EMAIL }), overrides) }
  const fn = await openAdmin(
    `/admin/users/${ID}`,
    { [`GET ${DETAIL}`]: () => state.detail, [`GET ${LEDGER}`]: { entries: [], next_cursor: '' }, ...(typeof routes === 'function' ? routes(state) : routes) },
    t('admin.users.detail.title'),
  )
  await screen.findByRole('heading', { level: 1, name: t('admin.users.detail.heading', { email: EMAIL }) })
  return { fn, state }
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

describe('the page', () => {
  it('names the user in its one heading, and has a section for the account, the balances, the credits, the ledger, module 3 and the recent jobs', async () => {
    await openUser({ recent_jobs: [{ id: 'job-1', module: 'm2', status: 'running', created_at: '2026-11-25T10:00:00Z' }] })
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
    const sections = screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)
    expect(sections).toEqual([
      t('admin.users.account.title'),
      t('admin.users.balances.title'),
      t('admin.users.credits.title'),
      t('admin.users.ledger.title'),
      t('admin.users.m3.title'),
      t('admin.users.jobs.title'),
    ])
    expect(screen.getByRole('link', { name: t('admin.users.detail.back') })).toHaveAttribute('href', '/admin/users')
    // the way back is the page header's own back link: in the header, before the title
    const back = screen.getByRole('link', { name: t('admin.users.detail.back') })
    const title = screen.getByRole('heading', { level: 1 })
    expect(title.closest('header')).toContainElement(back)
    expect(back.compareDocumentPosition(title) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // the balances, with both kinds of credit
    const balances = screen.getByRole('table', { name: t('admin.users.balances.caption') })
    expect(within(within(balances).getByTestId('admin-balance-row-m1') as HTMLElement).getByText('1,200')).toBeInTheDocument()
    expect(within(within(balances).getByTestId('admin-balance-row-m1') as HTMLElement).getByText('300')).toBeInTheDocument()
    expect(within(balances).getByTestId('admin-balance-row-m2')).toHaveTextContent('Module 2')
    // a recent job links to the monitoring screen, with its status in a word
    const link = screen.getByRole('link', { name: 'job-1' })
    expect(link).toHaveAttribute('href', '/admin/jobs/job-1')
    expect(within(screen.getByTestId('admin-recent-job-row-job-1')).getByText(t('common.jobStatus.running'))).toBeInTheDocument()
    expectNoServerText()
  })

  it('says there are no jobs when there are none (control: the table above has one)', async () => {
    await openUser()
    expect(screen.getByText(t('admin.users.jobs.empty'))).toBeInTheDocument()
  })

  it('says it could not load the user, with the reference, tries again on request, and shows no form until it has the user', async () => {
    let healthy = false
    const state = { detail: detailOf(user(ID, { email: EMAIL })) }
    await openAdmin(`/admin/users/${ID}`, { [`GET ${DETAIL}`]: () => (healthy ? state.detail : adminError('not_found', 404)), [`GET ${LEDGER}`]: { entries: [], next_cursor: '' } }, t('admin.users.detail.title'))
    expect(await screen.findByText(t('admin.users.detail.loadError'))).toBeInTheDocument()
    expect(screen.getByText(t('error.not_found'))).toBeInTheDocument()
    expect(screen.getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expect(screen.queryByRole('form', { name: t('admin.users.grant.title') })).not.toBeInTheDocument()
    expectNoServerText()
    healthy = true
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    await screen.findByRole('form', { name: t('admin.users.grant.title') })
    expect(screen.queryByText(t('admin.users.detail.loadError'))).not.toBeInTheDocument()
  })
})

describe('granting credits', () => {
  const grant = () => formOf(t('admin.users.grant.title'))
  const fillGrant = (module: string, amount: string, reason: string) => {
    type(field(grant(), t('admin.users.credits.module')), module)
    type(field(grant(), t('admin.users.credits.amount')), amount)
    type(field(grant(), t('admin.users.reason.label')), reason)
  }
  const posts = (fn: Fetch) => requests(fn, 'POST', `${DETAIL}/credits/grant`)
  const entry = ledgerEntry(7, { available_delta: 50, module: 'm2' })

  it('reads an amount that is a whole number from 1 to 1,000,000,000 and nothing else', () => {
    for (const ok of ['1', ' 50 ', '1000000000', '007']) expect(parseAmount(ok), ok).not.toBeNull()
    for (const bad of ['', '0', '-3', '1.5', '1e3', '1,000', '1000000001', '+4', 'ten', '99999999999']) expect(parseAmount(bad), bad).toBeNull()
  })

  it('refuses an amount that is no whole number in range, and a reason that is too short, without sending anything', async () => {
    const { fn } = await openUser()
    for (const bad of ['', '0', '1.5', '-3', '1e3', '2000000000']) {
      fillGrant('m1', bad, 'a good reason')
      click(grant(), t('admin.users.grant.submit'))
      expect(await within(grant()).findByText(t('admin.users.credits.amountInvalid')), bad).toBeInTheDocument()
    }
    fillGrant('m1', '10', 'no')
    click(grant(), t('admin.users.grant.submit'))
    expect(await within(grant()).findByText(t('admin.users.reason.tooShort'))).toBeInTheDocument()
    expect(within(grant()).queryByText(t('admin.users.credits.amountInvalid'))).not.toBeInTheDocument() // control: the amount was fine this time
    expect(field(grant(), t('admin.users.reason.label'))).toHaveAttribute('aria-invalid', 'true')
    expect(posts(fn)).toHaveLength(0)
    fillGrant('m1', '10', 'a good reason') // control: the same form sends when it is right
    click(grant(), t('admin.users.grant.submit'))
    await waitFor(() => expect(posts(fn)).toHaveLength(1))
  })

  it('sends the module, the amount, the trimmed reason and a key; says what was done with the new balance; clears the form; and asks for the user and the ledger again', async () => {
    const state = { available: 90, reserved: 0 }
    const { fn, state: platform } = await openUser(
      {},
      { [`POST ${DETAIL}/credits/grant`]: () => jsonResponse({ entry, balance: state }) },
    )
    const ledgerBefore = requests(fn, 'GET', LEDGER).length
    const detailBefore = requests(fn, 'GET', DETAIL).length
    platform.detail = detailOf(user(ID, { email: EMAIL, balances: { m1: { available: 1200, reserved: 300 }, m2: { available: 90, reserved: 0 } } }))
    fillGrant('m2', '50', '  welcome credits ')
    click(grant(), t('admin.users.grant.submit'))
    const done = t('admin.users.grant.done', { amount: '50', module: 'Module 2', available: '90', reserved: '0' })
    expect(await within(grant()).findByText(done)).toBeInTheDocument()
    const sent = bodyOf(posts(fn)[0] as { init: RequestInit })
    expect(sent).toMatchObject({ module: 'm2', amount: 50, reason: 'welcome credits' })
    expect(String(sent['idempotency_key'])).toMatch(/^credit-[A-Za-z0-9-]+$/)
    expect(within(grant()).getByRole('status')).toHaveTextContent(done)
    expect(field(grant(), t('admin.users.credits.amount'))).toHaveValue('')
    expect(field(grant(), t('admin.users.reason.label'))).toHaveValue('')
    await waitFor(() => expect(requests(fn, 'GET', LEDGER).length).toBeGreaterThan(ledgerBefore))
    expect(requests(fn, 'GET', DETAIL).length).toBeGreaterThan(detailBefore)
    // the balance table follows the platform, and the sentence stays on screen while it does
    await waitFor(() => expect(within(screen.getByTestId('admin-balance-row-m2')).getByText('90')).toBeInTheDocument())
    expect(within(grant()).getByText(done)).toBeInTheDocument()
    expectNoServerText()
  })

  it('sends the SAME key when the same request is sent again after a failure, and a NEW key for the next request after a success', async () => {
    const answers: Array<() => Response> = [() => adminError('internal_error', 500), () => jsonResponse({ entry, balance: { available: 1, reserved: 0 } }), () => jsonResponse({ entry, balance: { available: 2, reserved: 0 } })]
    const { fn } = await openUser({}, { [`POST ${DETAIL}/credits/grant`]: () => answers.shift()?.() })
    fillGrant('m1', '5', 'first try')
    click(grant(), t('admin.users.grant.submit'))
    expect(await within(grant()).findByText(t('error.internal_error'))).toBeInTheDocument()
    click(grant(), t('admin.users.grant.submit')) // the same form, sent again
    await waitFor(() => expect(posts(fn)).toHaveLength(2))
    const [first, second] = posts(fn).map((c) => bodyOf(c)['idempotency_key'])
    expect(second).toBe(first) // a lost answer must never grant twice
    await within(grant()).findByText(/Granted 5 credits/)
    fillGrant('m1', '5', 'first try') // the very same values, but a request of its own now
    click(grant(), t('admin.users.grant.submit'))
    await waitFor(() => expect(posts(fn)).toHaveLength(3))
    expect(bodyOf(posts(fn)[2] as { init: RequestInit })['idempotency_key']).not.toBe(first)
  })

  it('a changed request gets its own key (control for the retry above)', async () => {
    const { fn } = await openUser({}, { [`POST ${DETAIL}/credits/grant`]: () => adminError('internal_error', 500) })
    fillGrant('m1', '5', 'first try')
    click(grant(), t('admin.users.grant.submit'))
    await within(grant()).findByText(t('error.internal_error'))
    fillGrant('m1', '6', 'first try')
    click(grant(), t('admin.users.grant.submit'))
    await waitFor(() => expect(posts(fn)).toHaveLength(2))
    expect(bodyOf(posts(fn)[1] as { init: RequestInit })['idempotency_key']).not.toBe(bodyOf(posts(fn)[0] as { init: RequestInit })['idempotency_key'])
  })

  it('shows the platform refusal of the reason by the reason, and of the amount by the amount, not as a general alert', async () => {
    const answers = [adminError('reason_required', 400), adminError('validation_failed', 400, { field: 'amount', why: 'out_of_range' })]
    await openUser({}, { [`POST ${DETAIL}/credits/grant`]: () => answers.shift() })
    fillGrant('m1', '5', 'a reason')
    click(grant(), t('admin.users.grant.submit'))
    await waitFor(() => expect(field(grant(), t('admin.users.reason.label'))).toHaveAttribute('aria-invalid', 'true'))
    expect(within(grant()).getByText(t('error.reason_required'))).toBeInTheDocument()
    click(grant(), t('admin.users.grant.submit'))
    await waitFor(() => expect(field(grant(), t('admin.users.credits.amount'))).toHaveAttribute('aria-invalid', 'true'))
    expect(within(grant()).getByText(t('error.validation_failed.out_of_range'))).toBeInTheDocument()
    expect(within(grant()).queryByText(t('error.reason_required'))).not.toBeInTheDocument()
  })

  it('cannot be sent twice: a second click and a second submit while the first is out send nothing', async () => {
    let release: (r: Response) => void = () => {}
    const held = new Promise<Response>((resolve) => (release = resolve))
    const { fn } = await openUser({}, { [`POST ${DETAIL}/credits/grant`]: () => held })
    fillGrant('m1', '5', 'a reason')
    const button = within(grant()).getByRole('button', { name: t('admin.users.grant.submit') })
    fireEvent.click(button)
    fireEvent.click(button)
    fireEvent.submit(grant())
    await waitFor(() => expect(button).toHaveAttribute('aria-busy', 'true'))
    expect(posts(fn)).toHaveLength(1)
    release(jsonResponse({ entry, balance: { available: 5, reserved: 0 } }))
    await within(grant()).findByText(/Granted 5 credits/)
    expect(posts(fn)).toHaveLength(1)
    expect(button).not.toHaveAttribute('aria-busy')
  })
})

describe('removing credits', () => {
  const grant = () => formOf(t('admin.users.grant.title'))
  const adjust = () => formOf(t('admin.users.adjust.title'))
  const posts = (fn: Fetch) => requests(fn, 'POST', `${DETAIL}/credits/adjust`)

  it('says in its heading, its sentence and its button that it REMOVES credits, and the grant form does not', async () => {
    await openUser()
    expect(within(adjust()).getByRole('heading', { level: 3, name: t('admin.users.adjust.title') })).toBeInTheDocument()
    expect(within(adjust()).getByText(t('admin.users.adjust.intro'))).toBeInTheDocument()
    expect(within(adjust()).getByRole('button', { name: t('admin.users.adjust.submit') })).toBeInTheDocument()
    expect(t('admin.users.adjust.submit')).toMatch(/remove/i)
    expect(within(grant()).queryByRole('button', { name: t('admin.users.adjust.submit') })).not.toBeInTheDocument() // control
    expect(within(grant()).getByRole('button', { name: t('admin.users.grant.submit') })).toBeInTheDocument()
    expect(within(adjust()).queryByRole('button', { name: t('admin.users.grant.submit') })).not.toBeInTheDocument()
  })

  it('sends to the adjust route, says what was removed with the new balance, and keeps that on screen', async () => {
    const { fn } = await openUser({}, { [`POST ${DETAIL}/credits/adjust`]: { entry: ledgerEntry(9, { kind: 'adjustment', available_delta: -20 }), balance: { available: 1180, reserved: 300 } } })
    type(field(adjust(), t('admin.users.credits.amount')), '20')
    type(field(adjust(), t('admin.users.reason.label')), 'charged by mistake')
    click(adjust(), t('admin.users.adjust.submit'))
    const done = t('admin.users.adjust.done', { amount: '20', module: 'Module 1', available: '1,180', reserved: '300' })
    expect(await within(adjust()).findByText(done)).toBeInTheDocument()
    expect(bodyOf(posts(fn)[0] as { init: RequestInit })).toMatchObject({ module: 'm1', amount: 20, reason: 'charged by mistake' })
    expect(requests(fn, 'POST', `${DETAIL}/credits/grant`)).toHaveLength(0) // the other route was not called
  })

  it('says the user has fewer credits than that, with the numbers, changes nothing, and keeps what was typed so the number can be corrected', async () => {
    await openUser({}, { [`POST ${DETAIL}/credits/adjust`]: () => adminError('conflict', 409, { reason: 'insufficient_credits', available: 40, needed: 5000, shortfall: 4960 }) })
    type(field(adjust(), t('admin.users.credits.amount')), '5000')
    type(field(adjust(), t('admin.users.reason.label')), 'a reason')
    click(adjust(), t('admin.users.adjust.submit'))
    const line = await within(adjust()).findByText(/40 credits available/)
    expect(line).toHaveTextContent('5,000')
    expect(within(adjust()).getByRole('alert')).toContainElement(line)
    expect(field(adjust(), t('admin.users.credits.amount'))).toHaveValue('5000')
    expect(field(adjust(), t('admin.users.reason.label'))).toHaveValue('a reason')
    expect(within(adjust()).queryByRole('status')).toBeEmptyDOMElement() // control: no success sentence
    expectNoServerText()
  })

  it('says the credits are being changed by something else when the lock is busy, and that it can be tried again', async () => {
    await openUser({}, { [`POST ${DETAIL}/credits/adjust`]: () => adminError('conflict', 409, { reason: 'busy' }) })
    type(field(adjust(), t('admin.users.credits.amount')), '5')
    type(field(adjust(), t('admin.users.reason.label')), 'a reason')
    click(adjust(), t('admin.users.adjust.submit'))
    expect(await within(adjust()).findByText(t('error.conflict.busy'))).toBeInTheDocument()
  })

  it('says module 3 holds no credits when the platform refuses the module', async () => {
    await openUser({}, { [`POST ${DETAIL}/credits/adjust`]: () => adminError('validation_failed', 400, { field: 'module', why: 'not_metered' }) })
    type(field(adjust(), t('admin.users.credits.amount')), '5')
    type(field(adjust(), t('admin.users.reason.label')), 'a reason')
    click(adjust(), t('admin.users.adjust.submit'))
    await waitFor(() => expect(field(adjust(), t('admin.users.credits.module'))).toHaveAttribute('aria-invalid', 'true'))
    expect(within(adjust()).getByText(t('error.validation_failed.not_metered'))).toBeInTheDocument()
  })
})

describe('disabling and enabling a user', () => {
  const disable = () => formOf(t('admin.users.disable.title'))
  const enable = () => formOf(t('admin.users.enable.title'))

  it('offers Disable to an active user and Enable to a disabled one, never both, with the state in a word', async () => {
    await openUser()
    expect(within(screen.getByRole('region', { name: t('admin.users.account.title') })).getByText(t('admin.users.state.active'))).toBeInTheDocument()
    expect(disable()).toBeInTheDocument()
    expect(screen.queryByRole('form', { name: t('admin.users.enable.title') })).not.toBeInTheDocument()
    cleanup()
    resetForTest()
    await openUser({ user: user(ID, { email: EMAIL, is_active: false }) })
    expect(within(screen.getByRole('region', { name: t('admin.users.account.title') })).getByText(t('admin.users.state.disabled'))).toBeInTheDocument()
    expect(enable()).toBeInTheDocument()
    expect(screen.queryByRole('form', { name: t('admin.users.disable.title') })).not.toBeInTheDocument()
  })

  it('disables with a reason, says so, and keeps the sentence on screen after the page has become the page of a disabled user', async () => {
    const { fn, state } = await openUser({}, { [`POST ${DETAIL}/disable`]: () => ({ user: user(ID, { email: EMAIL, is_active: false }) }) })
    type(field(disable(), t('admin.users.reason.label')), 'left the company')
    state.detail = detailOf(user(ID, { email: EMAIL, is_active: false }))
    click(disable(), t('admin.users.disable.submit'))
    const done = t('admin.users.disable.done', { email: EMAIL })
    expect(await screen.findByText(done)).toBeInTheDocument()
    expect(bodyOf(requests(fn, 'POST', `${DETAIL}/disable`)[0] as { init: RequestInit })).toEqual({ reason: 'left the company' })
    // the page now shows a disabled user, and still says what was just done
    await screen.findByRole('form', { name: t('admin.users.enable.title') })
    expect(screen.getByText(done)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: t('admin.users.disable.submit') })).not.toBeInTheDocument()
  })

  it('enables with a reason', async () => {
    const { fn, state } = await openUser({ user: user(ID, { email: EMAIL, is_active: false }) }, { [`POST ${DETAIL}/enable`]: () => ({ user: user(ID, { email: EMAIL }) }) })
    type(field(enable(), t('admin.users.reason.label')), 'back from leave')
    state.detail = detailOf(user(ID, { email: EMAIL }))
    click(enable(), t('admin.users.enable.submit'))
    expect(await screen.findByText(t('admin.users.enable.done', { email: EMAIL }))).toBeInTheDocument()
    expect(bodyOf(requests(fn, 'POST', `${DETAIL}/enable`)[0] as { init: RequestInit })).toEqual({ reason: 'back from leave' })
    await screen.findByRole('form', { name: t('admin.users.disable.title') })
  })

  it('needs a reason of 3 to 500 characters before it sends anything', async () => {
    const { fn } = await openUser({}, { [`POST ${DETAIL}/disable`]: () => ({ user: user(ID) }) })
    type(field(disable(), t('admin.users.reason.label')), ' a ')
    click(disable(), t('admin.users.disable.submit'))
    expect(await within(disable()).findByText(t('admin.users.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `${DETAIL}/disable`)).toHaveLength(0)
    type(field(disable(), t('admin.users.reason.label')), 'x'.repeat(501))
    click(disable(), t('admin.users.disable.submit'))
    expect(await within(disable()).findByText(t('admin.users.reason.tooLong'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `${DETAIL}/disable`)).toHaveLength(0)
  })

  it('says what a refusal means for this action: disabling yourself, or a user who is already disabled (the platform answers both as a conflict)', async () => {
    await openUser({}, { [`POST ${DETAIL}/disable`]: () => adminError('conflict', 409) })
    type(field(disable(), t('admin.users.reason.label')), 'a reason')
    click(disable(), t('admin.users.disable.submit'))
    const alert = await within(disable()).findByRole('alert')
    expect(alert).toHaveTextContent(t('admin.users.disable.conflict'))
    expect(alert).toHaveTextContent('Reference req_00000000000000000000000000000001')
    expect(t('admin.users.disable.conflict')).toMatch(/your own account/)
    expectNoServerText()
  })

  it('shows the platform refusal of the reason by the reason (a trigger-level refusal) and nothing as success', async () => {
    await openUser({}, { [`POST ${DETAIL}/disable`]: () => adminError('reason_required', 400) })
    type(field(disable(), t('admin.users.reason.label')), 'a reason')
    click(disable(), t('admin.users.disable.submit'))
    await waitFor(() => expect(field(disable(), t('admin.users.reason.label'))).toHaveAttribute('aria-invalid', 'true'))
    expect(within(disable()).getByRole('status')).toBeEmptyDOMElement()
  })

  it('cannot be sent twice', async () => {
    let release: (r: Response) => void = () => {}
    const held = new Promise<Response>((resolve) => (release = resolve))
    const { fn } = await openUser({}, { [`POST ${DETAIL}/disable`]: () => held })
    type(field(disable(), t('admin.users.reason.label')), 'a reason')
    const button = within(disable()).getByRole('button', { name: t('admin.users.disable.submit') })
    fireEvent.click(button)
    fireEvent.click(button)
    fireEvent.submit(disable())
    await waitFor(() => expect(button).toHaveAttribute('aria-busy', 'true'))
    expect(requests(fn, 'POST', `${DETAIL}/disable`)).toHaveLength(1)
    release(jsonResponse({ user: user(ID) }))
    await screen.findByText(t('admin.users.disable.done', { email: EMAIL }))
    expect(requests(fn, 'POST', `${DETAIL}/disable`)).toHaveLength(1)
  })
})

describe('module 3', () => {
  const enable = () => formOf(t('admin.users.m3.enableTitle'))
  const disable = () => formOf(t('admin.users.m3.disableTitle'))
  const section = () => screen.getByRole('region', { name: t('admin.users.m3.title') })
  const untilBox = () => within(enable()).getByLabelText(new RegExp(`^${t('admin.users.m3.untilLabel')}`))

  it('reads an end date and time as the box holds it, as an instant; an empty box is no end date; anything else is not a date', () => {
    expect(untilToInstant('')).toBe('')
    expect(untilToInstant('  ')).toBe('')
    expect(untilToInstant('2027-03-31T18:00')).toBe(new Date('2027-03-31T18:00').toISOString().replace(/\.000Z$/, 'Z'))
    expect(untilToInstant('2027-03-31 18:00')).toBe(untilToInstant('2027-03-31T18:00'))
    expect(untilToInstant('2027-03-31T18:00:30')).toMatch(/Z$/)
    for (const bad of ['tomorrow', '2027-13-01T10:00', '31/03/2027 18:00', '2027-03-31', '2027-02-30T10:00x']) expect(untilToInstant(bad), bad).toBeNull()
    expect(untilToInstant('2027-03-31T18:00')).not.toMatch(/\.\d{3}Z$/) // a whole second, as the platform's RFC 3339 reader takes it
  })

  it('says in words what the platform wants, what module 3 was last seen as, and whether they are in step, each with a status', async () => {
    await openUser({ m3: m3Detail({ enabled: true, until: '2027-06-01T00:00:00Z', wanted: 'active', observed: 'suspended', converged: false }) })
    const dl = within(section())
    const terms = dl.getAllByRole('term').map((el) => el.textContent)
    expect(terms).toEqual([t('admin.users.m3.status'), t('admin.users.m3.wanted'), t('admin.users.m3.observed'), t('admin.users.m3.converged')])
    const definitions = dl.getAllByRole('definition')
    expect(definitions[1]).toHaveTextContent(t('admin.users.m3word.active'))
    expect(definitions[2]).toHaveTextContent(t('admin.users.m3word.suspended'))
    expect(definitions[3]).toHaveTextContent(t('admin.users.sync.notInStep'))
    expect(definitions[3]).toHaveTextContent(t('admin.users.m3.notConvergedNote'))
    expect(definitions[0]?.querySelector('time')?.getAttribute('datetime')).toBe('2027-06-01T00:00:00Z')
    expect(dl.queryByText(t('admin.users.m3.convergedNote'))).not.toBeInTheDocument()
  })

  it('says it is in step when module 3 was seen in the wanted state (the other words)', async () => {
    await openUser({ m3: m3Detail({ enabled: true, wanted: 'active', observed: 'active', converged: true }) })
    const definitions = within(section()).getAllByRole('definition')
    expect(definitions[0]).toHaveTextContent(t('admin.users.m3.enabledNoEnd'))
    expect(definitions[3]).toHaveTextContent(t('admin.users.sync.inStep'))
    expect(definitions[3]).toHaveTextContent(t('admin.users.m3.convergedNote'))
    expect(definitions[3]).not.toHaveTextContent(t('admin.users.sync.notInStep'))
  })

  it('says there is no entitlement for a user that never had one', async () => {
    await openUser()
    const definitions = within(section()).getAllByRole('definition')
    expect(definitions[0]).toHaveTextContent(t('admin.users.m3.notEnabled'))
    expect(definitions[1]).toHaveTextContent(t('admin.users.m3word.none'))
    expect(definitions[2]).toHaveTextContent(t('admin.users.m3word.unknown'))
  })

  it('enables with no end date: the request has no `until` at all, and the sentence says there is none', async () => {
    const { fn } = await openUser({}, { [`POST ${DETAIL}/m3/enable`]: () => ({ m3: m3Detail({ enabled: true, wanted: 'active' }) }) })
    type(field(enable(), t('admin.users.reason.label')), 'beta tester')
    click(enable(), t('admin.users.m3.enableSubmit'))
    expect(await within(enable()).findByText(t('admin.users.m3.enableDone', { email: EMAIL }))).toBeInTheDocument()
    const sent = bodyOf(requests(fn, 'POST', `${DETAIL}/m3/enable`)[0] as { init: RequestInit })
    expect(sent).toEqual({ reason: 'beta tester' })
    expect('until' in sent).toBe(false)
  })

  it('enables with an end date: the request carries it as an instant, and the sentence names it', async () => {
    const { fn } = await openUser({}, (platform) => ({
      [`POST ${DETAIL}/m3/enable`]: () => {
        platform.detail = { ...platform.detail, m3: m3Detail({ enabled: true, wanted: 'active', until: '2027-03-31T17:00:00Z' }) } // what the platform holds afterwards
        return { m3: platform.detail.m3 }
      },
    }))
    type(untilBox(), '2027-03-31T18:00')
    type(field(enable(), t('admin.users.reason.label')), 'trial until the end of March')
    click(enable(), t('admin.users.m3.enableSubmit'))
    await within(enable()).findByRole('status')
    await waitFor(() => expect(requests(fn, 'POST', `${DETAIL}/m3/enable`)).toHaveLength(1))
    const sent = bodyOf(requests(fn, 'POST', `${DETAIL}/m3/enable`)[0] as { init: RequestInit })
    expect(sent['until']).toBe(untilToInstant('2027-03-31T18:00'))
    expect(String(sent['until'])).toMatch(/^2027-03-31T\d{2}:\d{2}:00Z$/)
    expect(within(enable()).getByRole('status')).toHaveTextContent(/until/)
    // the answer's state shows at once, before the page has asked again
    await waitFor(() => expect(within(section()).getAllByRole('definition')[0]).toHaveTextContent(t('admin.users.m3.enabled')))
    expect(within(section()).getAllByRole('definition')[0]).not.toHaveTextContent(t('admin.users.m3.notEnabled'))
    expect(within(section()).getAllByRole('definition')[0]?.querySelector('time')?.getAttribute('datetime')).toBe('2027-03-31T17:00:00Z')
    expect(untilBox()).toHaveValue('')
  })

  it('shows the format of the end date next to the box, and offers it as optional', async () => {
    await openUser()
    const box = untilBox()
    expect(box).toHaveAttribute('type', 'datetime-local')
    expect(within(enable()).getByText(t('common.optional'), { exact: false })).toBeInTheDocument()
    expect(box).toHaveAccessibleDescription(t('admin.users.m3.untilHint'))
    expect(t('admin.users.m3.untilHint')).toMatch(/YYYY-MM-DDTHH:MM/)
  })

  it('puts the platform refusal of an end date by the box (not in the future, too far), and sends nothing else', async () => {
    const answers = [adminError('validation_failed', 400, { field: 'until', why: 'not_in_the_future' }), adminError('validation_failed', 400, { field: 'until', why: 'too_far' })]
    await openUser({}, { [`POST ${DETAIL}/m3/enable`]: () => answers.shift() })
    type(untilBox(), '2020-01-01T10:00')
    type(field(enable(), t('admin.users.reason.label')), 'a reason')
    click(enable(), t('admin.users.m3.enableSubmit'))
    await waitFor(() => expect(untilBox()).toHaveAttribute('aria-invalid', 'true'))
    expect(within(enable()).getByText(t('error.validation_failed.not_in_the_future'))).toBeInTheDocument()
    click(enable(), t('admin.users.m3.enableSubmit'))
    expect(await within(enable()).findByText(t('error.validation_failed.too_far'))).toBeInTheDocument()
    expect(within(enable()).queryByText(t('error.validation_failed.not_in_the_future'))).not.toBeInTheDocument()
    expect(within(enable()).getByRole('status')).toBeEmptyDOMElement()
  })

  it('needs a reason before it enables', async () => {
    const { fn } = await openUser({}, { [`POST ${DETAIL}/m3/enable`]: () => ({ m3: m3Detail() }) })
    click(enable(), t('admin.users.m3.enableSubmit'))
    expect(await within(enable()).findByText(t('admin.users.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `${DETAIL}/m3/enable`)).toHaveLength(0)
  })

  it('disables with a reason, and shows the answer at once', async () => {
    const { fn } = await openUser({ m3: m3Detail({ enabled: true, wanted: 'active', observed: 'active', converged: true }) }, (platform) => ({
      [`POST ${DETAIL}/m3/disable`]: () => {
        platform.detail = { ...platform.detail, m3: m3Detail({ enabled: false, wanted: 'suspended' }) }
        return { m3: platform.detail.m3 }
      },
    }))
    type(field(disable(), t('admin.users.reason.label')), 'trial is over')
    click(disable(), t('admin.users.m3.disableSubmit'))
    expect(await within(disable()).findByText(t('admin.users.m3.disableDone', { email: EMAIL }))).toBeInTheDocument()
    expect(bodyOf(requests(fn, 'POST', `${DETAIL}/m3/disable`)[0] as { init: RequestInit })).toEqual({ reason: 'trial is over' })
    await waitFor(() => expect(within(section()).getAllByRole('definition')[1]).toHaveTextContent(t('admin.users.m3word.suspended')))
  })

  it('says there is nothing to disable when module 3 is not enabled (the conflict, in this form\'s words)', async () => {
    await openUser({}, { [`POST ${DETAIL}/m3/disable`]: () => adminError('conflict', 409) })
    type(field(disable(), t('admin.users.reason.label')), 'a reason')
    click(disable(), t('admin.users.m3.disableSubmit'))
    expect(await within(disable()).findByText(t('admin.users.m3.disableConflict'))).toBeInTheDocument()
    expect(within(disable()).queryByText(t('error.conflict'))).not.toBeInTheDocument()
  })
})

describe('the ledger', () => {
  const ledger = () => screen.getByRole('region', { name: t('admin.users.ledger.title') })
  const page = (entries: unknown[], next = '') => ({ entries, next_cursor: next })

  it('lists the entries as the platform gives them (newest first): when, module, kind in words, signed changes, the administrator, the reason', async () => {
    await openUser(
      {},
      {
        [`GET ${LEDGER}`]: page([
          ledgerEntry(12, { kind: 'adjustment', module: 'm1', available_delta: -20, reason: 'charged by mistake' }),
          ledgerEntry(11, { kind: 'reserve', module: 'm2', available_delta: -5, reserved_delta: 5, acting_admin: null, reason: 'job reserve' }),
          ledgerEntry(10, { kind: 'm3_enable', module: 'm3', available_delta: 0, reserved_delta: 0 }),
          ledgerEntry(9, { kind: 'brand_new_kind', module: 'm9', available_delta: 1234 }),
        ]),
      },
    )
    const first = await screen.findByTestId('admin-ledger-row-12')
    expect(within(first).getByText(t('admin.users.kind.adjustment'))).toBeInTheDocument()
    expect(within(first).getByText('-20')).toBeInTheDocument()
    expect(within(first).getByText('Ada Admin')).toBeInTheDocument()
    expect(within(first).getByText('charged by mistake')).toBeInTheDocument()
    expect(within(first).getByText('Module 1')).toBeInTheDocument()
    const reserve = screen.getByTestId('admin-ledger-row-11')
    expect(within(reserve).getByText(t('admin.users.kind.reserve'))).toBeInTheDocument()
    expect(within(reserve).getByText('+5')).toBeInTheDocument()
    expect(within(reserve).getByText(t('admin.users.ledger.noAdmin'))).toBeInTheDocument()
    expect(within(screen.getByTestId('admin-ledger-row-10')).getByText(t('admin.users.kind.m3_enable'))).toBeInTheDocument()
    // a kind the app has no words for reads as the general one, never the word; the signed number has its separators
    const unknown = screen.getByTestId('admin-ledger-row-9')
    expect(within(unknown).getByText(t('admin.users.kind.other'))).toBeInTheDocument()
    expect(within(unknown).getByText('+1,234')).toBeInTheDocument()
    expect(unknown.textContent).not.toContain('brand_new_kind')
    const rows = within(ledger()).getAllByRole('row').slice(1)
    expect(rows.map((r) => r.getAttribute('data-testid'))).toEqual(['admin-ledger-row-12', 'admin-ledger-row-11', 'admin-ledger-row-10', 'admin-ledger-row-9'])
    expect(within(first).getByText('0', { selector: 'span' })).toBeInTheDocument()
  })

  it('filters by module (and goes back to the first page), asking the platform for that module only', async () => {
    const { fn } = await openUser(
      {},
      { [`GET ${LEDGER}`]: (url: URL) => (url.searchParams.get('cursor') === 'l2' ? page([ledgerEntry(1)]) : page([ledgerEntry(2)], 'l2')) },
    )
    await screen.findByTestId('admin-ledger-row-2')
    expect(requests(fn, 'GET', LEDGER)[0]?.url.searchParams.has('module')).toBe(false) // control: no filter, none sent
    fireEvent.click(within(ledger()).getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-ledger-row-1')
    type(within(ledger()).getByLabelText(t('admin.users.ledger.filter')), 'm2')
    await waitFor(() => expect(requests(fn, 'GET', LEDGER).at(-1)?.url.searchParams.get('module')).toBe('m2'))
    expect(requests(fn, 'GET', LEDGER).at(-1)?.url.searchParams.has('cursor')).toBe(false)
  })

  it('pages with the platform cursor, forward and back, and offers no paging for a ledger of one page', async () => {
    const { fn } = await openUser(
      {},
      {
        [`GET ${LEDGER}`]: (url: URL) => {
          const c = url.searchParams.get('cursor')
          if (c === 'l2') return page([ledgerEntry(5)], 'l3')
          if (c === 'l3') return page([ledgerEntry(4)])
          return page([ledgerEntry(6)], 'l2')
        },
      },
    )
    await screen.findByTestId('admin-ledger-row-6')
    expect(within(ledger()).getByRole('button', { name: t('common.pagination.previous') })).toBeDisabled()
    fireEvent.click(within(ledger()).getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-ledger-row-5')
    expect(requests(fn, 'GET', LEDGER).at(-1)?.url.searchParams.get('cursor')).toBe('l2')
    fireEvent.click(within(ledger()).getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-ledger-row-4')
    expect(within(ledger()).getByRole('button', { name: t('common.pagination.next') })).toBeDisabled()
    fireEvent.click(within(ledger()).getByRole('button', { name: t('common.pagination.previous') }))
    await screen.findByTestId('admin-ledger-row-5')
    expect(screen.queryByTestId('admin-ledger-row-4')).not.toBeInTheDocument()
  })

  it('says there are no entries, and says it could not load (with a retry) in two different lines', async () => {
    let healthy = false
    await openUser({}, { [`GET ${LEDGER}`]: () => (healthy ? page([ledgerEntry(3)]) : adminError('internal_error', 500)) })
    expect(await within(ledger()).findByText(t('admin.users.ledger.loadError'))).toBeInTheDocument()
    expect(within(ledger()).queryByText(t('admin.users.ledger.empty'))).not.toBeInTheDocument()
    healthy = true
    fireEvent.click(within(ledger()).getByRole('button', { name: t('common.retry') }))
    await screen.findByTestId('admin-ledger-row-3')
  })

  it('says it is empty for a user with no entries', async () => {
    await openUser()
    expect(await within(ledger()).findByText(t('admin.users.ledger.empty'))).toBeInTheDocument()
    expect(within(ledger()).queryByText(t('admin.users.ledger.loadError'))).not.toBeInTheDocument()
  })
})
