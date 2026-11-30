import { useState, type FormEvent } from 'react'
import { authErrorText } from '../../auth/errors.ts'
import { SIGN_IN_PATH } from '../../auth/paths.ts'
import { session } from '../../auth/session.ts'
import { t } from '../../copy/index.ts'
import { Link } from '../../router.tsx'
import { Button, FormField, TextInput } from '../../ui/index.ts'
import { AuthHeading } from './AuthPanel.tsx'

/**
 * Ask for a reset link. The answer is the SAME sentence whether or not the address has an account (so the page cannot be used to find out who has one);
 * only a request that could not be made at all is reported.
 */
export function ForgotPasswordPage() {
  const [email, setEmail] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [sent, setSent] = useState(false)
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    if (email.trim() === '') {
      setError(t('auth.forgot.missing'))
      return
    }
    setError(null)
    setBusy(true)
    try {
      await session.recover(email.trim())
      setSent(true)
    } catch (err) {
      setError(authErrorText(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section>
      <AuthHeading title={t('auth.forgot.title')} description={sent ? undefined : t('auth.forgot.intro')} />
      {sent ? (
        <div className="rounded-card bg-surface p-card hairline-ring">
          <p role="status" className="text-base text-ink-2">
            {t('auth.forgot.sent')}
          </p>
        </div>
      ) : (
        <form onSubmit={submit} noValidate className="flex flex-col gap-4">
          <FormField label={t('auth.field.email')} error={error} required>
            <TextInput type="email" name="email" autoComplete="username" autoCapitalize="none" spellCheck={false} value={email} onChange={(e) => setEmail(e.target.value)} />
          </FormField>
          <Button type="submit" variant="primary" busy={busy} className="mt-2 w-full">
            {busy ? t('auth.forgot.working') : t('auth.forgot.submit')}
          </Button>
        </form>
      )}
      <p className="mt-4 text-sm">
        <Link to={SIGN_IN_PATH} className="inline-flex min-h-11 items-center">
          {t('auth.forgot.back')}
        </Link>
      </p>
    </section>
  )
}
