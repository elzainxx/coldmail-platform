// The AUDIT LOG screen of the admin console, end to end (Phase 7, chunk C13, specs part 3; decision 10 and the audit chunk of Docs/phase-7-spec.md): admin `a` in a browser, the log read through the API as the
// second opinion (support/audit.ts reads it as admin `b`), the real platform and its database behind them.
//
//   1  THE LIST      the screen lists the rows the actions wrote, newest first (by id and by `created_at`), each with the administrator, the action in words AND in code, the target, the user and the reason
//   2  FILTERS       by administrator, by user (an address is looked up and must match exactly; a part of one, a stranger's and a word that is no address are refused in words), by action, by entry type and by
//                    dates narrow the table: after every filter the rows on the screen are the rows the API holds for the same filter (the same count, the same ids, in the same order), and a filter that
//                    must narrow (administrator, user, action, entry type) holds strictly fewer rows than the whole log
//   3  PAGING        the log pages by the platform's cursor, 50 a page: page 2 holds the older rows, nothing is on two pages, Previous gives page 1 back
//   4  DETAILS       `details` is a list of names and values, never a raw JSON dump (no brace, no quote-brace, no [object])
//   5  THE EXPORT    "Export CSV" downloads a file whose header is the documented columns and whose rows are the table's rows, and the log holds the `audit.export` row of that very export first
//   6  READ-ONLY     the page offers no control that edits, removes or changes a row, and the API refuses PUT, PATCH and DELETE on /v1/admin/audit (404 or 405), leaving the log as it was
//
// SELF-SUFFICIENT, FOR ANY ORDER OF THE FILES. This file sorts BEFORE the specs of the other admin screens, so the earlier ones' rows are few or none; it therefore makes its own rows first (`seed`), and every
// count it asserts is a count of the SAME data on the two sides (the screen's against the API's, for one filter) or a strict "fewer than the whole log" for a filter that its own seed guarantees to narrow: the
// seed is 57 `audit.export` rows (55 by admin `b`, 2 by admin `a`) first, so that the log pages and an action filter pages, then, last, the rows the screen is judged on: a view as user `s` that is started and
// ended, a look at the recipients of a draft of user `s` and a look at its template (a draft verification job holds nothing and costs nothing). A window another spec left open is ended first, so that the
// platform's own closing of it (a row it writes on its own clock) cannot arrive in the middle of a count.
//
// WHAT E2E CANNOT DO, AND WHERE IT IS PROVEN INSTEAD. That no ROLE the platform uses can change or delete a row (privileges and triggers) is `TestAdminAudit_NoRoleThePlatformUsesCanChangeOrDeleteARow`
// (tests/harness/admin_audit_store_test.go); that the export writes its row BEFORE the first row is read, and streams a page at a time, is `TestAdminAudit_ExportRecordsItselfFirstAndStreamsEveryMatchingRowAPageAtATime`;
// the filters' SQL, the joins and the keyset order are `TestAdminAudit_SearchFiltersJoinsAndPagesTheLog`. The "nested details as [n items]" shape needs a row whose details nest, which no action of this stack
// writes: it is the unit test of web/src/pages/admin/audit/details.tsx. NOTHING HERE PRINTS A TOKEN OR A SECRET: assertions compare booleans, counts and ids.
import { readFileSync } from 'node:fs'
import { expect, test, type APIRequestContext, type Page, type Response as PwResponse } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { admin as adminFixture, adminApi, adminToken } from './support/admin.ts'
import { attachPageOnFailure, enterAdmin, openAdminPath, openApi, openWindow, rawTextProblems, type OpenWindow } from './support/admin-monitor-ui.ts'
import { auditMark, auditMatches, auditRows, detailsHoldNoAddress, expectAudit, type AuditEntry, type AuditFilter } from './support/audit.ts'
import { createVerifyDraft, endJob } from './support/cross-api.ts'
import { runId } from './support/cross-ui.ts'
import { escapeRegExp, parseCsv } from './support/flows-data.ts'
import { h1 } from './support/flows-ui.ts'
import { ready, user } from './support/users.ts'

const RUN = runId()
const PAGE_SIZE = 50
/** What the documentation says the export's columns are (Docs/admin-api.md, the audit.csv row). */
const CSV_COLUMNS = ['id', 'created_at', 'admin', 'entry_type', 'action', 'target_type', 'target_id', 'target_user', 'reason', 'details']

