// The settings section: the table of dials, the search, the markers, the typed editors, the reason, the value read back, the ordering refusal, a dial whose value is never shown, and module 1
// (which has none). The app is real; the API is a fake.
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ConfigDial } from '../../../api/adminTypesModules.ts'
import { ApiError } from '../../../api/errors.ts'
import { errorText, t } from '../../../copy/index.ts'
import { resetForTest } from '../../../test/helpers.tsx'
import { makeDial } from './fixtures.ts'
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

const CONFIG_M2 = 'GET /v1/admin/modules/m2/config'
const CONFIG_M3 = 'GET /v1/admin/modules/m3/config'
const PUT_M2 = (key: string) => `PUT /v1/admin/modules/m2/config/${key}`

const DIALS: ConfigDial[] = [
  makeDial({ key: 'daily_limit_default', value: 700, default_value: 500, description: 'Default daily limit of an account' }),
  makeDial({ key: 'dispatch_tick_interval_ms', value: 1000, default_value: 1000, description: 'Milliseconds between dispatcher passes' }),
  makeDial({ key: 'send_delay_min_sec', value: 3, default_value: 3, description: 'Shortest wait between sends' }),
  makeDial({ key: 'alerts_enabled', value: true, default_value: true, value_type: 'boolean', description: 'Raise alerts' }),
  makeDial({ key: 'daily_reset_timezone', value: 'UTC', default_value: 'UTC', value_type: 'string', description: 'Zone of the daily reset' }),
  makeDial({ key: 'variation_preheader_templates', value: ['a'], default_value: [], value_type: 'array<string>', description: 'Preheader texts' }),
  makeDial({ key: 'variation_zero_width_rate', value: 0.25, default_value: 0.25, value_type: 'number', description: 'Share of zero width variation' }),
  makeDial({ key: 'alert_webhook_url', value: '[set]', default_value: '[unset]', value_type: 'string', description: 'Where alerts are posted', hidden: true }),
  makeDial({ key: 'brain_singleton_acquire_timeout_sec', value: 30, default_value: 30, description: 'Wait for the singleton lock' }),
  makeDial({ key: 'from_dns_cache_ttl_sec', value: 600, default_value: 600, description: 'Cache time of the From domain check' }),
]

async function openDials(list: unknown = { items: DIALS, next_cursor: '' }, extra: Record<string, unknown> = {}): Promise<Fetch> {
  const { fn } = await openAdmin('/admin/modules?section=dials', { [CONFIG_M2]: list, ...extra })
  await screen.findByRole('heading', { level: 2, name: t('admin.modules.dials.title') })
  await screen.findByTestId('admin-config-row-daily_limit_default')
  return fn
}

const row = (key: string) => within(screen.getByTestId(`admin-config-row-${key}`))
const editButton = (key: string) => screen.getByRole('button', { name: t('admin.modules.dials.edit.for', { key }) })
const dialog = () => screen.getByRole('dialog')
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const reasonBox = () => within(dialog()).getByRole('textbox', { name: new RegExp(`^${t('admin.modules.reason.label')}`) })
const save = () => fireEvent.click(within(dialog()).getByRole('button', { name: t('admin.modules.dials.save') }))
const newValue = () => within(dialog()).getByLabelText(new RegExp(`^${t('admin.modules.dials.editor.label')}`))

function openEditor(key: string) {
  fireEvent.click(editButton(key))
  expect(dialog()).toHaveAccessibleName(t('admin.modules.dials.dialog.title', { key }))
}

