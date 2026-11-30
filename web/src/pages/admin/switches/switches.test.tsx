// The panic switch and the kill switches: the page (the four switches, who and when and why, each module's state in a sentence), engaging (a reason and the typed word PANIC) and releasing (a
// reason), the answers in words, the polling pace, the bar on every admin page, and the accessibility of both. The app is real (router, shell, session); the API is a fake.
import axe from 'axe-core'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { SwitchesView } from '../../../api/adminTypesSwitches.ts'
import { t } from '../../../copy/index.ts'
import { mockApi, renderApp, resetForTest, signInForTest } from '../../../test/helpers.tsx'
import { LEAK, apiError, openAdmin, requests, type Fetch } from '../modules/testkit.ts'
import { formatDateTime } from '../users/words.ts'
import { T0, killed, makeModule, makeSwitch, panicked, quiet } from './fixtures.ts'
import { FAST_POLL_MS, IDLE_POLL_MS, PANIC_WORD, anyEngaged, anyUnconverged, observedText, phaseOf, pollMs } from './words.ts'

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

const SWITCHES = 'GET /v1/admin/switches'
const ENGAGE = (name: string) => `POST /v1/admin/switches/${name}/engage`
const RELEASE = (name: string) => `POST /v1/admin/switches/${name}/release`
const asked = (fn: Fetch) => requests(fn, 'GET', '/v1/admin/switches').length

/** what the platform answers right now: a test changes it to play the platform moving */
let view: SwitchesView

async function openPage(initial: SwitchesView = quiet(), extra: Record<string, unknown> = {}): Promise<Fetch> {
  view = initial
  const { fn } = await openAdmin('/admin/switches', { [SWITCHES]: () => view, ...extra })
  await screen.findByRole('heading', { level: 1, name: t('admin.switches.title') })
  await screen.findByTestId('switch-panic')
  return fn
}

const dialog = () => screen.getByRole('dialog')
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const reasonBox = () => within(dialog()).getByRole('textbox', { name: new RegExp(`^${t('admin.modules.reason.label')}`) })
const wordBox = () => within(dialog()).getByRole('textbox', { name: new RegExp(`^${t('admin.switches.confirm.label', { word: PANIC_WORD })}`) })
const go = (key: 'engage.panic' | 'release.panic' | 'engage.kill' | 'release.kill', module = '') => fireEvent.click(within(dialog()).getByRole('button', { name: t(`admin.switches.go.${key}`, { module }) }))
const engagePanic = () => screen.getByRole('button', { name: t('admin.switches.engage.panic') })
const card = (m: string) => within(screen.getByTestId(`switch-module-${m}`))

