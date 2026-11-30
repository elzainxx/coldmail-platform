// The parts every change of the admin console is made of (Phase 7, web-common rule 2): a reason field (3 to 500 characters, a live counter, the platform's `reason_required` shown inline),
// one place that runs an action once at a time, and the place its result is announced and kept on screen. The unit cost screens use the same ones.
import { useCallback, useRef, useState, type ReactNode } from 'react'
import { isAbortError, isApiError } from '../../../api/errors.ts'
import { errorReference, errorText, t, type CopyKey } from '../../../copy/index.ts'
import { FormField, TextArea } from '../../../ui/index.ts'
import { FailureNote, type Failure } from '../../suppressions/Failure.tsx'

// ---- the reason ----

export const REASON_MIN = 3
export const REASON_MAX = 500

/** How many characters a reason has once trimmed, counted the way the platform counts them: whole characters, not UTF-16 units. */
export function reasonLength(value: string): number {
  return [...value.trim()].length
}

/** What is wrong with a reason before it is sent, as a copy key; null when it is fine. */
export function reasonProblem(value: string): CopyKey | null {
  const n = reasonLength(value)
  if (n < REASON_MIN) return 'admin.users.reason.tooShort'
  if (n > REASON_MAX) return 'admin.users.reason.tooLong'
  return null
}

export interface ReasonFieldProps {
  value: string
  onChange: (value: string) => void
  /** a sentence to show under the field (the form's own check, or the platform's refusal of the reason) */
  error?: string | null
}

/** The labelled reason textarea of every change. The counter updates as the person types and is part of the field's description. */
export function ReasonField({ value, onChange, error }: ReasonFieldProps) {
  const n = reasonLength(value)
  return (
    <FormField
      label={t('admin.users.reason.label')}
      required
      hint={
        <>
          {t('admin.users.reason.hint')} <span data-testid="reason-count" className="tabular-nums">{t('admin.users.reason.count', { n })}</span>
        </>
      }
      error={error}
    >
      <TextArea name="reason" rows={3} autoComplete="off" value={value} onChange={(e) => onChange(e.target.value)} />
    </FormField>
  )
}

// ---- a failed call, in words ----

/** A failed call as the console shows it: the one line, the reference to quote, and which input the platform says is wrong (`details.field`), if it says. */
export interface AdminFailure extends Failure {
  code: string
  field: string | undefined
}

/** `overrides` maps a code to a line that says it better for THIS form (a conflict of "disable" is not a conflict of "grant"). The server's own sentence is never shown. */
export function adminFailureOf(err: unknown, overrides: Partial<Record<string, CopyKey>> = {}): AdminFailure {
  if (!isApiError(err)) return { text: t('error.unknown'), reference: null, code: 'unknown', field: undefined }
  const override = overrides[err.code]
  return { text: override === undefined ? errorText(err) : t(override), reference: errorReference(err), code: err.code, field: err.field }
}

/** The failure line for the reason field (the platform refused the reason itself), or null when the failure is about something else. */
export function reasonErrorOf(failure: AdminFailure | null): string | null {
  if (failure === null) return null
  return failure.code === 'reason_required' || (failure.code === 'validation_failed' && failure.field === 'reason') ? failure.text : null
}

// ---- running an action once at a time ----

export type RunResult<R> = { ok: true; value: R } | { ok: false }

export interface ActionRunner {
  busy: boolean
  failure: AdminFailure | null
  /** the success sentence of the last action that worked, until the next one starts */
  done: string | null
  /** runs `work` unless one is running already (a second click, a second Enter): the answer of a refused call is `{ ok: false }` and nothing was sent */
  run: <R>(work: () => Promise<R>, success: (value: R) => string, overrides?: Partial<Record<string, CopyKey>>) => Promise<RunResult<R>>
  clear: () => void
}

export function useAction(): ActionRunner {
  const inFlight = useRef(false) // a ref, not state: two clicks in the same tick both see the state of before the first
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<AdminFailure | null>(null)
  const [done, setDone] = useState<string | null>(null)

  const run = useCallback(async <R,>(work: () => Promise<R>, success: (value: R) => string, overrides?: Partial<Record<string, CopyKey>>): Promise<RunResult<R>> => {
    if (inFlight.current) return { ok: false }
    inFlight.current = true
    setBusy(true)
    setFailure(null)
    setDone(null)
    try {
      const value = await work()
      setDone(success(value))
      return { ok: true, value }
    } catch (err) {
      if (!isAbortError(err)) setFailure(adminFailureOf(err, overrides))
      return { ok: false }
    } finally {
      inFlight.current = false
      setBusy(false)
    }
  }, [])

  const clear = useCallback(() => {
    setFailure(null)
    setDone(null)
  }, [])

  return { busy, failure, done, run, clear }
}

// ---- where the result stays ----

export interface ActionResultProps {
  runner: Pick<ActionRunner, 'failure' | 'done'>
  /** a failure that belongs to an input of the form is shown there, not here */
  hideFailure?: boolean
}

/**
 * The result of an action: the success sentence in a live region that is in the page from the start (so a screen reader announces its text when it appears) and the failure as an alert.
 * Both stay on screen until the next action starts.
 */
export function ActionResult({ runner, hideFailure = false }: ActionResultProps): ReactNode {
  return (
    <>
      <div role="status" aria-live="polite" className={runner.done === null ? 'sr-only' : 'rounded-panel bg-status-valid-bg px-4 py-3 text-sm text-status-valid'}>
        {runner.done}
      </div>
      {runner.failure !== null && !hideFailure && <FailureNote failure={runner.failure} />}
    </>
  )
}
