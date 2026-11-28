// What a sign-in failure means to the user: one line of the catalogue per kind (the closed set of codes of the session routes, Docs/phase-7-spec.md "Session", plus the two
// the page makes itself). The platform's own sentence is never read (auth/sessionClient.ts keeps the code only) and neither is the sign-in service's.
import type { CopyKey } from '../copy/index.ts'
import { AuthError, type AuthErrorKind } from './sessionClient.ts'

const KEYS: Record<AuthErrorKind, CopyKey> = {
  invalid_credentials: 'auth.error.invalid_credentials',
  no_session: 'auth.error.no_session',
  csrf_refused: 'auth.error.csrf_refused',
  weak_password: 'auth.error.weak_password',
  link_invalid: 'auth.error.link_invalid',
  mfa_invalid_code: 'auth.error.mfa_invalid_code',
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
