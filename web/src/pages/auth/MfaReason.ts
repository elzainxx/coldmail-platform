import type { CopyKey } from '../../copy/index.ts'

/** Why a code is asked for: the area behind the gate (the admin area) or an action that needs a code entered just now (the break-glass). Each has its own sentence. */
export type MfaReason = 'admin' | 'fresh'

export const MFA_REASON_COPY: Record<MfaReason, CopyKey> = {
  admin: 'auth.mfa.reason.admin',
  fresh: 'auth.mfa.reason.fresh',
}
