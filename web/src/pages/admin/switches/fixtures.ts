// Builders of the switches answers for the tests (no app code imports this file).
import type { ModuleHalt, SwitchRow, SwitchesView } from '../../../api/adminTypesSwitches.ts'

export const T0 = '2026-12-01T10:00:00Z'

export function makeSwitch(name: string, over: Partial<SwitchRow> = {}): SwitchRow {
  return { name, engaged: false, reason: null, changed_by_name: null, changed_at: '2026-11-29T08:00:00Z', ...over }
}

/** A module that nothing concerns: not halted, converged, nothing asked, nothing read. */
export function makeModule(module: string, over: Partial<ModuleHalt> = {}): ModuleHalt {
  return { module, halted: false, configured: true, desired: null, observed: null, converged: true, since: null, ...over }
}

/** The four switches and the three modules, all quiet. */
export function quiet(): SwitchesView {
  return {
    switches: ['panic', 'kill_m1', 'kill_m2', 'kill_m3'].map((n) => makeSwitch(n)),
    modules: ['m1', 'm2', 'm3'].map((m) => makeModule(m)),
  }
}

/** The panic switch engaged by Ada, and every module halted; `converged` says whether the modules have confirmed. */
export function panicked(converged = true): SwitchesView {
  const view = quiet()
  view.switches[0] = makeSwitch('panic', { engaged: true, reason: 'module 2 is sending a wrong template', changed_by_name: 'Ada', changed_at: T0 })
  view.modules = ['m1', 'm2', 'm3'].map((m) => makeModule(m, { halted: true, desired: 'accept_and_defer', observed: converged ? 'accept_and_defer' : 'serving', converged, since: T0 }))
  return view
}

/** The kill switch of one module engaged. */
export function killed(module: string, converged = true): SwitchesView {
  const view = quiet()
  view.switches = view.switches.map((s) => (s.name === `kill_${module}` ? makeSwitch(s.name, { engaged: true, reason: 'bad batch', changed_by_name: 'Ada', changed_at: T0 }) : s))
  view.modules = view.modules.map((m) => (m.module === module ? makeModule(module, { halted: true, desired: 'accept_and_defer', observed: converged ? 'accept_and_defer' : 'serving', converged, since: T0 }) : m))
  return view
}
