// Every action of the admin console that changes something asks for a reason (decision 10): a labelled box of 3 to 500 characters with a live counter, the API's own refusal of a
// missing reason shown inline, a button named for what it does, and the answer (an error line here, the success in the page's result note). Double submit is impossible: the button is
// busy while a request runs and the dialog cannot be dismissed. Nothing is typed into a dialog that is closed: it is mounted only while open, so every opening starts empty.
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { isAbortError, isApiError, type ApiError } from '../../../api/errors.ts'
import { errorReference, errorText, t } from '../../../copy/index.ts'
import { Button, Dialog, FormField, TextArea, type ButtonVariant } from '../../../ui/index.ts'

export const REASON_MIN = 3
export const REASON_MAX = 500

/** The length the API counts: the characters of the trimmed reason. */
export function reasonLength(reason: string): number {
  return Array.from(reason.trim()).length
}

/** The line that says what is wrong with a reason before it is sent, or null when it is fine. */
export function reasonProblem(reason: string): string | null {
  const n = reasonLength(reason)
  if (n < REASON_MIN) return t('admin.modules.reason.tooShort')
  if (n > REASON_MAX) return t('admin.modules.reason.tooLong')
  return null
}

export interface ReasonFieldProps {
  value: string
  onChange: (value: string) => void
  error?: string | null
  /** `name` of the textarea (a form on the page may have two) */
  name?: string
  label?: string
}

/** The reason box: label, the hint, the live count, the inline error. */
export function ReasonField({ value, onChange, error, name = 'reason', label }: ReasonFieldProps) {
  return (
    <FormField
      label={label ?? t('admin.modules.reason.label')}
      required
      error={error}
      hint={
        <>
          {t('admin.modules.reason.hint')} <span>{t('admin.modules.reason.count', { count: reasonLength(value) })}</span>
        </>
      }
    >
      <TextArea name={name} rows={3} maxLength={REASON_MAX} value={value} onChange={(e) => onChange(e.target.value)} spellCheck autoComplete="off" />
    </FormField>
  )
}

/** Is this the API refusing the reason (missing or not 3 to 500 characters)? */
export function isReasonRefusal(err: unknown): err is ApiError {
  if (!isApiError(err)) return false
  return err.code === 'reason_required' || (err.code === 'validation_failed' && err.details?.['field'] === 'reason')
}

export interface ReasonDialogProps {
  open: boolean
  title: string
  description?: ReactNode
  /** the button that does it, named for what it does */
  confirmLabel: string
  /** the look of that button: graphite (the default), or the danger pill for a move that halts something */
  confirmVariant?: ButtonVariant
  onClose: () => void
  /**
   * Make the call with the trimmed reason. Resolve when it is done (the owner then closes the dialog and shows the result); reject to show the failure inside the dialog and keep it open.
   */
  onSubmit: (reason: string) => Promise<void>
  /** Fields above the reason (an editor) check themselves here and show their own inline error; return false to stop before any request is made. */
  beforeSubmit?: () => boolean
  /** The line for a failed call, when the screen has a more specific one than the catalogue's (a conflict that means one thing here). */
  describeError?: (err: ApiError) => string | null
  /** an extra line under the error (what to do next) */
  errorHint?: (err: ApiError) => string | null
  children?: ReactNode
}

export function ReasonDialog(props: ReasonDialogProps) {
  if (!props.open) return null
  return <OpenReasonDialog {...props} />
}

function OpenReasonDialog({ title, description, confirmLabel, confirmVariant = 'primary', onClose, onSubmit, beforeSubmit, describeError, errorHint, children }: ReasonDialogProps) {
  const formId = useId()
  const [reason, setReason] = useState('')
  const [reasonError, setReasonError] = useState<string | null>(null)
  const [failure, setFailure] = useState<{ text: string; hint: string | null; reference: string | null } | null>(null)
  const [busy, setBusy] = useState(false)
  const inflight = useRef(false)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (inflight.current) return
    setFailure(null)
    const ownOk = beforeSubmit?.() ?? true
    const problem = reasonProblem(reason)
    setReasonError(problem)
    if (!ownOk || problem !== null) return
    inflight.current = true
    setBusy(true)
    try {
      await onSubmit(reason.trim())
    } catch (err) {
      if (isAbortError(err) || !mounted.current) return
      if (isReasonRefusal(err)) {
        setReasonError(errorText(err)) // the shared line for a reason the platform refuses, beside the box it is about
        return
      }
      if (isApiError(err)) {
        setFailure({ text: describeError?.(err) ?? errorText(err), hint: errorHint?.(err) ?? null, reference: errorReference(err) })
      } else {
        setFailure({ text: t('error.unknown'), hint: null, reference: null })
      }
    } finally {
      inflight.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <Dialog
      open
      title={title}
      description={description}
      onClose={onClose}
      dismissible={!busy}
      footer={
        <>
          <Button onClick={onClose} disabled={busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant={confirmVariant} busy={busy}>
            {confirmLabel}
          </Button>
        </>
      }
    >
      <form id={formId} onSubmit={(e) => void submit(e)} noValidate className="flex flex-col gap-4">
        {children}
        <ReasonField value={reason} onChange={setReason} error={reasonError} />
        {failure !== null && (
          <div role="alert" className="rounded-field bg-status-invalid-bg px-4 py-3 text-sm text-status-invalid">
            <p>{failure.text}</p>
            {failure.hint !== null && <p className="mt-1">{failure.hint}</p>}
            {failure.reference !== null && <p className="mt-1 text-xs">{failure.reference}</p>}
          </div>
        )}
      </form>
    </Dialog>
  )
}
