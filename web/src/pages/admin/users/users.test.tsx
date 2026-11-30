// The user list of the admin console: the table and its rows, the search, the paging, every state of the list, the invitation (success and every refusal, in words) and the module 3 sync list.
// A fake platform stands behind fetch. Every property has a paired control: the same test fails when the property is broken.
import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { t } from '../../../copy/index.ts'
import { jsonResponse, resetForTest } from '../../../test/helpers.tsx'
import { LEAK, adminError, bodyOf, openAdmin, requests, sleep, user, type Fetch } from './adminTestKit.tsx'
import { SEARCH_DEBOUNCE_MS } from './UsersPage.tsx'

const LIST = '/v1/admin/users'
const SYNC = '/v1/admin/m3/sync'

const page = (users: unknown[], next = '') => ({ users, next_cursor: next })

async function openList(routes: Record<string, unknown> = {}): Promise<Fetch> {
  return openAdmin('/admin/users', { 'GET /v1/admin/users': page([]), 'GET /v1/admin/m3/sync': page([]), ...routes }, t('admin.users.title'))
}

const lists = (fn: Fetch) => requests(fn, 'GET', LIST)
const syncs = (fn: Fetch) => requests(fn, 'GET', SYNC)
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const searchBox = () => screen.getByRole('searchbox', { name: new RegExp(`^${t('admin.users.search.label')}`) })

function expectNoServerText() {
  expect(document.body.textContent).not.toContain(LEAK)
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

describe('/admin', () => {
  it('leads to the users, and replaces its own history entry', async () => {
    const fn = await openAdmin('/admin', { 'GET /v1/admin/users': page([]), 'GET /v1/admin/m3/sync': page([]) }, t('admin.users.title'))
    expect(window.location.pathname).toBe('/admin/users')
    expect(lists(fn).length).toBeGreaterThanOrEqual(1)
  })

  it('shows nothing of the admin area to a person who is not an administrator, and asks the admin API for nothing', async () => {
    const { signInForTest, mockApi, renderApp, fakeClient, fakeGrant } = await import('../../../test/helpers.tsx')
    await signInForTest(fakeClient({ login: vi.fn(async () => fakeGrant({ aal: 'aal2' })) }))
    const fn = mockApi({ 'GET /v1/me': { email: 'person@example.test', is_admin: false }, 'GET /v1/admin/users': page([user('u-1')]) })
    renderApp('/admin/users')
    expect(await screen.findByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { level: 1, name: t('admin.users.title') })).not.toBeInTheDocument()
    expect(lists(fn)).toHaveLength(0)
  })
})

