// The MONITORING screens of the admin console, end to end (Phase 7, chunk C13, specs part 3; the exit criteria of chunk C6 and decisions 11 and 13 of Docs/phase-7-spec.md): admin `a` in a browser,
// the owner `b` on the user's own screens, a real send job of `b` at module 2 (a slowed sink keeps it alive for as long as the spec needs it), the real platform and its database behind them.
//
//   1  THE LIVE TABLE      /admin/jobs lists the job with its owner's address; a filter by address, by module and by status finds it and the opposite filter hides it (each hiding is read next to the
//                          finding it is the control of, and the platform's own answer is read as well as the table)
//   2  UPDATES BY ITSELF   the owner resumes and pauses the job through the API: the table's status changes within a few polls with no reload (a marker in the page survives, and the page asked for no document)
//   3  THE JOB PAGE        metadata, history; the two content sections show NOTHING and have written no audit row
//   4  RECIPIENTS          after "Show recipients and outcomes" the addresses are on the page and the `content.items` row (admin, the job, its owner, `content_view`, no address in its details) was in the
//                          audit log BEFORE the answer reached the page (the answer is held while the log is read); "Show message" renders one message in a sandboxed frame; hiding removes every address from
//                          the page's text; showing again is a second recorded view
//   5  THE TEMPLATE        after "Show message template" the subject as the spec sent it, the text part, the merge field; the HTML is only in an iframe with `sandbox=""` and a script in it did not run
//   6  ACTING FOR A USER   Resume, Pause and Cancel from the job page, each with a reason: the page shows the new status, the OWNER's own jobs screen shows the same one, the `job.*` row names the admin and
//                          the reason, a reason-less attempt shows the inline error and sends NOTHING, and a stale page's Resume of a job that is no longer paused shows the conflict's sentence and changes nothing (its Cancel of a cancelled job is an idempotent success, shown as cancelled)
//   7  AUDIT FIRST         an admin whose login is disabled in the middle of a session gets no content on the next click (the platform answers 401 and the app ends the session) and no row is written
//   8  CROSS-USER          a plain user's session: the admin pages are "Page not found" and ask the admin API nothing; every /v1/admin/jobs... URL is 403 `forbidden` with the plain user's Bearer (the owner's
//                          too) and with the disabled administrator's valid aal2 token, which writes no audit row either
//   9  AFTER THE END       the ended job's template says until when the platform keeps it
//
// WHAT E2E CANNOT DO, AND WHERE IT IS PROVEN INSTEAD. (a) A job OUT OF the 7-day window ("Message content is only kept for 7 days after a job ends..." sentence): a job cannot be aged in a stack that runs in
// minutes (the window is counted from `finished_at` by the database's clock), so the out-of-window view is proven by the db-tests `TestAdminContent_AfterTheWindowTheContentIsGoneTheViewIsStillAuditedAndTheOutcomesStay`
// (tests/harness/admin_content_audit_test.go: the view is audited all the same and the outcomes stay) and by the screen's own unit tests (web/src/pages/admin/monitor/content.test.tsx). (b) An audit insert that
// FAILS (no content may be returned): `TestAdminContent_TheAuditRowIsTheFirstStatementThatCanTouchContentAndWhenItFailsNoContentIsReadOrReturned`. (c) An administrator whose ROW is disabled while the login stays
// active (the platform's `forbidden` sentence on a content click): nothing in the API disables an admin row, so the mid-session test below disables the LOGIN (what the console can do) and
// `TestAdminStore_EveryMethodRefusesADisabledAdminAndALoginThatIsNoAdministrator` proves the store's refusal; the API side of the disabled administrator is in test 8.
//
// ONE SERIAL SPEC, ONE WINDOW. Tests 1 to 6 and 9 share one signed-in admin window (one TOTP code for the whole file) and one job, the owner has a second window on the user's own jobs screen. The sink is the
// shared one: its slow mode is for THIS spec's recipients only and is put back at the end. NOTHING HERE PRINTS A TOKEN, A SECRET OR AN ADDRESS LIST: assertions compare booleans, statuses and counts.
import { expect, test, type APIRequestContext, type Page, type Response as PwResponse } from '@playwright/test'
import type { AdminJobList } from '../src/api/adminTypesMonitor.ts'
import { t } from '../src/copy/index.ts'
import { jobStatusText } from '../src/copy/words.ts'
import { adminApi, adminToken, errorCode, admin as adminFixture } from './support/admin.ts'
import {
  attachPageOnFailure,
  bodyText,
  conflictLines,
  enterAdmin,
  expectAdminTextClean,
  expectSandboxedFrame,
  fieldOf,
  mainNav,
  openAdminPath,
  openApi,
  openWindow,
  pageSays,
  reasonField,
  watchRequests,
  watchSandbox,
  type OpenWindow,
} from './support/admin-monitor-ui.ts'
import { auditMark, auditMatches, detailsHoldNoAddress, expectAudit, expectNoAudit } from './support/audit.ts'
import { createSendDraft, endJob, getJob, startJob, waitForStatus } from './support/cross-api.ts'
import { aal2AtTheLoginService } from './support/enrolment.ts'
import { expectJobStatus, runId, signIn } from './support/cross-ui.ts'
import { recipients } from './support/data.ts'
import { h1 } from './support/flows-ui.ts'
import { sinkMode } from './support/sink.ts'
import { bearer, ready, user, type Session } from './support/users.ts'

const RUN = runId()

// the template of the job: unique to this run, with a script, a handler, a javascript: link and a form that a frame must not run
const SUBJECT = `Admin monitor ${RUN} {{first_name|friend}}`
const VISIBLE = `Admin monitor body ${RUN}`
const HTML =
  `<p style="color:#7a1f1f;font-weight:700">${VISIBLE} {{first_name|friend}}</p>` +
  `<script>window.top.__pwned=1;document.title='pwned'</script>` +
  `<img src=x onerror="window.top.__pwned=2">` +
  `<a href="javascript:window.top.__pwned=3">x</a>` +
  `<form action="/v1/jobs"><button>go</button></form>`
const TEXT = `Plain part ${RUN} {{first_name|friend}}`

