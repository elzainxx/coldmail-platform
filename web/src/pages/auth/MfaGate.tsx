import { useEffect, useRef, type ReactNode } from 'react'
import { verifiedTotpFactor } from '../../auth/mfa.ts'
import { useSession } from '../../auth/useSession.ts'
import { MfaEnrollScreen } from './MfaEnrollScreen.tsx'
import type { MfaReason } from './MfaReason.ts'
import { MfaVerifyScreen } from './MfaVerifyScreen.tsx'

export interface MfaGateProps {
  /** why the code is asked (it picks the sentence on the screen) */
  reason: MfaReason
  /** called once when the session is aal2 (when the gate mounts on an aal2 session, at once) */
  onVerified?: () => void
  /** shown instead of the screens while the session is aal2 */
  children?: ReactNode
}

/**
 * The second step in front of something (the admin area). The session decides what to show:
 *   no verified TOTP factor     the enrol screen (QR picture, secret, first code)
 *   a verified factor, aal1     the verify screen (one code)
 *   aal2                        the children, and `onVerified` is called (once)
 * Nothing is remembered here: the proof is the `aal` of the access token in the session (a new sign in starts at aal1 again). Not for "a fresh code now" (the break-glass):
 * that is the verify screen with reason="fresh" and `verifyFreshMfa`, because the session is already aal2 and the gate would let it through.
 */
export function MfaGate({ reason, onVerified, children }: MfaGateProps) {
  const { aal, factors } = useSession()
  const verified = aal === 'aal2'
  const called = useRef(false)

  useEffect(() => {
    if (!verified) {
      called.current = false
      return
    }
    if (called.current) return
    called.current = true
    onVerified?.()
  }, [verified, onVerified])

  if (verified) return <>{children}</>
  const factor = verifiedTotpFactor(factors)
  return factor === null ? <MfaEnrollScreen reason={reason} /> : <MfaVerifyScreen reason={reason} factorId={factor.id} />
}
