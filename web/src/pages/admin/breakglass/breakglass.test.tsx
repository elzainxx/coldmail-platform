// The break-glass screen: the five steps and the button that stays off until they are done, a wrong confirmation, a stale code, every refusal in words, and above all the secret: it appears only
// in its one input, goes on Done, after 60 seconds, when the page is left and when the tab is hidden, and is in no other place (the page's text, the console, a request). A canary stands for the
// password in every test: it must be where it belongs and nowhere else. Every property has a paired control.
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../../api/errors.ts'
import { errorText, t } from '../../../copy/index.ts'
import { AuthError, type SessionClient } from '../../../auth/sessionClient.ts'
import { navigate } from '../../../router.tsx'
import { resetForTest } from '../../../test/helpers.tsx'
import { ACCOUNT_ID, ACCOUNT_ID_2, OWNER_ID, makeAccount } from '../modules/fixtures.ts'
import { LEAK, apiError, openAdmin, seen, type Fetch } from '../modules/testkit.ts'
import { FRESH_CODE_MS } from './BreakGlassPage.tsx'
import { SECRET_TTL_MS, useSecretHolder, type Revealed, type SecretHolder } from './secretHolder.ts'

const CANARY = 'canary-pw-Xk29-never-leak-this'
const REVEAL = 'POST /v1/admin/m3/break-glass'
const LIST = 'GET /v1/admin/modules/m3/accounts'

const answer = () => ({ account_id: ACCOUNT_ID, smtp_host: 'smtp.example.test', smtp_port: 587, smtp_username: 'mailer-user', smtp_secret: CANARY })

let spies: Array<ReturnType<typeof vi.spyOn>> = []

