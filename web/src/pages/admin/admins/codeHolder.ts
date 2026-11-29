// The ONE place an enrolment code lives on this screen (the same discipline as the break-glass screen's secretHolder.ts). A code is held in one `useRef`, rendered from it, and taken out of the page by `wipe`:
// its text is overwritten with an empty string and the reference is dropped. It is never put in a context, a store, the address, the document title, a toast, a log line or an error message, and
// nothing here uses browser storage (auth/storage.test.ts scans the source for it).
//
// It is wiped when: the person presses Done or the dialog closes (`done`), the time limit passes (`timeout`), the page is left (the screen unmounts: `left`), the tab is hidden (`visibilitychange`) and the
// page is put away (`pagehide`) (`hidden`). A string in JavaScript cannot be wiped from memory, only forgotten: what this does is make sure nothing in this app keeps a reference to it, and that the only
// copy the page shows is in one read-only input that disappears with it.
import { useCallback, useEffect, useReducer, useRef, useState } from 'react'

/** How long a code stays on the page when nobody closes the box: the code itself is valid for 30 minutes by default, and a person needs a few minutes to pass it on. */
export const CODE_TTL_MS = 5 * 60_000

/** The code as the box shows it. `code` is overwritten with '' by `wipe`. */
export interface HeldCode {
  /** whose code it is (their name, for the sentences) */
  name: string
  code: string
  /** when the platform stops accepting it (RFC 3339) */
  expiresAt: string
}

/** Why the code left the page (the screen says so in one sentence). */
export type CodeWipeReason = 'done' | 'timeout' | 'hidden' | 'left'

export interface CodeHolder {
  /** what is held now, or null. Read it while rendering; never copy it into state. */
  held: HeldCode | null
  hold: (h: HeldCode) => void
  wipe: (why: CodeWipeReason) => void
  /** why the last code left, while none is held (null before any did) */
  gone: CodeWipeReason | null
}

export function useCodeHolder(ttlMs: number = CODE_TTL_MS): CodeHolder {
  const ref = useRef<HeldCode | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const [, render] = useReducer((n: number) => n + 1, 0)
  const [gone, setGone] = useState<CodeWipeReason | null>(null)

  const wipe = useCallback((why: CodeWipeReason) => {
    if (timer.current !== null) clearTimeout(timer.current)
    timer.current = null
    const h = ref.current
    if (h === null) return
    h.code = '' // overwrite the text before the reference goes
    ref.current = null
    setGone(why)
    render()
  }, [])

  const hold = useCallback(
    (h: HeldCode) => {
      const old = ref.current
      if (old !== null) old.code = ''
      if (timer.current !== null) clearTimeout(timer.current)
      ref.current = h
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
