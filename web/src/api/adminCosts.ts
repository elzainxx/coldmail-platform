// One typed function per route of the admin API's unit cost slice (Docs/admin-api.md).
import { api, type RequestOptions } from './client.ts'
import type { UnitCost, UnitCostHistoryAnswer, UnitCostsAnswer } from './adminTypesCosts.ts'

type Opts = Pick<RequestOptions, 'signal'>

const unitPath = (unit: string) => `/v1/admin/unit-costs/${encodeURIComponent(unit)}`

export const adminCostsApi = {
  list: (o: Opts = {}) => api.get<UnitCostsAnswer>('/v1/admin/unit-costs', o),
  /** a change applies to jobs confirmed after it, never to one already confirmed */
  update: (unit: string, cost: number, reason: string, o: Opts = {}) => api.put<{ unit: UnitCost }>(unitPath(unit), { cost, reason }, o),
  history: (unit: string, o: Opts = {}) => api.get<UnitCostHistoryAnswer>(`${unitPath(unit)}/history`, o),
}