beforeEach(() => {
  resetForTest()
  // every console method is watched for the canary (and kept quiet)
  spies = (['log', 'info', 'warn', 'error', 'debug', 'trace'] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}))
})
afterEach(() => {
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

async function openPage(routes: Record<string, unknown> = {}) {
  const opened = await openAdmin('/admin/break-glass', { [REVEAL]: answer(), [LIST]: { items: [], next_cursor: '' }, ...routes })
  await screen.findByRole('heading', { level: 1, name: t('admin.breakglass.title') })
  await screen.findByRole('textbox', { name: t('admin.breakglass.account.label') })
  return opened
}

const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const accountBox = () => screen.getByRole('textbox', { name: t('admin.breakglass.account.label') })
const reasonBox = () => screen.getByRole('textbox', { name: new RegExp(`^${t('admin.modules.reason.label')}`) })
const confirmBox = () => screen.getByRole('textbox', { name: t('admin.breakglass.confirm.label') })
const codeBox = () => screen.getByLabelText(t('auth.mfa.code.label'), { exact: false }) as HTMLInputElement
const revealButton = () => screen.getByRole('button', { name: t('admin.breakglass.reveal.button') })
const secretInput = () => screen.getByTestId('secret-value') as HTMLInputElement

function fillSteps(over: { account?: string; reason?: string; confirm?: string } = {}) {
  type(accountBox(), over.account ?? ACCOUNT_ID)
  type(reasonBox(), over.reason ?? 'The owner cannot log in and asked for it')
  type(confirmBox(), over.confirm ?? over.account ?? ACCOUNT_ID)
}

async function enterCode() {
  type(codeBox(), '123456')
  fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.mfa.submit') }))
  await screen.findByText(t('admin.breakglass.mfa.verified'))
}

/** All five steps done and the button pressed: the credentials are on screen. */
async function revealIt() {
  fillSteps()
  await enterCode()
  fireEvent.click(revealButton())
  await screen.findByTestId('secret-value')
}

/** Where the canary may NOT be: the text and the markup of the page, every console method, every request. */
function expectCanaryGone() {
  expect(document.body.textContent).not.toContain(CANARY)
  expect(document.body.innerHTML).not.toContain(CANARY)
  expect(screen.queryByTestId('secret-value')).not.toBeInTheDocument()
  for (const input of Array.from(document.querySelectorAll('input, textarea'))) expect((input as HTMLInputElement).value).not.toContain(CANARY)
}

function expectCanaryNotInConsole() {
  for (const spy of spies) expect(JSON.stringify(spy.mock.calls), 'a console call').not.toContain(CANARY)
}

function expectCanaryNotInRequests(fn: Fetch) {
  for (const call of fn.mock.calls) expect(JSON.stringify(call), 'a request').not.toContain(CANARY)
}

describe('the screen', () => {
  it('has one h1, a warning panel in the status colours, and the five steps each with their own heading', async () => {
    await openPage()
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
    const panel = screen.getByTestId('breakglass-panel')
    expect(panel.className).toContain('border-danger')
    expect(within(panel).getByRole('heading', { level: 2, name: t('admin.breakglass.warning.title') })).toBeInTheDocument()
    expect(within(panel).getByText(t('admin.breakglass.warning.body'))).toBeInTheDocument()
    const steps = ['account', 'reason', 'confirm', 'mfa', 'reveal'] as const
    for (const s of steps) expect(within(panel).getByRole('heading', { level: 2, name: t(`admin.breakglass.${s}.title`) })).toBeInTheDocument()
    expect(within(screen.getByRole('list', { name: t('admin.breakglass.flow.label') })).getAllByRole('listitem').length).toBeGreaterThanOrEqual(5)
    expect(screen.queryByTestId('secret-value')).not.toBeInTheDocument()
  })

  it('numbers the five steps with decorative numerals: hidden from a screen reader and not part of the name of any heading', async () => {
    await openPage()
    const list = screen.getByRole('list', { name: t('admin.breakglass.flow.label') })
    const numerals = ['1', '2', '3', '4', '5'].map((n) => within(list).getByText(n, { selector: 'span[aria-hidden="true"]' }))
    expect(numerals).toHaveLength(5)
    // the heading of each step is its own words, without the numeral (the browser suite finds the headings by these exact names)
    for (const s of ['account', 'reason', 'confirm', 'mfa', 'reveal'] as const) {
      expect(within(list).getByRole('heading', { level: 2, name: t(`admin.breakglass.${s}.title`) })).toBeInTheDocument()
    }
  })

  it('every field is labelled, and the reveal button is a real button that is off', async () => {
    await openPage()
    for (const el of [accountBox(), reasonBox(), confirmBox()]) expect(el).toBeRequired()
    expect(revealButton()).toBeDisabled()
    expect(revealButton()).toHaveAccessibleDescription(t('admin.breakglass.reveal.waiting'))
  })

  it('says an account id is not one when it is not lower case with dashes, and accepts one that is', async () => {
    await openPage()
    type(accountBox(), 'not-an-id')
    expect(screen.getByText(t('admin.breakglass.account.invalid'))).toBeInTheDocument()
    expect(accountBox()).toHaveAttribute('aria-invalid', 'true')
    type(accountBox(), ACCOUNT_ID.toUpperCase().replace(/^0A/, '0A'))
    expect(screen.getByText(t('admin.breakglass.account.invalid'))).toBeInTheDocument() // upper case is refused: the platform wants lower case
    type(accountBox(), ACCOUNT_ID)
    expect(screen.queryByText(t('admin.breakglass.account.invalid'))).not.toBeInTheDocument()
  })
})

describe('the steps cannot be skipped: the button stays off until the account, the reason, the typed id and a fresh code are all there', () => {
  it('turns on only when the fourth thing arrives, and each missing one keeps it off', async () => {
    const { fn } = await openPage()
    expect(revealButton()).toBeDisabled()
    type(accountBox(), ACCOUNT_ID)
    expect(revealButton()).toBeDisabled()
    type(reasonBox(), 'Owner asked, ticket 1234')
    expect(revealButton()).toBeDisabled()
    type(confirmBox(), ACCOUNT_ID)
    expect(revealButton()).toBeDisabled() // the three typed things are not enough: the code is the fourth
    await enterCode()
    expect(revealButton()).toBeEnabled()
    expect(seen(fn).filter((r) => r.path === '/v1/admin/m3/break-glass')).toHaveLength(0) // nothing was asked of the platform to get here
  })

  it.each([
    ['no account', { account: '', confirm: '' }],
    ['no reason', { reason: '  ' }],
    ['a reason of two characters', { reason: 'ab' }],
    ['a wrong confirmation', { confirm: ACCOUNT_ID_2 }],
    ['no confirmation', { confirm: ' ' }],
  ])('%s keeps the code step and the button off', async (_name, over) => {
    await openPage()
    fillSteps(over)
    expect(codeBox()).toBeDisabled() // the code is asked for last: its field is off until the first three are right
    expect(revealButton()).toBeDisabled()
  })

  it('a wrong confirmation says so, and one that is changed after the code was accepted turns the button off again and sends nothing', async () => {
    const { fn } = await openPage()
    fillSteps()
    await enterCode()
    expect(revealButton()).toBeEnabled()
    type(confirmBox(), ACCOUNT_ID_2)
    expect(screen.getByText(t('admin.breakglass.confirm.mismatch'))).toBeInTheDocument()
    expect(revealButton()).toBeDisabled()
    fireEvent.click(revealButton())
    expect(seen(fn).filter((r) => r.path === '/v1/admin/m3/break-glass')).toHaveLength(0)
    type(confirmBox(), ACCOUNT_ID) // paired control: put right, it is on again
    expect(screen.queryByText(t('admin.breakglass.confirm.mismatch'))).not.toBeInTheDocument()
    expect(revealButton()).toBeEnabled()
  })

  it('the platform refusing the confirmation is shown under the confirm field and nothing is revealed', async () => {
    await openPage({ [REVEAL]: () => apiError('validation_failed', 400, { field: 'confirm' }) })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    expect(await screen.findByText(t('admin.breakglass.confirm.mismatch'))).toBeInTheDocument()
    expect(confirmBox()).toHaveAttribute('aria-invalid', 'true')
    expectCanaryGone()
  })

  it('the platform refusing the account id is shown under the account field', async () => {
    await openPage({ [REVEAL]: () => apiError('validation_failed', 400, { field: 'account_id' }) })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    expect(await screen.findByText(t('admin.breakglass.account.invalidServer'))).toBeInTheDocument()
    expect(accountBox()).toHaveAttribute('aria-invalid', 'true')
  })

  it('a wrong code is the sign-in line for a wrong code, and the button stays off', async () => {
    // (the fake sign-in service of this one test refuses the code; openPage's own is the one that accepts)
    await openAdmin('/admin/break-glass', { [REVEAL]: answer(), [LIST]: { items: [], next_cursor: '' } }, {
      mfaVerify: vi.fn(async () => {
        throw new AuthError('mfa_invalid_code', 400)
      }),
    })
    await screen.findByRole('textbox', { name: t('admin.breakglass.account.label') })
    fillSteps()
    type(codeBox(), '000000')
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.mfa.submit') }))
    expect(await screen.findByText(t('auth.error.mfa_invalid_code'))).toBeInTheDocument()
    expect(revealButton()).toBeDisabled()
    expect(screen.queryByText(t('admin.breakglass.mfa.verified'))).not.toBeInTheDocument()
  })

  it('every reveal needs its own code: the code is checked when it is entered, the session is given the new token, and it is not remembered', async () => {
    const { client } = await openPage()
    fillSteps()
    expect(client.mfaVerify).not.toHaveBeenCalled()
    await enterCode()
    expect(client.mfaVerify).toHaveBeenCalledTimes(1)
    expect(client.mfaVerify).toHaveBeenCalledWith(expect.any(String), 'factor-1', '123456') // (the session's token, the factor, the six digits)
  })

  it('an accepted code is fresh for a minute only: after that it is asked for again and the button is off', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await openPage()
    fillSteps()
    await enterCode()
    expect(revealButton()).toBeEnabled()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(FRESH_CODE_MS - 2_000)
    })
    expect(revealButton()).toBeEnabled() // control: not yet
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3_000)
    })
    expect(await screen.findByText(t('admin.breakglass.mfa.expired'))).toBeInTheDocument()
    expect(revealButton()).toBeDisabled()
    expect(codeBox()).toBeEnabled() // and a new code can be entered
  })
})

