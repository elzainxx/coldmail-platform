// The shapes of the module operations of the admin API (Docs/admin-api.md: "Module operations", "Module 1: nodes and dials (read-only)"). Typed from the document and the Go
// handlers (internal/adminapi/modules_*.go, internal/modops). Nothing here has a field for a credential: an account says `has_credential` and nothing else, and a dial whose
// name says it holds one arrives as the words "[set]" or "[unset]" (`hidden` true). A screen shows a word of these types only through the copy catalogue.

/** The three modules by their short names. */
export type ModuleId = 'm1' | 'm2' | 'm3'

/** The two modules with an operator API (module 1 has none). */
export type OperatedModule = 'm2' | 'm3'

// ---- health ----

export interface QueueCounts {
  queued: number
  assigned: number
  sending: number
  sent: number
  failed: number
  bounced: number
  cancelled: number
  waiting_for_capacity: number
}

export interface BoxCounts {
  active: number
  stale: number
  disabled: number
  oldest_active_heartbeat_age_sec?: number | null
}

export interface AccountCounts {
  healthy: number
  paused: number
  quarantined: number
  disabled: number
  at_daily_limit: number
}

export interface ModuleCondition {
  condition: string
  severity?: string
  since?: string
}

/** A module's own summary, reduced to counts and a few fixed words (modules 2 and 3 with an operator key). */
export interface AdminSummary {
  generated_at: string
  window_sec?: number
  dispatch: { paused: boolean; rung?: string; sends_last_window: number; send_rate_per_min: number }
  queue: QueueCounts
  boxes: BoxCounts
  accounts: AccountCounts
  active_conditions: ModuleCondition[]
  errors_last_window?: Record<string, number>
}

export interface ModuleHealthRow {
  module: ModuleId
  configured: boolean
  admin_configured: boolean
  healthz: { ok: boolean }
  readyz: { ready: boolean; checks: Record<string, boolean> }
  admin: AdminSummary | null
  /** the closed word of the first thing that failed, or null (never the module's own text) */
  error: string | null
}

export interface LoopsView {
  leader: { held: boolean; since?: string; decided: boolean }
  engine: {
    enabled: boolean
    running: boolean
    last_tick_at?: string
    ticks: number
    standby_ticks: number
    steps: number
    waits: number
    conflicts: number
    unexpected: number
    panics: number
    refused: number
  }
  entitlement_sync: {
    /** null before the first pass */
    unconverged: number | null
    last_run_at?: string
    last_expiry_at?: string
    last_reconcile_at?: string
    last_error?: string
    config_fault: boolean
  }
}

export interface ModulesHealth {
  modules: ModuleHealthRow[]
  /** null when this process reports no loops */
  loops: LoopsView | null
}

// ---- stuck jobs ----

export interface StuckJob {
  id: string
  user: { id: string; email: string }
  module: string
  status: string
  since: string
  last_progress_at: string | null
  idle_minutes: number
  idle_polls: number
  engine_flagged_at: string | null
}

export interface StuckJobsPage {
  items: StuckJob[]
  /** empty at the end */
  next_cursor: string
  threshold_minutes: number
}

// ---- accounts ----

/** The status flags of an account at one moment (the module's own words, as the platform reduces them). */
export interface AccountFlags {
  paused: boolean
  pause_reason?: string
  quarantined: boolean
  disabled: boolean
}

export interface ModuleAccount {
  id: string
  module: string
  user_id: string
  pool_id?: string
  host: string
  port: number
  from_address: string
  has_credential: boolean
  paused: boolean
  pause_reason?: string
  quarantined: boolean
  quarantine_reason?: string
  quarantined_at?: string
  disabled: boolean
  from_alignment?: string
  daily_limit: number
  sent_today: number
  status_score?: number
  last_success_at?: string
  last_failure_at?: string
  created_at: string
  updated_at?: string
}

export interface AccountsPage {
  items: ModuleAccount[]
  next_cursor: string
}

export interface AccountsQuery {
  user_id?: string
  pool_id?: string
  paused?: boolean
  quarantined?: boolean
  disabled?: boolean
  cursor?: string
  limit?: number
}

export const ACCOUNT_VERBS = ['quarantine', 'unquarantine', 'pause', 'unpause', 'disable', 'enable'] as const
export type AccountVerb = (typeof ACCOUNT_VERBS)[number]

export interface AccountActionResult {
  account: ModuleAccount
  /** true when the account already was as asked (a success that changed nothing) */
  already: boolean
}

export interface AccountEvent {
  id: string
  actor: string
  action: string
  from?: AccountFlags
  to?: AccountFlags
  reason?: string
  created_at: string
}

export interface AccountEventsPage {
  items: AccountEvent[]
  next_cursor: string
}

// ---- pools (module 2) ----

export interface ModulePool {
  id: string
  user_id: string
  kind: string
  owner_user_id?: string
  name: string
  routing_strategy: string
  fallback_pool_id?: string
  enabled: boolean
  account_count: number
  created_at: string
  updated_at?: string
}

export interface PoolsPage {
  items: ModulePool[]
  next_cursor: string
}

export interface PoolsQuery {
  kind?: string
  owner_user_id?: string
  enabled?: boolean
  cursor?: string
  limit?: number
}

// ---- config dials ----

/** The JSON a dial takes: a number, string, boolean, object, array or null. */
export type DialValue = unknown

export interface ConfigDial {
  key: string
  /** "[set]" or "[unset]" when `hidden` */
  value: DialValue
  default_value: DialValue
  value_type: string
  description: string
  updated_at?: string
  hidden: boolean
}

export interface ConfigList {
  items: ConfigDial[]
  next_cursor: string
}

export interface ConfigSaved {
  config: ConfigDial
}

// ---- module 1 (read only) ----

export interface M1Audit {
  at: string
  ok: boolean
  failed_checks: string[]
}

export interface M1Warmup {
  window_start: string
  used: number
  cap: number
  updated_at: string
  current: boolean
}

export interface M1Node {
  id: string
  label: string | null
  status: string
  enabled: boolean
  port25_open: boolean | null
  created_at: string
  registered_at: string | null
  promoted: boolean
  last_audit: M1Audit | null
  warmup: M1Warmup | null
}

export interface M1NodesView {
  nodes: M1Node[]
  /** the ids of the nodes whose status is quarantined or recovering */
  quarantined: string[]
  editable: boolean
  note: string
}

export interface M1ConfigView {
  items: unknown[]
  editable: boolean
  note: string
}
