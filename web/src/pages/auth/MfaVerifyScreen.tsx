import { session } from '../../auth/session.ts'
import { t } from '../../copy/index.ts'
import { Card, PageHeader } from '../../ui/index.ts'
import { MfaCodeForm } from './MfaCodeForm.tsx'
import { MFA_REASON_COPY, type MfaReason } from './MfaReason.ts'

export interface MfaVerifyScreenProps {
  reason: MfaReason
  /** the factor to check the code against: the one the PLATFORM enrolled for the administrator (`admin_factor_id` of GET /session/me), never one of the list the sign-in service holds */
  factorId: string
  /** called once the platform has accepted the code (the token set in memory is then the new, aal2 one) */
  onVerified?: () => void
}

/** The page that asks for the 6-digit code of an authenticator app the administrator has already set up. A wrong code is the catalogue's line and nothing changes. */
export function MfaVerifyScreen({ reason, factorId, onVerified }: MfaVerifyScreenProps) {
  return (
    <section>
      <PageHeader title={t('auth.mfa.verify.title')} description={t(MFA_REASON_COPY[reason])} />
      <Card>
        <MfaCodeForm
          submitLabel={t('auth.mfa.verify.submit')}
          workingLabel={t('auth.mfa.verify.working')}
          onCode={async (code) => {
            await session.verifyMfa(factorId, code)
            onVerified?.()
          }}
        />
      </Card>
    </section>
  )
}
