// The unit costs of the admin console, driven through the REAL screen (Phase 7, chunk C13; the unit-cost slice of Docs/admin-api.md and decisions 8 and 10 of Docs/phase-7-spec.md). SERIAL, one administrator (`a`)
// in one browser window, and every value this file changes is PUT BACK: at the end of the last test, and in `afterAll` on any failure (an edit that stayed would price every later spec's jobs).
//
//   1  the table        the five units with their module, what they cover, their cost and who changed them last, an Edit and a History button each, and the figures are the API's
//   2  before           a send job (module 2, user a) is confirmed FOR LATER at the current price: scheduled, its credits held at that price (a scheduled job freezes its prices when it is confirmed)
//   3  the edit         `m2_accepted` goes up by one: a missing or short reason, a cost that is no number and the cost it already has are refused inline and nothing is sent; a double click is ONE request; the
//                       sentence, the new figure and the administrator's name in the table, the history row (old, new, who, why), and `unit_cost.update` in the log. Job 2 is still scheduled when it happens
//   4  the vendor rule  `m1_vendor` cannot be set to 1: refused inline BEFORE anything is sent; the platform refuses it too (`validation_failed`, why `vendor_must_exceed_one`) and writes nothing
//   5  the server's words  the browser's own check is bypassed (the request of another unit's form is redirected to `m1_vendor` with a cost of 1): the screen shows the platform's refusal in the catalogue's words
//   6  after            a NEW draft is priced at the new cost; the job confirmed before keeps its frozen price when it runs (its charge is the old price, to the credit); a job confirmed after is charged the new one
//   7  put back         the cost is edited back through the screen: the table, the two history rows and TWO `unit_cost.update` rows naming the administrator; every unit has the value it had at the start
//
// WHAT THIS DOES NOT CHECK: a job that is RUNNING when the price changes (job 2 is waiting for its start, which is the property the snapshot guarantees; the Go tests hold the running case), a unit of module 1 priced
// through a real job (module 1's own reserve rate follows its vendor setting, not this table alone), and the reserve rate when `m2_bounced` is dearer than `m2_accepted` (the spec reads both and expects the dearer).
// No assertion message here carries a token, an address or a body: booleans, counts and statuses.
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import type { ConfirmResult } from '../src/api/types.ts'
import { admin, adminApi, errorCode } from './support/admin.ts'
import { attachPageOnFailure, moduleName, openAdminArea, openApi, openPage, track, type OpenPage } from './support/admin-users-ui.ts'
import { auditMark, detailsHoldNoAddress, expectAudit, expectNoAudit } from './support/audit.ts'
import { createSendDraft, endJob, getJob, previewJob, startJob, waitForStatus } from './support/cross-api.ts'
import { recipients } from './support/data.ts'
import { fmt, runId } from './support/flows-data.ts'
import { balances } from './support/flows-api.ts'
import { h1 } from './support/flows-ui.ts'
import { shot } from './support/shots.ts'
import { bearer, ready } from './support/users.ts'

const RUN = runId()
const UNITS = ['m1_own', 'm1_cache', 'm1_vendor', 'm2_accepted', 'm2_bounced'] as const
/** The unit this file prices up and down: the one a module 2 message is charged at when the receiving server accepts it. */
const EDITED = 'm2_accepted'

interface UnitRow {
  unit: string
  module: string
  description: string
  cost: number
  updated_at: string
  changed_by: { id: string; display_name: string } | null
}

let win: OpenPage | undefined
let page: Page
let setupApi: APIRequestContext | undefined
/** What every unit cost when the file began: what the file puts back. */
let originals: Map<string, number> | undefined
/** The newest audit row at the start: the rows of this file are the ones after it. */
let startMark = 0n
/** The send job confirmed for later before the price changes. */
let jobA: { id: string; orig: number; rate: number; availableBefore: number; reservedBefore: number } | undefined
const draftsToEnd: string[] = []

async function unitsOf(request: APIRequestContext): Promise<UnitRow[]> {
  const a = await adminApi(request, 'a')
  return (await a.getJson<{ units: UnitRow[] }>('/v1/admin/unit-costs')).units
}

const costOf = (units: UnitRow[], unit: string): number => {
  const found = units.find((u) => u.unit === unit)
  if (found === undefined) throw new Error(`the unit '${unit}' is not in the list of unit costs`)
  return found.cost
}

