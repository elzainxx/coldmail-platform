// Which screen of the second step an ADMINISTRATOR is at: the platform says (GET /session/me, Docs/session-api.md), the app shows it. Phase 8: the answer is the platform's own record, never the
// `aal` of the token or the list of factors the sign-in service holds (an attacker who knows an administrator's password can make an `aal2` token and a factor there; the platform does not count them).
//
//   none     the person is not an administrator: nothing of the second step is ever offered (the admin area shows what an unknown address shows)
//   enrol    an administrator with no registered authenticator: the enrolment screen (the one-time code, then the picture and the first code)
//   verify   an administrator with one, whose session the platform has not verified: the code screen, with `factorId` (the platform's own factor, the only one it accepts)
//   ok       the platform has a live record of this session: the admin area
//
// The state is read once per sign-in, when the admin area is first entered, and again when something says it may have changed: a code was accepted (the screens call `reload`), or an admin call was
// refused because the platform has no live record of the session (`noteAdminRefused`: the session was signed out in another tab, ran out, or a new enrolment code removed the authenticator). Then the
// cookie is asked first (`session.refresh`): a session that no longer exists ends here and the sign-in page shows, instead of a code screen that could not work.
import { useEffect, useSyncExternalStore } from 'react'
import { setAdminRefusedHandler } from '../api/client.ts'
import { session } from './session.ts'
import { resetAdminState } from './useAdmin.ts'
import { useSession } from './useSession.ts'

export type AdminMfaState =
  | { status: 'idle' }
  | { status: 'loading' }
  | { status: 'failed' }
  | { status: 'none' }
  | { status: 'enrol' }
  | { status: 'verify'; factorId: string }
  | { status: 'ok'; factorId: string }

const IDLE: AdminMfaState = { status: 'idle' }
let state: AdminMfaState = IDLE
let generation = 0
const listeners = new Set<() => void>()

function set(next: AdminMfaState): void {
  state = next
  for (const l of [...listeners]) l()
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

/** Ask the platform where the second step stands. Several callers at once share the answer of the newest call. */
function read(): void {
  const mine = ++generation
  set({ status: 'loading' })
  session.me().then(
    (me) => {
      if (mine !== generation) return
      if (!me.admin) set({ status: 'none' })
      else if (me.adminMfa === 'enrol') set({ status: 'enrol' })
      else if (me.adminMfa === 'verify' && me.adminFactorId !== '') set({ status: 'verify', factorId: me.adminFactorId })
      else if (me.adminMfa === 'ok' && me.adminFactorId !== '') set({ status: 'ok', factorId: me.adminFactorId })
      else set({ status: 'failed' }) // an answer this app does not understand: never a guess that opens something
    },
    () => {
      if (mine === generation) set({ status: 'failed' })
    },
  )
}

function load(): void {
  if (state.status !== 'idle') return
  read()
}

/** Ask again (after a code was accepted, or when the person presses "Try again"). */
export function reloadAdminMfa(): void {
  read()
}

/** Forget the answer (a new person may be behind the next one). Called when the session is wiped; tests call it too. */
export function resetAdminMfa(): void {
  generation++
  set(IDLE)
}

session.onCleared(resetAdminMfa)

let refusing = false

/**
 * An admin call was refused because the platform does not hold a live record of this session (`mfa_required`) or because the person is no longer an administrator (`forbidden`). Called by
 * api/client.ts. One reaction at a time: the cookie is asked first (a session that was ended elsewhere ends here: the sign-in page shows), then the platform is asked again where the second step
 * stands (a session that is alive but unrecorded is sent to the code screen or, after a new enrolment code, to the enrolment screen), and for `forbidden` the answer to "is this an administrator?" too.
 */
export function noteAdminRefused(code: 'mfa_required' | 'forbidden'): void {
  if (refusing || state.status === 'idle') return
  refusing = true
  void (async () => {
    try {
      if (code === 'forbidden') resetAdminState()
      const outcome = await session.refresh()
      if (outcome === 'rejected') return // the session has ended itself: the sign-in page shows and `onCleared` forgot this state
      read()
    } finally {
      refusing = false
    }
  })()
}

// The API client tells this module when an admin call was refused for these two reasons (a registration, not an import of this file by the client: the client sits below `useAdmin` in the import graph).
setAdminRefusedHandler(noteAdminRefused)

/** The state of the second step of the signed-in person; reads it the first time somebody asks while signed in (and again after `resetAdminMfa`, which sets it back to "not asked"). */
export function useAdminMfa(): AdminMfaState {
  const { status } = useSession()
  const current = useSyncExternalStore(subscribe, () => state)
  useEffect(() => {
    if (status === 'signed-in' && current.status === 'idle') load()
  }, [status, current.status])
  return current
}
