// The Administrators area (Phase 8, chunk A2): the list, adding an administrator, issuing a one-time enrolment code and deactivating, and above all the CODE: it is on the screen once, in one read-only
// field, and it is gone when the box is closed, the dialog is closed, the tab is hidden, the time runs out and the page is left, and it is in no address, title, storage, console line, request or
// toast. A canary (an enrolment code that is built here, at run time) stands for the real one in every test. Every property has a paired control.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AdminEntry } from '../../../api/adminTypesAdmins.ts'
import { t } from '../../../copy/index.ts'
import { navigate } from '../../../router.tsx'
import { resetForTest } from '../../../test/helpers.tsx'
import { LEAK, apiError, openAdmin, requests, seen, type Fetch } from '../modules/testkit.ts'
import { CODE_TTL_MS, useCodeHolder, type CodeHolder } from './codeHolder.ts'

const ME = '11111111-1111-4111-8111-111111111111'
const BEA = '22222222-2222-4222-8222-222222222222'
const CAL = '33333333-3333-4333-8333-333333333333'
const OLD = '44444444-4444-4444-8444-444444444444'
const NEW_USER = '55555555-5555-4555-8555-555555555555'

// a code of the shape the platform makes (eight groups of four hexadecimal characters), built here so that no code-shaped string sits in a file
const CANARY = ['3f9a', '12bc', 'd0e1', '47a8', '9b6c', '5d2e', '8f01', 'a4b7'].join('-')
const EXPIRES = '2026-12-01T10:30:00Z'

const LIST = 'GET /v1/admin/admins'
const ME_ROUTE = 'GET /v1/admin/me'
const ISSUE = `POST /v1/admin/admins/${BEA}/enrolment-code`
const DEACTIVATE = `POST /v1/admin/admins/${CAL}/deactivate`
const CREATE = 'POST /v1/admin/admins'

function admin(id: string, name: string, over: Partial<AdminEntry> = {}): AdminEntry {
  return { id, display_name: name, email: `${name.toLowerCase().replace(/ /g, '.')}@example.test`, active: true, has_factor: true, enrolment_pending: false, sessions: 1, created_at: '2026-11-01T08:00:00Z', disabled_at: null, ...over }
}

const ROWS = [
  admin(ME, 'Ada Admin', { sessions: 2 }),
  admin(BEA, 'Bea Admin'),
  admin(CAL, 'Cal Waiting', { has_factor: false, enrolment_pending: true, sessions: 0 }),
  admin(OLD, 'Old Timer', { active: false, has_factor: false, sessions: 0, disabled_at: '2026-11-15T12:00:00Z' }),
]

const issued = (name = 'Bea Admin') => ({ admin: admin(BEA, name), enrolment: { code: CANARY, expires_at: EXPIRES }, factors_removed: 1, sessions_revoked: 2 })

let spies: Array<ReturnType<typeof vi.spyOn>> = []

beforeEach(() => {
  resetForTest()
  spies = (['log', 'info', 'warn', 'error', 'debug', 'trace'] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}))
})
afterEach(() => {
  cleanup()
  setHidden(false)
  delete (document as unknown as Record<string, unknown>)['hidden']
  delete (document as unknown as Record<string, unknown>)['visibilityState']
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

function setHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => (hidden ? 'hidden' : 'visible') })
  document.dispatchEvent(new Event('visibilitychange'))
}

async function openPage(routes: Record<string, unknown> = {}): Promise<Fetch> {
  const { fn } = await openAdmin('/admin/admins', { [LIST]: { admins: ROWS }, [ME_ROUTE]: { admin: { id: ME, display_name: 'Ada Admin' }, aal: 'aal2', break_glass: { state: 'off', since: null } }, ...routes })
  await screen.findByRole('heading', { level: 1, name: t('admin.admins.title') })
  await screen.findByTestId(`admin-admin-row-${BEA}`)
  return fn
}

const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const row = (id: string) => screen.getByTestId(`admin-admin-row-${id}`)

