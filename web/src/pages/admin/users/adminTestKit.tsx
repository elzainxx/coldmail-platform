// What the tests of the admin screens of the users and costs areas share (test files only: no app code imports this). A signed-in administrator on an aal2 session, the app rendered at a
// path of the admin area with a fake platform behind `fetch`, and fixtures of the shapes of Docs/admin-api.md.
import { screen } from '@testing-library/react'
import { vi } from 'vitest'
import type { AdminM3Detail, AdminUser, AdminUserDetail, LedgerEntry } from '../../../api/adminTypesUsers.ts'
import type { UnitCost } from '../../../api/adminTypesCosts.ts'
import { fakeClient, fakeGrant, jsonResponse, meOk, mockApi, renderApp, signInForTest } from '../../../test/helpers.tsx'

export const LEAK = 'LEAK-the-server-sentence'
export const REQUEST_ID = 'req_00000000000000000000000000000001'

export type Fetch = ReturnType<typeof mockApi>

/** Every call of the fake fetch with this method and path, as the URL and the init. */
export function requests(fn: Fetch, method: string, path: string) {
  return fn.mock.calls
    .map(([input, init]) => ({ url: new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, window.location.origin), init: init ?? {} }))
    .filter((c) => (c.init.method ?? 'GET').toUpperCase() === method && c.url.pathname === path)
}

export const bodyOf = (c: { init: RequestInit }): Record<string, unknown> => JSON.parse(String(c.init.body)) as Record<string, unknown>

/** The platform's error answer, with a server sentence that must never reach the screen. */
export function adminError(code: string, status: number, details?: Record<string, unknown>): Response {
  return jsonResponse({ error: { code, message: LEAK, request_id: REQUEST_ID, ...(details === undefined ? {} : { details }) } }, status)
}

/**
 * The app at `path`, signed in as an administrator whose session is aal2 (so the gate lets the page through), with `routes` behind fetch. `GET /v1/me` says is_admin unless `routes`
 * says otherwise. Waits for the page's one heading.
 */
export async function openAdmin(path: string, routes: Record<string, unknown>, heading: string | RegExp, isAdmin = true): Promise<Fetch> {
  await signInForTest(
    fakeClient({
      login: vi.fn(async () => fakeGrant({ aal: 'aal2', factors: [{ id: 'factor-1', type: 'totp', status: 'verified' }] })),
      me: vi.fn(async () => meOk()), // the platform says the second step is done (GET /session/me)
    }),
  )
  const fn = mockApi({ 'GET /v1/me': { email: 'admin@example.test', is_admin: isAdmin }, ...routes })
  renderApp(path)
  await screen.findByRole('heading', { level: 1, name: heading })
  return fn
}

export const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

// ---- fixtures ----

export function user(id: string, overrides: Partial<AdminUser> = {}): AdminUser {
  return {
    id,
    email: `${id}@example.test`,
    is_active: true,
    is_admin: false,
    created_at: '2026-11-20T10:00:00Z',
    balances: { m1: { available: 1200, reserved: 300 }, m2: { available: 40, reserved: 0 } },
    m3: { enabled: false, until: null, state: 'unknown' },
    active_jobs: 0,
    ...overrides,
  }
}

export function m3Detail(overrides: Partial<AdminM3Detail> = {}): AdminM3Detail {
  return { enabled: false, until: null, wanted: 'none', observed: 'unknown', converged: false, ...overrides }
}

export function detailOf(u: AdminUser, overrides: Partial<AdminUserDetail> = {}): AdminUserDetail {
  return { user: u, m3: m3Detail({ enabled: u.m3.enabled, until: u.m3.until }), recent_jobs: [], ...overrides }
}

export function ledgerEntry(id: number, overrides: Partial<LedgerEntry> = {}): LedgerEntry {
  return {
    id,
    module: 'm1',
    kind: 'grant',
    available_delta: 100,
    reserved_delta: 0,
    acting_admin: { id: 'admin-1', display_name: 'Ada Admin' },
    reason: 'welcome credits',
    created_at: '2026-11-21T09:30:00Z',
    ...overrides,
  }
}

export function unit(name: string, overrides: Partial<UnitCost> = {}): UnitCost {
  return {
    unit: name,
    module: name.startsWith('m2') ? 'm2' : 'm1',
    description: `What ${name} covers`,
    cost: 3,
    updated_at: '2026-11-01T08:00:00Z',
    changed_by: { id: 'admin-1', display_name: 'Ada Admin' },
    ...overrides,
  }
}
