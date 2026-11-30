// A small form in a dialog that asks for a REASON (3 to 500 characters) and does one thing with it: the shape of every action an administrator takes here (acting for a user's job,
// starting a view as a user). The confirm button is named for what it does, never "OK"; a reason that is too short is refused here, before any request; the API's own
// `reason_required` is shown under the field; any other refusal is shown in the dialog (which stays open) in the words of the catalogue; the button is busy while the request runs and a
// second click or Enter does nothing. The text lives in the form, which exists only while the dialog is open, so it is gone when the dialog closes.
import { useRef, useState, type FormEvent, type ReactNode } from 'react'
import { isAbortError, type ApiError } from '../../../api/errors.ts'
import { errorReference, errorText, t } from '../../../copy/index.ts'
import { Button, Dialog, FormField, TextArea, type ButtonVariant } from '../../../ui/index.ts'
import { asApiError } from '../../jobs/useRemote.ts'

export const REASON_MIN = 3
export const REASON_MAX = 500

export interface ReasonDialogProps {
  open: boolean
  title: string
  description?: ReactNode
  /** the button that does it, named for the action ("Pause the job") */
  confirmLabel: string
  confirmVariant?: ButtonVariant
  /** Do the thing with the (trimmed) reason. Resolve when it was done (the owner closes the dialog); reject with the ApiError to show it here. */
  onSubmit: (reason: string) => Promise<void>
  onClose: () => void
}

export function ReasonDialog({ open, title, description, confirmLabel, confirmVariant = 'primary', onSubmit, onClose }: ReasonDialogProps) {
  const [busy, setBusy] = useState(false)
  // the form is mounted only while the dialog is open, so the typed reason and any error are forgotten with it
  return (
    <Dialog open={open} title={title} description={description} onClose={onClose} dismissible={!busy} size="md">
      <ReasonForm confirmLabel={confirmLabel} confirmVariant={confirmVariant} onSubmit={onSubmit} onClose={onClose} onBusy={setBusy} />
    </Dialog>
  )
}

interface FormProps {
  confirmLabel: string
  confirmVariant: ButtonVariant
  onSubmit: (reason: string) => Promise<void>
  onClose: () => void
  onBusy: (busy: boolean) => void
}

function ReasonForm({ confirmLabel, confirmVariant, onSubmit, onClose, onBusy }: FormProps) {
  const [reason, setReason] = useState('')
  const [tooShort, setTooShort] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<ApiError | null>(null)
  const inFlight = useRef(false)

  const length = reason.trim().length
  // The API's own refusal of a missing reason is shown beside the field; every other refusal is the dialog's.
  const fieldError = tooShort ? t('admin.monitor.reason.tooShort') : error?.code === 'reason_required' ? errorText(error) : null
  const formError = error !== null && error.code !== 'reason_required' ? error : null

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (inFlight.current) return // one request at a time: a second click or Enter never posts twice
    const trimmed = reason.trim()
    if (trimmed.length < REASON_MIN) {
      setTooShort(true)
      return
    }
    inFlight.current = true
    setBusy(true)
    onBusy(true)
    setError(null)
    try {
      await onSubmit(trimmed)
    } catch (err) {
      if (!isAbortError(err)) setError(asApiError(err))
    } finally {
      inFlight.current = false
      setBusy(false)
      onBusy(false)
    }
  }

  return (
    <form onSubmit={(e) => void submit(e)} className="flex flex-col gap-4" noValidate>
      <FormField
        label={t('admin.monitor.reason.label')}
        required
        hint={t('admin.monitor.reason.hint', { count: length, max: REASON_MAX, min: REASON_MIN })}
        error={fieldError}
      >
        <TextArea
          value={reason}
          maxLength={REASON_MAX}
          rows={3}
          onChange={(e) => {
            setReason(e.target.value)
            setTooShort(false)
          }}
        />
      </FormField>
      {formError !== null && (
        <div role="alert" className="flex flex-col gap-1 rounded-field bg-status-invalid-bg px-4 py-3 text-sm text-status-invalid">
          <p>{errorText(formError)}</p>
          {errorReference(formError) !== null && <p className="text-xs">{errorReference(formError)}</p>}
        </div>
      )}
      <div className="flex flex-wrap justify-end gap-3 border-t border-hairline-soft pt-4">
        <Button onClick={onClose} disabled={busy}>
          {t('admin.monitor.reason.back')}
        </Button>
        <Button type="submit" variant={confirmVariant} busy={busy}>
          {confirmLabel}
        </Button>
      </div>
    </form>
  )
}