function original(unit: string): number {
  const v = originals?.get(unit)
  if (v === undefined) throw new Error('the costs at the start were not read: the setup of this file did not pass')
  return v
}

/** What a module 2 job reserves per message: the dearest of the module's two units. */
const rateOf = (accepted: number, bounced: number): number => Math.max(accepted, bounced)

const rowOf = (unit: string) => page.getByTestId(`admin-unit-row-${unit}`)
const editButton = (unit: string) => rowOf(unit).getByRole('button', { name: t('admin.costs.editFor', { unit }), exact: true })
const historyButton = (unit: string) => rowOf(unit).getByRole('button', { name: t('admin.costs.historyFor', { unit }), exact: true })
const editPanel = (unit: string) => page.getByRole('group', { name: t('admin.costs.edit.title', { unit }), exact: true })
const historyPanel = (unit: string) => page.getByRole('group', { name: t('admin.costs.history.title', { unit }), exact: true })
const alertIn = (scope: Locator, text: string) => scope.getByRole('alert').filter({ hasText: text })
const PUT_COST = /^\/v1\/admin\/unit-costs\/[a-z0-9_]+$/

/** Edits a unit through the screen: opens its panel, types the cost and the reason, presses Save once. */
async function editThroughScreen(unit: string, cost: number, reason: string): Promise<void> {
  await editButton(unit).click()
  const panel = editPanel(unit)
  await expect(panel).toBeVisible()
  await panel.getByLabel(t('admin.costs.edit.cost'), { exact: true }).fill(String(cost))
  await panel.getByLabel(t('admin.users.reason.label'), { exact: true }).fill(reason)
  await panel.getByRole('button', { name: t('admin.costs.edit.submit'), exact: true }).click()
}

