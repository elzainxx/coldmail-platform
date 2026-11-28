// The state of "viewing the app as a user" (Phase 7, decision 12): who is being viewed, until when, and whether the question "is a view already open?" has been asked after a reload.
//
// The ONE id that matters is the impersonation's, sent as the header X-Impersonation by the API client once `setImpersonation(id)` has been called (api/client.ts). It lives in memory only (the
// client's module variable and this store); a page reload forgets both, and `restoreImpersonation` asks the platform whether this administrator still has a window open
// (GET /v1/admin/impersonations/current) and, if so, takes it up again. Nothing is ever written to the browser's storage.
//
//   beginImpersonation(imp)      a window was just opened (201): header on, state active
//   finishImpersonation(how)     header off. `how` is 'ended' (the administrator pressed End) or 'lost' (it ran out, or ended elsewhere): a lost one leaves a notice for the banner
//   restoreImpersonation()       once per sign-in, for an administrator at aal2: ask the platform and take up an open window
//   endBecauseInvalid()          the platform said the window is no good (expired, ended elsewhere): header off, a notice, back to /admin/users
//   useImpersonation()           the state, for the banner and for ImpersonationKey
//
// The only module outside the API client that calls setImpersonation is this one.
import { useSyncExternalStore } from 'react'
import { adminImpersonationApi } from '../../../api/adminImpersonation.ts'
import type { AdminImpersonation } from '../../../api/adminTypesMonitor.ts'
import { setImpersonation } from '../../../api/client.ts'
import { session } from '../../../auth/session.ts'
import { navigate } from '../../../router.tsx'

export type RestoreStatus = 'unasked' | 'asking' | 'done' | 'failed'

export interface ImpersonationState {
  /** the window being viewed, or null */
  current: AdminImpersonation | null
  /** where the once-per-sign-in question stands */
  restore: RestoreStatus
  /** set when a view ended without the administrator pressing End: the banner says so, once */
  notice: 'ended' | null
}

const INITIAL: ImpersonationState = { current: null, restore: 'unasked', notice: null }

let state: ImpersonationState = INITIAL
/** Bumped whenever the person behind the memory may have changed: an answer that comes back after a bump belongs to nobody. */
let generation = 0
const listeners = new Set<() => void>()

function set(next: ImpersonationState): void {
  state = next
  for (const l of [...listeners]) l()
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

/** Forget everything (a new person may be behind the next session). Called when the session is wiped; tests call it too. The API client has already dropped the header by then. */
export function resetImpersonationState(): void {
  generation++
  setImpersonation(null)
  set(INITIAL)
}

session.onCleared(resetImpersonationState)

/** A window was just opened: send its id with every call from now on. */
export function beginImpersonation(imp: AdminImpersonation): void {
  generation++
  setImpersonation(imp.id)
  set({ current: imp, restore: 'done', notice: null })
}

/** The header goes off and the window is forgotten. 'lost' leaves a notice (the administrator did not choose this). */
export function finishImpersonation(how: 'ended' | 'lost'): void {
  generation++
  setImpersonation(null)
  set({ current: null, restore: 'done', notice: how === 'lost' ? 'ended' : null })
}

export function dismissImpersonationNotice(): void {
  if (state.notice !== null) set({ ...state, notice: null })
}

/**
 * The platform said the view is no longer valid (the window ran out, or it was ended in another tab): drop it, leave a notice and go back to the admin area.
 * The API client calls nothing of this on its own; the banner's own check calls it, and so may anything that meets the error code `impersonation_invalid`.
 */
export function endBecauseInvalid(): void {
  if (state.current === null) return // several calls failing together report the same fault: the first one is the only one that counts
  finishImpersonation('lost')
  navigate('/admin/users', { replace: true })
}

/** Ask once per sign-in whether this administrator has a window open, and take it up. Safe to call from every render: only the first call does anything. */
export async function restoreImpersonation(): Promise<void> {
  if (state.restore !== 'unasked') return
  const mine = ++generation
  set({ ...state, restore: 'asking' })
  try {
    const answer = await adminImpersonationApi.current()
    if (mine !== generation) return // signed out, or a view was started or ended meanwhile
    const imp = answer?.impersonation ?? null
    if (imp !== null) setImpersonation(imp.id)
    set({ current: imp, restore: 'done', notice: state.notice })
  } catch {
    // The question could not be asked (no network): the administrator keeps working as themselves, which is what the server also thinks. The next sign-in asks again.
    if (mine === generation) set({ ...state, restore: 'failed' })
  }
}

/** The state of the view, re-rendering on a change. `id` is what the page tree is keyed by. */
export function useImpersonation(): ImpersonationState & { id: string | null } {
  const s = useSyncExternalStore(subscribe, () => state)
  return { ...s, id: s.current?.id ?? null }
}
