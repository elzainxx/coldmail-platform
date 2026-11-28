import { useCallback, useEffect, useRef, useState } from 'react'
import { authErrorKeyOf } from '../../auth/errors.ts'
import { qrImageSrc } from '../../auth/mfa.ts'
import { session } from '../../auth/session.ts'
import type { MfaEnrollment } from '../../auth/sessionClient.ts'
import { t } from '../../copy/index.ts'
import { Button, Card, PageHeader, Spinner } from '../../ui/index.ts'
import { MfaCodeForm } from './MfaCodeForm.tsx'
import { MFA_REASON_COPY, type MfaReason } from './MfaReason.ts'

export interface MfaEnrollScreenProps {
  reason: MfaReason
  /** called once the first code has been accepted: the factor is then verified and the session is aal2 */
  onVerified?: () => void
}

type Phase = { name: 'loading' } | { name: 'failed'; text: string } | { name: 'ready'; enrollment: MfaEnrollment }

/**
 * Set up the second step: the platform makes a TOTP factor (POST /session/mfa/enroll) and the screen shows the QR picture, the same secret as text (for a user who cannot
 * scan) and one field for the first code, which verifies the factor. The picture is an `<img>` of the SVG the platform returned and never markup of the page. The factor is
 * made once per visit (a re-render does not make a second one); "Try again" asks for a new one.
 */
export function MfaEnrollScreen({ reason, onVerified }: MfaEnrollScreenProps) {
  const [phase, setPhase] = useState<Phase>({ name: 'loading' })
  const started = useRef(false)

  const begin = useCallback(() => {
    setPhase({ name: 'loading' })
    session.enrollMfa().then(
      (enrollment) => setPhase({ name: 'ready', enrollment }),
      (err: unknown) => setPhase({ name: 'failed', text: t(authErrorKeyOf(err)) }),
    )
  }, [])

  useEffect(() => {
    if (started.current) return
    started.current = true
    begin()
  }, [begin])

  const enrollment = phase.name === 'ready' ? phase.enrollment : null
  const qr = enrollment === null ? null : qrImageSrc(enrollment.qrSvg)

  return (
    <section>
      <PageHeader title={t('auth.mfa.enroll.title')} description={t(MFA_REASON_COPY[reason])} />
      <Card>
        <div className="flex max-w-xl flex-col gap-4">
          {phase.name === 'loading' && <Spinner label={t('auth.mfa.enroll.preparing')} />}
          {phase.name === 'failed' && (
            <>
              <p role="alert" className="rounded-md bg-status-invalid-bg px-3 py-2 text-sm text-status-invalid">
                {t('auth.mfa.enroll.failed')} {phase.text}
              </p>
              <div>
                <Button onClick={begin}>{t('common.retry')}</Button>
              </div>
            </>
          )}
          {enrollment !== null && (
            <>
              <p className="text-base text-fg">{t('auth.mfa.enroll.intro')}</p>
              {qr !== null && (
                // The code of a QR picture must be dark on light whatever the theme, so this one frame is white (a colour no page writes anywhere else).
                <img
                  src={qr}
                  alt={t('auth.mfa.enroll.qrAlt')}
                  width={192}
                  height={192}
                  className="h-48 w-48 rounded-md border border-border p-2"
                  style={{ backgroundColor: 'white' }}
                />
              )}
              <dl className="flex flex-col gap-0.5">
                <dt className="text-sm font-medium text-fg">{t('auth.mfa.enroll.secretLabel')}</dt>
                <dd className="font-mono text-base break-all text-fg select-all" data-testid="mfa-secret">
                  {enrollment.secret}
                </dd>
                <dd className="text-xs text-fg-muted">{t('auth.mfa.enroll.secretHint')}</dd>
              </dl>
              <MfaCodeForm
                submitLabel={t('auth.mfa.enroll.submit')}
                workingLabel={t('auth.mfa.enroll.working')}
                onCode={async (code) => {
                  await session.verifyMfa(enrollment.factorId, code)
                  onVerified?.()
                }}
              />
            </>
          )}
        </div>
      </Card>
    </section>
  )
}