describe('the page', () => {
  it('shows the four switches off, each module running, and one calm summary line, with one h1 and a heading for each part', async () => {
    await openPage()
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
    expect(screen.getByRole('status', { name: t('admin.switches.summary.region') })).toHaveTextContent(t('admin.switches.summary.clear'))
    const panic = within(screen.getByTestId('switch-panic'))
    expect(panic.getByRole('heading', { level: 2, name: t('admin.switches.panic.title') })).toBeInTheDocument()
    expect(panic.getByText(t('admin.switches.state.off'))).toBeInTheDocument()
    expect(panic.getByText(t('admin.switches.state.never'))).toBeInTheDocument()
    expect(panic.getByRole('button', { name: t('admin.switches.engage.panic') })).toBeEnabled()
    for (const m of ['m1', 'm2', 'm3'] as const) {
      expect(screen.getByTestId(`switch-module-line-${m}`)).toHaveTextContent(t('admin.switches.module.line.running', { module: t(`admin.modules.name.${m}`) }))
      expect(card(m).getByText(t('admin.switches.module.badge.running'))).toBeInTheDocument()
    }
    expect(screen.getByRole('button', { name: t('admin.switches.engage.kill', { module: 'Module 2' }) })).toBeEnabled()
    expect(document.body.textContent).not.toContain('accept_and_defer')
  })

  it('shows who, when and why of an engaged panic switch, offers only the release, and says every module is halted and confirmed', async () => {
    await openPage(panicked())
    expect(screen.getByRole('status', { name: t('admin.switches.summary.region') })).toHaveTextContent(t('admin.switches.summary.panic'))
    const panic = within(screen.getByTestId('switch-panic'))
    expect(panic.getByText(t('admin.switches.state.engaged'))).toBeInTheDocument()
    expect(panic.getByText(t('admin.switches.state.engagedBy', { name: 'Ada', time: formatDateTime(T0) }))).toBeInTheDocument()
    expect(panic.getByText(t('admin.switches.state.reason', { reason: 'module 2 is sending a wrong template' }))).toBeInTheDocument()
    expect(panic.getByRole('button', { name: t('admin.switches.release.panic') })).toBeInTheDocument()
    expect(panic.queryByRole('button', { name: t('admin.switches.engage.panic') })).not.toBeInTheDocument()
    for (const m of ['m1', 'm2', 'm3'] as const) {
      expect(screen.getByTestId(`switch-module-line-${m}`)).toHaveTextContent(t('admin.switches.module.line.halted', { module: t(`admin.modules.name.${m}`), observed: t('admin.switches.observed.accept_and_defer') }))
      expect(card(m).getByText(t('admin.switches.module.badge.halted'))).toBeInTheDocument()
    }
  })

  it('says "halting" while a module has not confirmed (and that it could not be read, when it could not), and "restoring" after a release', async () => {
    const v = panicked(false)
    v.modules[2] = makeModule('m3', { halted: true, desired: 'accept_and_defer', observed: null, converged: false, since: T0 })
    await openPage(v)
    expect(screen.getByTestId('switch-module-line-m2')).toHaveTextContent(t('admin.switches.module.line.halting', { module: t('admin.modules.name.m2'), observed: t('admin.switches.observed.serving') }))
    expect(screen.getByTestId('switch-module-line-m3')).toHaveTextContent(t('admin.switches.module.line.haltingUnread', { module: t('admin.modules.name.m3') }))
    expect(card('m2').getByText(t('admin.switches.module.badge.halting'))).toBeInTheDocument()
    // after a release the module is being put back
    const back = quiet()
    back.modules[0] = makeModule('m1', { desired: 'serving', observed: 'accept_and_defer', converged: false, since: T0 })
    view = back
    fireEvent.click(screen.getByRole('button', { name: t('admin.switches.refresh') }))
    await waitFor(() => expect(screen.getByTestId('switch-module-line-m1')).toHaveTextContent(t('admin.switches.module.line.restoring', { module: t('admin.modules.name.m1'), observed: t('admin.switches.observed.accept_and_defer') })))
    expect(card('m1').getByText(t('admin.switches.module.badge.restoring'))).toBeInTheDocument()
    expect(screen.getByRole('status', { name: t('admin.switches.summary.region') })).toHaveTextContent(t('admin.switches.summary.restoring', { modules: 'Module 1' }))
  })

  it('says a module the platform has no address for is not configured, and offers its kill switch all the same (it halts nothing)', async () => {
    const v = quiet()
    v.modules[1] = makeModule('m2', { configured: false })
    await openPage(v)
    expect(screen.getByTestId('switch-module-line-m2')).toHaveTextContent(t('admin.switches.module.line.notConfigured', { module: t('admin.modules.name.m2') }))
    expect(card('m2').getByText(t('admin.switches.module.badge.notConfigured'))).toBeInTheDocument()
  })

  it('shows a value of the module it has no words for as "another setting", never as the word', async () => {
    const v = panicked()
    v.modules[0] = makeModule('m1', { halted: true, desired: 'accept_and_defer', observed: 'brand_new_state', converged: true, since: T0 })
    await openPage(v)
    expect(screen.getByTestId('switch-module-line-m1')).toHaveTextContent(t('admin.switches.observed.other'))
    expect(document.body.textContent).not.toContain('brand_new_state')
  })

  it('shows a load failure in words with a way to try again, and no switch to throw', async () => {
    view = quiet()
    let fail = true
    await openAdmin('/admin/switches', { [SWITCHES]: () => (fail ? apiError('internal_error', 500) : view) })
    expect(await screen.findByText(t('error.internal_error'))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
    expect(screen.queryByRole('button', { name: t('admin.switches.engage.panic') })).not.toBeInTheDocument()
    fail = false
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByTestId('switch-panic')).toBeInTheDocument()
  })

  it('shows nothing of the area to a user who is not an admin, and asks for no switch', async () => {
    await signInForTest()
    const fn = mockApi({ 'GET /v1/me': { email: 'p@example.test', is_admin: false } })
    renderApp('/admin/switches')
    expect(await screen.findByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(requests(fn, 'GET', '/v1/admin/switches')).toHaveLength(0)
  })

  it('has its link in the admin navigation', async () => {
    await openPage()
    const nav = within(screen.getByRole('navigation', { name: t('admin.nav.label') }))
    expect(nav.getByRole('link', { name: t('admin.nav.switches') })).toHaveAttribute('href', '/admin/switches')
  })
})

describe('engaging the panic switch', () => {
  /** the page, quiet, whose platform engages the panic switch when asked; the engage dialog is open */
  async function engage(): Promise<Fetch> {
    const fn = await openPage(quiet(), {
      [ENGAGE('panic')]: () => {
        view = panicked(false)
        return { switch: view.switches[0] }
      },
    })
    fireEvent.click(engagePanic())
    return fn
  }

  it('asks for a reason and the typed word, refuses each missing part where it is without sending anything, and refuses a word typed in lower case', async () => {
    const fn = await engage()
    expect(dialog()).toHaveAccessibleName(t('admin.switches.dialog.engage.panic'))
    go('engage.panic')
    expect(within(dialog()).getByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(within(dialog()).getByText(t('admin.switches.confirm.mismatch', { word: PANIC_WORD }))).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage')).toHaveLength(0)
    type(reasonBox(), 'a wrong template is going out')
    type(wordBox(), 'panic') // control: the word is exact
    go('engage.panic')
    expect(within(dialog()).getByText(t('admin.switches.confirm.mismatch', { word: PANIC_WORD }))).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage')).toHaveLength(0)
    type(wordBox(), 'PANIC ')
    type(reasonBox(), 'ab')
    go('engage.panic')
    expect(within(dialog()).getByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage')).toHaveLength(0)
  })

  it('sends the trimmed reason once, closes the dialog, shows what the platform now holds, and tells the person what is happening', async () => {
    const fn = await engage()
    type(reasonBox(), '  a wrong template is going out  ')
    type(wordBox(), PANIC_WORD)
    go('engage.panic')
    await waitFor(() => expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage')).toHaveLength(1))
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage')[0]?.body).toEqual({ reason: 'a wrong template is going out' })
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(await screen.findByText(t('admin.switches.done.engage.panic'))).toBeInTheDocument()
    const panic = within(screen.getByTestId('switch-panic'))
    expect(panic.getByText(t('admin.switches.state.engaged'))).toBeInTheDocument()
    expect(panic.getByRole('button', { name: t('admin.switches.release.panic') })).toBeInTheDocument()
    // the platform is read again at once: the modules are halting, not yet confirmed
    await waitFor(() => expect(screen.getByTestId('switch-module-line-m1')).toHaveTextContent(t('admin.switches.module.line.halting', { module: t('admin.modules.name.m1'), observed: t('admin.switches.observed.serving') })))
  })

  it('answers a switch somebody else already threw in words, keeps the dialog open and reads the switches again', async () => {
    const fn = await openPage(quiet(), { [ENGAGE('panic')]: () => apiError('conflict', 409, { reason: 'already_engaged' }) })
    const before = asked(fn)
    fireEvent.click(engagePanic())
    type(reasonBox(), 'a wrong template is going out')
    type(wordBox(), PANIC_WORD)
    go('engage.panic')
    expect(await within(dialog()).findByText(t('error.conflict.already_engaged'))).toBeInTheDocument()
    await waitFor(() => expect(asked(fn)).toBeGreaterThan(before))
    expect(document.body.textContent).not.toContain(LEAK)
    expect(document.body.textContent).not.toContain('already_engaged')
  })

  it('answers a record that could not be written in words: the switch did not change', async () => {
    await openPage(quiet(), { [ENGAGE('panic')]: () => apiError('audit_unavailable', 503) })
    fireEvent.click(engagePanic())
    type(reasonBox(), 'a wrong template is going out')
    type(wordBox(), PANIC_WORD)
    go('engage.panic')
    expect(await within(dialog()).findByText(t('error.audit_unavailable'))).toBeInTheDocument()
    expect(screen.getByTestId('switch-panic')).toHaveTextContent(t('admin.switches.state.off'))
  })

  it('shows the platform\'s refusal of a reason in the reason box', async () => {
    await openPage(quiet(), { [ENGAGE('panic')]: () => apiError('reason_required', 400) })
    fireEvent.click(engagePanic())
    type(reasonBox(), 'a wrong template is going out')
    type(wordBox(), PANIC_WORD)
    go('engage.panic')
    expect(await within(dialog()).findByText(t('error.reason_required'))).toBeInTheDocument()
  })

  it('does not post twice when the button is pressed twice', async () => {
    const fn = await engage()
    type(reasonBox(), 'a wrong template is going out')
    type(wordBox(), PANIC_WORD)
    const button = within(dialog()).getByRole('button', { name: t('admin.switches.go.engage.panic') })
    fireEvent.click(button)
    fireEvent.click(button)
    await waitFor(() => expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage').length).toBeGreaterThan(0))
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage')).toHaveLength(1)
  })

  it('Cancel closes the dialog and sends nothing', async () => {
    const fn = await engage()
    fireEvent.click(within(dialog()).getByRole('button', { name: t('common.cancel') }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage')).toHaveLength(0)
  })
})

describe('releasing', () => {
  it('asks for a reason and no typed word, and sends the release', async () => {
    const fn = await openPage(panicked(), {
      [RELEASE('panic')]: () => {
        view = quiet()
        return { switch: view.switches[0] }
      },
    })
    fireEvent.click(screen.getByRole('button', { name: t('admin.switches.release.panic') }))
    expect(dialog()).toHaveAccessibleName(t('admin.switches.dialog.release.panic'))
    expect(within(dialog()).queryByRole('textbox', { name: /Type/ })).not.toBeInTheDocument()
    go('release.panic')
    expect(within(dialog()).getByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/release')).toHaveLength(0)
    type(reasonBox(), 'the template is fixed')
    go('release.panic')
    await waitFor(() => expect(requests(fn, 'POST', '/v1/admin/switches/panic/release')).toHaveLength(1))
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/release')[0]?.body).toEqual({ reason: 'the template is fixed' })
    expect(await screen.findByText(t('admin.switches.done.release.panic'))).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('status', { name: t('admin.switches.summary.region') })).toHaveTextContent(t('admin.switches.summary.clear')))
  })

  it('answers a switch that is already off in words', async () => {
    await openPage(panicked(), { [RELEASE('panic')]: () => apiError('conflict', 409, { reason: 'not_engaged' }) })
    fireEvent.click(screen.getByRole('button', { name: t('admin.switches.release.panic') }))
    type(reasonBox(), 'the template is fixed')
    go('release.panic')
    expect(await within(dialog()).findByText(t('error.conflict.not_engaged'))).toBeInTheDocument()
  })
})

describe('a kill switch', () => {
  it('engages one module only, with the same reason and typed word, and the other modules stay running', async () => {
    const fn = await openPage(quiet(), {
      [ENGAGE('kill_m2')]: () => {
        view = killed('m2', false)
        return { switch: view.switches[2] }
      },
    })
    fireEvent.click(screen.getByRole('button', { name: t('admin.switches.engage.kill', { module: 'Module 2' }) }))
    expect(dialog()).toHaveAccessibleName(t('admin.switches.dialog.engage.kill', { module: 'Module 2' }))
    go('engage.kill', 'Module 2')
    expect(within(dialog()).getByText(t('admin.switches.confirm.mismatch', { word: PANIC_WORD }))).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/switches/kill_m2/engage')).toHaveLength(0)
    type(reasonBox(), 'module 2 sends a bad batch')
    type(wordBox(), PANIC_WORD)
    go('engage.kill', 'Module 2')
    await waitFor(() => expect(requests(fn, 'POST', '/v1/admin/switches/kill_m2/engage')).toHaveLength(1))
    expect(requests(fn, 'POST', '/v1/admin/switches/panic/engage')).toHaveLength(0) // the panic switch was not touched
    expect(await screen.findByText(t('admin.switches.done.engage.kill', { module: 'Module 2' }))).toBeInTheDocument()
    expect(card('m2').getByText(t('admin.switches.state.engaged'))).toBeInTheDocument()
    expect(card('m1').getByText(t('admin.switches.state.off'))).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('status', { name: t('admin.switches.summary.region') })).toHaveTextContent(t('admin.switches.summary.kill', { modules: 'Module 2' })))
    expect(card('m1').getByText(t('admin.switches.module.badge.running'))).toBeInTheDocument() // control: module 1 is untouched
  })

  it('releases a kill switch with a reason alone', async () => {
    const fn = await openPage(killed('m3'), {
      [RELEASE('kill_m3')]: () => {
        view = quiet()
        return { switch: view.switches[3] }
      },
    })
    fireEvent.click(screen.getByRole('button', { name: t('admin.switches.release.kill', { module: 'Module 3' }) }))
    type(reasonBox(), 'the batch is removed')
    go('release.kill', 'Module 3')
    await waitFor(() => expect(requests(fn, 'POST', '/v1/admin/switches/kill_m3/release')).toHaveLength(1))
    expect(await screen.findByText(t('admin.switches.done.release.kill', { module: 'Module 3' }))).toBeInTheDocument()
  })

  it('shows the kill switch of a module that the panic also halts as separate from the panic', async () => {
    const v = panicked()
    await openPage(v)
    expect(card('m1').getByText(t('admin.switches.state.off'))).toBeInTheDocument() // its own switch is off although the module is halted
    expect(card('m1').getByText(t('admin.switches.module.badge.halted'))).toBeInTheDocument()
  })
})

describe('the polling pace', () => {
  it('is 5 seconds while anything is engaged or a module has not caught up, and 30 otherwise', () => {
    expect(FAST_POLL_MS).toBe(5_000)
    expect(IDLE_POLL_MS).toBe(30_000)
    expect(pollMs(panicked())).toBe(FAST_POLL_MS)
    expect(pollMs(killed('m1'))).toBe(FAST_POLL_MS)
    const restoring = quiet()
    restoring.modules[0] = makeModule('m1', { converged: false, desired: 'serving' })
    expect(anyEngaged(restoring)).toBe(false)
    expect(anyUnconverged(restoring)).toBe(true)
    expect(pollMs(restoring)).toBe(FAST_POLL_MS)
    expect(pollMs(quiet())).toBe(IDLE_POLL_MS) // control
    expect(pollMs(undefined)).toBe(IDLE_POLL_MS)
    // a module the platform has no address for is converged by definition and never keeps the pace fast
    const none = quiet()
    none.modules[0] = makeModule('m1', { configured: false, converged: false })
    expect(anyUnconverged(none)).toBe(false)
  })

  it('asks again every 5 seconds while a switch is engaged, and not before', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const fn = await openPage(panicked())
    const first = requests(fn, 'GET', '/v1/admin/switches').length // the page and the bar
    await act(async () => {
      await vi.advanceTimersByTimeAsync(FAST_POLL_MS - 2_000)
    })
    expect(asked(fn)).toBe(first) // control: nothing before the interval
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3_000)
    })
    await waitFor(() => expect(asked(fn)).toBeGreaterThan(first))
  })

  it('does not ask again at 5 seconds when nothing is engaged, only at 30', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const fn = await openPage(quiet())
    const first = asked(fn)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(FAST_POLL_MS + 1_000)
    })
    expect(asked(fn)).toBe(first)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(IDLE_POLL_MS)
    })
    await waitFor(() => expect(asked(fn)).toBeGreaterThan(first))
  })

  it('shows a change another administrator made at the next poll, and keeps what it shows when a poll fails', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const fn = await openPage(panicked())
    let failing = false
    view = panicked()
    // the same fake, now failing once
    const original = (globalThis.fetch as unknown as Fetch).getMockImplementation()
    ;(globalThis.fetch as unknown as Fetch).mockImplementation(async (input, init) => {
      if (failing && String(input).includes('/v1/admin/switches')) return apiError('internal_error', 500)
      return original!(input, init)
    })
    failing = true
    const before = asked(fn)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(FAST_POLL_MS + 500)
    })
    expect(asked(fn)).toBeGreaterThan(before) // the poll did run (and failed)
    expect(screen.getByTestId('switch-panic')).toHaveTextContent(t('admin.switches.state.engaged')) // a failed poll leaves the page as it was
    failing = false
    view = quiet()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(FAST_POLL_MS + 500)
    })
    await waitFor(() => expect(screen.getByTestId('switch-panic')).toHaveTextContent(t('admin.switches.state.off')))
  })
})

