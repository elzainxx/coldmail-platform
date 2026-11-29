// Builders and helpers for the tests of the monitoring, audit and impersonation screens (no app code imports this file).
import { act } from '@testing-library/react'
import { vi } from 'vitest'
import type { AdminImpersonation, AdminJob, AdminJobCounts, AdminJobEvent } from '../../../api/adminTypesMonitor.ts'
import type { AuditEntry } from '../../../api/adminTypesAudit.ts'
import type { SessionClient } from '../../../auth/sessionClient.ts'
import { fakeClient, fakeGrant, meOk, type mockApi } from '../../../test/helpers.tsx'
import { jobId } from '../../jobs/fixtures.ts'

export { jobId }

/** A client of the /session routes whose sign in lands at aal2 with a verified TOTP factor: an administrator who has passed the second step. */
export function adminClient(): SessionClient {
  return fakeClient({ login: vi.fn(async () => fakeGrant({ aal: 'aal2', factors: [{ id: 'factor-1', type: 'totp', status: 'verified' }] })), me: vi.fn(async () => meOk()) })
}

/** The answer of GET /v1/me for an administrator (the admin gate reads `is_admin`). */
export const ADMIN_ME = { 'GET /v1/me': { email: 'root@example.test', is_admin: true } }

export const ANN = { id: '11111111-1111-4111-8111-111111111111', email: 'ann@example.test' }
export const BOB = { id: '22222222-2222-4222-8222-222222222222', email: 'bob@example.test' }

export function makeCounts(over: Partial<AdminJobCounts> = {}): AdminJobCounts {
  return { rows: 40, units: 40, results: 12, results_capped: false, ...over }
}

export function makeAdminJob(over: Partial<AdminJob> = {}): AdminJob {
  return {
    id: jobId(1),
    user: ANN,
    module: 'm2',
    kind: 'send',
    status: 'running',
    paused_from: null,
    scheduled_start: null,
    confirmed_at: '2026-12-01T09:01:00Z',
    started_at: '2026-12-01T09:02:00Z',
    finished_at: null,
    cancel_requested_at: null,
    content_cleared_at: null,
    created_at: '2026-12-01T08:59:00Z',
    updated_at: '2026-12-01T09:05:00Z',
    counts: makeCounts(),
    ...over,
  }
}

export function makeAdminEvent(id: number, over: Partial<AdminJobEvent> = {}): AdminJobEvent {
  return {
    id,
    kind: 'transition',
    from_status: 'confirmed',
    to_status: 'running',
    actor_kind: 'engine',
    acting_admin: null,
    reason: 'SERVER-WORDS-NEVER-SHOWN',
    created_at: '2026-12-01T09:02:00Z',
    ...over,
  }
}

export function makeAuditEntry(id: number, over: Partial<AuditEntry> = {}): AuditEntry {
  return {
    id,
    admin: { id: '99999999-9999-4999-8999-999999999999', display_name: 'Root Admin' },
    entry_type: 'action',
    action: 'credits.grant',
    target_type: 'user',
    target_id: ANN.id,
    target_user: ANN,
    reason: 'welcome credits',
    details: { module: 'm1', amount: 500 },
    created_at: '2026-12-01T09:05:07Z',
    ...over,
  }
}

export function makeImpersonation(over: Partial<AdminImpersonation> = {}, minutes = 30): AdminImpersonation {
  return { id: '33333333-3333-4333-8333-333333333333', user: ANN, expires_at: new Date(Date.now() + minutes * 60_000).toISOString(), ...over }
}

type FetchMock = ReturnType<typeof mockApi>

/** The calls the app made to a route (method and path, no query). */
export function callsTo(fetchMock: FetchMock, method: string, path: string): Array<[string, RequestInit]> {
  return (fetchMock.mock.calls as Array<[string, RequestInit]>).filter(([url, init]) => (init?.method ?? 'GET') === method && new URL(url, 'http://app.test').pathname === path)
}

/** The query string of a call, as a plain object. */
export function queryOf(call: [string, RequestInit]): Record<string, string> {
  return Object.fromEntries(new URL(call[0], 'http://app.test').searchParams)
}

/** The JSON body a call sent. */
export function bodyOf(call: [string, RequestInit]): unknown {
  return JSON.parse(String(call[1].body))
}

/** The value of a header of a call (the client sends a plain object). */
export function headerOf(call: [string, RequestInit], name: string): string | undefined {
  return (call[1].headers as Record<string, string> | undefined)?.[name]
}

/** Let what is waiting (the answers of the mocked API, the effects they cause) happen, and `ms` of fake time pass. */
export async function advance(ms = 0): Promise<void> {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })
}

export function setHidden(hidden: boolean): void {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}
