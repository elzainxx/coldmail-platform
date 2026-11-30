// The result of the last action of a section, kept on screen until the next one (Phase 7 web rule 2): a success or a plain note is announced politely, an error at once. The two live
// regions are always in the page, so a screen reader hears a result that arrives later. Never the module's text: the line is a sentence of the catalogue.
import type { ReactNode } from 'react'
import { isApiError } from '../../../api/errors.ts'
import { errorReference, errorText, t } from '../../../copy/index.ts'
import { Button, cx } from '../../../ui/index.ts'

export type ResultTone = 'success' | 'info' | 'error'

export interface Result {
  tone: ResultTone
  text: string
  /** the value an action read back, shown after the sentence */
  value?: string
  /** a second line (a note about what to do next) */
  hint?: string
  reference?: string | null
}

const TONE: Record<ResultTone, string> = {
  success: 'bg-status-valid-bg text-status-valid',
  info: 'bg-status-sent-bg text-status-sent',
  error: 'bg-status-invalid-bg text-status-invalid',
}

/** The result for a failed call: the catalogue's line for the error (or the one the screen chose) and the reference to give to support. */
export function failureResult(err: unknown, text?: string | null): Result {
  if (!isApiError(err)) return { tone: 'error', text: t('error.unknown') }
  return { tone: 'error', text: text ?? errorText(err), reference: errorReference(err) }
}

export interface ResultNoteProps {
  result: Result | null
  onDismiss: () => void
  className?: string
}

export function ResultNote({ result, onDismiss, className }: ResultNoteProps) {
  const body = (r: Result): ReactNode => (
    <div className="flex items-start justify-between gap-3">
      <div className="min-w-0">
        <p>{r.text}</p>
        {r.value !== undefined && <code className="mt-1 block font-mono text-sm break-all whitespace-pre-wrap">{r.value}</code>}
        {r.hint !== undefined && <p className="mt-1">{r.hint}</p>}
        {r.reference !== undefined && r.reference !== null && <p className="mt-1 text-xs">{r.reference}</p>}
      </div>
      <Button size="sm" onClick={onDismiss}>
        {t('admin.modules.result.close')}
      </Button>
    </div>
  )
  return (
    <div className={className}>
      <div role="status" aria-label={t('admin.modules.result.region')}>
        {result !== null && result.tone !== 'error' && <div className={cx('rounded-field px-4 py-3 text-sm', TONE[result.tone])}>{body(result)}</div>}
      </div>
      {result !== null && result.tone === 'error' && (
        <div role="alert" className={cx('rounded-field px-4 py-3 text-sm', TONE.error)}>
          {body(result)}
        </div>
      )}
    </div>
  )
}