describe('the table', () => {
  it('shows each dial with its value, default, type and description, and marks the ones changed from their default', async () => {
    await openDials()
    const changed = row('daily_limit_default')
    expect(changed.getByText('700')).toBeInTheDocument()
    expect(changed.getByText('500')).toBeInTheDocument()
    expect(changed.getByText('integer')).toBeInTheDocument()
    expect(changed.getByText('Default daily limit of an account')).toBeInTheDocument()
    expect(changed.getByText(t('admin.modules.dials.changed'))).toBeInTheDocument()
    // paired control: a dial at its default is not marked
    expect(row('dispatch_tick_interval_ms').queryByText(t('admin.modules.dials.changed'))).not.toBeInTheDocument()
    // a list as JSON, a text as itself, a fraction as a number
    expect(row('variation_preheader_templates').getByText('["a"]')).toBeInTheDocument()
    expect(row('daily_reset_timezone').getAllByText('UTC')).toHaveLength(2)
    expect(row('variation_zero_width_rate').getAllByText('0.25')).toHaveLength(2)
    expect(screen.getByRole('table', { name: t('admin.modules.dials.caption', { module: 'Module 2' }) })).toBeInTheDocument()
    expect(screen.getByText(t('admin.modules.dials.count', { shown: 10, total: 10 }))).toBeInTheDocument()
  })

  it('marks the dials a module reads only when it starts: the singleton ones of both modules and the From DNS ones of module 3 only', async () => {
    await openDials(undefined, { [CONFIG_M3]: { items: DIALS, next_cursor: '' } })
    expect(row('brain_singleton_acquire_timeout_sec').getByText(t('admin.modules.dials.restart'))).toBeInTheDocument()
    expect(row('from_dns_cache_ttl_sec').queryByText(t('admin.modules.dials.restart'))).not.toBeInTheDocument() // module 2: not a restart dial
    expect(row('daily_limit_default').queryByText(t('admin.modules.dials.restart'))).not.toBeInTheDocument()
    type(screen.getByRole('combobox', { name: t('admin.modules.dials.module.label') }), 'm3')
    await waitFor(() => expect(row('from_dns_cache_ttl_sec').getByText(t('admin.modules.dials.restart'))).toBeInTheDocument())
    expect(row('brain_singleton_acquire_timeout_sec').getByText(t('admin.modules.dials.restart'))).toBeInTheDocument()
  })

  it('searches by name or description, and can show only the dials changed from their default', async () => {
    await openDials()
    const search = screen.getByRole('searchbox', { name: new RegExp(`^${t('admin.modules.dials.search.label')}`) })
    type(search, 'DELAY')
    expect(screen.getByTestId('admin-config-row-send_delay_min_sec')).toBeInTheDocument()
    expect(screen.queryByTestId('admin-config-row-daily_limit_default')).not.toBeInTheDocument()
    expect(screen.getByText(t('admin.modules.dials.count', { shown: 1, total: 10 }))).toBeInTheDocument()
    type(search, 'preheader texts') // a word of the description
    expect(screen.getByTestId('admin-config-row-variation_preheader_templates')).toBeInTheDocument()
    expect(screen.queryByTestId('admin-config-row-send_delay_min_sec')).not.toBeInTheDocument()
    type(search, 'no such setting')
    expect(screen.getByText(t('admin.modules.dials.empty'))).toBeInTheDocument()
    type(search, '')
    fireEvent.click(screen.getByRole('checkbox', { name: t('admin.modules.dials.changedOnly') }))
    expect(screen.getByTestId('admin-config-row-daily_limit_default')).toBeInTheDocument()
    expect(screen.getByTestId('admin-config-row-variation_preheader_templates')).toBeInTheDocument()
    expect(screen.getByTestId('admin-config-row-alert_webhook_url')).toBeInTheDocument() // [set] against [unset] is a change
    expect(screen.queryByTestId('admin-config-row-send_delay_min_sec')).not.toBeInTheDocument()
  })

  it('shows a dial whose name says it holds a credential as [set] or [unset], marked as hidden, in the table', async () => {
    await openDials()
    const r = row('alert_webhook_url')
    expect(r.getByText('[set]')).toBeInTheDocument()
    expect(r.getByText('[unset]')).toBeInTheDocument()
    expect(r.getByText(t('admin.modules.dials.hidden'))).toBeInTheDocument()
    // paired control: an ordinary dial is not marked hidden
    expect(row('daily_limit_default').queryByText(t('admin.modules.dials.hidden'))).not.toBeInTheDocument()
  })

  it('shows a failed load in words, and a module with no operator key as the shared line', async () => {
    await openAdmin('/admin/modules?section=dials', { [CONFIG_M2]: () => apiError('module_unconfigured', 503, { module: 'm2' }) })
    expect(await screen.findByText(errorText(new ApiError({ status: 503, code: 'module_unconfigured' })))).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(LEAK)
  })
})

