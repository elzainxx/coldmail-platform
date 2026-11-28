// The audit log of the admin console, read as the evidence of what an admin did (Phase 7, decision 10: ONE audit writer, a reason always; the e2e suite drives each audit action once and reads its row).
//
// THE READER. The log is read through the admin API, `GET /v1/admin/audit` (Docs/phase-7-spec.md, the admin table), with the Bearer token of an admin at aal2. This file signs in as the admin `b` of the
// cast (admin.ts: `adminToken`, which signs in through POST /session/login and answers the second step, enrolling the factor through the platform's route the first time) so that a spec never has to hold an
// admin session to look at the log, and the admin it reads AS is not the one the spec acts as. Reading the log writes no row (only `audit.export` does).
//
// THE PATTERN OF A SPEC:
//   const mark = await auditMark(request)                        BEFORE the action: the newest row's id (0 when the log is empty)
//   ... the admin acts (UI or API) ...
//   await expectAudit(request, { action: 'credits.grant', admin: 'a', targetUser: user('s').id, reasonContains: 'e2e', after: mark })
// `after` keeps a row of an earlier test from satisfying a later one (the users and the log are shared by the whole run). A row is visible the moment the action's answer came (it is written in the
// action's own transaction), so nothing here polls; a row that is not there when the answer came is a failure.
//
// TOLERANT BY DESIGN: only the fields a spec reads are typed; any other field of the answer is kept and ignored. NOTHING HERE PRINTS A TOKEN, AN ADDRESS OR A DETAILS OBJECT: a failure names the action, the admin's
// tag or id and the counts.
import { expect, type APIRequestContext } from '@playwright/test'
import { adminToken, admin as fixtureAdmin, api, type AdminTag, type FixtureAdmin } from './admin.ts'

/** The actions of the closed list of Docs/phase-7-spec.md, plus the module-operation ones (any other string is allowed: the list grows with the module screens). */
export type AuditAction =
  | 'user.invite'
  | 'user.disable'
  | 'user.enable'
  | 'credits.grant'
  | 'ledger.adjustment'
  | 'm3.enable'
  | 'm3.disable'
  | 'unit_cost.update'
  | 'job.cancel'
  | 'job.pause'
  | 'job.resume'
  | 'impersonation.start'
  | 'impersonation.end'
  | 'audit.export'
  | 'content.items'
  | 'content.template'
  | 'content.message'
  | 'm3.break_glass.reveal'
  | (string & {})

export interface AuditEntry {
  id: number | string
  admin: { id: string; display_name: string }
  entry_type: 'action' | 'content_view' | string
  action: string
  target_type: string
  target_id: string
  target_user: { id: string; email: string } | null
  reason: string
  details: Record<string, unknown>
  created_at: string
  [more: string]: unknown
}

/** The server-side filters of `GET /v1/admin/audit` (all optional; `from` and `to` are ISO 8601 instants). */
export interface AuditFilter {
  admin_id?: string
  user_id?: string
  action?: AuditAction
  entry_type?: 'action' | 'content_view'
  from?: string
  to?: string
}

/** The admin the log is read as. */
const AUDITOR: AdminTag = 'b'

const PAGE = 200

/** Every row that matches the filter, NEWEST first, page after page (at most 50 pages of 200). */
export async function auditRows(request: APIRequestContext, filter: AuditFilter = {}): Promise<AuditEntry[]> {
  const a = api(request, await adminToken(request, AUDITOR))
  const out: AuditEntry[] = []
  let cursor: string | undefined
  for (let page = 0; page < 50; page++) {
    const query: Record<string, string | number> = { limit: PAGE }
    for (const [k, v] of Object.entries(filter)) if (v !== undefined) query[k] = v
    if (cursor !== undefined && cursor !== '') query['cursor'] = cursor
    const body = await a.getJson<{ entries?: AuditEntry[]; next_cursor?: string | null }>('/v1/admin/audit', query)
    out.push(...(body.entries ?? []))
    if (body.next_cursor === undefined || body.next_cursor === null || body.next_cursor === '') return out
    cursor = body.next_cursor
  }
  throw new Error('the audit log did not end after 50 pages of 200 rows: narrow the filter')
}