interface Seed {
  api: APIRequestContext
  /** the newest row before the spec wrote anything */
  mark: bigint
  jobId: string
  start: AuditEntry
  end: AuditEntry
  items: AuditEntry
  template: AuditEntry
  win: OpenWindow
  /** how many rows the whole log holds just after the seed */
  total: number
}

let seed: Seed | undefined
let cleanup: { api?: APIRequestContext; draft?: string } = {}

function S(): Seed {
  if (seed === undefined) throw new Error('the seed of the spec did not complete')
  return seed
}

const idOf = (e: AuditEntry): string => String(e.id)

async function endOpenWindows(api: APIRequestContext): Promise<void> {
  for (const who of ['a', 'b'] as const) {
    const a = await adminApi(api, who)
    const current = await a.getJson<{ impersonation: { id: string } | null }>('/v1/admin/impersonations/current')
    if (current.impersonation !== null) await a.post(`/v1/admin/impersonations/${current.impersonation.id}/end`)
  }
}

test.describe.configure({ mode: 'serial', timeout: 180_000 })

test.beforeAll(async ({ browser, playwright }) => {
  test.setTimeout(420_000)
  const api = await openApi(playwright)
  cleanup.api = api
  await endOpenWindows(api)
  const mark = await auditMark(api)
  const a = await adminApi(api, 'a')
  const b = await adminApi(api, 'b')

  // 1. the exports: 57 rows of ONE action, so that the log (and a filter on the action) holds more than a page. Each export is an action and writes its row first (Docs/admin-api.md).
  for (let i = 0; i < 55; i++) {
    const res = await b.get('/v1/admin/audit.csv', { action: 'audit.export' })
    if (res.status() !== 200) throw new Error(`an export answered ${res.status()}`)
    await res.body()
  }
  for (let i = 0; i < 2; i++) {
    const res = await a.get('/v1/admin/audit.csv', { action: 'audit.export' })
    if (res.status() !== 200) throw new Error(`an export answered ${res.status()}`)
    await res.body()
  }

  // 2. the rows the screen is judged on, LAST so that they are the newest: a view as user s started and ended, and two looks at a draft of user s
  const s = await ready(api, 's')
  const draft = await createVerifyDraft(api, s, [`aud-${RUN}-1@free.example.test`])
  cleanup.draft = draft.id
  const opened = await a.postJson<{ impersonation: { id: string } }>('/v1/admin/impersonations', { user_id: user('s').id, reason: `e2e audit seed ${RUN}` })
  await a.postJson(`/v1/admin/impersonations/${opened.impersonation.id}/end`)
  await a.getJson(`/v1/admin/jobs/${draft.id}/items`)
  await b.getJson(`/v1/admin/jobs/${draft.id}/content`)

  const one = async (filter: Parameters<typeof auditMatches>[1]): Promise<AuditEntry> => {
    const rows = await auditMatches(api, { ...filter, after: mark })
    const first = rows[0]
    if (first === undefined) throw new Error(`the seed's row for ${filter.action} is not in the log`)
    return first
  }
  const start = await one({ action: 'impersonation.start', admin: 'a', targetUser: user('s').id })
  const end = await one({ action: 'impersonation.end', admin: 'a', targetUser: user('s').id })
  const items = await one({ action: 'content.items', admin: 'a', targetUser: user('s').id, targetId: draft.id })
  const template = await one({ action: 'content.template', admin: 'b', targetUser: user('s').id, targetId: draft.id })
  const total = (await auditRows(api)).length

  const win = await openWindow(browser)
  await enterAdmin(win.page, api, 'a', '/admin/audit')
  await expect(h1(win.page, t('admin.audit.title'))).toBeVisible()

  seed = { api, mark, jobId: draft.id, start, end, items, template, win, total }
})

test.afterAll(async () => {
  try {
    if (cleanup.api !== undefined && cleanup.draft !== undefined) await endJob(cleanup.api, await ready(cleanup.api, 's'), cleanup.draft)
  } finally {
    await seed?.win.context.close().catch(() => undefined)
    await cleanup.api?.dispose().catch(() => undefined)
  }
})

