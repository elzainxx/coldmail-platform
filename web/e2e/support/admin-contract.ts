// What the admin API IS, as constants the browser specs sweep, and the readers that hold those constants to the documents (Phase 7, chunk C13).
//
// WHY CONSTANTS. The specs run inside the e2e-runner container, which mounts `web/` and nothing else (tests/harness/docker-compose.e2e.yml): `Docs/admin-api.md` and `Docs/phase-7-spec.md` are NOT there, so a
// spec cannot read the route table or the closed list of audit actions at run time. They are kept here instead, and `admin-contract.test.ts` (vitest, run by `npm test` in the `web` workflow, where the
// whole repository is checked out) reads the two documents and FAILS when either list differs from the document, in both directions. The document is held to the Go code by `internal/adminapi/docs_test.go`
// (route table and error table, both ways), so the chain is: code == document == this file == what the specs sweep and what they drive.
//
// This file imports nothing from Playwright: vitest loads it too.

/**
 * The route table of Docs/admin-api.md ("Routes"), one `METHOD /path` per row, `{name}` where the document has a placeholder. The order is the document's. A new row in the document fails
 * admin-contract.test.ts until it is added here, and admin-access.spec.ts then sweeps it with the rest.
 */
export const ADMIN_ROUTES: readonly string[] = [
  'GET /v1/admin/me',
  'GET /v1/admin/modules/m1/nodes',
  'GET /v1/admin/modules/m1/nodes/{id}',
  'POST /v1/admin/modules/m1/nodes/{id}/{verb}',
  'PUT /v1/admin/modules/m1/nodes/{id}/warmup-cap',
  'GET /v1/admin/modules/m1/config',
  'PUT /v1/admin/modules/m1/config/{key}',
  'POST /v1/admin/modules/m1/config/{key}/clear',
  'GET /v1/admin/modules/m1/audit',
  'GET /v1/admin/modules/health',
  'GET /v1/admin/ops/stuck-jobs',
  'GET /v1/admin/modules/{module}/accounts',
  'GET /v1/admin/modules/{module}/accounts/{id}',
  'GET /v1/admin/modules/{module}/accounts/{id}/events',
  'POST /v1/admin/modules/{module}/accounts/{id}/{verb}',
  'GET /v1/admin/modules/m2/pools',
  'POST /v1/admin/modules/m2/pools/{id}/enabled',
  'GET /v1/admin/modules/{module}/config',
  'PUT /v1/admin/modules/{module}/config/{key}',
  'GET /v1/admin/users',
  'POST /v1/admin/users',
  'GET /v1/admin/users/{id}',
  'POST /v1/admin/users/{id}/disable',
  'POST /v1/admin/users/{id}/enable',
  'POST /v1/admin/users/{id}/credits/grant',
  'POST /v1/admin/users/{id}/credits/adjust',
  'GET /v1/admin/users/{id}/ledger',
  'POST /v1/admin/users/{id}/m3/enable',
  'POST /v1/admin/users/{id}/m3/disable',
  'GET /v1/admin/m3/sync',
  'GET /v1/admin/unit-costs',
  'PUT /v1/admin/unit-costs/{unit}',
  'GET /v1/admin/unit-costs/{unit}/history',
  'GET /v1/admin/audit',
  'GET /v1/admin/audit.csv',
  'GET /v1/admin/jobs',
  'GET /v1/admin/jobs/{id}',
  'GET /v1/admin/jobs/{id}/items',
  'GET /v1/admin/jobs/{id}/content',
  'GET /v1/admin/jobs/{id}/items/{ordinal}/message',
  'POST /v1/admin/jobs/{id}/cancel',
  'POST /v1/admin/jobs/{id}/pause',
  'POST /v1/admin/jobs/{id}/resume',
  'POST /v1/admin/impersonations',
  'GET /v1/admin/impersonations/current',
  'POST /v1/admin/impersonations/{id}/end',
  'POST /v1/admin/m3/break-glass',
  'POST /v1/admin/alerts/test',
  'GET /v1/admin/admins',
  'POST /v1/admin/admins',
  'POST /v1/admin/admins/{id}/enrolment-code',
  'POST /v1/admin/admins/{id}/deactivate',
  'GET /v1/admin/switches',
  'POST /v1/admin/switches/{name}/engage',
  'POST /v1/admin/switches/{name}/release',
]