/** The row that is checked against: the third recipient, whose merge field is `Person3` (createSendDraft gives row i the name Person<i+1>). */
const CHOSEN = 2

interface Setup {
  api: APIRequestContext
  owner: Session
  jobId: string
  addresses: string[]
  ownerEmail: string
  ownerId: string
  /** the audit log's newest row before anything of this spec was done */
  mark: bigint
  admin: OpenWindow
  ownerWindow: OpenWindow
}

let setup: Setup | undefined
let apiForCleanup: APIRequestContext | undefined
let ownerForCleanup: Session | undefined
let jobForCleanup: string | undefined

function S(): Setup {
  if (setup === undefined) throw new Error('the setup of the spec did not complete')
  return setup
}

const toRowId = (jobId: string): string => `admin-job-row-${jobId}`
const jobPath = (jobId: string): string => `/admin/jobs/${jobId}`

async function ownersMove(api: APIRequestContext, owner: Session, jobId: string, move: 'pause' | 'resume'): Promise<void> {
  const res = await api.post(`/v1/jobs/${jobId}/${move}`, { headers: bearer(owner) })
  expect(res.status(), `the owner's ${move} of the job answered ${res.status()} ${(await errorCode(res)) ?? ''}`).toBe(200)
}

test.describe.configure({ mode: 'serial', timeout: 180_000 })

test.beforeAll(async ({ browser, playwright }) => {
  test.setTimeout(360_000)
  const api = await openApi(playwright)
  apiForCleanup = api
  const owner = await ready(api, 'b')
  ownerForCleanup = owner
  const addresses = recipients(`am-${RUN}`, 12)

  // the job: module 2, to the sink, which holds each message for a few seconds (12 x 2.5 s), so that the job stays alive and can be paused and resumed
  await sinkMode(api, { data_delay_ms: 2500, delay_recipients: addresses })
  const started = await startJob(api, owner, await createSendDraft(api, owner, { module: 'm2', addresses, subject: SUBJECT, html: HTML, text: TEXT }))
  jobForCleanup = started.id
  await waitForStatus(api, owner, started.id, ['running'], 120_000)
  // paused at once: the job keeps still for the tests that read it (and the live-table test resumes it and pauses it again)
  await ownersMove(api, owner, started.id, 'pause')
  await waitForStatus(api, owner, started.id, ['paused'], 60_000)

  const mark = await auditMark(api)

  const admin = await openWindow(browser)
  await enterAdmin(admin.page, api, 'a', '/admin/jobs')
  await expect(h1(admin.page, t('admin.monitor.jobs.title'))).toBeVisible()

  const ownerWindow = await openWindow(browser)
  await signIn(ownerWindow.page, api, 'b', '/jobs')

  setup = { api, owner, jobId: started.id, addresses, ownerEmail: user('b').email, ownerId: user('b').id, mark, admin, ownerWindow }
})

test.afterAll(async () => {
  try {
    if (apiForCleanup !== undefined) await sinkMode(apiForCleanup, {})
    if (apiForCleanup !== undefined && ownerForCleanup !== undefined && jobForCleanup !== undefined) await endJob(apiForCleanup, ownerForCleanup, jobForCleanup)
    // the login of admin b was disabled by test 7 on purpose: whatever happened to that test, b is put back (a refusal "already active" is the normal case and is not an error)
    if (apiForCleanup !== undefined) {
      const a = await adminApi(apiForCleanup, 'a').catch(() => undefined)
      await a?.post(`/v1/admin/users/${adminFixture('b').id}/enable`, { reason: 'e2e cleanup of the admin monitor spec' }).catch(() => undefined)
    }
  } finally {
    await setup?.admin.context.close().catch(() => undefined)
    await setup?.ownerWindow.context.close().catch(() => undefined)
    await apiForCleanup?.dispose().catch(() => undefined)
  }
})