describe('module 1', () => {
  it('has no settings to list: it says so, asks the platform once for its note, and has no table and no edit', async () => {
    const fn = await openDials(undefined, { 'GET /v1/admin/modules/m1/config': { items: [], editable: false, note: 'the platform note' } })
    type(screen.getByRole('combobox', { name: t('admin.modules.dials.module.label') }), 'm1')
    expect(await screen.findByTestId('admin-config-m1-note')).toHaveTextContent(t('admin.modules.dials.m1.note'))
    expect(requests(fn, 'GET', '/v1/admin/modules/m1/config')).toHaveLength(1)
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Edit/ })).not.toBeInTheDocument()
    expect(requests(fn, 'PUT', '/v1/admin/modules/m1/config/x')).toHaveLength(0)
  })

  it('the three modules can be switched between, and module 3 is asked its own list', async () => {
    const fn = await openDials(undefined, { [CONFIG_M3]: { items: [makeDial({ key: 'only_in_three' })], next_cursor: '' } })
    type(screen.getByRole('combobox', { name: t('admin.modules.dials.module.label') }), 'm3')
    await screen.findByTestId('admin-config-row-only_in_three')
    expect(screen.queryByTestId('admin-config-row-daily_limit_default')).not.toBeInTheDocument()
    expect(requests(fn, 'GET', '/v1/admin/modules/m3/config')).toHaveLength(1)
  })
})