describe('the table', () => {
  it('shows each user: the address as a link to the user, the state in a word, both balances, module 3 and the active jobs, and a row to find by id', async () => {
    const ann = user('u-ann', { email: 'ann@example.test', m3: { enabled: true, until: '2027-01-15T12:00:00Z', state: 'active' }, active_jobs: 2 })
    const bob = user('u-bob', { email: 'bob@example.test', is_active: false, is_admin: true, balances: { m1: { available: 0, reserved: 0 }, m2: { available: 1234567, reserved: 5 } } })
    await openList({ 'GET /v1/admin/users': page([ann, bob]) })
    const row = await screen.findByTestId('admin-user-row-u-ann')
    expect(within(row).getByRole('link', { name: 'ann@example.test' })).toHaveAttribute('href', '/admin/users/u-ann')
    expect(within(row).getByText(t('admin.users.state.active'))).toBeInTheDocument()
    expect(within(row).getByText('1,200 available')).toBeInTheDocument()
    expect(within(row).getByText('300 reserved')).toBeInTheDocument()
    expect(row.textContent).toContain(t('admin.users.m3.enabled'))
    expect(row.querySelector('time')?.getAttribute('datetime')).toBe('2027-01-15T12:00:00Z')
    expect(within(row).getByText(t('admin.users.m3.lastSeen', { state: t('admin.users.m3word.active') }))).toBeInTheDocument()
    expect(within(row).getByText('2')).toBeInTheDocument()
    // the second user: disabled is a WORD (as well as a colour), an administrator is marked, a number reads with its separators
    const second = screen.getByTestId('admin-user-row-u-bob')
    expect(within(second).getByText(t('admin.users.state.disabled'))).toBeInTheDocument()
    expect(within(second).queryByText(t('admin.users.state.active'))).not.toBeInTheDocument() // control: the state words are not the same one
    expect(within(second).getByText(t('admin.users.adminMark'))).toBeInTheDocument()
    expect(within(row).queryByText(t('admin.users.adminMark'))).not.toBeInTheDocument()
    expect(within(second).getByText('1,234,567 available')).toBeInTheDocument()
    expect(within(second).getByText(t('admin.users.m3.notEnabled'))).toBeInTheDocument()
    expect(screen.queryByTestId('admin-user-row-u-zed')).not.toBeInTheDocument() // control: as many rows as users
    expectNoServerText()
  })

  it('has a caption, scoped column headers and a row header, and one h1', async () => {
    await openList({ 'GET /v1/admin/users': page([user('u-ann')]) })
    const table = await screen.findByRole('table', { name: t('admin.users.list.caption') })
    expect(within(table).getAllByRole('columnheader').map((h) => h.getAttribute('scope'))).toEqual(Array(6).fill('col'))
    expect(within(table).getByRole('rowheader', { name: 'u-ann@example.test' })).toBeInTheDocument()
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
  })

  it('says there are no users, and says no address matches when a search finds none (two different lines)', async () => {
    const fn = await openList()
    expect(await screen.findByText(t('admin.users.empty.title'))).toBeInTheDocument()
    type(searchBox(), 'zed')
    expect(await screen.findByText(t('admin.users.empty.search', { query: 'zed' }))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.users.empty.title'))).not.toBeInTheDocument()
    // the words appear as soon as the search is applied; the request for it leaves a moment later (under load the test used to look before it had)
    await waitFor(() => expect(lists(fn).at(-1)?.url.searchParams.get('q')).toBe('zed'))
  })

  it('says it could not load the list, with the reference, and tries again on request (never the server sentence)', async () => {
    let healthy = false
    await openList({ 'GET /v1/admin/users': () => (healthy ? page([user('u-ann')]) : adminError('internal_error', 500)) })
    expect(await screen.findByText(t('admin.users.loadError'))).toBeInTheDocument()
    expect(screen.getByText(t('error.internal_error'))).toBeInTheDocument()
    expect(screen.getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expectNoServerText()
    healthy = true
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    await screen.findByTestId('admin-user-row-u-ann')
    expect(screen.queryByText(t('admin.users.loadError'))).not.toBeInTheDocument()
  })
})

describe('the search', () => {
  it('waits for the person to stop typing: one request for "ann", none for "a" or "an", and no q at all before anything is typed', async () => {
    const fn = await openList({ 'GET /v1/admin/users': page([user('u-ann')]) })
    await screen.findByTestId('admin-user-row-u-ann')
    expect(lists(fn)[0]?.url.searchParams.has('q')).toBe(false) // control: an empty box asks for no search
    const before = lists(fn).length
    type(searchBox(), 'a')
    type(searchBox(), 'an')
    type(searchBox(), 'ann')
    await waitFor(() => expect(lists(fn).length).toBe(before + 1), { timeout: SEARCH_DEBOUNCE_MS * 4 })
    await sleep(SEARCH_DEBOUNCE_MS * 2)
    expect(lists(fn).slice(before).map((c) => c.url.searchParams.get('q'))).toEqual(['ann'])
  })

  it('goes back to the first page when the search changes', async () => {
    const fn = await openList({ 'GET /v1/admin/users': (url: URL) => (url.searchParams.get('cursor') === 'c2' ? page([user('u-two')]) : page([user('u-one')], 'c2')) })
    await screen.findByTestId('admin-user-row-u-one')
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-user-row-u-two')
    type(searchBox(), 'x')
    await waitFor(() => expect(lists(fn).at(-1)?.url.searchParams.get('q')).toBe('x'), { timeout: SEARCH_DEBOUNCE_MS * 4 })
    expect(lists(fn).at(-1)?.url.searchParams.has('cursor')).toBe(false)
  })
})

describe('the paging', () => {
  it('follows the cursor of the platform to the next page and back, and shows no paging when there is one page (an empty cursor is the end)', async () => {
    const fn = await openList({
      'GET /v1/admin/users': (url: URL) => {
        const c = url.searchParams.get('cursor')
        if (c === 'c2') return page([user('u-two')], 'c3')
        if (c === 'c3') return page([user('u-three')])
        return page([user('u-one')], 'c2')
      },
    })
    await screen.findByTestId('admin-user-row-u-one')
    expect(screen.getByRole('button', { name: t('common.pagination.previous') })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-user-row-u-two')
    expect(lists(fn).at(-1)?.url.searchParams.get('cursor')).toBe('c2')
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-user-row-u-three')
    expect(screen.getByRole('button', { name: t('common.pagination.next') })).toBeDisabled() // the end: an empty next_cursor
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.previous') }))
    await screen.findByTestId('admin-user-row-u-two')
    expect(screen.queryByTestId('admin-user-row-u-three')).not.toBeInTheDocument()
  })

  it('control: a list of one page has no paging buttons for the users', async () => {
    await openList({ 'GET /v1/admin/users': page([user('u-one')]) })
    await screen.findByTestId('admin-user-row-u-one')
    expect(screen.queryByRole('button', { name: t('common.pagination.next') })).not.toBeInTheDocument()
  })
})

describe('the invitation', () => {
  const invitePost = (fn: Fetch) => requests(fn, 'POST', LIST)
  const open = async (routes: Record<string, unknown> = {}) => {
    const fn = await openList(routes)
    const opener = screen.getByRole('button', { name: t('admin.users.invite.button') })
    opener.focus() // a click moves focus to the button in a browser; fireEvent does not
    fireEvent.click(opener)
    const dialog = await screen.findByRole('dialog', { name: t('admin.users.invite.title') })
    return { fn, dialog }
  }
  const fill = (dialog: HTMLElement, email: string, reason: string) => {
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.users.invite.email')}`)), email)
    type(within(dialog).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`)), reason)
  }
  const send = (dialog: HTMLElement) => fireEvent.click(within(dialog).getByRole('button', { name: t('admin.users.invite.submit') }))

  it('opens a dialog with an address and a reason, and sends them; the answer names the address and says an invitation was sent, and the list asks again', async () => {
    const { fn, dialog } = await open({ 'POST /v1/admin/users': [201, { user: user('u-new', { email: 'new@example.test' }) }] })
    const before = lists(fn).length
    fill(dialog, '  new@example.test ', 'a new colleague')
    send(dialog)
    expect(await within(dialog).findByText(t('admin.users.invite.done', { email: 'new@example.test' }))).toBeInTheDocument()
    expect(bodyOf(invitePost(fn)[0] as { init: RequestInit })).toEqual({ email: 'new@example.test', reason: 'a new colleague' })
    expect(within(dialog).getByRole('status')).toHaveTextContent('new@example.test')
    await waitFor(() => expect(lists(fn).length).toBeGreaterThan(before))
    // a second invitation needs the dialog again: the form is gone, and Close ends it
    expect(within(dialog).queryByRole('button', { name: t('admin.users.invite.submit') })).not.toBeInTheDocument()
    fireEvent.click(within(dialog).getByRole('button', { name: t('admin.users.invite.close') }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByRole('button', { name: t('admin.users.invite.button') })).toHaveFocus() // focus is back where it was
  })

  it('refuses an empty address and a reason that is too short or too long without sending anything, and says so by the field', async () => {
    const { fn, dialog } = await open({ 'POST /v1/admin/users': [201, { user: user('u-new') }] })
    send(dialog)
    expect(await within(dialog).findByText(t('admin.users.invite.emailRequired'))).toBeInTheDocument()
    expect(within(dialog).getByText(t('admin.users.reason.tooShort'))).toBeInTheDocument()
    fill(dialog, 'new@example.test', 'ab')
    send(dialog)
    expect(await within(dialog).findByText(t('admin.users.reason.tooShort'))).toBeInTheDocument()
    expect(within(dialog).queryByText(t('admin.users.invite.emailRequired'))).not.toBeInTheDocument()
    fill(dialog, 'new@example.test', 'x'.repeat(501))
    send(dialog)
    expect(await within(dialog).findByText(t('admin.users.reason.tooLong'))).toBeInTheDocument()
    expect(invitePost(fn)).toHaveLength(0)
    // control: 3 and 500 characters pass
    fill(dialog, 'new@example.test', 'x'.repeat(500))
    send(dialog)
    await waitFor(() => expect(invitePost(fn)).toHaveLength(1))
  })

  it('counts the characters of the reason as they are typed', async () => {
    const { dialog } = await open()
    const box = within(dialog).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`))
    expect(within(dialog).getByTestId('reason-count')).toHaveTextContent('0 of 500 characters')
    type(box, 'abcd')
    expect(within(dialog).getByTestId('reason-count')).toHaveTextContent('4 of 500 characters')
    type(box, '   ab   ') // the platform trims: the count is of what it will keep
    expect(within(dialog).getByTestId('reason-count')).toHaveTextContent('2 of 500 characters')
  })

  it('says the user already exists, and invitations that are not set up, each in its own words (and never the server sentence)', async () => {
    const answers = [adminError('already_exists', 409), adminError('invite_unavailable', 503), adminError('invite_unavailable', 503, { reason: 'login_created_account_not_saved' })]
    const { dialog } = await open({ 'POST /v1/admin/users': () => answers.shift() })
    fill(dialog, 'old@example.test', 'a reason')
    send(dialog)
    expect(await within(dialog).findByText(t('admin.users.invite.exists'))).toBeInTheDocument()
    send(dialog)
    expect(await within(dialog).findByText(t('error.invite_unavailable'))).toBeInTheDocument()
    expect(within(dialog).queryByText(t('admin.users.invite.exists'))).not.toBeInTheDocument() // the line of the last answer replaces the one before
    send(dialog)
    expect(await within(dialog).findByText(t('error.invite_unavailable.login_created_account_not_saved'))).toBeInTheDocument()
    expect(within(dialog).getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expectNoServerText()
    // the form stays: the address and the reason can be changed and sent again
    expect(within(dialog).getByRole('button', { name: t('admin.users.invite.submit') })).toBeInTheDocument()
  })

  it('puts the platform refusal of the address or of the reason by its own field', async () => {
    const answers = [adminError('validation_failed', 400, { field: 'email', why: 'invalid' }), adminError('reason_required', 400)]
    const { dialog } = await open({ 'POST /v1/admin/users': () => answers.shift() })
    fill(dialog, 'not an address', 'a reason')
    send(dialog)
    const email = within(dialog).getByLabelText(new RegExp(`^${t('admin.users.invite.email')}`))
    await waitFor(() => expect(email).toHaveAttribute('aria-invalid', 'true'))
    expect(within(dialog).getByText(t('error.validation_failed.invalid'))).toBeInTheDocument()
    send(dialog)
    const reason = within(dialog).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`))
    await waitFor(() => expect(reason).toHaveAttribute('aria-invalid', 'true'))
    expect(within(dialog).getByText(t('error.reason_required'))).toBeInTheDocument()
    // inline, not also as a second general alert
    expect(within(dialog).getAllByText(t('error.reason_required'))).toHaveLength(1)
  })

  it('cannot be sent twice: a second click while the first is out sends nothing, and the button says it is busy', async () => {
    let release: (r: Response) => void = () => {}
    const held = new Promise<Response>((resolve) => (release = resolve))
    const { fn, dialog } = await open({ 'POST /v1/admin/users': () => held })
    fill(dialog, 'new@example.test', 'a reason')
    const button = within(dialog).getByRole('button', { name: t('admin.users.invite.submit') })
    fireEvent.click(button)
    fireEvent.click(button)
    fireEvent.submit(button.closest('form') as HTMLFormElement)
    await waitFor(() => expect(button).toHaveAttribute('aria-busy', 'true'))
    expect(invitePost(fn)).toHaveLength(1)
    release(jsonResponse({ user: user('u-new', { email: 'new@example.test' }) }, 201))
    expect(await within(dialog).findByText(t('admin.users.invite.done', { email: 'new@example.test' }))).toBeInTheDocument()
    expect(invitePost(fn)).toHaveLength(1)
  })

  it('forgets what was typed when it is closed and opened again', async () => {
    const { dialog } = await open()
    fill(dialog, 'half@example.test', 'half a reason')
    fireEvent.click(within(dialog).getByRole('button', { name: t('common.cancel') }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: t('admin.users.invite.button') }))
    const again = await screen.findByRole('dialog', { name: t('admin.users.invite.title') })
    expect(within(again).getByLabelText(new RegExp(`^${t('admin.users.invite.email')}`))).toHaveValue('')
    expect(within(again).getByLabelText(new RegExp(`^${t('admin.users.reason.label')}`))).toHaveValue('')
  })
})

describe('module 3 sync', () => {
  const section = () => screen.getByRole('region', { name: t('admin.users.sync.title') })
  const row = (id: string, overrides: Record<string, unknown> = {}) => ({
    id,
    email: `${id}@example.test`,
    enabled: true,
    until: null,
    wanted: 'active',
    observed: 'unknown',
    converged: false,
    ...overrides,
  })

  it('asks for the users that are not in step, and shows wanted against seen in words, with a status for each', async () => {
    const fn = await openList({
      'GET /v1/admin/m3/sync': page([row('u-a', { wanted: 'suspended', observed: 'active', until: '2027-02-01T00:00:00Z' }), row('u-b', { converged: true, observed: 'active' })]),
    })
    const a = await screen.findByTestId('admin-m3sync-row-u-a')
    expect(syncs(fn)[0]?.url.searchParams.get('only')).toBe('diverged')
    expect(within(a).getByRole('link', { name: 'u-a@example.test' })).toHaveAttribute('href', '/admin/users/u-a')
    expect(within(a).getByText(t('admin.users.m3word.suspended'))).toBeInTheDocument()
    expect(within(a).getByText(t('admin.users.m3word.active'))).toBeInTheDocument()
    expect(within(a).getByText(t('admin.users.sync.notInStep'))).toBeInTheDocument()
    expect(within(a).getByText(t('admin.users.yes'))).toBeInTheDocument()
    expect(a.querySelector('time')?.getAttribute('datetime')).toBe('2027-02-01T00:00:00Z')
    const b = screen.getByTestId('admin-m3sync-row-u-b')
    expect(within(b).getByText(t('admin.users.sync.inStep'))).toBeInTheDocument()
    expect(within(b).getByText(t('admin.users.noEnd'))).toBeInTheDocument()
    expect(within(b).queryByText(t('admin.users.sync.notInStep'))).not.toBeInTheDocument()
  })

  it('shows every user when the box is cleared (no filter is sent), and says so when everybody is in step', async () => {
    const fn = await openList({ 'GET /v1/admin/m3/sync': (url: URL) => (url.searchParams.get('only') === 'diverged' ? page([]) : page([row('u-c', { converged: true })])) })
    expect(await within(section()).findByText(t('admin.users.sync.emptyDiverged'))).toBeInTheDocument()
    fireEvent.click(within(section()).getByRole('checkbox', { name: t('admin.users.sync.only') }))
    await screen.findByTestId('admin-m3sync-row-u-c')
    expect(syncs(fn).at(-1)?.url.searchParams.has('only')).toBe(false)
    expect(within(section()).queryByText(t('admin.users.sync.emptyDiverged'))).not.toBeInTheDocument()
  })

  it('says the list is empty when module 3 has been told about nobody (the other line)', async () => {
    await openList({ 'GET /v1/admin/m3/sync': page([]) })
    fireEvent.click(within(section()).getByRole('checkbox', { name: t('admin.users.sync.only') }))
    expect(await within(section()).findByText(t('admin.users.sync.empty'))).toBeInTheDocument()
  })

  it('pages with the cursor, and says it could not load, with a retry', async () => {
    let healthy = false
    const fn = await openList({
      'GET /v1/admin/m3/sync': (url: URL) => {
        if (!healthy) return adminError('internal_error', 500)
        return url.searchParams.get('cursor') === 's2' ? page([row('u-two')]) : page([row('u-one')], 's2')
      },
    })
    expect(await within(section()).findByText(t('admin.users.sync.loadError'))).toBeInTheDocument()
    healthy = true
    fireEvent.click(within(section()).getByRole('button', { name: t('common.retry') }))
    await screen.findByTestId('admin-m3sync-row-u-one')
    fireEvent.click(within(section()).getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByTestId('admin-m3sync-row-u-two')
    expect(syncs(fn).at(-1)?.url.searchParams.get('cursor')).toBe('s2')
    expect(screen.queryByTestId('admin-m3sync-row-u-one')).not.toBeInTheDocument()
  })
})