describe('the bar on every admin page', () => {
  const STUCK = { 'GET /v1/admin/ops/stuck-jobs': { items: [], next_cursor: '', threshold_minutes: 30 } }
  async function openElsewhere(initial: SwitchesView | null, status = 200): Promise<Fetch> {
    view = initial ?? quiet()
    const { fn } = await openAdmin('/admin/modules?section=stuck', { [SWITCHES]: () => (initial === null ? apiError('internal_error', status) : view), ...STUCK })
    await screen.findByRole('heading', { level: 2, name: t('admin.modules.stuck.title') })
    return fn
  }

  it('shows the panic switch on a page that is not the switches page, in words, with who and since when and a way to the page', async () => {
    await openElsewhere(panicked())
    const bar = await screen.findByTestId('switches-bar')
    expect(bar).toHaveTextContent(t('admin.switches.bar.panic.title'))
    expect(bar).toHaveTextContent(t('admin.switches.bar.panic.body'))
    expect(bar).toHaveTextContent(t('admin.switches.bar.by', { name: 'Ada' }))
    expect(bar).toHaveTextContent(t('admin.switches.bar.since', { time: formatDateTime(T0) }))
    expect(within(bar).getByRole('link', { name: t('admin.switches.bar.open') })).toHaveAttribute('href', '/admin/switches')
    expect(bar).toHaveAttribute('data-tone', 'engaged')
    expect(document.body.textContent).not.toContain('panic_switch')
  })

  it('names the module of a kill switch and no other', async () => {
    await openElsewhere(killed('m2'))
    const bar = await screen.findByTestId('switches-bar')
    expect(bar).toHaveTextContent(t('admin.switches.bar.kill.body', { modules: 'Module 2' }))
    expect(bar).not.toHaveTextContent('Module 1')
    expect(bar).not.toHaveTextContent(t('admin.switches.bar.panic.title'))
  })

  it('names two kill switches together', async () => {
    const v = killed('m1')
    v.switches[3] = makeSwitch('kill_m3', { engaged: true, reason: 'x', changed_by_name: 'Ada', changed_at: T0 })
    await openElsewhere(v)
    expect(await screen.findByTestId('switches-bar')).toHaveTextContent(t('admin.switches.bar.kill.body', { modules: 'Module 1 and Module 3' }))
  })

  it('says, more quietly, that a module is still being put back after a release', async () => {
    const v = quiet()
    v.modules[1] = makeModule('m2', { converged: false, desired: 'serving', observed: 'accept_and_defer' })
    await openElsewhere(v)
    const bar = await screen.findByTestId('switches-bar')
    expect(bar).toHaveAttribute('data-tone', 'restoring')
    expect(bar).toHaveTextContent(t('admin.switches.bar.restoring.body', { modules: 'Module 2' }))
  })

  it('shows nothing when nothing is engaged, and nothing when the switches cannot be read (a wrong bar is worse than none)', async () => {
    await openElsewhere(quiet())
    await waitFor(() => expect(screen.getByTestId('switches-bar-region')).toBeInTheDocument())
    expect(screen.queryByTestId('switches-bar')).not.toBeInTheDocument()
    resetForTest()
    await openElsewhere(null, 500)
    expect(screen.queryByTestId('switches-bar')).not.toBeInTheDocument()
    expect(screen.queryByText(t('error.internal_error'))).not.toBeInTheDocument()
  })

  it('has its own region, apart from the break-glass bar, that a screen reader hears once when it appears', async () => {
    await openElsewhere(panicked())
    const region = await screen.findByTestId('switches-bar-region')
    expect(region).toHaveAttribute('aria-live', 'polite')
    expect(region).not.toBe(screen.getByTestId('breakglass-banner-region'))
  })

  it('shows at once on the switches page what the page has just changed, with no wait for the bar\'s own poll', async () => {
    await openPage(quiet(), {
      [ENGAGE('panic')]: () => {
        view = panicked(false)
        return { switch: view.switches[0] }
      },
    })
    expect(screen.queryByTestId('switches-bar')).not.toBeInTheDocument()
    fireEvent.click(engagePanic())
    type(reasonBox(), 'a wrong template is going out')
    type(wordBox(), PANIC_WORD)
    go('engage.panic')
    expect(await screen.findByTestId('switches-bar')).toHaveTextContent(t('admin.switches.bar.panic.title'))
  })
})

