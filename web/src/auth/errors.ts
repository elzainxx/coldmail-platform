// What a sign-in failure means to the user: one line of the catalogue per kind (the closed set of codes of the session routes, Docs/phase-7-spec.md "Session", plus the two
// the page makes itself). The platform's own sentence is never read (auth/sessionClient.ts keeps the code only) and neither is the sign-in service's.
import { t, waitPhrase, type CopyKey } from '../copy/index.ts'
import { AuthError, type AuthErrorKind } from './sessionClient.ts'

const KEYS: Record<AuthErrorKind, CopyKey> = {
  invalid_credentials: 'auth.error.invalid_credentials',
  no_session: 'auth.error.no_session',
  csrf_refused: 'auth.error.csrf_refused',
  weak_password: 'auth.error.weak_password',
  link_invalid: 'auth.error.link_invalid',
  mfa_invalid_code: 'auth.error.mfa_invalid_code',
  enrol_forbidden: 'auth.error.enrol_forbidden',
  enrol_code_invalid: 'auth.error.enrol_code_invalid',
  rate_limited: 'auth.error.rate_limited',
  auth_unavailable: 'auth.error.auth_unavailable',
  network: 'auth.error.network',
  unknown: 'auth.error.unknown',
}

export function authErrorKey(kind: AuthErrorKind): CopyKey {
  return KEYS[kind]
}

/** The line for any error thrown while signing in: an AuthError by its kind, anything else as unknown. */
export function authErrorKeyOf(e: unknown): CopyKey {
  return e instanceof AuthError ? KEYS[e.kind] : KEYS.unknown
}

/**
 * The sentence for any error thrown while signing in (what every page shows). A rate limit that said how long to wait (`Retry-After`, Phase 8) says it in words ("Wait 2 minutes"); every other failure is
 * the line of its kind, and a rate limit that said nothing has the general line.
 */
export function authErrorText(e: unknown): string {
  if (e instanceof AuthError && e.kind === 'rate_limited' && e.retryAfterSeconds !== undefined && e.retryAfterSeconds > 0) {
    return t('auth.error.rate_limited.wait', { wait: waitPhrase(e.retryAfterSeconds) })
  }
  return t(authErrorKeyOf(e))
}