const idOf = (e: Pick<AuditEntry, 'id'>): bigint => BigInt(String(e.id))

/** The id of the newest row now (0 when the log is empty): the mark a spec takes before its action and passes as `after`. */
export async function auditMark(request: APIRequestContext): Promise<bigint> {
  const a = api(request, await adminToken(request, AUDITOR))
  const body = await a.getJson<{ entries?: AuditEntry[] }>('/v1/admin/audit', { limit: 50 })
  return (body.entries ?? []).reduce((max, e) => (idOf(e) > max ? idOf(e) : max), 0n)
}

export interface AuditExpectation {
  action: AuditAction
  /** the admin who acted: a tag of the cast, the fixture, or the admin's id */
  admin?: AdminTag | FixtureAdmin | { id: string }
  /** the user the row names as its target user: an id (`user('s').id`) */
  targetUser?: string
  /** the row's target id (a job id, a unit name, an account id) */
  targetId?: string
  /** a part of the reason, compared case-insensitively */
  reasonContains?: string
  /** `action` (a change) or `content_view` (a look at a user's content) */
  entryType?: 'action' | 'content_view'
  /** only rows after this mark count (`auditMark`) */
  after?: bigint
}

function adminId(a: NonNullable<AuditExpectation['admin']>): string {
  if (typeof a === 'string') return fixtureAdmin(a).id
  return a.id
}

/** The rows that match the expectation (server filters for the action and the user, the rest here). */
export async function auditMatches(request: APIRequestContext, want: AuditExpectation): Promise<AuditEntry[]> {
  const filter: AuditFilter = { action: want.action }
  if (want.targetUser !== undefined) filter.user_id = want.targetUser
  if (want.entryType !== undefined) filter.entry_type = want.entryType
  const wantAdmin = want.admin === undefined ? undefined : adminId(want.admin)
  if (wantAdmin !== undefined) filter.admin_id = wantAdmin
  const rows = await auditRows(request, filter)
  return rows.filter(
    (e) =>
      e.action === want.action &&
      (wantAdmin === undefined || e.admin?.id === wantAdmin) &&
      (want.targetUser === undefined || e.target_user?.id === want.targetUser) &&
      (want.targetId === undefined || e.target_id === want.targetId) &&
      (want.entryType === undefined || e.entry_type === want.entryType) &&
      (want.reasonContains === undefined || e.reason.toLowerCase().includes(want.reasonContains.toLowerCase())) &&
      (want.after === undefined || idOf(e) > want.after),
  )
}

const describeWant = (want: AuditExpectation): string =>
  `action '${want.action}'${want.admin === undefined ? '' : ` by admin ${typeof want.admin === 'string' ? `'${want.admin}'` : 'given'}`}${want.targetUser === undefined ? '' : ' on the given user'}${want.after === undefined ? '' : ` after mark ${want.after}`}`

/** Asserts that at least one row matches, and returns the matches (newest first). The failure names what was looked for and how many rows had the action at all. */
export async function expectAudit(request: APIRequestContext, want: AuditExpectation): Promise<AuditEntry[]> {
  const rows = await auditMatches(request, want)
  expect(rows.length, `the audit log has a row for ${describeWant(want)}`).toBeGreaterThan(0)
  return rows
}

/** Asserts that NO row matches (the control of an expectation: the action was refused, so it left no row; a read left none). */
export async function expectNoAudit(request: APIRequestContext, want: AuditExpectation): Promise<void> {
  const rows = await auditMatches(request, want)
  expect(rows.length, `the audit log has no row for ${describeWant(want)}`).toBe(0)
}

const EMAIL = /[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/

/** True when a row's details hold no address (decision 10: ids and counts only). A spec asserts it for every row it reads. */
export function detailsHoldNoAddress(e: Pick<AuditEntry, 'details'>): boolean {
  return !EMAIL.test(JSON.stringify(e.details ?? {}))
}
