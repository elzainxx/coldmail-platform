// The shapes of module 1's console (Docs/admin-api.md, "Module 1: nodes and dials"): its nodes, its operations, its dials and its own audit. Typed from the document and the Go
// handlers (internal/adminapi/modules_m1.go, internal/modops). The types have no member for a node's address, a token, an audit's own text or a key: the platform copies member by
// member and module 1 sends none of them. A dial whose name says it holds a credential or an address arrives as the words "[set]" or "[unset]" (`hidden` true).

/** The word an operator reads for a node: one of these (anything else is read as "another state"). */
export const M1_NODE_STATES = ['drained', 'quarantined', 'recovering', 'active', 'provisioning', 'unregistered'] as const

/** What stops a node from taking a new SMTP check right now (module 1's closed set; null when nothing does). */
export const M1_BLOCKED_BY = ['config_disabled', 'drained', 'operator_quarantine', 'not_active', 'never_audited', 'audit_red', 'port25_closed', 'egress_ip_mismatch', 'audit_stale'] as const

/** What a node's last audit failed on (closed set; never the audit's own text). */
export const M1_AUDIT_FAILURES = ['dns', 'ptr', 'resolver', 'probe_guard', 'other'] as const

export interface M1Quarantine {
  active: boolean
  /** `operator`: a hold set through this console, with its reason, time and `by`; `health`: module 1's own quarantine (it records neither why nor when) */
  source: 'operator' | 'health' | null
  reason: string | null
  at: string | null
  by: string | null
}

export interface M1LastAudit {
  at: string | null
  /** true: green, false: red, null: never audited */
  green: boolean | null
  failed: string[]
  reaudit_pending: boolean
  reaudit_requested_at: string | null
}

export interface M1Eligibility {
  eligible: boolean
  blocked_by: string | null
}

export interface M1WarmupState {
  window_start: string | null
  /** checks used in the newest window, and the cap that window was written with */
  count: number
  cap: number
  /** the newest window is today's (UTC) */
  current: boolean
  /** the node's own daily cap; null: it follows the global dial */
  cap_override: number | null
  global_cap: number
  /** what applies; 0: warm-up is not enforced */
  effective_cap: number
  /** module 1's hard limit, which this console cannot move */
  ceiling: number
}

export interface M1ConsoleNode {
  id: string
  label: string | null
  state: string
  status: string | null
  configured: boolean
  registered: boolean
  configured_enabled: boolean | null
  drained: boolean
  drained_reason: string | null
  drained_at: string | null
  drained_by: string | null
  quarantine: M1Quarantine
  port25_open: boolean | null
  registered_at: string | null
  promoted: boolean
  last_audit: M1LastAudit
  eligibility: M1Eligibility
  warmup: M1WarmupState
  updated_at: string | null
}

export interface M1NodeList {
  items: M1ConsoleNode[]
  next_cursor: string
}

/** The five moves of a node that take only a reason. */
export const M1_NODE_VERBS = ['drain', 'undrain', 'quarantine', 'unquarantine', 'reaudit'] as const
export type M1NodeVerb = (typeof M1_NODE_VERBS)[number]

/** Module 1's own record of one move: what it did, and the governed state before and after. */
export interface M1Operation {
  /** module 1's audit row; null (and `at` with it) when the outcome is `unchanged` */
  id: string | null
  action: string
  target: string
  at: string | null
  outcome: 'applied' | 'unchanged'
  replayed: boolean
  before: unknown
  after: unknown
}

export interface M1NodeMoved {
  node: M1ConsoleNode
  operation: M1Operation
}

export interface M1DialOverride {
  set_by: string
  set_by_id: string
  set_at: string
  reason: string
  audit_id: string | null
}

export interface M1Dial {
  key: string
  env: string
  /** "[set]" or "[unset]" when `hidden` */
  value: unknown
  default_value: unknown
  env_value: unknown
  env_set: boolean
  value_type: string
  /** `override` while an operator's override is in force, else `env` (the boot configuration) */
  source: 'env' | 'override'
  /** false: a restart is the only way to change the dial, and `restart_reason` says why in one sentence */
  reloadable: boolean
  restart_reason: string | null
  secret: boolean
  description: string
  constraint: string
  /** the accepted words of an enumerated dial; [] for every other dial */
  allowed: string[]
  override: M1DialOverride | null
  updated_at: string | null
  hidden: boolean
}

export interface M1DialList {
  items: M1Dial[]
  next_cursor: string
}

export interface M1DialMoved {
  config: M1Dial
  operation: M1Operation
}

/** The nine actions of module 1's own audit. */
export const M1_AUDIT_ACTIONS = [
  'node.drain',
  'node.undrain',
  'node.quarantine',
  'node.unquarantine',
  'node.reaudit',
  'node.warmup_cap.set',
  'node.warmup_cap.clear',
  'config.set',
  'config.clear',
] as const

/** One row of module 1's own audit, newest first. */
export interface M1AuditEntry {
  id: string
  at: string
  action: string
  target: string
  requested_by: string
  requested_by_id: string
  reason: string
  request_id: string | null
  idempotency_key: string | null
  operator_key_id: string | null
  outcome: string
  before: unknown
  after: unknown
}

export interface M1AuditPage {
  items: M1AuditEntry[]
  next_cursor: string
}

export interface M1AuditQuery {
  action?: string
  target?: string
  cursor?: string
  limit?: number
}
