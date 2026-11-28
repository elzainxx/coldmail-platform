// The module operations of the admin API (Docs/admin-api.md), one typed function per route. Every route needs an admin on aal2 (the shell gates the pages; the platform judges
// each call again). The calls that change something take the administrator's reason, which the platform writes to the audit log before it calls the module.
import { api, type RequestOptions } from './client.ts'
import type {
  AccountActionResult,
  AccountEventsPage,
  AccountVerb,
  AccountsPage,
  AccountsQuery,
  ConfigList,
  ConfigSaved,
  M1ConfigView,
  M1NodesView,
  ModuleAccount,
  ModulesHealth,
  OperatedModule,
  PoolsPage,
  PoolsQuery,
  StuckJobsPage,
  ModulePool,
} from './adminTypesModules.ts'

type Opts = Pick<RequestOptions, 'signal'>

const enc = encodeURIComponent
const base = (module: OperatedModule) => `/v1/admin/modules/${enc(module)}`

export const adminModulesApi = {
  /**
   * The health of the three modules and the platform's own loops. The platform asks the three modules at once, and a module raises its alert webhook when its summary is read (the platform
   * keeps the summary for 10 seconds): call it no more often than every 15 seconds.
   */
  health: (o: Opts = {}) => api.get<ModulesHealth>('/v1/admin/modules/health', o),

  stuckJobs: (query: { cursor?: string; limit?: number } = {}, o: Opts = {}) => api.get<StuckJobsPage>('/v1/admin/ops/stuck-jobs', { ...o, query: { ...query } }),

  accounts: {
    list: (module: OperatedModule, query: AccountsQuery = {}, o: Opts = {}) => api.get<AccountsPage>(`${base(module)}/accounts`, { ...o, query: { ...query } }),
    get: (module: OperatedModule, id: string, o: Opts = {}) => api.get<{ account: ModuleAccount }>(`${base(module)}/accounts/${enc(id)}`, o),
    events: (module: OperatedModule, id: string, query: { cursor?: string; limit?: number } = {}, o: Opts = {}) =>
      api.get<AccountEventsPage>(`${base(module)}/accounts/${enc(id)}/events`, { ...o, query: { ...query } }),
    /** quarantine, unquarantine, pause, unpause, disable or enable; `already` is true when the account was already as asked */
    act: (module: OperatedModule, id: string, verb: AccountVerb, reason: string, o: Opts = {}) =>
      api.post<AccountActionResult>(`${base(module)}/accounts/${enc(id)}/${verb}`, { reason }, o),
  },

  /** Module 2 only (module 3 has no pools). */
  pools: {
    list: (query: PoolsQuery = {}, o: Opts = {}) => api.get<PoolsPage>('/v1/admin/modules/m2/pools', { ...o, query: { ...query } }),
    /** the pool as the module reports it after the change */
    setEnabled: (id: string, enabled: boolean, reason: string, o: Opts = {}) =>
      api.post<{ pool: ModulePool }>(`/v1/admin/modules/m2/pools/${enc(id)}/enabled`, { enabled, reason }, o),
  },

  config: {
    list: (module: OperatedModule, o: Opts = {}) => api.get<ConfigList>(`${base(module)}/config`, o),
    /** `value` is the JSON the dial takes; the answer is the dial read back from the module */
    set: (module: OperatedModule, key: string, value: unknown, reason: string, o: Opts = {}) =>
      api.put<ConfigSaved>(`${base(module)}/config/${enc(key)}`, { value, reason }, o),
  },

  /** Module 1 has no operator API: both are reads, with no reason and no audit row. */
  m1: {
    nodes: (o: Opts = {}) => api.get<M1NodesView>('/v1/admin/modules/m1/nodes', o),
    config: (o: Opts = {}) => api.get<M1ConfigView>('/v1/admin/modules/m1/config', o),
  },
}
