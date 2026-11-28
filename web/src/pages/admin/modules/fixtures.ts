// Builders of the admin API's answers for the tests of the modules and break-glass screens (no app code imports this file). Each takes the members the test cares about.
import type {
  AccountEvent,
  ConfigDial,
  LoopsView,
  M1Node,
  ModuleAccount,
  ModuleHealthRow,
  ModulePool,
  ModulesHealth,
  StuckJob,
} from '../../../api/adminTypesModules.ts'

export const ACCOUNT_ID = '0a000000-0000-4000-8000-000000000001'
export const ACCOUNT_ID_2 = '0a000000-0000-4000-8000-000000000002'
export const OWNER_ID = '0c000000-0000-4000-8000-000000000001'
export const POOL_ID = '0d000000-0000-4000-8000-000000000001'

export function makeRow(module: 'm1' | 'm2' | 'm3', over: Partial<ModuleHealthRow> = {}): ModuleHealthRow {
  const operated = module !== 'm1'
  return {
    module,
    configured: true,
    admin_configured: operated,
    healthz: { ok: true },
    readyz: { ready: true, checks: module === 'm1' ? { db: true, pepper: true, queue: true } : { db: true, singleton_lock: true } },
    admin: operated
      ? {
          generated_at: '2026-12-01T09:00:00Z',
          window_sec: 300,
          dispatch: { paused: false, rung: 'serving', sends_last_window: 42, send_rate_per_min: 8.4 },
          queue: { queued: 5, assigned: 1, sending: 2, sent: 30, failed: 1, bounced: 0, cancelled: 0, waiting_for_capacity: 3 },
          boxes: { active: 2, stale: 0, disabled: 1, oldest_active_heartbeat_age_sec: 12 },
          accounts: { healthy: 7, paused: 1, quarantined: 2, disabled: 0, at_daily_limit: 1 },
          active_conditions: [{ condition: 'queue_backlog', severity: 'warning', since: '2026-12-01T08:00:00Z' }],
        }
      : null,
    error: null,
    ...over,
  }
}

export function makeLoops(over: Partial<LoopsView> = {}): LoopsView {
  return {
    leader: { held: true, since: '2026-12-01T07:00:00Z', decided: true },
    engine: { enabled: true, running: true, last_tick_at: '2026-12-01T08:59:00Z', ticks: 120, standby_ticks: 0, steps: 40, waits: 11, conflicts: 0, unexpected: 0, panics: 0, refused: 0 },
    entitlement_sync: { unconverged: 0, last_run_at: '2026-12-01T08:58:00Z', last_expiry_at: '2026-12-01T08:58:00Z', last_reconcile_at: '2026-12-01T08:57:00Z', config_fault: false },
    ...over,
  }
}

export function makeHealth(over: Partial<ModulesHealth> = {}): ModulesHealth {
  return { modules: [makeRow('m1'), makeRow('m2'), makeRow('m3')], loops: makeLoops(), ...over }
}

export function makeStuck(over: Partial<StuckJob> = {}): StuckJob {
  return {
    id: '0b000000-0000-4000-8000-000000000001',
    user: { id: OWNER_ID, email: 'owner@example.test' },
    module: 'm2',
    status: 'running',
    since: '2026-12-01T06:00:00Z',
    last_progress_at: '2026-12-01T06:10:00Z',
    idle_minutes: 170,
    idle_polls: 12,
    engine_flagged_at: null,
    ...over,
  }
}

export function makeAccount(over: Partial<ModuleAccount> = {}): ModuleAccount {
  return {
    id: ACCOUNT_ID,
    module: 'm2',
    user_id: OWNER_ID,
    pool_id: POOL_ID,
    host: 'smtp.example.test',
    port: 587,
    from_address: 'sender@example.test',
    has_credential: true,
    paused: false,
    quarantined: false,
    disabled: false,
    daily_limit: 500,
    sent_today: 20,
    created_at: '2026-11-01T10:00:00Z',
    ...over,
  }
}

export function makeEvent(over: Partial<AccountEvent> = {}): AccountEvent {
  return { id: 'e1', actor: 'admin', action: 'quarantine', from: { paused: false, quarantined: false, disabled: false }, to: { paused: false, quarantined: true, disabled: false }, reason: 'checking it', created_at: '2026-12-01T09:00:00Z', ...over }
}

export function makePool(over: Partial<ModulePool> = {}): ModulePool {
  return {
    id: POOL_ID,
    user_id: '00000000-0000-0000-0000-000000000000',
    kind: 'shared',
    name: 'Main pool',
    routing_strategy: 'round_robin',
    enabled: true,
    account_count: 4,
    created_at: '2026-11-01T10:00:00Z',
    ...over,
  }
}

export function makeDial(over: Partial<ConfigDial> = {}): ConfigDial {
  return { key: 'daily_limit_default', value: 500, default_value: 500, value_type: 'integer', description: 'Default daily limit of an account', hidden: false, ...over }
}

export function makeNode(over: Partial<M1Node> = {}): M1Node {
  return {
    id: 'node-1',
    label: 'First node',
    status: 'active',
    enabled: true,
    port25_open: true,
    created_at: '2026-10-01T10:00:00Z',
    registered_at: '2026-11-30T10:00:00Z',
    promoted: true,
    last_audit: { at: '2026-12-01T08:00:00Z', ok: true, failed_checks: [] },
    warmup: { window_start: '2026-12-01T00:00:00Z', used: 30, cap: 100, updated_at: '2026-12-01T08:30:00Z', current: true },
    ...over,
  }
}