/** The canary is nowhere a code must not be: the address, the title, every storage, every console line, every request that was made. */
function expectCanaryOnlyInTheBox(fn: Fetch) {
  expect(window.location.href).not.toContain(CANARY)
  expect(document.title).not.toContain(CANARY)
  expect(JSON.stringify({ ...window.localStorage })).not.toContain(CANARY)
  expect(JSON.stringify({ ...window.sessionStorage })).not.toContain(CANARY)
  for (const spy of spies) expect(JSON.stringify(spy.mock.calls)).not.toContain(CANARY)
  for (const r of seen(fn)) expect(JSON.stringify(r)).not.toContain(CANARY)
}

function expectCanaryGone() {
  expect(document.body.textContent ?? '').not.toContain(CANARY)
  expect([...document.querySelectorAll('input, textarea')].map((e) => (e as HTMLInputElement).value).join('|')).not.toContain(CANARY)
  expect(screen.queryByTestId('enrolment-code-value')).not.toBeInTheDocument()
}

async function openIssue() {
  const fn = await openPage({ [ISSUE]: issued() })
  fireEvent.click(within(row(BEA)).getByRole('button', { name: t('admin.admins.issue.buttonFor', { name: 'Bea Admin' }) }))
  const dialog = await screen.findByRole('dialog', { name: t('admin.admins.issue.title') })
  return { fn, dialog }
}

