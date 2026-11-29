// The shapes of the administrator management routes of the admin API (Docs/admin-api.md, "Administrators and their enrolment"), of the test alert and of the break-glass watch.
// Typed from the document and the Go handlers (internal/adminapi/admins.go, alerts.go). A code appears in exactly the answers that make one (`enrolment.code`) and nowhere else.

/** One administrator as the list and the answers show them. It carries no code and no hash. */
export interface AdminEntry {
  id: string
  display_name: string
  email: string
  active: boolean
  /** a registered, verified authenticator exists */
  has_factor: boolean
  /** a live enrolment code is waiting to be used */
  enrolment_pending: boolean
  /** live sessions (not revoked, not past their end) */
  sessions: number
  created_at: string
  disabled_at: string | null
}

export interface AdminsList {
  admins: AdminEntry[]
}

/** An enrolment code as the one answer that made it shows it: shown ONCE, never again by anything (the screen's box holds it, then forgets it). */
export interface IssuedEnrolment {
  code: string
  expires_at: string
}

export interface CreateAdminBody {
  user_id: string
  display_name?: string
  reason: string
}

export interface CreateAdminResult {
  admin: AdminEntry
  /** true when a deactivated administrator was switched on again (their authenticator and sessions were removed) */
  reactivated: boolean
  enrolment: IssuedEnrolment
}

export interface IssueCodeResult {
  admin: AdminEntry
  enrolment: IssuedEnrolment
  factors_removed: number
  sessions_revoked: number
}

export interface DeactivateResult {
  admin: AdminEntry
  sessions_revoked: number
}

// ---- the test alert ----

/** How a test alert will be delivered: to the webhook, or only to this instance's log (no address configured). */
export type AlertDelivery = 'webhook' | 'log_only'

export interface TestAlertResult {
  queued: boolean
  delivery: AlertDelivery
  /** only when `queued` is false: `queue_full` (the receiver is stuck) or `closed` (the process is shutting down) */
  reason?: string
}

// ---- the break-glass watch ----

export type BreakGlassState = 'on' | 'off' | 'unknown'

/** The watch of module 3's credential reveal route. `unknown` is never `off`: no probe has answered, or module 3 could not be reached. */
export interface BreakGlassWatch {
  state: BreakGlassState
  /** when the state began (null before the first probe) */
  since: string | null
  /** only in the health answer */
  last_probe?: string | null
}

export interface AdminMe {
  admin: { id: string; display_name: string }
  aal: string
  break_glass: BreakGlassWatch
}