test.afterEach(async ({}, testInfo) => {
  await attachPageOnFailure(seed?.win.page, testInfo)
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// reading the screen
// ---------------------------------------------------------------------------------------------------------------------------------------------------

const auditTable = (page: Page) => page.getByRole('table', { name: t('admin.audit.caption') })
const auditRowsOf = (page: Page) => page.getByTestId(/^admin-audit-row-/)
const filterForm = (page: Page) => page.getByRole('search', { name: t('admin.audit.filters') })

/** The ids of the rows on the screen, in the order the screen shows them. */
async function shownIds(page: Page): Promise<string[]> {
  return auditRowsOf(page).evaluateAll((els) => els.map((e) => (e.getAttribute('data-testid') ?? '').replace('admin-audit-row-', '')))
}

/** The `datetime` of every row's time cell, in the order shown. */
async function shownTimes(page: Page): Promise<string[]> {
  return page.locator('[data-testid^="admin-audit-row-"] time').evaluateAll((els) => els.map((e) => e.getAttribute('datetime') ?? ''))
}

interface Applied {
  /** typed in the administrator field */
  admin_id?: string
  /** typed in the user field (an id or an address) and the id the screen must end up asking the platform for */
  userText?: string
  user_id?: string
  /** the action, as a code of the closed list */
  action?: string
  entry_type?: 'action' | 'content_view'
  /** local minutes as a datetime-local input takes them ("2026-11-28T10:30"); the page's zone is UTC */
  from?: string
  to?: string
}

/** The filter the API takes for the same choices (`from` and `to` as the instants the page turns the minutes into). */
function apiFilterOf(f: Applied): AuditFilter {
  const out: AuditFilter = {}
  if (f.admin_id !== undefined) out.admin_id = f.admin_id
  if (f.user_id !== undefined) out.user_id = f.user_id
  if (f.action !== undefined) out.action = f.action
  if (f.entry_type !== undefined) out.entry_type = f.entry_type
  if (f.from !== undefined) out.from = `${f.from}:00Z`
  if (f.to !== undefined) out.to = `${f.to}:00Z`
  return out
}

/** The six filters, as the address bar names them. */
const FILTER_PARAMS = ['admin_id', 'user_id', 'action', 'entry_type', 'from', 'to'] as const

/** Fills the whole filter form (what is not in `f` is emptied), applies it, and returns when the table has loaded what the platform answered to that very query. */
async function apply(page: Page, f: Applied): Promise<void> {
  const form = filterForm(page)
  await form.getByLabel(t('admin.audit.filter.admin'), { exact: true }).fill(f.admin_id ?? '')
  await form.getByLabel(t('admin.audit.filter.user'), { exact: true }).fill(f.userText ?? f.user_id ?? '')
  await form.getByLabel(t('admin.audit.filter.action'), { exact: true }).selectOption({ label: f.action === undefined ? t('admin.audit.filter.any') : t(`admin.audit.action.${f.action}` as 'admin.audit.action.audit.export') })
  await form.getByLabel(t('admin.audit.filter.entryType'), { exact: true }).selectOption({ label: f.entry_type === undefined ? t('admin.audit.filter.any') : t(`admin.audit.entryType.${f.entry_type}`) })
  await form.getByLabel(t('admin.audit.filter.from'), { exact: true }).fill(f.from ?? '')
  await form.getByLabel(t('admin.audit.filter.to'), { exact: true }).fill(f.to ?? '')
  const want = apiFilterOf(f)
  const asked = (r: PwResponse): boolean => {
    const u = new URL(r.url())
    const q = (name: string): string => u.searchParams.get(name) ?? ''
    return (
      u.pathname === '/v1/admin/audit' &&
      r.request().method() === 'GET' &&
      q('admin_id') === (want.admin_id ?? '') &&
      q('user_id') === (want.user_id ?? '') &&
      q('action') === (want.action ?? '') &&
      q('entry_type') === (want.entry_type ?? '') &&
      q('from') === (want.from ?? '') &&
      q('to') === (want.to ?? '') &&
      q('cursor') === ''
    )
  }
  const applyButton = form.getByRole('button', { name: t('admin.audit.filter.apply'), exact: true })
  // The page asks the platform again only when the APPLIED filter (the address bar's) changes: applying the filter that is already applied is no request, so there is no answer to wait for.
  const applied = new URL(page.url()).searchParams
  const unchanged = FILTER_PARAMS.every((name) => (applied.get(name) ?? '') === (want[name] ?? ''))
  if (unchanged) await applyButton.click()
  else await Promise.all([page.waitForResponse(asked), applyButton.click()])
  await expect(auditTable(page), 'the table has loaded the filtered log').not.toHaveAttribute('aria-busy', 'true')
}

/**
 * The screen holds, for this filter, what the API holds: the same count (up to one page), the same ids, in the same order. Returns the API's rows. `strictlyFewer`: the whole log holds more than this filter's.
 */
async function expectSameAsApi(page: Page, api: APIRequestContext, f: Applied, what: string, strictlyFewerThan?: number): Promise<AuditEntry[]> {
  const rows = await auditRows(api, apiFilterOf(f))
  const expected = rows.slice(0, PAGE_SIZE).map(idOf)
  if (expected.length === 0) {
    await expect(page.getByText(t('admin.audit.empty.filtered'), { exact: true }), `${what}: the screen says no row matches`).toBeVisible()
  } else {
    await expect(auditRowsOf(page), `${what}: the screen shows as many rows as the platform holds (up to a page)`).toHaveCount(expected.length)
  }
  await expect.poll(() => shownIds(page), { message: `${what}: the rows on the screen are the platform's rows for this filter, newest first` }).toEqual(expected)
  if (strictlyFewerThan !== undefined) expect(rows.length, `${what}: the filter narrows the log (${rows.length} of ${strictlyFewerThan})`).toBeLessThan(strictlyFewerThan)
  return rows
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 1  the list
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('1  the screen lists the rows the actions wrote, newest first, each with its administrator, its action in words and in code, its target, its user and its reason', async () => {
  const { win, api, mark, start, end, items, template, jobId } = S()
  const page = win.page
  await expect(auditRowsOf(page), 'the first page holds a full page of rows').toHaveCount(PAGE_SIZE)

  await test.step('newest first: the ids fall, and so does the time', async () => {
    const ids = (await shownIds(page)).map((i) => BigInt(i))
    for (let i = 1; i < ids.length; i++) expect((ids[i - 1] ?? 0n) > (ids[i] ?? 0n), `row ${i} is older than row ${i - 1}`).toBe(true)
    const times = (await shownTimes(page)).map((x) => Date.parse(x))
    expect(times.every((x) => !Number.isNaN(x)), 'every row has a time').toBe(true)
    for (let i = 1; i < times.length; i++) expect((times[i - 1] ?? 0) >= (times[i] ?? 0), `row ${i} was not written after row ${i - 1}`).toBe(true)
    // the platform's own newest rows are the screen's first rows
    const newest = (await auditRows(api)).slice(0, PAGE_SIZE).map(idOf)
    expect(await shownIds(page), 'the first page is the newest fifty rows of the log').toEqual(newest)
  })

  await test.step('the seeded rows: administrator, the action in words and in code, the target, the user, the reason, the kind of entry', async () => {
    const a = adminFixture('a')
    const b = adminFixture('b')
    const sUser = user('s')
    const cases: Array<{ row: AuditEntry; who: string; action: string; reason: RegExp | string; contentView: boolean }> = [
      { row: start, who: a.display_name, action: 'impersonation.start', reason: `e2e audit seed ${RUN}`, contentView: false },
      { row: end, who: a.display_name, action: 'impersonation.end', reason: /\S/, contentView: false },
      { row: items, who: a.display_name, action: 'content.items', reason: 'monitoring view', contentView: true },
      { row: template, who: b.display_name, action: 'content.template', reason: 'monitoring view', contentView: true },
    ]
    for (const c of cases) {
      const row = page.getByTestId(`admin-audit-row-${idOf(c.row)}`)
      await expect(row, `the row of ${c.action} is on the screen`).toBeVisible()
      await expect(row).toContainText(c.who)
      await expect(row, 'the action in words').toContainText(t(`admin.audit.action.${c.action}` as 'admin.audit.action.audit.export'))
      await expect(row, 'and in code').toContainText(c.action)
      await expect(row).toContainText(c.reason)
      await expect(row, 'the user the row is about').toContainText(sUser.email)
      await expect(row).toContainText(c.row.target_type)
      if (c.contentView) await expect(row, 'a look at a user\'s content says so').toContainText(t('admin.audit.entryType.content_view'))
      else await expect(row).not.toContainText(t('admin.audit.entryType.content_view'))
    }
    await expect(page.getByTestId(`admin-audit-row-${idOf(items)}`)).toContainText(jobId)
    // an export has no user: the screen says so (the newest export is among the newest fifty rows)
    const exportRow = (await auditMatches(api, { action: 'audit.export', after: mark }))[0]
    expect(exportRow, 'the seed wrote exports').toBeDefined()
    if (exportRow !== undefined) await expect(page.getByTestId(`admin-audit-row-${idOf(exportRow)}`)).toContainText(t('admin.audit.noUser'))
  })

  await test.step('the column headers are the screen\'s words, and the table is the one the caption names', async () => {
    for (const key of ['time', 'admin', 'action', 'target', 'user', 'reason', 'details'] as const) {
      await expect(auditTable(page).getByRole('columnheader', { name: t(`admin.audit.col.${key}`), exact: true })).toBeVisible()
    }
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 2  the filters
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('2  the filters by administrator, by user (an address, exactly), by action, by entry type and by dates narrow the table to what the platform holds for the same filter', async () => {
  const { win, api, total, start } = S()
  const page = win.page
  const a = adminFixture('a')
  const b = adminFixture('b')
  const sUser = user('s')

  await test.step('by administrator: a and b each see their own rows only', async () => {
    await apply(page, { admin_id: a.id })
    await expectSameAsApi(page, api, { admin_id: a.id }, 'administrator a', total)
    const shown = auditRowsOf(page)
    for (let i = 0; i < (await shown.count()); i++) {
      await expect(shown.nth(i)).toContainText(a.display_name)
      await expect(shown.nth(i)).not.toContainText(b.display_name)
    }
    await apply(page, { admin_id: b.id })
    await expectSameAsApi(page, api, { admin_id: b.id }, 'administrator b', total)
    for (let i = 0; i < (await shown.count()); i++) await expect(shown.nth(i)).toContainText(b.display_name)
  })

  await test.step('by user: an address is looked up and must match exactly; its rows are the user\'s', async () => {
    await apply(page, { userText: sUser.email, user_id: sUser.id })
    const rows = await expectSameAsApi(page, api, { user_id: sUser.id }, 'user s by address', total)
    expect(rows.length, 'user s has the rows of the seed').toBeGreaterThanOrEqual(4)
    const shown = auditRowsOf(page)
    for (let i = 0; i < (await shown.count()); i++) await expect(shown.nth(i)).toContainText(sUser.email)
    // the same by the user's id (from the whole log first: an address is looked up and ends as this very filter, and a filter that is already applied asks nothing)
    await apply(page, {})
    await apply(page, { user_id: sUser.id })
    await expectSameAsApi(page, api, { user_id: sUser.id }, 'user s by id', total)
  })

  await test.step('a part of an address, a stranger\'s address and a word that is no address are refused in words, and nothing is asked of the log', async () => {
    const asked: string[] = []
    page.on('request', (r) => {
      const u = new URL(r.url())
      if (u.pathname === '/v1/admin/audit' && u.searchParams.has('user_id')) asked.push(u.search)
    })
    const field = filterForm(page).getByLabel(t('admin.audit.filter.user'), { exact: true })
    const submit = filterForm(page).getByRole('button', { name: t('admin.audit.filter.apply'), exact: true })
    for (const [typed, line] of [
      [sUser.email.slice(0, -3), t('admin.audit.filter.userNotFound')],
      [`nobody-${RUN}@example.test`, t('admin.audit.filter.userNotFound')],
      ['hello', t('admin.audit.filter.userInvalid')],
    ] as const) {
      await field.fill(typed)
      await submit.click()
      await expect(filterForm(page).getByText(line, { exact: true }), `"${typed.includes('@') ? 'an address' : typed}" is refused in words`).toBeVisible()
    }
    await field.fill('')
    expect(asked, 'the log was asked for none of the refused ones').toEqual([])
  })

  await test.step('by action, and by entry type', async () => {
    await apply(page, { action: 'impersonation.start' })
    const rows = await expectSameAsApi(page, api, { action: 'impersonation.start' }, 'the action impersonation.start', total)
    expect(rows.some((r) => idOf(r) === idOf(start)), 'the seed\'s row is among them').toBe(true)
    const shown = auditRowsOf(page)
    for (let i = 0; i < (await shown.count()); i++) await expect(shown.nth(i)).toContainText('impersonation.start')

    await apply(page, { entry_type: 'content_view' })
    await expectSameAsApi(page, api, { entry_type: 'content_view' }, 'content views', total)
    for (let i = 0; i < (await shown.count()); i++) await expect(shown.nth(i)).toContainText(t('admin.audit.entryType.content_view'))
    await apply(page, { entry_type: 'action' })
    await expectSameAsApi(page, api, { entry_type: 'action' }, 'plain actions', total)
  })

  await test.step('by dates: a window in the future and one in the past are empty, one around the seed is what the platform says; a window that ends before it begins is refused', async () => {
    await apply(page, { from: '2099-01-01T00:00' })
    expect((await expectSameAsApi(page, api, { from: '2099-01-01T00:00' }, 'from the year 2099')).length).toBe(0)
    await apply(page, { from: '2000-01-01T00:00', to: '2000-01-02T00:00' })
    expect((await expectSameAsApi(page, api, { from: '2000-01-01T00:00', to: '2000-01-02T00:00' }, 'the year 2000')).length).toBe(0)

    const minute = new Date(start.created_at).toISOString().slice(0, 16) // the minute of the seed's view as a user, in UTC (the page's zone)
    const next = new Date(Date.parse(`${minute}:00Z`) + 10 * 60_000).toISOString().slice(0, 16)
    await apply(page, { from: minute, to: next })
    const around = await expectSameAsApi(page, api, { from: minute, to: next }, 'the ten minutes from the seed')
    expect(around.some((r) => idOf(r) === idOf(start)), 'the seed\'s row is inside the window ("from" is included)').toBe(true)
    // "to" is not included: a window that ENDS in the seed's minute does not hold the seed's row
    const before = new Date(Date.parse(`${minute}:00Z`) - 10 * 60_000).toISOString().slice(0, 16)
    await apply(page, { from: before, to: minute })
    const upTo = await expectSameAsApi(page, api, { from: before, to: minute }, 'the ten minutes before the seed\'s minute')
    expect(upTo.some((r) => idOf(r) === idOf(start)), 'a window that ends at the seed\'s minute does not hold it ("to" is not included)').toBe(false)

    // a window that ends before it begins is refused in words and nothing is asked
    const form = filterForm(page)
    await form.getByLabel(t('admin.audit.filter.from'), { exact: true }).fill(minute)
    await form.getByLabel(t('admin.audit.filter.to'), { exact: true }).fill(before)
    await form.getByRole('button', { name: t('admin.audit.filter.apply'), exact: true }).click()
    await expect(form.getByText(t('admin.audit.filter.toBeforeFrom'), { exact: true })).toBeVisible()
  })

  await test.step('an administrator id that is no id is refused in words', async () => {
    const form = filterForm(page)
    await form.getByLabel(t('admin.audit.filter.from'), { exact: true }).fill('')
    await form.getByLabel(t('admin.audit.filter.to'), { exact: true }).fill('')
    await form.getByLabel(t('admin.audit.filter.admin'), { exact: true }).fill('not-an-id')
    await form.getByRole('button', { name: t('admin.audit.filter.apply'), exact: true }).click()
    await expect(form.getByText(t('admin.audit.filter.adminInvalid'), { exact: true })).toBeVisible()
    await form.getByLabel(t('admin.audit.filter.admin'), { exact: true }).fill('')
  })

  await test.step('Clear filters gives the whole log back', async () => {
    await apply(page, { admin_id: a.id })
    await page.getByRole('button', { name: t('admin.audit.filter.clear'), exact: true }).click()
    await expect(page.getByRole('button', { name: t('admin.audit.filter.clear'), exact: true })).toBeDisabled()
    await expect(auditRowsOf(page)).toHaveCount(PAGE_SIZE)
    expect(await shownIds(page)).toEqual((await auditRows(api)).slice(0, PAGE_SIZE).map(idOf))
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 3  paging
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('3  paging: 50 rows a page by the platform\'s cursor; page 2 holds the older rows, no row is on two pages, and Previous gives page 1 back', async () => {
  const { win, api } = S()
  const page = win.page
  await apply(page, { action: 'audit.export' })
  const everything = (await auditRows(api, { action: 'audit.export' })).map(idOf)
  expect(everything.length, 'the seed wrote more than a page of exports').toBeGreaterThan(PAGE_SIZE)

  const pager = page.getByRole('navigation', { name: t('common.pagination.label') })
  const next = pager.getByRole('button', { name: t('common.pagination.next'), exact: true })
  const previous = pager.getByRole('button', { name: t('common.pagination.previous'), exact: true })

  await expect(pager.getByText(t('common.pagination.page', { n: 1 }), { exact: true })).toBeVisible()
  await expect(previous, 'nothing before the first page').toBeDisabled()
  await expect(next, 'more after it').toBeEnabled()
  const first = await shownIds(page)
  expect(first, 'page 1 is the newest fifty').toEqual(everything.slice(0, PAGE_SIZE))

  await next.click()
  await expect(pager.getByText(t('common.pagination.page', { n: 2 }), { exact: true })).toBeVisible()
  const expectedSecond = everything.slice(PAGE_SIZE, PAGE_SIZE * 2)
  await expect.poll(() => shownIds(page), { message: 'page 2 is the next fifty (or what is left)' }).toEqual(expectedSecond)
  const second = await shownIds(page)
  expect(second.filter((id) => first.includes(id)), 'no row is on two pages').toEqual([])
  expect(BigInt(second[0] ?? '0') < BigInt(first[first.length - 1] ?? '0'), 'page 2 is OLDER than page 1').toBe(true)
  if (everything.length <= PAGE_SIZE * 2) await expect(next, 'the last page has no next').toBeDisabled()

  await previous.click()
  await expect(pager.getByText(t('common.pagination.page', { n: 1 }), { exact: true })).toBeVisible()
  await expect.poll(() => shownIds(page), { message: 'Previous gives page 1 back, the same rows' }).toEqual(first)
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 4  details
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('4  details are a list of names and values, never a raw JSON dump', async () => {
  const { win, api, start, end } = S()
  const page = win.page
  await openAdminPath(page, 'a', '/admin/audit', h1(page, t('admin.audit.title'))) // a fresh page of the unfiltered log: the seed's rows are the newest
  await expect(auditRowsOf(page)).toHaveCount(PAGE_SIZE)

  await test.step('the start row lists its window and its end; the end row lists the window, the requests and who ended it', async () => {
    const startList = page.getByTestId(`admin-audit-row-${idOf(start)}`).getByRole('term')
    await expect(startList.filter({ hasText: /^impersonation_id$/ })).toHaveCount(1)
    await expect(startList.filter({ hasText: /^expires_at$/ })).toHaveCount(1)
    const endRow = page.getByTestId(`admin-audit-row-${idOf(end)}`)
    for (const name of ['impersonation_id', 'requests', 'ended_by']) await expect(endRow.getByRole('term').filter({ hasText: new RegExp(`^${escapeRegExp(name)}$`) })).toHaveCount(1)
    await expect(endRow.getByRole('definition').filter({ hasText: /^admin$/ }), 'ended_by is a plain word').toHaveCount(1)
    // every value of the details the platform holds is on the screen as a member of the list
    const raw = end.details
    for (const [key, value] of Object.entries(raw)) {
      if (typeof value === 'string' || typeof value === 'number') await expect(endRow.getByRole('definition').filter({ hasText: new RegExp(`^${escapeRegExp(String(value))}$`) }), `the value of ${key}`).toHaveCount(1)
    }
  })

  await test.step('nothing in the table is a brace, a quoted key or an object printed as text; the rows of other actions are read the same way', async () => {
    const text = (await auditTable(page).innerText()) ?? '' // innerText: the cells are separated; textContent glues a row into one long run of letters that looks like a key
    expect(/[{}]/.test(text), 'no brace in the table').toBe(false)
    expect(rawTextProblems(text), 'no raw JSON, stack, or secret-looking text in the table').toEqual([])
    const lists = await auditTable(page).locator('dl').count()
    expect(lists, 'rows with details show them as lists').toBeGreaterThan(0)
    // a row of every one of the seed's kinds reads without a brace: the platform's details for each hold no address
    const all = await auditRows(api, {})
    expect(all.slice(0, PAGE_SIZE).every(detailsHoldNoAddress), 'the details of the rows on the screen hold no address').toBe(true)
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 5  the export
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('5  Export CSV downloads the documented columns and the table\'s rows, and the log holds the `audit.export` row of that export, newest, written for the administrator who pressed it', async () => {
  const { win, api } = S()
  const page = win.page
  const a = adminFixture('a')
  await apply(page, { action: 'audit.export' })
  const onScreen = await shownIds(page)
  expect(onScreen.length).toBe(PAGE_SIZE)
  const mark = await auditMark(api)

  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: t('admin.audit.export.button'), exact: true }).click()])
  expect(download.suggestedFilename(), 'the file\'s name is the screen\'s').toMatch(/^audit-log-\d{4}-\d{2}-\d{2}\.csv$/)
  const text = readFileSync(await download.path(), 'utf8')
  await expect(page.getByText(t('admin.audit.export.done'), { exact: true })).toBeVisible()

  const csv = parseCsv(text).filter((r) => r.length > 1 || (r[0] ?? '') !== '')
  const [header, ...data] = csv
  await test.step('the header is the documented columns', async () => {
    expect(header, 'the file starts with the documented header').toEqual(CSV_COLUMNS)
  })

  await test.step('the rows are the table\'s, newest first, and the first row is the export\'s own', async () => {
    const column = (name: string): number => CSV_COLUMNS.indexOf(name)
    const ids = data.map((r) => r[column('id')] ?? '')
    const own = await expectAudit(api, { action: 'audit.export', admin: 'a', reasonContains: 'audit export', after: mark })
    expect(own, 'the export wrote exactly one row').toHaveLength(1)
    expect(ids[0], 'the file\'s first row is the export\'s own row, the newest').toBe(idOf(own[0] as AuditEntry))
    expect(data[0]?.[column('action')], 'and it is an audit.export').toBe('audit.export')
    expect([a.display_name, a.id], 'written for the administrator who pressed the button').toContain(data[0]?.[column('admin')])
    expect(ids.slice(1, 1 + PAGE_SIZE), 'then the table\'s rows, the same, in the same order').toEqual(onScreen)
    expect(data.every((r) => r[column('action')] === 'audit.export' && r[column('entry_type')] === 'action'), 'every row matches the filter that was applied').toBe(true)
    const everything = await auditRows(api, { action: 'audit.export' })
    expect(data.length, 'the file holds every row the filter matches, not one page').toBe(everything.length)
    expect(ids, 'and they are the platform\'s ids').toEqual(everything.map(idOf))
    expect(data.every((r) => r.length === CSV_COLUMNS.length), 'every row has every column').toBe(true)
  })

  await test.step('the file is the log and nothing else: no token, no key, no secret-looking text (its details column is JSON by nature: that is not what is looked for)', async () => {
    expect(rawTextProblems(text).filter((p) => /JWT|Bearer|private key|secret-looking/.test(p)), 'secret-shaped text in the file').toEqual([])
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 6  read-only
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('6  the page offers no control that edits or removes a row, and the API refuses PUT, PATCH and DELETE on /v1/admin/audit', async () => {
  const { win, api } = S()
  const page = win.page
  await openAdminPath(page, 'a', '/admin/audit', h1(page, t('admin.audit.title')))

  await test.step('the page: no button, link, field or box inside the table; no button anywhere named for editing or removing', async () => {
    await expect(auditRowsOf(page)).toHaveCount(PAGE_SIZE)
    const table = auditTable(page)
    for (const role of ['button', 'link', 'textbox', 'checkbox', 'combobox', 'radio', 'switch'] as const) {
      expect(await table.getByRole(role).count(), `the table holds no ${role}`).toBe(0)
    }
    expect(await page.getByRole('button', { name: /delete|remove|edit|erase|purge|redact|update|change|modify|truncate/i }).count(), 'no control of the page is named for changing the log').toBe(0)
    expect(await page.getByRole('checkbox').count(), 'no row can be picked').toBe(0)
    // what the page does offer: the filters, the export, the pager
    await expect(page.getByRole('button', { name: t('admin.audit.export.button'), exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: t('admin.audit.filter.apply'), exact: true })).toBeVisible()
  })

  await test.step('the API: PUT, PATCH, DELETE (and POST) on the log and on a row of it are 404 or 405, and the log is the same afterwards', async () => {
    const a = await adminApi(api, 'a')
    const before = (await auditRows(api)).map(idOf)
    const victim = before[0] ?? '1'
    const token = await adminToken(api, 'a')
    const refused: string[] = []
    for (const method of ['PUT', 'PATCH', 'DELETE', 'POST'] as const) {
      for (const path of ['/v1/admin/audit', `/v1/admin/audit/${victim}`]) {
        const res = await api.fetch(path, { method, headers: { Authorization: `Bearer ${token}` }, ...(method === 'DELETE' ? {} : { data: { reason: 'e2e must not change the log' } }) })
        const allow = res.headers()['allow'] ?? ''
        if (![404, 405].includes(res.status())) refused.push(`${method} ${path.replace(victim, '{id}')} -> ${res.status()}`)
        else if (res.status() === 405 && /\b(PUT|PATCH|DELETE)\b/.test(allow)) refused.push(`${method} ${path.replace(victim, '{id}')} allows ${allow}`)
      }
    }
    expect(refused, 'requests that were not refused as 404 or 405').toEqual([])
    // the control: the same URL IS served for a read, so the 404 and 405 above are about the verb
    expect((await a.get('/v1/admin/audit', { limit: 1 })).status(), 'GET on the log is served').toBe(200)
    expect((await auditRows(api)).map(idOf), 'the log is the same afterwards: nothing was changed or removed').toEqual(before)
  })
})