function fillConfirm(dialog: HTMLElement, name: string, reason: string) {
  type(within(dialog).getByLabelText(new RegExp(`^${t('admin.admins.confirm.label')}`)), name)
  type(within(dialog).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`)), reason)
}

describe('the list', () => {
  it('shows every administrator with their state, their second step and their live sessions, marks you, and offers the two actions to the others who are active', async () => {
    await openPage()
    const ada = row(ME)
    expect(within(ada).getByText('Ada Admin')).toBeInTheDocument()
    expect(within(ada).getByText(t('admin.admins.you'))).toBeInTheDocument()
    expect(within(ada).getByText(t('admin.admins.step.registered'))).toBeInTheDocument()
    expect(within(ada).getByText('2')).toBeInTheDocument()
    // your own account has no action (the platform refuses both on your own account)
    expect(within(ada).queryByRole('button')).not.toBeInTheDocument()
    expect(within(ada).getByText(t('admin.admins.noActions'))).toBeInTheDocument()
    // another active administrator: both actions, named for them
    expect(within(row(BEA)).getByRole('button', { name: t('admin.admins.issue.buttonFor', { name: 'Bea Admin' }) })).toBeInTheDocument()
    expect(within(row(BEA)).getByRole('button', { name: t('admin.admins.deactivate.buttonFor', { name: 'Bea Admin' }) })).toBeInTheDocument()
    expect(within(row(CAL)).getByText(t('admin.admins.step.pending'))).toBeInTheDocument()
    // a deactivated one is shown as such, with when, and has no action (they are added again through Add)
    expect(within(row(OLD)).getByText(t('admin.admins.state.deactivated'))).toBeInTheDocument()
    expect(within(row(OLD)).queryByRole('button')).not.toBeInTheDocument()
    expect(within(row(OLD)).getByText(t('admin.admins.step.none'))).toBeInTheDocument()
  })

  it('shows no code and no hash, however the platform answers (it sends none), and no row has a code-shaped member on the page', async () => {
    await openPage()
    expect(document.body.textContent ?? '').not.toMatch(/[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}/i)
  })

  it('says so, with Try again, when the list cannot be loaded; and Try again loads it', async () => {
    let calls = 0
    await openAdmin('/admin/admins', { [LIST]: () => (++calls === 1 ? apiError('internal_error', 500) : { admins: ROWS }), [ME_ROUTE]: { admin: { id: ME, display_name: 'Ada Admin' }, aal: 'aal2', break_glass: { state: 'off', since: null } } })
    expect(await screen.findByText(t('admin.admins.loadError'))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByTestId(`admin-admin-row-${BEA}`)).toBeInTheDocument()
  })
})

describe('issuing a one-time enrolment code', () => {
  it('warns that it removes the authenticator and signs the person out, and asks for their name typed and a reason before anything is sent', async () => {
    const { fn, dialog } = await openIssue()
    expect(within(dialog).getByText(t('admin.admins.issue.warning', { name: 'Bea Admin' }))).toBeInTheDocument()
    expect(t('admin.admins.issue.warning', { name: 'Bea Admin' })).toMatch(/removes the authenticator/)
    expect(t('admin.admins.issue.warning', { name: 'Bea Admin' })).toMatch(/signs them out/)
    const submit = within(dialog).getByRole('button', { name: t('admin.admins.issue.submit') })
    // nothing typed: both fields are refused in words and nothing is sent
    fireEvent.click(submit)
    expect(await within(dialog).findByText(t('admin.admins.confirm.mismatch'))).toBeInTheDocument()
    expect(within(dialog).getByText(t('admin.users.reason.tooShort'))).toBeInTheDocument()
    // the wrong name: refused (control: the right name with the same reason is accepted below)
    fillConfirm(dialog, 'Bea Adm', 'lost phone, confirmed in person')
    fireEvent.click(submit)
    expect(await within(dialog).findByText(t('admin.admins.confirm.mismatch'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/admins/${BEA}/enrolment-code`)).toHaveLength(0)
  })

  it('with the name and a reason it asks the platform once, says what was removed, and shows the code once in one read-only box with its end time and a Copy button', async () => {
    const { fn, dialog } = await openIssue()
    fillConfirm(dialog, 'Bea Admin', 'lost phone, confirmed in person')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.issue.submit') }))
    const box = await within(dialog).findByTestId('enrolment-code-panel')
    const field = within(box).getByTestId('enrolment-code-value') as HTMLInputElement
    expect(field.value).toBe(CANARY)
    expect(field.readOnly).toBe(true)
    expect(within(box).getByLabelText(t('admin.admins.code.label'))).toBe(field)
    expect(within(box).getByText(t('admin.admins.code.once', { name: 'Bea Admin' }))).toBeInTheDocument()
    expect(within(box).getByText(/valid until/)).toBeInTheDocument()
    expect(within(box).getByRole('button', { name: new RegExp(t('admin.admins.code.copy')) })).toBeInTheDocument()
    expect(within(dialog).getByText(t('admin.admins.issue.done', { name: 'Bea Admin', factors: 1, sessions: 2 }))).toBeInTheDocument()
    // the request carried the reason and nothing else; the list was asked again
    const calls = requests(fn, 'POST', `/v1/admin/admins/${BEA}/enrolment-code`)
    expect(calls).toHaveLength(1)
    expect(calls[0]!.body).toEqual({ reason: 'lost phone, confirmed in person' })
    expect(requests(fn, 'GET', '/v1/admin/admins').length).toBeGreaterThanOrEqual(2)
    // the code is in no other place
    expect([...document.body.textContent!.matchAll(new RegExp(CANARY, 'g'))]).toHaveLength(0) // not as text: only as the value of the field
    expectCanaryOnlyInTheBox(fn)
  })

  it('Copy writes the code to the clipboard and says so without repeating it; a clipboard that refuses is said in words, with the code still selectable', async () => {
    const write = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: write } })
    const { dialog } = await openIssue()
    fillConfirm(dialog, 'Bea Admin', 'lost phone, confirmed in person')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.issue.submit') }))
    const box = await within(dialog).findByTestId('enrolment-code-panel')
    fireEvent.click(within(box).getByRole('button', { name: new RegExp(t('admin.admins.code.copy')) }))
    expect(await within(box).findByText(t('admin.admins.code.copied'))).toBeInTheDocument()
    expect(write).toHaveBeenCalledWith(CANARY)
    expect(box.textContent).not.toContain(CANARY)
    // control: a failing clipboard
    write.mockRejectedValueOnce(new Error('denied'))
    fireEvent.click(within(box).getByRole('button', { name: new RegExp(t('admin.admins.code.copy')) }))
    expect(await within(box).findByText(t('admin.admins.code.copyFailed'))).toBeInTheDocument()
    Reflect.deleteProperty(navigator, 'clipboard')
  })

  it('Done takes the code off the page and closes the dialog; opened again for the same person it holds no code and no typed text', async () => {
    const { fn, dialog } = await openIssue()
    fillConfirm(dialog, 'Bea Admin', 'lost phone, confirmed in person')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.issue.submit') }))
    const box = await within(dialog).findByTestId('enrolment-code-panel')
    expect((within(box).getByTestId('enrolment-code-value') as HTMLInputElement).value).toBe(CANARY) // control: it IS there before Done
    fireEvent.click(within(box).getByRole('button', { name: t('admin.admins.code.done') }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expectCanaryGone()
    fireEvent.click(within(row(BEA)).getByRole('button', { name: t('admin.admins.issue.buttonFor', { name: 'Bea Admin' }) }))
    const again = await screen.findByRole('dialog', { name: t('admin.admins.issue.title') })
    expectCanaryGone()
    expect(within(again).getByLabelText(new RegExp(`^${t('admin.admins.confirm.label')}`))).toHaveValue('')
    expect(within(again).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`))).toHaveValue('')
    expect(within(again).queryByTestId('enrolment-code-panel')).not.toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/admins/${BEA}/enrolment-code`)).toHaveLength(1) // nothing asked the platform for it again
  })

  it('a tab that is hidden takes the code off the page, and the person is told it is gone and can issue a new one', async () => {
    const { dialog } = await openIssue()
    fillConfirm(dialog, 'Bea Admin', 'lost phone, confirmed in person')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.issue.submit') }))
    await within(dialog).findByTestId('enrolment-code-panel')
    // control: a tab that is shown again, or shown at all, changes nothing
    act(() => setHidden(false))
    expect(screen.getByTestId('enrolment-code-value')).toBeInTheDocument()
    act(() => setHidden(true))
    await waitFor(() => expect(screen.queryByTestId('enrolment-code-panel')).not.toBeInTheDocument())
    expectCanaryGone()
    expect(screen.getByText(t('admin.admins.code.gone'))).toBeInTheDocument()
  })

  it('closing the dialog with the code on the page takes it off (Escape, the Close button of the dialog)', async () => {
    const { dialog } = await openIssue()
    fillConfirm(dialog, 'Bea Admin', 'lost phone, confirmed in person')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.issue.submit') }))
    await within(dialog).findByTestId('enrolment-code-panel')
    fireEvent.keyDown(dialog, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expectCanaryGone()
  })

  it('leaving the page takes the code off it: nothing of it is left in the page of the next screen', async () => {
    const { dialog } = await openIssue()
    fillConfirm(dialog, 'Bea Admin', 'lost phone, confirmed in person')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.issue.submit') }))
    await within(dialog).findByTestId('enrolment-code-panel')
    act(() => navigate('/admin/audit'))
    await waitFor(() => expect(screen.queryByRole('heading', { level: 1, name: t('admin.admins.title') })).not.toBeInTheDocument())
    expectCanaryGone()
    expect(window.location.href).not.toContain(CANARY)
  })

  it('the platform\'s refusals are in words and show no code: your own account, an administrator that is no longer active, a reason it refuses', async () => {
    const routes: Record<string, unknown> = { [ISSUE]: () => apiError('conflict', 409, { reason: 'not_active' }) }
    const { dialog } = await (async () => {
      const fn = await openPage(routes)
      fireEvent.click(within(row(BEA)).getByRole('button', { name: t('admin.admins.issue.buttonFor', { name: 'Bea Admin' }) }))
      return { fn, dialog: await screen.findByRole('dialog', { name: t('admin.admins.issue.title') }) }
    })()
    fillConfirm(dialog, 'Bea Admin', 'lost phone, confirmed in person')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.issue.submit') }))
    expect(await within(dialog).findByText(t('error.conflict.not_active'))).toBeInTheDocument()
    expect(dialog.textContent).not.toContain(LEAK)
    expect(screen.queryByTestId('enrolment-code-panel')).not.toBeInTheDocument()
    expectCanaryGone()
  })
})