describe('editing a dial', () => {
  it('opens a dialog that names the dial, its type, its current value and its default, and asks for a reason', async () => {
    await openDials()
    openEditor('daily_limit_default')
    const d = dialog()
    expect(within(d).getByText('Default daily limit of an account')).toBeInTheDocument()
    expect(within(d).getByText(t('admin.modules.dials.dialog.type', { type: 'integer' }))).toBeInTheDocument()
    expect(within(d).getByText(t('admin.modules.dials.dialog.current', { value: '700' }))).toBeInTheDocument()
    expect(within(d).getByText(t('admin.modules.dials.dialog.default', { value: '500' }))).toBeInTheDocument()
    expect(newValue()).toHaveValue(700)
    expect(newValue()).toHaveAttribute('type', 'number')
    expect(reasonBox()).toBeInTheDocument()
  })

  it('an integer is sent as a JSON number with the reason, and the value the module reports back is what is shown', async () => {
    const fn = await openDials(undefined, { [PUT_M2('daily_limit_default')]: { config: makeDial({ value: 650, default_value: 500 }) } })
    openEditor('daily_limit_default')
    type(newValue(), '700')
    type(reasonBox(), '  raising the cap for the launch  ')
    save()
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    const puts = requests(fn, 'PUT', '/v1/admin/modules/m2/config/daily_limit_default')
    expect(puts).toHaveLength(1)
    expect(puts[0]!.body).toEqual({ value: 700, reason: 'raising the cap for the launch' })
    expect(typeof puts[0]!.body!['value']).toBe('number')
    // what the module read back (650) is on screen, in the note and in the row, and the typed 700 is not
    expect(await screen.findByText(t('admin.modules.dials.saved', { module: 'Module 2', key: 'daily_limit_default' }))).toBeInTheDocument()
    const note = screen.getByRole('status', { name: t('admin.modules.result.region') })
    expect(within(note).getByText('650')).toBeInTheDocument()
    expect(within(note).queryByText('700')).not.toBeInTheDocument()
    expect(row('daily_limit_default').getByText('650')).toBeInTheDocument()
    expect(row('daily_limit_default').queryByText('700')).not.toBeInTheDocument()
  })

  it('a boolean is a switch, and sends true or false', async () => {
    const fn = await openDials(undefined, { [PUT_M2('alerts_enabled')]: { config: makeDial({ key: 'alerts_enabled', value_type: 'boolean', value: false, default_value: true }) } })
    openEditor('alerts_enabled')
    const sw = within(dialog()).getByRole('checkbox', { name: t('admin.modules.dials.editor.boolean') })
    expect(sw).toBeChecked()
    fireEvent.click(sw)
    expect(sw).not.toBeChecked()
    type(reasonBox(), 'quiet for the maintenance')
    save()
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/alerts_enabled')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/alerts_enabled')[0]!.body).toEqual({ value: false, reason: 'quiet for the maintenance' })
    expect(await screen.findByText(t('admin.modules.dials.saved', { module: 'Module 2', key: 'alerts_enabled' }))).toBeInTheDocument()
    expect(within(screen.getByRole('status', { name: t('admin.modules.result.region') })).getByText('false')).toBeInTheDocument()
  })

  it('a number may have a fraction; an integer may not, and nothing is sent', async () => {
    const fn = await openDials(undefined, { [PUT_M2('variation_zero_width_rate')]: { config: makeDial({ key: 'variation_zero_width_rate', value_type: 'number', value: 0.5 }) } })
    openEditor('variation_zero_width_rate')
    type(newValue(), '0.5')
    type(reasonBox(), 'raise the variation')
    save()
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/variation_zero_width_rate')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/variation_zero_width_rate')[0]!.body!['value']).toBe(0.5)

    await screen.findByText(t('admin.modules.dials.saved', { module: 'Module 2', key: 'variation_zero_width_rate' }))
    openEditor('daily_limit_default')
    type(newValue(), '1.5')
    type(reasonBox(), 'a fraction is not allowed')
    save()
    expect(await within(dialog()).findByText(t('admin.modules.dials.editor.needInteger'))).toBeInTheDocument()
    expect(newValue()).toHaveAttribute('aria-invalid', 'true')
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/daily_limit_default')).toHaveLength(0)
  })

  it('a string is sent as text, and an empty one as the empty text', async () => {
    const fn = await openDials(undefined, { [PUT_M2('daily_reset_timezone')]: { config: makeDial({ key: 'daily_reset_timezone', value_type: 'string', value: '' }) } })
    openEditor('daily_reset_timezone')
    expect(newValue()).toHaveAttribute('type', 'text')
    expect(newValue()).toHaveValue('UTC')
    type(newValue(), '')
    type(reasonBox(), 'clear the zone')
    save()
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/daily_reset_timezone')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/daily_reset_timezone')[0]!.body!['value']).toBe('')
    await screen.findByText(t('admin.modules.dials.saved', { module: 'Module 2', key: 'daily_reset_timezone' }))
    expect(within(screen.getByRole('status', { name: t('admin.modules.result.region') })).getByText(t('admin.modules.dials.value.empty'))).toBeInTheDocument() // the read back, an empty text, in words
  })

  it('a list is a JSON box: it is parsed and checked before anything is sent, and each refusal says what is wrong', async () => {
    const fn = await openDials(undefined, { [PUT_M2('variation_preheader_templates')]: { config: makeDial({ key: 'variation_preheader_templates', value_type: 'array<string>', value: ['x', 'y'] }) } })
    openEditor('variation_preheader_templates')
    const box = newValue()
    expect(box.tagName).toBe('TEXTAREA')
    expect(box).toHaveValue('[\n  "a"\n]')
    type(reasonBox(), 'new preheader texts')
    type(box, '["x", "y"')
    save()
    expect(await within(dialog()).findByText(t('admin.modules.dials.editor.invalidJson'))).toBeInTheDocument()
    type(box, '{"x": 1}')
    save()
    expect(await within(dialog()).findByText(t('admin.modules.dials.editor.needArray'))).toBeInTheDocument()
    type(box, '["x", 2]')
    save()
    expect(await within(dialog()).findByText(t('admin.modules.dials.editor.needStrings'))).toBeInTheDocument()
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/variation_preheader_templates')).toHaveLength(0)
    type(box, '["x", "y"]')
    save()
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/variation_preheader_templates')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/variation_preheader_templates')[0]!.body!['value']).toEqual(['x', 'y'])
    await screen.findByText(t('admin.modules.dials.saved', { module: 'Module 2', key: 'variation_preheader_templates' }))
    expect(within(screen.getByRole('status', { name: t('admin.modules.result.region') })).getByText('["x","y"]')).toBeInTheDocument()
  })

  it('refuses a missing or short reason before any request, with the reason box marked', async () => {
    const fn = await openDials()
    openEditor('daily_limit_default')
    type(newValue(), '710')
    save()
    expect(await within(dialog()).findByText(t('admin.modules.reason.tooShort'))).toBeInTheDocument()
    expect(reasonBox()).toHaveAttribute('aria-invalid', 'true')
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/daily_limit_default')).toHaveLength(0)
  })

  it('an ordering rule between two settings is refused with its own sentence naming the setting, and nothing changes on screen', async () => {
    await openDials(undefined, { [PUT_M2('send_delay_min_sec')]: () => apiError('validation_failed', 400, { field: 'send_delay_min_sec', why: 'ordering' }) })
    openEditor('send_delay_min_sec')
    type(newValue(), '99')
    type(reasonBox(), 'longer delay between sends')
    save()
    expect(await within(dialog()).findByText(t('admin.modules.dials.ordering', { key: 'send_delay_min_sec' }))).toBeInTheDocument()
    expect(within(dialog()).queryByText(errorText(new ApiError({ status: 400, code: 'validation_failed', details: { field: 'send_delay_min_sec', why: 'ordering' } })))).not.toBeInTheDocument() // the shared line is replaced by the one that names the setting
    expect(document.body.textContent).not.toContain(LEAK)
    expect(row('send_delay_min_sec').queryByText('99')).not.toBeInTheDocument()
  })

  it('another refusal of the value is shown with the word for what is wrong (out of range)', async () => {
    await openDials(undefined, { [PUT_M2('daily_limit_default')]: () => apiError('validation_failed', 400, { field: 'value', why: 'out_of_range' }) })
    openEditor('daily_limit_default')
    type(newValue(), '99999999')
    type(reasonBox(), 'way too many')
    save()
    expect(await within(dialog()).findByText(errorText(new ApiError({ status: 400, code: 'validation_failed', details: { field: 'value', why: 'out_of_range' } })))).toBeInTheDocument()
    expect(within(dialog()).queryByText(t('admin.modules.dials.ordering', { key: 'daily_limit_default' }))).not.toBeInTheDocument()
  })

  it('a module that could not do it is shown as the shared line with a note to look before trying again', async () => {
    await openDials(undefined, { [PUT_M2('daily_limit_default')]: () => apiError('module_failed', 502, { module: 'm2', reason: 'failed' }) })
    openEditor('daily_limit_default')
    type(reasonBox(), 'try to change it')
    save()
    expect(await within(dialog()).findByText(errorText(new ApiError({ status: 502, code: 'module_failed', details: { module: 'm2', reason: 'failed' } })))).toBeInTheDocument()
    expect(within(dialog()).getByText(t('admin.modules.dials.unverifiedHint'))).toBeInTheDocument()
    expect(within(dialog()).getByText('Reference req_00000000000000000000000000000001')).toBeInTheDocument()
    expect(row('daily_limit_default').getByText('700')).toBeInTheDocument() // the row is not changed by a refusal
  })

  it('a dial read only at start says the change takes effect after a restart', async () => {
    await openDials(undefined, { [PUT_M2('brain_singleton_acquire_timeout_sec')]: { config: makeDial({ key: 'brain_singleton_acquire_timeout_sec', value: 45 }) } })
    openEditor('brain_singleton_acquire_timeout_sec')
    type(newValue(), '45')
    type(reasonBox(), 'wait longer for the lock')
    save()
    expect(await screen.findByText(t('admin.modules.dials.restartNote'))).toBeInTheDocument()
  })

  it('paired control: an ordinary dial says nothing about a restart', async () => {
    await openDials(undefined, { [PUT_M2('daily_limit_default')]: { config: makeDial({ value: 710 }) } })
    openEditor('daily_limit_default')
    type(newValue(), '710')
    type(reasonBox(), 'a small raise')
    save()
    await screen.findByText(t('admin.modules.dials.saved', { module: 'Module 2', key: 'daily_limit_default' }))
    expect(screen.queryByText(t('admin.modules.dials.restartNote'))).not.toBeInTheDocument()
  })

  it('a double press of Save makes one request', async () => {
    let release: (v: unknown) => void = () => {}
    const held = new Promise((resolve) => {
      release = resolve
    })
    const fn = await openDials(undefined, {
      [PUT_M2('daily_limit_default')]: async () => {
        await held
        return { config: makeDial({ value: 710 }) }
      },
    })
    openEditor('daily_limit_default')
    type(newValue(), '710')
    type(reasonBox(), 'only once')
    const button = within(dialog()).getByRole('button', { name: t('admin.modules.dials.save') })
    fireEvent.click(button)
    fireEvent.click(button)
    await waitFor(() => expect(button).toHaveAttribute('aria-busy', 'true'))
    release(null)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/daily_limit_default')).toHaveLength(1)
  })
})

