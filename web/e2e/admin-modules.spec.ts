// The module operations of the admin console, on the real stack (Phase 7, chunk C13, specs part 4; chunk C8's exit check: "e2e against the real modules"). The screens are /admin/modules (five tabs). The modules are the REAL
// ones: module 1 (read only, two node rows the stage wrote), module 2 (its operator key is the platform's alone) and module 3, and the platform's own loops.
//
//   1  HEALTH            the three cards (alive, ready, their checks), the summaries of modules 2 and 3, the platform loops (the leader is held, the engine runs)
//   2  AUTO-REFRESH      the page asks again no faster than its interval (at most 2 calls in 20 seconds), and "Refresh now" asks at once
//   3  STUCK JOBS        the table, or its empty state, and the API agrees with whichever it is
//   4  MODULE 1          the node table (an active node, a quarantined one with the failed check), NO control of any kind, and no write leaves the page
//   5  MODULE 3 ACCOUNTS list, filter, quarantine and back (the quarantine list shows it, then does not), pause and back, disable and back, each with a reason (none: the inline error, nothing sent), the module's own
//      history shows the operator's moves, the audit holds the two rows of each (`requested` then `done`) naming the administrator, and no secret is in the account objects the page received
//   6  MODULE 2 ACCOUNTS the same, for module 2's account of user c
//   7  POOLS             a pool is disabled and enabled again with a reason (and RESTORED)
//   8  A DIAL            module 2's `health_metrics_window_sec` is changed to 120, the value is read back on screen, it TOOK EFFECT (module 2's own summary says `window_sec` 120), the audit holds old and new, and it is restored
//   9  AN ORDERING RULE  module 3's `send_delay_min_sec` above its maximum is refused with the sentence, and the value is unchanged
//  10  A HIDDEN DIAL     `alert_webhook_url` shows [set] or [unset] and NEVER its value: not on the page, not in a response, not in the audit rows, not in the audit export
//  11  MODULE 1 DIALS    the note says module 1 has no settings to edit, and the API agrees
//  12  A PLAIN USER      sees no Modules link and no admin navigation; the page is "not found" (the control: the administrator's window has the link)
//
// THE ADMINISTRATOR is admin `a`, signed in ONCE in `beforeAll` (one code), and every test uses that window. Every change a test makes is undone in `afterAll` too, whatever failed. The module 3 account is made with the
// run's break-glass canary as its SMTP password (support/modules.ts): the account objects, the page and the audit must not hold it. This file therefore switches the traces and failure pictures of its tests off.
//
// NOT CHECKED HERE: the module's alert webhook is never reached (the URL names a host nothing resolves); module 1 has no operator API, so nothing of module 1's can be moved; an account of module 2 that belongs to the
// shared pool, a user other than c, and the second page of a long list (the stack holds a handful of rows).
import { expect, test, type APIRequestContext, type Response } from '@playwright/test'
import type { AccountVerb, ConfigDial, ModuleAccount, ModulePool, OperatedModule, StuckJobsPage } from '../src/api/adminTypesModules.ts'
import { t } from '../src/copy/index.ts'
import { admin as fixtureAdmin, adminApi, type AdminApi } from './support/admin.ts'
import { auditMark, auditRows, detailsHoldNoAddress, expectAudit, type AuditEntry } from './support/audit.ts'
import { runId } from './support/flows-data.ts'
import { h1, signIn } from './support/flows-ui.ts'
import { canaryPassword, createCanaryAccount, holdsCanary, listModuleAccounts, m2Pools, moduleAccount, moduleConfig, moduleHealth, removeCanaryAccount, type CanaryAccount } from './support/modules.ts'
import {
  type OpenPage,
  type RequestLog,
  accountButton,
  accountRow,
  dialogNamed,
  documentHolds,
  logRequests,
  openAdminArea,
  openApi,
  openHistory,
  openPage,
  openSection,
  rawTextProblems,
  readableText,
  sectionHeading,
  settledModules,
  showAccounts,
  watchSecret,
} from './support/modules-ui.ts'
import { shot } from './support/shots.ts'
import { ready, user } from './support/users.ts'

// the stage's canary is in an account this file makes: no trace, no failure picture (the stage would empty the artifacts over the request that made the account)
test.use({ trace: 'off', screenshot: 'off', video: 'off' })
test.describe.configure({ mode: 'serial', timeout: 240_000 })

const RUN = runId()
const ADMIN = 'E2E Admin A'

/** The members an account object of the operator API may have: the list the platform builds field by field (Docs/admin-api.md, "Accounts"). A member outside it is a new thing nobody reviewed. */
const ACCOUNT_KEYS = new Set([
  'id', 'module', 'user_id', 'pool_id', 'host', 'port', 'from_address', 'has_credential', 'paused', 'pause_reason', 'quarantined', 'quarantine_reason', 'quarantined_at', 'disabled', 'from_alignment',
  'daily_limit', 'sent_today', 'status_score', 'last_success_at', 'last_failure_at', 'created_at', 'updated_at',
])

let win: OpenPage
let apiCtx: APIRequestContext
let adm: AdminApi
let log: RequestLog
let canary: CanaryAccount
/** module 2's account of user c (a dedicated pool, naming the sink) and that pool */
let m2Account: ModuleAccount
let m2Pool: ModulePool

/** What is put back in `afterAll`, last in first out. A step that already restored its own change leaves a function that finds nothing to do. */
const undo: Array<{ what: string; run: () => Promise<void> }> = []

const byId = (a: AuditEntry, b: AuditEntry): number => (BigInt(String(a.id)) < BigInt(String(b.id)) ? -1 : 1)

/** Every audit row written after a mark, except the platform's own expiry of a view as a user (it closes a window on its own clock, whoever is looking): one page of the newest 200, far more than a test writes. */
async function newRows(mark: bigint): Promise<AuditEntry[]> {
  const page = await adm.getJson<{ entries?: AuditEntry[] }>('/v1/admin/audit', { limit: 200 })
  return (page.entries ?? []).filter((r) => BigInt(String(r.id)) > mark && !(r.action === 'impersonation.end' && r.details['ended_by'] === 'expired'))
}

