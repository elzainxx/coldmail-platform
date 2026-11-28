// The ONE place a revealed credential lives. A module 3 password is held in a single `useRef`, rendered from it, and taken out of the page by `wipe`: its text is overwritten with an empty
// string and the reference is dropped. It is never put in a context, a store, the address, the document title, a toast, a log line, an error message or a test snapshot, and the page
// does not cache the answer (the repo has no query cache, and no browser storage may be used: auth/storage.test.ts scans the source for it).
//
// It is wiped when: the person presses Done, the time limit passes (60 seconds from the reveal), the page is left (the screen unmounts), the tab is hidden (`visibilitychange`) and the
// page is put away (`pagehide`). A string in JavaScript cannot be wiped from memory, only forgotten: what this does is make sure that nothing in this app keeps a reference to it, and that
// the only copy the page shows is in one input that disappears with it.
import { useCallback, useEffect, useReducer, useRef, useState } from 'react'

/** How long the credentials stay on the page. */
export const SECRET_TTL_MS = 60_000

/** The credentials as the screen shows them. `secret` is overwritten with '' by `wipe`. */
export interface Revealed {
  accountId: string
  host: string
  port: number
  username: string
  secret: string
}

/** Why the credentials left the page (the screen says it in words). */
export type WipeReason = 'done' | 'timeout' | 'hidden' | 'left'

export interface SecretHolder {
  /** what is held now, or null. Read it while rendering; never copy it into state. */
  held: Revealed | null
  hold: (r: Revealed) => void
  wipe: (why: WipeReason) => void
  /** why the last credentials left (null before any did, and while some are held) */
  gone: WipeReason | null
}

export function useSecretHolder(ttlMs: number = SECRET_TTL_MS): SecretHolder {
  const ref = useRef<Revealed | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const [, render] = useReducer((n: number) => n + 1, 0)
  const [gone, setGone] = useState<WipeReason | null>(null)

  const wipe = useCallback((why: WipeReason) => {
    if (timer.current !== null) clearTimeout(timer.current)
    timer.current = null
    const r = ref.current
    if (r === null) return
    r.secret = '' // overwrite the text before the reference goes
    ref.current = null
    setGone(why)
    render()
  }, [])

  const hold = useCallback(
    (r: Revealed) => {
      const old = ref.current
      if (old !== null) old.secret = ''
      if (timer.current !== null) clearTimeout(timer.current)
      ref.current = r
      setGone(null)
      timer.current = setTimeout(() => wipe('timeout'), ttlMs)
      render()
    },
    [ttlMs, wipe],
  )

  useEffect(() => {
    const onVisibility = () => {
      if (document.hidden || document.visibilityState === 'hidden') wipe('hidden')
    }
    const onPageHide = () => wipe('hidden')
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('pagehide', onPageHide)
    return () => {
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('pagehide', onPageHide)
      wipe('left')
    }
  }, [wipe])

  return { held: ref.current, hold, wipe, gone }
}
