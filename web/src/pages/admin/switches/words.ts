// The words and the small rules of the switches screens: the typed word, the polling pace, which module is in which phase, and the module's dial value as a sentence. Shared by the page and by
// the bar that shows on every admin page.
import type { ModuleHalt, SwitchRow, SwitchesView } from '../../../api/adminTypesSwitches.ts'
import { maybeT, t } from '../../../copy/index.ts'
import type { StatusToken } from '../../../ui/index.ts'

/** The word an administrator types to engage a switch. Asked for the panic switch and for every kill switch alike. */
export const PANIC_WORD = 'PANIC'

/** How often the screens ask the platform again while a switch is engaged or a module has not caught up, and while nothing is. */
export const FAST_POLL_MS = 5_000
export const IDLE_POLL_MS = 30_000

export const switchRow = (view: SwitchesView | undefined, name: string): SwitchRow | undefined => view?.switches.find((s) => s.name === name)
export const moduleRow = (view: SwitchesView | undefined, module: string): ModuleHalt | undefined => view?.modules.find((m) => m.module === module)

export const anyEngaged = (view: SwitchesView | undefined): boolean => view?.switches.some((s) => s.engaged) === true
/** A module the platform has an address for that has not yet reached what is asked of it (halting, or being put back). */
export const anyUnconverged = (view: SwitchesView | undefined): boolean => view?.modules.some((m) => m.configured && !m.converged) === true

/** Fast while anything is engaged or any module has not caught up; slow otherwise. */
export const pollMs = (view: SwitchesView | undefined): number => (anyEngaged(view) || anyUnconverged(view) ? FAST_POLL_MS : IDLE_POLL_MS)

export type ModulePhase = 'notConfigured' | 'halted' | 'halting' | 'restoring' | 'running'

/** Where one module stands, in the words of the screen: halted and confirmed, halting (waiting for the module), restoring (being put back), running, or not configured. */
export function phaseOf(m: ModuleHalt): ModulePhase {
  if (!m.configured) return 'notConfigured'
  if (m.halted) return m.converged ? 'halted' : 'halting'
  return m.converged ? 'running' : 'restoring'
}

export function phaseToken(phase: ModulePhase): StatusToken {
  switch (phase) {
    case 'halted':
      return 'invalid'
    case 'halting':
    case 'restoring':
      return 'risky'
    case 'running':
      return 'valid'
    default:
      return 'unknown'
  }
}

/** The module's dial value as a sentence part; a word it has no line for reads "another setting", never as the word. */
export function observedText(word: string | null): string {
  if (word === null) return t('admin.switches.observed.other')
  return maybeT(`admin.switches.observed.${word}`) ?? t('admin.switches.observed.other')
}

const LIST = new Intl.ListFormat('en', { style: 'long', type: 'conjunction' })
/** "Module 1", "Module 1 and Module 2", "Module 1, Module 2, and Module 3". */
export const listOf = (names: string[]): string => LIST.format(names)

/** The modules a switch halts: the panic halts all three, a kill switch its own. */
export function haltedModules(view: SwitchesView | undefined): string[] {
  return (view?.modules ?? []).filter((m) => m.halted).map((m) => m.module)
}