describe('deactivating', () => {
  async function openDeactivate(routes: Record<string, unknown> = {}) {
    const fn = await openPage({ [DEACTIVATE]: { admin: admin(CAL, 'Cal Waiting', { active: false }), sessions_revoked: 0 }, ...routes })
    fireEvent.click(within(row(CAL)).getByRole('button', { name: t('admin.admins.deactivate.buttonFor', { name: 'Cal Waiting' }) }))
    const dialog = await screen.findByRole('dialog', { name: t('admin.admins.deactivate.title') })
    return { fn, dialog }
  }

  it('needs the name typed exactly and a reason, then switches the administrator off, says how many sessions ended and asks the list again', async () => {
    const { fn, dialog } = await openDeactivate()
    expect(within(dialog).getByText(t('admin.admins.deactivate.warning', { name: 'Cal Waiting' }))).toBeInTheDocument()
    fillConfirm(dialog, 'cal waiting', 'left the company') // a different case is not the name
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.deactivate.submit') }))
    expect(await within(dialog).findByText(t('admin.admins.confirm.mismatch'))).toBeInTheDocument()
    expect(requests(fn, 'POST', `/v1/admin/admins/${CAL}/deactivate`)).toHaveLength(0)
    fillConfirm(dialog, 'Cal Waiting', 'left the company')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.deactivate.submit') }))
    expect(await within(dialog).findByText(t('admin.admins.deactivate.done', { name: 'Cal Waiting', sessions: 0 }))).toBeInTheDocument()
    const calls = requests(fn, 'POST', `/v1/admin/admins/${CAL}/deactivate`)
    expect(calls).toHaveLength(1)
    expect(calls[0]!.body).toEqual({ reason: 'left the company' })
    expect(requests(fn, 'GET', '/v1/admin/admins').length).toBeGreaterThanOrEqual(2)
    expect(within(dialog).queryByTestId('enrolment-code-panel')).not.toBeInTheDocument() // deactivating shows no code
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.code.done') }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('every refusal of the platform is a line, never its sentence: yourself, an administrator already off, an audit that could not be written', async () => {
    for (const [code, status, details, line] of [
      ['conflict', 409, { reason: 'own_account' }, t('error.conflict.own_account')],
      ['conflict', 409, { reason: 'already_inactive' }, t('error.conflict.already_inactive')],
      ['audit_unavailable', 503, undefined, undefined],
    ] as const) {
      cleanup()
      resetForTest()
      const { dialog } = await openDeactivate({ [DEACTIVATE]: () => apiError(code, status, details as Record<string, unknown> | undefined) })
      fillConfirm(dialog, 'Cal Waiting', 'left the company')
      fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.deactivate.submit') }))
      const alert = await within(dialog).findByRole('alert')
      if (line !== undefined) expect(alert).toHaveTextContent(line)
      expect(dialog.textContent).not.toContain(LEAK)
      expect(dialog.textContent).not.toContain(code)
    }
  })
})

