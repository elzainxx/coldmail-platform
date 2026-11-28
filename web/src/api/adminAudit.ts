// The admin API's audit log: a page of rows (JSON) and the whole of what a filter matches (CSV, an attachment). The log is read-only: there is no call here that writes.
// The CSV export is itself an action: the server writes an `audit.export` row before it streams the first line, and the screen says so.
import { api, type RequestOptions } from './client.ts'
import type { AuditFilters, AuditPage, AuditQuery, AuditUserLookup } from './adminTypesAudit.ts'

type Opts = Pick<RequestOptions, 'signal'>

export const adminAuditApi = {
  list: (query: AuditQuery = {}, o: Opts = {}) => api.get<AuditPage>('/v1/admin/audit', { ...o, query: { ...query } }),
  /** The whole export as a Blob to hand to saveBlob (api/download.ts). The Bearer token goes with the request, which is why it is not a plain link. */
  exportCsv: (filters: AuditFilters = {}, o: Opts = {}) => api.getBlob('/v1/admin/audit.csv', { ...o, query: { ...filters } }),
  /** Users whose address contains `q` (a few of them): the audit log filters by user id, so an address typed by the administrator is looked up first. */
  findUsers: (q: string, o: Opts = {}) => api.get<AuditUserLookup>('/v1/admin/users', { ...o, query: { q, limit: 5 } }),
}