/** The rows of one action on one target after a mark, oldest first. */
async function rowsOf(action: string, targetId: string, mark: bigint, marker: string): Promise<AuditEntry[]> {
  return (await expectAudit(apiCtx, { action, admin: 'a', targetId, reasonContains: marker, after: mark })).sort(byId)
}

/** The two rows the platform writes for a module operation: the request, then what came of it (Docs/admin-api.md, "The audit order, and why"). Returns them. */
function expectTwoPhase(rows: AuditEntry[], outcomes: [string, string]): [AuditEntry, AuditEntry] {
  expect(rows.map((r) => r.details['outcome']), 'the audit rows of the action, oldest first: the request, then what came of it').toEqual(outcomes)
  expect(rows.every((r) => r.admin.id === fixtureAdmin('a').id && r.admin.display_name === ADMIN), 'both rows name the administrator who acted').toBe(true)
  expect(rows.every(detailsHoldNoAddress), 'the details hold ids and values, never an address').toBe(true)
  return [rows[0] as AuditEntry, rows[1] as AuditEntry]
}

/** One move of an account through its dialog: the button of the row, the reason, the confirm button; waits for the dialog to go. */
async function move(module: OperatedModule, id: string, verb: AccountVerb, reason: string): Promise<void> {
  const { page } = win
  await accountButton(page, verb, id).click()
  const dialog = dialogNamed(page, t(`admin.modules.accounts.dialog.${verb}`))
  await expect(dialog).toBeVisible()
  await dialog.getByLabel(t('admin.modules.reason.label'), { exact: true }).fill(reason)
  await dialog.getByRole('button', { name: t(`admin.modules.accounts.confirm.${verb}`), exact: true }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByText(t(`admin.modules.accounts.done.${verb}`, { id }), { exact: true }), `the page says account ${module} ${verb} was done`).toBeVisible()
}

/** A move asked with no reason, then with two characters: the inline error, and nothing was sent. */
async function refuseWithoutReason(id: string, verb: AccountVerb): Promise<void> {
  const { page } = win
  const sendsOf = (): number => log.count('POST', new RegExp(`/accounts/${id}/${verb}$`))
  const before = sendsOf()
  await accountButton(page, verb, id).click()
  const dialog = dialogNamed(page, t(`admin.modules.accounts.dialog.${verb}`))
  await expect(dialog).toBeVisible()
  const confirm = dialog.getByRole('button', { name: t(`admin.modules.accounts.confirm.${verb}`), exact: true })
  await confirm.click()
  await expect(dialog.getByText(t('admin.modules.reason.tooShort'), { exact: true }), 'a move with no reason shows the inline error').toBeVisible()
  await dialog.getByLabel(t('admin.modules.reason.label'), { exact: true }).fill('ab')
  await confirm.click()
  await expect(dialog.getByText(t('admin.modules.reason.tooShort'), { exact: true }), 'a reason of two characters is refused the same way').toBeVisible()
  expect(sendsOf(), 'nothing was sent for a reason that is missing or too short').toBe(before)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
}

/**
 * The whole life of one account of a module through the screen: list and filter it, quarantine and lift it (the quarantine list shows it, then not), pause and lift it, disable and enable it, each with a reason; the
 * module's history, the two audit rows of each move, and that no secret was in what the page received. Leaves the account as it found it.
 */