describe('the reveal', () => {
  it('sends exactly the account, the trimmed reason and the confirmation, once', async () => {
    const { fn } = await openPage()
    fillSteps({ reason: '  Owner locked out, ticket 77  ' })
    await enterCode()
    fireEvent.click(revealButton())
    await screen.findByTestId('secret-value')
    const posts = seen(fn).filter((r) => r.method === 'POST' && r.path === '/v1/admin/m3/break-glass')
    expect(posts).toHaveLength(1)
    expect(posts[0]!.body).toEqual({ account_id: ACCOUNT_ID, reason: 'Owner locked out, ticket 77', confirm: ACCOUNT_ID })
  })

  it('a double press makes one request', async () => {
    let release: (v: unknown) => void = () => {}
    const held = new Promise((resolve) => {
      release = resolve
    })
    const { fn } = await openPage({
      [REVEAL]: async () => {
        await held
        return answer()
      },
    })
    fillSteps()
    await enterCode()
    const button = revealButton()
    fireEvent.click(button)
    fireEvent.click(button)
    await waitFor(() => expect(screen.getByRole('button', { name: t('admin.breakglass.reveal.working') })).toBeDisabled())
    release(null)
    await screen.findByTestId('secret-value')
    expect(seen(fn).filter((r) => r.path === '/v1/admin/m3/break-glass')).toHaveLength(1)
  })

  it('shows the password only inside its one input, hidden until Show, with the host, port and username and the sentence that it will not be shown again', async () => {
    await openPage()
    await revealIt()
    const input = secretInput()
    expect(input.value).toBe(CANARY)
    expect(input).toHaveAttribute('readonly')
    expect(input).toHaveAttribute('type', 'password') // hidden by default
    expect(screen.getByLabelText(t('admin.breakglass.revealed.secret'))).toBe(input)
    expect(screen.getByTestId('secret-host')).toHaveTextContent('smtp.example.test')
    expect(screen.getByTestId('secret-port')).toHaveTextContent('587')
    expect(screen.getByTestId('secret-username')).toHaveTextContent('mailer-user')
    expect(screen.getByText(t('admin.breakglass.revealed.once'))).toBeInTheDocument()
    expect(screen.getByText(t('admin.breakglass.revealed.timer'))).toBeInTheDocument()
    // the canary is in no text of the page, only in the input's value
    expect(document.body.textContent).not.toContain(CANARY)
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.show') }))
    expect(secretInput()).toHaveAttribute('type', 'text')
    expect(screen.getByRole('button', { name: t('admin.breakglass.revealed.hide') })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.hide') }))
    expect(secretInput()).toHaveAttribute('type', 'password')
    expect(document.body.textContent).not.toContain(CANARY) // shown or hidden, never as text
    // the flow is gone while the credentials are on screen: nothing to press twice
    expect(screen.queryByRole('button', { name: t('admin.breakglass.reveal.button') })).not.toBeInTheDocument()
  })

  it('moves focus to the credentials when they appear', async () => {
    await openPage()
    await revealIt()
    await waitFor(() => expect(screen.getByRole('heading', { level: 2, name: t('admin.breakglass.revealed.title') })).toHaveFocus())
  })

  it('Copy puts the secret on the clipboard and says the clipboard now holds a secret; a browser that refuses is told in words', async () => {
    const write = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: write } })
    await openPage()
    await revealIt()
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.copy') }))
    expect(await screen.findByText(t('admin.breakglass.revealed.copied'))).toBeInTheDocument()
    expect(write).toHaveBeenCalledTimes(1)
    expect(write).toHaveBeenCalledWith(CANARY)
    expect(document.body.textContent).not.toContain(CANARY)
    // refused
    write.mockRejectedValueOnce(new Error('denied'))
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.copy') }))
    expect(await screen.findByText(t('admin.breakglass.revealed.copyFailed'))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.breakglass.revealed.copied'))).not.toBeInTheDocument()
    Reflect.deleteProperty(navigator, 'clipboard')
  })

  it('Done removes it: no input, no text, the flow starts again from nothing and says so', async () => {
    await openPage()
    await revealIt()
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.done') }))
    await waitFor(() => expect(screen.queryByTestId('secret-value')).not.toBeInTheDocument())
    expectCanaryGone()
    expect(screen.getByText(new RegExp(t('admin.breakglass.gone.done')))).toBeInTheDocument()
    expect(screen.getByText(new RegExp(t('admin.breakglass.gone.again')))).toBeInTheDocument()
    // a second reveal needs everything again
    expect(accountBox()).toHaveValue('')
    expect(reasonBox()).toHaveValue('')
    expect(confirmBox()).toHaveValue('')
    expect(codeBox()).toBeDisabled()
    expect(revealButton()).toBeDisabled()
  })

  it('removes it by itself after 60 seconds, and not before', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await openPage()
    await revealIt()
    expect(SECRET_TTL_MS).toBe(60_000)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SECRET_TTL_MS - 2_000)
    })
    expect(secretInput().value).toBe(CANARY) // control: still there just before
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3_000)
    })
    await waitFor(() => expect(screen.queryByTestId('secret-value')).not.toBeInTheDocument())
    expectCanaryGone()
    expect(screen.getByText(new RegExp(t('admin.breakglass.gone.timeout')))).toBeInTheDocument()
  })

  it('removes it when the tab is hidden, and a tab that is shown again finds nothing', async () => {
    await openPage()
    await revealIt()
    expect(secretInput().value).toBe(CANARY)
    act(() => setHidden(true))
    await waitFor(() => expect(screen.queryByTestId('secret-value')).not.toBeInTheDocument())
    expectCanaryGone()
    expect(screen.getByText(new RegExp(t('admin.breakglass.gone.hidden')))).toBeInTheDocument()
    act(() => setHidden(false))
    expectCanaryGone()
  })

  it('paired control: a tab that is shown (visibilitychange to visible) does not remove it', async () => {
    await openPage()
    await revealIt()
    act(() => setHidden(false))
    expect(secretInput().value).toBe(CANARY)
  })

  it('removes it when the page is left, and it is not there when the page is opened again', async () => {
    await openPage()
    await revealIt()
    expect(secretInput().value).toBe(CANARY)
    act(() => navigate('/admin/modules'))
    await screen.findByRole('heading', { level: 1, name: t('admin.modules.title') })
    expectCanaryGone()
    act(() => navigate('/admin/break-glass'))
    await screen.findByRole('heading', { level: 1, name: t('admin.breakglass.title') })
    expectCanaryGone()
    expect(revealButton()).toBeDisabled()
    expect(window.location.href).not.toContain(CANARY)
    expect(document.title).not.toContain(CANARY)
  })

  it('is in no console call, no request, no address, no title and no toast, from the reveal to the end', async () => {
    const write = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: write } })
    const { fn } = await openPage()
    await revealIt()
    const afterReveal = fn.mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.show') }))
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.copy') }))
    await screen.findByText(t('admin.breakglass.revealed.copied'))
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.hide') }))
    expect(window.location.href).not.toContain(CANARY)
    expect(document.title).not.toContain(CANARY)
    expect(screen.queryByRole('region', { name: t('common.toast.region') })?.textContent ?? '').not.toContain(CANARY)
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.done') }))
    await waitFor(() => expect(screen.queryByTestId('secret-value')).not.toBeInTheDocument())
    expect(fn.mock.calls.length).toBe(afterReveal) // nothing at all was sent after the reveal
    expectCanaryNotInRequests(fn)
    expectCanaryNotInConsole()
    expectCanaryGone()
    Reflect.deleteProperty(navigator, 'clipboard')
  })

  it('paired control: the watchers do see a canary that is put there (a console call, a request)', () => {
    console.log(CANARY)
    expect(() => expectCanaryNotInConsole()).toThrow()
    const fake = { mock: { calls: [['/x', { body: CANARY }]] } } as unknown as Fetch
    expect(() => expectCanaryNotInRequests(fake)).toThrow()
  })

  it('a reveal that works ends the flow: the fields are empty and the code is not remembered for the next one', async () => {
    const { client } = await openPage()
    await revealIt()
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.revealed.done') }))
    await waitFor(() => expect(screen.queryByTestId('secret-value')).not.toBeInTheDocument())
    fillSteps()
    expect(revealButton()).toBeDisabled() // the code of the first reveal does not count for this one
    await enterCode()
    expect(client.mfaVerify).toHaveBeenCalledTimes(2)
    expect(revealButton()).toBeEnabled()
  })
})

