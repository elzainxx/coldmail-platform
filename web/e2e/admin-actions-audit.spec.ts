// Every admin action leaves its audit row, under the administrator who acted (Phase 7, chunk C13; the exit "every admin action appears in the audit log under the named admin", decision 10 of
// Docs/phase-7-spec.md, and Docs/admin-api.md). The administrator `a` drives the ADMIN API directly (a Bearer token from POST /session/mfa/verify; no screen), each action ONCE against a throw-away target, and
// right after it the log is read as administrator `b` (support/audit.ts signs in as `b`): a row that names `a` proves the row names the one who ACTED, not the one who reads. The row is judged by what the
// action wrote: the action's name, the administrator's id and display name, the kind of row (`action` or `content_view`), the target user, the target, the reason, and details that hold no address.
//
// THE TARGETS (all made here, none shared with another spec):
//   * a user invited from the console (`e2e-adm-<run>@example.test`): the target of invite, disable, enable, grant, adjustment, module 3 enable and disable, and the one the read-only view is of. It signs in
//     (the invite mail is read from GoTrue's mail sink, the link opened without a browser, a password set) so that its own token can show that an action TOOK EFFECT (switched off: its token is refused; granted:
//     its balance moved)
//   * a send job of user b at module 2 (the stage's sender), slowed by the sink so that it stays in flight: the target of the three content views and of pause, resume and cancel. The sink's mode and the job are put
//     back in afterAll whatever happens
//   * module 2's account and pool of user c (the stage made them; no spec sends from c): quarantined, paused, disabled and switched off, each undone in a finally, and one dial of module 2
//   * the cost of `m2_bounced`, changed and changed BACK in one test (`m1_vendor` is never touched, and a control proves it cannot be set to 1)
//
// WHY THE FILE IS NOT ONE SERIAL BLOCK. The actions of the first group each need what the one before left (a user switched off before it is switched on), so that group and the job group are `describe.serial`
// (a failure in one skips the rest of THAT group only, and says so); the module operations, the unit cost, the export, the refusals and the closing check are independent tests that undo what they do.
//
// Every refused call is paired with the proof that it wrote NO row (the log is read before and after) and changed nothing. No assertion message holds an address, a token or a body; a failure names the action
// and the counts.
import { randomBytes } from 'node:crypto'
import { expect, test, type APIRequestContext, type APIResponse } from '@playwright/test'
import { admin, adminApi, adminToken, errorCode, login, type AdminApi, type Query } from './support/admin.ts'
import { AUDIT_ACTIONS, AUDIT_ACTION_DRIVEN_BY, entryTypeOf, NOBODY } from './support/admin-contract.ts'
import { rowsAfter, rowsAfterExceptExpiry } from './support/admin-flows.ts'
import { auditMark, auditMatches, auditRows, detailsHoldNoAddress, expectAudit, type AuditEntry, type AuditExpectation } from './support/audit.ts'
import { createSendDraft, endJob, getBalances, getJob, startJob, waitForStatus } from './support/cross-api.ts'
import { recipients } from './support/data.ts'
import { draftVerification } from './support/flows-api.ts'
import { parseCsv, runId } from './support/flows-data.ts'
import { actionLink, linkOf, mailCount, waitForMail } from './support/mail.ts'
import { appUrl } from './support/env.ts'
import { sinkMode } from './support/sink.ts'
import { acceptInvite, bearer, passwordSignIn, ready, setPassword, user, type Session } from './support/users.ts'

const RUN = runId()

/** A reason of 3 to 500 characters that says what the test is doing and which run it is. */
const why = (what: string): string => `e2e ${what} (${RUN})`

const ownerName = (): string => admin('a').display_name

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// reading the log
// ---------------------------------------------------------------------------------------------------------------------------------------------------

const idOf = (e: Pick<AuditEntry, 'id'>): bigint => BigInt(String(e.id))
const oldestFirst = (rows: readonly AuditEntry[]): AuditEntry[] => [...rows].sort((x, y) => (idOf(x) < idOf(y) ? -1 : idOf(x) > idOf(y) ? 1 : 0))

/** What every row of this file must be: written by `a` (named), of the kind its action writes, with details that hold no address and a reason. */
function expectNamedRow(row: AuditEntry, action: string): void {
  const a = admin('a')
  expect(row.action, 'the row is of the action asked for').toBe(action)
  expect(row.admin.id, `the '${action}' row names the administrator who acted`).toBe(a.id)
  expect(row.admin.display_name, `the '${action}' row carries that administrator's display name`).toBe(a.display_name)
  expect(row.admin.display_name !== admin('b').display_name, `the '${action}' row does not name the administrator who READS the log`).toBe(true)
  expect(row.entry_type, `the '${action}' row's kind`).toBe(entryTypeOf(action))
  expect(detailsHoldNoAddress(row), `the '${action}' row's details hold no address`).toBe(true)
  expect(typeof row.reason === 'string' && row.reason.trim().length >= 3, `the '${action}' row has a reason`).toBe(true)
  expect(Number.isNaN(Date.parse(row.created_at)), `the '${action}' row has a time`).toBe(false)
}

/** Exactly one row of the action after the mark, judged by `expectNamedRow` and by the expectation; returned for the caller's own checks. */
async function oneRow(request: APIRequestContext, want: AuditExpectation): Promise<AuditEntry> {
  const rows = await expectAudit(request, { admin: 'a', entryType: entryTypeOf(want.action), ...want })
  expect(rows, `exactly one '${want.action}' row after the mark`).toHaveLength(1)
  const row = rows[0] as AuditEntry
  expectNamedRow(row, want.action)
  return row
}

/** Nothing was written after the mark (but for a window another spec left to run out, which the platform closes on its own clock). */
async function expectNoRowsSince(request: APIRequestContext, mark: bigint, what: string): Promise<void> {
  expect((await rowsAfterExceptExpiry(request, mark)).map((r) => r.action), `${what} wrote no audit row`).toEqual([])
}

interface Envelope {
  code?: string
  details: Record<string, unknown>
}

async function envelopeOf(res: APIResponse): Promise<Envelope> {
  try {
    const e = ((await res.json()) as { error?: { code?: string; details?: Record<string, unknown> } }).error
    return { ...(e?.code === undefined ? {} : { code: e.code }), details: e?.details ?? {} }
  } catch {
    return { details: {} }
  }
}

