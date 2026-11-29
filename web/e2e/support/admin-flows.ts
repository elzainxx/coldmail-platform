// Small helpers the two admin API specs of chunk C13 share (admin-access.spec.ts, admin-actions-audit.spec.ts): what a token says about its holder, and the audit rows that came after a mark.
//
// NOTHING HERE PRINTS A TOKEN, AN ADDRESS OR A DETAILS OBJECT. `claimsOf` reads a token's payload for a boolean to be asserted (its assurance level, its subject); the payload is never returned to a message.
import type { APIRequestContext } from '@playwright/test'
import { adminToken, api } from './admin.ts'
import type { AuditEntry, AuditFilter } from './audit.ts'

/** The claims of an access token a spec needs (the payload is read, never verified: the platform verifies tokens, this only says what the token claims). */
export interface TokenClaims {
  aal?: string
  sub?: string
  /** the authentication methods used, each with the time it happened (a TOTP entry is a verified second step) */
  amr?: Array<{ method: string; timestamp: number }>
  /** when the token ends, in seconds since the epoch */
  exp?: number
}

export function claimsOf(token: string): TokenClaims {
  const payload = token.split('.')[1]
  if (payload === undefined || payload === '') throw new Error('the token has no payload: it is not a three-part token')
  return JSON.parse(Buffer.from(payload, 'base64url').toString('utf8')) as TokenClaims
}

/** The query of a filter, without its undefined members. */
function queryOf(filter: AuditFilter): Record<string, string | number> {
  const q: Record<string, string | number> = {}
  for (const [k, v] of Object.entries(filter)) if (v !== undefined) q[k] = v
  return q
}

const idOf = (e: Pick<AuditEntry, 'id'>): bigint => BigInt(String(e.id))

/**
 * The audit rows written after the mark (`auditMark`), NEWEST first, read as admin `b`: one page of 200, which is far more than the rows of one test. A page that is full and still newer than the mark is an
 * error that says so (a spec that wrote that many rows must narrow its filter), never a silently short answer.
 */
export async function rowsAfter(request: APIRequestContext, mark: bigint, filter: AuditFilter = {}): Promise<AuditEntry[]> {
  const reader = api(request, await adminToken(request, 'b'))
  const body = await reader.getJson<{ entries?: AuditEntry[] }>('/v1/admin/audit', { ...queryOf(filter), limit: 200 })
  const entries = body.entries ?? []
  const newer = entries.filter((e) => idOf(e) > mark)
  if (entries.length === 200 && newer.length === 200) throw new Error('more than 200 audit rows came after the mark: narrow the filter')
  return newer
}

/**
 * The audit rows written after the mark, minus the one kind the platform writes on its own clock: `impersonation.end` with `ended_by` `expired` (a read-only view that ran out is closed by a periodic
 * sweep and by the next call of its admin, at any moment, so an earlier spec's window may end while a later spec is counting). A count of "no row at all" is a count of these rows.
 */
export async function rowsAfterExceptExpiry(request: APIRequestContext, mark: bigint, filter: AuditFilter = {}): Promise<AuditEntry[]> {
  return (await rowsAfter(request, mark, filter)).filter((e) => !(e.action === 'impersonation.end' && e.details['ended_by'] === 'expired'))
}
