// Module 1's console on the real stack (Phase 8, chunk A5, the console's half). The screens are the nodes section and the settings section of /admin/modules. Module 1 is the REAL one (`m1j`, with its operator
// API mounted: the platform holds its operator key, module 1 only the key's hash), so every move below is made at module 1 and read back from it.
//
// THE STAGE'S NODES are two fixture rows (tests/harness/e2e/stage.sh e2e_m1_nodes): `e2e-node-active` (active, green audit, today's warm-up window at 3 of 50) and `e2e-node-quarantined` (module 1's own quarantine,
// a red audit with one failed check). Module 1 has no node in its configuration and so no health watcher: a re-audit is answered in words. A stage that seeded NO node is not a failure of this file: each test that
// needs a node then says so (an annotation), asserts the empty state instead, and the settings tests (which need no node) run as they are.
//
//   1  NODE LIST     the table shows every node the API lists, with the state, whether it takes new checks, today's warm-up against the cap that applies, the last audit and the quarantine: the active node and the
//                    one module 1 quarantined itself (no operator hold to lift: Quarantine is offered, Remove quarantine is not)
//   2  DRAIN         a reason is asked for (none, two characters: refused where it is typed, nothing sent); the chip becomes Drained; module 1 holds it with the administrator's name and the reason; module 1's own
//                    record on the page shows the row; the platform's audit holds the two rows of the move, joined to module 1's own row by its id; undrain puts it back
//   3  QUARANTINE    the operator hold is set and lifted the same way; the hold on a node module 1 quarantined itself cannot be lifted (the API says so in a closed code); a move made behind the screen's back is
//                    answered in words ("already in that state") and the list is read again
//   4  RE-AUDIT      with no health watcher the answer is a sentence that says so (module 1 has none in this stack), and nothing changed
//   5  WARM-UP CAP   a cap within the ceiling is set and shown; one above the ceiling is refused in words and changes nothing; the cap is removed
//   6  SETTINGS      the reloadable settings have Edit, the restart-only ones none (and give their reason), a secret shows [set] or [unset]; a reloadable setting is changed with a reason, read back as an override
//                    with its source `override`, refused when it is not a value, and cleared
//   7  AUDIT         every action of 2 to 6 is in the platform's audit log under the administrator (`module.m1.*`), in two phases, and in module 1's own record
//   8  ACCESSIBLE    axe finds no violation in the sections or in a dialog, in the light theme and in the dark one
//
// THE ADMINISTRATOR is admin `a`, signed in ONCE in `beforeAll` (one code). Every change a test makes is undone in `afterAll` too, whatever failed. A REASON IS NEVER A PART OF ANOTHER one of this file (the audit
// is read by a part of the reason), so each move has a reason of its own.
//
// NOT CHECKED HERE: the platform with no key for module 1 (a unit test of the screens: this stack has one); a real node (the stack has fixture rows, and module 1 never reads them for routing); a health
// watcher's own audit; the second page of a long list.
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import type { M1AuditPage, M1ConsoleNode, M1Dial, M1DialList, M1NodeList, M1NodeVerb } from '../src/api/adminTypesM1.ts'
import { maybeT, t } from '../src/copy/index.ts'
import { admin as fixtureAdmin, adminApi, type AdminApi } from './support/admin.ts'
import { auditMark, auditRows, detailsHoldNoAddress, expectAudit, type AuditEntry } from './support/audit.ts'
import { expectNoA11yViolations } from './support/axe.ts'
import { escapeRegExp, runId } from './support/flows-data.ts'
import { h1 } from './support/flows-ui.ts'
import { type OpenPage, type RequestLog, chooseTheme, dialogNamed, logRequests, openAdminArea, openApi, openPage, openSection, rawTextProblems, readableText, settledModules } from './support/modules-ui.ts'
import { shot } from './support/shots.ts'

test.use({ trace: 'off', screenshot: 'off', video: 'off' })
test.describe.configure({ mode: 'serial', timeout: 240_000 })

const RUN = runId()
const ADMIN = 'E2E Admin A'
const MARKER = `e2e m1 ${RUN}`
const ACTIVE = 'e2e-node-active'
const HELD = 'e2e-node-quarantined'
const BASE = '/v1/admin/modules/m1'
const NUMBERS = new Intl.NumberFormat('en-US')

let win: OpenPage
let apiCtx: APIRequestContext
let adm: AdminApi
let log: RequestLog
/** the audit mark taken before the first change of the file */
let mark0 = 0n
let initial: M1NodeList
/** the actions the file performed, for the audit test */
const performed = new Set<string>()
/** what is put back in `afterAll`, last in first out */
const undo: Array<{ what: string; run: () => Promise<void> }> = []

const hasActive = (): boolean => initial.items.some((n) => n.id === ACTIVE)
const hasHeld = (): boolean => initial.items.some((n) => n.id === HELD)
const byId = (a: AuditEntry, b: AuditEntry): number => (BigInt(String(a.id)) < BigInt(String(b.id)) ? -1 : 1)
/** The line a template with a {time} makes, as a pattern (the time is whatever the browser's clock says). */
const withTime = (text: string): RegExp => new RegExp(`^${escapeRegExp(text).replace('@@', '.+')}$`)

