// What the USER API IS, as constants the impersonation spec sweeps, and the reader that holds those constants to the document (Phase 7, chunk C13, admin-impersonation.spec.ts).
//
// WHY CONSTANTS. The specs run inside the e2e-runner container, which mounts `web/` and nothing else (tests/harness/docker-compose.e2e.yml): `Docs/jobs-api.md` is NOT there, so a spec cannot read the route
// table at run time. It is kept here instead, and `user-contract.test.ts` (vitest, run by `npm test` in the `web` workflow, where the whole repository is checked out) reads the document and FAILS when the
// list differs from the table of "The routes", in both directions. The document is held to the Go route table by internal/api/docs_test.go, so the chain is: code == document == this file == what the sweep
// drives. (The admin API's table has the same arrangement in admin-contract.ts.)
//
// This file imports nothing from Playwright: vitest loads it too.

/** The route table of Docs/jobs-api.md ("The routes"), one `METHOD /path` per row, `{id}` where the document has a placeholder. The order is the document's. */
export const USER_ROUTES: readonly string[] = [
  'POST /v1/jobs',
  'GET /v1/jobs',
  'GET /v1/jobs/{id}',
  'POST /v1/jobs/{id}/preview',
  'POST /v1/jobs/{id}/confirm',
  'POST /v1/jobs/{id}/discard',
  'POST /v1/jobs/{id}/reopen',
  'POST /v1/jobs/{id}/cancel',
  'POST /v1/jobs/{id}/pause',
  'POST /v1/jobs/{id}/resume',
  'GET /v1/jobs/{id}/events',
  'GET /v1/jobs/{id}/results',
  'GET /v1/jobs/{id}/results.csv',
  'GET /v1/settings',
  'PUT /v1/settings',
  'GET /v1/me',
  'GET /v1/balances',
  'POST /v1/templates/check',
  'GET /v1/suppressions',
  'POST /v1/suppressions',
  'POST /v1/suppressions/remove',
  'POST /v1/suppressions/import',
  'GET /v1/m3/accounts',
  'POST /v1/m3/accounts',
  'POST /v1/m3/accounts/{id}/test',
  'POST /v1/m3/accounts/bulk',
  'POST /v1/m3/accounts/{id}/remove',
]

/** A uuid nobody has: every `{id}` of the sweep is this, so a request that got past the checks finds nothing to change (a 404), and a request that would have found something is a bug the sweep reports. */
export const NOBODY_JOB = '00000000-0000-4000-8000-0000000000e2'

export interface UserRequest {
  method: 'GET' | 'POST' | 'PUT'
  /** the row of the table (what a failure message names: never a filled value) */
  template: string
  /** the request path, the placeholder filled */
  path: string
}

/** One row of the table as the request that sweeps it. A row that is not `METHOD /path` with a method the table knows, or a placeholder this file has no value for, is an error. */
export function expandUserRoute(row: string): UserRequest {
  const m = /^(GET|POST|PUT) (\/v1\/\S*)$/.exec(row)
  if (m?.[1] === undefined || m[2] === undefined) throw new Error(`the route row '${row}' is not 'METHOD /v1/path' with GET, POST or PUT`)
  const unknown = [...m[2].matchAll(/\{([a-z]+)\}/g)].map((x) => x[1] ?? '').filter((name) => name !== 'id')
  if (unknown.length > 0) throw new Error(`the route row '${row}' has a placeholder {${unknown[0]}} the sweep has no value for`)
  return { method: m[1] as UserRequest['method'], template: row, path: m[2].split('{id}').join(NOBODY_JOB) }
}

/** Every route of the table that is not a read: the ones a read-only view must refuse. */
export function userWriteRoutes(rows: readonly string[] = USER_ROUTES): UserRequest[] {
  return rows.filter((r) => !r.startsWith('GET ')).map(expandUserRoute)
}

/** Every route of the table that is a read (the ones a read-only view serves, as the user). */
export function userReadRoutes(rows: readonly string[] = USER_ROUTES): UserRequest[] {
  return rows.filter((r) => r.startsWith('GET ')).map(expandUserRoute)
}

const ROUTE_ROW = /^\| `((?:GET|POST|PUT|PATCH|DELETE) \/v1\/[^`]*)` \|/gm

/** The rows of the route table of Docs/jobs-api.md: a table row that begins with a backticked `METHOD /v1/...` (the same reading as internal/api/docs_test.go; the admin API's own rows are not these). */
export function docUserRoutes(md: string): string[] {
  const found = [...md.replace(/\r/g, '').matchAll(ROUTE_ROW)].map((m) => m[1] ?? '').filter((r) => !r.includes('/v1/admin/'))
  return [...new Set(found)]
}

/** The differences between the constant and the document, as sentences (empty when they agree). */
export function routeDrift(what: string, constant: readonly string[], doc: readonly string[]): string[] {
  const out: string[] = []
  const have = new Set(constant)
  const want = new Set(doc)
  for (const r of doc) if (!have.has(r)) out.push(`${what}: the document has '${r}' and user-contract.ts does not`)
  for (const r of constant) if (!want.has(r)) out.push(`${what}: user-contract.ts has '${r}' and the document does not`)
  if (constant.length !== have.size) out.push(`${what}: user-contract.ts lists a row twice`)
  return out.sort()
}
