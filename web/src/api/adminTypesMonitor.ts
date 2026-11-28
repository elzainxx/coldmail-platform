// The shapes of the admin API's monitoring routes and of the impersonation routes (Docs/admin-api.md: "Jobs, content views and acting for a user" and "Read-only impersonation").
// Typed from the document and the handlers (internal/adminapi/monitor.go, content.go, impersonation.go). A list answers `next_cursor` as an empty string at the end (the user API's lists answer null).

export type AdminModuleId = 'm1' | 'm2' | 'm3'

export interface AdminJobUser {
  id: string
  email: string
}

/** What a job holds and how far it is. `results` is counted at most up to a cap (10,000 in the list, 100,000 in the detail): `results_capped` says the number stopped there. `by_state` and `charged` are the detail's only. */
export interface AdminJobCounts {
  rows: number
  units: number
  results: number
  results_capped: boolean
  by_state?: Record<string, number>
  charged?: number
}

export interface AdminJob {
  id: string
  user: AdminJobUser
  module: string
  /** `verify` (module 1) or `send` (modules 2 and 3) */
  kind: string
  status: string
  paused_from: string | null
  scheduled_start: string | null
  confirmed_at: string | null
  started_at: string | null
  finished_at: string | null
  cancel_requested_at: string | null
  content_cleared_at: string | null
  created_at: string
  updated_at: string
  counts: AdminJobCounts
}

export interface AdminJobList {
  jobs: AdminJob[]
  /** empty at the end */
  next_cursor: string
}

export interface AdminJobsQuery {
  user_id?: string
  module?: string
  status?: string
  q?: string
  cursor?: string
  limit?: number
}

export interface AdminNamedAdmin {
  id: string
  display_name: string
}

/** An event of a job's history. `reason` is the platform's own log text: it is never shown. */
export interface AdminJobEvent {
  id: number
  kind: string
  from_status: string | null
  to_status: string | null
  actor_kind: string
  acting_admin: AdminNamedAdmin | null
  reason: string
  created_at: string
}

export interface AdminJobDetail {
  job: AdminJob
  events: AdminJobEvent[]
  /** the answer holds the newest 500 events and says there were more */
  events_truncated: boolean
}

export interface AdminJobEnvelope {
  job: AdminJob
}

/** One line of a job's list and what became of it (content: an address). */
export interface AdminJobItem {
  ordinal: number
  email: string
  outcome: string
  charge: string | null
  decision: string | null
}

export interface AdminItemsPage {
  items: AdminJobItem[]
  next_cursor: string
}

export interface AdminContentTemplate {
  subject: string
  html: string
  text: string
}

export interface AdminJobContent {
  window: { open: boolean; expires_at: string | null }
  template: AdminContentTemplate | null
  merge_fields: string[]
}

/** A rendered message: `{open:false}` once the retention window has closed. */
export type AdminJobMessage = { open: true; subject: string; html: string; text: string } | { open: false }

export type AdminJobAction = 'cancel' | 'pause' | 'resume'

// ---- impersonation ----

export interface AdminImpersonation {
  id: string
  user: AdminJobUser
  /** the database's clock, RFC 3339 */
  expires_at: string
}

export interface AdminImpersonationEnvelope {
  impersonation: AdminImpersonation
}

export interface AdminCurrentImpersonation {
  impersonation: AdminImpersonation | null
}

export interface AdminImpersonationEnded {
  ended: boolean
}
