// Builders of module 1's console answers for the tests (no app code imports this file). Each takes the members the test cares about.
import type { M1AuditEntry, M1ConsoleNode, M1Dial, M1Operation } from '../../../../api/adminTypesM1.ts'

export function makeM1Node(over: Partial<M1ConsoleNode> = {}): M1ConsoleNode {
  return {
    id: 'node-a',
    label: 'First node',
    state: 'active',
    status: 'active',
    configured: true,
    registered: true,
    configured_enabled: true,
    drained: false,
    drained_reason: null,
    drained_at: null,
    drained_by: null,
    quarantine: { active: false, source: null, reason: null, at: null, by: null },
    port25_open: true,
    registered_at: '2026-11-29T08:00:00Z',
    promoted: true,
    last_audit: { at: '2026-11-29T09:00:00Z', green: true, failed: [], reaudit_pending: false, reaudit_requested_at: null },
    eligibility: { eligible: true, blocked_by: null },
    warmup: { window_start: '2026-11-29T00:00:00Z', count: 12, cap: 50, current: true, cap_override: null, global_cap: 50, effective_cap: 50, ceiling: 5000 },
    updated_at: '2026-11-29T09:00:00Z',
    ...over,
  }
}

/** A node an operator drained. */
export function drainedNode(over: Partial<M1ConsoleNode> = {}): M1ConsoleNode {
  return makeM1Node({
    state: 'drained',
    drained: true,
    drained_reason: 'disk is failing',
    drained_at: '2026-11-29T10:00:00Z',
    drained_by: 'Ada',
    eligibility: { eligible: false, blocked_by: 'drained' },
    ...over,
  })
}

/** A node an operator holds in quarantine. */
export function heldNode(over: Partial<M1ConsoleNode> = {}): M1ConsoleNode {
  return makeM1Node({
    state: 'quarantined',
    quarantine: { active: true, source: 'operator', reason: 'looks wrong', at: '2026-11-29T10:30:00Z', by: 'Ada' },
    eligibility: { eligible: false, blocked_by: 'operator_quarantine' },
    ...over,
  })
}

/** A node module 1 quarantined itself (its health checks): no hold an operator can lift. */
export function sickNode(over: Partial<M1ConsoleNode> = {}): M1ConsoleNode {
  return makeM1Node({
    id: 'node-b',
    label: null,
    state: 'quarantined',
    status: 'quarantined',
    port25_open: false,
    promoted: false,
    quarantine: { active: true, source: 'health', reason: null, at: null, by: null },
    last_audit: { at: '2026-11-29T08:50:00Z', green: false, failed: ['ptr', 'dns', 'something_new'], reaudit_pending: false, reaudit_requested_at: null },
    eligibility: { eligible: false, blocked_by: 'audit_red' },
    ...over,
  })
}

/** A node in module 1's configuration that has not registered yet. */
export function unregisteredNode(over: Partial<M1ConsoleNode> = {}): M1ConsoleNode {
  return makeM1Node({
    id: 'node-c',
    label: null,
    state: 'unregistered',
    status: null,
    registered: false,
    port25_open: null,
    registered_at: null,
    promoted: false,
    last_audit: { at: null, green: null, failed: [], reaudit_pending: false, reaudit_requested_at: null },
    eligibility: { eligible: false, blocked_by: 'not_active' },
    warmup: { window_start: null, count: 0, cap: 0, current: false, cap_override: null, global_cap: 50, effective_cap: 50, ceiling: 5000 },
    updated_at: null,
    ...over,
  })
}

export function makeOperation(over: Partial<M1Operation> = {}): M1Operation {
  return {
    id: '018f0000-0000-7000-8000-000000000001',
    action: 'node.drain',
    target: 'node-a',
    at: '2026-11-29T10:00:01Z',
    outcome: 'applied',
    replayed: false,
    before: { drained: false },
    after: { drained: true },
    ...over,
  }
}

export function makeM1Dial(over: Partial<M1Dial> = {}): M1Dial {
  return {
    key: 'queue_drain_batch_size',
    env: 'TM_QUEUE_DRAIN_BATCH_SIZE',
    value: 10,
    default_value: 10,
    env_value: 10,
    env_set: false,
    value_type: 'integer',
    source: 'env',
    reloadable: true,
    restart_reason: null,
    secret: false,
    description: 'How many work items one drain tick leases.',
    constraint: 'integer > 0',
    allowed: [],
    override: null,
    updated_at: null,
    hidden: false,
    ...over,
  }
}

export function makeAuditEntry(over: Partial<M1AuditEntry> = {}): M1AuditEntry {
  return {
    id: '018f0000-0000-7000-8000-000000000002',
    at: '2026-11-29T10:00:01Z',
    action: 'node.drain',
    target: 'node-a',
    requested_by: 'Ada',
    requested_by_id: '0a000000-0000-4000-8000-000000000009',
    reason: 'disk is failing',
    request_id: null,
    idempotency_key: null,
    operator_key_id: null,
    outcome: 'applied',
    before: { drained: false },
    after: { drained: true },
    ...over,
  }
}
