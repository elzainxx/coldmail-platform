import { useEffect, useRef, type ReactNode } from 'react'
import { reloadAdminMfa, useAdminMfa } from '../../auth/adminMfa.ts'
import { t } from '../../copy/index.ts'
import { Button, Spinner } from '../../ui/index.ts'
import { NotFoundPage } from '../NotFound.tsx'
import { MfaEnrollScreen } from './MfaEnrollScreen.tsx'
import type { MfaReason } from './MfaReason.ts'
import { MfaVerifyScreen } from './MfaVerifyScreen.tsx'

export interface MfaGateProps {
  /** why the code is asked (it picks the sentence on the screen) */
  reason: MfaReason
  /** called once when the platform says the second step is done (when the gate mounts on such a session, at once) */
  onVerified?: () => void
  /** shown instead of the screens while the second step is done */
  children?: ReactNode
}

/**
 * The second step in front of something (the admin area). THE PLATFORM decides which screen (`GET /session/me`, auth/adminMfa.ts), never the `aal` of the token or the factors the sign-in service lists:
 *   not an administrator             what an unknown address shows (the web enrols nobody who is not an administrator)
 *   no authenticator registered      the enrol screen (the one-time code, then the picture and the first code)
 *   one registered, session unproven the verify screen (one code, for the platform's own factor)
 *   the platform has the session     the children, and `onVerified` is called (once)
 * Nothing is remembered here: a new sign in starts again, and an admin call the platform refuses for want of a live session sends the area back to the right screen. Not for "a fresh code now" (the
 * break-glass): that is the verify screen with reason="fresh" and `verifyFreshMfa`, because the session is already done and the gate would let it through.
 */
export function MfaGate({ reason, onVerified, children }: MfaGateProps) {
  const mfa = useAdminMfa()
  const done = mfa.status === 'ok'
  const called = useRef(false)

  useEffect(() => {
    if (!done) {
      called.current = false
      return
    }
    if (called.current) return
    called.current = true
    onVerified?.()
  }, [done, onVerified])

  switch (mfa.status) {
    case 'ok':
      return <>{children}</>
    case 'idle':
    case 'loading':
      return <Spinner />
    case 'failed':
      return (
        <div className="flex flex-col items-start gap-2">
          <p role="alert">{t('admin.shell.failed')}</p>
          <Button onClick={reloadAdminMfa}>{t('common.retry')}</Button>
        </div>
      )
    case 'none':
      return <NotFoundPage />
    case 'enrol':
      return <MfaEnrollScreen reason={reason} onVerified={reloadAdminMfa} />
    case 'verify':
      return <MfaVerifyScreen reason={reason} factorId={mfa.factorId} onVerified={reloadAdminMfa} />
  }
}
