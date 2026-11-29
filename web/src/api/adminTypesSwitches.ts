// The shapes of the panic switch and the kill switches of the admin API (Docs/admin-api.md, "Panic switch and kill switches"). Typed from the document and the Go handlers
// (internal/adminapi/switches.go). Nothing here holds a module's own text: `observed` and `desired` are the VALUE of the module's one dial, a short word of the module's own vocabulary,
// and a screen shows it only through the catalogue (admin.switches.observed.<word>), never as it arrives.

/** The four switches of the platform, for ever: `panic` halts every module, `kill_mN` halts one. */
export const SWITCH_NAMES = ['panic', 'kill_m1', 'kill_m2', 'kill_m3'] as const
export type SwitchName = (typeof SWITCH_NAMES)[number]

/** The three modules a switch can halt, by their short names. */
export const HALT_MODULES = ['m1', 'm2', 'm3'] as const
export type HaltModule = (typeof HALT_MODULES)[number]

export interface SwitchRow {
  name: string
  engaged: boolean
  /** the last change's reason; null for a switch nobody ever touched */
  reason: string | null
  /** the display name of the administrator who made the last change; null for a switch nobody ever touched */
  changed_by_name: string | null
  changed_at: string
}

/** What the platform asks of one module and what it sees there. */
export interface ModuleHalt {
  module: string
  /** the panic or the module's own kill switch is engaged */
  halted: boolean
  /** the platform has an address for the module (a module it has none for has nothing to halt and is converged) */
  configured: boolean
  /** `accept_and_defer` while halted, the recorded prior value while the platform puts it back, else null (nothing is asked of the module) */
  desired: string | null
  /** the value of the module's dial, read just now; null when nothing concerns the module or it could not be read */
  observed: string | null
  converged: boolean
  /** the time of the latest change of a switch that concerns the module; null when nothing is asked */
  since: string | null
}

/** `GET /v1/admin/switches` */
export interface SwitchesView {
  switches: SwitchRow[]
  modules: ModuleHalt[]
}

/** `POST /v1/admin/switches/{name}/engage` and `/release` */
export interface SwitchChanged {
  switch: SwitchRow
}