/** The answer is the refusal asked for: status, the platform's code and, when given, the closed word in `details` (`why` of a validation, `reason` of a conflict). */
async function expectRefused(res: APIResponse, status: number, code: string, what: string, word?: string): Promise<void> {
  const env = await envelopeOf(res)
  expect(res.status(), `${what}: the status`).toBe(status)
  expect(env.code, `${what}: the code`).toBe(code)
  if (word !== undefined) expect(env.details['why'] === word || env.details['reason'] === word, `${what}: the closed word is ${word}`).toBe(true)
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the throw-away user, invited once for the whole file
// ---------------------------------------------------------------------------------------------------------------------------------------------------

interface Invited {
  id: string
  email: string
  password: string
  reason: string
  /** the log's newest row before the invitation */
  mark: bigint
  /** the messages the address had before it (GoTrue's mail sink) */
  mailBefore: number
}

let invited: Promise<Invited> | undefined

/** THE invitation (the `user.invite` action, driven once): the first test that needs the throw-away user makes it, and the others read the same one. A failure is remembered: the tests that need the user fail with it. */
function inviteOnce(request: APIRequestContext): Promise<Invited> {
  invited ??= (async () => {
    const email = `e2e-adm-${RUN}@example.test`
    const a = await adminApi(request, 'a')
    const reason = why('invites a throw-away user')
    const mailBefore = await mailCount(request, email)
    const mark = await auditMark(request)
    const body = await a.postJson<{ user: { id: string; email: string; is_active: boolean } }>('/v1/admin/users', { email, reason }, 201)
    expect(body.user.email, 'the invited user is the address asked for').toBe(email)
    return { id: body.user.id, email, password: `Pw-${randomBytes(12).toString('hex')}`, reason, mark, mailBefore }
  })()
  return invited
}

let invitedSession: Promise<Session> | undefined

/** The invited person's own session: the mail's link is opened WITHOUT a browser, the password is set at the platform's /session/set-password, and the password signs in. */
function sessionOfInvited(request: APIRequestContext): Promise<Session> {
  invitedSession ??= (async () => {
    const t = await inviteOnce(request)
    const link = await actionLink(request, t.email, 'invite', { after: t.mailBefore })
    const tokens = await acceptInvite(request, { tag: 'throw-away', invite_link: link })
    await setPassword(request, tokens, t.password)
    const s = await passwordSignIn(request, { email: t.email, password: t.password })
    if (s === null) throw new Error('the invited user cannot sign in with the password it just set')
    return s
  })()
  return invitedSession
}

interface LedgerEntry {
  id: number
  module: string
  kind: string
  available_delta: number
  reserved_delta: number
  acting_admin: { id: string; display_name: string } | null
  reason: string
}

interface CreditAnswer {
  entry: LedgerEntry
  balance: { available: number; reserved: number }
}

interface M3Answer {
  m3: { enabled: boolean; until: string | null; wanted: string; observed: string; converged: boolean }
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// users, credits, module 3
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe.serial('the administrator acts on a throw-away user: invitation, switching off and on, credits, an adjustment and module 3', () => {
  test.describe.configure({ timeout: 150_000 })

  test('user.invite: the mail is sent, the row names the administrator, a refused invitation writes nothing, and the invited person can sign in', async ({ request }) => {
    const a = await adminApi(request, 'a')
    const before = await auditMark(request)

    await test.step('refused invitations: no reason, and an address that is none; nothing is written', async () => {
      const noReason = await a.post('/v1/admin/users', { email: `e2e-adm-noreason-${RUN}@example.test` })
      await expectRefused(noReason, 400, 'reason_required', 'an invitation with no reason')
      const badAddress = await a.post('/v1/admin/users', { email: 'not an address', reason: why('invites nobody') })
      await expectRefused(badAddress, 400, 'validation_failed', 'an invitation of an address that is none')
      await expectNoRowsSince(request, before, 'a refused invitation')
    })

    const t = await inviteOnce(request)

    await test.step('the row: user.invite, by the named administrator, about the new user', async () => {
      const row = await oneRow(request, { action: 'user.invite', targetUser: t.id, after: t.mark, reasonContains: t.reason })
      expect(row.reason, 'the reason is the administrator\'s own').toBe(t.reason)
      expect(row.target_type, 'the target is a user').toBe('user')
      expect(row.target_id, 'the target is the new user').toBe(t.id)
      expect(row.target_user?.email, 'the row names the invited user as the target user').toBe(t.email)
    })

    await test.step('the invitation was really sent: GoTrue mailed the invited address a link to its own /verify', async () => {
      const mail = await waitForMail(request, t.email, { after: t.mailBefore })
      expect(mail.to, 'the mail is addressed to the invited person').toContain(t.email)
      expect(linkOf(mail.html !== '' ? mail.html : mail.text, 'invite').length > 0, 'the mail holds an invite link').toBe(true)
      // the refused invitations of the first step sent nothing (their mail would have been sent before this one: the sink is read after this one arrived)
      expect(await mailCount(request, `e2e-adm-noreason-${RUN}@example.test`), 'the invitation with no reason sent no mail').toBe(0)
    })

    await test.step('inviting the same address again is refused (409 already_exists) and writes no second row', async () => {
      const again = await a.post('/v1/admin/users', { email: t.email, reason: why('invites the same address twice') })
      await expectRefused(again, 409, 'already_exists', 'a second invitation of the same address')
      const rows = await rowsAfter(request, t.mark, { action: 'user.invite' })
      expect(rows, 'still exactly one user.invite row for the address').toHaveLength(1)
    })

    await test.step('the invited person sets a password and signs in at once (the platform user row was made in the same call)', async () => {
      const s = await sessionOfInvited(request)
      const me = await request.get('/v1/me', { headers: bearer(s) })
      expect(me.status(), 'GET /v1/me as the invited user').toBe(200)
      const body = (await me.json()) as { email?: string; is_admin?: boolean }
      expect(body.email, 'the invited user is who the mail went to').toBe(t.email)
      expect(body.is_admin, 'the invited user is no administrator').toBe(false)
    })
  })

  test('user.disable and user.enable: each leaves its row, takes effect at once, and a repeat is refused with no row', async ({ request }) => {
    const t = await inviteOnce(request)
    const s = await sessionOfInvited(request)
    const a = await adminApi(request, 'a')
    const me = async (): Promise<number> => (await request.get('/v1/me', { headers: bearer(s) })).status()
    expect(await me(), 'CONTROL: before anything, the invited user\'s own token is accepted').toBe(200)

    const mark = await auditMark(request)
    await test.step('refused: no reason, and an administrator switching themselves off (409); nothing is written and nobody is switched off', async () => {
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/disable`, {}), 400, 'reason_required', 'a switch-off with no reason')
      await expectRefused(await a.post(`/v1/admin/users/${admin('a').id}/disable`, { reason: why('tries to lock itself out') }), 409, 'conflict', 'an administrator switching themselves off')
      await expectNoRowsSince(request, mark, 'a refused switch-off')
      expect(await me(), 'the user is still active').toBe(200)
    })

    const reasonOff = why('switches the throw-away user off')
    await test.step('user.disable: the user is inactive, its own token is refused at once, and the row says so', async () => {
      const off = await a.postJson<{ user: { id: string; is_active: boolean } }>(`/v1/admin/users/${t.id}/disable`, { reason: reasonOff })
      expect(off.user.is_active, 'the answer shows the user switched off').toBe(false)
      const row = await oneRow(request, { action: 'user.disable', targetUser: t.id, after: mark, reasonContains: reasonOff })
      expect(row.reason).toBe(reasonOff)
      expect(row.target_id, 'the target is the user').toBe(t.id)
      expect(row.details['is_active'], 'the details say what the user became').toBe(false)
      expect(await me(), 'the effect is at once: the user\'s own token is now refused (every request re-reads the flag)').toBe(401)
      const detail = await a.getJson<{ user: { is_active: boolean } }>(`/v1/admin/users/${t.id}`)
      expect(detail.user.is_active, 'the console shows the user inactive').toBe(false)
    })

    await test.step('a second switch-off is a 409 conflict and writes no second row', async () => {
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/disable`, { reason: why('switches the user off again') }), 409, 'conflict', 'a second switch-off')
      expect(await rowsAfter(request, mark, { action: 'user.disable' }), 'still exactly one user.disable row').toHaveLength(1)
    })

    const mark2 = await auditMark(request)
    const reasonOn = why('switches the throw-away user back on')
    await test.step('user.enable: the user is active again, its token works, and the row says so', async () => {
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/enable`, {}), 400, 'reason_required', 'a switch-on with no reason')
      const on = await a.postJson<{ user: { id: string; is_active: boolean } }>(`/v1/admin/users/${t.id}/enable`, { reason: reasonOn })
      expect(on.user.is_active, 'the answer shows the user switched on').toBe(true)
      const row = await oneRow(request, { action: 'user.enable', targetUser: t.id, after: mark2, reasonContains: reasonOn })
      expect(row.reason).toBe(reasonOn)
      expect(row.details['is_active'], 'the details say what the user became').toBe(true)
      expect(await me(), 'the user\'s own token works again').toBe(200)
    })

    await test.step('a second switch-on is a 409 conflict and writes no second row', async () => {
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/enable`, { reason: why('switches the user on again') }), 409, 'conflict', 'a second switch-on')
      expect(await rowsAfter(request, mark2, { action: 'user.enable' }), 'still exactly one user.enable row').toHaveLength(1)
    })
  })

  test('credits.grant: the row, the ledger entry and the user\'s own balance agree, a repeat of the key is no second grant, and a refused grant writes nothing', async ({ request }) => {
    const t = await inviteOnce(request)
    const s = await sessionOfInvited(request)
    const a = await adminApi(request, 'a')
    const mark = await auditMark(request)
    const reason = why('grants credits to the throw-away user')
    const key = `e2e-${RUN}-grant`

    await test.step('refused: no reason, a module that holds no credits, an amount of nothing; nothing is written', async () => {
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/credits/grant`, { module: 'm2', amount: 50 }), 400, 'reason_required', 'a grant with no reason')
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/credits/grant`, { module: 'm3', amount: 50, reason }), 400, 'validation_failed', 'a grant at module 3', 'not_metered')
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/credits/grant`, { module: 'm2', amount: 0, reason }), 400, 'validation_failed', 'a grant of nothing', 'out_of_range')
      await expectNoRowsSince(request, mark, 'a refused grant')
    })

    const granted = await a.postJson<CreditAnswer>(`/v1/admin/users/${t.id}/credits/grant`, { module: 'm2', amount: 50, reason, idempotency_key: key })
    await test.step('the answer: a grant of 50 at module 2, named for the administrator, and the balance is 50', async () => {
      expect(granted.entry.kind, 'the ledger entry is a grant').toBe('grant')
      expect(granted.entry.module, 'at module 2').toBe('m2')
      expect(granted.entry.available_delta, 'of 50 credits').toBe(50)
      expect(granted.entry.reserved_delta, 'nothing reserved').toBe(0)
      expect(granted.entry.acting_admin?.display_name, 'the entry names the administrator').toBe(ownerName())
      expect(granted.balance.available, 'the throw-away user had nothing: now 50').toBe(50)
    })

    await test.step('the row: credits.grant, about the ledger entry, the user and the amount', async () => {
      const row = await oneRow(request, { action: 'credits.grant', targetUser: t.id, after: mark, reasonContains: reason })
      expect(row.reason).toBe(reason)
      expect(row.target_type, 'the target is the ledger entry').toBe('ledger')
      expect(row.target_id, 'the target is THIS ledger entry').toBe(String(granted.entry.id))
      expect(row.details['credits_added'], 'the details hold the amount').toBe(50)
      expect(row.details['module_id'], 'and the module').toBe('m2')
    })

    await test.step('the ledger and the user\'s own balance show it', async () => {
      const ledger = await a.getJson<{ entries: LedgerEntry[] }>(`/v1/admin/users/${t.id}/ledger`, { module: 'm2' })
      const entry = ledger.entries.find((e) => e.id === granted.entry.id)
      expect(entry?.kind, 'the ledger lists the grant').toBe('grant')
      expect(entry?.acting_admin?.id, 'under the administrator who made it').toBe(admin('a').id)
      expect((await getBalances(request, s)).modules.m2.available, 'the user\'s own balance (the API they use) says 50').toBe(50)
    })

    await test.step('the same key and the same request again is the first grant (no second entry, no second row); the same key for another amount is a 409', async () => {
      const replay = await a.postJson<CreditAnswer>(`/v1/admin/users/${t.id}/credits/grant`, { module: 'm2', amount: 50, reason, idempotency_key: key })
      expect(replay.entry.id, 'the replay returns the first entry').toBe(granted.entry.id)
      expect(replay.balance.available, 'and the balance did not move').toBe(50)
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/credits/grant`, { module: 'm2', amount: 51, reason, idempotency_key: key }), 409, 'conflict', 'the key for another amount', 'idempotency_key_reused')
      expect(await rowsAfter(request, mark, { action: 'credits.grant' }), 'still exactly one credits.grant row').toHaveLength(1)
    })
  })

  test('ledger.adjustment: the database writes the row, by the named administrator, and the API writes no second one; an adjustment of more than the user has is refused with no row', async ({ request }) => {
    const t = await inviteOnce(request)
    const s = await sessionOfInvited(request)
    const a = await adminApi(request, 'a')
    const mark = await auditMark(request)
    const reason = why('removes credits from the throw-away user')
    expect((await getBalances(request, s)).modules.m2.available, 'the grant of the test before is what there is to remove').toBe(50)

    const adjusted = await a.postJson<CreditAnswer>(`/v1/admin/users/${t.id}/credits/adjust`, { module: 'm2', amount: 20, reason })
    await test.step('the answer: 20 credits removed, the balance is 30', async () => {
      expect(adjusted.entry.kind, 'the ledger entry is an adjustment').toBe('adjustment')
      expect(adjusted.entry.available_delta, 'which removes 20').toBe(-20)
      expect(adjusted.balance.available, '50 - 20').toBe(30)
      expect((await getBalances(request, s)).modules.m2.available, 'the user\'s own balance says 30').toBe(30)
    })

    await test.step('the row is ledger.adjustment (written by the database trigger), and it is the only row this call wrote', async () => {
      const row = await oneRow(request, { action: 'ledger.adjustment', targetUser: t.id, after: mark, reasonContains: reason })
      expect(row.reason).toBe(reason)
      expect(row.target_type, 'the target is the ledger entry').toBe('ledger')
      expect(row.target_id, 'THIS ledger entry').toBe(String(adjusted.entry.id))
      expect(row.details['credits_removed'], 'the details hold what was removed').toBe(20)
      expect(row.details['module_id']).toBe('m2')
      expect((await rowsAfterExceptExpiry(request, mark)).map((r) => r.action), 'the API wrote no row of its own for an adjustment').toEqual(['ledger.adjustment'])
    })

    await test.step('an adjustment of more than the user has is a 409 insufficient_credits, writes no row and moves nothing', async () => {
      const mark2 = await auditMark(request)
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/credits/adjust`, { module: 'm2', amount: 1000, reason }), 409, 'conflict', 'an adjustment of more than the balance', 'insufficient_credits')
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/credits/adjust`, { module: 'm2', amount: 5 }), 400, 'reason_required', 'an adjustment with no reason')
      await expectNoRowsSince(request, mark2, 'a refused adjustment')
      expect((await getBalances(request, s)).modules.m2.available, 'the balance is still 30').toBe(30)
    })
  })

  test('m3.enable and m3.disable: each leaves its row and moves the entitlement, a refused call writes nothing, and a repeat of the disable is refused', async ({ request }) => {
    const t = await inviteOnce(request)
    const a = await adminApi(request, 'a')
    const mark = await auditMark(request)
    const reasonOn = why('entitles the throw-away user to module 3')
    const until = new Date(Date.now() + 2 * 86_400_000).toISOString()

    await test.step('refused: no reason, and an end date in the past; nothing is written', async () => {
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/m3/enable`, { until }), 400, 'reason_required', 'an entitlement with no reason')
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/m3/enable`, { until: '2020-01-01T00:00:00Z', reason: reasonOn }), 400, 'validation_failed', 'an end date in the past', 'not_in_the_future')
      await expectNoRowsSince(request, mark, 'a refused entitlement')
    })

    await test.step('m3.enable: entitled until the date given, wanted active, and the row', async () => {
      const on = await a.postJson<M3Answer>(`/v1/admin/users/${t.id}/m3/enable`, { until, reason: reasonOn })
      expect(on.m3.enabled, 'the entitlement is in force').toBe(true)
      expect(on.m3.wanted, 'the platform wants module 3 active for the user').toBe('active')
      expect(typeof on.m3.until, 'with the end date asked for').toBe('string')
      const row = await oneRow(request, { action: 'm3.enable', targetUser: t.id, after: mark, reasonContains: reasonOn })
      expect(row.reason).toBe(reasonOn)
      expect(row.target_type).toBe('user')
      expect(row.target_id, 'the target is the user').toBe(t.id)
      expect(typeof row.details['ledger_id'], 'the details point at the ledger row that carries the entitlement').toBe('number')
      expect(typeof row.details['until'], 'and the end date').toBe('string')
      const detail = await a.getJson<{ m3: { enabled: boolean } }>(`/v1/admin/users/${t.id}`)
      expect(detail.m3.enabled, 'the console shows it').toBe(true)
    })

    const mark2 = await auditMark(request)
    const reasonOff = why('takes module 3 away from the throw-away user')
    await test.step('m3.disable: not entitled, wanted suspended, and the row', async () => {
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/m3/disable`, {}), 400, 'reason_required', 'a withdrawal with no reason')
      const off = await a.postJson<M3Answer>(`/v1/admin/users/${t.id}/m3/disable`, { reason: reasonOff })
      expect(off.m3.enabled, 'the entitlement is withdrawn').toBe(false)
      expect(off.m3.wanted, 'the platform wants module 3 suspended for the user').toBe('suspended')
      const row = await oneRow(request, { action: 'm3.disable', targetUser: t.id, after: mark2, reasonContains: reasonOff })
      expect(row.reason).toBe(reasonOff)
      expect(row.target_id).toBe(t.id)
      expect(typeof row.details['ledger_id']).toBe('number')
    })

    await test.step('a second withdrawal is a 409 conflict and writes no second row', async () => {
      await expectRefused(await a.post(`/v1/admin/users/${t.id}/m3/disable`, { reason: why('takes module 3 away twice') }), 409, 'conflict', 'a second withdrawal')
      expect(await rowsAfter(request, mark2, { action: 'm3.disable' }), 'still exactly one m3.disable row').toHaveLength(1)
    })
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// a unit cost
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('a unit cost', () => {
  test('unit_cost.update: a cost is changed and changed back, each with its row and its history entry, and the stack is left as it was', async ({ request }) => {
    test.setTimeout(120_000)
    const a = await adminApi(request, 'a')
    const unit = 'm2_bounced' // the price of a bounced message: no other test's figures depend on it, and it is put back below
    interface Unit {
      unit: string
      cost: number
      changed_by: { display_name: string } | null
    }
    const units = async (): Promise<Unit[]> => (await a.getJson<{ units: Unit[] }>('/v1/admin/unit-costs')).units
    const original = (await units()).find((u) => u.unit === unit)?.cost
    expect(typeof original, `the stack has the unit '${unit}'`).toBe('number')
    const old = original ?? 0
    const vendorBefore = (await units()).find((u) => u.unit === 'm1_vendor')?.cost ?? 0
    expect(vendorBefore, 'CONTROL: m1_vendor is above 1 as the stack was made').toBeGreaterThan(1)

    const mark = await auditMark(request)
    await test.step('refused: no reason, the vendor at 1, a cost that is no change; nothing is written and nothing changes', async () => {
      await expectRefused(await a.put(`/v1/admin/unit-costs/${unit}`, { cost: old + 1 }), 400, 'reason_required', 'a cost with no reason')
      await expectRefused(await a.put('/v1/admin/unit-costs/m1_vendor', { cost: 1, reason: why('sets the vendor price to 1') }), 400, 'validation_failed', 'the vendor price at 1', 'vendor_must_exceed_one')
      await expectRefused(await a.put(`/v1/admin/unit-costs/${unit}`, { cost: old, reason: why('sets the cost it already has') }), 409, 'conflict', 'the cost it already has')
      await expectNoRowsSince(request, mark, 'a refused cost change')
      expect((await units()).find((u) => u.unit === 'm1_vendor')?.cost, 'the vendor price is as it was').toBe(vendorBefore)
    })

    const reasonUp = why('raises the price of a bounce by one')
    const reasonBack = why('puts the price of a bounce back')
    try {
      const up = await a.putJson<{ unit: Unit }>(`/v1/admin/unit-costs/${unit}`, { cost: old + 1, reason: reasonUp })
      expect(up.unit.cost, 'the answer shows the new cost').toBe(old + 1)
      expect(up.unit.changed_by?.display_name, 'and who changed it').toBe(ownerName())
      const first = await oneRow(request, { action: 'unit_cost.update', after: mark, reasonContains: reasonUp })
      expect(first.reason).toBe(reasonUp)
      expect(first.target_type, 'the target is a unit cost').toBe('unit_cost')
      expect(first.target_id, 'THE unit').toBe(unit)
      expect(first.target_user, 'a price is about no user').toBeNull()
      expect(first.details['unit']).toBe(unit)
      expect(first.details['old'], 'the details hold the old cost').toBe(old)
      expect(first.details['new'], 'and the new one').toBe(old + 1)
    } finally {
      // the stack is left as found whatever the assertions above said
      const now = (await units()).find((u) => u.unit === unit)?.cost
      if (now !== undefined && now !== old) await a.put(`/v1/admin/unit-costs/${unit}`, { cost: old, reason: reasonBack })
    }

    await test.step('the change back is its own row, and the history shows both changes under the administrator', async () => {
      const rows = oldestFirst(await rowsAfter(request, mark, { action: 'unit_cost.update' }))
      expect(rows, 'two unit_cost.update rows: the change and the change back').toHaveLength(2)
      const back = rows[1] as AuditEntry
      expectNamedRow(back, 'unit_cost.update')
      expect(back.reason).toBe(reasonBack)
      expect(back.details['old'], 'the change back starts from the raised cost').toBe(old + 1)
      expect(back.details['new'], 'and returns to the original').toBe(old)
      const history = await a.getJson<{ history: Array<{ old_cost: number | null; new_cost: number; changed_by: { display_name: string } | null; reason: string }> }>(`/v1/admin/unit-costs/${unit}/history`)
      const [latest, before] = history.history
      expect(latest?.new_cost, 'the newest history entry is the change back').toBe(old)
      expect(latest?.old_cost).toBe(old + 1)
      expect(latest?.changed_by?.display_name, 'under the administrator').toBe(ownerName())
      expect(latest?.reason).toBe(reasonBack)
      expect(before?.new_cost, 'the one before is the change').toBe(old + 1)
      expect(before?.reason).toBe(reasonUp)
      expect((await units()).find((u) => u.unit === unit)?.cost, 'the stack is left as it was found').toBe(old)
      expect((await units()).find((u) => u.unit === 'm1_vendor')?.cost, 'and the vendor price was never touched').toBe(vendorBefore)
    })
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// a job: what is read of it, and what is done for its owner
// ---------------------------------------------------------------------------------------------------------------------------------------------------

interface JobSeed {
  id: string
  addresses: string[]
  ownerId: string
}

let job: JobSeed | undefined

test.afterAll(async ({ playwright }) => {
  // the job and the sink are put away whatever the tests did (a user holds one active job per module, and the sink is the whole run's)
  const request = await playwright.request.newContext({ baseURL: appUrl(), ignoreHTTPSErrors: true })
  try {
    await sinkMode(request, {}).catch(() => undefined)
    if (job !== undefined) await endJob(request, await ready(request, 'b'), job.id)
  } finally {
    await request.dispose()
  }
})

test.describe.serial('the administrator looks at a job and acts for its owner', () => {
  test.describe.configure({ timeout: 300_000 })
  /** two clocks on one host: the slack covers rounding, nothing more */
  const SLACK_MS = 250

  const jobOf = (): JobSeed => {
    if (job === undefined) throw new Error('the job of this group was not made: the first test of the group failed before it did')
    return job
  }

  test('content.items, content.template and content.message: each view writes one content_view row BEFORE it answers, naming the viewer and the owner, and no address; a metadata read writes none', async ({ request }) => {
    const sb = await ready(request, 'b')
    const a = await adminApi(request, 'a')
    const addresses = recipients(`adm-${RUN}`, 16) // 16 x 2.5 s in the sink (job-controls.spec.ts's own figures: module 2 sends one lane at a time): the job is still in flight when this group is done
    await sinkMode(request, { data_delay_ms: 2500, delay_recipients: addresses })
    const started = await startJob(request, sb, await createSendDraft(request, sb, { module: 'm2', addresses }))
    job = { id: started.id, addresses, ownerId: user('b').id }
    await waitForStatus(request, sb, started.id, ['running'], 120_000)
    const j = jobOf()

    /** The rows a view wrote (after the mark, of every action), judged as content views of THIS job of THIS owner. */
    const viewRows = async (mark: bigint, action: string, count: number, answeredAt: number): Promise<AuditEntry[]> => {
      const all = await rowsAfterExceptExpiry(request, mark)
      expect(all.map((r) => r.action), `a view of a job writes exactly ${count} new row(s) and nothing else`).toEqual(Array(count).fill(action))
      for (const row of all) {
        expectNamedRow(row, action)
        expect(row.reason, 'the reason of a view is the fixed text').toBe('monitoring view')
        expect(row.target_type).toBe('job')
        expect(row.target_id, 'the target is the job').toBe(j.id)
        expect(row.target_user?.id, 'the target user is the job\'s owner').toBe(j.ownerId)
        expect(row.details['job_id']).toBe(j.id)
        expect(Date.parse(row.created_at) <= answeredAt + SLACK_MS, `the '${action}' row was written no later than the moment the content was answered`).toBe(true)
      }
      const written = JSON.stringify(all)
      expect(j.addresses.some((x) => written.includes(x)), 'no row holds one of the job\'s recipient addresses').toBe(false)
      return all
    }

    await test.step('CONTROL: reading the job\'s metadata (the list, the detail) is not a content view and writes no row', async () => {
      const mark = await auditMark(request)
      const list = await a.getJson<{ jobs: Array<{ id: string }> }>('/v1/admin/jobs', { user_id: j.ownerId, limit: 50 })
      expect(list.jobs.some((x) => x.id === j.id), 'the job is in the owner\'s list').toBe(true)
      const detail = await a.getJson<{ job: { id: string; status: string }; events: unknown[] }>(`/v1/admin/jobs/${j.id}`)
      expect(detail.job.id).toBe(j.id)
      await expectNoRowsSince(request, mark, 'reading a job\'s metadata')
    })

    await test.step('content.items: one row per page, written first, with the page asked for in its details', async () => {
      const mark = await auditMark(request)
      const res = await a.get(`/v1/admin/jobs/${j.id}/items`, { limit: 5 })
      const answeredAt = Date.now()
      expect(res.status(), 'GET the job\'s items').toBe(200)
      const page = (await res.json()) as { items: Array<{ ordinal: number; email: string }>; next_cursor: string }
      expect(page.items, 'the page holds 5 items').toHaveLength(5)
      expect(page.items[0]?.ordinal, 'the first page starts at the first row').toBe(1)
      expect(page.items.every((i) => j.addresses.includes(i.email)), 'the content returned is the job\'s own list').toBe(true)
      expect(page.next_cursor !== '', 'there is a second page').toBe(true)
      const [row] = await viewRows(mark, 'content.items', 1, answeredAt)
      expect(row?.details['limit'], 'the details name the size of the page asked for').toBe(5)
      expect(row?.details['after_ordinal'], 'and where it starts').toBe(0)

      const mark2 = await auditMark(request)
      const second = await a.get(`/v1/admin/jobs/${j.id}/items`, { limit: 5, cursor: page.next_cursor })
      const answeredAt2 = Date.now()
      expect(second.status(), 'GET the second page').toBe(200)
      const [row2] = await viewRows(mark2, 'content.items', 1, answeredAt2)
      expect(row2?.details['after_ordinal'], 'a second page is a second row, after the last ordinal of the first').toBe(5)
    })

    await test.step('content.template: one row, written first; the template and the merge fields come back', async () => {
      const mark = await auditMark(request)
      const res = await a.get(`/v1/admin/jobs/${j.id}/content`)
      const answeredAt = Date.now()
      expect(res.status(), 'GET the job\'s content').toBe(200)
      const body = (await res.json()) as { window: { open: boolean }; template: { subject: string } | null; merge_fields: string[] }
      expect(body.window.open, 'the retention window is open for a job that has just started').toBe(true)
      expect(body.template?.subject.includes('Hello'), 'the template is the user\'s own').toBe(true)
      expect(body.merge_fields, 'the merge field names come back').toContain('first_name')
      await viewRows(mark, 'content.template', 1, answeredAt)
    })

    await test.step('content.message: one row, written first; the message rendered for the first recipient comes back', async () => {
      const mark = await auditMark(request)
      const res = await a.get(`/v1/admin/jobs/${j.id}/items/1/message`)
      const answeredAt = Date.now()
      expect(res.status(), 'GET the first message').toBe(200)
      const body = (await res.json()) as { open: boolean; subject: string }
      expect(body.open, 'the message is held').toBe(true)
      expect(body.subject.startsWith('Hello Person'), 'the subject is rendered for the recipient').toBe(true)
      await viewRows(mark, 'content.message', 1, answeredAt)
    })

    await test.step('CONTROL: a job that is not there, a malformed id and a message that does not exist are 404s and write no row', async () => {
      const mark = await auditMark(request)
      for (const path of [`/v1/admin/jobs/${NOBODY}/items`, `/v1/admin/jobs/${NOBODY}/content`, `/v1/admin/jobs/${NOBODY}/items/1/message`, '/v1/admin/jobs/x/items', `/v1/admin/jobs/${j.id}/items/999/message`]) {
        await expectRefused(await a.get(path), 404, 'not_found', `GET ${path.replace(j.id, '<the job>').replace(NOBODY, '<nobody>')}`)
      }
      await expectNoRowsSince(request, mark, 'a view of something that is not there')
    })
  })

  test('job.pause, job.resume and job.cancel: each moves the job for its owner, leaves its row in the same step, and the owner\'s job shows the administrator', async ({ request }) => {
    const sb = await ready(request, 'b')
    const a = await adminApi(request, 'a')
    const j = jobOf()
    const status = async (): Promise<string> => (await getJob(request, sb, j.id)).status
    expect(await status(), 'the job is in flight (the sink holds each message 2.5 s)').toBe('running')
    const mark = await auditMark(request)

    await test.step('refused: pause and cancel with no reason, resume of a job that is not paused (409 not_paused); nothing is written and the job is still running', async () => {
      await expectRefused(await a.post(`/v1/admin/jobs/${j.id}/pause`, {}), 400, 'reason_required', 'a pause with no reason')
      await expectRefused(await a.post(`/v1/admin/jobs/${j.id}/cancel`, { reason: 'ab' }), 400, 'reason_required', 'a cancel with a reason of two characters')
      await expectRefused(await a.post(`/v1/admin/jobs/${j.id}/resume`, { reason: why('resumes a running job') }), 409, 'conflict', 'a resume of a job that is not paused', 'not_paused')
      await expectNoRowsSince(request, mark, 'a refused move')
      expect(await status(), 'the job is still running').toBe('running')
    })

    const reasonPause = why('pauses the job of the throw-away run')
    await test.step('job.pause: the job is paused (the owner\'s own API says so) and the row holds the move', async () => {
      const paused = await a.postJson<{ job: { id: string; status: string } }>(`/v1/admin/jobs/${j.id}/pause`, { reason: reasonPause })
      expect(paused.job.status, 'the answer shows the job paused').toBe('paused')
      expect(await status(), 'the owner\'s own view agrees').toBe('paused')
      const row = await oneRow(request, { action: 'job.pause', targetUser: j.ownerId, targetId: j.id, after: mark, reasonContains: reasonPause })
      expect(row.reason).toBe(reasonPause)
      expect(row.target_type).toBe('job')
      expect(row.details['from_status'], 'the move starts from running').toBe('running')
      expect(row.details['to_status'], 'and ends paused').toBe('paused')
    })

    const mark2 = await auditMark(request)
    const reasonResume = why('resumes the job of the throw-away run')
    await test.step('job.resume: the job runs again and the row holds the move', async () => {
      const resumed = await a.postJson<{ job: { status: string } }>(`/v1/admin/jobs/${j.id}/resume`, { reason: reasonResume })
      expect(resumed.job.status, 'the answer shows the job running again').toBe('running')
      expect(await status(), 'the owner\'s own view agrees').toBe('running')
      const row = await oneRow(request, { action: 'job.resume', targetUser: j.ownerId, targetId: j.id, after: mark2, reasonContains: reasonResume })
      expect(row.details['from_status']).toBe('paused')
      expect(row.details['to_status']).toBe('running')
    })

    const mark3 = await auditMark(request)
    const reasonCancel = why('cancels the job of the throw-away run')
    await test.step('job.cancel: the job ends cancelled and the row holds the move', async () => {
      const cancelled = await a.postJson<{ job: { status: string } }>(`/v1/admin/jobs/${j.id}/cancel`, { reason: reasonCancel })
      expect(['cancelling', 'cancelled'], 'the answer shows the job on its way to cancelled').toContain(cancelled.job.status)
      const row = await oneRow(request, { action: 'job.cancel', targetUser: j.ownerId, targetId: j.id, after: mark3, reasonContains: reasonCancel })
      expect(row.details['from_status']).toBe('running')
      expect(['cancelling', 'cancelled'], 'the move ends cancelling (the engine finishes a running job) or cancelled').toContain(row.details['to_status'])
      await waitForStatus(request, sb, j.id, ['cancelled'], 150_000)
    })

    await test.step('the job\'s own events name the administrator for each of the three moves, and never the reason (the customer reads those events)', async () => {
      const detail = await a.getJson<{ events: Array<{ actor_kind: string; acting_admin: { id: string; display_name: string } | null }> }>(`/v1/admin/jobs/${j.id}`)
      const byAdmin = detail.events.filter((e) => e.actor_kind === 'admin' && e.acting_admin?.id === admin('a').id && e.acting_admin.display_name === ownerName())
      expect(byAdmin.length, 'the pause, the resume and the cancel are events of the job taken by the named administrator').toBeGreaterThanOrEqual(3)
      const text = JSON.stringify(detail.events)
      expect([reasonPause, reasonResume, reasonCancel].some((r) => text.includes(r)), 'no reason of an administrator is in the job\'s events').toBe(false)
    })

    await test.step('a move of a job that has ended is refused (409) and writes no row', async () => {
      const mark4 = await auditMark(request)
      const res = await a.post(`/v1/admin/jobs/${j.id}/pause`, { reason: why('pauses a job that has ended') })
      expect(res.status(), 'a pause of an ended job is refused').toBe(409)
      expect(await errorCode(res)).toBe('conflict')
      await expectNoRowsSince(request, mark4, 'a refused move of an ended job')
    })
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// reading as a user, read only
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('impersonation', () => {
  test('impersonation.start and impersonation.end: the view is opened and closed with a row each, the end counts the requests served, and a repeat of the end writes no second row', async ({ request }) => {
    test.setTimeout(120_000)
    const t = await inviteOnce(request)
    const a = await adminApi(request, 'a')
    const token = await adminToken(request, 'a')
    const current = async (): Promise<{ id: string } | null> => (await a.getJson<{ impersonation: { id: string } | null }>('/v1/admin/impersonations/current')).impersonation

    // a window another spec left open would make the start a 409 (one at a time per administrator); closing it is itself an audited end, before the mark below
    const left = await current()
    if (left !== null) await a.postJson(`/v1/admin/impersonations/${left.id}/end`)
    const mark = await auditMark(request)

    await test.step('refused: no reason, an administrator as the target, a user nobody has; nothing is written', async () => {
      await expectRefused(await a.post('/v1/admin/impersonations', { user_id: t.id }), 400, 'reason_required', 'a view with no reason')
      await expectRefused(await a.post('/v1/admin/impersonations', { user_id: admin('b').id, reason: why('views an administrator') }), 400, 'validation_failed', 'a view as an administrator', 'is_an_administrator')
      await expectRefused(await a.post('/v1/admin/impersonations', { user_id: NOBODY, reason: why('views nobody') }), 404, 'not_found', 'a view as a user nobody has')
      await expectNoRowsSince(request, mark, 'a refused view')
    })

    const reason = why('looks at what the throw-away user sees')
    const started = await a.postJson<{ impersonation: { id: string; user: { id: string; email: string }; expires_at: string } }>('/v1/admin/impersonations', { user_id: t.id, reason }, 201)
    const id = started.impersonation.id
    await test.step('impersonation.start: the row names the administrator and the viewed user, with the window', async () => {
      expect(started.impersonation.user.id, 'the view is of the throw-away user').toBe(t.id)
      const row = await oneRow(request, { action: 'impersonation.start', targetUser: t.id, after: mark, reasonContains: reason })
      expect(row.reason).toBe(reason)
      expect(row.target_type).toBe('impersonation')
      expect(row.target_id, 'the target is the window').toBe(id)
      expect(row.details['impersonation_id']).toBe(id)
      expect(typeof row.details['expires_at'], 'the window\'s end is in the details').toBe('string')
      expect((await current())?.id, 'the window is the administrator\'s current one').toBe(id)
    })

    await test.step('a second start while one is open is a 409 impersonation_active and writes no second row', async () => {
      await expectRefused(await a.post('/v1/admin/impersonations', { user_id: t.id, reason: why('opens a second view') }), 409, 'impersonation_active', 'a second view')
      expect(await rowsAfter(request, mark, { action: 'impersonation.start' }), 'still exactly one impersonation.start row').toHaveLength(1)
    })

    await test.step('inside the window the administrator reads as the user (200) and cannot write (403 impersonation_read_only)', async () => {
      const headers = { Authorization: `Bearer ${token}`, 'X-Impersonation': id }
      const read = await request.get('/v1/jobs', { headers })
      expect(read.status(), 'GET /v1/jobs as the viewed user').toBe(200)
      const write = await request.post('/v1/suppressions', { headers, data: { email: `e2e-adm-view-${RUN}@example.test` } })
      expect(write.status(), 'a write inside the window').toBe(403)
      expect(await errorCode(write), 'is refused as read-only').toBe('impersonation_read_only')
    })

    await test.step('content.impersonated_view: a read of the content of the viewed user under the window writes ONE row before the handler runs, an identical read writes none, another route writes its own, and metadata writes none', async () => {
      // the viewed user needs a job to look at: a draft verification of its own (it costs nothing), made by the user itself and not under the window
      const sT = await sessionOfInvited(request)
      const draftId = await draftVerification(request, sT, `e2e-adm-view-${RUN}@free.example.test`)
      try {
        const headers = { Authorization: `Bearer ${token}`, 'X-Impersonation': id }
        const mark3 = await auditMark(request)

        const list = await request.get('/v1/jobs', { headers })
        expect(list.status(), 'GET /v1/jobs under the window (a list holds no template and no address: metadata)').toBe(200)
        expect(((await list.json()) as { jobs: Array<{ id: string }> }).jobs.some((j) => j.id === draftId), 'the list is the one of the viewed user').toBe(true)
        await expectNoRowsSince(request, mark3, 'a read of metadata under the window')

        const first = await request.get(`/v1/jobs/${draftId}/results`, { headers })
        const answeredAt = Date.now()
        expect(first.status(), 'GET the results of the job of the viewed user under the window').toBe(200)
        const row = await oneRow(request, { action: 'content.impersonated_view', targetUser: t.id, after: mark3 })
        expect(row.reason, 'the fixed reason of a read-only kind of row').toBe('impersonated view')
        expect(row.target_type, 'the target is a job').toBe('job')
        expect(row.target_id, 'THE job').toBe(draftId)
        expect(row.target_user?.id, 'the row names the viewed user').toBe(t.id)
        expect(row.details['impersonation_id'], 'the window the look was made under').toBe(id)
        expect(row.details['route'], 'the pattern of the route, never the path of the request').toBe('/v1/jobs/{id}/results')
        expect(Object.keys(row.details).sort(), 'the details hold the window and the route and nothing else').toEqual(['impersonation_id', 'route'])
        expect(Date.parse(row.created_at) <= answeredAt + 250, 'the row was written no later than the moment the answer came (it is written before the handler runs)').toBe(true)

        await test.step('an identical read adds no row (once per window, route and target in five minutes), and metadata still adds none', async () => {
          const again = await request.get(`/v1/jobs/${draftId}/results`, { headers })
          expect(again.status(), 'the same read again').toBe(200)
          expect((await request.get('/v1/jobs', { headers })).status(), 'and a read of metadata').toBe(200)
          expect(await rowsAfter(request, mark3, { action: 'content.impersonated_view' }), 'still exactly one content.impersonated_view row').toHaveLength(1)
          expect((await rowsAfterExceptExpiry(request, mark3)).map((r) => r.action), 'and nothing else was written').toEqual(['content.impersonated_view'])
        })

        await test.step('CONTROL: the once is per route: the same job read through another content route writes its own row', async () => {
          const other = await request.get(`/v1/jobs/${draftId}`, { headers })
          expect(other.status(), 'GET the job of the viewed user under the window').toBe(200)
          const rows = await rowsAfter(request, mark3, { action: 'content.impersonated_view' })
          expect(rows.map((r) => r.details['route']).sort(), 'one row for each route read').toEqual(['/v1/jobs/{id}', '/v1/jobs/{id}/results'])
        })
      } finally {
        await endJob(request, sT, draftId) // the draft is let go (a draft holds nothing and costs nothing, but the user's list is not left with it)
      }
    })

    const mark2 = await auditMark(request)
    await test.step('impersonation.end: the row counts the requests the window served and says who ended it', async () => {
      const ended = await a.postJson<{ ended: boolean }>(`/v1/admin/impersonations/${id}/end`)
      expect(ended.ended).toBe(true)
      const row = await oneRow(request, { action: 'impersonation.end', targetUser: t.id, after: mark2 })
      expect(row.target_type).toBe('impersonation')
      expect(row.target_id).toBe(id)
      expect(row.details['impersonation_id']).toBe(id)
      expect(typeof row.details['requests'] === 'number' && (row.details['requests'] as number) >= 1, 'the window served at least the one read').toBe(true)
      expect(row.details['ended_by'], 'ended by the administrator, not by the clock').toBe('admin')
      expect(await current(), 'no window is current any more').toBeNull()
    })

    await test.step('ending it again is a success that writes nothing, and the header is refused once the window is over', async () => {
      const again = await a.postJson<{ ended: boolean }>(`/v1/admin/impersonations/${id}/end`)
      expect(again.ended, 'an end is idempotent').toBe(true)
      expect(await rowsAfter(request, mark, { action: 'impersonation.end' }), 'the end is written exactly once').toHaveLength(1)
      const after = await request.get('/v1/jobs', { headers: { Authorization: `Bearer ${token}`, 'X-Impersonation': id } })
      expect(after.status(), 'the header of an ended window').toBe(403)
      expect(await errorCode(after)).toBe('impersonation_invalid')
    })
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the export of the log is an action
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('the audit export', () => {
  test('audit.export: the CSV holds the earlier rows under their administrators, the export is itself a row written first, and a user who is no administrator gets neither', async ({ request }) => {
    test.setTimeout(120_000)
    const a = await adminApi(request, 'a')
    // an earlier action of this file (or any) to find in the file: the invitation of the throw-away user is the first of them
    const t = await inviteOnce(request)

    const mark = await auditMark(request)
    const res = await a.get('/v1/admin/audit.csv')
    expect(res.status(), 'GET /v1/admin/audit.csv').toBe(200)
    expect(res.headers()['content-type'] ?? '', 'a CSV').toContain('text/csv')
    expect(res.headers()['content-disposition'] ?? '', 'offered as a download').toContain('attachment')
    expect(res.headers()['cache-control'] ?? '', 'never cached').toContain('no-store')
    const rows = parseCsv(await res.text())
    const header = rows[0] ?? []
    expect(header, 'the header names the ten columns').toEqual(['id', 'created_at', 'admin', 'entry_type', 'action', 'target_type', 'target_id', 'target_user', 'reason', 'details'])
    const col = (name: string): number => header.indexOf(name)
    const body = rows.slice(1).filter((r) => r.length === header.length)
    expect(body.length, 'the file holds the log\'s rows (a header alone is no export)').toBeGreaterThan(5)

    await test.step('the earlier invitation is in the file, under the administrator who made it', async () => {
      const invite = body.find((r) => r[col('action')] === 'user.invite' && r[col('target_id')] === t.id)
      expect(invite !== undefined, 'the file holds the invitation of the throw-away user').toBe(true)
      expect(invite?.[col('admin')], 'under its administrator\'s display name').toBe(ownerName())
      expect(invite?.[col('entry_type')]).toBe('action')
      expect(invite?.[col('target_user')], 'with the target user\'s address').toBe(t.email)
    })

    await test.step('the export is itself an action: one audit.export row, written before the file, and the file shows it', async () => {
      const row = await oneRow(request, { action: 'audit.export', after: mark })
      expect(row.reason, 'the fixed reason of an export').toBe('audit export')
      expect(row.target_type).toBe('audit_log')
      expect(row.target_user, 'an export is about no user').toBeNull()
      expect(body.some((r) => r[col('action')] === 'audit.export' && r[col('id')] === String(row.id)), 'the export\'s own row is in the file it made').toBe(true)
    })

    await test.step('a filter narrows the export, and the narrowed export is an export too', async () => {
      const mark2 = await auditMark(request)
      const only = await a.get('/v1/admin/audit.csv', { action: 'user.invite' })
      expect(only.status()).toBe(200)
      const narrowed = parseCsv(await only.text())
      const narrowedBody = narrowed.slice(1).filter((r) => r.length === header.length)
      expect(narrowedBody.length > 0 && narrowedBody.every((r) => r[col('action')] === 'user.invite'), 'every row of the filtered export is a user.invite').toBe(true)
      const row = await oneRow(request, { action: 'audit.export', after: mark2 })
      expect(JSON.stringify(row.details).includes('user.invite'), 'the export row\'s details hold the filter').toBe(true)
    })

    await test.step('CONTROL: a user who is no administrator gets no file and writes no export row', async () => {
      const s = await ready(request, 's')
      const mark3 = await auditMark(request)
      const refused = await request.get('/v1/admin/audit.csv', { headers: bearer(s) })
      await expectRefused(refused, 403, 'forbidden', 'the export by a user who is no administrator')
      expect((await refused.text()).includes('user.invite'), 'the refusal holds no row of the log').toBe(false)
      await expectNoRowsSince(request, mark3, 'a refused export')
    })
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// module operations (module 2's account and pool of user c, and one dial)
// ---------------------------------------------------------------------------------------------------------------------------------------------------

interface M2Account {
  id: string
  user_id: string
  pool_id?: string
  quarantined: boolean
  paused: boolean
  disabled: boolean
  [more: string]: unknown
}

const ZERO_USER = '00000000-0000-0000-0000-000000000000'

/** Module 2's account of user c (the stage made one; no spec sends from c), found through the console's own list (the quarantine list is a filter of the same route). */
async function accountOfC(a: AdminApi): Promise<M2Account> {
  const wanted = user('c').m2_account_id
  if (wanted === null) throw new Error('the fixtures give user c no module 2 account: the stage did not make one')
  let cursor = ''
  for (let page = 0; page < 20; page++) {
    const q: Query = { limit: 200 }
    if (cursor !== '') q['cursor'] = cursor
    const body = await a.getJson<{ items: M2Account[]; next_cursor: string }>('/v1/admin/modules/m2/accounts', q)
    const hit = body.items.find((x) => x.id === wanted)
    if (hit !== undefined) return hit
    if (body.next_cursor === '') break
    cursor = body.next_cursor
  }
  throw new Error('module 2\'s list of accounts does not hold the account of user c')
}

/** The two rows of a module operation (the request, then its outcome), oldest first, judged as the doc's "audit order" says: requested before done, both naming the administrator and the target. */
function expectTwoPhases(rows: readonly AuditEntry[], action: string, targetId: string, reason: string): [AuditEntry, AuditEntry] {
  expect(rows, `two '${action}' rows: the request and its outcome`).toHaveLength(2)
  const [requested, done] = oldestFirst(rows) as [AuditEntry, AuditEntry]
  for (const r of [requested, done]) {
    expectNamedRow(r, action)
    expect(r.target_type, 'the target is a module thing').toBe('module')
    expect(r.target_id, 'the target is <module>/<id>').toBe(targetId)
    expect(r.reason, 'the administrator\'s own reason on both rows').toBe(reason)
    expect(r.details['module']).toBe('m2')
  }
  expect(requested.details['outcome'], 'the first row is the request, written before the module was called').toBe('requested')
  expect(done.details['outcome'], 'the second row is the outcome').toBe('done')
  expect(idOf(requested) < idOf(done), 'the request precedes the outcome').toBe(true)
  return [requested, done]
}

test.describe('module operations: the account, the pool and a dial of module 2', () => {
  test.describe.configure({ timeout: 180_000 })

  const pairs = [
    { verb: 'quarantine', undo: 'unquarantine', flag: 'quarantined' },
    { verb: 'pause', undo: 'unpause', flag: 'paused' },
    { verb: 'disable', undo: 'enable', flag: 'disabled' },
  ] as const

  for (const { verb, undo, flag } of pairs) {
    test(`module.account.${verb} and module.account.${undo}: each has two rows (requested, then done), the module shows the account as asked, and the account is left as found`, async ({ request }) => {
      const a = await adminApi(request, 'a')
      const start = await accountOfC(a)
      expect(start[flag], `the stage's account of user c is not ${flag} (the precondition: the test undoes what it does)`).toBe(false)
      const id = start.id
      const hasOwner = start.user_id !== '' && start.user_id !== ZERO_USER
      const ownerOf = (r: AuditEntry): string | null => r.target_user?.id ?? null
      const path = (v: string): string => `/v1/admin/modules/m2/accounts/${id}/${v}`
      const mark = await auditMark(request)
      let undone = false
      try {
        await test.step('refused: no reason; the account is not touched and nothing is written', async () => {
          await expectRefused(await a.post(path(verb), {}), 400, 'reason_required', `a ${verb} with no reason`)
          await expectNoRowsSince(request, mark, `a refused ${verb}`)
          expect((await accountOfC(a))[flag], 'the account is as it was').toBe(false)
        })

        const reason = why(`${verb}s the stage account of user c`)
        const mark1 = await auditMark(request)
        await test.step(`module.account.${verb}`, async () => {
          const done = await a.postJson<{ account: M2Account; already: boolean }>(path(verb), { reason })
          expect(done.account[flag], `the module reports the account ${flag}`).toBe(true)
          expect(done.already, 'it was not already so').toBe(false)
          const listed = await a.getJson<{ items: M2Account[] }>('/v1/admin/modules/m2/accounts', { [flag]: true, limit: 200 })
          expect(listed.items.some((x) => x.id === id), `the module's own list filtered by ${flag} holds the account`).toBe(true)
          const rows = await auditMatches(request, { action: `module.account.${verb}`, admin: 'a', after: mark1, targetId: `m2/${id}` })
          const [requested, finished] = expectTwoPhases(rows, `module.account.${verb}`, `m2/${id}`, reason)
          expect(requested.details['verb']).toBe(verb)
          expect((requested.details['from'] as Record<string, unknown> | undefined)?.[flag], 'the request row says what the account was').toBe(false)
          expect((finished.details['to'] as Record<string, unknown> | undefined)?.[flag], 'the outcome row says what it became').toBe(true)
          expect(finished.details['already'], 'and that it was not already so').toBe(false)
          expect(ownerOf(finished), 'the rows name the account\'s owner when it has one').toBe(hasOwner ? start.user_id : null)
        })

        const reasonUndo = why(`${undo}s the stage account of user c`)
        const mark2 = await auditMark(request)
        await test.step(`module.account.${undo}`, async () => {
          const back = await a.postJson<{ account: M2Account; already: boolean }>(path(undo), { reason: reasonUndo })
          undone = true
          expect(back.account[flag], 'the module reports the account as it was').toBe(false)
          const rows = await auditMatches(request, { action: `module.account.${undo}`, admin: 'a', after: mark2, targetId: `m2/${id}` })
          const [, finished] = expectTwoPhases(rows, `module.account.${undo}`, `m2/${id}`, reasonUndo)
          expect((finished.details['to'] as Record<string, unknown> | undefined)?.[flag], 'the outcome row says what it became').toBe(false)
        })

        await test.step('a repeat is a success that says so: the module is not asked to do it twice', async () => {
          const again = await a.postJson<{ account: M2Account; already: boolean }>(path(undo), { reason: why(`${undo}s the account again`) })
          expect(again.already, `${undo} of an account that is already so`).toBe(true)
          expect(again.account[flag]).toBe(false)
        })
      } finally {
        if (!undone) await a.post(path(undo), { reason: why(`puts the stage account of user c back after a failed ${verb}`) }).catch(() => undefined)
      }
      expect((await accountOfC(a))[flag], 'the account is left as it was found').toBe(false)
    })
  }

  test('module.pool.update: the pool of user c is switched off and on again, each with its two rows, and the module shows it', async ({ request }) => {
    const a = await adminApi(request, 'a')
    const acct = await accountOfC(a)
    expect(acct.pool_id, 'the account names its pool').toBeTruthy()
    const poolId = acct.pool_id ?? ''
    interface Pool {
      id: string
      enabled: boolean
    }
    const pools = await a.getJson<{ items: Pool[] }>('/v1/admin/modules/m2/pools', { owner_user_id: user('c').id, limit: 200 })
    const pool = pools.items.find((p) => p.id === poolId)
    expect(pool !== undefined, 'the console\'s list of pools holds the pool of user c').toBe(true)
    expect(pool?.enabled, 'the stage\'s pool is enabled').toBe(true)
    const path = `/v1/admin/modules/m2/pools/${poolId}/enabled`
    let restored = false
    try {
      const mark = await auditMark(request)
      const reasonOff = why('switches the pool of user c off')
      await expectRefused(await a.post(path, { enabled: false }), 400, 'reason_required', 'a pool switch with no reason')
      await expectNoRowsSince(request, mark, 'a refused pool switch')
      const off = await a.postJson<{ pool: Pool }>(path, { enabled: false, reason: reasonOff })
      expect(off.pool.enabled, 'the module reports the pool off (read back before the answer)').toBe(false)
      const rows = await auditMatches(request, { action: 'module.pool.update', admin: 'a', after: mark, targetId: `m2/${poolId}` })
      const [requested, done] = expectTwoPhases(rows, 'module.pool.update', `m2/${poolId}`, reasonOff)
      expect(requested.details['old'], 'the request row says what the pool was').toBe(true)
      expect(requested.details['new'], 'and what it was asked to be').toBe(false)
      expect(done.details['verified'], 'the outcome row says the change was read back').toBe(true)
      expect(requested.target_user, 'a pool is about no user').toBeNull()

      const mark2 = await auditMark(request)
      const reasonOn = why('switches the pool of user c back on')
      const on = await a.postJson<{ pool: Pool }>(path, { enabled: true, reason: reasonOn })
      restored = true
      expect(on.pool.enabled, 'the module reports the pool on again').toBe(true)
      const rows2 = await auditMatches(request, { action: 'module.pool.update', admin: 'a', after: mark2, targetId: `m2/${poolId}` })
      const [requested2] = expectTwoPhases(rows2, 'module.pool.update', `m2/${poolId}`, reasonOn)
      expect(requested2.details['old']).toBe(false)
      expect(requested2.details['new']).toBe(true)
    } finally {
      if (!restored) await a.post(path, { enabled: true, reason: why('puts the pool of user c back after a failed switch') }).catch(() => undefined)
    }
  })

  test('module.config.update: a dial of module 2 is changed, module 2\'s own summary shows it took effect, and it is changed back; four rows hold the old and the new value', async ({ request }) => {
    const a = await adminApi(request, 'a')
    const key = 'health_metrics_window_sec'
    const path = `/v1/admin/modules/m2/config/${key}`
    interface Dial {
      key: string
      value: unknown
    }
    const readDial = async (): Promise<unknown> => {
      const body = await a.getJson<{ items: Dial[] }>('/v1/admin/modules/m2/config')
      const hit = body.items.find((d) => d.key === key)
      expect(hit !== undefined, `module 2 has the dial ${key}`).toBe(true)
      return hit?.value
    }
    const windowOf = async (): Promise<unknown> => {
      const health = await a.getJson<{ modules: Array<{ module: string; admin: { window_sec?: number } | null }> }>('/v1/admin/modules/health')
      return health.modules.find((m) => m.module === 'm2')?.admin?.window_sec
    }
    const old = await readDial()
    const target = JSON.stringify(old) === '120' ? 90 : 120
    const mark = await auditMark(request)
    let restored = false
    try {
      await expectRefused(await a.put(path, { value: target }), 400, 'reason_required', 'a dial change with no reason')
      await expectNoRowsSince(request, mark, 'a refused dial change')
      expect(JSON.stringify(await readDial()), 'the dial is as it was').toBe(JSON.stringify(old))

      const reasonSet = why(`sets ${key} of module 2 to ${target}`)
      const set = await a.putJson<{ config: Dial }>(path, { value: target, reason: reasonSet })
      expect(set.config.value, 'the answer is the dial as the module holds it now (read back before the answer)').toBe(target)
      expect(await readDial(), 'module 2\'s own list of dials shows it').toBe(target)
      // THE CHANGE TOOK EFFECT: module 2's own health summary reports the window it now uses. The platform keeps that summary for 10 seconds (the module fires its alert webhook when it is read), so the read
      // is repeated until it is a new one: a wait for a state, not for a time
      await expect
        .poll(windowOf, { message: 'module 2\'s own summary reports the new window (the summary the platform shows is at most ten seconds old)', timeout: 45_000, intervals: [1_000, 2_000, 3_000] })
        .toBe(target)

      const reasonBack = why(`puts ${key} of module 2 back`)
      const back = await a.putJson<{ config: Dial }>(path, { value: old, reason: reasonBack })
      restored = true
      expect(JSON.stringify(back.config.value), 'the dial is back to what it was').toBe(JSON.stringify(old))
      expect(JSON.stringify(await readDial())).toBe(JSON.stringify(old))

      const rows = oldestFirst(await auditMatches(request, { action: 'module.config.update', admin: 'a', after: mark, targetId: `m2/${key}` }))
      expect(rows, 'four rows: the change (requested, done) and the change back (requested, done)').toHaveLength(4)
      const [req1, done1, req2, done2] = rows as [AuditEntry, AuditEntry, AuditEntry, AuditEntry]
      for (const r of rows) {
        expectNamedRow(r, 'module.config.update')
        expect(r.target_type).toBe('module')
        expect(r.target_user, 'a dial is about no user').toBeNull()
        expect(r.details['key']).toBe(key)
        expect(r.details['module']).toBe('m2')
      }
      expect([req1.details['outcome'], done1.details['outcome'], req2.details['outcome'], done2.details['outcome']], 'each change is a request and then its outcome').toEqual(['requested', 'done', 'requested', 'done'])
      expect([req1.reason, done1.reason, req2.reason, done2.reason]).toEqual([reasonSet, reasonSet, reasonBack, reasonBack])
      for (const r of [req1, done1]) {
        expect(JSON.stringify(r.details['old']), 'the change records the old value').toBe(JSON.stringify(old))
        expect(r.details['new'], 'and the new one').toBe(target)
      }
      for (const r of [req2, done2]) {
        expect(r.details['old'], 'the change back records the value it replaced').toBe(target)
        expect(JSON.stringify(r.details['new']), 'and the original').toBe(JSON.stringify(old))
      }
      expect(done1.details['verified'] === true && done2.details['verified'] === true, 'both outcomes say the change was read back').toBe(true)
    } finally {
      if (!restored) await a.put(path, { value: old, reason: why(`puts ${key} of module 2 back after a failed test`) }).catch(() => undefined)
    }
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// refusals
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('refusals leave no trace', () => {
  test.describe.configure({ timeout: 180_000 })

  test('an action with no reason, with a reason of two characters, of 501 characters or of spaces, is 400 reason_required, writes NO row, and changes nothing', async ({ request }) => {
    const t = await inviteOnce(request)
    const s = await sessionOfInvited(request)
    const a = await adminApi(request, 'a')
    const acct = await accountOfC(a)
    const dial = (await a.getJson<{ items: Array<{ key: string; value: unknown }> }>('/v1/admin/modules/m2/config')).items.find((d) => d.key === 'health_metrics_window_sec')
    const costs = (await a.getJson<{ units: Array<{ unit: string; cost: number }> }>('/v1/admin/unit-costs')).units
    const bounced = costs.find((u) => u.unit === 'm2_bounced')?.cost ?? 0
    const balanceBefore = (await getBalances(request, s)).modules.m2.available
    const mark = await auditMark(request)

    const unreasoned: Array<[string, () => Promise<APIResponse>]> = [
      ['user.invite', () => a.post('/v1/admin/users', { email: `e2e-adm-none-${RUN}@example.test` })],
      ['user.disable', () => a.post(`/v1/admin/users/${t.id}/disable`, {})],
      ['user.enable', () => a.post(`/v1/admin/users/${t.id}/enable`, {})],
      ['credits.grant', () => a.post(`/v1/admin/users/${t.id}/credits/grant`, { module: 'm2', amount: 7 })],
      ['credits.adjust', () => a.post(`/v1/admin/users/${t.id}/credits/adjust`, { module: 'm2', amount: 7 })],
      ['m3.enable', () => a.post(`/v1/admin/users/${t.id}/m3/enable`, {})],
      ['m3.disable', () => a.post(`/v1/admin/users/${t.id}/m3/disable`, {})],
      ['unit_cost.update', () => a.put('/v1/admin/unit-costs/m2_bounced', { cost: bounced + 3 })],
      ['job.cancel', () => a.post(`/v1/admin/jobs/${NOBODY}/cancel`, {})],
      ['job.pause', () => a.post(`/v1/admin/jobs/${NOBODY}/pause`, {})],
      ['job.resume', () => a.post(`/v1/admin/jobs/${NOBODY}/resume`, {})],
      ['impersonation.start', () => a.post('/v1/admin/impersonations', { user_id: t.id })],
      ['module.account.quarantine', () => a.post(`/v1/admin/modules/m2/accounts/${acct.id}/quarantine`, {})],
      ['module.config.update', () => a.put('/v1/admin/modules/m2/config/health_metrics_window_sec', { value: 777 })],
    ]
    for (const [what, call] of unreasoned) {
      const res = await call()
      await expectRefused(res, 400, 'reason_required', `${what} with no reason`)
    }

    await test.step('a reason that is too short, too long or only spaces is refused the same way', async () => {
      for (const [what, reason] of [['two characters', 'ab'], ['501 characters', 'x'.repeat(501)], ['only spaces', '          ']] as const) {
        await expectRefused(await a.post(`/v1/admin/users/${t.id}/disable`, { reason }), 400, 'reason_required', `a switch-off with a reason of ${what}`)
      }
    })

    await test.step('nothing was written, and nothing moved', async () => {
      await expectNoRowsSince(request, mark, 'the refusals')
      expect((await a.getJson<{ user: { is_active: boolean } }>(`/v1/admin/users/${t.id}`)).user.is_active, 'the user is still active').toBe(true)
      expect((await getBalances(request, s)).modules.m2.available, 'the user\'s balance did not move').toBe(balanceBefore)
      expect((await a.getJson<{ units: Array<{ unit: string; cost: number }> }>('/v1/admin/unit-costs')).units.find((u) => u.unit === 'm2_bounced')?.cost, 'the cost is as it was').toBe(bounced)
      expect(JSON.stringify((await a.getJson<{ items: Array<{ key: string; value: unknown }> }>('/v1/admin/modules/m2/config')).items.find((d) => d.key === 'health_metrics_window_sec')?.value), 'the dial is as it was').toBe(JSON.stringify(dial?.value))
      const now = await accountOfC(a)
      expect([now.quarantined, now.paused, now.disabled], 'the account is as it was').toEqual([acct.quarantined, acct.paused, acct.disabled])
    })
  })

  test('a user who is no administrator, and an administrator with no second step, are told 403 and shown no audit row', async ({ request }) => {
    const s = await ready(request, 's')
    const noSecondStep = (await login(request, 'nomfa')).access_token
    const mark = await auditMark(request)
    const paths = ['/v1/admin/audit', '/v1/admin/audit?action=user.invite&limit=5', '/v1/admin/audit.csv']
    for (const path of paths) {
      const asUser = await request.get(path, { headers: bearer(s) })
      await expectRefused(asUser, 403, 'forbidden', `GET ${path.split('?')[0]} as a user who is no administrator`)
      const userText = await asUser.text()
      expect(userText.includes('"entries"') || userText.includes('user.invite'), `the refusal of ${path.split('?')[0]} to a user shows no row`).toBe(false)

      const asAdmin = await request.get(path, { headers: { Authorization: `Bearer ${noSecondStep}` } })
      await expectRefused(asAdmin, 403, 'mfa_required', `GET ${path.split('?')[0]} as an administrator who has not passed the second step`)
      const adminText = await asAdmin.text()
      expect(adminText.includes('"entries"') || adminText.includes('user.invite'), `the refusal of ${path.split('?')[0]} to that administrator shows no row`).toBe(false)
    }
    // CONTROL: the same read, with the second step passed, shows rows (so "no row" above is the refusal's doing and not an empty log)
    const a = await adminApi(request, 'a')
    const seen = await a.getJson<{ entries: unknown[] }>('/v1/admin/audit', { limit: 5 })
    expect(seen.entries.length, 'an administrator at aal2 is shown rows').toBeGreaterThan(0)
    await expectNoRowsSince(request, mark, 'a refused read of the log')
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the closing check: the whole closed list
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('the closed list', () => {
  test.describe.configure({ timeout: 120_000 })

  test('every action of the closed list that this file drives was seen in the log by the end of it, of the kind it writes, under a named administrator', async ({ request }) => {
    const mine = AUDIT_ACTIONS.filter((x) => AUDIT_ACTION_DRIVEN_BY[x] === 'admin-actions-audit')
    const elsewhere = AUDIT_ACTIONS.filter((x) => AUDIT_ACTION_DRIVEN_BY[x] !== 'admin-actions-audit')
    expect(mine.length, 'the instrument has actions to look for (a check of nothing is red)').toBeGreaterThanOrEqual(20)
    const unseen: string[] = []
    const wrongKind: string[] = []
    const unnamed: string[] = []
    for (const action of mine) {
      const rows = await auditRows(request, { action })
      if (rows.length === 0) unseen.push(action)
      if (rows.some((r) => r.entry_type !== entryTypeOf(action))) wrongKind.push(action)
      if (rows.some((r) => typeof r.admin?.display_name !== 'string' || r.admin.display_name === '')) unnamed.push(action)
    }
    expect(unseen, 'actions of the closed list with no row in the log: an action that no test drove, or one that wrote no row').toEqual([])
    expect(wrongKind, 'actions whose rows are not of the kind the action writes').toEqual([])
    expect(unnamed, 'actions with a row that names no administrator').toEqual([])
    console.log(`audit closed list: ${AUDIT_ACTIONS.length} actions, ${mine.length} driven and seen here; driven by another spec and NOT judged here: ${elsewhere.join(', ')}`)
  })

  test('CONTROL: the check is able to fail: an action that does not exist is not in the log, and the list holds no action twice', async ({ request }) => {
    expect((await auditRows(request, { action: 'user.never_written' })).length, 'a made-up action has no row').toBe(0)
    expect(new Set(AUDIT_ACTIONS).size, 'no action twice').toBe(AUDIT_ACTIONS.length)
  })
})
