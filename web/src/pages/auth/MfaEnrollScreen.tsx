import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import { authErrorText } from '../../auth/errors.ts'
import { qrImageSrc } from '../../auth/mfa.ts'
import { session } from '../../auth/session.ts'
import { isAuthError, type MfaEnrollment } from '../../auth/sessionClient.ts'
import { t } from '../../copy/index.ts'
import { Button, Card, FormField, PageHeader, TextInput } from '../../ui/index.ts'
import { MfaCodeForm } from './MfaCodeForm.tsx'
import { MFA_REASON_COPY, type MfaReason } from './MfaReason.ts'

export interface MfaEnrollScreenProps {
  reason: MfaReason
  /** called once the first code has been accepted: the authenticator is then registered and the session is aal2 */
  onVerified?: () => void
}

/**
 * The 32 hexadecimal characters of an enrolment code as typed or pasted (the eight groups of four, the dashes and any spaces between them, any case), lower-cased, or null when it is not that.
 * The platform is the judge of whether the code is RIGHT and says one thing for every reason it is not; this only keeps a request that could never be a code from being made.
 */
export function enrolmentCodeOf(typed: string): string | null {
  const hex = typed.replace(/[\s-]/g, '').toLowerCase()
  return /^[0-9a-f]{32}$/.test(hex) ? hex : null
}

type Phase = { name: 'code' } | { name: 'scan'; enrollment: MfaEnrollment }

/**
 * Set up the second step of an ADMINISTRATOR (the platform shows this screen to nobody else: GET /session/me decides). Step one asks for the one-time enrolment code another administrator (or the person who set the
 * system up) gave them; a refused code is ONE neutral sentence whatever was wrong. Step two shows the QR picture, the same secret as text and one field for the first code, which registers the authenticator.
 * The picture is an `<img>` of the SVG the platform returned and never markup of the page.
 *
 * THE CODE is held in the field of step one and nowhere else: it is emptied when the request returns (answered or refused), it is never put in an address, a storage, a log line or an error, and when the
 * first code is refused because the enrolment code stopped being live the screen goes back to step one with the one neutral sentence.
 */
export function MfaEnrollScreen({ reason, onVerified }: MfaEnrollScreenProps) {
  const [phase, setPhase] = useState<Phase>({ name: 'code' })
  const [notice, setNotice] = useState<string | null>(null)

  return (
    <section>
      <PageHeader title={t('auth.mfa.enroll.title')} description={t(MFA_REASON_COPY[reason])} />
      <Card>
        <div className="flex max-w-xl flex-col gap-4">
          {phase.name === 'code' ? (
            <CodeStep
              notice={notice}
              onEnrolled={(enrollment) => {
                setNotice(null)
                setPhase({ name: 'scan', enrollment })
              }}
            />
          ) : (
            <ScanStep
              enrollment={phase.enrollment}
              onVerified={onVerified}
              onCodeStopped={(text) => {
                setNotice(text)
                setPhase({ name: 'code' })
              }}
            />
          )}
        </div>
      </Card>
    </section>
  )
}

function CodeStep({ notice, onEnrolled }: { notice: string | null; onEnrolled: (e: MfaEnrollment) => void }) {
  const [typed, setTyped] = useState('')
  const [error, setError] = useState<string | null>(notice)
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    const code = enrolmentCodeOf(typed)
    if (code === null) {
      setError(t('auth.mfa.enroll.code.missing'))
      return
    }
    setError(null)
    setBusy(true)
    try {
      onEnrolled(await session.enrollMfa(code))
    } catch (err) {
      // the same sentence for every refusal of the code; the other failures have their own (too many attempts, the service is down)
      setError(authErrorText(err))
    } finally {
      setTyped('') // the code is not kept: not after it was accepted, not after it was refused
      setBusy(false)
    }
  }

  return (
    <form onSubmit={(e) => void submit(e)} noValidate className="flex flex-col gap-3">
      <p className="text-base text-fg">{t('auth.mfa.enroll.code.intro')}</p>
      <FormField label={t('auth.mfa.enroll.code.label')} hint={t('auth.mfa.enroll.code.hint')} error={error} required>
        <TextInput
          type="text"
          name="enrolment-code"
          autoComplete="off"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          maxLength={64}
          // back at the code because the one it was given stopped being live: the field has the focus again, with the one neutral sentence beside it
          autoFocus={notice !== null}
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
      </FormField>
      <div>
        <Button type="submit" variant="primary" busy={busy}>
          {busy ? t('auth.mfa.enroll.code.working') : t('auth.mfa.enroll.code.submit')}
        </Button>
      </div>
    </form>
  )
}

function ScanStep({ enrollment, onVerified, onCodeStopped }: { enrollment: MfaEnrollment; onVerified?: () => void; onCodeStopped: (text: string) => void }) {
  const qr = qrImageSrc(enrollment.qrSvg)
  const introId = useId()
  const stepRef = useRef<HTMLDivElement>(null)
  // The button that was pressed (Continue) is gone: the focus moves to the new step, a group named by its first sentence, so that a screen reader says what the screen is now and a keyboard goes on from here.
  useEffect(() => {
    stepRef.current?.focus()
  }, [])
  return (
    <div ref={stepRef} tabIndex={-1} role="group" aria-labelledby={introId} className="flex flex-col gap-4 outline-none">
      <p id={introId} className="text-base text-fg">{t('auth.mfa.enroll.intro')}</p>
      {qr !== null && (
        // The code of a QR picture must be dark on light whatever the theme, so this one frame is white (a colour no page writes anywhere else).
        <img src={qr} alt={t('auth.mfa.enroll.qrAlt')} width={192} height={192} className="h-48 w-48 rounded-md border border-border p-2" style={{ backgroundColor: 'white' }} />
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
          try {
            await session.verifyMfa(enrollment.factorId, code)
          } catch (err) {
            // the first code can only be checked while the enrolment code is still live: when it stopped being, the person starts again at the code, with the one neutral sentence
            if (isAuthError(err) && err.kind === 'enrol_code_invalid') {
              onCodeStopped(t('auth.error.enrol_code_invalid'))
              return
            }
            throw err
          }
          onVerified?.()
        }}
      />
    </div>
  )
}
