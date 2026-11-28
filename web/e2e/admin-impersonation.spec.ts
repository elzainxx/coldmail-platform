// READ-ONLY IMPERSONATION, end to end (Phase 7, chunk C13, specs part 3; the exit criteria of chunk C7 and decision 12 of Docs/phase-7-spec.md): admin `a` in a browser, user `a` as the person being viewed,
// the real platform and its database behind them, and the stack's short window (PLATFORM_IMPERSONATION_MINUTES=2: the window ends 2 minutes after it began, by the DATABASE's clock).
//
//   1  START          "View as this user" on the job page: the dialog asks for a reason (a too short one is refused inline and nothing is sent), the banner appears on EVERY page (the seven pages of the app and
//                     an admin page) with the user's address, the words read-only and a minutes-left text, and the user's screens show THAT user's data: their job, their balance, their suppression, and none of
//                     the admin's own (the admin has a suppression and a draft job of their own, seeded for the control)
//   2  WRITES         every write the screens offer is refused BY THE SERVER, in the operator's words: adding a suppression, the vendor setting, pausing and cancelling a job, starting the check of a new list;
//                     after each the page says so, and a reload and the user's own session show nothing changed
//   3  WHAT IT READS  what a view reads is on the record BEFORE it is shown (the review of chunk C7: decision 11 applies to an impersonated read): opening the user's job page, their suppressions and their module 3
//                     accounts through the screens writes ONE `content.impersonated_view` row for each page and target, naming admin `a`, the viewed user, the route's pattern and the window and nothing else (no
//                     address, no word of a template); a reload and the same pages again, within the window, write none; the metadata the pages also read (the job list, the balances) writes none
//   4  SWEEP          every non-GET route of the user API (the table of Docs/jobs-api.md, kept in support/user-contract.ts and held to the document by a unit test) answers `403 impersonation_read_only` with the
//                     header and the admin's Bearer, and is NOT refused for that reason without the header (the control); the reads answer as the user, and the content ones are on the record once each; nothing the
//                     user has moved
//   5  RELOAD AND END a reload while viewing brings the banner and the view back (the restore path), the end button takes the banner away and the screens show the admin's own data again; the audit holds
//                     `impersonation.start` and `impersonation.end` (with a number of requests above zero, `ended_by` admin)
//   6  EXPIRY         THE ONE LONG WAIT OF THE SUITE, AND THE WAIT IS THE PROPERTY: the window is left to run out (2 minutes by the database's clock; the spec polls up to 190 seconds), the header then answers
//                     `impersonation_invalid`, the banner goes by itself with its notice, and the audit holds ONE `impersonation.end` with `ended_by` expired
//   7  WHO MAY USE IT a window of admin `a` is useless to admin `b` and to a plain user (`impersonation_invalid`: the plain user sees only their own data), a second window is refused while one is open,
//                     and a header that is not a window is refused
//   8  WHO MAY BE VIEWED the target cannot be an administrator (the wording of the refusal), cannot be nobody, and a plain user cannot start a view at all; none of these leaves a row
//
// WHAT E2E CANNOT DO, AND WHERE IT IS PROVEN INSTEAD. That no STORE writes under a read-only context (every exported method of the jobs, suppressions, settings and module 3 account stores, classed read or write
// by an AST-checked table, each write calling `actor.RequireWritable` first) is proven by the Go tests of the stores and `TestAdmin_ReadOnlyContextChangesNothingInAnyStoreAndAnyOtherContextDoes`
// (tests/harness/admin_impersonation_api_test.go); the sweep below proves the HTTP side on the real stack and `TestAdmin_ImpersonationSweepNoWriteRouteOfTheUserAPIChangesAnythingUnderAWindow` proves, with a database
// row count, that not one row of anything a write could change moves. A window judged at its exact second, by the database's own clock, is `TestAdmin_TheHeaderStopsWorkingTheMomentTheDatabaseSaysSo` and
// `TestAdmin_AWindowEndsByTheDatabasesClockAndIsClosedWithOneEndRow`; this file proves the same through the browser and the API with the 2-minute window of the stack.
// That a content view under a window FAILS CLOSED (an audit row that cannot be written means `503 audit_unavailable`, no handler, nothing shown) and that the database's clock judges the five minutes of the once-per-look rule are
// `TestAdmin_AnImpersonatedContentViewFailsClosedWhenItsAuditRowCannotBeWritten` and `TestAdmin_AnImpersonatedContentViewIsAuditedOncePerFiveMinutesByTheDatabasesClock` (tests/harness/admin_impersonation_view_test.go): a stack that runs in
// minutes cannot make an audit insert fail or wait five minutes, so test 3 proves the rows, their content and the dedupe within one window.
//
// ONE SERIAL SPEC, ONE WINDOW OF THE BROWSER (one TOTP code for the file). Every test that starts a view ends it (the end button, the API, or the expiry), and `afterEach` ends any window a failure left open, so that
// one test's window never lasts into the next. NOTHING HERE PRINTS A TOKEN, A SECRET OR AN ADDRESS LIST: assertions compare booleans, statuses and counts.
import { expect, test, type APIRequestContext, type APIResponse, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { admin as adminFixture, adminApi, adminToken, api as adminCalls, errorCode } from './support/admin.ts'
import {
  adminNav,
  attachPageOnFailure,
  enterAdmin,
  impersonationBanner,
  mainNav,
  openAdminPath,
  openApi,
  openWindow,
  pageSays,
  reasonField,
  startViewFromJob,
  watchRequests,
  type OpenWindow,
} from './support/admin-monitor-ui.ts'
import { auditMark, auditMatches, detailsHoldNoAddress, expectAudit, expectNoAudit, type AuditEntry } from './support/audit.ts'
import { addSuppression, createSendDraft, createVerifyDraft, endJob, getBalances, getJob, getSettings, listJobs, removeSuppression, searchSuppressions, startJob, waitForStatus } from './support/cross-api.ts'
import { expectJobStatus, openJobFromTable, openScreen, readCredits, runId, type Screen } from './support/cross-ui.ts'
import { fixturePath, recipients } from './support/data.ts'
import { escapeRegExp } from './support/flows-data.ts'
import { h1 } from './support/flows-ui.ts'
import { sinkMode } from './support/sink.ts'
import { bearer, ready, user, type Session } from './support/users.ts'
import { NOBODY_JOB, userReadRoutes, userWriteRoutes } from './support/user-contract.ts'

const RUN = runId()

interface Setup {
  api: APIRequestContext
  /** the person being viewed: user a */
  target: Session
  targetEmail: string
  targetId: string
  /** the admin's own session on the user routes (no header): admin a is a user too */
  adminSession: Session
  jobId: string
  /** a suppression of the viewed user's, and one of the administrator's own: the data the screens must tell apart */
  userSuppressed: string
  adminSuppressed: string
  adminDraftId: string
  win: OpenWindow
}

let setup: Setup | undefined
let cleanup: { api?: APIRequestContext; target?: Session; admin?: Session; job?: string; draft?: string; userSupp?: string; adminSupp?: string } = {}

function S(): Setup {
  if (setup === undefined) throw new Error('the setup of the spec did not complete')
  return setup
}

const jobPath = (id: string): string => `/admin/jobs/${id}`
const banner = impersonationBanner

/** The three kinds of wording a view's banner has: "N minutes left." for a number, or the sentence for the last minute. */
const MINUTES_LEFT = new RegExp(`${escapeRegExp(t('admin.impersonation.banner.remaining', { n: '@N@' })).replace('@N@', '\\d+')}|${escapeRegExp(t('admin.impersonation.banner.lessThanOne'))}`)

/** The sentence a screen of the user app shows for a write the server refused during a view (the operator's line of the catalogue). */
const readOnlyNotice = (page: Page) => page.getByText(t('error.impersonation_read_only'), { exact: true }).first()

async function expectBanner(page: Page, email: string): Promise<void> {
  const b = banner(page)
  await expect(b, 'the banner is on the page').toBeVisible()
  await expect(b).toContainText(t('admin.impersonation.banner.viewing', { email }))
  await expect(b, 'the banner says the view is read-only').toContainText(t('admin.impersonation.banner.readOnly'))
  await expect(b, 'the banner says how much time is left').toContainText(MINUTES_LEFT)
  await expect(b.getByRole('button', { name: t('admin.impersonation.banner.end'), exact: true })).toBeVisible()
}

/** What `GET /v1/admin/impersonations/current` says (the id of the open window of the administrator, or null). */
async function currentView(api: APIRequestContext, who: 'a' | 'b'): Promise<string | null> {
  const a = await adminApi(api, who)
  const body = await a.getJson<{ impersonation: { id: string } | null }>('/v1/admin/impersonations/current')
  return body.impersonation?.id ?? null
}

/** Ends whatever window the administrators have open (a failed test leaves one): through the API, so no screen is needed. */
async function endAnyView(api: APIRequestContext): Promise<void> {
  for (const who of ['a', 'b'] as const) {
    const id = await currentView(api, who)
    if (id !== null) await (await adminApi(api, who)).post(`/v1/admin/impersonations/${id}/end`)
  }
}

/** The state of the viewed user that no read may change and no refused write may touch, as the user's own API says it. */
async function snapshotOf(api: APIRequestContext, s: Session, jobId: string) {
  return {
    vendorOptOut: (await getSettings(api, s)).vendor_fallback_opt_out,
    jobIds: (await listJobs(api, s, { limit: 100 })).map((j) => j.id).sort(),
    blocked: (await searchSuppressions(api, s, `imp-${RUN}-blocked`)).length,
    seeded: (await searchSuppressions(api, s, `imp-${RUN}`)).map((e) => e.email).sort(),
    jobStatus: (await getJob(api, s, jobId)).status,
  }
}

/** The `impersonation.end` rows of one window (read as admin b), and the `impersonation.start` row that opened it. */
async function rowsOfWindow(api: APIRequestContext, id: string, after: bigint): Promise<{ starts: AuditEntry[]; ends: AuditEntry[] }> {
  const ofWindow = (rows: AuditEntry[]) => rows.filter((r) => r.details['impersonation_id'] === id)
  return {
    starts: ofWindow(await auditMatches(api, { action: 'impersonation.start', after })),
    ends: ofWindow(await auditMatches(api, { action: 'impersonation.end', after })),
  }
}

/** The `content.impersonated_view` rows of one window (read as admin b): one per distinct route and target the view looked at (Docs/admin-api.md, "Read-only impersonation"). */
async function viewRowsOf(api: APIRequestContext, id: string, after: bigint, viewedId: string): Promise<AuditEntry[]> {
  const rows = await auditMatches(api, { action: 'content.impersonated_view', admin: 'a', targetUser: viewedId, after })
  return rows.filter((r) => r.details['impersonation_id'] === id)
}

/** What a row says it looked at: the route's pattern and the target (a job, or the viewed user for a list). */
const lookOf = (r: AuditEntry): string => `${String(r.details['route'])} @ ${r.target_id}`

/** The routes of the user API whose answer is the user's content, and so are audited under a view (Docs/jobs-api.md, "Viewing as a user"); every other route is metadata and writes nothing. */
const CONTENT_ROUTES = ['/v1/jobs/{id}', '/v1/jobs/{id}/results', '/v1/jobs/{id}/results.csv', '/v1/suppressions', '/v1/m3/accounts']

test.describe.configure({ mode: 'serial', timeout: 180_000 })

test.beforeAll(async ({ browser, playwright }) => {
  test.setTimeout(360_000)
  const api = await openApi(playwright)
  cleanup.api = api
  const target = await ready(api, 'a')
  cleanup.target = target
  const adminSession: Session = { accessToken: await adminToken(api, 'a') }
  cleanup.admin = adminSession

  // the data the screens must tell apart: one suppression and one draft of the ADMIN's own, one suppression of the user's
  const userSuppressed = `imp-${RUN}-user@example.test`
  const adminSuppressed = `imp-${RUN}-admin@example.test`
  await addSuppression(api, target, userSuppressed)
  cleanup.userSupp = userSuppressed
  await addSuppression(api, adminSession, adminSuppressed)
  cleanup.adminSupp = adminSuppressed
  const adminDraft = await createVerifyDraft(api, adminSession, [`imp-${RUN}-own@free.example.test`])
  cleanup.draft = adminDraft.id

  const win = await openWindow(browser)
  await enterAdmin(win.page, api, 'a', '/admin/jobs')
  await expect(h1(win.page, t('admin.monitor.jobs.title'))).toBeVisible()

  // the user's job, started LAST so that it is still running when the tests that need a running job come (80 messages, held 2.5 s each by the sink: more than three minutes)
  const addresses = recipients(`im-${RUN}`, 80)
  await sinkMode(api, { data_delay_ms: 2500, delay_recipients: addresses })
  const started = await startJob(api, target, await createSendDraft(api, target, { module: 'm2', addresses }))
  cleanup.job = started.id
  await waitForStatus(api, target, started.id, ['running'], 120_000)

  setup = { api, target, targetEmail: user('a').email, targetId: user('a').id, adminSession, jobId: started.id, userSuppressed, adminSuppressed, adminDraftId: adminDraft.id, win }
})

test.afterAll(async () => {
  const c = cleanup
  try {
    if (c.api !== undefined) {
      await sinkMode(c.api, {}).catch(() => undefined)
      await endAnyView(c.api).catch(() => undefined)
      if (c.target !== undefined && c.job !== undefined) await endJob(c.api, c.target, c.job)
      if (c.target !== undefined && c.userSupp !== undefined) await removeSuppression(c.api, c.target, c.userSupp).catch(() => undefined)
      if (c.admin !== undefined && c.adminSupp !== undefined) await removeSuppression(c.api, c.admin, c.adminSupp).catch(() => undefined)
      if (c.admin !== undefined && c.draft !== undefined) await endJob(c.api, c.admin, c.draft)
    }
  } finally {
    await setup?.win.context.close().catch(() => undefined)
    await c.api?.dispose().catch(() => undefined)
  }
})

test.afterEach(async ({}, testInfo) => {
  await attachPageOnFailure(setup?.win.page, testInfo)
  if (setup !== undefined) await endAnyView(setup.api).catch(() => undefined)
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 1  start
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('1  "View as this user": a reason first, then the banner on every page (seven user pages and an admin page), and the viewed user\'s data and none of the admin\'s own', async () => {
  const { win, api, jobId, targetEmail, targetId, target, adminSession, userSuppressed, adminSuppressed, adminDraftId } = S()
  const page = win.page
  const mark = await auditMark(api)
  await endAnyView(api)

  await openAdminPath(page, 'a', jobPath(jobId), h1(page, t('admin.monitor.job.title')))
  const net = watchRequests(page)

  await test.step('the dialog: it says the view is read-only and recorded, and refuses a reason that is too short without sending anything', async () => {
    await page.getByRole('button', { name: t('admin.impersonation.open.aria', { email: targetEmail }), exact: true }).click()
    const dialog = page.getByRole('dialog', { name: t('admin.impersonation.dialog.title', { email: targetEmail }) })
    await expect(dialog.getByText(t('admin.impersonation.dialog.readOnly'), { exact: true })).toBeVisible()
    await expect(dialog.getByText(t('admin.impersonation.dialog.recorded'), { exact: true })).toBeVisible()
    await dialog.getByRole('button', { name: t('admin.impersonation.dialog.confirm'), exact: true }).click()
    await expect(dialog.getByText(t('admin.monitor.reason.tooShort'), { exact: true }), 'the inline error under the reason field').toBeVisible()
    expect(net.count('POST', /^\/v1\/admin\/impersonations$/), 'nothing was sent').toBe(0)
    await expectNoAudit(api, { action: 'impersonation.start', after: mark })
    await expect(banner(page), 'no banner: no view was started').toHaveCount(0)
    await reasonField(dialog).fill(`e2e view ${RUN}`)
    await dialog.getByRole('button', { name: t('admin.impersonation.dialog.confirm'), exact: true }).click()
    await expect(dialog).toBeHidden()
  })

  await test.step('the banner is there, on the user\'s own dashboard', async () => {
    await expect(h1(page, t('dashboard.title'))).toBeVisible()
    await expectBanner(page, targetEmail)
    expect(net.count('POST', /^\/v1\/admin\/impersonations$/), 'one request opened the window').toBe(1)
  })

  await test.step('the banner is on every page: the seven pages of the app, and an admin page', async () => {
    const screens: Screen[] = ['dashboard', 'jobs', 'newVerify', 'newSend', 'accounts', 'suppressions', 'settings']
    for (const screen of screens) {
      await openScreen(page, screen)
      await expectBanner(page, targetEmail)
    }
    await mainNav(page).getByRole('link', { name: t('common.nav.admin'), exact: true }).click()
    await expect(h1(page, t('admin.users.title'))).toBeVisible()
    await expect(adminNav(page), 'this is an admin page').toBeVisible()
    await expectBanner(page, targetEmail)
  })

  await test.step('the user\'s screens show the user\'s data: their balance, their job, their suppression; none of the administrator\'s own', async () => {
    await openScreen(page, 'dashboard')
    const own = (await getBalances(api, adminSession)).modules.m2
    await expect
      .poll(
        async () => {
          const shown = await readCredits(page, 'm2')
          const users = (await getBalances(api, target)).modules.m2
          return shown.available === users.available && shown.reserved === users.reserved
        },
        { message: 'the dashboard shows the viewed user\'s credits (the job is running: they move, so the two are read together until they agree)', timeout: 40_000 },
      )
      .toBe(true)
    expect((await readCredits(page, 'm2')).available !== own.available, 'the figure on the dashboard is not the administrator\'s own').toBe(true)

    await openScreen(page, 'jobs')
    await expect(page.getByTestId(`job-row-${jobId}`), 'the viewed user\'s job is in the table').toBeVisible()
    await expect(page.getByTestId(`job-row-${adminDraftId}`), 'the administrator\'s own draft is not').toHaveCount(0)

    await openScreen(page, 'suppressions')
    await expect(page.getByText(userSuppressed, { exact: true }), 'the viewed user\'s suppression is on the list').toBeVisible()
    await expect(page.getByText(adminSuppressed, { exact: true }), 'the administrator\'s own is not').toHaveCount(0)
    expect(await pageSays(page, adminSuppressed)).toBe(false)
  })

  await test.step('the end button ends it; the start is in the audit log', async () => {
    await banner(page).getByRole('button', { name: t('admin.impersonation.banner.end'), exact: true }).click()
    await expect(banner(page)).toHaveCount(0)
    const rows = await expectAudit(api, { action: 'impersonation.start', admin: 'a', targetUser: targetId, reasonContains: `e2e view ${RUN}`, entryType: 'action', after: mark })
    expect(rows).toHaveLength(1)
    expect(rows.every(detailsHoldNoAddress), 'the row holds no address').toBe(true)
    expect(typeof rows[0]?.details['impersonation_id'], 'the row names the window').toBe('string')
    expect(typeof rows[0]?.details['expires_at'], 'and when it ends').toBe('string')
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 2  every write is refused by the server
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('2  every write the screens offer is refused by the server in the operator\'s words, and a reload and the user\'s own session show nothing changed', async () => {
  const { win, api, jobId, targetEmail, target, userSuppressed } = S()
  const page = win.page
  const blocked = `imp-${RUN}-blocked@example.test`
  const before = await snapshotOf(api, target, jobId)
  await startViewFromJob(page, 'a', jobId, targetEmail, `e2e writes ${RUN}`)

  await test.step('adding a suppression: the page says the view is read-only, and the address is not on the list', async () => {
    await openScreen(page, 'suppressions')
    await page.getByLabel(t('suppressions.add.label'), { exact: true }).fill(blocked)
    await page.getByRole('button', { name: t('suppressions.add.submit'), exact: true }).click()
    await expect(readOnlyNotice(page)).toBeVisible()
    await expect(page.getByText(blocked, { exact: true })).toHaveCount(0)
    await expect(page.getByText(userSuppressed, { exact: true }), 'the list is still the viewed user\'s').toBeVisible()
  })

  await test.step('the vendor setting: refused, and the box stays as it was', async () => {
    await openScreen(page, 'settings')
    const box = page.getByRole('checkbox', { name: t('settings.vendor.label'), exact: true })
    await expect(box).toBeVisible()
    await box.click()
    await expect(readOnlyNotice(page)).toBeVisible()
    await expect(box).toBeChecked({ checked: before.vendorOptOut })
  })

  await test.step('pausing and cancelling the running job: refused, and the job still runs', async () => {
    await openJobFromTable(page, jobId)
    await page.getByRole('button', { name: t('jobs.control.pause'), exact: true }).click()
    await expect(readOnlyNotice(page)).toBeVisible()
    await expectJobStatus(page, jobId, 'running', 15_000)
    await page.getByRole('button', { name: t('jobs.control.cancel'), exact: true }).click()
    const question = page.getByRole('alertdialog', { name: t('jobs.cancel.title') })
    await expect(question).toBeVisible()
    await question.getByRole('button', { name: t('jobs.cancel.confirm'), exact: true }).click()
    await expect(question).toBeHidden()
    await expect(readOnlyNotice(page)).toBeVisible()
    await expectJobStatus(page, jobId, 'running', 15_000)
  })

  await test.step('starting the check of a new list: the draft is refused, and no draft exists', async () => {
    await openScreen(page, 'newVerify')
    await page.getByLabel(t('newjob.csv.file'), { exact: true }).setInputFiles(fixturePath('verify-list.csv'))
    await expect(page.getByLabel(t('newjob.columns.address'))).toBeVisible()
    await page.getByRole('button', { name: t('newjob.verify.check'), exact: true }).click()
    await expect(readOnlyNotice(page)).toBeVisible()
  })

  await test.step('a reload while viewing: the banner is back, the view is the same, and the page still holds the refused things nowhere', async () => {
    await page.reload()
    await expectBanner(page, targetEmail)
    await openScreen(page, 'suppressions')
    await expect(page.getByText(userSuppressed, { exact: true })).toBeVisible()
    await expect(page.getByText(blocked, { exact: true })).toHaveCount(0)
  })

  await test.step('the user\'s own session: nothing changed', async () => {
    const after = await snapshotOf(api, target, jobId)
    expect(after, 'the viewed user\'s settings, jobs, suppressions and running job are as they were before the view').toEqual(before)
  })

  await banner(page).getByRole('button', { name: t('admin.impersonation.banner.end'), exact: true }).click()
  await expect(banner(page)).toHaveCount(0)
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 3  what a view reads is audited first
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('3  what a view READS is on the record: one content.impersonated_view row for each page and target the view looked at (the job page, the suppressions, the module 3 accounts), none for a reload or for metadata, and none holds an address or a word of a template', async () => {
  test.setTimeout(240_000)
  const { win, api, jobId, targetEmail, targetId, userSuppressed } = S()
  const page = win.page
  const a = adminFixture('a')
  const mark = await auditMark(api)
  await startViewFromJob(page, 'a', jobId, targetEmail, `e2e audited view ${RUN}`)
  const id = await currentView(api, 'a')
  expect(id, 'a window is open').not.toBeNull()
  const windowId = String(id)
  expect(await viewRowsOf(api, windowId, mark, targetId), 'the dashboard (credits, the jobs in progress) is metadata: opening the view wrote no look').toHaveLength(0)

  await test.step('the job page, the suppression list and the module 3 accounts are opened through the screens', async () => {
    await openJobFromTable(page, jobId) // the jobs table is metadata; the job's own page is content (the template, and the results of the list)
    const results = page.getByRole('table', { name: t('jobs.results.caption') })
    await expect(results).toBeVisible()
    await expect(results, 'the results section has asked for its page').not.toHaveAttribute('aria-busy', 'true')
    await openScreen(page, 'suppressions')
    await expect(page.getByText(userSuppressed, { exact: true }), 'the suppression list has loaded').toBeVisible()
    const answered = page.waitForResponse((r) => new URL(r.url()).pathname === '/v1/m3/accounts' && r.request().method() === 'GET')
    await openScreen(page, 'accounts')
    await answered
  })

  const first = await viewRowsOf(api, windowId, mark, targetId)
  const keys = first.map(lookOf).sort()
  await test.step('one row for each distinct page and target, naming the administrator, the viewed user and the route, and never anything else', async () => {
    expect(new Set(keys).size, 'never two rows for the same route and target (the page polls: the platform writes the look once)').toBe(keys.length)
    expect(keys, 'the job page is on the record').toContain(`/v1/jobs/{id} @ ${jobId}`)
    expect(keys, 'the suppression list is on the record, for the viewed user').toContain(`/v1/suppressions @ ${targetId}`)
    expect(keys, 'the module 3 accounts are on the record, for the viewed user').toContain(`/v1/m3/accounts @ ${targetId}`)
    expect(first.filter((r) => !CONTENT_ROUTES.includes(String(r.details['route']))).map((r) => String(r.details['route'])), 'a route that is metadata (the job list, events, settings, balances, me) is on the record').toEqual([])
    const types: Record<string, string> = { '/v1/suppressions': 'suppressions', '/v1/m3/accounts': 'm3_accounts' }
    for (const r of first) {
      const route = String(r.details['route'])
      expect(r.entry_type, `${route}: a look at content`).toBe('content_view')
      expect(r.admin.id, `${route}: names the administrator`).toBe(a.id)
      expect(r.target_user?.id, `${route}: names the viewed user`).toBe(targetId)
      expect(r.reason, `${route}: the fixed reason`).toBe('impersonated view')
      expect(r.target_type, `${route}: the kind of target`).toBe(types[route] ?? 'job')
      expect(r.target_id, `${route}: the target`).toBe(types[route] === undefined ? jobId : targetId)
      expect(Object.keys(r.details).sort(), `${route}: the details hold the window and the route and nothing else`).toEqual(['impersonation_id', 'route'])
    }
  })

  await test.step('no row holds an address of the viewed user or a word of what they wrote', async () => {
    expect(first.every(detailsHoldNoAddress), 'no address in the details').toBe(true)
    const everything = JSON.stringify(first.map((r) => ({ action: r.action, target_type: r.target_type, target_id: r.target_id, reason: r.reason, details: r.details })))
    for (const [what, needle] of [
      ["the viewed user's address", targetEmail],
      ['an address of their suppression list', userSuppressed],
      ["an address of their job's list", `im-${RUN}`],
      ['a word of their template', 'Hello'],
      ['the name of a merge field', 'first_name'],
    ] as const) {
      expect(everything.includes(needle), `a row holds ${what}`).toBe(false)
    }
  })

  await test.step('a reload of the same page, and the same pages again, add no row', async () => {
    await openScreen(page, 'suppressions')
    await page.reload()
    await expectBanner(page, targetEmail)
    await expect(page.getByText(userSuppressed, { exact: true }), 'the page has read the list again').toBeVisible()
    expect((await viewRowsOf(api, windowId, mark, targetId)).map(lookOf).sort(), 'a reload wrote no row').toEqual(keys)
    await openJobFromTable(page, jobId)
    const results = page.getByRole('table', { name: t('jobs.results.caption') })
    await expect(results).toBeVisible()
    await expect(results).not.toHaveAttribute('aria-busy', 'true')
    await openScreen(page, 'suppressions')
    await expect(page.getByText(userSuppressed, { exact: true })).toBeVisible()
    expect((await viewRowsOf(api, windowId, mark, targetId)).map(lookOf).sort(), 'the same pages again, within the window, wrote no row').toEqual(keys)
  })

  await banner(page).getByRole('button', { name: t('admin.impersonation.banner.end'), exact: true }).click()
  await expect(banner(page)).toHaveCount(0)
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 4  the sweep over the user API
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('4  the sweep: every non-GET route of the user API is `403 impersonation_read_only` under a view, none is refused for that reason without the header, and the reads answer as the viewed user', async () => {
  test.setTimeout(240_000)
  const { api, jobId, targetEmail, targetId, target, adminSession, adminDraftId } = S()
  const mark = await auditMark(api)
  const writes = userWriteRoutes()
  const reads = userReadRoutes()
  expect(writes.length, 'the sweep drives the seventeen write routes of the table (a sweep of nothing is red)').toBeGreaterThanOrEqual(17)
  expect(writes.some((r) => r.method === 'PUT') && writes.some((r) => r.method === 'POST'), 'the writes are POST and PUT').toBe(true)

  const starter = await adminApi(api, 'a')
  const opened = await starter.postJson<{ impersonation: { id: string; user: { id: string } } }>('/v1/admin/impersonations', { user_id: targetId, reason: `e2e sweep ${RUN}` })
  const id = opened.impersonation.id
  expect(opened.impersonation.user.id, 'the window is for the viewed user').toBe(targetId)
  const before = await snapshotOf(api, target, jobId)

  const token = await adminToken(api, 'a')
  const viewing = adminCalls(api, token, { 'X-Impersonation': id })
  const plain = adminCalls(api, token)
  const call = (calls: ReturnType<typeof adminCalls>, r: { method: 'GET' | 'POST' | 'PUT'; path: string }): Promise<APIResponse> =>
    r.method === 'GET' ? calls.get(r.path) : r.method === 'PUT' ? calls.put(r.path, { e2e_control: true }) : calls.post(r.path, { e2e_control: true })

  await test.step('every write route, with the header: 403 impersonation_read_only', async () => {
    const wrong: string[] = []
    for (const r of writes) {
      const res = await call(viewing, r)
      const code = await errorCode(res)
      if (res.status() !== 403 || code !== 'impersonation_read_only') wrong.push(`${r.template} -> ${res.status()}${code === undefined ? '' : ` ${code}`}`)
    }
    expect(wrong, 'routes that were not refused as read-only under a view').toEqual([])
  })

  await test.step('the CONTROL: the same routes without the header, as the administrator, are not refused for that reason (each is refused for its own, or does nothing at all)', async () => {
    const same: string[] = []
    for (const r of writes) {
      const res = await call(plain, r)
      if (res.status() === 403 && (await errorCode(res)) === 'impersonation_read_only') same.push(r.template)
    }
    expect(same, 'routes that answered impersonation_read_only to a request WITHOUT the header: the refusal above would then prove nothing').toEqual([])
  })

  await test.step('the reads answer as the viewed user, and without the header as the administrator', async () => {
    const me = await viewing.getJson<{ email: string; is_admin?: boolean }>('/v1/me')
    expect(me.email === targetEmail, 'GET /v1/me with the header is the viewed user\'s own').toBe(true)
    expect(me.is_admin, 'the viewed user is no administrator').not.toBe(true)
    const own = await plain.getJson<{ email: string; is_admin?: boolean }>('/v1/me')
    expect(own.email !== targetEmail && own.is_admin === true, 'and without the header it is the administrator').toBe(true)

    const theirs = await viewing.getJson<{ jobs: Array<{ id: string }> }>('/v1/jobs', { limit: 100 })
    expect(theirs.jobs.some((j) => j.id === jobId), 'the viewed user\'s jobs are listed under the view').toBe(true)
    expect(theirs.jobs.some((j) => j.id === adminDraftId), 'the administrator\'s own are not').toBe(false)
    const mine = await plain.getJson<{ jobs: Array<{ id: string }> }>('/v1/jobs', { limit: 100 })
    expect(mine.jobs.some((j) => j.id === adminDraftId) && !mine.jobs.some((j) => j.id === jobId), 'and without the header it is the other way round').toBe(true)

    const bal = await viewing.getJson<{ modules: { m2: { available: number } } }>('/v1/balances')
    const ownBal = (await getBalances(api, adminSession)).modules.m2.available
    expect(bal.modules.m2.available !== ownBal, 'the balances under the view are not the administrator\'s').toBe(true)
    for (const r of reads.filter((x) => x.template === 'GET /v1/settings' || x.template === 'GET /v1/suppressions' || x.template === 'GET /v1/m3/accounts')) {
      expect((await call(viewing, r)).status(), `${r.template} is served under a view`).toBe(200)
    }
    expect((await viewing.get(`/v1/jobs/${jobId}`)).status(), "the viewed user's job is served under a view").toBe(200)
    expect((await viewing.get('/v1/suppressions')).status(), 'and a second read of the same list').toBe(200)
  })

  await test.step('the reads that returned content are on the record, once each; the reads of metadata (me, the job list, the balances, the settings) wrote nothing', async () => {
    const rows = await viewRowsOf(api, id, mark, targetId)
    expect(rows.map(lookOf).sort(), 'one row for each content route read, and none for the second read of the list').toEqual(
      [`/v1/jobs/{id} @ ${jobId}`, `/v1/m3/accounts @ ${targetId}`, `/v1/suppressions @ ${targetId}`].sort(),
    )
    expect(rows.every(detailsHoldNoAddress), 'no address in them').toBe(true)
  })

  await test.step('the viewed user\'s own session: nothing moved', async () => {
    expect(await snapshotOf(api, target, jobId), 'the sweep changed nothing').toEqual(before)
  })

  await test.step('ending the window: one end row, with the requests it served', async () => {
    const ended = await starter.postJson<{ ended: boolean }>(`/v1/admin/impersonations/${id}/end`)
    expect(ended.ended).toBe(true)
    const { starts, ends } = await rowsOfWindow(api, id, mark)
    expect(starts, 'one start row').toHaveLength(1)
    expect(ends, 'one end row').toHaveLength(1)
    const requests = ends[0]?.details['requests']
    expect(typeof requests === 'number' && requests >= 3, 'the end row counts the requests the window served (the three reads at least)').toBe(true)
    expect(ends[0]?.details['ended_by'], 'ended by the administrator').toBe('admin')
    // and after it, the header is no window at all
    const after = await viewing.get('/v1/me')
    expect([after.status(), await errorCode(after)], 'the header of an ended window').toEqual([403, 'impersonation_invalid'])
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 5  reload, end
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('5  a reload while viewing brings the banner and the view back; the end button gives the administrator\'s own data back; the audit holds the start and the end with the requests served', async () => {
  const { win, api, jobId, targetEmail, targetId, target, userSuppressed, adminSuppressed, adminDraftId } = S()
  const page = win.page
  const mark = await auditMark(api)
  await startViewFromJob(page, 'a', jobId, targetEmail, `e2e restore ${RUN}`)

  await test.step('the user\'s suppressions are on the page', async () => {
    await openScreen(page, 'suppressions')
    await expect(page.getByText(userSuppressed, { exact: true })).toBeVisible()
  })

  await test.step('a reload: the app asks the platform whether a view is open, takes it up again, and every screen asks again as the user', async () => {
    await page.reload()
    await expectBanner(page, targetEmail)
    await expect(page.getByText(userSuppressed, { exact: true }), 'the user\'s data is shown again after the reload').toBeVisible()
    await expect(page.getByText(adminSuppressed, { exact: true })).toHaveCount(0)
    await openScreen(page, 'dashboard')
    await expect
      .poll(async () => (await readCredits(page, 'm2')).available === (await getBalances(api, target)).modules.m2.available, { timeout: 40_000, message: 'the dashboard shows the user\'s credits again' })
      .toBe(true)
    await openScreen(page, 'jobs')
    await expect(page.getByTestId(`job-row-${jobId}`)).toBeVisible()
  })

  await test.step('the end button: the banner goes, and the screens show the administrator\'s own data', async () => {
    await banner(page).getByRole('button', { name: t('admin.impersonation.banner.end'), exact: true }).click()
    await expect(banner(page)).toHaveCount(0)
    await expect(h1(page, t('admin.users.title')), 'the administrator is back in the admin area').toBeVisible()
    await openScreen(page, 'suppressions')
    await expect(page.getByText(adminSuppressed, { exact: true }), 'the administrator\'s own suppression').toBeVisible()
    await expect(page.getByText(userSuppressed, { exact: true }), 'and no longer the user\'s').toHaveCount(0)
    await openScreen(page, 'jobs')
    await expect(page.getByTestId(`job-row-${adminDraftId}`), 'the administrator\'s own draft').toBeVisible()
    await expect(page.getByTestId(`job-row-${jobId}`), 'and no longer the user\'s job').toHaveCount(0)
  })

  await test.step('the audit log: the start and the end of this one window, the end counting requests', async () => {
    const start = await expectAudit(api, { action: 'impersonation.start', admin: 'a', targetUser: targetId, reasonContains: `e2e restore ${RUN}`, after: mark })
    const id = start[0]?.details['impersonation_id']
    expect(typeof id).toBe('string')
    const { ends } = await rowsOfWindow(api, String(id), mark)
    expect(ends, 'exactly one end row for the window').toHaveLength(1)
    const requests = ends[0]?.details['requests']
    expect(typeof requests === 'number' && requests > 0, 'the end row says how many requests the window served, and it served some').toBe(true)
    expect(ends[0]?.details['ended_by']).toBe('admin')
    expect(ends[0]?.admin.id).toBe(adminFixture('a').id)
    expect(ends.every(detailsHoldNoAddress)).toBe(true)
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 6  expiry: the long wait
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('6  EXPIRY (the one long wait: the window runs out by the database\'s clock): the header stops working, the banner goes by itself, and one end row says `expired`', async () => {
  // A window is PLATFORM_IMPERSONATION_MINUTES=2 long in this stack, the dial's unit is a whole minute and the end is judged by the database's clock: the wait IS the property, and there is nothing to shorten it.
  test.setTimeout(420_000)
  const { win, api, jobId, targetEmail, targetId } = S()
  const page = win.page
  const mark = await auditMark(api)
  await startViewFromJob(page, 'a', jobId, targetEmail, `e2e expiry ${RUN}`)
  const id = await currentView(api, 'a')
  expect(id, 'a window is open').not.toBeNull()
  const token = await adminToken(api, 'a')
  const header = { Authorization: `Bearer ${token}`, 'X-Impersonation': String(id) }
  const whileOpen = await api.get('/v1/me', { headers: header })
  expect(whileOpen.status(), 'while the window is open the header works').toBe(200)

  await test.step('the header stops working: `impersonation_invalid` once the database says the window has ended (polled, up to 190 seconds)', async () => {
    await expect
      .poll(
        async () => {
          const res = await api.get('/v1/me', { headers: header })
          return `${res.status()} ${(await errorCode(res)) ?? ''}`.trim()
        },
        { message: 'the header of the window, polled until the 2 minutes are over', timeout: 190_000, intervals: [5_000] },
      )
      .toBe('403 impersonation_invalid')
    for (const path of ['/v1/jobs', '/v1/suppressions', '/v1/balances']) {
      const res = await api.get(path, { headers: header })
      expect([res.status(), await errorCode(res)], `${path} with the header of an ended window`).toEqual([403, 'impersonation_invalid'])
    }
  })

  await test.step('the banner goes by itself, with its notice, and the administrator is back in the admin area', async () => {
    await expect(banner(page), 'the banner asks the platform every 30 seconds and drops a window that is no more').toHaveCount(0, { timeout: 90_000 })
    await expect(page.getByText(t('admin.impersonation.ended.notice'), { exact: true })).toBeVisible()
    await expect(h1(page, t('admin.users.title'))).toBeVisible()
    await page.getByRole('button', { name: t('admin.impersonation.ended.dismiss'), exact: true }).click()
    await expect(page.getByText(t('admin.impersonation.ended.notice'), { exact: true })).toHaveCount(0)
  })

  await test.step('the audit log: one end row, ended_by expired; ending it again writes nothing more', async () => {
    await expect
      .poll(async () => (await rowsOfWindow(api, String(id), mark)).ends.length, { message: 'the end row of the expired window', timeout: 60_000, intervals: [2_000] })
      .toBe(1)
    const { starts, ends } = await rowsOfWindow(api, String(id), mark)
    expect(starts, 'one start row').toHaveLength(1)
    expect(ends[0]?.details['ended_by'], 'the platform closed it because it ran out').toBe('expired')
    expect(ends[0]?.target_user?.id, 'the row is about the viewed user').toBe(targetId)
    expect(ends.every(detailsHoldNoAddress)).toBe(true)
    const again = await (await adminApi(api, 'a')).post(`/v1/admin/impersonations/${String(id)}/end`)
    expect(again.status(), 'ending an ended window is not an error').toBe(200)
    expect((await rowsOfWindow(api, String(id), mark)).ends, 'and writes no second row').toHaveLength(1)
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 7  who may use a window
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('7  a window of admin `a` is no use to admin `b`, to a plain user or to a made-up header; a second window is refused while one is open; the plain user sees only their own data', async () => {
  const { api, jobId, targetEmail, targetId } = S()
  const a = await adminApi(api, 'a')
  const opened = await a.postJson<{ impersonation: { id: string } }>('/v1/admin/impersonations', { user_id: targetId, reason: `e2e whose window ${RUN}` })
  const id = opened.impersonation.id
  try {
    const tokenA = await adminToken(api, 'a')
    const tokenB = await adminToken(api, 'b')
    const plainUser = await ready(api, 's')
    const withHeader = (token: string, value: string) => ({ Authorization: `Bearer ${token}`, 'X-Impersonation': value })
    const statusOf = async (path: string, headers: Record<string, string>): Promise<string> => {
      const res = await api.get(path, { headers })
      return `${res.status()} ${(await errorCode(res)) ?? ''}`.trim()
    }

    await test.step('the control: the window works for its own administrator (the target\'s address, and the target\'s job)', async () => {
      const me = await api.get('/v1/me', { headers: withHeader(tokenA, id) })
      expect(me.status()).toBe(200)
      expect(((await me.json()) as { email: string }).email === targetEmail, 'admin a, with its own window, is the viewed user').toBe(true)
    })

    await test.step('admin b with a\'s window: impersonation_invalid, on every kind of read; b without it is b', async () => {
      for (const path of ['/v1/me', '/v1/jobs', '/v1/suppressions', '/v1/balances', `/v1/jobs/${jobId}`]) {
        expect(await statusOf(path, withHeader(tokenB, id)), `${path} with a's window and b's Bearer`).toBe('403 impersonation_invalid')
      }
      const own = await api.get('/v1/me', { headers: { Authorization: `Bearer ${tokenB}` } })
      expect(own.status()).toBe(200)
      expect(((await own.json()) as { email: string; is_admin?: boolean }).email === adminFixture('b').email, 'b without the header is b').toBe(true)
    })

    await test.step('a plain user with a\'s window: impersonation_invalid; without it, the plain user and only their own data', async () => {
      for (const path of ['/v1/me', '/v1/jobs', '/v1/suppressions']) {
        expect(await statusOf(path, withHeader(plainUser.accessToken, id)), `${path} with a's window and a plain user's Bearer`).toBe('403 impersonation_invalid')
      }
      const me = await api.get('/v1/me', { headers: bearer(plainUser) })
      expect(((await me.json()) as { email: string; is_admin?: boolean }).email === user('s').email, 'the plain user is the plain user').toBe(true)
      const jobs = await api.get('/v1/jobs', { headers: bearer(plainUser), params: { limit: 100 } })
      expect(((await jobs.json()) as { jobs: Array<{ id: string }> }).jobs.some((j) => j.id === jobId), 'the plain user\'s own list holds none of the viewed user\'s jobs').toBe(false)
    })

    await test.step('a header that is no window of the administrator: made up, not a uuid, a window nobody has', async () => {
      for (const value of ['not-a-window', NOBODY_JOB, '00000000-0000-4000-8000-0000000000ff']) {
        expect(await statusOf('/v1/me', withHeader(tokenA, value)), 'a header that names no window').toBe('403 impersonation_invalid')
      }
    })

    await test.step('a second window is refused while one is open, and the refusal opens nothing', async () => {
      const second = await a.post('/v1/admin/impersonations', { user_id: user('c').id, reason: `e2e second window ${RUN}` })
      expect([second.status(), await errorCode(second)]).toEqual([409, 'impersonation_active'])
      expect(await currentView(api, 'a'), 'the first window is still the one open').toBe(id)
    })
  } finally {
    await a.post(`/v1/admin/impersonations/${id}/end`)
  }
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// 8  who may be viewed
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('8  the target of a view cannot be an administrator (the wording says so), cannot be nobody, and a plain user cannot start a view; none of it leaves a row', async () => {
  const { api } = S()
  const mark = await auditMark(api)
  const a = await adminApi(api, 'a')
  const b = adminFixture('b')

  await test.step('an administrator as the target: 400 validation_failed on user_id, with its own word, and a sentence that names no address', async () => {
    const res = await a.post('/v1/admin/impersonations', { user_id: b.id, reason: `e2e admin target ${RUN}` })
    expect(res.status()).toBe(400)
    const body = (await res.json()) as { error?: { code?: string; message?: string; details?: { field?: string; why?: string } } }
    expect(body.error?.code).toBe('validation_failed')
    expect(body.error?.details?.field, 'the refusal names the field').toBe('user_id')
    expect(body.error?.details?.why, 'and says why in a closed word').toBe('is_an_administrator')
    expect(body.error?.message?.includes('@') === false && body.error?.message?.includes(b.email) === false, 'the platform\'s sentence carries no address').toBe(true)
    // the app has a line of its own for exactly that word (never the general line, never the code)
    expect(t('error.validation_failed.is_an_administrator'), 'the console\'s wording for it').not.toBe(t('error.validation_failed'))
    expect(await currentView(api, 'a'), 'no window was opened').toBeNull()
  })

  await test.step('the administrator themselves, nobody, and something that is no id: refused, and no window', async () => {
    const self = await a.post('/v1/admin/impersonations', { user_id: adminFixture('a').id, reason: `e2e self target ${RUN}` })
    expect(self.status(), 'an administrator is no target, themselves included').toBe(400)
    const nobody = await a.post('/v1/admin/impersonations', { user_id: NOBODY_JOB, reason: `e2e nobody ${RUN}` })
    expect([nobody.status(), await errorCode(nobody)]).toEqual([404, 'not_found'])
    const junk = await a.post('/v1/admin/impersonations', { user_id: 'not-an-id', reason: `e2e junk ${RUN}` })
    expect(junk.status()).toBeGreaterThanOrEqual(400)
    expect(junk.status()).toBeLessThan(500)
    expect(await currentView(api, 'a')).toBeNull()
  })

  await test.step('a reason that is missing: reason_required, and no window', async () => {
    const res = await a.post('/v1/admin/impersonations', { user_id: user('s').id, reason: '' })
    expect([res.status(), await errorCode(res)]).toEqual([400, 'reason_required'])
    expect(await currentView(api, 'a')).toBeNull()
  })

  await test.step('a plain user: 403 forbidden, and they learn nothing about the second step', async () => {
    const plainUser = await ready(api, 's')
    const res = await api.post('/v1/admin/impersonations', { headers: bearer(plainUser), data: { user_id: user('a').id, reason: `e2e plain start ${RUN}` } })
    expect([res.status(), await errorCode(res)]).toEqual([403, 'forbidden'])
  })

  await test.step('none of these left a row', async () => {
    await expectNoAudit(api, { action: 'impersonation.start', after: mark })
    // (an end row that is the platform's own closing of a window ANOTHER spec left to run out is not this test's: it is the one kind of row the platform writes on its own clock)
    const ends = (await auditMatches(api, { action: 'impersonation.end', after: mark })).filter((r) => r.details['ended_by'] !== 'expired')
    expect(ends, 'no end row: no window was open').toHaveLength(0)
  })
})
