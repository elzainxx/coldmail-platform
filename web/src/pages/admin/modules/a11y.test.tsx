// Accessibility of the module operations page and the break-glass screen, judged by axe in jsdom (the rules a DOM without layout can judge: names, labels, roles, headings, table headers, landmarks,
// duplicate ids). Colour contrast is not judged here: jsdom has no layout or colours, and the browser suite runs axe in light and dark on the real pages. Every section is checked, and so is
// every dialog and the credentials panel. A paired control proves the instrument sees a defect.
import axe from 'axe-core'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { t } from '../../../copy/index.ts'
import { resetForTest } from '../../../test/helpers.tsx'
import { ACCOUNT_ID, POOL_ID, makeAccount, makeDial, makeEvent, makeHealth, makePool, makeStuck } from './fixtures.ts'
import { drainedNode, makeAuditEntry, makeM1Dial, makeM1Node, sickNode, unregisteredNode } from './m1/fixtures.ts'
import { openAdmin } from './testkit.ts'

beforeEach(() => {
  resetForTest()
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetForTest()
})

async function violations(root: Element = document.body): Promise<string[]> {
  const result = await axe.run(root, { rules: { 'color-contrast': { enabled: false } } })
  return result.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.html.slice(0, 160)).join(' | ')}`)
}

const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })

describe('the page by axe', () => {
  it('the instrument sees a defect: an input with no label is reported', async () => {
    render(<input type="text" />)
    expect((await violations()).join('\n')).toContain('label')
  })

  it('health', async () => {
    await openAdmin('/admin/modules', { 'GET /v1/admin/modules/health': makeHealth() })
    await screen.findByTestId('admin-module-health-m2')
    expect(await violations()).toEqual([])
  })

  it('stuck jobs', async () => {
    await openAdmin('/admin/modules?section=stuck', { 'GET /v1/admin/ops/stuck-jobs': { items: [makeStuck()], next_cursor: 'c', threshold_minutes: 30 } })
    await screen.findByTestId(`admin-stuck-row-${makeStuck().id}`)
    expect(await violations()).toEqual([])
  })

  it('accounts and pools, and the dialogs opened from them', async () => {
    await openAdmin('/admin/modules?section=accounts', {
      'GET /v1/admin/modules/m2/accounts': { items: [makeAccount({ paused: true, pause_reason: 'daily_limit' })], next_cursor: '' },
      'GET /v1/admin/modules/m2/pools': { items: [makePool()], next_cursor: '' },
      [`GET /v1/admin/modules/m2/accounts/${ACCOUNT_ID}/events`]: { items: [makeEvent()], next_cursor: '' },
    })
    await screen.findByTestId(`admin-account-row-m2-${ACCOUNT_ID}`)
    await screen.findByTestId(`admin-pool-row-${POOL_ID}`)
    expect(await violations()).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.accounts.action.for', { action: t('admin.modules.accounts.action.quarantine'), id: ACCOUNT_ID }) }))
    expect(await violations()).toEqual([]) // the reason dialog
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: t('common.cancel') }))
    fireEvent.click(screen.getByRole('button', { name: t('admin.modules.accounts.action.for', { action: t('admin.modules.accounts.action.history'), id: ACCOUNT_ID }) }))
    await within(screen.getByRole('dialog')).findByText(t('admin.modules.accounts.events.action.quarantine'))
    expect(await violations()).toEqual([]) // the history
  })

  it('module 1 nodes and settings (the console: its table, its dialogs and its record)', async () => {
    await openAdmin('/admin/modules?section=nodes', {
      'GET /v1/admin/modules/m1/nodes': { items: [makeM1Node(), sickNode(), drainedNode({ id: 'node-d' }), unregisteredNode()], next_cursor: '' },
      'GET /v1/admin/modules/m1/audit': { items: [makeAuditEntry()], next_cursor: '' },
    })
    await screen.findByTestId('admin-m1-node-node-b')
    await screen.findByTestId('admin-m1-record-018f0000-0000-7000-8000-000000000002')
    expect(await violations()).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: t('admin.m1.nodes.action.for', { action: t('admin.m1.nodes.action.drain'), id: 'node-a' }) }))
    expect(await violations()).toEqual([]) // the reason dialog
  })

  it('module 1 settings: an editable one, an overridden one, a restart-only one, a hidden one, and the editor open', async () => {
    const dials = [
      makeM1Dial(),
      makeM1Dial({ key: 'frontdoor_mode', value: 'accept_and_defer', default_value: 'serving', env_value: 'serving', value_type: 'string', allowed: ['serving', 'accept_and_defer', 'reject'], source: 'override', override: { set_by: 'Ada', set_by_id: 'x', set_at: '2026-11-29T10:00:00Z', reason: 'incident', audit_id: null } }),
      makeM1Dial({ key: 'smtp_mode', reloadable: false, restart_reason: 'It is read when module 1 starts.' }),
      makeM1Dial({ key: 'operator_key_hashes', value: '[set]', default_value: '[unset]', value_type: 'string', reloadable: false, secret: true, hidden: true }),
    ]
    await openAdmin('/admin/modules?section=dials', { 'GET /v1/admin/modules/m2/config': { items: [], next_cursor: '' }, 'GET /v1/admin/modules/m1/config': { items: dials, next_cursor: '' } })
    await screen.findByRole('heading', { level: 2, name: t('admin.modules.dials.title') })
    fireEvent.change(screen.getByRole('combobox', { name: t('admin.modules.dials.module.label') }), { target: { value: 'm1' } })
    await screen.findByTestId('admin-m1-dial-queue_drain_batch_size')
    expect(await violations()).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: t('admin.m1.dials.edit.for', { key: 'frontdoor_mode' }) }))
    expect(await violations()).toEqual([]) // the editor of a choice
  })

  it('settings, with the editor open for each kind of value', async () => {
    const dials = [
      makeDial(),
      makeDial({ key: 'alerts_enabled', value: true, value_type: 'boolean' }),
      makeDial({ key: 'variation_preheader_templates', value: ['a'], value_type: 'array<string>' }),
      makeDial({ key: 'alert_webhook_url', value: '[set]', default_value: '[unset]', value_type: 'string', hidden: true }),
    ]
    await openAdmin('/admin/modules?section=dials', { 'GET /v1/admin/modules/m2/config': { items: dials, next_cursor: '' } })
    await screen.findByTestId('admin-config-row-daily_limit_default')
    expect(await violations()).toEqual([])
    for (const d of dials) {
      fireEvent.click(screen.getByRole('button', { name: t('admin.modules.dials.edit.for', { key: d.key }) }))
      expect(await violations(), d.key).toEqual([])
      fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: t('common.cancel') }))
    }
    type(screen.getByRole('combobox', { name: t('admin.modules.dials.module.label') }), 'm1')
  })

  it('break-glass: the flow, and the credentials', async () => {
    const secret = 'canary-a11y'
    await openAdmin('/admin/break-glass', { 'POST /v1/admin/m3/break-glass': { account_id: ACCOUNT_ID, smtp_host: 'h', smtp_port: 587, smtp_username: 'u', smtp_secret: secret }, 'GET /v1/admin/modules/m3/accounts': { items: [makeAccount({ module: 'm3' })], next_cursor: '' } })
    await screen.findByRole('heading', { level: 1, name: t('admin.breakglass.title') })
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.search') }))
    await screen.findByTestId(`admin-account-row-m3-${ACCOUNT_ID}`)
    expect(await violations()).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.picker.selectFor', { id: ACCOUNT_ID }) }))
    type(screen.getByRole('textbox', { name: new RegExp(`^${t('admin.modules.reason.label')}`) }), 'Owner locked out')
    type(screen.getByRole('textbox', { name: t('admin.breakglass.confirm.label') }), ACCOUNT_ID)
    type(screen.getByLabelText(t('auth.mfa.code.label'), { exact: false }), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.mfa.submit') }))
    await screen.findByText(t('admin.breakglass.mfa.verified'))
    expect(await violations()).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: t('admin.breakglass.reveal.button') }))
    await screen.findByTestId('secret-value')
    expect(await violations()).toEqual([])
  })
})