const nodeApi = async (id: string): Promise<M1ConsoleNode> => (await adm.getJson<{ node: M1ConsoleNode }>(`${BASE}/nodes/${id}`)).node
const dialsApi = async (): Promise<M1Dial[]> => (await adm.getJson<M1DialList>(`${BASE}/config`)).items
const dialApi = async (key: string): Promise<M1Dial> => {
  const d = (await dialsApi()).find((x) => x.key === key)
  if (d === undefined) throw new Error(`module 1 lists no setting '${key}'`)
  return d
}

const nodeRow = (page: Page, id: string): Locator => page.getByTestId(`admin-m1-node-${id}`)
const dialRow = (page: Page, key: string): Locator => page.getByTestId(`admin-m1-dial-${key}`)
const nodeButton = (page: Page, verb: M1NodeVerb | 'cap' | 'capClear', id: string): Locator =>
  page.getByRole('button', { name: t('admin.m1.nodes.action.for', { action: t(`admin.m1.nodes.action.${verb}`), id }), exact: true })

/** The stage seeded no node: say so, and assert what the screen then shows. Returns false (the test ends there). */
async function needNodes(page: Page, ids: string[]): Promise<boolean> {
  if (ids.every((id) => initial.items.some((n) => n.id === id))) return true
  test.info().annotations.push({ type: 'note', description: `the stage seeded no node (${ids.join(', ')} missing): this test asserts the empty state instead` })
  await openSection(page, 'nodes')
  if (initial.items.length === 0) await expect(page.getByText(t('admin.m1.nodes.empty.title'), { exact: true }), 'module 1 has no node: the screen says so').toBeVisible()
  return false
}

/** One move of a node through its dialog: the button of the row, the reason, the confirm button; waits for the dialog to go and the result line. With `refusals`, first the two refused tries. */
async function move(page: Page, id: string, verb: M1NodeVerb, reason: string, options: { refusals?: boolean } = {}): Promise<void> {
  const path = new RegExp(`${BASE}/nodes/${escapeRegExp(id)}/${verb}$`)
  await nodeButton(page, verb, id).click()
  const dialog = dialogNamed(page, t(`admin.m1.nodes.dialog.${verb}`))
  await expect(dialog).toBeVisible()
  await expect(dialog.getByText(t(`admin.m1.nodes.about.${verb}`), { exact: true }), 'the dialog says what the move does').toBeVisible()
  const confirm = dialog.getByRole('button', { name: t(`admin.m1.nodes.confirm.${verb}`), exact: true })
  const box = dialog.getByLabel(t('admin.modules.reason.label'), { exact: true })
  if (options.refusals === true) {
    const before = log.count('POST', path)
    await confirm.click()
    await expect(dialog.getByText(t('admin.modules.reason.tooShort'), { exact: true }), 'no reason is refused where it is typed').toBeVisible()
    await box.fill('ab')
    await confirm.click()
    await expect(dialog.getByText(t('admin.modules.reason.tooShort'), { exact: true }), 'a reason of two characters is refused').toBeVisible()
    expect(log.count('POST', path), 'nothing was sent without a reason').toBe(before)
  }
  await box.fill(reason)
  await confirm.click()
  await expect(dialog, 'the dialog closed: module 1 took the move').toBeHidden()
  await expect(page.getByText(t(`admin.m1.nodes.done.${verb}`, { id }), { exact: true }), 'the page says the move was made').toBeVisible()
  performed.add(`node.${verb}`)
}

/** Module 1's own record has a row about this reason on the page (the section re-reads it after a change). */
async function recordShows(page: Page, reason: string, action: 'node.drain' | 'node.undrain' | 'node.quarantine' | 'node.warmup_cap.set', target: string): Promise<void> {
  const row = page.getByTestId(/^admin-m1-record-/).filter({ hasText: reason })
  await expect(row, "module 1's own record on the page has the row").toHaveCount(1)
  await expect(row).toContainText(t(`admin.m1.record.action.${action}`))
  await expect(row).toContainText(ADMIN)
  await expect(row).toContainText(target)
}

/**
 * The two rows the platform writes for a move of module 1 (the request, then what came of it) and module 1's own row they join on (`details.operation_id`). Returns both platform rows and module 1's.
 */
async function twoPhase(action: string, id: string, reason: string, own: string, outcomes: [string, string] = ['requested', 'done']): Promise<{ request: AuditEntry; done: AuditEntry; module: M1AuditPage['items'][number] | undefined }> {
  const rows = (await expectAudit(apiCtx, { action, admin: 'a', targetId: `m1/${id}`, reasonContains: reason, after: mark0 })).sort(byId)
  expect(rows.map((r) => r.details['outcome']), `the audit rows of ${action} on ${id}, oldest first: the request, then what came of it`).toEqual(outcomes)
  expect(rows.every((r) => r.admin.id === fixtureAdmin('a').id && r.admin.display_name === ADMIN), 'both rows name the administrator who acted').toBe(true)
  expect(rows.every((r) => r.target_type === 'module'), 'the rows are about a module').toBe(true)
  expect(rows.every(detailsHoldNoAddress), 'the details hold ids and values, never an address').toBe(true)
  const [request, done] = rows as [AuditEntry, AuditEntry]
  const operation = done.details['operation_id']
  if (outcomes[1] !== 'done' || typeof operation !== 'string') return { request, done, module: undefined }
  const record = (await adm.getJson<M1AuditPage>(`${BASE}/audit`, { target: id, limit: 100 })).items.find((e) => e.id === operation)
  expect(record, "module 1's own record has the row the platform's second row names (the two audits join on one id)").toBeDefined()
  expect(record?.action, "module 1's row is the same move").toBe(own)
  expect(record?.reason, "module 1 recorded the administrator's reason").toBe(reason)
  expect(record?.requested_by, "module 1 recorded the administrator's name").toBe(ADMIN)
  expect(record?.requested_by_id, "module 1 recorded the administrator's id").toBe(fixtureAdmin('a').id)
  return { request, done, module: record }
}