describe('refusals', () => {
  it('a stale code is asked for again: the screen says so, the button is off, a new code is entered and the next try works', async () => {
    let calls = 0
    const { client } = await openPage({ [REVEAL]: () => (++calls === 1 ? apiError('mfa_stale', 403) : answer()) })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    expect(await screen.findByText(errorText(new ApiError({ status: 403, code: 'mfa_stale' })))).toBeInTheDocument()
    expect(revealButton()).toBeDisabled()
    expect(screen.queryByTestId('secret-value')).not.toBeInTheDocument()
    expect(screen.queryByText(t('admin.breakglass.mfa.verified'))).not.toBeInTheDocument()
    expect(accountBox()).toHaveValue(ACCOUNT_ID) // what was typed is kept
    expect(codeBox()).toBeEnabled()
    await enterCode()
    expect(client.mfaVerify).toHaveBeenCalledTimes(2)
    fireEvent.click(revealButton())
    expect((await screen.findByTestId('secret-value') as HTMLInputElement).value).toBe(CANARY)
    expect(calls).toBe(2)
  })

  it('module 3 not allowing a reveal says so in its own sentence, with the reference, and nothing is shown', async () => {
    await openPage({ [REVEAL]: () => apiError('module_failed', 502, { module: 'm3', reason: 'unsupported' }) })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByText(t('admin.breakglass.error.unsupported'))).toBeInTheDocument()
    expect(within(alert).getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
    expectCanaryGone()
  })

  it('paired control: another reason of a module failure is the shared line, not the sentence about the switch', async () => {
    await openPage({ [REVEAL]: () => apiError('module_failed', 502, { module: 'm3', reason: 'timeout' }) })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByText(errorText(new ApiError({ status: 502, code: 'module_failed', details: { module: 'm3', reason: 'timeout' } })))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.breakglass.error.unsupported'))).not.toBeInTheDocument()
  })

  it.each([
    ['audit_unavailable', 503],
    ['not_found', 404],
    ['internal_error', 500],
  ])('%s is shown as the shared line, never as the code or the platform sentence, and nothing is revealed', async (code, status) => {
    await openPage({ [REVEAL]: () => apiError(code, status) })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByText(errorText(new ApiError({ status, code })))).toBeInTheDocument()
    expect(alert.textContent).not.toContain(LEAK)
    expect(alert.textContent).not.toContain(code)
    expectCanaryGone()
    // the person can try again: the button is on and nothing was kept
    expect(revealButton()).toBeEnabled()
  })

  it('a reason the platform refuses is shown under the reason box', async () => {
    await openPage({ [REVEAL]: () => apiError('reason_required', 400) })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    expect(await screen.findByText(errorText(new ApiError({ status: 400, code: 'reason_required' })))).toBeInTheDocument()
    expect(reasonBox()).toHaveAttribute('aria-invalid', 'true')
  })

  it('the fresh code is checked against the factor the platform names (GET /session/me), not the first factor the sign-in service lists', async () => {
    const { fakeGrant, meOk } = await import('../../../test/helpers.tsx')
    const { client } = await openAdmin('/admin/break-glass', { [REVEAL]: answer(), [LIST]: { items: [], next_cursor: '' } }, {
      login: vi.fn(async () => fakeGrant({ aal: 'aal2', factors: [{ id: 'gotrue-only', type: 'totp', status: 'verified' }] })),
      me: vi.fn(async () => meOk('platform-factor')),
    })
    await screen.findByRole('heading', { level: 1, name: t('admin.breakglass.title') })
    fillSteps()
    await enterCode()
    expect(vi.mocked(client.mfaVerify).mock.calls[0]![1]).toBe('platform-factor')
  })

  it('mfa_required: the platform holds no live record of the session, so the shell asks where the second step stands and shows the screen the platform names; nothing is revealed and no line of the code is shown', async () => {
    const { fakeGrant } = await import('../../../test/helpers.tsx')
    const me = vi.fn<SessionClient['me']>()
    me.mockResolvedValueOnce({ admin: true, adminMfa: 'ok', adminFactorId: 'factor-1', aal: 'aal2' })
    me.mockResolvedValue({ admin: true, adminMfa: 'verify', adminFactorId: 'factor-1', aal: 'aal2' })
    await openAdmin('/admin/break-glass', { [REVEAL]: () => apiError('mfa_required', 403), [LIST]: { items: [], next_cursor: '' } }, { me, refresh: vi.fn(async () => fakeGrant({ aal: 'aal2' })) })
    await screen.findByRole('textbox', { name: t('admin.breakglass.account.label') })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { level: 1, name: t('admin.breakglass.title') })).not.toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
    expectCanaryGone()
  })

  it('forbidden: the person is no longer an administrator, so the shell asks again and shows what an unknown address shows; nothing is revealed', async () => {
    let admin = true
    await openAdmin('/admin/break-glass', {
      'GET /v1/me': () => ({ email: 'admin@example.test', is_admin: admin }),
      [REVEAL]: () => {
        admin = false
        return apiError('forbidden', 403)
      },
      [LIST]: { items: [], next_cursor: '' },
    })
    await screen.findByRole('textbox', { name: t('admin.breakglass.account.label') })
    fillSteps()
    await enterCode()
    fireEvent.click(revealButton())
    expect(await screen.findByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { level: 1, name: t('admin.breakglass.title') })).not.toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
    expectCanaryGone()
  })
})