async function exerciseAccount(module: OperatedModule, filter: { owner?: string; pool?: string }, id: string, secretIsKnown: boolean): Promise<void> {
  const { page } = win
  const marker = `e2e ${module} ${RUN}`
  const why = (verb: string): string => `${marker} ${verb}`
  const start = await moduleAccount(adm, module, id)
  expect(start.paused || start.quarantined || start.disabled, 'the account starts healthy: not paused, not quarantined, not disabled').toBe(false)
  undo.push({
    what: `the state of account ${module}`,
    run: async () => {
      const now = await moduleAccount(adm, module, id).catch(() => undefined)
      if (now === undefined) return
      const put = (verb: AccountVerb) => adm.postJson(`/v1/admin/modules/${module}/accounts/${id}/${verb}`, { reason: 'e2e cleanup' })
      if (now.quarantined) await put('unquarantine')
      if (now.paused) await put('unpause')
      if (now.disabled) await put('enable')
    },
  })

  const lists: Array<Promise<string>> = []
  const onResponse = (r: Response): void => {
    if (r.request().method() === 'GET' && new URL(r.url()).pathname === `/v1/admin/modules/${module}/accounts`) lists.push(r.text().catch(() => ''))
  }
  page.on('response', onResponse)
  const mark = await auditMark(apiCtx)
  const row = accountRow(page, module, id)
  const quick = page.getByRole('button', { name: t('admin.modules.accounts.filter.quick'), exact: true })
  const tri = (label: Parameters<typeof t>[0]) => page.getByLabel(t(label), { exact: true })
  const apply = async (): Promise<void> => {
    await page.getByRole('button', { name: t('admin.modules.accounts.filter.apply'), exact: true }).click()
    await settledModules(page)
  }
  try {
    await openSection(page, 'accounts')
    await showAccounts(page, module, filter)

    // LIST AND FILTER: the owner's (or the pool's) accounts, as many as the operator API lists for the same filter, and the account among them in its words
    const same = await listModuleAccounts(adm, module, filter.owner !== undefined ? { user_id: filter.owner } : { pool_id: filter.pool as string })
    await expect(page.locator(`[data-testid^="admin-account-row-${module}-"]`), 'the table lists the accounts the operator API lists for the same filter').toHaveCount(same.length)
    await expect(row).toBeVisible()
    await expect(row).toContainText(t('admin.modules.accounts.state.active'))
    await expect(row).toContainText(t('admin.modules.accounts.credential.stored'))
    await expect(row).toContainText(start.from_address)
    await expect(row).toContainText(`${start.host}:${start.port}`)

    // QUARANTINE: no reason, nothing sent; then with one
    await refuseWithoutReason(id, 'quarantine')
    await move(module, id, 'quarantine', why('quarantine'))
    await expect(row).toContainText(t('admin.modules.accounts.state.quarantined'))
    await shot(page, `admin-modules-${module}-account-quarantined`)
    // the quarantine list shows it, in the page and in the API
    await quick.click()
    await expect(quick).toHaveAttribute('aria-pressed', 'true')
    await settledModules(page)
    await expect(row, 'the quarantine list shows the account after the quarantine').toBeVisible()
    expect((await listModuleAccounts(adm, module, { quarantined: true })).some((a) => a.id === id), 'the API quarantine list holds the account').toBe(true)
    // ... and lifting it takes it out of the list (the page asks again: a toggle of the quick filter)
    await move(module, id, 'unquarantine', why('unquarantine'))
    await expect(row).toContainText(t('admin.modules.accounts.state.active'))
    await quick.click()
    await expect(quick).toHaveAttribute('aria-pressed', 'false')
    await settledModules(page)
    await quick.click()
    await expect(quick).toHaveAttribute('aria-pressed', 'true')
    await settledModules(page)
    await expect(row, 'the quarantine list does not show the account after the quarantine was lifted').toHaveCount(0)
    expect((await listModuleAccounts(adm, module, { quarantined: true })).some((a) => a.id === id), 'the API quarantine list no longer holds the account').toBe(false)
    await quick.click()
    await expect(quick).toHaveAttribute('aria-pressed', 'false')
    await settledModules(page)
    await expect(row).toBeVisible()

    // PAUSE: the filter on paused finds it, and not-paused does not; then lifted
    await refuseWithoutReason(id, 'pause')
    await move(module, id, 'pause', why('pause'))
    await expect(row).toContainText(t('admin.modules.accounts.state.paused'))
    await tri('admin.modules.accounts.filter.paused').selectOption('true')
    await apply()
    await expect(row, 'the filter on paused accounts finds the paused account').toBeVisible()
    await tri('admin.modules.accounts.filter.paused').selectOption('false')
    await apply()
    await expect(row, 'the filter on accounts that are not paused leaves it out').toHaveCount(0)
    await tri('admin.modules.accounts.filter.paused').selectOption('')
    await apply()
    await expect(row).toBeVisible()
    await move(module, id, 'unpause', why('unpause'))
    await expect(row).toContainText(t('admin.modules.accounts.state.active'))

    // DISABLE: the same
    await refuseWithoutReason(id, 'disable')
    await move(module, id, 'disable', why('disable'))
    await expect(row).toContainText(t('admin.modules.accounts.state.disabled'))
    await tri('admin.modules.accounts.filter.disabled').selectOption('true')
    await apply()
    await expect(row, 'the filter on disabled accounts finds the disabled account').toBeVisible()
    await tri('admin.modules.accounts.filter.disabled').selectOption('')
    await apply()
    await move(module, id, 'enable', why('enable'))
    await expect(row).toContainText(t('admin.modules.accounts.state.active'))
    const after = await moduleAccount(adm, module, id)
    expect(after.paused || after.quarantined || after.disabled, 'the account is as it was found: healthy').toBe(false)

    // THE MODULE'S OWN HISTORY shows the operator's moves, in the module's words, with the reasons
    const dialog = await openHistory(page, id)
    await expect(dialog.getByText(t('admin.modules.accounts.events.actor.admin'), { exact: true }).first(), 'the history says an operator did it').toBeVisible()
    for (const [verb, word] of [
      ['quarantine', t('admin.modules.accounts.events.action.quarantine')],
      ['unquarantine', t('admin.modules.accounts.events.action.unquarantine')],
      ['pause', t('admin.modules.accounts.events.action.pause')],
      ['unpause', t('admin.modules.accounts.events.action.unpause')],
      ['disable', t('admin.modules.accounts.events.action.disable')],
      ['enable', t('admin.modules.accounts.events.action.enable')],
    ] as const) {
      await expect(dialog.getByRole('row').filter({ hasText: why(verb) }), `the history has the ${verb} with the operator's reason`).toContainText(word)
    }
    await shot(page, `admin-modules-${module}-account-history`)
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()

    // THE AUDIT: two rows for each move, the request first and then what came of it, naming the administrator, the target `<module>/<account>`
    const verbs: Array<[AccountVerb, Record<string, boolean>]> = [
      ['quarantine', { quarantined: true, paused: false, disabled: false }],
      ['unquarantine', { quarantined: false, paused: false, disabled: false }],
      ['pause', { quarantined: false, paused: true, disabled: false }],
      ['unpause', { quarantined: false, paused: false, disabled: false }],
      ['disable', { quarantined: false, paused: false, disabled: true }],
      ['enable', { quarantined: false, paused: false, disabled: false }],
    ]
    const audited: AuditEntry[] = []
    for (const [verb, flags] of verbs) {
      const rows = await rowsOf(`module.account.${verb}`, `${module}/${id}`, mark, why(verb))
      audited.push(...rows)
      const [asked, done] = expectTwoPhase(rows, ['requested', 'done'])
      expect(asked.details['module'] === module && asked.details['id'] === id && asked.details['verb'] === verb, 'the request row names the module, the account and the verb').toBe(true)
      expect(asked.reason.includes(why(verb)), "the row carries the administrator's reason").toBe(true)
      const to = done.details['to'] as Record<string, unknown> | undefined
      expect(to !== undefined && Object.entries(flags).every(([k, v]) => to[k] === v), `the second row says the account came out ${verb}d: the flags the module reported`).toBe(true)
      expect(done.details['already'], 'the move was not a repeat').toBe(false)
    }
    expect(audited.length, 'twelve audit rows: two for each of the six moves').toBe(12)
    if (secretIsKnown) expect(holdsCanary(JSON.stringify(audited)), 'the audit rows hold no secret').toBe(false)
  } finally {
    page.off('response', onResponse)
  }

  // NO SECRET: the account objects the page received hold only the members of the list, a credential only as `has_credential`, and (module 3) not the canary
  const bodies = await Promise.all(lists)
  expect(bodies.length, 'the page received the account list at least once').toBeGreaterThan(0)
  for (const body of bodies.filter((b) => b !== '')) {
    const items = (JSON.parse(body) as { items?: Array<Record<string, unknown>> }).items ?? []
    expect(items.every((a) => Object.keys(a).every((k) => ACCOUNT_KEYS.has(k)) && typeof a['has_credential'] === 'boolean'), 'every account object has only the members of the list and says whether it holds a credential').toBe(true)
    expect(/smtp_secret|smtp_username|password/i.test(body), 'no account object has a member for the SMTP secret, the username or a password').toBe(false)
    if (secretIsKnown) expect(holdsCanary(body), 'the list the page received holds no secret').toBe(false)
  }
  if (secretIsKnown) expect(await documentHolds(page, canaryPassword()), 'the page holds no secret').toBe(false)
  expect(rawTextProblems(await readableText(page)), 'the page holds no raw answer and no module sentence').toEqual([])
}