test.describe("module 1's console", () => {
  test.beforeAll(async ({ browser, playwright }) => {
    test.setTimeout(300_000)
    apiCtx = await openApi(playwright)
    win = await openPage(browser)
    log = logRequests(win.page)
    // one sign in and one code for the whole file; then the same administrator's API token (the access token of a session that is already aal2 is never ended by another sign in)
    await openAdminArea(win.page, 'a', '/admin/modules', t('admin.modules.title'))
    adm = await adminApi(apiCtx, 'a')
    mark0 = await auditMark(apiCtx)
    const res = await adm.get(`${BASE}/nodes`)
    if (res.status() !== 200) {
      let code = ''
      try {
        code = ((await res.json()) as { error?: { code?: string } }).error?.code ?? ''
      } catch {
        // not JSON
      }
      throw new Error(`module 1's console answered ${res.status()}${code === '' ? '' : ` (${code})`} to the list of nodes: the stage's platform has no operator key for module 1 (PLATFORM_M1_OPERATOR_KEY) or module 1 has no TM_OPERATOR_KEY_HASHES`)
    }
    initial = (await res.json()) as M1NodeList
    // a known start: the active node is as the stage made it (not drained, no hold, no cap of its own)
    if (hasActive()) {
      const n = await nodeApi(ACTIVE)
      expect(n.drained || n.quarantine.source === 'operator' || n.warmup.cap_override !== null, `the stage's node ${ACTIVE} starts as the stage made it: not drained, no operator hold, no cap of its own`).toBe(false)
    }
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

  /** Puts the node's flags back as they were found, through the API, whatever state a failed test left. */
  const restoreNode = (id: string): void => {
    undo.push({
      what: `the node ${id}`,
      run: async () => {
        const n = await nodeApi(id)
        const note = { reason: 'e2e cleanup: put the node back as the stage made it' }
        if (n.drained) await adm.postJson(`${BASE}/nodes/${id}/undrain`, note)
        if (n.quarantine.source === 'operator') await adm.postJson(`${BASE}/nodes/${id}/unquarantine`, note)
        if (n.warmup.cap_override !== null) await adm.putJson(`${BASE}/nodes/${id}/warmup-cap`, { cap: null, ...note })
      },
    })
  }

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 1 the list
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test("1  NODE LIST: every node the API lists is a row with its state, whether it takes new checks, today's warm-up, its last audit and its quarantine; the fixture nodes read as the stage made them", async () => {
    const { page } = win
    await openSection(page, 'nodes')
    if (initial.items.length === 0) {
      test.info().annotations.push({ type: 'note', description: 'the stage seeded no node: the screen is judged by its empty state' })
      await expect(page.getByText(t('admin.m1.nodes.empty.title'), { exact: true })).toBeVisible()
      return
    }
    await expect(page.getByTestId(/^admin-m1-node-/), 'one row for each node the API lists').toHaveCount(initial.items.length)
    for (const n of initial.items) await expect(nodeRow(page, n.id)).toBeVisible()
    if (hasActive()) {
      const api = await nodeApi(ACTIVE)
      const row = nodeRow(page, ACTIVE)
      expect(api.state, 'the active node reads active at module 1').toBe('active')
      await expect(row.getByText(t('admin.m1.state.active'), { exact: true })).toBeVisible()
      await expect(row.getByText(t(api.eligibility.eligible ? 'admin.m1.eligible.yes' : 'admin.m1.eligible.no'), { exact: true })).toBeVisible()
      expect(api.warmup.count, "the stage's warm-up window is today's, at 3").toBe(3)
      expect(api.warmup.current).toBe(true)
      await expect(row).toContainText(api.warmup.effective_cap === 0 ? t('admin.m1.warmup.off') : t('admin.m1.warmup.used', { count: '3', cap: NUMBERS.format(api.warmup.effective_cap) }))
      expect(api.last_audit.green, "the stage's audit of the active node is green").toBe(true)
      await expect(row.getByText(t('admin.m1.audit.pass'), { exact: true })).toBeVisible()
      await expect(row.getByText(t('admin.m1.hold.none'), { exact: true })).toBeVisible()
      // everything it can be asked: drain, quarantine, re-audit, the cap (it has no cap of its own to remove)
      expect(await row.getByRole('button').allInnerTexts()).toEqual([t('admin.m1.nodes.action.drain'), t('admin.m1.nodes.action.quarantine'), t('admin.m1.nodes.action.reaudit'), t('admin.m1.nodes.action.cap')])
    }
    if (hasHeld()) {
      const api = await nodeApi(HELD)
      const row = nodeRow(page, HELD)
      expect(api.state, 'the node module 1 quarantined itself reads quarantined').toBe('quarantined')
      expect(api.quarantine.source, 'by module 1 itself: there is no operator hold').toBe('health')
      await expect(row.getByText(t('admin.m1.state.quarantined'), { exact: true })).toBeVisible()
      await expect(row.getByText(t('admin.m1.hold.health'), { exact: true })).toBeVisible()
      await expect(row.getByText(t('admin.m1.hold.healthNote'), { exact: true })).toBeVisible()
      expect(api.last_audit.green, "the stage's audit of this node is red").toBe(false)
      await expect(row.getByText(t('admin.m1.audit.fail'), { exact: true })).toBeVisible()
      const words = api.last_audit.failed.map((w) => maybeT(`admin.m1.check.${w}`) ?? t('admin.m1.check.other')).join(', ')
      expect(api.last_audit.failed.length, 'the red audit has its failed check').toBeGreaterThan(0)
      await expect(row).toContainText(t('admin.m1.audit.failed', { checks: words }))
      // module 1 lifts its own quarantine: Quarantine is offered (an operator may hold it too), Remove quarantine is not
      const buttons = await row.getByRole('button').allInnerTexts()
      expect(buttons, 'an operator hold can be set').toContain(t('admin.m1.nodes.action.quarantine'))
      expect(buttons, 'there is no operator hold to lift').not.toContain(t('admin.m1.nodes.action.unquarantine'))
    }
    expect(rawTextProblems(await readableText(page)), 'the page holds no raw answer and no module sentence').toEqual([])
    await shot(page, 'admin-m1-nodes')
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 2 drain
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('2  DRAIN: a reason is asked for, the chip becomes Drained, module 1 holds it with the name and the reason, its own record shows the row, the platform audits it in two phases joined to that row, and undrain puts it back', async () => {
    const { page } = win
    if (!(await needNodes(page, [ACTIVE]))) return
    restoreNode(ACTIVE)
    await openSection(page, 'nodes')
    const reason = `${MARKER} drain`
    await move(page, ACTIVE, 'drain', reason, { refusals: true })
    const row = nodeRow(page, ACTIVE)
    await expect(row.getByText(t('admin.m1.state.drained'), { exact: true })).toBeVisible()
    await expect(row.getByText(withTime(t('admin.m1.state.drainedBy', { name: ADMIN, time: '@@' })))).toBeVisible()
    await expect(row.getByText(t('admin.m1.state.drainedReason', { reason }), { exact: true })).toBeVisible()
    await expect(nodeButton(page, 'undrain', ACTIVE), 'the move offered now is the undrain').toBeVisible()
    await expect(nodeButton(page, 'drain', ACTIVE)).toHaveCount(0)
    const held = await nodeApi(ACTIVE)
    expect(held.drained, 'module 1 holds the node drained').toBe(true)
    expect(held.drained_by, "with the administrator's name").toBe(ADMIN)
    expect(held.drained_reason, 'and the reason').toBe(reason)
    expect(held.eligibility.blocked_by, 'a drained node takes no new check').toBe('drained')
    await recordShows(page, reason, 'node.drain', ACTIVE)
    await twoPhase('module.m1.node.drain', ACTIVE, reason, 'node.drain')
    await shot(page, 'admin-m1-node-drained')

    const back = `${MARKER} undrain`
    await move(page, ACTIVE, 'undrain', back, { refusals: true })
    await expect(row.getByText(t('admin.m1.state.active'), { exact: true })).toBeVisible()
    expect((await nodeApi(ACTIVE)).drained, 'module 1 holds the node undrained').toBe(false)
    await recordShows(page, back, 'node.undrain', ACTIVE)
    await twoPhase('module.m1.node.undrain', ACTIVE, back, 'node.undrain')
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 3 quarantine
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test("3  QUARANTINE: the operator hold is set and lifted; the hold on a node module 1 quarantined itself cannot be lifted; a move made behind the screen's back is answered in words and the list is read again", async () => {
    const { page } = win
    if (!(await needNodes(page, [ACTIVE]))) return
    restoreNode(ACTIVE)
    await openSection(page, 'nodes')
    const row = nodeRow(page, ACTIVE)
    const reason = `${MARKER} hold`
    await move(page, ACTIVE, 'quarantine', reason, { refusals: true })
    await expect(row.getByText(t('admin.m1.state.quarantined'), { exact: true })).toBeVisible()
    await expect(row.getByText(t('admin.m1.hold.operator'), { exact: true })).toBeVisible()
    await expect(row.getByText(withTime(t('admin.m1.hold.operatorBy', { name: ADMIN, time: '@@' })))).toBeVisible()
    await expect(row.getByText(t('admin.m1.hold.reason', { reason }), { exact: true })).toBeVisible()
    await expect(nodeButton(page, 'unquarantine', ACTIVE), 'the move offered now lifts the hold').toBeVisible()
    const held = await nodeApi(ACTIVE)
    expect(held.quarantine.source, 'module 1 holds it as an operator hold').toBe('operator')
    expect(held.quarantine.by, "with the administrator's name").toBe(ADMIN)
    expect(held.quarantine.reason, 'and the reason').toBe(reason)
    await recordShows(page, reason, 'node.quarantine', ACTIVE)
    await twoPhase('module.m1.node.quarantine', ACTIVE, reason, 'node.quarantine')

    const lift = `${MARKER} lift`
    await move(page, ACTIVE, 'unquarantine', lift)
    await expect(row.getByText(t('admin.m1.state.active'), { exact: true })).toBeVisible()
    await expect(row.getByText(t('admin.m1.hold.none'), { exact: true })).toBeVisible()
    expect((await nodeApi(ACTIVE)).quarantine.active, 'module 1 holds no quarantine').toBe(false)
    await twoPhase('module.m1.node.unquarantine', ACTIVE, lift, 'node.unquarantine')

    // a move made behind the screen's back: the node is drained through the API while the page still shows it active; the screen's Drain is answered in words and the list is read again
    await adm.postJson(`${BASE}/nodes/${ACTIVE}/drain`, { reason: `${MARKER} behind` })
    await nodeButton(page, 'drain', ACTIVE).click()
    const dialog = dialogNamed(page, t('admin.m1.nodes.dialog.drain'))
    await dialog.getByLabel(t('admin.modules.reason.label'), { exact: true }).fill(`${MARKER} too late`)
    await dialog.getByRole('button', { name: t('admin.m1.nodes.confirm.drain'), exact: true }).click()
    await expect(dialog.getByText(t('admin.m1.already.drained'), { exact: true }), 'the repeat is answered in words that say which flag').toBeVisible()
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
    await expect(nodeButton(page, 'undrain', ACTIVE), 'the list was read again: the node shows drained').toBeVisible({ timeout: 15_000 })
    await move(page, ACTIVE, 'undrain', `${MARKER} undo behind`)
    expect(rawTextProblems(await readableText(page))).toEqual([])
    // the platform audits the refused repeat as a request that changed nothing, never as done
    const refused = (await expectAudit(apiCtx, { action: 'module.m1.node.drain', admin: 'a', targetId: `m1/${ACTIVE}`, reasonContains: 'too late', after: mark0 })).sort(byId)
    expect(refused.map((r) => r.details['outcome']), 'the refused repeat is audited as a request that changed nothing, never as done').toEqual(['requested', 'unchanged'])

    if (hasHeld()) {
      // the node module 1 quarantined itself: no operator hold to lift. The API says so in a closed code (the screen offers no button for it)
      const res = await adm.post(`${BASE}/nodes/${HELD}/unquarantine`, { reason: `${MARKER} lift a hold nobody set` })
      expect(res.status(), 'the lift of a quarantine module 1 set itself is refused').toBe(409)
      const body = (await res.json()) as { error?: { code?: string; details?: { field?: string } } }
      expect(body.error?.code, 'with the code already_in_state').toBe('already_in_state')
      expect(body.error?.details?.field, 'about the source of the quarantine').toBe('quarantine_source')
      expect((await nodeApi(HELD)).quarantine.source, 'the node is as it was').toBe('health')
    }
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 4 re-audit
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('4  RE-AUDIT: module 1 has no health watcher in this stack, so the answer is a sentence that says so and nothing changed', async () => {
    const { page } = win
    if (!(await needNodes(page, [ACTIVE]))) return
    await openSection(page, 'nodes')
    const reason = `${MARKER} audit now`
    const before = await nodeApi(ACTIVE)
    await nodeButton(page, 'reaudit', ACTIVE).click()
    const dialog = dialogNamed(page, t('admin.m1.nodes.dialog.reaudit'))
    await dialog.getByLabel(t('admin.modules.reason.label'), { exact: true }).fill(reason)
    await dialog.getByRole('button', { name: t('admin.m1.nodes.confirm.reaudit'), exact: true }).click()
    // module 1 here has no node in its configuration, so no watcher: the answer is the sentence for that. (A stack whose module 1 had a watcher would show the done line instead; both are judged.)
    const noWatcher = dialog.getByText(t('admin.m1.noWatcher'), { exact: true })
    const done = page.getByText(t('admin.m1.nodes.done.reaudit', { id: ACTIVE }), { exact: true })
    await expect(noWatcher.or(done), 'the re-audit was answered in words').toBeVisible()
    const watcherless = await noWatcher.isVisible()
    if (watcherless) {
      await page.keyboard.press('Escape')
      await expect(dialog).toBeHidden()
      const after = await nodeApi(ACTIVE)
      expect(after.last_audit, 'nothing changed: the node has the same audit').toEqual(before.last_audit)
      const res = await adm.post(`${BASE}/nodes/${ACTIVE}/reaudit`, { reason: `${MARKER} second try` })
      expect(res.status(), 'the API answers the same: module 1 cannot').toBe(503)
      expect(((await res.json()) as { error?: { code?: string } }).error?.code).toBe('module_unavailable')
      const rows = (await expectAudit(apiCtx, { action: 'module.m1.node.reaudit', admin: 'a', targetId: `m1/${ACTIVE}`, reasonContains: reason, after: mark0 })).sort(byId)
      expect(rows.map((r) => r.details['outcome']), 'the audit says the request was made and failed').toEqual(['requested', 'failed'])
    } else {
      performed.add('node.reaudit')
      await twoPhase('module.m1.node.reaudit', ACTIVE, reason, 'node.reaudit')
    }
    expect(rawTextProblems(await readableText(page))).toEqual([])
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 5 the warm-up cap
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('5  WARM-UP CAP: a cap within the ceiling is set and shown; one above the ceiling is refused in words and changes nothing; the cap is removed', async () => {
    const { page } = win
    if (!(await needNodes(page, [ACTIVE]))) return
    restoreNode(ACTIVE)
    await openSection(page, 'nodes')
    const row = nodeRow(page, ACTIVE)
    const { ceiling } = (await nodeApi(ACTIVE)).warmup
    expect(ceiling, 'module 1 states its ceiling').toBeGreaterThan(1)
    const cap = Math.min(25, ceiling)
    const reason = `${MARKER} cap`

    // above the ceiling: refused in words, nothing changes
    await nodeButton(page, 'cap', ACTIVE).click()
    const dialog = dialogNamed(page, t('admin.m1.cap.title'))
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText(t('admin.m1.cap.hint', { ceiling: NUMBERS.format(ceiling) }), { exact: true }), 'the dialog says the ceiling').toBeVisible()
    const box = dialog.getByLabel(t('admin.m1.cap.label'), { exact: true })
    const why = dialog.getByLabel(t('admin.modules.reason.label'), { exact: true })
    const confirm = dialog.getByRole('button', { name: t('admin.m1.cap.confirm'), exact: true })
    const path = new RegExp(`${BASE}/nodes/${ACTIVE}/warmup-cap$`)
    // not a number: refused where it is typed, nothing sent
    const sends = log.count('PUT', path)
    await why.fill(`${MARKER} too big`)
    await confirm.click()
    await expect(dialog.getByText(t('admin.m1.cap.needNumber'), { exact: true })).toBeVisible()
    await box.fill('0')
    await confirm.click()
    await expect(dialog.getByText(t('admin.m1.cap.needNumber'), { exact: true }), 'zero is not a cap').toBeVisible()
    expect(log.count('PUT', path), 'nothing was sent for a number that is not a cap').toBe(sends)
    await box.fill(String(ceiling + 1))
    await confirm.click()
    await expect(dialog.getByText(t('admin.m1.cap.outOfRange', { ceiling: NUMBERS.format(ceiling) }), { exact: true }), 'a cap above the ceiling is refused in words, naming the ceiling').toBeVisible()
    expect((await nodeApi(ACTIVE)).warmup.cap_override, 'module 1 did not take it').toBeNull()

    // within the ceiling
    await box.fill(String(cap))
    await why.fill(reason)
    await confirm.click()
    await expect(dialog).toBeHidden()
    await expect(page.getByText(t('admin.m1.cap.done', { id: ACTIVE, cap: NUMBERS.format(cap) }), { exact: true })).toBeVisible()
    await expect(row.getByText(t('admin.m1.warmup.own', { cap: NUMBERS.format(cap) }), { exact: true })).toBeVisible()
    performed.add('node.warmup_cap.set')
    const set = await nodeApi(ACTIVE)
    expect(set.warmup.cap_override, "module 1 holds the node's own cap").toBe(cap)
    expect(set.warmup.effective_cap, 'it is the cap that applies').toBe(cap)
    await recordShows(page, reason, 'node.warmup_cap.set', ACTIVE)
    const rows = await twoPhase('module.m1.node.warmup_cap.set', ACTIVE, reason, 'node.warmup_cap.set')
    expect(rows.request.details['cap'], 'the platform audited the cap').toBe(cap)

    // remove it
    const clear = `${MARKER} cap off`
    await nodeButton(page, 'capClear', ACTIVE).click()
    const clearing = dialogNamed(page, t('admin.m1.capClear.title'))
    await clearing.getByLabel(t('admin.modules.reason.label'), { exact: true }).fill(clear)
    await clearing.getByRole('button', { name: t('admin.m1.capClear.confirm'), exact: true }).click()
    await expect(clearing).toBeHidden()
    await expect(page.getByText(t('admin.m1.capClear.done', { id: ACTIVE }), { exact: true })).toBeVisible()
    performed.add('node.warmup_cap.clear')
    expect((await nodeApi(ACTIVE)).warmup.cap_override, 'module 1 holds no cap of its own again').toBeNull()
    await expect(nodeButton(page, 'capClear', ACTIVE), 'there is no cap to remove now').toHaveCount(0)
    await twoPhase('module.m1.node.warmup_cap.clear', ACTIVE, clear, 'node.warmup_cap.clear')
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 6 the settings
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  async function openDials(page: Page): Promise<void> {
    await openSection(page, 'dials')
    await page.getByLabel(t('admin.modules.dials.module.label'), { exact: true }).selectOption('m1')
    await settledModules(page)
    await expect(page.getByRole('heading', { level: 3, name: t('admin.m1.dials.title'), exact: true })).toBeVisible()
    await expect(dialRow(page, 'queue_drain_batch_size')).toBeVisible()
  }

  test('6  SETTINGS: the reloadable settings have Edit and the restart-only ones none (with their reason), a secret is never shown; a setting is changed with a reason, read back as an override, refused when it is not a value, and cleared', async () => {
    const { page } = win
    await openDials(page)
    const dials = await dialsApi()
    const reloadable = dials.filter((d) => d.reloadable)
    const restartOnly = dials.filter((d) => !d.reloadable)
    expect(reloadable.length, 'module 1 lists the settings it can change while it runs').toBeGreaterThanOrEqual(20)
    expect(restartOnly.length, 'and the ones that need a restart').toBeGreaterThan(0)
    await expect(page.getByTestId(/^admin-m1-dial-/), 'one row for each setting').toHaveCount(dials.length)
    for (const d of reloadable) await expect(dialRow(page, d.key).getByRole('button', { name: t('admin.m1.dials.edit.for', { key: d.key }), exact: true }), `${d.key} can be edited`).toBeVisible()
    for (const d of restartOnly) {
      const r = dialRow(page, d.key)
      expect(await r.getByRole('button').count(), `${d.key} needs a restart: no control at all`).toBe(0)
      await expect(r.getByText(t('admin.m1.dials.restartOnly'), { exact: true })).toBeVisible()
      if (d.restart_reason !== null && d.restart_reason !== '') await expect(r, `${d.key} gives module 1's reason`).toContainText(d.restart_reason)
    }
    // a secret is never shown: the platform sends [set] or [unset], the screen shows that and nothing else of the value
    for (const d of dials.filter((x) => x.hidden)) {
      expect(['[set]', '[unset]'], `${d.key} arrives as a word, never as its value`).toContain(d.value)
      await expect(dialRow(page, d.key).getByText(String(d.value), { exact: true })).toBeVisible()
      expect(await dialRow(page, d.key).getByRole('button').count(), `${d.key} has no control`).toBe(0)
    }
    expect(rawTextProblems(await readableText(page, ['table'])), "the page holds no raw answer outside the table of module 1's own words").toEqual([])
    await shot(page, 'admin-m1-settings')

    // a restart-only setting is refused by the platform too, with its own code
    const only = restartOnly.find((d) => !d.hidden)
    if (only !== undefined) {
      const res = await adm.put(`${BASE}/config/${only.key}`, { value: only.value, reason: `${MARKER} restart-only probe` })
      expect(res.status(), 'a setting that needs a restart is refused').toBe(422)
      expect(((await res.json()) as { error?: { code?: string } }).error?.code).toBe('restart_required')
      expect((await dialApi(only.key)).value, 'and unchanged').toEqual(only.value)
    }

    // a change: queue_drain_batch_size (a reloadable integer module 1 reads at every drain tick)
    const key = 'queue_drain_batch_size'
    const start = await dialApi(key)
    expect(start.reloadable && start.value_type === 'integer' && start.override === null, `${key} starts reloadable, an integer, with no override`).toBe(true)
    undo.push({
      what: `the setting ${key}`,
      run: async () => {
        if ((await dialApi(key)).override !== null) await adm.postJson(`${BASE}/config/${key}/clear`, { reason: 'e2e cleanup: clear the override' })
      },
    })
    const next = Number(start.value) + 1
    const reason = `${MARKER} dial`
    const row = dialRow(page, key)
    // refused: a word that is no number (nothing sent), then a number module 1 does not accept
    await row.getByRole('button', { name: t('admin.m1.dials.edit.for', { key }), exact: true }).click()
    const dialog = dialogNamed(page, t('admin.m1.dials.dialog.title', { key }))
    const field = dialog.getByLabel(t('admin.m1.dials.editor.label'), { exact: true })
    const why = dialog.getByLabel(t('admin.modules.reason.label'), { exact: true })
    const save = dialog.getByRole('button', { name: t('admin.m1.dials.save'), exact: true })
    await expect(dialog.getByText(t('admin.m1.dials.dialog.current', { value: String(start.value) }), { exact: true }), 'the dialog shows the value now').toBeVisible()
    await why.fill(`${MARKER} bad value`)
    const putPath = new RegExp(`${BASE}/config/${key}$`)
    const sends = log.count('PUT', putPath)
    await field.fill('')
    await save.click()
    await expect(dialog.getByText(t('admin.m1.dials.editor.needInteger'), { exact: true })).toBeVisible()
    expect(log.count('PUT', putPath), 'nothing was sent for a value that is no number').toBe(sends)
    await field.fill('0')
    await save.click()
    await expect(dialog.getByText(t('error.validation_failed.out_of_range'), { exact: true }).or(dialog.getByText(t('error.validation_failed.malformed'), { exact: true })), 'a value module 1 refuses is answered in words').toBeVisible()
    expect((await dialApi(key)).value, 'module 1 did not take it').toEqual(start.value)
    // accepted
    await field.fill(String(next))
    await why.fill(reason)
    await save.click()
    await expect(dialog).toBeHidden()
    performed.add('config.set')
    await expect(page.getByText(t('admin.m1.dials.done.set', { key, value: String(next) }), { exact: true })).toBeVisible()
    await expect(row.getByText(t('admin.m1.dials.source.override'), { exact: true }), 'the row shows the override').toBeVisible()
    await expect(row.getByText(withTime(t('admin.m1.dials.override.by', { name: ADMIN, time: '@@' })))).toBeVisible()
    await expect(row.getByText(t('admin.m1.dials.override.reason', { reason }), { exact: true })).toBeVisible()
    const changed = await dialApi(key)
    expect(changed.value, 'module 1 reports the value in force').toBe(next)
    expect(changed.source, 'its source is the override').toBe('override')
    expect(changed.override?.set_by, "set by the administrator's name").toBe(ADMIN)
    expect(changed.override?.reason, 'with the reason').toBe(reason)
    const set = await twoPhase('module.m1.config.update', key, reason, 'config.set')
    expect(set.done.details['verified'], 'the platform read the value back before it said done').toBe(true)

    // cleared
    const clear = `${MARKER} dial clear`
    await row.getByRole('button', { name: t('admin.m1.dials.clear.for', { key }), exact: true }).click()
    const clearing = dialogNamed(page, t('admin.m1.dials.clearDialog.title', { key }))
    await clearing.getByLabel(t('admin.modules.reason.label'), { exact: true }).fill(clear)
    await clearing.getByRole('button', { name: t('admin.m1.dials.clearDialog.confirm'), exact: true }).click()
    await expect(clearing).toBeHidden()
    performed.add('config.clear')
    await expect(page.getByText(t('admin.m1.dials.done.clear', { key, value: String(start.value) }), { exact: true })).toBeVisible()
    await expect(row.getByText(t('admin.m1.dials.source.env'), { exact: true })).toBeVisible()
    await expect(row.getByRole('button', { name: t('admin.m1.dials.clear.for', { key }), exact: true })).toHaveCount(0)
    const back = await dialApi(key)
    expect(back.value, "module 1's own value is back").toEqual(start.value)
    expect(back.source).toBe('env')
    expect(back.override).toBeNull()
    await twoPhase('module.m1.config.clear', key, clear, 'config.clear')
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 7 the audit
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test("7  AUDIT: every action of the console is a row of the platform's audit log under the administrator, in two phases, and module 1's own record lists them too", async () => {
    const { page } = win
    const actions = [...performed].sort()
    expect(actions.length, 'the file performed actions to audit').toBeGreaterThan(0)
    if (!hasActive()) expect(actions, 'with no node seeded only the settings were changed').toEqual(['config.clear', 'config.set'])
    const rows = (await auditRows(apiCtx, {})).filter((r) => r.action.startsWith('module.m1.') && r.reason.includes(MARKER))
    const seen = new Set(rows.map((r) => r.action.replace(/^module\.m1\./, '')))
    for (const a of actions) {
      const platform = a === 'config.set' ? 'config.update' : a
      expect(seen.has(platform), `the platform's audit log has a row of module.m1.${platform}`).toBe(true)
    }
    for (const r of rows) {
      expect(r.admin.display_name, `${r.action}: the row names the administrator`).toBe(ADMIN)
      expect(r.target_id.startsWith('m1/'), `${r.action}: the target is module 1's`).toBe(true)
      expect(detailsHoldNoAddress(r), `${r.action}: no address in the details`).toBe(true)
    }
    // module 1's own record: every id the platform's second rows name is in it
    const own = await adm.getJson<M1AuditPage>(`${BASE}/audit`, { limit: 200 })
    const ownIds = new Set(own.items.map((e) => e.id))
    const named = rows.map((r) => r.details['operation_id']).filter((v): v is string => typeof v === 'string')
    expect(named.length, "the platform's second rows name module 1's rows").toBeGreaterThan(0)
    for (const id of named) expect(ownIds.has(id), 'module 1 has the row the platform names').toBe(true)
    // on the page, the record lists the changes, newest first
    await openSection(page, 'nodes')
    await expect(page.getByRole('heading', { level: 3, name: t('admin.m1.record.title'), exact: true })).toBeVisible()
    await expect(page.getByTestId(/^admin-m1-record-/).first(), "module 1's own record shows rows").toBeVisible()
    await expect(page.getByTestId(/^admin-m1-record-/).filter({ hasText: MARKER }).first()).toBeVisible()
  })

  // ---------------------------------------------------------------------------------------------------------------------------------------------------
  // 8 accessibility
  // ---------------------------------------------------------------------------------------------------------------------------------------------------

  test('8  ACCESSIBLE: axe finds no violation in the nodes section, the settings section, or an open dialog, in the light theme and in the dark one', async () => {
    const { page } = win
    const editDial = dialRow(page, 'queue_drain_batch_size').getByRole('button', { name: t('admin.m1.dials.edit.for', { key: 'queue_drain_batch_size' }), exact: true })
    const editorTitle = t('admin.m1.dials.dialog.title', { key: 'queue_drain_batch_size' })
    const drainTitle = t('admin.m1.nodes.dialog.drain')

    /** The nodes section, a node's dialog, the settings section and the dial editor in the theme the page is in. A dialog is closed before the theme button (behind it) is used. */
    async function tour(): Promise<void> {
      await openSection(page, 'nodes')
      await expect(h1(page, t('admin.modules.title'))).toBeVisible()
      await expect(nodeRow(page, ACTIVE).or(page.getByText(t('admin.m1.nodes.empty.title'), { exact: true })), 'the nodes section has loaded').toBeVisible()
      await expectNoA11yViolations(page)
      if (hasActive()) {
        await nodeButton(page, 'drain', ACTIVE).click()
        await expect(dialogNamed(page, drainTitle)).toBeVisible()
        await expectNoA11yViolations(page)
        await page.keyboard.press('Escape')
        await expect(dialogNamed(page, drainTitle)).toBeHidden()
      }
      await openDials(page)
      await expectNoA11yViolations(page)
      await editDial.click()
      await expect(dialogNamed(page, editorTitle)).toBeVisible()
      await expectNoA11yViolations(page)
      await page.keyboard.press('Escape')
      await expect(dialogNamed(page, editorTitle)).toBeHidden()
    }

    // chooseTheme returns once the colour transitions of the buttons are over: an axe run in the middle of one measures a colour between the two themes
    await chooseTheme(page, 'light')
    await tour()
    await chooseTheme(page, 'dark')
    await tour()
    await chooseTheme(page, 'light')
  })
})
