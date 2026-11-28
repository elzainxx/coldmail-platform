// One recorded view of a user's content, as state: `load(fn)` is called from a CLICK (never from an effect or a timer, because every call writes an audit row on the server), and
// `clear()` forgets everything that was read. The state lives in the screen that owns the hook: when that screen leaves the page, or the section is collapsed and `clear()` is called,
// nothing of the content stays in memory.
//
//   status 'idle'      nothing was asked (or it was cleared)
//   status 'loading'   a request is running (an older answer that comes back after a newer load, or after clear(), is dropped)
//   status 'ready'     `data` holds the answer
//   status 'failed'    `error` holds the refusal; there is NO data (an audit_unavailable answer carries none, and an earlier page is dropped with it)
import { useCallback, useEffect, useRef, useState } from 'react'
import { isAbortError, type ApiError } from '../../../api/errors.ts'
import { asApiError } from '../../jobs/useRemote.ts'

export type ContentStatus = 'idle' | 'loading' | 'ready' | 'failed'

export interface ContentView<T> {
  status: ContentStatus
  data: T | undefined
  error: ApiError | null
  load: (fn: (signal: AbortSignal) => Promise<T>) => void
  /** Ask again the way the last load asked (a recorded view of its own). */
  retry: () => void
  clear: () => void
}

interface State<T> {
  status: ContentStatus
  data: T | undefined
  error: ApiError | null
}

const IDLE = { status: 'idle', data: undefined, error: null } as const

export function useContentView<T>(): ContentView<T> {
  const [state, setState] = useState<State<T>>(IDLE)
  const generation = useRef(0)
  const controller = useRef<AbortController | null>(null)
  const last = useRef<((signal: AbortSignal) => Promise<T>) | null>(null)

  const stop = useCallback(() => {
    generation.current++
    controller.current?.abort()
    controller.current = null
  }, [])

  useEffect(() => stop, [stop]) // leaving the screen aborts what is in flight and drops its answer

  const load = useCallback(
    (fn: (signal: AbortSignal) => Promise<T>) => {
      stop()
      last.current = fn
      const mine = generation.current
      const ctl = new AbortController()
      controller.current = ctl
      // the page being left stays on screen while the next one loads; a failure drops it
      setState((s) => ({ status: 'loading', data: s.data, error: null }))
      fn(ctl.signal).then(
        (data) => {
          if (mine === generation.current) setState({ status: 'ready', data, error: null })
        },
        (e: unknown) => {
          if (mine !== generation.current || isAbortError(e)) return
          setState({ status: 'failed', data: undefined, error: asApiError(e) })
        },
      )
    },
    [stop],
  )

  const retry = useCallback(() => {
    if (last.current !== null) load(last.current)
  }, [load])

  const clear = useCallback(() => {
    stop()
    last.current = null
    setState(IDLE)
  }, [stop])

  return { ...state, load, retry, clear }
}
