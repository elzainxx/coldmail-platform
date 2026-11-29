// The filters of the audit log: the closed list of actions, the two entry types, and the conversions between what a person types (an id or an address, a local date and time) and what the
// API takes (a user id, an RFC 3339 instant). The applied filters live in the address bar, so a link, a reload and the back button all keep them.
import type { AuditFilters } from '../../../api/adminTypesAudit.ts'

/**
 * The actions the log can hold (Docs/phase-7-spec.md "Audit actions", the module actions of Docs/admin-api.md and, since Phase 8, the administrator management, the test alert, the panic and kill switches and module 1's nine), in the order the select shows them. A row with an action that is not
 * in this list is still shown (with its code); it only cannot be picked in the select.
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
  'module.account.quarantine',
  'module.account.unquarantine',
  'module.account.pause',
  'module.account.unpause',
  'module.account.disable',
  'module.account.enable',
  'module.pool.update',
  'module.config.update',
  'm3.break_glass.reveal',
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

/** The two kinds of row: an action, and the viewing of a user's content (recorded before the content is read). */
export const ENTRY_TYPES = ['action', 'content_view'] as const

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

export function isUuid(text: string): boolean {
  return UUID.test(text.trim())
}

/** A value of a `datetime-local` input (the administrator's own clock, "2026-12-01T09:30") as the RFC 3339 instant the API takes, or null when it is not a time. */
export function toRfc3339(local: string): string | null {
  if (local.trim() === '') return null
  const when = new Date(local)
  if (Number.isNaN(when.getTime())) return null
  return when.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

const two = (n: number) => String(n).padStart(2, '0')

/** An RFC 3339 instant as the value of a `datetime-local` input (the administrator's own clock); '' for something that is not a time. */
export function toLocalInput(iso: string): string {
  const when = new Date(iso)
  if (iso === '' || Number.isNaN(when.getTime())) return ''
  return `${when.getFullYear()}-${two(when.getMonth() + 1)}-${two(when.getDate())}T${two(when.getHours())}:${two(when.getMinutes())}`
}

/** The applied filters, read from the address bar. Only the six the API knows are taken. */
export function filtersFromQuery(query: URLSearchParams): AuditFilters {
  const out: AuditFilters = {}
  for (const name of ['admin_id', 'user_id', 'action', 'entry_type', 'from', 'to'] as const) {
    const v = query.get(name)
    if (v !== null && v !== '') out[name] = v
  }
  return out
}

/** A stable text for a set of filters: the key that starts the table again from the first page when it changes. */
export function filtersKey(filters: AuditFilters): string {
  return [filters.admin_id, filters.user_id, filters.action, filters.entry_type, filters.from, filters.to].map((v) => v ?? '').join('|')
}
