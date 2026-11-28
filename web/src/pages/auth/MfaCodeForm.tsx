import { useState, type FormEvent } from 'react'
import { authErrorKeyOf } from '../../auth/errors.ts'
import { t } from '../../copy/index.ts'
import { Button, FormField, TextInput } from '../../ui/index.ts'

/** The six digits of a code as typed or pasted (spaces and dashes the app shows between groups are dropped), or null when it is not six digits. */
export function codeDigits(typed: string): string | null {
  const digits = typed.replace(/[\s-]/g, '')
  return /^[0-9]{6}$/.test(digits) ? digits : null
}

export interface MfaCodeFormProps {
  /** the button's words and the words while the code is being checked */
  submitLabel: string
  workingLabel: string
  /** Called with the six digits. A rejection is shown as the line of its kind (a wrong code: auth.error.mfa_invalid_code) and the field is emptied. */
  onCode: (code: string) => Promise<void>
}

/**
 * The one field of the second step: a 6-digit code, with a label, `autocomplete="one-time-code"` (a phone offers the code it just received) and a numeric keyboard.
 * The code is a one-time value of 30 seconds; it is held in this field only, handed to onCode and emptied, and it is in no address and no log.
 */
export function MfaCodeForm({ submitLabel, workingLabel, onCode }: MfaCodeFormProps) {
  const [code, setCode] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    const digits = codeDigits(code)
    if (digits === null) {
      setError(t('auth.mfa.code.missing'))
      return
    }
    setError(null)
    setBusy(true)
    try {
      await onCode(digits)
    } catch (err) {
      setError(t(authErrorKeyOf(err)))
    } finally {
      setCode('')
      setBusy(false)
    }
  }

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-3">
      <FormField label={t('auth.mfa.code.label')} hint={t('auth.mfa.code.hint')} error={error} required>
        <TextInput
          type="text"
          name="one-time-code"
          inputMode="numeric"
          autoComplete="one-time-code"
          autoCapitalize="none"
          spellCheck={false}
          maxLength={7}
          value={code}
          onChange={(e) => setCode(e.target.value)}
        />
      </FormField>
      <div>
        <Button type="submit" variant="primary" busy={busy}>
          {busy ? workingLabel : submitLabel}
        </Button>
      </div>
    </form>
  )
}
