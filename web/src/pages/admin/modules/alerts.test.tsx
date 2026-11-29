// The last panel of the health screen (Phase 8, chunks A4 and B2): what the platform knows of module 3's credential reveal (on, off and NOT KNOWN YET, which is never shown as off) and the button that sends
// a test alert through the real path. The platform answers `POST /v1/admin/alerts/test` after it wrote its audit row; delivery is asynchronous, so the screen says "handed on", never "arrived". A fake platform
// stands behind fetch. Every property has a paired control.
import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../../api/errors.ts'
import { errorText, t } from '../../../copy/index.ts'
import { resetForTest } from '../../../test/helpers.tsx'
import { makeHealth } from './fixtures.ts'
import { LEAK, apiError, openAdmin, requests, type Fetch } from './testkit.ts'

const HEALTH = 'GET /v1/admin/modules/health'
const TEST = 'POST /v1/admin/alerts/test'

beforeEach(() => {
  resetForTest()
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

async function openPanel(watch?: { state: string; since: string | null; last_probe?: string | null }, routes: Record<string, unknown> = {}): Promise<Fetch> {
  const health = makeHealth(watch === undefined ? {} : ({ break_glass: watch } as never))
  const { fn } = await openAdmin('/admin/modules', { [HEALTH]: health, 'GET /v1/admin/me': { admin: { id: 'a1', display_name: 'Ada' }, aal: 'aal2', break_glass: { state: 'off', since: null } }, ...routes })
  await screen.findByRole('heading', { level: 3, name: t('admin.modules.alerts.title') })
  return fn
}

const panel = () => within(screen.getByRole('heading', { level: 3, name: t('admin.modules.alerts.title') }).closest('section') as HTMLElement)
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const sendButton = () => panel().getByRole('button', { name: t('admin.modules.alerts.test.button') })

describe('the break-glass watch', () => {
  it('on: says so, with since and the last probe', async () => {
    await openPanel({ state: 'on', since: '2026-12-01T09:30:00Z', last_probe: '2026-12-01T10:00:00Z' })
    const watch = within(screen.getByTestId('admin-breakglass-watch'))
    expect(watch.getByText(t('admin.modules.alerts.breakglass.on'))).toBeInTheDocument()
    expect(watch.getByText(t('admin.modules.alerts.breakglass.onNote'))).toBeInTheDocument()
    expect(watch.getByText(/^Since /)).toBeInTheDocument()
    expect(watch.getByText(/^Last checked /)).toBeInTheDocument()
  })

  it('off: says so, in the calm word', async () => {
    await openPanel({ state: 'off', since: '2026-12-01T09:30:00Z' })
    const watch = within(screen.getByTestId('admin-breakglass-watch'))
    expect(watch.getByText(t('admin.modules.alerts.breakglass.off'))).toBeInTheDocument()
    expect(watch.queryByText(t('admin.modules.alerts.breakglass.on'))).not.toBeInTheDocument()
  })

  it('unknown is its own mark, with its own note, and is NEVER shown as off: not the word, not the note, not a "Since"', async () => {
    await openPanel({ state: 'unknown', since: null, last_probe: null })
    const watch = within(screen.getByTestId('admin-breakglass-watch'))
    expect(watch.getByText(t('admin.modules.alerts.breakglass.unknown'))).toBeInTheDocument()
    expect(watch.getByText(t('admin.modules.alerts.breakglass.unknownNote'))).toBeInTheDocument()
    expect(watch.queryByText(t('admin.modules.alerts.breakglass.off'))).not.toBeInTheDocument()
    expect(watch.queryByText(t('admin.modules.alerts.breakglass.offNote'))).not.toBeInTheDocument()
    expect(watch.queryByText(/^Since /)).not.toBeInTheDocument()
  })

  it.each([
    ['a platform that predates the watch (nothing said)', undefined],
    ['a word this app does not know', { state: 'maybe', since: null }],
  ])('%s is "not known", never "off"', async (_name, watch) => {
    await openPanel(watch)
    const w = within(screen.getByTestId('admin-breakglass-watch'))
    expect(w.getByText(t('admin.modules.alerts.breakglass.unknown'))).toBeInTheDocument()
    expect(w.queryByText(t('admin.modules.alerts.breakglass.off'))).not.toBeInTheDocument()
  })
})

describe('the test alert', () => {
  const fillReason = (reason: string) => type(panel().getByLabelText(t('admin.modules.alerts.test.reason.label'), { exact: false }), reason)

  it('with no reason sends an empty body, and says it was handed to the alert address (webhook) or only written to the log (log only), and that it is not proof of arrival', async () => {
    for (const [delivery, line] of [
      ['webhook', t('admin.modules.alerts.test.webhook')],
      ['log_only', t('admin.modules.alerts.test.logOnly')],
    ] as const) {
      cleanup()
      resetForTest()
      const fn = await openPanel({ state: 'off', since: null }, { [TEST]: { queued: true, delivery } })
      fireEvent.click(sendButton())
      expect(await panel().findByText(line)).toBeInTheDocument()
      const calls = requests(fn, 'POST', '/v1/admin/alerts/test')
      expect(calls).toHaveLength(1)
      expect(calls[0]!.body).toEqual({})
      expect(line).toMatch(/Look at the receiver|only written to the log/)
    }
  })

  it('a reason, when given, goes with the request (trimmed); a reason that is too short is refused in words and nothing is sent; an empty one is no reason', async () => {
    const fn = await openPanel({ state: 'off', since: null }, { [TEST]: { queued: true, delivery: 'webhook' } })
    fillReason('ab')
    fireEvent.click(sendButton())
    expect(await panel().findByText(t('admin.modules.alerts.test.reason.invalid'))).toBeInTheDocument()
    expect(requests(fn, 'POST', '/v1/admin/alerts/test')).toHaveLength(0)
    fillReason('  routine check of the pager  ')
    fireEvent.click(sendButton())
    await waitFor(() => expect(requests(fn, 'POST', '/v1/admin/alerts/test')).toHaveLength(1))
    expect(requests(fn, 'POST', '/v1/admin/alerts/test')[0]!.body).toEqual({ reason: 'routine check of the pager' })
    await panel().findByText(t('admin.modules.alerts.test.webhook'))
    expect(panel().queryByText(t('admin.modules.alerts.test.reason.invalid'))).not.toBeInTheDocument()
  })

  it('an alert the platform could not accept (queue full, shutting down) is said as "not accepted", not as sent', async () => {
    await openPanel({ state: 'off', since: null }, { [TEST]: { queued: false, delivery: 'webhook', reason: 'queue_full' } })
    fireEvent.click(sendButton())
    expect(await panel().findByText(t('admin.modules.alerts.test.notQueued'))).toBeInTheDocument()
    expect(panel().queryByText(t('admin.modules.alerts.test.webhook'))).not.toBeInTheDocument()
  })

  it('every refusal is a line of ours, never the sentence of the platform: the audit row could not be written, no alert engine, a reason refused', async () => {
    for (const [code, status, details] of [
      ['audit_unavailable', 503, undefined],
      ['module_unconfigured', 503, { module: 'alerts' }],
      ['reason_required', 400, undefined],
    ] as const) {
      cleanup()
      resetForTest()
      await openPanel({ state: 'off', since: null }, { [TEST]: () => apiError(code, status, details as Record<string, unknown> | undefined) })
      fireEvent.click(sendButton())
      const line = errorText(new ApiError({ status, code, details: details as Record<string, unknown> | undefined }))
      expect(await panel().findByText(line)).toBeInTheDocument()
      expect(document.body.textContent).not.toContain(LEAK)
      expect(panel().queryByText(t('admin.modules.alerts.test.webhook'))).not.toBeInTheDocument() // nothing was sent, and the screen does not say so
    }
  })

  it('the button is busy while the platform answers, and is not pressed twice', async () => {
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    const fn = await openPanel({ state: 'off', since: null }, {
      [TEST]: async () => {
        await held
        return { queued: true, delivery: 'webhook' }
      },
    })
    fireEvent.click(sendButton())
    fireEvent.click(panel().getByRole('button', { name: t('admin.modules.alerts.test.working') }))
    release()
    await panel().findByText(t('admin.modules.alerts.test.webhook'))
    expect(requests(fn, 'POST', '/v1/admin/alerts/test')).toHaveLength(1)
  })
})