describe('a dial whose value is hidden', () => {
  const secretTyped = 'https://hooks.example.test/CANARY-typed-secret'

  it('is edited without showing the current value: the box starts empty, the dialog says the value is not shown, and the typed value is never echoed', async () => {
    const fn = await openDials(undefined, { [PUT_M2('alert_webhook_url')]: { config: makeDial({ key: 'alert_webhook_url', value_type: 'string', value: '[set]', default_value: '[unset]', hidden: true }) } })
    openEditor('alert_webhook_url')
    const d = dialog()
    expect(within(d).getByText(t('admin.modules.dials.dialog.hiddenHint'))).toBeInTheDocument()
    expect(within(d).queryByText(/Current value/)).not.toBeInTheDocument()
    expect(newValue()).toHaveValue('')
    expect(newValue()).toHaveAttribute('type', 'password') // typed out of sight of whoever is looking
    type(newValue(), secretTyped)
    type(reasonBox(), 'point alerts at the new channel')
    save()
    await waitFor(() => expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/alert_webhook_url')).toHaveLength(1))
    expect(requests(fn, 'PUT', '/v1/admin/modules/m2/config/alert_webhook_url')[0]!.body!['value']).toBe(secretTyped)
    // the read back is the platform's: [set]. What was typed is nowhere on the page.
    expect(await screen.findByText('[set]', { selector: 'code' })).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('CANARY-typed-secret')
    expect(document.body.innerHTML).not.toContain('CANARY-typed-secret')
  })

  it('paired control: an ordinary string dial shows its current value in the dialog and in plain text', async () => {
    await openDials()
    openEditor('daily_reset_timezone')
    expect(within(dialog()).getByText(t('admin.modules.dials.dialog.current', { value: 'UTC' }))).toBeInTheDocument()
    expect(within(dialog()).queryByText(t('admin.modules.dials.dialog.hiddenHint'))).not.toBeInTheDocument()
    expect(newValue()).toHaveAttribute('type', 'text')
  })
})
