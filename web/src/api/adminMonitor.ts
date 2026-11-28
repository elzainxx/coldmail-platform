// The admin API's monitoring routes: every user's jobs, one job's metadata, the three CONTENT views and acting for a user (Docs/admin-api.md).
//
//   list / get          metadata: not audited, safe to poll
//   items / content / message   CONTENT: each call writes an audit row on the server BEFORE it reads (a failure to write it answers audit_unavailable and carries no content).
//                       Nothing here is called by a timer or by an effect: a screen calls them from a click, because every call is a recorded view.
//   cancel / pause / resume     acting for a user: a reason is required (3 to 500 characters)
import { api, type RequestOptions } from './client.ts'
import type {
  AdminItemsPage,
  AdminJobAction,
  AdminJobContent,
  AdminJobDetail,
  AdminJobEnvelope,
  AdminJobList,
  AdminJobMessage,
  AdminJobsQuery,
} from './adminTypesMonitor.ts'

type Opts = Pick<RequestOptions, 'signal'>

const enc = encodeURIComponent
const jobPath = (id: string) => `/v1/admin/jobs/${enc(id)}`

export const adminMonitorApi = {
  list: (query: AdminJobsQuery = {}, o: Opts = {}) => api.get<AdminJobList>('/v1/admin/jobs', { ...o, query: { ...query } }),
  get: (id: string, o: Opts = {}) => api.get<AdminJobDetail>(jobPath(id), o),
  items: (id: string, query: { cursor?: string; limit?: number } = {}, o: Opts = {}) => api.get<AdminItemsPage>(`${jobPath(id)}/items`, { ...o, query: { ...query } }),
  content: (id: string, o: Opts = {}) => api.get<AdminJobContent>(`${jobPath(id)}/content`, o),
  message: (id: string, ordinal: number, o: Opts = {}) => api.get<AdminJobMessage>(`${jobPath(id)}/items/${enc(String(ordinal))}/message`, o),
  act: (id: string, action: AdminJobAction, reason: string, o: Opts = {}) => api.post<AdminJobEnvelope>(`${jobPath(id)}/${action}`, { reason }, o),
}

/** Is there a page after this one? The admin lists answer an empty string at the end. */
export function hasNextPage(page: { next_cursor?: string | null } | undefined): boolean {
  return typeof page?.next_cursor === 'string' && page.next_cursor !== ''
}
