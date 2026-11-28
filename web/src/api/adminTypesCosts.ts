// The shapes of the admin API's unit cost routes, typed from Docs/admin-api.md ("Unit costs").
import type { AdminNamed } from './adminTypesUsers.ts'

export interface UnitCost {
  /** the unit's id (`m1_own`, `m1_vendor`...): an operator's word, shown as it is */
  unit: string
  module: string
  description: string
  /** credits, an integer from 1 to 1,000,000 */
  cost: number
  updated_at: string
  changed_by: AdminNamed | null
}

export interface UnitCostsAnswer {
  units: UnitCost[]
}

export interface UnitCostHistoryRow {
  /** null for the first value of a unit (the seed) */
  old_cost: number | null
  new_cost: number
  changed_by: AdminNamed | null
  reason: string
  changed_at: string
}

export interface UnitCostHistoryAnswer {
  history: UnitCostHistoryRow[]
}

/** The most a unit may cost, and the unit whose cost must stay above 1 (the database's own CHECK is the second wall). */
export const MAX_UNIT_COST = 1_000_000
export const VENDOR_UNIT = 'm1_vendor'
