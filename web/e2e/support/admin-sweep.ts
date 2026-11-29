// The sweep of the admin API as the specs run it (Phase 7, chunk C13; shared since Phase 8 by admin-access.spec.ts and admin-enrolment.spec.ts): every request of the route table (support/admin-contract.ts), with one
// credential or none, and a judge of what each answer should have been. No assertion message built from it carries a token, an address or a body: a failure names the method, the ROW of the table (never a filled
// value), the status and the platform's error code (a word of the API).
import type { APIRequestContext } from '@playwright/test'
import { errorCode } from './admin.ts'
import type { SweepRequest } from './admin-contract.ts'

export interface Hit {
  method: string
  /** the row of the table (placeholders, never a filled value) */
  template: string
  status: number
  code: string
}

/** Every request of the sweep, in order, with one credential (or none) and the answer's status and error code. */
export async function sweep(request: APIRequestContext, requests: readonly SweepRequest[], token: string | null): Promise<Hit[]> {
  const hits: Hit[] = []
  for (const r of requests) {
    const headers: Record<string, string> = token === null ? {} : { Authorization: `Bearer ${token}` }
    const res = await request.fetch(r.path, { method: r.method, headers, ...(r.hasBody ? { data: {} } : {}) })
    hits.push({ method: r.method, template: r.template, status: res.status(), code: (await errorCode(res)) ?? '' })
  }
  return hits
}

/** The hits that are NOT what the judge says they should be, as short sentences (a route's row, the status, the code). */
export function offenders(hits: readonly Hit[], ok: (h: Hit) => boolean): string[] {
  return hits.filter((h) => !ok(h)).map((h) => `${h.template} -> ${h.status}${h.code === '' ? '' : ` ${h.code}`}`)
}

export const refusedAs = (status: number, code: string) => (h: Hit) => h.status === status && h.code === code

/**
 * "The handler was reached": the middleware did not stop it (not 401, not 403 `forbidden` or `mfa_required`), the router did not (not 405), and it did not crash (not 500). Anything else is the handler's own
 * answer: 200, 400, 404, 409, 403 `mfa_stale` (the break-glass's own gate comes AFTER the authentication), 502 or 503 `module_unconfigured` / `module_failed` (a module is the handler's business).
 */
export const reachedHandler = (h: Hit): boolean => h.status !== 401 && h.status !== 405 && h.status !== 500 && !(h.status === 403 && (h.code === 'forbidden' || h.code === 'mfa_required'))

export function histogram(hits: readonly Hit[]): string {
  const counts = new Map<string, number>()
  for (const h of hits) {
    const k = `${h.status}${h.code === '' ? '' : ` ${h.code}`}`
    counts.set(k, (counts.get(k) ?? 0) + 1)
  }
  return [...counts.entries()].sort().map(([k, n]) => `${k} x${n}`).join(', ')
}
