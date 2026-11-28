// A change that needs nothing but a reason (disable or enable a user, disable module 3): a heading, one sentence of what it does, the reason field, a button named for the action,
// and the result kept under it. The form refuses a reason that is too short or too long before anything is sent, shows the platform's own refusal of the reason inline, and cannot be sent twice.
import { useId, useState, type FormEvent } from 'react'
import { t, type CopyKey } from '../../../copy/index.ts'
import { Button } from '../../../ui/index.ts'
import { ActionResult, ReasonField, reasonErrorOf, reasonProblem, useAction } from './adminForm.tsx'

export interface ReasonActionFormProps<R> {
  title: string
  intro: string
  /** the button: named for what it does */
  submitLabel: string
  variant?: 'primary' | 'danger'
  send: (reason: string) => Promise<R>
  /** the sentence that says what was done */
  success: (value: R) => string
  /** a line that says a refusal of THIS action better than the general one, by the code of the refusal */
  overrides?: Partial<Record<string, CopyKey>>
  /** the change was made: the screen asks for the new state */
  onDone: (value: R) => void
}

export function ReasonActionForm<R>({ title, intro, submitLabel, variant = 'primary', send, success, overrides, onDone }: ReasonActionFormProps<R>) {
  const runner = useAction()
  const [reason, setReason] = useState('')
  const [reasonError, setReasonError] = useState<string | null>(null)
  const headingId = useId()

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const problem = reasonProblem(reason)
    setReasonError(problem === null ? null : t(problem))
    if (problem !== null) return
    const result = await runner.run(() => send(reason.trim()), success, overrides)
    if (result.ok) {
      setReason('')
      onDone(result.value)
    }
  }

  const refused = reasonErrorOf(runner.failure)
  return (
    <form method="post" noValidate aria-labelledby={headingId} onSubmit={(e) => void submit(e)} className="flex flex-col gap-3">
      <div>
        <h3 id={headingId} className="text-base font-semibold text-fg">
          {title}
        </h3>
        <p className="mt-1 text-sm text-fg-muted">{intro}</p>
      </div>
      <ReasonField value={reason} onChange={setReason} error={reasonError ?? refused} />
      <div>
        <Button type="submit" variant={variant} busy={runner.busy}>
          {submitLabel}
        </Button>
      </div>
      <ActionResult runner={runner} hideFailure={refused !== null} />
    </form>
  )
}
