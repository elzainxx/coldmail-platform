// The three impersonation routes of the admin API (Docs/admin-api.md, "Read-only impersonation"). They only open, show and end the window; what the window lets a request do is the server's.
// Sending the header X-Impersonation is the API client's job once `setImpersonation(id)` has been called (api/client.ts); the flow that calls it is pages/admin/monitor/impersonation.ts.
import { api, type RequestOptions } from './client.ts'
import type { AdminCurrentImpersonation, AdminImpersonationEnded, AdminImpersonationEnvelope } from './adminTypesMonitor.ts'

type Opts = Pick<RequestOptions, 'signal'>

export const adminImpersonationApi = {
  /** Open the window: 201 with the impersonation, 409 impersonation_active, 404 for a user that is not there, 400 validation_failed (is_an_administrator), 400 reason_required. */
  start: (userId: string, reason: string, o: Opts = {}) => api.post<AdminImpersonationEnvelope>('/v1/admin/impersonations', { user_id: userId, reason }, o),
  /** The open window of this administrator, or `{impersonation: null}`. */
  current: (o: Opts = {}) => api.get<AdminCurrentImpersonation>('/v1/admin/impersonations/current', o),
  /** End the window (idempotent; an unknown id and another administrator's id are the same 404). */
  end: (id: string, o: Opts = {}) => api.post<AdminImpersonationEnded>(`/v1/admin/impersonations/${encodeURIComponent(id)}/end`, undefined, o),
}