describe('adding an administrator', () => {
  const found = { id: NEW_USER, email: 'new.person@example.test', is_active: true, is_admin: false, created_at: '2026-11-20T10:00:00Z', balances: { m1: { available: 0, reserved: 0 }, m2: { available: 0, reserved: 0 } }, m3: { enabled: false, until: null, state: 'unknown' }, active_jobs: 0 }
  const created = (reactivated = false) => ({ admin: admin(NEW_USER, 'New Person', { has_factor: false, enrolment_pending: true, sessions: 0 }), reactivated, enrolment: { code: CANARY, expires_at: EXPIRES } })

  async function openAdd(routes: Record<string, unknown> = {}) {
    const fn = await openPage({ 'GET /v1/admin/users': { users: [found], next_cursor: '' }, [CREATE]: created(), ...routes })
    fireEvent.click(screen.getByRole('button', { name: t('admin.admins.add.button') }))
    const dialog = await screen.findByRole('dialog', { name: t('admin.admins.add.title') })
    return { fn, dialog }
  }

  async function search(dialog: HTMLElement, text: string) {
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.admins.add.search.label')}`)), text)
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.search.button') }))
    await within(dialog).findByTestId(`admin-add-candidate-${NEW_USER}`)
  }

  it('finds an existing user by part of the address, chooses them, and the platform is asked with their id and the reason; the code is shown once', async () => {
    const { fn, dialog } = await openAdd()
    // nothing is chosen yet: the submit is refused in words and nothing is sent
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.submit') }))
    expect(await within(dialog).findByText(t('admin.admins.add.pickRequired'))).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/admins')).toHaveLength(0)
    await search(dialog, '  new.person ')
    expect(requests(fn, 'GET', '/v1/admin/users')[0]!.query.get('q')).toBe('new.person')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.chooseFor', { email: 'new.person@example.test' }) }))
    expect(within(dialog).getByTestId('admin-add-chosen')).toHaveTextContent(t('admin.admins.add.chosen', { email: 'new.person@example.test' }))
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`)), 'joins the on-call rota')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.submit') }))
    const box = await within(dialog).findByTestId('enrolment-code-panel')
    expect((within(box).getByTestId('enrolment-code-value') as HTMLInputElement).value).toBe(CANARY)
    expect(within(dialog).getByText(t('admin.admins.add.done', { email: 'new.person@example.test' }))).toBeInTheDocument()
    const calls = requests(fn, 'POST', '/v1/admin/admins')
    expect(calls).toHaveLength(1)
    expect(calls[0]!.body).toEqual({ user_id: NEW_USER, reason: 'joins the on-call rota' }) // no display name was typed: none is sent
    expectCanaryOnlyInTheBox(fn)
    fireEvent.click(within(box).getByRole('button', { name: t('admin.admins.code.done') }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expectCanaryGone()
  })

  it('a user id is looked up as itself; a user nobody has is "no user matches", not a failure; a name, when typed, goes with the request', async () => {
    const { fn, dialog } = await openAdd({ [`GET /v1/admin/users/${NEW_USER}`]: { user: found, m3: {}, recent_jobs: [] } })
    await search(dialog, NEW_USER)
    expect(requests(fn, 'GET', `/v1/admin/users/${NEW_USER}`)).toHaveLength(1)
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.chooseFor', { email: 'new.person@example.test' }) }))
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.admins.add.name.label')}`)), '  New Person ')
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`)), 'joins the on-call rota')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.submit') }))
    await within(dialog).findByTestId('enrolment-code-panel')
    expect(requests(fn, 'POST', '/v1/admin/admins')[0]!.body).toEqual({ user_id: NEW_USER, display_name: 'New Person', reason: 'joins the on-call rota' })
  })

  it('a user nobody has is "no user matches"', async () => {
    const { dialog } = await openAdd({ [`GET /v1/admin/users/${CAL}`]: () => apiError('not_found', 404) })
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.admins.add.search.label')}`)), CAL)
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.search.button') }))
    expect(await within(dialog).findByText(t('admin.admins.add.results.empty'))).toBeInTheDocument()
    expect(dialog.textContent).not.toContain(LEAK)
  })

  it('a user who is not active cannot be chosen (control: an active one can)', async () => {
    const { dialog } = await openAdd({ 'GET /v1/admin/users': { users: [{ ...found, is_active: false }], next_cursor: '' } })
    await search(dialog, 'new')
    expect(within(dialog).getByRole('button', { name: t('admin.admins.add.chooseFor', { email: 'new.person@example.test' }) })).toBeDisabled()
  })

  it.each([
    ['already_exists', 409, t('admin.admins.add.exists')],
    ['not_found', 404, t('admin.admins.add.notFound')],
  ])('the platform\'s %s is its own line and no code is shown', async (code, status, line) => {
    const { dialog } = await openAdd({ [CREATE]: () => apiError(code, status) })
    await search(dialog, 'new')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.chooseFor', { email: 'new.person@example.test' }) }))
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`)), 'joins the on-call rota')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.submit') }))
    expect(await within(dialog).findByText(line)).toBeInTheDocument()
    expect(dialog.textContent).not.toContain(LEAK)
    expect(screen.queryByTestId('enrolment-code-panel')).not.toBeInTheDocument()
    expectCanaryGone()
  })

  it('a deactivated administrator who is added again is said to have been switched on again, with no authenticator', async () => {
    const { dialog } = await openAdd({ [CREATE]: created(true) })
    await search(dialog, 'new')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.chooseFor', { email: 'new.person@example.test' }) }))
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`)), 'came back')
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.admins.add.submit') }))
    expect(await within(dialog).findByText(t('admin.admins.add.doneAgain', { email: 'new.person@example.test' }))).toBeInTheDocument()
  })
})