/**
 * The closed list of audit actions: the seventeen of Docs/phase-7-spec.md ("Audit actions"), `content.impersonated_view` (a look at a user's content under a read-only view, Docs/admin-api.md "Read-only impersonation") and `m3.break_glass.reveal`, the module operations of Docs/admin-api.md ("The audit order, and why":
 * `module.account.<verb>` for each verb, `module.pool.update`, `module.config.update`) and, since Phase 8, the ones that Docs/admin-api.md names with its words "audit row" in the route table (`admin.create`, `admin.enrolment_code.issue`,
 * `admin.deactivate`, `alert.test`, `switch.engage`, `switch.release`) and the nine of module 1 (the sentence "The audit actions of module 1 are ..."). A new action in either document fails admin-contract.test.ts until it is here,
 * and TypeScript then asks `AUDIT_ACTION_DRIVEN_BY` who drives it.
 */
export const AUDIT_ACTIONS = [
  'user.invite',
  'user.disable',
  'user.enable',
  'credits.grant',
  'ledger.adjustment',
  'm3.enable',
  'm3.disable',
  'unit_cost.update',
  'job.cancel',
  'job.pause',
  'job.resume',
  'impersonation.start',
  'impersonation.end',
  'audit.export',
  'content.items',
  'content.template',
  'content.message',
  'content.impersonated_view',
  'm3.break_glass.reveal',
  'module.account.quarantine',
  'module.account.unquarantine',
  'module.account.pause',
  'module.account.unpause',
  'module.account.disable',
  'module.account.enable',
  'module.pool.update',
  'module.config.update',
  'admin.create',
  'admin.enrolment_code.issue',
  'admin.deactivate',
  'alert.test',
  'switch.engage',
  'switch.release',
  'module.m1.node.drain',
  'module.m1.node.undrain',
  'module.m1.node.quarantine',
  'module.m1.node.unquarantine',
  'module.m1.node.reaudit',
  'module.m1.node.warmup_cap.set',
  'module.m1.node.warmup_cap.clear',
  'module.m1.config.update',
  'module.m1.config.clear',
] as const

export type AuditActionName = (typeof AUDIT_ACTIONS)[number]

/** The verbs of `module.account.<verb>` (Docs/admin-api.md, the account lifecycle moves). */
export const MODULE_ACCOUNT_VERBS = ['quarantine', 'unquarantine', 'pause', 'unpause', 'disable', 'enable'] as const

/**
 * Which spec file drives each action once and reads its row. `admin-actions-audit` is this chunk's file; `break-glass` is the break-glass spec (its own agent), which runs after it in file order, so the closing
 * test of admin-actions-audit.spec.ts judges only the actions it drives itself and prints the others.
 */
export const AUDIT_ACTION_DRIVEN_BY: Record<AuditActionName, 'admin-actions-audit' | 'break-glass' | 'admin-enrolment' | 'admin-breakglass-banner' | 'admin-m1-console' | 'admin-switches'> = {
  'user.invite': 'admin-actions-audit',
  'user.disable': 'admin-actions-audit',
  'user.enable': 'admin-actions-audit',
  'credits.grant': 'admin-actions-audit',
  'ledger.adjustment': 'admin-actions-audit',
  'm3.enable': 'admin-actions-audit',
  'm3.disable': 'admin-actions-audit',
  'unit_cost.update': 'admin-actions-audit',
  'job.cancel': 'admin-actions-audit',
  'job.pause': 'admin-actions-audit',
  'job.resume': 'admin-actions-audit',
  'impersonation.start': 'admin-actions-audit',
  'impersonation.end': 'admin-actions-audit',
  'audit.export': 'admin-actions-audit',
  'content.items': 'admin-actions-audit',
  'content.template': 'admin-actions-audit',
  'content.message': 'admin-actions-audit',
  'content.impersonated_view': 'admin-actions-audit',
  'm3.break_glass.reveal': 'break-glass',
  'module.account.quarantine': 'admin-actions-audit',
  'module.account.unquarantine': 'admin-actions-audit',
  'module.account.pause': 'admin-actions-audit',
  'module.account.unpause': 'admin-actions-audit',
  'module.account.disable': 'admin-actions-audit',
  'module.account.enable': 'admin-actions-audit',
  'module.pool.update': 'admin-actions-audit',
  'module.config.update': 'admin-actions-audit',
  // Phase 8: the administrator management is admin-enrolment.spec.ts's (the screens and the rows under the acting administrator); the test alert is admin-breakglass-banner.spec.ts's (the health screen's button)
  'admin.create': 'admin-enrolment',
  'admin.enrolment_code.issue': 'admin-enrolment',
  'admin.deactivate': 'admin-enrolment',
  'alert.test': 'admin-breakglass-banner',
  // Phase 8, module 1's console and the panic switch: the specs of the screens that drive them (admin-m1-console.spec.ts, admin-switches.spec.ts) read their rows
  'switch.engage': 'admin-switches',
  'switch.release': 'admin-switches',
  'module.m1.node.drain': 'admin-m1-console',
  'module.m1.node.undrain': 'admin-m1-console',
  'module.m1.node.quarantine': 'admin-m1-console',
  'module.m1.node.unquarantine': 'admin-m1-console',
  'module.m1.node.reaudit': 'admin-m1-console',
  'module.m1.node.warmup_cap.set': 'admin-m1-console',
  'module.m1.node.warmup_cap.clear': 'admin-m1-console',
  'module.m1.config.update': 'admin-m1-console',
  'module.m1.config.clear': 'admin-m1-console',
}

