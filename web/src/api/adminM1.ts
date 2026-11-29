// Module 1's console of the admin API (Docs/admin-api.md, "Module 1: nodes and dials"), one typed function per route. Every route needs an administrator on aal2. Every write asks for the
// administrator's reason; the platform writes it to its own audit log before it calls module 1, and module 1 records it too. While the platform holds no operator key for module 1 every route
// answers `503 module_unconfigured` (the screens say so in words and offer nothing to click).
import { api, type RequestOptions } from './client.ts'
import type { M1AuditPage, M1AuditQuery, M1ConsoleNode, M1DialList, M1DialMoved, M1NodeList, M1NodeMoved, M1NodeVerb } from './adminTypesM1.ts'

type Opts = Pick<RequestOptions, 'signal'>

const enc = encodeURIComponent
const base = '/v1/admin/modules/m1'

export const adminM1Api = {
  nodes: {
    list: (o: Opts = {}) => api.get<M1NodeList>(`${base}/nodes`, o),
    get: (id: string, o: Opts = {}) => api.get<{ node: M1ConsoleNode }>(`${base}/nodes/${enc(id)}`, o),
    /** drain, undrain, quarantine, unquarantine or reaudit; the answer is the node as module 1 holds it AFTER the move and module 1's record of it */
    act: (id: string, verb: M1NodeVerb, reason: string, o: Opts = {}) => api.post<M1NodeMoved>(`${base}/nodes/${enc(id)}/${verb}`, { reason }, o),
    /** a whole number from 1 to the node's ceiling sets the node's own daily cap; null removes it (the node follows the global dial again) */
    setWarmupCap: (id: string, cap: number | null, reason: string, o: Opts = {}) => api.put<M1NodeMoved>(`${base}/nodes/${enc(id)}/warmup-cap`, { cap, reason }, o),
  },

  config: {
    list: (o: Opts = {}) => api.get<M1DialList>(`${base}/config`, o),
    /** `value` is the JSON the dial takes; the answer is the dial read back from module 1 (the platform checks it is the value that was sent) and module 1's record of the move */
    set: (key: string, value: unknown, reason: string, o: Opts = {}) => api.put<M1DialMoved>(`${base}/config/${enc(key)}`, { value, reason }, o),
    /** removes the override: the dial returns to the value of module 1's own configuration */
    clear: (key: string, reason: string, o: Opts = {}) => api.post<M1DialMoved>(`${base}/config/${enc(key)}/clear`, { reason }, o),
  },

  /** Module 1's own audit, newest first, read only. */
  audit: (query: M1AuditQuery = {}, o: Opts = {}) => api.get<M1AuditPage>(`${base}/audit`, { ...o, query: { ...query } }),
}
