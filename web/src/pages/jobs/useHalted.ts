// useHalted(module): is new work paused for this kind of job? (Phase 8: the panic switch, or the kill switch of the job's module.)
//
// The answer is `halted_modules` of GET /v1/me, which says which kinds of job are paused and nothing else (never why, never who). It is read when the screen opens and again every 30 seconds
// while the tab is visible, so a banner appears (and goes) without a reload; a failure to read says "not paused", because the platform refuses a confirm or a resume of a paused kind
// whatever this screen shows (`503 platform_halted`): the banner and the disabled button are courtesy, the refusal is the rule. `refresh` reads again at once (after such a refusal).
import { meApi } from '../../api/endpoints.ts'
import { usePolling } from '../../api/poll.ts'
import { useRemote } from './useRemote.ts'

/** How often a screen that offers Start or Resume asks again while the tab is visible. */
export const HALTED_POLL_MS = 30_000

export interface Halted {
  /** new work is paused for this kind of job */
  halted: boolean
  /** read GET /v1/me again now */
  refresh: () => void
}

export function useHalted(module: string): Halted {
  const me = useRemote((signal) => meApi.get({ signal }), [])
  usePolling((signal) => me.refresh(signal), HALTED_POLL_MS)
  const { refresh } = me
  const modules = me.data?.halted_modules
  return { halted: Array.isArray(modules) && modules.includes(module), refresh: () => void refresh() }
}