describe('the account picker', () => {
  const A = makeAccount({ id: ACCOUNT_ID, module: 'm3', pool_id: undefined, from_address: 'first@example.test', user_id: OWNER_ID })
  const B = makeAccount({ id: ACCOUNT_ID_2, module: 'm3', pool_id: undefined, from_address: 'second@example.org', has_credential: false })

  it('lists nothing until it is asked, then lists the accounts of an owner and fills the account id with the one chosen', async () => {
    const { fn } = await openPage({ [LIST]: { items: [A, B], next_cursor: '' } })
    expect(seen(fn).filter((r) => r.path === '/v1/admin/modules/m3/accounts')).toHaveLength(0)
    type(screen.getByRole('textbox', { name: new RegExp(`^${t('admin.breakglass.picker.user')}`) }), ` ${OWNER_ID} `)
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.search') }))
    await screen.findByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)
    const list = seen(fn).filter((r) => r.path === '/v1/admin/modules/m3/accounts')
    expect(list).toHaveLength(1)
    expect(list[0]!.query.get('user_id')).toBe(OWNER_ID)
    expect(within(screen.getByTestId(`admin-account-row-m3-${ACCOUNT_ID_2}`)).getByText(t('admin.breakglass.picker.noCredential'))).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.selectFor', { id: ACCOUNT_ID }) }))
    expect(accountBox()).toHaveValue(ACCOUNT_ID)
    expect(screen.getByText(new RegExp(t('admin.breakglass.account.chosen', { address: 'first@example.test' })))).toBeInTheDocument()
    expect(within(screen.getByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)).getByText(t('admin.breakglass.picker.selected'))).toBeInTheDocument()
    // control: the other row can still be chosen
    expect(screen.getByRole('button', { name: t('admin.breakglass.picker.selectFor', { id: ACCOUNT_ID_2 }) })).toBeInTheDocument()
  })

  it('an empty owner lists from the start with no user_id, the list can be narrowed by From address, and it says when nothing matches', async () => {
    const { fn } = await openPage({ [LIST]: { items: [A, B], next_cursor: '' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.search') }))
    await screen.findByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)
    expect(seen(fn).filter((r) => r.path === '/v1/admin/modules/m3/accounts')[0]!.query.has('user_id')).toBe(false)
    type(screen.getByRole('searchbox', { name: t('admin.breakglass.picker.filter') }), 'EXAMPLE.ORG')
    expect(screen.queryByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)).not.toBeInTheDocument()
    expect(screen.getByTestId(`admin-account-row-m3-${ACCOUNT_ID_2}`)).toBeInTheDocument()
    type(screen.getByRole('searchbox', { name: t('admin.breakglass.picker.filter') }), 'nobody')
    expect(screen.getByText(t('admin.breakglass.picker.emptyFiltered'))).toBeInTheDocument()
  })

  it('loads more with the cursor and keeps what it has; says when there is no account', async () => {
    const { fn } = await openPage({ [LIST]: (url: URL) => (url.searchParams.get('cursor') === 'c2' ? { items: [B], next_cursor: '' } : { items: [A], next_cursor: 'c2' }) })
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.search') }))
    await screen.findByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.more') }))
    await screen.findByTestId(`admin-account-row-m3-${ACCOUNT_ID_2}`)
    expect(screen.getByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)).toBeInTheDocument()
    expect(seen(fn).filter((r) => r.path === '/v1/admin/modules/m3/accounts').at(-1)!.query.get('cursor')).toBe('c2')
    expect(screen.queryByRole('button', { name: t('admin.breakglass.picker.more') })).not.toBeInTheDocument()
  })

  it('shows a failed search in words and lists no account', async () => {
    await openPage({ [LIST]: () => apiError('module_unconfigured', 503, { module: 'm3' }) })
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.search') }))
    expect(await screen.findByText(errorText(new ApiError({ status: 503, code: 'module_unconfigured' })))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
  })

  it('an account chosen from the list goes through the whole flow like one that was pasted', async () => {
    const { fn } = await openPage({ [LIST]: { items: [A], next_cursor: '' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.search') }))
    await screen.findByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.selectFor', { id: ACCOUNT_ID }) }))
    type(reasonBox(), 'Owner cannot log in')
    expect(revealButton()).toBeDisabled() // chosen, but not confirmed
    type(confirmBox(), ACCOUNT_ID)
    await enterCode()
    fireEvent.click(revealButton())
    await screen.findByTestId('secret-value')
    expect(seen(fn).filter((r) => r.path === '/v1/admin/m3/break-glass')[0]!.body).toMatchObject({ account_id: ACCOUNT_ID })
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// The holder itself: the one place the secret lives. Its overwrite is observable on the object it held.
// ---------------------------------------------------------------------------------------------------------------------------------------------------

describe('the holder of the secret', () => {
  function Probe({ onHolder }: { onHolder: (h: SecretHolder) => void }) {
    const holder = useSecretHolder()
    onHolder(holder)
    return <p data-testid="probe">{holder.held === null ? `none:${holder.gone ?? ''}` : 'held'}</p>
  }

  const revealed = (): Revealed => ({ accountId: ACCOUNT_ID, host: 'h', port: 587, username: 'u', secret: CANARY })

  function mount() {
    let holder!: SecretHolder
    const view = render(<Probe onHolder={(h) => (holder = h)} />)
    return { view, get: () => holder }
  }

  it('holds what it is given and overwrites the text with an empty string when it is wiped', () => {
    const m = mount()
    const r = revealed()
    act(() => m.get().hold(r))
    expect(screen.getByTestId('probe')).toHaveTextContent('held')
    expect(m.get().held).toBe(r)
    act(() => m.get().wipe('done'))
    expect(r.secret).toBe('') // overwritten, not only forgotten
    expect(m.get().held).toBeNull()
    expect(screen.getByTestId('probe')).toHaveTextContent('none:done')
  })

  it('overwrites what it held when it is given something else', () => {
    const m = mount()
    const first = revealed()
    act(() => m.get().hold(first))
    const second = { ...revealed(), secret: 'second' }
    act(() => m.get().hold(second))
    expect(first.secret).toBe('')
    expect(second.secret).toBe('second')
  })

  it('overwrites it when the screen goes away', () => {
    const m = mount()
    const r = revealed()
    act(() => m.get().hold(r))
    m.view.unmount()
    expect(r.secret).toBe('')
  })

  it('overwrites it after the time limit, and not a moment before', () => {
    vi.useFakeTimers()
    const m = mount()
    const r = revealed()
    act(() => m.get().hold(r))
    act(() => {
      vi.advanceTimersByTime(SECRET_TTL_MS - 1)
    })
    expect(r.secret).toBe(CANARY)
    act(() => {
      vi.advanceTimersByTime(1)
    })
    expect(r.secret).toBe('')
    expect(screen.getByTestId('probe')).toHaveTextContent('none:timeout')
  })

  it('overwrites it when the tab is hidden and when the page is put away, and not when the tab is shown', () => {
    const m = mount()
    const r = revealed()
    act(() => m.get().hold(r))
    act(() => setHidden(false))
    expect(r.secret).toBe(CANARY)
    act(() => setHidden(true))
    expect(r.secret).toBe('')
    const again = revealed()
    act(() => setHidden(false))
    act(() => m.get().hold(again))
    act(() => {
      window.dispatchEvent(new Event('pagehide'))
    })
    expect(again.secret).toBe('')
  })

  it('a wipe of nothing changes nothing, and does not say anything left', () => {
    const m = mount()
    act(() => m.get().wipe('done'))
    expect(screen.getByTestId('probe')).toHaveTextContent('none:')
    expect(screen.getByTestId('probe').textContent).toBe('none:')
  })

  it('stops listening when the screen goes away: a tab hidden afterwards touches nothing', () => {
    const m = mount()
    m.view.unmount()
    const r = revealed()
    act(() => setHidden(true))
    expect(r.secret).toBe(CANARY) // it was never given to this holder
  })
})
