// One typed function per route of the administrator management slice of the admin API, the test alert and `GET /v1/admin/me` (Docs/admin-api.md). A thin call of `api` (client.ts).
//
// THE CODE of the two routes that make one is in their ANSWER and nowhere else; this file keeps it in no variable of its own, logs nothing and passes the answer straight to the caller.
import { api, type RequestOptions } from './client.ts'
import type { AdminMe, AdminsList, CreateAdminBody, CreateAdminResult, DeactivateResult, IssueCodeResult, TestAlertResult } from './adminTypesAdmins.ts'

type Opts = Pick<RequestOptions, 'signal'>

const enc = encodeURIComponent
const adminPath = (id: string) => `/v1/admin/admins/${enc(id)}`

export const adminAdminsApi = {
  list: (o: Opts = {}) => api.get<AdminsList>('/v1/admin/admins', o),
  /** An existing, active user becomes an administrator (or a deactivated administrator is switched on again). The answer holds the one-time enrolment code. */
  create: (body: CreateAdminBody, o: Opts = {}) => api.post<CreateAdminResult>('/v1/admin/admins', body, o),
  /** A new code for an administrator who lost their authenticator: it REMOVES the registered authenticator and revokes their sessions. The answer holds the one-time code. */
  issueCode: (id: string, reason: string, o: Opts = {}) => api.post<IssueCodeResult>(`${adminPath(id)}/enrolment-code`, { reason }, o),
  deactivate: (id: string, reason: string, o: Opts = {}) => api.post<DeactivateResult>(`${adminPath(id)}/deactivate`, { reason }, o),
}

export const adminAlertsApi = {
  /** Send a test alert through the real path (the audit row is written first). The reason is optional (3 to 500 characters when given). */
  test: (reason: string | undefined, o: Opts = {}) => api.post<TestAlertResult>('/v1/admin/alerts/test', reason === undefined ? {} : { reason }, o),
}

export const adminMeApi = {
  get: (o: Opts = {}) => api.get<AdminMe>('/v1/admin/me', o),
}
