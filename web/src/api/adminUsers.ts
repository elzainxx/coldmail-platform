// One typed function per route of the admin API's users, credits, module 3 and ledger slice (Docs/admin-api.md). A thin call of `api` (client.ts): the admin routes
// ignore X-Impersonation, and nothing here sets it.
import { api, type RequestOptions } from './client.ts'
import type {
  AdminUser,
  AdminUserDetail,
  AdminUsersPage,
  AdminM3Detail,
  CreditBody,
  CreditResult,
  LedgerPage,
  ListUsersQuery,
  M3EnableBody,
  M3SyncPage,
} from './adminTypesUsers.ts'

type Opts = Pick<RequestOptions, 'signal'>

const enc = encodeURIComponent
const userPath = (id: string) => `/v1/admin/users/${enc(id)}`

/** A fresh key for one intent to move credits: the screen makes one when the form is first sent and sends the SAME one for a retry, so a lost answer never grants twice. */
export function newCreditKey(): string {
  const c = globalThis.crypto
  if (typeof c?.randomUUID === 'function') return `credit-${c.randomUUID()}`
  const bytes = new Uint8Array(16)
  c.getRandomValues(bytes)
  return `credit-${[...bytes].map((b) => b.toString(16).padStart(2, '0')).join('')}`
}

export const adminUsersApi = {
  list: (query: ListUsersQuery = {}, o: Opts = {}) => api.get<AdminUsersPage>('/v1/admin/users', { ...o, query: { ...query } }),
  get: (id: string, o: Opts = {}) => api.get<AdminUserDetail>(userPath(id), o),
  /** the invitation: the platform asks the login service to invite the address and creates the user */
  invite: (email: string, reason: string, o: Opts = {}) => api.post<{ user: AdminUser }>('/v1/admin/users', { email, reason }, o),
  disable: (id: string, reason: string, o: Opts = {}) => api.post<{ user: AdminUser }>(`${userPath(id)}/disable`, { reason }, o),
  enable: (id: string, reason: string, o: Opts = {}) => api.post<{ user: AdminUser }>(`${userPath(id)}/enable`, { reason }, o),
  grant: (id: string, body: CreditBody, o: Opts = {}) => api.post<CreditResult>(`${userPath(id)}/credits/grant`, body, o),
  /** removes credits (the route is named for the ledger's word, "adjustment") */
  adjust: (id: string, body: CreditBody, o: Opts = {}) => api.post<CreditResult>(`${userPath(id)}/credits/adjust`, body, o),
  ledger: (id: string, query: { module?: string; cursor?: string; limit?: number } = {}, o: Opts = {}) =>
    api.get<LedgerPage>(`${userPath(id)}/ledger`, { ...o, query: { ...query } }),
  m3Enable: (id: string, body: M3EnableBody, o: Opts = {}) => api.post<{ m3: AdminM3Detail }>(`${userPath(id)}/m3/enable`, body, o),
  m3Disable: (id: string, reason: string, o: Opts = {}) => api.post<{ m3: AdminM3Detail }>(`${userPath(id)}/m3/disable`, { reason }, o),
  m3Sync: (query: { only?: 'diverged'; cursor?: string; limit?: number } = {}, o: Opts = {}) => api.get<M3SyncPage>('/v1/admin/m3/sync', { ...o, query: { ...query } }),
}