describe('the look of a switch that is engaged (a word and a colour, never a colour alone)', () => {
  const summary = () => screen.getByRole('status', { name: t('admin.switches.summary.region') })

  it('quiet: the summary is the valid family, no card has the invalid edge, and the buttons that throw a switch are danger pills', async () => {
    await openPage()
    expect(summary()).toHaveAttribute('data-tone', 'valid')
    expect(screen.getByTestId('switch-panic')).toHaveAttribute('data-engaged', 'false')
    expect(engagePanic().className).toContain('border-status-invalid-dot')
    for (const m of ['m1', 'm2', 'm3'] as const) {
      expect(screen.getByTestId(`switch-module-${m}`)).toHaveAttribute('data-engaged', 'false')
      expect(screen.getByRole('button', { name: t('admin.switches.engage.kill', { module: `Module ${m.slice(1)}` }) }).className).toContain('border-status-invalid-dot')
    }
  })

  it('panic engaged: the summary and the panic card are the invalid family and say it in words, and the one button left releases it', async () => {
    await openPage(panicked())
    expect(summary()).toHaveAttribute('data-tone', 'invalid')
    expect(summary()).toHaveTextContent(t('admin.switches.summary.panic'))
    const card = screen.getByTestId('switch-panic')
    expect(card).toHaveAttribute('data-engaged', 'true')
    expect(card.className).toContain('border-status-invalid-dot')
    expect(within(card).getByText(t('admin.switches.state.engaged'))).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: t('admin.switches.release.panic') }).className).not.toContain('border-status-invalid-dot')
  })

  it('a kill switch engaged: its own card has the invalid edge and the others keep the hairline; a module still being put back is the risky family', async () => {
    await openPage(killed('m2'))
    expect(summary()).toHaveAttribute('data-tone', 'invalid')
    expect(screen.getByTestId('switch-module-m2')).toHaveAttribute('data-engaged', 'true')
    expect(screen.getByTestId('switch-module-m2').className).toContain('border-status-invalid-dot')
    expect(screen.getByTestId('switch-module-m1')).toHaveAttribute('data-engaged', 'false')
    expect(screen.getByTestId('switch-module-m1').className).not.toContain('border-status-invalid-dot')
    const back = quiet()
    back.modules[0] = makeModule('m1', { desired: 'serving', observed: 'accept_and_defer', converged: false, since: T0 })
    view = back
    fireEvent.click(screen.getByRole('button', { name: t('admin.switches.refresh') }))
    await waitFor(() => expect(summary()).toHaveAttribute('data-tone', 'risky'))
    expect(summary()).toHaveTextContent(t('admin.switches.summary.restoring', { modules: 'Module 1' }))
  })

  it('the confirm button of an ENGAGE is a danger pill (the panic switch and a kill switch alike) and the confirm of a release is graphite', async () => {
    await openPage(killed('m2'))
    fireEvent.click(engagePanic())
    expect(within(dialog()).getByRole('button', { name: t('admin.switches.go.engage.panic') }).className).toContain('border-status-invalid-dot')
    fireEvent.click(within(dialog()).getByRole('button', { name: t('common.cancel') }))
    fireEvent.click(screen.getByRole('button', { name: t('admin.switches.release.kill', { module: 'Module 2' }) }))
    const release = within(dialog()).getByRole('button', { name: t('admin.switches.go.release.kill', { module: 'Module 2' }) })
    expect(release.className).not.toContain('border-status-invalid-dot')
    expect(release.className).toContain('bg-primary')
  })
})

