// The shapes of the admin API's audit log routes (Docs/admin-api.md: `GET /v1/admin/audit` and `GET /v1/admin/audit.csv`).

export interface AuditAdmin {
  id: string
  display_name: string
}

export interface AuditTargetUser {
  id: string
  email: string
}

/** One row of the append-only log. `details` is what the action wrote: ids, counts and fixed words (its exact shape differs by action, so the screen never assumes one). */
export interface AuditEntry {
  id: number
  admin: AuditAdmin
  entry_type: string
  action: string
  target_type: string
  target_id: string
  target_user: AuditTargetUser | null
  reason: string
  details: unknown
  created_at: string
}

export interface AuditPage {
  entries: AuditEntry[]
  /** empty at the end */
  next_cursor: string
}

/** The filters of the log and of its export (the same six). `from` is inclusive and `to` exclusive, both RFC 3339. */
export interface AuditFilters {
  admin_id?: string
  user_id?: string
  action?: string
  entry_type?: string
  from?: string
  to?: string
}

export interface AuditQuery extends AuditFilters {
  cursor?: string
  limit?: number
}

/** The part of a user of `GET /v1/admin/users` that the audit screen reads (it turns an address typed in the filter into the id the log filters by). */
export interface AuditUserLookup {
  users: Array<{ id: string; email: string }>
  next_cursor: string
}