test.afterEach(async ({}, testInfo) => {
  await attachPageOnFailure(setup?.admin.page, testInfo)
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the jobs table
// ---------------------------------------------------------------------------------------------------------------------------------------------------

interface Filter {
  q: string
  module?: 'm1' | 'm2' | 'm3'
  status?: string
}

const jobsTable = (page: Page) => page.getByRole('table', { name: t('admin.monitor.jobs.caption') })

/** Fills the filter form of the jobs table, applies it, and returns the ids of the jobs the PLATFORM answered to that very query (the table is then judged separately). */
async function applyFilters(page: Page, f: Filter): Promise<string[]> {
  const form = page.getByRole('search', { name: t('admin.monitor.jobs.filters') })
  await form.getByLabel(t('admin.monitor.jobs.filter.user'), { exact: true }).fill(f.q)
  await form.getByLabel(t('admin.monitor.jobs.filter.module'), { exact: true }).selectOption({ label: f.module === undefined ? t('admin.monitor.jobs.filter.any') : t(`admin.monitor.module.${f.module}`) })
  const statusLabel = f.status === undefined ? t('admin.monitor.jobs.filter.any') : f.status === 'active' ? t('admin.monitor.jobs.filter.active') : jobStatusText(f.status)
  await form.getByLabel(t('admin.monitor.jobs.filter.status'), { exact: true }).selectOption({ label: statusLabel })
  const asked = (r: PwResponse): boolean => {
    const u = new URL(r.url())
    return (
      u.pathname === '/v1/admin/jobs' &&
      r.request().method() === 'GET' &&
      (u.searchParams.get('q') ?? '') === f.q &&
      (u.searchParams.get('module') ?? '') === (f.module ?? '') &&
      (u.searchParams.get('status') ?? '') === (f.status ?? '')
    )
  }
  const answered = page.waitForResponse(asked)
  await form.getByRole('button', { name: t('admin.monitor.jobs.filter.apply'), exact: true }).click()
  const body = (await (await answered).json()) as AdminJobList
  await expect(jobsTable(page), 'the table has loaded the filtered list').not.toHaveAttribute('aria-busy', 'true')
  return body.jobs.map((j) => j.id)
}

test('1  the live table lists the job with its owner\'s address; a filter by address, module and status finds it and the opposite filter hides it', async () => {
  const { admin, jobId, ownerEmail } = S()
  const page = admin.page
  const row = page.getByTestId(toRowId(jobId))
  const status = page.getByTestId(`admin-job-status-${jobId}`)
  const otherEmail = user('a').email

  await test.step('the owner\'s filter finds it: the row names the owner, the module, the kind and the status', async () => {
    const ids = await applyFilters(page, { q: ownerEmail })
    expect(ids, 'the platform lists the job for its owner\'s address').toContain(jobId)
    await expect(row).toBeVisible()
    await expect(row).toContainText(ownerEmail)
    await expect(row).toContainText(t('admin.monitor.module.m2'))
    await expect(row).toContainText(t('admin.monitor.kind.send'))
    await expect(status).toHaveText(jobStatusText('paused'))
  })

  await test.step('status: Paused and Active find it, Running and Failed hide it', async () => {
    expect(await applyFilters(page, { q: ownerEmail, status: 'paused' })).toContain(jobId)
    await expect(row).toBeVisible()
    expect(await applyFilters(page, { q: ownerEmail, status: 'active' })).toContain(jobId)
    await expect(row).toBeVisible()
    for (const wrong of ['running', 'failed']) {
      const ids = await applyFilters(page, { q: ownerEmail, status: wrong })
      expect(ids, `the platform does not list a paused job under ${wrong}`).not.toContain(jobId)
      await expect(row, `the table does not show a paused job under ${wrong}`).toHaveCount(0)
    }
  })

  await test.step('module: Module 2 finds it, Module 1 hides it', async () => {
    expect(await applyFilters(page, { q: ownerEmail, module: 'm2' })).toContain(jobId)
    await expect(row).toBeVisible()
    const ids = await applyFilters(page, { q: ownerEmail, module: 'm1' })
    expect(ids, 'the platform does not list a module 2 job under module 1').not.toContain(jobId)
    await expect(row).toHaveCount(0)
  })

  await test.step('address: another user\'s address hides it, and every row the table shows then is that user\'s', async () => {
    const ids = await applyFilters(page, { q: otherEmail })
    expect(ids, 'the platform does not list the job under another user\'s address').not.toContain(jobId)
    await expect(row).toHaveCount(0)
    const shown = jobsTable(page).getByTestId(/^admin-job-row-/)
    const count = await shown.count()
    for (let i = 0; i < count; i++) await expect(shown.nth(i)).toContainText(otherEmail)
  })

  await test.step('Clear filters empties the form and disables itself; the owner\'s filter is applied again for the next tests', async () => {
    const clear = page.getByRole('button', { name: t('admin.monitor.jobs.filter.clear'), exact: true })
    await clear.click()
    await expect(clear).toBeDisabled()
    await expect(page.getByLabel(t('admin.monitor.jobs.filter.user'), { exact: true })).toHaveValue('')
    expect(await applyFilters(page, { q: ownerEmail })).toContain(jobId)
    await expect(row).toBeVisible()
  })
})

test('2  the table updates without a reload when the job changes state: the owner resumes and pauses it, and the status follows within a few polls', async () => {
  const { admin, api, owner, jobId, ownerEmail } = S()
  const page = admin.page
  const status = page.getByTestId(`admin-job-status-${jobId}`)

  expect(await applyFilters(page, { q: ownerEmail })).toContain(jobId)
  await expect(status).toHaveText(jobStatusText('paused'))

  // a marker the page keeps only while it is NOT reloaded, and a count of the documents it asks for from now on
  await page.evaluate(() => {
    Reflect.set(window, '__e2eNotReloaded', 1)
  })
  const net = watchRequests(page)
  const before = net.documents()

  await ownersMove(api, owner, jobId, 'resume')
  await expect(status, 'the table says Running once the page has asked again (every 3 seconds)').toHaveText(jobStatusText('running'), { timeout: 30_000 })
  await ownersMove(api, owner, jobId, 'pause')
  await expect(status, 'and Paused again').toHaveText(jobStatusText('paused'), { timeout: 30_000 })

  expect(await page.evaluate(() => Reflect.get(window, '__e2eNotReloaded')), 'the page was not reloaded: its marker is still there').toBe(1)
  expect(net.documents() - before, 'the page asked for no document: the table updated by itself').toBe(0)
  expect(net.count('GET', /^\/v1\/admin\/jobs$/), 'the table asked the platform again, by itself, more than once').toBeGreaterThanOrEqual(2)
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the job's page
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('3  the job page shows the metadata and the history, and its two content sections show nothing and have written no audit row', async () => {
  const { admin, api, jobId, addresses, ownerEmail, mark } = S()
  const page = admin.page
  const short = jobId.slice(0, 8)

  await page.getByTestId(toRowId(jobId)).getByRole('link', { name: t('admin.monitor.jobs.open', { id: short }), exact: true }).click()
  await expect(h1(page, t('admin.monitor.job.title'))).toBeVisible()
  await expect(page.getByText(t('admin.monitor.job.description', { id: short, email: ownerEmail }), { exact: true })).toBeVisible()

  await test.step('summary: status, owner, id, module, kind, and the counts of the preview', async () => {
    await expect(page.getByTestId(`admin-job-status-${jobId}`)).toHaveText(jobStatusText('paused'))
    await expect(page.getByText(t('admin.monitor.job.pausedFrom', { status: jobStatusText('running') }), { exact: true })).toBeVisible()
    await expect(fieldOf(page, t('admin.monitor.job.user')).getByRole('link', { name: ownerEmail, exact: true })).toBeVisible()
    await expect(fieldOf(page, t('admin.monitor.job.id'))).toHaveText(jobId)
    await expect(fieldOf(page, t('admin.monitor.job.module'))).toHaveText(t('admin.monitor.module.m2'))
    await expect(fieldOf(page, t('admin.monitor.job.kind'))).toHaveText(t('admin.monitor.kind.send'))
    await expect(fieldOf(page, t('admin.monitor.job.rows'))).toHaveText(String(addresses.length))
  })

  await test.step('history: the owner\'s own pause is there, and nothing in it is an address or a reason', async () => {
    const history = page.getByRole('table', { name: t('admin.monitor.events.caption') })
    await expect(history).toContainText(t('admin.monitor.events.moveText', { from: jobStatusText('running'), to: jobStatusText('paused') }))
    await expect(history).toContainText(t('admin.monitor.event.by.user'))
  })

  await test.step('both content sections are closed: a button, a sentence that says the viewing is recorded, and nothing of the job\'s content on the page', async () => {
    await expect(page.getByRole('button', { name: t('admin.monitor.items.show'), exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: t('admin.monitor.template.show'), exact: true })).toBeVisible()
    await expect(page.getByText(t('admin.monitor.items.note'), { exact: true })).toBeVisible()
    await expect(page.getByText(t('admin.monitor.template.note'), { exact: true })).toBeVisible()
    await expect(page.getByRole('table', { name: t('admin.monitor.items.caption') })).toHaveCount(0)
    expect(await pageSays(page, addresses[0] ?? ''), 'no recipient address is on the page before the button is pressed').toBe(false)
    expect(await pageSays(page, SUBJECT), 'the template\'s subject is not on the page before the button is pressed').toBe(false)
    expect(await pageSays(page, VISIBLE), 'the template\'s text is not on the page before the button is pressed').toBe(false)
    await expect(page.locator('[data-testid=preview-frame]'), 'no frame of a template is on the page').toHaveCount(0)
  })

  await test.step('reading the table and the page (metadata) wrote no content view; the log has no row of any of the three content actions for this job', async () => {
    for (const action of ['content.items', 'content.template', 'content.message']) await expectNoAudit(api, { action, targetId: jobId, after: mark })
    await expectAdminTextClean(page, 'the job page')
  })
})

test('4  recipients and outcomes: the audit row is written before the addresses reach the page; hiding removes them; showing again is a second recorded view', async () => {
  const { admin, api, jobId, addresses, ownerId, mark } = S()
  const page = admin.page
  const itemsUrl = (url: URL): boolean => url.pathname === `/v1/admin/jobs/${jobId}/items`

  // the answer is HELD while the audit log is read: what the log says at that moment is what the page could not yet have seen
  let rowsWhenTheAnswerArrived = -1
  await page.route(itemsUrl, async (route) => {
    const response = await route.fetch()
    rowsWhenTheAnswerArrived = (await auditMatches(api, { action: 'content.items', admin: 'a', targetUser: ownerId, targetId: jobId, after: mark })).length
    await route.fulfill({ response })
  })
  try {
    await page.getByRole('button', { name: t('admin.monitor.items.show'), exact: true }).click()
    const table = page.getByRole('table', { name: t('admin.monitor.items.caption') })
    await expect(table, 'the recipients table appears').toBeVisible()
    await expect(table.getByRole('row'), 'one row for each of the job\'s lines, and the header').toHaveCount(addresses.length + 1)
    for (const address of addresses) await expect(table).toContainText(address)
  } finally {
    await page.unroute(itemsUrl)
  }
  expect(rowsWhenTheAnswerArrived, 'the content.items row was in the audit log before the page received a single address').toBe(1)

  await test.step('the row: the admin, the job, its owner, a content view with the fixed reason, and ids only in its details', async () => {
    const rows = await expectAudit(api, { action: 'content.items', admin: 'a', targetUser: ownerId, targetId: jobId, entryType: 'content_view', reasonContains: 'monitoring view', after: mark })
    expect(rows, 'one click is one recorded view').toHaveLength(1)
    expect(rows.every(detailsHoldNoAddress), 'the audit row holds no address').toBe(true)
  })

  const table = page.getByRole('table', { name: t('admin.monitor.items.caption') })
  const watch = await watchSandbox(page)

  await test.step('one message: it is rendered for the recipient in a sandboxed frame, and what the frame holds does nothing', async () => {
    const chosen = addresses[CHOSEN] ?? ''
    const person = `Person${CHOSEN + 1}`
    await table.getByRole('row').filter({ hasText: chosen }).getByRole('button', { name: /^Show message for line \d+$/ }).click()
    const dialog = page.getByRole('dialog', { name: /^Message for line \d+$/ })
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText(`Admin monitor ${RUN} ${person}`, { exact: true }), 'the subject, rendered for this recipient').toBeVisible()
    const frame = dialog.getByTestId('preview-frame')
    await expectSandboxedFrame(frame, 'the message frame')
    const inner = frame.contentFrame()
    await expect(inner.locator('body'), 'the frame shows the message rendered for this recipient').toContainText(`${VISIBLE} ${person}`)
    await expect(inner.locator('p').first(), 'the message\'s own style applies inside its frame').toHaveCSS('color', 'rgb(122, 31, 31)')
    await inner.getByRole('link', { name: 'x', exact: true }).click()
    await inner.getByRole('button', { name: 'go', exact: true }).click()
    await expect(dialog.getByRole('region', { name: t('admin.monitor.message.textRegion') })).toContainText(`Plain part ${RUN} ${person}`)
    expect(await bodyText(page).then((text) => text.includes(VISIBLE)), 'the message\'s HTML is not rendered in the page\'s own document').toBe(false)
    await watch.expectNothingRan('the message frame')
    await expectAudit(api, { action: 'content.message', admin: 'a', targetUser: ownerId, entryType: 'content_view', after: mark })

    // closed by its own button: the focus is inside the frame (a keystroke in it does not reach the page); Escape and the focus's return are the accessibility spec's
    await dialog.getByRole('button', { name: t('common.dialog.close'), exact: true }).click()
    await expect(dialog).toBeHidden()
    expect(await pageSays(page, person), 'the message is gone from the page once its dialog is closed').toBe(false)
  })

  await test.step('hiding the section removes every address from the page', async () => {
    const recorded = (await auditMatches(api, { action: 'content.items', admin: 'a', targetId: jobId, after: mark })).length
    await page.getByRole('button', { name: t('admin.monitor.items.hide'), exact: true }).click()
    await expect(table).toHaveCount(0)
    for (const address of addresses) expect(await pageSays(page, address), 'an address of the list is still on the page after the section was hidden').toBe(false)
    await expect(page.getByRole('button', { name: t('admin.monitor.items.show'), exact: true })).toBeVisible()
    expect((await auditMatches(api, { action: 'content.items', admin: 'a', targetId: jobId, after: mark })).length, 'hiding writes no row').toBe(recorded)
  })

  await test.step('showing it again is a second view, and a second row', async () => {
    await page.getByRole('button', { name: t('admin.monitor.items.show'), exact: true }).click()
    await expect(table).toContainText(addresses[0] ?? '')
    expect((await auditMatches(api, { action: 'content.items', admin: 'a', targetId: jobId, after: mark })).length, 'each press of the button is one recorded view').toBe(2)
    await expectAdminTextClean(page, 'the job page with its recipients open')
    await page.getByRole('button', { name: t('admin.monitor.items.hide'), exact: true }).click()
    await expect(table).toHaveCount(0)
  })
})

test('5  the template: the subject as the spec sent it, the text and the merge field in the page, the HTML only in a frame with sandbox="" in which a script does not run; hiding removes it all', async () => {
  const { admin, api, jobId, ownerId, mark } = S()
  const page = admin.page
  const watch = await watchSandbox(page)

  const markTemplate = await auditMark(api)
  await expect(page.getByRole('button', { name: t('admin.monitor.template.show'), exact: true })).toBeVisible()
  let rowsWhenTheAnswerArrived = -1
  const contentUrl = (url: URL): boolean => url.pathname === `/v1/admin/jobs/${jobId}/content`
  await page.route(contentUrl, async (route) => {
    const response = await route.fetch()
    rowsWhenTheAnswerArrived = (await auditMatches(api, { action: 'content.template', admin: 'a', targetUser: ownerId, targetId: jobId, after: markTemplate })).length
    await route.fulfill({ response })
  })
  try {
    await page.getByRole('button', { name: t('admin.monitor.template.show'), exact: true }).click()
    await expect(page.getByText(SUBJECT, { exact: true }), 'the subject exactly as it was sent').toBeVisible()
  } finally {
    await page.unroute(contentUrl)
  }
  expect(rowsWhenTheAnswerArrived, 'the content.template row was in the audit log before the page received the template').toBe(1)
  const rows = await expectAudit(api, { action: 'content.template', admin: 'a', targetUser: ownerId, targetId: jobId, entryType: 'content_view', reasonContains: 'monitoring view', after: mark })
  expect(rows.every(detailsHoldNoAddress), 'the audit row holds no template text and no address').toBe(true)

  await test.step('the text part and the merge field are in the page; the HTML is not', async () => {
    await expect(page.getByRole('region', { name: t('admin.monitor.message.textRegion') })).toContainText(TEXT)
    await expect(page.getByRole('listitem').filter({ hasText: /^first_name$/ })).toHaveCount(1)
    expect(await pageSays(page, VISIBLE), 'the HTML\'s visible text is not in the page\'s own document').toBe(false)
    expect(await pageSays(page, '__pwned'), 'the HTML\'s script is not in the page\'s own document').toBe(false)
  })

  await test.step('the HTML is in ONE frame: sandbox="" exactly, a srcdoc that holds the script as text, and nothing ran', async () => {
    const frame = page.getByTestId('preview-frame')
    await expectSandboxedFrame(frame, 'the template frame')
    await expect(frame).toHaveAttribute('srcdoc', /__pwned/)
    const inner = frame.contentFrame()
    await expect(inner.locator('body')).toContainText(VISIBLE)
    await inner.getByRole('link', { name: 'x', exact: true }).click()
    await inner.getByRole('button', { name: 'go', exact: true }).click()
    await watch.expectNothingRan('the template frame')
    await expectAdminTextClean(page, 'the job page with its template open')
  })

  await test.step('hiding the section removes the subject, the text and the merge fields from the page, and the frame', async () => {
    await page.getByRole('button', { name: t('admin.monitor.template.hide'), exact: true }).click()
    await expect(page.locator('[data-testid=preview-frame]')).toHaveCount(0)
    expect(await pageSays(page, SUBJECT), 'the subject is gone').toBe(false)
    expect(await pageSays(page, `Plain part ${RUN}`), 'the text is gone').toBe(false)
    expect(await pageSays(page, 'first_name'), 'the merge fields are gone').toBe(false)
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// acting for a user
// ---------------------------------------------------------------------------------------------------------------------------------------------------

const actionButton = (page: Page, open: 'pause' | 'resume' | 'cancel') => page.getByRole('button', { name: t(`admin.monitor.act.${open}.open`), exact: true })

/** Opens the action's dialog, types the reason, presses the dialog's own confirm button, and waits for the dialog to go. */
async function actWithReason(page: Page, action: 'pause' | 'resume' | 'cancel', reason: string): Promise<void> {
  await actionButton(page, action).click()
  const dialog = page.getByRole('dialog', { name: t(`admin.monitor.act.${action}.title`) })
  await expect(dialog).toBeVisible()
  await reasonField(dialog).fill(reason)
  await dialog.getByRole('button', { name: t(`admin.monitor.act.${action}.confirm`), exact: true }).click()
  await expect(dialog, 'the dialog closes when the platform has done it').toBeHidden()
  await expect(page.getByRole('status').filter({ hasText: t(`admin.monitor.act.${action}.done`) })).toBeVisible()
}

test('6  acting for the user: Resume, Pause and Cancel from the job page, each with a reason; the owner\'s own screen follows; a stale page\'s Resume is refused, its Cancel of a cancelled job is a success', async () => {
  test.setTimeout(420_000)
  const { admin, ownerWindow, api, owner, jobId, ownerId, mark } = S()
  const page = admin.page
  const ownerPage = ownerWindow.page
  const adminId = adminFixture('a').id
  const status = page.getByTestId(`admin-job-status-${jobId}`)
  const markActing = await auditMark(api)

  await expect(status).toHaveText(jobStatusText('paused'))
  await expectJobStatus(ownerPage, jobId, 'paused', 30_000)

  // a SECOND tab of the admin, loaded now and then held still: it keeps showing the job as it is now (paused, with its Cancel button), however the job moves afterwards. It is the "other administrator"
  // whose page is out of date, and the way to meet what the platform says to a move that no longer fits the job: a refusal (Resume of a job that is not paused) and an idempotent success (Cancel of a cancelled job).
  const stale = await admin.context.newPage()
  await openAdminPath(stale, 'a', jobPath(jobId), h1(stale, t('admin.monitor.job.title')))
  await expect(stale.getByTestId(`admin-job-status-${jobId}`)).toHaveText(jobStatusText('paused'))
  await expect(actionButton(stale, 'cancel')).toBeVisible()
  await stale.route((url) => url.pathname === `/v1/admin/jobs/${jobId}`, (route) => route.abort())

  await test.step('a reason-less attempt: the inline error, no request, no row, the job as it was', async () => {
    const net = watchRequests(page)
    await actionButton(page, 'resume').click()
    const dialog = page.getByRole('dialog', { name: t('admin.monitor.act.resume.title') })
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: t('admin.monitor.act.resume.confirm'), exact: true }).click()
    await expect(dialog.getByText(t('admin.monitor.reason.tooShort'), { exact: true }), 'the inline error under the reason field').toBeVisible()
    await expect(dialog, 'the dialog stays open').toBeVisible()
    expect(net.count('POST', /^\/v1\/admin\/jobs\/[^/]+\/(pause|resume|cancel)$/), 'nothing was sent').toBe(0)
    await expectNoAudit(api, { action: 'job.resume', after: markActing })
    expect((await getJob(api, owner, jobId)).status, 'the job did not move').toBe('paused')
    // two characters are still too short
    await reasonField(dialog).fill('ab')
    await dialog.getByRole('button', { name: t('admin.monitor.act.resume.confirm'), exact: true }).click()
    await expect(dialog.getByText(t('admin.monitor.reason.tooShort'), { exact: true })).toBeVisible()
    expect(net.count('POST', /^\/v1\/admin\/jobs\/[^/]+\/(pause|resume|cancel)$/), 'nothing was sent for a reason of two characters').toBe(0)
    await dialog.getByRole('button', { name: t('admin.monitor.reason.back'), exact: true }).click()
    await expect(dialog).toBeHidden()
  })

  await test.step('Resume with a reason: Running on the page, Running on the owner\'s own jobs screen, the job.resume row, the history', async () => {
    await actWithReason(page, 'resume', `e2e resume ${RUN}`)
    await expect(status).toHaveText(jobStatusText('running'))
    await expectJobStatus(ownerPage, jobId, 'running', 40_000)
    const rows = await expectAudit(api, { action: 'job.resume', admin: 'a', targetUser: ownerId, targetId: jobId, reasonContains: `e2e resume ${RUN}`, entryType: 'action', after: markActing })
    expect(rows).toHaveLength(1)
    expect(rows[0]?.details['from_status'], 'the row says where the job was').toBe('paused')
    expect(rows[0]?.details['to_status'], 'and where it went').toBe('running')
    expect(rows.every(detailsHoldNoAddress)).toBe(true)
    const history = page.getByRole('table', { name: t('admin.monitor.events.caption') })
    await expect(history).toContainText(t('admin.monitor.events.moveText', { from: jobStatusText('paused'), to: jobStatusText('running') }))
    await expect(history).toContainText(t('admin.monitor.event.by.admin', { name: adminFixture('a').display_name }))
  })

  await test.step('Pause with a reason: Paused on the page and on the owner\'s screen, the job.pause row', async () => {
    await actWithReason(page, 'pause', `e2e pause ${RUN}`)
    await expect(status).toHaveText(jobStatusText('paused'))
    await expectJobStatus(ownerPage, jobId, 'paused', 40_000)
    await expectAudit(api, { action: 'job.pause', admin: 'a', targetUser: ownerId, targetId: jobId, reasonContains: `e2e pause ${RUN}`, after: markActing })
  })

  await test.step('Cancel with a reason: Cancelling or Cancelled, then Cancelled, on the page and on the owner\'s screen; the job.cancel row; no control is left', async () => {
    await actWithReason(page, 'cancel', `e2e cancel ${RUN}`)
    await expect(status).toHaveText(new RegExp(`^(${jobStatusText('cancelling')}|${jobStatusText('cancelled')})$`))
    await waitForStatus(api, owner, jobId, ['cancelled'], 120_000)
    await expect(status, 'the page follows the job to its end').toHaveText(jobStatusText('cancelled'), { timeout: 40_000 })
    await expectJobStatus(ownerPage, jobId, 'cancelled', 40_000)
    await expectAudit(api, { action: 'job.cancel', admin: 'a', targetUser: ownerId, targetId: jobId, reasonContains: `e2e cancel ${RUN}`, after: markActing })
    await expect(page.getByText(t('admin.monitor.act.none'), { exact: true })).toBeVisible()
    await expect(actionButton(page, 'cancel')).toHaveCount(0)
  })

  await test.step('the stale tab: its Resume of a job that is no longer paused is REFUSED (409 conflict, in the catalogue\'s words, nothing changed); its Cancel of a job that is already cancelled is an idempotent success', async () => {
    const markStale = await auditMark(api)
    await expect(stale.getByTestId(`admin-job-status-${jobId}`), 'the held-still tab still shows the job paused').toHaveText(jobStatusText('paused'))

    // the move the job's store really refuses for a job that is not paused: Resume (resumeMove: "not_paused"), the same word for the owner's own resume
    await actionButton(stale, 'resume').click()
    const refused = stale.getByRole('dialog', { name: t('admin.monitor.act.resume.title') })
    await reasonField(refused).fill(`e2e conflict ${RUN}`)
    await refused.getByRole('button', { name: t('admin.monitor.act.resume.confirm'), exact: true }).click()
    const alert = refused.getByRole('alert')
    await expect(alert, 'the dialog shows the platform\'s refusal in words').toBeVisible()
    await expect(alert).toContainText(t('error.conflict.not_paused'))
    expect(conflictLines().some((line) => line === t('error.conflict.not_paused')), 'and it is one of the catalogue\'s sentences for a refused move').toBe(true)
    await expect(refused, 'the dialog stays open').toBeVisible()
    await expectNoAudit(api, { action: 'job.resume', reasonContains: `e2e conflict ${RUN}`, after: markStale })
    expect((await getJob(api, owner, jobId)).status, 'the job is as it was').toBe('cancelled')
    await refused.getByRole('button', { name: t('admin.monitor.reason.back'), exact: true }).click()
    await expect(refused).toBeHidden()

    // a cancel of a job that is already cancelled is the same move on the same end state: the platform answers 200 with the job as it is (the page then shows it as cancelled), and the move is audited with the
    // same status on both sides, as a pause of a job already paused is
    await expect(stale.getByTestId(`admin-job-status-${jobId}`), 'the held-still tab still shows the job paused').toHaveText(jobStatusText('paused'))
    await actWithReason(stale, 'cancel', `e2e again ${RUN}`)
    await expect(stale.getByTestId(`admin-job-status-${jobId}`), 'the page shows the job as the platform answered: cancelled').toHaveText(jobStatusText('cancelled'))
    await expect(stale.getByText(t('admin.monitor.act.none'), { exact: true })).toBeVisible()
    expect((await getJob(api, owner, jobId)).status, 'the job is cancelled, as it was').toBe('cancelled')
    const again = await expectAudit(api, { action: 'job.cancel', admin: 'a', targetUser: ownerId, targetId: jobId, reasonContains: `e2e again ${RUN}`, after: markStale })
    expect(again, 'one row for the repeated cancel').toHaveLength(1)
    expect([again[0]?.details['from_status'], again[0]?.details['to_status']], 'it says the job was cancelled and is cancelled').toEqual(['cancelled', 'cancelled'])
    await stale.close()
  })

  await test.step('what the platform wrote about all of it holds ids and words and names the administrator; the page says none of it raw', async () => {
    const rows = [
      ...(await auditMatches(api, { action: 'job.resume', admin: 'a', targetUser: ownerId, after: mark })),
      ...(await auditMatches(api, { action: 'job.pause', admin: 'a', targetUser: ownerId, after: mark })),
      ...(await auditMatches(api, { action: 'job.cancel', admin: 'a', targetUser: ownerId, after: mark })),
    ]
    expect(rows.length, 'one row for each of the three moves').toBeGreaterThanOrEqual(3)
    expect(rows.every(detailsHoldNoAddress), 'no address in any of them').toBe(true)
    expect(rows.every((r) => r.admin.id === adminId && r.entry_type === 'action'), 'every row names admin a and is an action').toBe(true)
    await expectAdminTextClean(page, 'the job page after the moves')
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// audit first, in the browser
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('7  an administrator whose login is disabled in the middle of a session gets no content on the next click, and no row is written', async ({ browser }) => {
  test.setTimeout(240_000)
  const { api, jobId, addresses } = S()
  const second = await openWindow(browser)
  const b = adminFixture('b')
  try {
    // admin b is the one whose login is switched off, so that the shared window of admin a is not touched; b's window is on the page of the (ended) job, which polls nothing
    await enterAdmin(second.page, api, 'b', jobPath(jobId))
    await expect(h1(second.page, t('admin.monitor.job.title'))).toBeVisible()
    const showRecipients = second.page.getByRole('button', { name: t('admin.monitor.items.show'), exact: true })
    await expect(showRecipients).toBeVisible()

    const a = await adminApi(api, 'a')
    const markDisabled = await auditMark(api)
    await a.postJson(`/v1/admin/users/${b.id}/disable`, { reason: `e2e mid-session ${RUN}` })
    try {
      await showRecipients.click()
      // the platform answers 401 (an inactive login is no login: the same answer as no token) and the app ends the session; or it answers `forbidden` and shows that sentence: never content
      const signedOut = h1(second.page, t('auth.signIn.title'))
      const forbidden = second.page.getByText(t('error.forbidden'), { exact: true })
      await expect(signedOut.or(forbidden), 'the click gets no content: the session ends, or the platform\'s refusal is shown').toBeVisible({ timeout: 40_000 })
      for (const address of addresses) expect(await pageSays(second.page, address), 'no address of the list reached the page').toBe(false)
      expect(await second.page.getByRole('table', { name: t('admin.monitor.items.caption') }).count(), 'no recipients table').toBe(0)
    } finally {
      await a.postJson(`/v1/admin/users/${b.id}/enable`, { reason: `e2e restored after the mid-session test ${RUN}` })
    }
    // the audit log: nobody saw content as b, so there is no content row of b after the mark; the two rows that ARE there are the disable and the enable
    await expectNoAudit(api, { action: 'content.items', admin: 'b', targetId: jobId, after: markDisabled })
    await expectNoAudit(api, { action: 'content.message', admin: 'b', after: markDisabled })
    await expectAudit(api, { action: 'user.disable', admin: 'a', targetUser: b.id, reasonContains: 'e2e mid-session', after: markDisabled })
    await expectAudit(api, { action: 'user.enable', admin: 'a', targetUser: b.id, reasonContains: 'e2e restored', after: markDisabled })
    // restored: b's own token works again (the control: the refusal was the switch, not a broken session)
    const res = await api.get('/v1/admin/me', { headers: { Authorization: `Bearer ${await adminToken(api, 'b')}` } })
    expect(res.status(), 'admin b is an administrator again').toBe(200)
  } finally {
    await second.context.close().catch(() => undefined)
  }
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// cross-user
// ---------------------------------------------------------------------------------------------------------------------------------------------------

function aalOf(token: string): string | undefined {
  const payload = token.split('.')[1]
  return payload === undefined ? undefined : (JSON.parse(Buffer.from(payload, 'base64url').toString('utf8')) as { aal?: string }).aal
}

test('8  a plain user: the admin pages are "Page not found" and ask the admin API nothing, and every /v1/admin/jobs URL is 403 `forbidden` (the owner\'s Bearer too, and a disabled administrator\'s aal2 token)', async ({ browser }) => {
  test.setTimeout(240_000)
  const { api, jobId, addresses, ownerEmail, owner } = S()
  const markCross = await auditMark(api)
  const plain = await ready(api, 's')
  // Phase 8: the platform enrols nobody who is not an active administrator, so the disabled administrator's genuine aal2 token is the one a person who knows the password makes at the login service. That service takes ONE
  // enrolment of a login at aal1 (a second is 403 insufficient_aal: run 46257096661), and admin-access.spec.ts already enrolled this login: the helper answers the factor that spec made (no enrolment here)
  const disabledToken = (await aal2AtTheLoginService(api, 'disabled')).accessToken
  expect(aalOf(disabledToken), 'the disabled administrator\'s token is a valid aal2 token (the control: the refusal below is not about the second step)').toBe('aal2')
  expect(aalOf(plain.accessToken), 'a plain user\'s session is aal1').toBe('aal1')

  const routes: Array<{ method: 'GET' | 'POST'; path: string }> = [
    { method: 'GET', path: '/v1/admin/jobs' },
    { method: 'GET', path: `/v1/admin/jobs/${jobId}` },
    { method: 'GET', path: `/v1/admin/jobs/${jobId}/items` },
    { method: 'GET', path: `/v1/admin/jobs/${jobId}/content` },
    { method: 'GET', path: `/v1/admin/jobs/${jobId}/items/1/message` },
    { method: 'POST', path: `/v1/admin/jobs/${jobId}/cancel` },
    { method: 'POST', path: `/v1/admin/jobs/${jobId}/pause` },
    { method: 'POST', path: `/v1/admin/jobs/${jobId}/resume` },
  ]
  const call = (token: string, r: (typeof routes)[number]) =>
    r.method === 'GET'
      ? api.get(r.path, { headers: { Authorization: `Bearer ${token}` } })
      : api.post(r.path, { headers: { Authorization: `Bearer ${token}` }, data: { reason: `e2e plain user ${RUN}` } })

  await test.step('with the Bearer of a plain user, of the job\'s owner and of the disabled administrator: 403 forbidden on every URL', async () => {
    const wrong: string[] = []
    for (const [who, token] of [['a plain user', plain.accessToken], ['the owner', owner.accessToken], ['the disabled administrator', disabledToken]] as const) {
      for (const r of routes) {
        const res = await call(token, r)
        if (res.status() !== 403 || (await errorCode(res)) !== 'forbidden') wrong.push(`${who}: ${r.method} ${r.path.replace(jobId, '{id}')} -> ${res.status()}`)
      }
    }
    expect(wrong, 'URLs that did not answer 403 forbidden').toEqual([])
    // the control: the same URLs are not closed to an administrator (the list and the metadata; the content ones would write rows)
    const aToken = await adminToken(api, 'a')
    expect((await call(aToken, routes[0] as (typeof routes)[number])).status(), 'the list answers an administrator').toBe(200)
    expect((await call(aToken, routes[1] as (typeof routes)[number])).status(), 'the job answers an administrator').toBe(200)
  })

  await test.step('nothing was read and nothing was moved: no content row, no move row, and the job is as it was', async () => {
    for (const action of ['content.items', 'content.template', 'content.message', 'job.pause', 'job.resume', 'job.cancel']) await expectNoAudit(api, { action, after: markCross })
    expect((await getJob(api, owner, jobId)).status).toBe('cancelled')
  })

  await test.step('in the browser: the admin pages of a plain user are the page an unknown address shows, with no Admin entry, and nothing asked of the admin API', async () => {
    const win = await openWindow(browser)
    try {
      const asked: string[] = []
      win.page.on('request', (r) => {
        const p = new URL(r.url()).pathname
        if (p.startsWith('/v1/admin/')) asked.push(p)
      })
      await signIn(win.page, api, 's', '/admin/jobs')
      for (const path of ['/admin/jobs', jobPath(jobId), '/admin/audit']) {
        if (path !== '/admin/jobs') await win.page.goto(path)
        await expect(h1(win.page, t('common.notFound.title')), `${path.replace(jobId, '{id}')} is Page not found`).toBeVisible()
        expect(await pageSays(win.page, ownerEmail), 'no address of the job\'s owner is on the page').toBe(false)
        expect(await pageSays(win.page, addresses[0] ?? ''), 'no recipient is on the page').toBe(false)
      }
      await expect(mainNav(win.page).getByRole('link', { name: t('common.nav.admin'), exact: true }), 'the main navigation has no Admin entry').toHaveCount(0)
      await expect(win.page.getByRole('navigation', { name: t('admin.nav.label') }), 'no admin navigation').toHaveCount(0)
      expect(asked, 'the page asked the admin API nothing').toEqual([])
    } finally {
      await win.context.close().catch(() => undefined)
    }
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// after the end
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('9  the ended job\'s template says until when the platform keeps it', async () => {
  const { admin, jobId, api, ownerId } = S()
  const page = admin.page
  const markEnded = await auditMark(api)
  await openAdminPath(page, 'a', jobPath(jobId), h1(page, t('admin.monitor.job.title'))) // a fresh load of the page: what it shows is what the platform holds now
  await expect(page.getByTestId(`admin-job-status-${jobId}`)).toHaveText(jobStatusText('cancelled'))
  await page.getByRole('button', { name: t('admin.monitor.template.show'), exact: true }).click()
  const keptUntil = new RegExp(`^${t('admin.monitor.template.keptUntil', { date: 'DATE' }).replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace('DATE', '.+')}$`)
  await expect(page.getByText(keptUntil), 'the sentence that says until when the message is kept (the window is open: the job ended a moment ago)').toBeVisible()
  await expect(page.getByText(SUBJECT, { exact: true })).toBeVisible()
  await expect(page.getByText(t('admin.monitor.content.closed'), { exact: true }), 'the "kept for 7 days" sentence is for a job out of its window: not this one').toHaveCount(0)
  await expectAudit(api, { action: 'content.template', admin: 'a', targetUser: ownerId, targetId: jobId, after: markEnded })
  await page.getByRole('button', { name: t('admin.monitor.template.hide'), exact: true }).click()
  expect(await pageSays(page, SUBJECT)).toBe(false)
})
