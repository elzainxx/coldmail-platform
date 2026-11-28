// The module 3 credential break-glass (Docs/admin-api.md). One write: POST /v1/admin/m3/break-glass. The answer holds a secret, so this module keeps nothing: no cache, no copy,
// no log. The caller moves the secret into its one holder and overwrites the answer's field (pages/admin/breakglass/BreakGlassPage.tsx).
import { adminModulesApi } from './adminModules.ts'
import { api, type RequestOptions } from './client.ts'
import type { BreakGlassRequest, BreakGlassReveal } from './adminTypesBreakglass.ts'

type Opts = Pick<RequestOptions, 'signal'>

export const adminBreakglassApi = {
  /** Reveal the SMTP credentials of one module 3 account. Needs a token whose latest second-factor check is fresh (`mfa_stale` otherwise): auth/mfa.ts verifyFreshMfa first. */
  reveal: (body: BreakGlassRequest, o: Opts = {}) => api.post<BreakGlassReveal>('/v1/admin/m3/break-glass', body, o),

  /** Module 3's accounts, for choosing the one to reveal (the list never carries a credential: `has_credential` only). */
  accounts: (query: { user_id?: string; cursor?: string; limit?: number } = {}, o: Opts = {}) => adminModulesApi.accounts.list('m3', query, o),
}
