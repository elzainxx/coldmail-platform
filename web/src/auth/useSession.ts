import { useSyncExternalStore } from 'react'
import { session, type SessionSnapshot } from './session.ts'
import type { Aal } from './sessionClient.ts'

/** The state of the session (signed out, password required, signed in, and what the user has proven). It re-renders when the state changes; the tokens are never exposed. */
export function useSession(): SessionSnapshot {
  return useSyncExternalStore(session.subscribe, session.getSnapshot)
}

/** What the signed-in user has proven in this session: 'aal1' (a password) or 'aal2' (a password and a TOTP code of this session); null when nobody is signed in. */
export function useAal(): Aal | null {
  return useSession().aal
}