describe('words', () => {
  it('puts each module in one phase', () => {
    expect(phaseOf(makeModule('m1', { configured: false }))).toBe('notConfigured')
    expect(phaseOf(makeModule('m1', { halted: true, converged: true }))).toBe('halted')
    expect(phaseOf(makeModule('m1', { halted: true, converged: false }))).toBe('halting')
    expect(phaseOf(makeModule('m1', { halted: false, converged: false }))).toBe('restoring')
    expect(phaseOf(makeModule('m1'))).toBe('running')
  })

  it('reads a module value in words and an unknown or missing one as "another setting"', () => {
    expect(observedText('accept_and_defer')).toBe(t('admin.switches.observed.accept_and_defer'))
    expect(observedText('serving')).toBe(t('admin.switches.observed.serving'))
    expect(observedText('something_new')).toBe(t('admin.switches.observed.other'))
    expect(observedText(null)).toBe(t('admin.switches.observed.other'))
  })
})

describe('accessibility', () => {
  async function violations(): Promise<string[]> {
    const result = await axe.run(document.body, { rules: { 'color-contrast': { enabled: false } } })
    return result.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.html.slice(0, 160)).join(' | ')}`)
  }

  it('has no violation in the page, with a switch engaged and the bar showing, nor in either dialog', async () => {
    await openPage(killed('m2', false))
    await screen.findByTestId('switches-bar')
    expect(await violations()).toEqual([])
    fireEvent.click(engagePanic())
    expect(await violations()).toEqual([]) // the engage dialog with its typed word
    fireEvent.click(within(dialog()).getByRole('button', { name: t('common.cancel') }))
    fireEvent.click(screen.getByRole('button', { name: t('admin.switches.release.kill', { module: 'Module 2' }) }))
    expect(await violations()).toEqual([]) // the release dialog
  })

  it('paired control: the instrument sees a defect (a button with no name)', async () => {
    await openPage()
    const bad = document.createElement('button')
    document.body.appendChild(bad)
    expect((await violations()).some((v) => v.startsWith('button-name'))).toBe(true)
    bad.remove()
  })
})