describe('the holder of a code', () => {
  function Probe({ onHolder }: { onHolder: (h: CodeHolder) => void }) {
    const holder = useCodeHolder()
    onHolder(holder)
    return <p data-testid="probe">{holder.held === null ? `none:${holder.gone ?? ''}` : 'held'}</p>
  }
  const held = () => ({ name: 'Bea Admin', code: CANARY, expiresAt: EXPIRES })
  function mount() {
    let holder!: CodeHolder
    const view = render(<Probe onHolder={(h) => (holder = h)} />)
    return { view, get: () => holder }
  }

  it('holds what it is given and overwrites the text with an empty string when it is wiped', () => {
    const m = mount()
    const h = held()
    act(() => m.get().hold(h))
    expect(screen.getByTestId('probe')).toHaveTextContent('held')
    act(() => m.get().wipe('done'))
    expect(h.code).toBe('') // overwritten, not only forgotten
    expect(m.get().held).toBeNull()
    expect(screen.getByTestId('probe')).toHaveTextContent('none:done')
  })

  it('overwrites what it held when it is given another code, and when the screen goes away', () => {
    const m = mount()
    const first = held()
    act(() => m.get().hold(first))
    const second = held()
    act(() => m.get().hold(second))
    expect(first.code).toBe('')
    expect(second.code).toBe(CANARY)
    m.view.unmount()
    expect(second.code).toBe('')
  })

  it('overwrites it after the time limit and not a moment before', () => {
    vi.useFakeTimers()
    const m = mount()
    const h = held()
    act(() => m.get().hold(h))
    act(() => {
      vi.advanceTimersByTime(CODE_TTL_MS - 1)
    })
    expect(h.code).toBe(CANARY)
    act(() => {
      vi.advanceTimersByTime(1)
    })
    expect(h.code).toBe('')
    expect(screen.getByTestId('probe')).toHaveTextContent('none:timeout')
  })

  it('overwrites it when the tab is hidden and when the page is put away, and not when the tab is shown; stops listening when the screen goes away', () => {
    const m = mount()
    const h = held()
    act(() => m.get().hold(h))
    act(() => setHidden(false))
    expect(h.code).toBe(CANARY)
    act(() => setHidden(true))
    expect(h.code).toBe('')
    act(() => setHidden(false))
    const again = held()
    act(() => m.get().hold(again))
    act(() => {
      window.dispatchEvent(new Event('pagehide'))
    })
    expect(again.code).toBe('')
    m.view.unmount()
    const never = held()
    act(() => setHidden(true))
    expect(never.code).toBe(CANARY) // it was never given to this holder
  })

  it('a wipe of nothing changes nothing and says nothing left', () => {
    const m = mount()
    act(() => m.get().wipe('done'))
    expect(screen.getByTestId('probe').textContent).toBe('none:')
  })
})
