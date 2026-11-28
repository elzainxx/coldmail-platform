// The shapes of the admin API's users, credits, module 3 and ledger routes, typed from Docs/admin-api.md ("Users, credits, module 3, unit costs and the audit log").
// A list answers `next_cursor` as an empty string at its end (the user API's lists use null): the screens read both with `hasMore` below.

/** The two modules that hold credits (module 3 holds none: the API refuses it with `not_metered`). */
export type CreditModule = 'm1' | 'm2'

export interface AdminCreditBalance {
  available: number
  reserved: number
}

/** The state module 3 was last SEEN in. The platform never reports one it did not see. */
export type M3Seen = 'active' | 'suspended' | 'unknown'

/** What the platform WANTS module 3 to be in (`none`: the user never had an entitlement). */
export type M3Wanted = 'active' | 'suspended' | 'none'

export interface AdminUserM3Summary {
  /** true only while the entitlement is in force by the database's clock */
  enabled: boolean
  until: string | null
  state: M3Seen
}

export interface AdminUser {
  id: string
  email: string
  is_active: boolean
  is_admin: boolean
  created_at: string
  balances: { m1: AdminCreditBalance; m2: AdminCreditBalance }
  m3: AdminUserM3Summary
  active_jobs: number
}

export interface AdminUsersPage {
  users: AdminUser[]
  next_cursor: string | null
}

export interface AdminM3Detail {
  enabled: boolean
  until: string | null
  wanted: M3Wanted
  observed: M3Seen
  /** module 3 was seen in the wanted state at the wanted version (the platform's own definition) */
  converged: boolean
}

export interface AdminRecentJob {
  id: string
  module: string
  status: string
  created_at: string
}

export interface AdminUserDetail {
  user: AdminUser
  m3: AdminM3Detail
  recent_jobs: AdminRecentJob[]
}

export interface AdminNamed {
  id: string
  display_name: string
}

/** The kinds of ledger row: the money ones, the adjustment, and module 3's three events (module `m3`, deltas 0). */
export type LedgerKind = 'grant' | 'reserve' | 'charge' | 'release' | 'adjustment' | 'm3_enable' | 'm3_disable' | 'm3_expire'

export interface LedgerEntry {
  id: number
  module: string
  kind: string
  available_delta: number
  reserved_delta: number
  acting_admin: AdminNamed | null
  reason: string
  created_at: string
}

export interface LedgerPage {
  entries: LedgerEntry[]
  next_cursor: string | null
}

export interface CreditBody {
  module: CreditModule
  amount: number
  reason: string
  /** a retry of the same request (a lost answer, a second click) carries the same key and is a replay, never a second entry */
  idempotency_key?: string
}

export interface CreditResult {
  entry: LedgerEntry
  balance: AdminCreditBalance
}

export interface M3EnableBody {
  /** an RFC 3339 instant in the future, at most 365 days ahead; absent for no end date */
  until?: string
  reason: string
}

export interface M3SyncRow {
  id: string
  email: string
  enabled: boolean
  until: string | null
  wanted: M3Wanted
  observed: M3Seen
  converged: boolean
}

export interface M3SyncPage {
  users: M3SyncRow[]
  next_cursor: string | null
}

export interface ListUsersQuery {
  q?: string
  cursor?: string
  limit?: number
}

/** True when a list's answer has another page: the admin API ends a list with an empty string, and a null or a missing member means the same. */
export function hasMore(next: string | null | undefined): next is string {
  return typeof next === 'string' && next !== ''
}