test.describe("the module operations of the admin console", () => {
  test.beforeAll(async ({ browser, playwright }) => {
    test.setTimeout(300_000)
    apiCtx = await openApi(playwright)
    win = await openPage(browser)
    log = logRequests(win.page)
    // one sign in and one code for the whole file; then the same administrator's API token (the access token of a session that is already aal2 is never ended by another sign in)
    await openAdminArea(win.page, 'a', '/admin/modules', t('admin.modules.title'))
    adm = await adminApi(apiCtx, 'a')
    canary = await createCanaryAccount(apiCtx, adm, `mod${RUN}`)
    undo.push({ what: 'the module 3 account', run: () => removeCanaryAccount(apiCtx, canary) })
    const c = user('c')
    if (c.m2_account_id === null) throw new Error('user c has no module 2 sending account in the fixtures file: the stage made none')
    m2Account = await moduleAccount(adm, 'm2', c.m2_account_id)
    const pool = (await m2Pools(adm)).find((p) => p.id === m2Account.pool_id)
    if (pool === undefined) throw new Error("module 2's pool of user c is in no list of the operator API")
    m2Pool = pool
  })

  test.afterAll(async () => {
    test.setTimeout(240_000)
    const failed: string[] = []
    for (const step of [...undo].reverse()) {
      try {
        await step.run()
      } catch {
        failed.push(step.what)
      }
    }
    await win?.context.close().catch(() => undefined)
    await apiCtx?.dispose().catch(() => undefined)
    expect(failed, 'everything a test of this file changed was put back').toEqual([])
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // health
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  const CHECK_WORDS: Record<string, string> = {
    db: t('admin.modules.health.check.db'),
    singleton_lock: t('admin.modules.health.check.singleton_lock'),
    pepper: t('admin.modules.health.check.pepper'),
    queue: t('admin.modules.health.check.queue'),
  }

  test('HEALTH: the three module cards are alive and ready with their checks; modules 2 and 3 report themselves; the platform holds the leader lock and runs its engine', async () => {
    const { page } = win
    await openSection(page, 'health')
    const health = await moduleHealth(adm)
    expect(health.modules.map((m) => m.module), 'the three modules in order').toEqual(['m1', 'm2', 'm3'])

    for (const row of health.modules) {
      expect(row.configured && row.healthz.ok && row.readyz.ready && row.error === null, `module ${row.module} is configured, alive, ready and reports no error`).toBe(true)
      const card = page.getByTestId(`admin-module-health-${row.module}`)
      await expect(card).toBeVisible()
      await expect(card.getByText(t('admin.modules.health.live.ok'), { exact: true })).toBeVisible()
      await expect(card.getByText(t('admin.modules.health.ready.ok'), { exact: true })).toBeVisible()
      expect(Object.keys(row.readyz.checks).length, `module ${row.module} reports readiness checks`).toBeGreaterThan(0)
      for (const [check, ok] of Object.entries(row.readyz.checks)) {
        await expect(card.getByRole('listitem').filter({ hasText: CHECK_WORDS[check] ?? check }), `the card shows the check ${check}`).toContainText(t(ok ? 'admin.modules.health.check.ok' : 'admin.modules.health.check.failing'))
      }
      if (row.module === 'm1') {
        expect(row.admin, 'module 1 has no operator summary').toBeNull()
        await expect(card.getByText(t('admin.modules.health.noSummary.m1'), { exact: true })).toBeVisible()
        await expect(card.getByText(t('admin.modules.health.operatorKey.none'), { exact: true })).toBeVisible()
        continue
      }
      expect(row.admin !== null && row.admin_configured, `module ${row.module} reports its own summary: its operator key is in the platform`).toBe(true)
      await expect(card.getByText(t('admin.modules.health.operatorKey.set'), { exact: true })).toBeVisible()
      // one paragraph holds this line and "Taken at <time>", so the line is matched as a part of it
      await expect(card.getByText(t('admin.modules.health.summary.title'), { exact: false })).toBeVisible()
      for (const word of [t('admin.modules.health.dispatch.label'), t('admin.modules.health.queue.label'), t('admin.modules.health.boxes.label'), t('admin.modules.health.accounts.label')]) {
        await expect(card.getByRole('term').filter({ hasText: new RegExp(`^${word}$`) }), `the summary of module ${row.module} has "${word}"`).toBeVisible()
      }
      await expect(card).toContainText(new RegExp(`${t('admin.modules.health.accounts.healthy')}: \\d`))
      await expect(card).toContainText(new RegExp(`${t('admin.modules.health.boxes.active')}: \\d`))
      await expect(card).toContainText(new RegExp(`${t('admin.modules.health.queue.queued')}: \\d`))
    }

    // the platform's own loops
    expect(health.loops !== null && health.loops.leader.held && health.loops.engine.enabled && health.loops.engine.running, 'the API says the leader lock is held and the engine runs').toBe(true)
    const loops = page.getByTestId('admin-platform-loops')
    await expect(loops.getByText(t('admin.modules.loops.leader.badge.held'), { exact: true })).toBeVisible()
    await expect(loops).toContainText(/holds the leader lock and runs the loops/)
    await expect(loops.getByText(t('admin.modules.loops.engine.running'), { exact: true })).toBeVisible()
    await expect(loops.getByText(t('admin.modules.loops.engine.label'), { exact: true })).toBeVisible()
    await expect(loops.getByText(t('admin.modules.loops.sync.label'), { exact: true })).toBeVisible()
  })

  test('AUTO-REFRESH: the health section asks again no faster than its interval (at most 2 calls in 20 seconds), and "Refresh now" asks at once', async () => {
    const { page } = win
    const path = '/v1/admin/modules/health'
    const before = log.count('GET', path)
    await page.goto('/admin/modules')
    await expect(sectionHeading(page, 'health')).toBeVisible()
    await expect.poll(() => log.count('GET', path) - before, { message: 'the section asked once for its data' }).toBeGreaterThan(0)
    const first = log.times('GET', path)[before] as number
    // THE CLOCK IS THE PROPERTY: the page polls every 15 seconds, so what it may do in 20 is only knowable by letting 20 seconds go by
    await page.waitForTimeout(Math.max(0, first + 20_000 - Date.now()))
    const calls = log.times('GET', path).slice(before)
    expect(calls.length, 'the section asked at least once and at most twice in 20 seconds').toBeGreaterThanOrEqual(1)
    expect(calls.length, 'the section asked at most twice in 20 seconds').toBeLessThanOrEqual(2)
    if (calls.length === 2) expect((calls[1] as number) - (calls[0] as number), 'two calls are at least about 15 seconds apart').toBeGreaterThanOrEqual(14_000)

    // CONTROL: the counter counts. "Refresh now" is one more call, at once, and the "last updated" line moves (20 seconds have passed since the page's own)
    const stamp = (): Promise<string> => page.getByText(/^Last updated at /).first().innerText()
    const stampBefore = await stamp()
    const sent = log.count('GET', path)
    await page.getByRole('button', { name: t('admin.modules.refresh'), exact: true }).click()
    await expect.poll(() => log.count('GET', path), { message: '"Refresh now" asks the platform at once' }).toBe(sent + 1)
    await expect.poll(stamp, { message: 'the "last updated" line moved' }).not.toBe(stampBefore)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // stuck jobs
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('STUCK JOBS: the section shows the table, or its empty state, as the operator API says', async () => {
    const { page } = win
    await openSection(page, 'stuck')
    const stuck = await adm.getJson<StuckJobsPage>('/v1/admin/ops/stuck-jobs')
    const minutes = new Intl.NumberFormat('en-US').format(stuck.threshold_minutes)
    await expect(page.getByText(t('admin.modules.stuck.threshold', { minutes }), { exact: true }), 'the section says what "stuck" means, with the limit').toBeVisible()
    const empty = page.getByText(t('admin.modules.stuck.empty.title'), { exact: true })
    await expect(empty, 'the empty state shows exactly when the API lists no job').toHaveCount(stuck.items.length === 0 ? 1 : 0)
    if (stuck.items.length === 0) {
      await expect(page.getByText(t('admin.modules.stuck.empty.body'), { exact: true })).toBeVisible()
    } else {
      for (const job of stuck.items) await expect(page.getByTestId(`admin-stuck-row-${job.id}`)).toBeVisible()
    }
    await expect(page.getByRole('region', { name: t('admin.modules.stuck.caption'), exact: true })).toBeVisible()
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // module 1
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('MODULE 1: the nodes table shows the active node and the quarantined one with its failed check, the note says there are no operator controls, and there is no control to act with', async () => {
    const { page } = win
    const mark = await auditMark(apiCtx)
    const writesBefore = log.writes().length
    await openSection(page, 'nodes')
    await expect(page.getByText('Module 1 has no operator controls.', { exact: false }), 'the note says module 1 has no operator controls').toBeVisible()

    const active = page.getByTestId('admin-node-row-e2e-node-active')
    await expect(active).toBeVisible()
    await expect(active).toContainText(t('admin.modules.nodes.status.active'))
    await expect(active).toContainText(t('admin.modules.nodes.audit.ok'))
    await expect(active).toContainText(t('admin.modules.nodes.warmup.line', { used: '3', cap: '50' }))
    await expect(active).toContainText(t('admin.modules.nodes.promotion.promoted'))
    await expect(active).toContainText(t('admin.modules.nodes.port.open'))

    const held = page.getByTestId('admin-node-row-e2e-node-quarantined')
    await expect(held).toBeVisible()
    await expect(held).toContainText(t('admin.modules.nodes.status.quarantined'))
    await expect(held).toContainText(t('admin.modules.nodes.audit.failing'))
    await expect(held).toContainText(t('admin.modules.nodes.audit.failed', { checks: t('admin.modules.nodes.check.ptr') }))
    await expect(held).toContainText(t('admin.modules.nodes.port.closed'))
    await expect(held).toContainText(t('admin.modules.nodes.promotion.not'))

    // the quarantine list: the quarantined node, with the failed check word, and not the active one
    const listed = page.getByTestId('admin-node-quarantined-e2e-node-quarantined')
    await expect(listed).toBeVisible()
    await expect(listed).toContainText(t('admin.modules.nodes.quarantined.item', { id: 'e2e-node-quarantined' }))
    await expect(listed).toContainText(t('admin.modules.nodes.audit.failed', { checks: t('admin.modules.nodes.check.ptr') }))
    await expect(page.getByTestId('admin-node-quarantined-e2e-node-active'), 'the active node is not in the quarantine list').toHaveCount(0)

    // THERE IS NO CONTROL: the one button of the section is the one that asks again; no field, no list box, no switch, no link
    const panel = page.getByRole('tabpanel')
    expect(await panel.getByRole('button').allInnerTexts(), 'the only button of the module 1 section asks the platform again').toEqual([t('admin.modules.refresh')])
    for (const role of ['textbox', 'combobox', 'checkbox', 'radio', 'switch', 'link', 'searchbox'] as const) {
      await expect(panel.getByRole(role), `the module 1 section has no ${role}`).toHaveCount(0)
    }
    await shot(page, 'admin-modules-nodes-live')

    // the API agrees: read-only, both nodes, and no write route exists for a node
    const view = await adm.getJson<{ nodes: Array<{ id: string; status: string }>; quarantined: string[]; editable: boolean }>('/v1/admin/modules/m1/nodes')
    expect(view.editable, 'the API says module 1 is not editable').toBe(false)
    expect(view.nodes.map((n) => n.id).sort(), 'the API lists the two nodes of the stage').toEqual(['e2e-node-active', 'e2e-node-quarantined'])
    expect(view.quarantined, 'the API quarantine list is the quarantined node').toEqual(['e2e-node-quarantined'])
    const probe = await adm.post('/v1/admin/modules/m1/nodes/e2e-node-active/quarantine', { reason: 'e2e probe: module 1 has no such route' })
    expect([404, 405], 'a node move is no route of the API').toContain(probe.status())
    expect(log.writes().length, 'looking at the nodes sent no write').toBe(writesBefore)
    const written = await newRows(mark)
    expect(written.map((r) => r.action), 'looking at module 1 and asking for a move that does not exist wrote no audit row').toEqual([])
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // accounts
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('MODULE 3 ACCOUNTS: list, filter, quarantine, pause and disable with a reason each and back, the module history, the two audit rows of each move, and no secret anywhere', async () => {
    await exerciseAccount('m3', { owner: canary.ownerId }, canary.id, true)
  })

  test("MODULE 2 ACCOUNTS: the same for module 2's account of user c (its pool filters the list)", async () => {
    await exerciseAccount('m2', { pool: m2Account.pool_id as string }, m2Account.id, false)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // pools
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test("POOLS: module 2's pool of user c is disabled with a reason and enabled again, each audited in two rows, and the pool is back as it was", async () => {
    const { page } = win
    expect(m2Pool.enabled, 'the pool starts enabled').toBe(true)
    undo.push({
      what: 'the module 2 pool',
      run: async () => {
        const now = (await m2Pools(adm)).find((p) => p.id === m2Pool.id)
        if (now !== undefined && !now.enabled) await adm.postJson(`/v1/admin/modules/m2/pools/${m2Pool.id}/enabled`, { enabled: true, reason: 'e2e cleanup' })
      },
    })
    const marker = `e2e pool ${RUN}`
    const mark = await auditMark(apiCtx)
    await openSection(page, 'accounts')
    await showAccounts(page, 'm2', { pool: m2Pool.id })
    const row = page.getByTestId(`admin-pool-row-${m2Pool.id}`)
    await expect(row).toBeVisible()
    await expect(row).toContainText(m2Pool.name)
    await expect(row).toContainText(t('admin.modules.pools.enabled'))

    const act = async (enable: boolean, reason: string | null): Promise<void> => {
      const name = m2Pool.name === '' ? m2Pool.id : m2Pool.name
      await row.getByRole('button', { name: t('admin.modules.pools.action.for', { action: t(enable ? 'admin.modules.pools.action.enable' : 'admin.modules.pools.action.disable'), name }), exact: true }).click()
      const dialog = dialogNamed(page, t(enable ? 'admin.modules.pools.dialog.enable' : 'admin.modules.pools.dialog.disable'))
      await expect(dialog).toBeVisible()
      const confirm = dialog.getByRole('button', { name: t(enable ? 'admin.modules.pools.confirm.enable' : 'admin.modules.pools.confirm.disable'), exact: true })
      if (reason === null) {
        const sends = log.count('POST', new RegExp(`/pools/${m2Pool.id}/enabled$`))
        await confirm.click()
        await expect(dialog.getByText(t('admin.modules.reason.tooShort'), { exact: true }), 'a pool move with no reason shows the inline error').toBeVisible()
        expect(log.count('POST', new RegExp(`/pools/${m2Pool.id}/enabled$`)), 'nothing was sent without a reason').toBe(sends)
        await page.keyboard.press('Escape')
        await expect(dialog).toBeHidden()
        return
      }
      await dialog.getByLabel(t('admin.modules.reason.label'), { exact: true }).fill(reason)
      await confirm.click()
      await expect(dialog).toBeHidden()
      await expect(page.getByText(t(enable ? 'admin.modules.pools.done.enable' : 'admin.modules.pools.done.disable', { name }), { exact: true })).toBeVisible()
    }

    await act(false, null)
    await act(false, `${marker} disable`)
    await expect(row).toContainText(t('admin.modules.pools.disabled'))
    expect((await m2Pools(adm)).find((p) => p.id === m2Pool.id)?.enabled, "module 2 reports the pool disabled").toBe(false)
    await shot(page, 'admin-modules-pool-disabled')
    await act(true, `${marker} enable`)
    await expect(row).toContainText(t('admin.modules.pools.enabled'))
    expect((await m2Pools(adm)).find((p) => p.id === m2Pool.id)?.enabled, 'module 2 reports the pool enabled again: it is as it was').toBe(true)

    const [asked, done] = expectTwoPhase(await rowsOf('module.pool.update', `m2/${m2Pool.id}`, mark, `${marker} disable`), ['requested', 'done'])
    expect(asked.details['old'] === true && asked.details['new'] === false && asked.details['id'] === m2Pool.id, 'the disabling names the pool and says old enabled, new disabled').toBe(true)
    expect(done.details['verified'], 'module 2 was asked again and showed the new value').toBe(true)
    const [reopened] = expectTwoPhase(await rowsOf('module.pool.update', `m2/${m2Pool.id}`, mark, `${marker} enable`), ['requested', 'done'])
    expect(reopened.details['old'] === false && reopened.details['new'] === true, 'the enabling says old disabled, new enabled').toBe(true)
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // dials
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  /** Opens the editor of one setting of a module through the Settings section. */
  async function openEditor(module: OperatedModule, key: string) {
    const { page } = win
    await openSection(page, 'dials')
    await page.getByLabel(t('admin.modules.dials.module.label'), { exact: true }).selectOption(module)
    await settledModules(page)
    await page.getByLabel(t('admin.modules.dials.search.label'), { exact: true }).fill(key)
    const row = page.getByTestId(`admin-config-row-${key}`)
    await expect(row).toBeVisible()
    await row.getByRole('button', { name: t('admin.modules.dials.edit.for', { key }), exact: true }).click()
    const dialog = dialogNamed(page, t('admin.modules.dials.dialog.title', { key }))
    await expect(dialog).toBeVisible()
    return { row, dialog, field: dialog.getByLabel(t('admin.modules.dials.editor.label'), { exact: true }), save: dialog.getByRole('button', { name: t('admin.modules.dials.save'), exact: true }), reason: dialog.getByLabel(t('admin.modules.reason.label'), { exact: true }) }
  }

  const dialOf = async (module: OperatedModule, key: string): Promise<ConfigDial> => {
    const dial = (await moduleConfig(adm, module)).find((d) => d.key === key)
    if (dial === undefined) throw new Error(`module ${module.slice(1)} has no setting ${key}`)
    return dial
  }

  const putDial = (module: OperatedModule, key: string, value: unknown, reason: string): Promise<unknown> => adm.putJson(`/v1/admin/modules/${module}/config/${key}`, { value, reason })

  test("A DIAL: module 2's health window is changed to 120 with a reason, read back on screen, TOOK EFFECT in the module's own summary, audited with the old and the new value, and restored", async () => {
    const { page } = win
    const KEY = 'health_metrics_window_sec'
    const before = await dialOf('m2', KEY)
    const old = before.value
    expect(typeof old === 'number', 'the setting holds a number').toBe(true)
    const want = old === 120 ? 180 : 120
    undo.push({
      what: `module 2's ${KEY}`,
      run: async () => {
        if ((await dialOf('m2', KEY)).value !== old) await putDial('m2', KEY, old, 'e2e cleanup')
      },
    })
    const marker = `e2e dial ${RUN}`
    const mark = await auditMark(apiCtx)
    const puts = (): number => log.count('PUT', new RegExp(`/modules/m2/config/${KEY}$`))

    const { row, dialog, field, save, reason } = await openEditor('m2', KEY)
    await expect(dialog).toContainText(t('admin.modules.dials.dialog.type', { type: before.value_type }))
    // a value that is no whole number, and a missing reason: each refused on the page, nothing sent
    const sent = puts()
    await field.fill('12.5')
    await reason.fill(`${marker} bad value`)
    await save.click()
    await expect(dialog.getByText(t('admin.modules.dials.editor.needInteger'), { exact: true }), 'a value that is not a whole number is refused on the page').toBeVisible()
    await field.fill(String(want))
    await reason.fill('')
    await save.click()
    await expect(dialog.getByText(t('admin.modules.reason.tooShort'), { exact: true }), 'no reason: the inline error').toBeVisible()
    expect(puts(), 'nothing was sent for a bad value or for no reason').toBe(sent)

    await reason.fill(`${marker} change`)
    await save.click()
    await expect(dialog).toBeHidden()
    // the page says what the MODULE reports back, and the row shows it
    const result = page.getByRole('status', { name: t('admin.modules.result.region'), exact: true })
    await expect(result).toContainText(t('admin.modules.dials.saved', { module: t('admin.modules.short.m2'), key: KEY }))
    await expect(result).toContainText(String(want))
    await expect(row.getByRole('cell').first(), 'the row shows the value read back from the module').toHaveText(String(want))
    if (want !== before.default_value) await expect(row, 'a value that is not the default says so').toContainText(t('admin.modules.dials.changed'))
    expect((await dialOf('m2', KEY)).value, 'the operator API reads the new value').toBe(want)

    // IT TOOK EFFECT: the module's own summary reports the window it now uses (the platform keeps a summary for 10 seconds, so the first reads may still be the old one)
    await expect
      .poll(async () => (await moduleHealth(adm)).modules.find((m) => m.module === 'm2')?.admin?.window_sec, { message: "module 2's own summary reports the new window", timeout: 60_000, intervals: [3_000] })
      .toBe(want)

    // THE AUDIT: the request and its outcome, each with the old and the new value
    const [asked, done] = expectTwoPhase(await rowsOf('module.config.update', `m2/${KEY}`, mark, marker), ['requested', 'done'])
    for (const r of [asked, done]) expect(r.details['key'] === KEY && r.details['old'] === old && r.details['new'] === want, 'each row says the setting, its old value and its new value').toBe(true)
    expect(done.details['verified'], 'the platform read the value back before it said it took effect').toBe(true)

    // RESTORE (through the screen: the editor opens on the new value)
    const back = await openEditor('m2', KEY)
    await back.field.fill(String(old))
    await back.reason.fill(`${marker} restore`)
    await back.save.click()
    await expect(back.dialog).toBeHidden()
    expect((await dialOf('m2', KEY)).value, 'the setting is back as it was').toBe(old)
    const [, restored] = expectTwoPhase(await rowsOf('module.config.update', `m2/${KEY}`, mark, `${marker} restore`), ['requested', 'done'])
    expect(restored.details['old'] === want && restored.details['new'] === old, 'the restore is audited too').toBe(true)
  })

  test('AN ORDERING RULE: module 3\'s minimum send delay above its maximum is refused with the sentence of the screen, and nothing changes', async () => {
    const { page } = win
    const MIN = 'send_delay_min_sec'
    const MAX = 'send_delay_max_sec'
    const min = (await dialOf('m3', MIN)).value
    const max = (await dialOf('m3', MAX)).value
    expect(typeof min === 'number' && typeof max === 'number' && min <= max, 'the two settings are numbers in order').toBe(true)
    undo.push({
      what: `module 3's ${MIN}`,
      run: async () => {
        if ((await dialOf('m3', MIN)).value !== min) await putDial('m3', MIN, min, 'e2e cleanup')
      },
    })
    const marker = `e2e ordering ${RUN}`
    const mark = await auditMark(apiCtx)
    const { row, dialog, field, save, reason } = await openEditor('m3', MIN)
    await field.fill(String((max as number) + 5))
    await reason.fill(marker)
    await save.click()
    await expect(dialog.getByText(t('admin.modules.dials.ordering', { key: MIN }), { exact: true }), 'the refusal is the screen\'s sentence about the order of two settings').toBeVisible()
    await expect(dialog, 'the dialog stays open on a refusal').toBeVisible()
    await shot(page, 'admin-modules-dial-refused')
    await dialog.getByRole('button', { name: t('common.cancel'), exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect(row.getByRole('cell').first(), 'the row still shows the old value').toHaveText(String(min))
    expect((await dialOf('m3', MIN)).value, 'the module still holds the old value').toBe(min)
    expect((await dialOf('m3', MAX)).value, 'the maximum is untouched too').toBe(max)

    // the attempt is on record, and it says it failed
    const [asked, failed] = expectTwoPhase(await rowsOf('module.config.update', `m3/${MIN}`, mark, marker), ['requested', 'failed'])
    expect(asked.details['old'] === min && asked.details['new'] === (max as number) + 5, 'the request row has the old value and the value asked for').toBe(true)
    expect(typeof failed.details['module_reason'] === 'string' && /^[a-z_]+$/.test(failed.details['module_reason']), 'the failed row says why in one word of the platform, never the module\'s sentence').toBe(true)
  })

  test('A HIDDEN DIAL: an address that holds a credential shows [set] or [unset] and never its value: not on the page, not in a response, not in the audit rows, not in the audit export', async () => {
    const { page } = win
    const KEY = 'alert_webhook_url'
    const before = await dialOf('m2', KEY)
    expect(before.hidden && before.value === '[unset]', 'the setting is hidden and starts unset').toBe(true)
    undo.push({
      what: `module 2's ${KEY}`,
      run: async () => {
        if ((await dialOf('m2', KEY)).value !== '[unset]') await putDial('m2', KEY, '', 'e2e cleanup')
      },
    })
    const hook = `http://e2e-hook-${RUN}.example.test/alert`
    const marker = `e2e hidden ${RUN}`
    const mark = await auditMark(apiCtx)
    const watch = watchSecret(page, hook)

    const { row, dialog, field, save, reason } = await openEditor('m2', KEY)
    await expect(row).toContainText('[unset]')
    await expect(row).toContainText(t('admin.modules.dials.hidden'))
    await expect(dialog).toContainText(t('admin.modules.dials.dialog.hiddenHint'))
    await expect(field, 'a hidden setting opens with an empty field: its value is not known to the page').toHaveValue('')
    expect(await field.getAttribute('type'), 'the field of a hidden setting is a password field').toBe('password')
    await field.fill(hook)
    await reason.fill(`${marker} set`)
    await save.click()
    await expect(dialog).toBeHidden()
    await expect(row.getByRole('cell').first()).toHaveText('[set]')
    await expect(page.getByRole('status', { name: t('admin.modules.result.region'), exact: true })).toContainText('[set]')
    await shot(page, 'admin-modules-hidden-dial')

    // the value is nowhere: the page, the answers it received, the setting as the API lists it, the audit rows and the audit export
    expect(await documentHolds(page, hook), 'the page holds no part of the address').toBe(false)
    expect(await watch.holders(), 'no answer the page received holds the address').toEqual([])
    expect(watch.requestsThatHeldIt(), 'only the one request that SET it carried the address').toBe(1)
    const dial = await dialOf('m2', KEY)
    expect(dial.value === '[set]' && dial.hidden, 'the operator API says [set] and hidden').toBe(true)
    const rows = await rowsOf('module.config.update', `m2/${KEY}`, mark, `${marker} set`)
    const [asked, done] = expectTwoPhase(rows, ['requested', 'done'])
    expect(asked.details['old'] === '[unset]' && asked.details['new'] === '[set]', 'the audit says [unset] then [set]').toBe(true)
    expect(done.details['verified'], 'the write was read back').toBe(true)
    const everything = JSON.stringify(await auditRows(apiCtx, { action: 'module.config.update' }))
    expect(everything.includes(hook), 'the audit rows hold no part of the address').toBe(false)
    const csv = await adm.get('/v1/admin/audit.csv')
    expect(csv.status(), 'the audit export is served').toBe(200)
    expect((await csv.text()).includes(hook), 'the audit export holds no part of the address').toBe(false)

    // back to unset, through the screen: an empty value clears it
    const back = await openEditor('m2', KEY)
    await back.field.fill('')
    await back.reason.fill(`${marker} clear`)
    await back.save.click()
    await expect(back.dialog).toBeHidden()
    await expect(back.row.getByRole('cell').first()).toHaveText('[unset]')
    expect((await dialOf('m2', KEY)).value, 'the setting is unset again').toBe('[unset]')
    const [clearAsked] = expectTwoPhase(await rowsOf('module.config.update', `m2/${KEY}`, mark, `${marker} clear`), ['requested', 'done'])
    expect(clearAsked.details['old'] === '[set]' && clearAsked.details['new'] === '[unset]', 'clearing it is audited as [set] then [unset]').toBe(true)
    expect(await documentHolds(page, hook), 'the page still holds no part of the address').toBe(false)
    expect(await watch.holders(), 'and still no answer holds it').toEqual([])
    watch.stop()
  })

  test('MODULE 1 SETTINGS: the note says there is nothing to edit, and the API agrees', async () => {
    const { page } = win
    await openSection(page, 'dials')
    await page.getByLabel(t('admin.modules.dials.module.label'), { exact: true }).selectOption('m1')
    const note = page.getByTestId('admin-config-m1-note')
    await expect(note).toBeVisible()
    await expect(note).toContainText(t('admin.modules.dials.m1.note'))
    await expect(page.getByRole('table'), 'module 1 has no table of settings').toHaveCount(0)
    await expect(page.getByRole('button', { name: /^Edit /i }), 'module 1 has no Edit button').toHaveCount(0)
    const view = await adm.getJson<{ items: unknown[]; editable: boolean }>('/v1/admin/modules/m1/config')
    expect(view.items.length === 0 && view.editable === false, 'the API lists no setting of module 1 and says it is not editable').toBe(true)
    expect(rawTextProblems(await readableText(page)), 'the section holds no raw answer and no module sentence').toEqual([])
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // a plain user
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('A PLAIN USER sees no Modules link and no admin navigation, and the address is "not found" (the control: the administrator has both)', async ({ browser }) => {
    const control = win.page
    await expect(control.getByRole('navigation', { name: t('admin.nav.label') }).getByRole('link', { name: t('admin.nav.modules'), exact: true }), 'the administrator sees the Modules link').toBeVisible()

    const plain = await openPage(browser)
    try {
      const seen = logRequests(plain.page)
      await ready(apiCtx, 's')
      await signIn(plain.page, user('s'))
      await expect(plain.page.getByRole('navigation', { name: t('common.nav.label') }).getByRole('link', { name: t('common.nav.admin'), exact: true }), 'a plain user has no Admin link').toHaveCount(0)
      await plain.page.goto('/admin/modules')
      await expect(h1(plain.page, t('common.notFound.title')), 'the admin address is "not found" for a plain user').toBeVisible()
      await expect(plain.page.getByRole('navigation', { name: t('admin.nav.label') })).toHaveCount(0)
      await expect(plain.page.getByRole('link', { name: t('admin.nav.modules'), exact: true }), 'a plain user has no Modules link').toHaveCount(0)
      await expect(h1(plain.page, t('admin.modules.title'))).toHaveCount(0)
      expect(seen.count('GET', /\/v1\/admin\/modules/), 'the page asked no module route').toBe(0)
    } finally {
      await plain.context.close()
    }
  })
})
