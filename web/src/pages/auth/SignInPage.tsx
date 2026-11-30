import { useState, type FormEvent } from 'react'
import { authErrorText } from '../../auth/errors.ts'
import { FORGOT_PASSWORD_PATH } from '../../auth/paths.ts'
import { session } from '../../auth/session.ts'
import { useSession } from '../../auth/useSession.ts'
import { t } from '../../copy/index.ts'
import { Link, useRoute } from '../../router.tsx'
import { Button, FormField, TextInput } from '../../ui/index.ts'
import { AuthHeading } from './AuthPanel.tsx'

/**
 * Shown while a sign out was not confirmed by the platform (session.ts `signout_unconfirmed`): the cookie that keeps the user signed in may still be there, so the page says so and offers one
 * more try. The button asks POST /session/logout again; the notice goes only when the platform confirmed. Nothing is stored: the state lives in memory, like the session itself.
 */
function SignOutUnconfirmed() {
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const again = async () => {
    if (busy) return
    setBusy(true)
    setFailed(false)
    const confirmed = await session.signOutAgain() // on success the snapshot changes and this notice is gone
    if (!confirmed) {
      setFailed(true)
      setBusy(false)
    }
  }
  return (
    <div className="mb-4 flex flex-col items-start gap-2 rounded-field bg-status-risky-bg px-4 py-3 text-sm text-status-risky">
      <p role="status">{t('auth.notice.signOutUnconfirmed')}</p>
      {failed && <p role="alert">{t('auth.signOutAgain.failed')}</p>}
      <Button type="button" variant="secondary" size="sm" busy={busy} onClick={() => void again()}>
        {busy ? t('auth.signOutAgain.working') : t('auth.signOutAgain.button')}
      </Button>
    </div>
  )
}

/** Sign in with an email address and a password. There is no sign-up here and no link to one: accounts are made by invitation. */
export function SignInPage() {
  const { query } = useRoute()
  const { endedBecause } = useSession()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const notice =
    endedBecause === 'expired' ? t('auth.notice.sessionEnded') : query.get('notice') === 'link_expired' ? t('auth.notice.linkExpired') : null

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    if (email.trim() === '' || password === '') {
      setError(t('auth.signIn.missing'))
      return
    }
    setError(null)
    setBusy(true)
    try {
      // On success the session changes and the router sends the user where they were going (auth/guard.ts); nothing else to do here.
      await session.signIn(email.trim(), password)
    } catch (err) {
      setPassword('')
      setError(authErrorText(err))
      setBusy(false)
    }
  }

  return (
    <section>
      <AuthHeading title={t('auth.signIn.title')} description={t('auth.signIn.intro')} />
      {endedBecause === 'signout_unconfirmed' && <SignOutUnconfirmed />}
      {notice !== null && (
        <p role="status" className="mb-4 rounded-field bg-status-risky-bg px-4 py-3 text-sm text-status-risky">
          {notice}
        </p>
      )}
      <form onSubmit={submit} noValidate className="flex flex-col gap-4">
        {error !== null && (
          <p role="alert" className="rounded-field bg-status-invalid-bg px-4 py-3 text-sm text-status-invalid">
            {error}
          </p>
        )}
        <FormField label={t('auth.field.email')} required>
          <TextInput type="email" name="email" autoComplete="username" autoCapitalize="none" spellCheck={false} value={email} onChange={(e) => setEmail(e.target.value)} />
        </FormField>
        <FormField label={t('auth.field.password')} required>
          <TextInput type="password" name="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
        </FormField>
        <Button type="submit" variant="primary" busy={busy} className="mt-2 w-full">
          {busy ? t('auth.signIn.working') : t('auth.signIn.submit')}
        </Button>
      </form>
      <p className="mt-4 text-sm">
        <Link to={FORGOT_PASSWORD_PATH} className="inline-flex min-h-11 items-center">
          {t('auth.signIn.forgot')}
        </Link>
      </p>
      <p className="mt-2 text-xs text-stone">{t('auth.signIn.noAccount')}</p>
    </section>
  )
}
