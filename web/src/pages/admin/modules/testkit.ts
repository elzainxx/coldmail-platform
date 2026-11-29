// Helpers for the tests of the modules and break-glass screens (no app code imports this file): an admin who passed the second step, the requests a mocked API saw, and an API error.
import { vi } from 'vitest'
import type { FactorInfo, SessionClient } from '../../../auth/sessionClient.ts'
import type { RenderResult } from '@testing-library/react'
import { fakeClient, fakeGrant, jsonResponse, meOk, mockApi, renderApp, signInForTest } from '../../../test/helpers.tsx'

export const VERIFIED: FactorInfo[] = [{ id: 'factor-1', type: 'totp', status: 'verified' }]

export type Fetch = ReturnType<typeof mockApi>

/** A signed-in admin whose session is aal2 and has a verified factor; `mfaVerify` hands out a new aal2 session (a counter in the token tells one from another). */
export async function signInAdmin(overrides: Partial<SessionClient> = {}): Promise<SessionClient> {
  return signInForTest(
    fakeClient({
      login: vi.fn(async () => fakeGrant({ aal: 'aal2', factors: VERIFIED })),
      mfaVerify: vi.fn(async () => fakeGrant({ aal: 'aal2', factors: VERIFIED })),
      me: vi.fn(async () => meOk()), // the platform says the second step is done (GET /session/me)
      ...overrides,
    }),
  )
}

/** The whole app at an admin path, with `GET /v1/me` saying the person is an admin, and the given routes mocked. */
export async function openAdmin(path: string, routes: Record<string, unknown>, client?: Partial<SessionClient>): Promise<{ fn: Fetch; client: SessionClient; view: RenderResult }> {
  const signed = await signInAdmin(client)
  const fn = mockApi({ 'GET /v1/me': { email: 'admin@example.test', is_admin: true }, ...routes })
  const view = renderApp(path)
  return { fn, client: signed, view }
}

export interface Seen {
  method: string
  path: string
  query: URLSearchParams
  body: Record<string, unknown> | null
  headers: Record<string, string>
}

/** Every request the mocked fetch has seen so far, in order. */
export function seen(fn: Fetch): Seen[] {
  return fn.mock.calls.map(([input, init]) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, window.location.origin)
    const i = init ?? {}
    const raw = typeof i.body === 'string' ? i.body : null
    return {
      method: (i.method ?? 'GET').toUpperCase(),
      path: url.pathname,
      query: url.searchParams,
      body: raw === null ? null : (JSON.parse(raw) as Record<string, unknown>),
      headers: (i.headers ?? {}) as Record<string, string>,
    }
  })
}

export const requests = (fn: Fetch, method: string, path: string): Seen[] => seen(fn).filter((r) => r.method === method && r.path === path)

export const LEAK = 'LEAK-the-server-sentence'

/** An error answer in the platform's envelope; the message is a canary a screen must never show. */
export function apiError(code: string, status: number, details?: Record<string, unknown>): Response {
  return jsonResponse({ error: { code, message: LEAK, request_id: 'req_00000000000000000000000000000001', ...(details === undefined ? {} : { details }) } }, status)
}