/** The kind of row an action writes: the views of a user's content (`content.items`, `content.template`, `content.message`, `content.impersonated_view`) are `content_view`, every other action is an `action`. */
export function entryTypeOf(action: string): 'action' | 'content_view' {
  return action.startsWith('content.') ? 'content_view' : 'action'
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the route table, expanded into requests
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** A uuid nobody has: every `{id}` of a sweep is this, so a request that got past the checks finds nothing to change (a 404), and a request that would have found something is a bug the sweep reports. */
export const NOBODY = '00000000-0000-4000-8000-0000000000e1'

export interface SweepRequest {
  method: 'GET' | 'POST' | 'PUT'
  /** the row of the table, with its placeholders (what a failure message names: never a filled value) */
  template: string
  /** the request path, placeholders filled */
  path: string
  /** POST and PUT carry the empty object (see admin-access.spec.ts for why that is safe) */
  hasBody: boolean
}

const FILL: Record<string, readonly string[]> = {
  // module 2 and module 3 both have accounts and dials; module 1's own routes are rows of the table (its operator API), and any other word is a 404 the handler gives
  module: ['m2', 'm3'],
  // a switch that does not exist: the handler answers 404 before it reads the body, so the sweep can never throw the panic switch or a kill switch by accident (the real names are driven by admin-switches.spec.ts)
  name: ['nosuchswitch'],
  id: [NOBODY],
  verb: ['quarantine'],
  unit: ['m2_bounced'],
  key: ['health_metrics_window_sec'],
  ordinal: ['1'],
}

/**
 * The requests that sweep one row: the placeholders filled (the `{module}` of a row gives two requests, module 2 and module 3; every other placeholder one). A row whose placeholder this file does not know
 * is an error (a new placeholder must be taught a value, never sent as a literal brace).
 */
export function expandRoute(row: string): SweepRequest[] {
  const m = /^(GET|POST|PUT) (\/\S*)$/.exec(row)
  if (m?.[1] === undefined || m[2] === undefined) throw new Error(`the route row '${row}' is not 'METHOD /path'`)
  const method = m[1] as SweepRequest['method']
  let paths: string[] = [m[2]]
  for (const name of new Set([...m[2].matchAll(/\{([a-z]+)\}/g)].map((x) => x[1] ?? ''))) {
    const values = FILL[name]
    if (values === undefined) throw new Error(`the route row '${row}' has a placeholder {${name}} the sweep has no value for`)
    paths = paths.flatMap((p) => values.map((v) => p.split(`{${name}}`).join(v)))
  }
  return paths.map((path) => ({ method, template: row, path, hasBody: method !== 'GET' }))
}

export function expandRoutes(rows: readonly string[] = ADMIN_ROUTES): SweepRequest[] {
  return rows.flatMap(expandRoute)
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// reading the documents (used by admin-contract.test.ts; kept here so the reader and the constants sit together)
// ---------------------------------------------------------------------------------------------------------------------------------------------------

const ROUTE_ROW = /^\| `((?:GET|POST|PUT|DELETE) \/v1\/admin\/[^`]*)` \|/gm

/** The rows of the route table of Docs/admin-api.md (the same reading as internal/adminapi/docs_test.go: a table row that begins with a backticked `METHOD /v1/admin/...`). */
export function docRoutes(md: string): string[] {
  const found = [...md.replace(/\r/g, '').matchAll(ROUTE_ROW)].map((m) => m[1] ?? '')
  return [...new Set(found)]
}

/** The differences between the constant and the document, as sentences (empty when they agree). */
export function listDrift(what: string, constant: readonly string[], doc: readonly string[]): string[] {
  const out: string[] = []
  const have = new Set(constant)
  const want = new Set(doc)
  for (const r of doc) if (!have.has(r)) out.push(`${what}: the document has '${r}' and admin-contract.ts does not`)
  for (const r of constant) if (!want.has(r)) out.push(`${what}: admin-contract.ts has '${r}' and the document does not`)
  if (constant.length !== have.size) out.push(`${what}: admin-contract.ts lists a row twice`)
  return out.sort()
}

const ACTION_TOKEN = /`([a-z0-9_]+(?:\.[a-z0-9_]+)+)`/g

/** The dotted words between backticks of a text: the audit action names it mentions. */
function actionTokens(text: string): string[] {
  return [...text.matchAll(ACTION_TOKEN)].map((m) => m[1] ?? '')
}

/** The text of the section of a document that starts at the first line that begins with `heading` and ends at the next heading of the same or a higher level (or the end). Empty when there is none. */
export function sectionOf(md: string, heading: string): string {
  const lines = md.replace(/\r/g, '').split('\n')
  const at = lines.findIndex((l) => l.startsWith(heading))
  if (at < 0) return ''
  const level = /^#+/.exec(heading)?.[0].length ?? 1
  const out: string[] = []
  for (const l of lines.slice(at + 1)) {
    const h = /^(#+) /.exec(l)
    if (h?.[1] !== undefined && h[1].length <= level) break
    out.push(l)
  }
  return out.join('\n')
}

/**
 * The closed list of audit actions as the two documents state it: the backticked action names of the section "Audit actions" of Docs/phase-7-spec.md (the seventeen and `m3.break_glass.reveal`), and from
 * Docs/admin-api.md the module operations: `module.account.<verb>` expanded with the verbs the same sentence lists, `module.pool.update` and `module.config.update`; the actions the rows of the route table name
 * with the words "audit row" (Phase 8) and the nine of module 1 (the sentence "The audit actions of module 1 are ..."). Empty parts are returned empty so the test names which reading found nothing.
 */
export function docActions(
  phase7Spec: string,
  adminApi: string,
): {
  fromSpec: string[]
  fromModuleRows: string[]
  fromUsersSentence: string[]
  fromImpersonation: string[]
  fromRouteRows: string[]
  fromM1Sentence: string[]
} {
  const fromSpec = actionTokens(sectionOf(phase7Spec, '### Audit actions'))
  const api = adminApi.replace(/\r/g, '')
  // "... `action` `module.account.<verb>` (`quarantine`, `unquarantine`, ...), `module.pool.update` or `module.config.update`; ..."
  const rows = /`module\.account\.<verb>` \(((?:`[a-z]+`(?:, )?)+)\)[^.]*?`(module\.pool\.update)`[^.]*?`(module\.config\.update)`/.exec(api)
  const fromModuleRows: string[] = []
  if (rows?.[1] !== undefined) {
    for (const v of rows[1].matchAll(/`([a-z]+)`/g)) fromModuleRows.push(`module.account.${v[1] ?? ''}`)
    fromModuleRows.push(rows[2] ?? '', rows[3] ?? '')
  }
  // "The audit actions are `user.invite`, `user.disable`, ... and `audit.export`;": a second statement of the same names (a subset of the spec's list)
  const sentence = /The audit actions are ([^;]*?)(?:; an adjustment|\. )/.exec(api)
  const fromUsersSentence = sentence?.[1] === undefined ? [] : actionTokens(sentence[1])
  // the section "Read-only impersonation" names the action of a look at a user's content under a window (`content.impersonated_view`): the content actions it names
  const fromImpersonation = actionTokens(sectionOf(api, '## Read-only impersonation')).filter((a) => a.startsWith('content.'))
  // Phase 8: a ROW OF THE ROUTE TABLE names the action it writes in the words "`action` audit row" (`admin.create` audit row, the `alert.test` audit row is written first, `switch.engage` audit row ...): a third statement
  // of the closed list, and the only one most Phase 8 actions have besides module 1's sentence below (the phase 7 spec's list is closed and is not reopened)
  const routeRows = api.split('\n').filter((l) => /^\| `(?:GET|POST|PUT) \/v1\/admin\//.test(l))
  const fromRouteRows = [...new Set(routeRows.flatMap((l) => [...l.matchAll(/`([a-z0-9_]+(?:\.[a-z0-9_]+)+)` audit rows?\b/g)].map((m) => m[1] ?? '')))]
  // "The audit actions of module 1 are `module.m1.node.drain`, ... and `module.m1.config.clear`; `target_type` is ...": the nine of module 1 in one sentence
  const m1 = /The audit actions of module 1 are ([^;]*);/.exec(api)
  const fromM1Sentence = m1?.[1] === undefined ? [] : actionTokens(m1[1])
  return { fromSpec, fromModuleRows, fromUsersSentence, fromImpersonation, fromRouteRows, fromM1Sentence }
}

/** The action constants the Go store declares (`Action... = "x.y"`, `BreakGlassAction = "x.y.z"`) in the text of one non-test file of internal/admin. */
export function goActionConstants(source: string): string[] {
  return [...source.matchAll(/\b(?:Action[A-Za-z0-9]*|BreakGlassAction)\s*=\s*"([a-z0-9_]+(?:\.[a-z0-9_]+)+)"/g)].map((m) => m[1] ?? '')
}
