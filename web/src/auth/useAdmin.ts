// Is the signed-in user an admin? The answer is `is_admin` of GET /v1/me (the platform decides; a missing field is false), read once per sign-in and kept in memory until the
// session is wiped. It says nothing about the second step: the admin area needs `is_admin` AND `aal2` (decision 8), and pages/auth/MfaGate.tsx asks for the code.
import { useEffect, useSyncExternalStore } from 'react'
import { meApi } from '../api/endpoints.ts'
import { session } from './session.ts'
import { useSession } from './useSession.ts'

export type AdminStatus = 'idle' | 'loading' | 'ready' | 'failed'

export interface AdminState {
  status: AdminStatus
  isAdmin: boolean
}

const IDLE: AdminState = { status: 'idle', isAdmin: false }
let state: AdminState = IDLE
let generation = 0
const listeners = new Set<() => void>()

function set(next: AdminState): void {
  state = next
  for (const l of [...listeners]) l()
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

function load(): void {
  if (state.status === 'loading' || state.status === 'ready') return
  const mine = ++generation
  set({ status: 'loading', isAdmin: false })
  meApi.get().then(
    (me) => {
      if (mine === generation) set({ status: 'ready', isAdmin: me?.is_admin === true })
    },
    () => {
      if (mine === generation) set({ status: 'failed', isAdmin: false })
    },
  )
}

/** Forget the answer (a new person may be behind the next one). Called when the session is wiped; tests call it too. */
export function resetAdminState(): void {
  generation++
  set(IDLE)
}

session.onCleared(resetAdminState)

/** `{ status, isAdmin }` of the signed-in user; fetches `/v1/me` the first time somebody asks while signed in. `isAdmin` is false until the answer is in. */
export function useAdminStatus(): AdminState {
  const { status } = useSession()
  const current = useSyncExternalStore(subscribe, () => state)
  useEffect(() => {
    if (status === 'signed-in') load()
  }, [status])
  // "Forget the answer" (resetAdminState while still signed in: an admin call was refused as `forbidden`) asks again; a failed answer is not asked again by this line.
  useEffect(() => {
    if (status === 'signed-in' && current.status === 'idle') load()
  }, [status, current.status])
  return current
}

/** Is the signed-in user an admin (per `GET /v1/me`; a missing field is false)? False while it is not known: use `useAdminStatus` to tell "not yet" from "no". */
export function useIsAdmin(): boolean {
  return useAdminStatus().isAdmin
}