test.describe.serial('the unit costs of the admin console', () => {
  test.beforeAll(async ({ browser, playwright }) => {
    test.setTimeout(180_000)
    setupApi = await openApi(playwright)
    const units = await unitsOf(setupApi)
    expect(units.map((u) => u.unit).sort(), 'the stack has the five units').toEqual([...UNITS].sort())
    originals = new Map(units.map((u) => [u.unit, u.cost]))
    startMark = await auditMark(setupApi)
    win = await openPage(browser)
    page = win.page
    await openAdminArea(page, 'a', '/admin/costs')
    await expect(h1(page, t('admin.costs.title'))).toBeVisible()
  })

  test.afterEach(async ({}, testInfo) => {
    await attachPageOnFailure(win?.page, testInfo, 'the page of the administrator at the failure')
  })

  test.afterAll(async () => {
    // whatever happened, every unit goes back to the cost it had at the start, and the jobs this file made are put away
    try {
      if (setupApi !== undefined && originals !== undefined) {
        const a = await adminApi(setupApi, 'a')
        const now = await unitsOf(setupApi)
        for (const u of now) {
          const want = originals.get(u.unit)
          if (want !== undefined && want !== u.cost) await a.put(`/v1/admin/unit-costs/${u.unit}`, { cost: want, reason: `e2e puts the cost back (${RUN})` })
        }
        const s = await ready(setupApi, 'a')
        for (const id of [...(jobA === undefined ? [] : [jobA.id]), ...draftsToEnd]) await endJob(setupApi, s, id)
      }
    } finally {
      await setupApi?.dispose().catch(() => undefined)
      await win?.context.close().catch(() => undefined)
    }
  })

  test('the table lists the five units with their module, what they cover, their cost and who changed them last, and the figures are the API\'s', async ({ request }) => {
    const rows = page.getByTestId(/^admin-unit-row-/)
    await expect(rows).toHaveCount(5)
    const units = await unitsOf(request)
    expect(units.map((u) => u.unit).sort()).toEqual([...UNITS].sort())
    const table = page.getByRole('region', { name: t('admin.costs.table.caption') })
    for (const key of ['unit', 'module', 'description', 'cost', 'changedBy', 'changedAt', 'actions'] as const) {
      await expect(table.getByRole('columnheader', { name: t(`admin.costs.col.${key}`), exact: true })).toBeVisible()
    }
    for (const u of units) {
      const row = rowOf(u.unit)
      await expect(row.getByRole('rowheader')).toHaveText(u.unit)
      const cells = row.getByRole('cell')
      await expect(cells.nth(0)).toHaveText(moduleName(u.module))
      await expect(cells.nth(1)).toHaveText(u.description)
      await expect(cells.nth(2), 'the cost the table shows is the cost the API says').toHaveText(fmt(u.cost))
      await expect(cells.nth(3)).toHaveText(u.changed_by === null ? t('admin.costs.neverChanged') : u.changed_by.display_name)
      await expect(editButton(u.unit)).toBeVisible()
      await expect(historyButton(u.unit)).toBeVisible()
    }
    expect(costOf(units, 'm1_vendor'), 'the vendor fallback costs more than one credit').toBeGreaterThan(1)
    await expect(page.getByText(t('admin.costs.intro'), { exact: true })).toBeVisible()
    await shot(page, 'admin-costs-table')
  })

  test('before the change: a send job confirmed for later is priced at the current cost and holds exactly that many credits', async ({ request }) => {
    test.setTimeout(120_000)
    const s = await ready(request, 'a')
    const orig = original(EDITED)
    const rate = rateOf(orig, original('m2_bounced'))
    const draft = await createSendDraft(request, s, { module: 'm2', addresses: recipients(`costa${RUN}`, 2) })
    const previewed = await previewJob(request, s, draft.id)
    expect(previewed.preview?.unit_cost, 'the preview prices a message at the current cost').toBe(rate)
    expect(previewed.preview?.credits, 'and holds two messages at that price').toBe(2 * rate)
    const before = (await balances(request, s)).m2

    // for later: more than a minute ahead is what the platform asks for; two minutes leaves the whole of the next two tests to change the price while the job still waits
    const startAt = new Date(Date.now() + 120_000).toISOString().replace(/\.\d{3}Z$/, 'Z')
    const res = await request.post(`/v1/jobs/${draft.id}/confirm`, {
      headers: { ...bearer(s), 'Idempotency-Key': `e2e-costs-${RUN}` },
      data: { fingerprint: previewed.preview?.fingerprint, scheduled_start: startAt },
    })
    expect(res.status(), 'the job was confirmed for later').toBe(200)
    const confirmed = (await res.json()) as ConfirmResult
    expect(confirmed.job.status, 'it waits for its start').toBe('scheduled')
    expect(confirmed.reserved, 'it holds two messages at the current price').toBe(2 * rate)
    const held = (await balances(request, s)).m2
    expect(held.reserved - before.reserved, 'the credits it holds are the ones the balance set aside').toBe(2 * rate)
    jobA = { id: draft.id, orig, rate, availableBefore: before.available, reservedBefore: before.reserved }
  })

  test('edit a unit up by one: the form refuses what it should, a double click is one request, and the sentence, the table, the history and the log say what was done', async ({ request }) => {
    test.setTimeout(180_000)
    const orig = original(EDITED)
    const net = track(page)
    const mark = await auditMark(request)
    const reasonText = `e2e cost up ${RUN}`
    await editButton(EDITED).click()
    const panel = editPanel(EDITED)
    await expect(panel).toBeVisible()
    await expect(panel.getByText(t('admin.costs.edit.current', { cost: fmt(orig) }), { exact: true })).toBeVisible()
    const cost = panel.getByLabel(t('admin.costs.edit.cost'), { exact: true })
    const reason = panel.getByLabel(t('admin.users.reason.label'), { exact: true })
    const save = panel.getByRole('button', { name: t('admin.costs.edit.submit'), exact: true })

    await test.step('what the form refuses before anything is sent', async () => {
      await cost.fill(String(orig + 1))
      await reason.fill('')
      await save.click()
      await expect(alertIn(panel, t('admin.users.reason.tooShort'))).toBeVisible()
      await reason.fill('ab')
      await save.click()
      await expect(alertIn(panel, t('admin.users.reason.tooShort'))).toBeVisible()
      await reason.fill(reasonText)
      for (const bad of ['', 'dear', '0', '1,5', '1000001']) {
        await cost.fill(bad)
        await save.click()
        await expect(alertIn(panel, t('admin.costs.edit.invalid')), 'a cost that is no whole number from 1 to 1,000,000 is explained').toBeVisible()
      }
      await cost.fill(String(orig))
      await save.click()
      await expect(alertIn(panel, t('admin.costs.edit.unchanged')), 'the cost the unit already has is not a change').toBeVisible()
      expect(net.requests('PUT', PUT_COST), 'nothing was sent').toBe(0)
    })

    await test.step('the new cost, with a double click: one request, the sentence, the table', async () => {
      await cost.fill(String(orig + 1))
      const answered = page.waitForResponse((r) => r.request().method() === 'PUT' && new URL(r.url()).pathname === `/v1/admin/unit-costs/${EDITED}`)
      await save.dblclick()
      expect((await answered).status(), 'the platform accepted the change').toBe(200)
      expect(net.requests('PUT', PUT_COST), 'the double click made exactly one request').toBe(1)
      await expect(page.getByRole('status').filter({ hasText: t('admin.costs.edit.done', { unit: EDITED, cost: fmt(orig + 1) }) })).toBeVisible()
      await expect(panel, 'the form closes once the change is saved').toHaveCount(0)
      await expect(rowOf(EDITED).getByRole('cell').nth(2)).toHaveText(fmt(orig + 1))
      await expect(rowOf(EDITED).getByRole('cell').nth(3)).toHaveText(admin('a').display_name)
    })

    await test.step('the job confirmed for later is still waiting: the change reached it before it ran, and it must not matter', async () => {
      const s = await ready(request, 'a')
      const a = jobA
      if (a === undefined) throw new Error('the job of the test before was not made')
      expect((await getJob(request, s, a.id)).status, 'the job had not started when the price changed (the property below is only worth anything if so)').toBe('scheduled')
    })

    await test.step('the history has the row: old cost, new cost, the administrator and the reason', async () => {
      await historyButton(EDITED).click()
      const history = historyPanel(EDITED)
      await expect(history).toBeVisible()
      await expect(history.getByRole('region', { name: t('admin.costs.history.caption', { unit: EDITED }) })).toBeVisible()
      const newest = history.getByTestId(/^admin-unit-history-row-/).first()
      const cells = newest.getByRole('cell')
      await expect(cells.nth(0)).toHaveText(fmt(orig))
      await expect(cells.nth(1)).toHaveText(fmt(orig + 1))
      await expect(cells.nth(2)).toHaveText(admin('a').display_name)
      await expect(cells.nth(3)).toHaveText(reasonText)
      await expect(history.getByText(t('admin.costs.history.first'), { exact: true }), 'the first value of the unit is in the history too').toBeVisible()
      await shot(page, 'admin-costs-history')
      await history.getByRole('button', { name: t('admin.costs.history.close'), exact: true }).click()
      await expect(history).toHaveCount(0)
    })

    await test.step('the log has the row, naming the administrator, the unit, the old and the new cost', async () => {
      const rows = await expectAudit(request, { action: 'unit_cost.update', admin: 'a', targetId: EDITED, reasonContains: reasonText, after: mark })
      expect(rows, 'one change, one row').toHaveLength(1)
      expect([Number(rows[0]?.details['old']), Number(rows[0]?.details['new'])], 'the row says from what to what').toEqual([orig, orig + 1])
      expect(rows.every(detailsHoldNoAddress), 'the row holds no address').toBe(true)
      expect(rows[0]?.admin.display_name === admin('a').display_name, 'the row names the administrator by their name').toBe(true)
    })
  })

  test('the vendor fallback cannot cost 1: the form refuses it before anything is sent, the platform refuses it too, and neither writes a row', async ({ request }) => {
    test.setTimeout(120_000)
    const vendor = original('m1_vendor')
    const net = track(page)
    const mark = await auditMark(request)
    await editButton('m1_vendor').click()
    const panel = editPanel('m1_vendor')
    await expect(panel).toBeVisible()
    await expect(panel.getByText(t('admin.costs.edit.vendorHint'))).toBeVisible()
    await panel.getByLabel(t('admin.costs.edit.cost'), { exact: true }).fill('1')
    await panel.getByLabel(t('admin.users.reason.label'), { exact: true }).fill(`e2e vendor rule ${RUN}`)
    await panel.getByRole('button', { name: t('admin.costs.edit.submit'), exact: true }).click()
    await expect(alertIn(panel, t('admin.costs.edit.vendorRule'))).toBeVisible()
    await expect(panel.getByLabel(t('admin.costs.edit.cost'), { exact: true })).toHaveAttribute('aria-invalid', 'true')
    expect(net.requests('PUT', PUT_COST), 'the refusal came before any request').toBe(0)
    await panel.getByRole('button', { name: t('admin.costs.edit.cancel'), exact: true }).click()
    await expect(panel).toHaveCount(0)

    // forced through the API, the platform says the same thing
    const a = await adminApi(request, 'a')
    const forced = await a.put('/v1/admin/unit-costs/m1_vendor', { cost: 1, reason: `e2e vendor rule ${RUN}` })
    expect(forced.status(), 'the platform refuses a vendor cost of 1').toBe(400)
    const body = (await forced.json()) as { error?: { code?: string; details?: { why?: string } } }
    expect(body.error?.code, 'as a refused field').toBe('validation_failed')
    expect(body.error?.details?.why, 'with the closed word for the rule').toBe('vendor_must_exceed_one')
    expect(await errorCode(forced)).toBe('validation_failed')
    expect(costOf(await unitsOf(request), 'm1_vendor'), 'the vendor cost did not change').toBe(vendor)
    await expectNoAudit(request, { action: 'unit_cost.update', targetId: 'm1_vendor', after: mark })
  })

  test('the screen shows the platform\'s own refusal in the catalogue\'s words when the browser\'s check is bypassed', async ({ request }) => {
    test.setTimeout(120_000)
    const own = original('m1_own')
    const vendor = original('m1_vendor')
    const mark = await auditMark(request)
    let redirected = 0
    // the form of m1_own is sent, and its request is turned into a vendor cost of 1: the only way to make the screen show what the platform answers to the one thing its own check prevents
    await page.route('**/v1/admin/unit-costs/m1_own', async (route) => {
      if (route.request().method() !== 'PUT') {
        await route.continue()
        return
      }
      const sent = route.request().postDataJSON() as { reason?: string }
      redirected += 1
      await route.continue({ url: new URL('/v1/admin/unit-costs/m1_vendor', route.request().url()).toString(), postData: JSON.stringify({ cost: 1, reason: sent.reason ?? '' }) })
    })
    try {
      await editButton('m1_own').click()
      const panel = editPanel('m1_own')
      await expect(panel).toBeVisible()
      await panel.getByLabel(t('admin.costs.edit.cost'), { exact: true }).fill(String(own === 7 ? 8 : 7))
      await panel.getByLabel(t('admin.users.reason.label'), { exact: true }).fill(`e2e forced vendor ${RUN}`)
      await panel.getByRole('button', { name: t('admin.costs.edit.submit'), exact: true }).click()
      await expect(panel.getByText(t('error.validation_failed.vendor_must_exceed_one'), { exact: true }), 'the platform\'s refusal is in the catalogue\'s words').toBeVisible()
      expect(redirected, 'the one request was redirected').toBe(1)
      await panel.getByRole('button', { name: t('admin.costs.edit.cancel'), exact: true }).click()
      await expect(panel).toHaveCount(0)
    } finally {
      await page.unroute('**/v1/admin/unit-costs/m1_own')
    }
    const now = await unitsOf(request)
    expect(costOf(now, 'm1_own'), 'the unit whose form was sent did not change').toBe(own)
    expect(costOf(now, 'm1_vendor'), 'and neither did the vendor fallback').toBe(vendor)
    await expectNoAudit(request, { action: 'unit_cost.update', after: mark })
  })

  test('after the change: a new draft is priced at the new cost, the job confirmed before keeps the price it was confirmed at, and a job confirmed after pays the new one', async ({ request }) => {
    test.setTimeout(420_000)
    const s = await ready(request, 'a')
    const a = jobA
    if (a === undefined) throw new Error('the job confirmed for later was not made by the second test of this file')
    const units = await unitsOf(request)
    const accepted = costOf(units, EDITED)
    const bounced = costOf(units, 'm2_bounced')
    expect(accepted, 'the unit is at the cost the edit gave it').toBe(a.orig + 1)

    await test.step('a new draft is priced at the new cost', async () => {
      const draft = await createSendDraft(request, s, { module: 'm2', addresses: recipients(`costb${RUN}`, 2) })
      draftsToEnd.push(draft.id)
      const previewed = await previewJob(request, s, draft.id)
      expect(previewed.preview?.unit_cost, 'the preview of a new draft shows the new price').toBe(rateOf(accepted, bounced))
      expect(previewed.preview?.credits, 'and holds two messages at it').toBe(2 * rateOf(accepted, bounced))
      expect(previewed.preview?.unit_cost, 'which is not the price the earlier job was confirmed at').not.toBe(a.rate)
      expect((await getJob(request, s, a.id)).preview?.unit_cost, 'the job confirmed before still says the price it was confirmed at').toBe(a.rate)
      await endJob(request, s, draft.id) // the draft is only for the look: it holds nothing and is let go (a job of its own is made below, once the first has ended)
    })

    await test.step('the job confirmed before runs at its start and is charged the OLD price', async () => {
      await waitForStatus(request, s, a.id, ['succeeded'], 300_000)
      await expect.poll(async () => (await balances(request, s)).m2.reserved, { message: 'the credits the job held are released', timeout: 60_000 }).toBe(a.reservedBefore)
      const after = (await balances(request, s)).m2
      expect(a.availableBefore - after.available, 'two messages were charged at the price frozen at the confirm, not at the price of the day they were sent').toBe(2 * a.orig)
    })

    await test.step('a job confirmed after the change is reserved and charged the NEW price', async () => {
      const before = (await balances(request, s)).m2
      const draft = await createSendDraft(request, s, { module: 'm2', addresses: recipients(`costc${RUN}`, 2) })
      draftsToEnd.push(draft.id)
      const started = await startJob(request, s, draft)
      expect(started.confirm.reserved, 'the credits held are two messages at the new price').toBe(2 * rateOf(accepted, bounced))
      await waitForStatus(request, s, draft.id, ['succeeded'], 120_000)
      await expect.poll(async () => (await balances(request, s)).m2.reserved, { message: 'the credits the job held are released', timeout: 60_000 }).toBe(before.reserved)
      const after = (await balances(request, s)).m2
      expect(before.available - after.available, 'two messages were charged at the new price').toBe(2 * accepted)
    })
  })

  test('the cost is put back through the screen: the table, two history rows and two rows in the log naming the administrator; every unit has the value it started with', async ({ request }) => {
    test.setTimeout(180_000)
    const orig = original(EDITED)
    const reasonText = `e2e cost back ${RUN}`
    await editThroughScreen(EDITED, orig, reasonText)
    await expect(page.getByRole('status').filter({ hasText: t('admin.costs.edit.done', { unit: EDITED, cost: fmt(orig) }) })).toBeVisible()
    await expect(rowOf(EDITED).getByRole('cell').nth(2)).toHaveText(fmt(orig))

    await historyButton(EDITED).click()
    const history = historyPanel(EDITED)
    const rows = history.getByTestId(/^admin-unit-history-row-/)
    await expect(rows.first().getByRole('cell').nth(0)).toHaveText(fmt(orig + 1))
    await expect(rows.first().getByRole('cell').nth(1)).toHaveText(fmt(orig))
    await expect(rows.first().getByRole('cell').nth(3)).toHaveText(reasonText)
    await expect(rows.nth(1).getByRole('cell').nth(0)).toHaveText(fmt(orig))
    await expect(rows.nth(1).getByRole('cell').nth(1)).toHaveText(fmt(orig + 1))
    await history.getByRole('button', { name: t('admin.costs.history.close'), exact: true }).click()

    const logged = await expectAudit(request, { action: 'unit_cost.update', admin: 'a', targetId: EDITED, after: startMark })
    expect(logged, 'two changes, two rows (the refused ones wrote none)').toHaveLength(2)
    expect(logged.map((r) => [Number(r.details['old']), Number(r.details['new'])]), 'newest first: back down, then up').toEqual([
      [orig + 1, orig],
      [orig, orig + 1],
    ])
    expect(logged.every((r) => r.admin.display_name === admin('a').display_name), 'both rows name the administrator by their name').toBe(true)
    expect(logged.every(detailsHoldNoAddress), 'no row holds an address').toBe(true)

    const now = await unitsOf(request)
    for (const u of now) expect(u.cost, 'a unit has the cost it started with').toBe(original(u.unit))
  })
})
