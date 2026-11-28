// The second step (TOTP), as the screens and the admin area use it. The session holds the state (auth/session.ts: `aal`, `factors`); this file holds the small rules.
import { session } from './session.ts'
import type { FactorInfo } from './sessionClient.ts'

/** The factor a code is asked of: the first verified TOTP factor, or null when the user has none (they enrol one first). */
export function verifiedTotpFactor(factors: readonly FactorInfo[]): FactorInfo | null {
  return factors.find((f) => f.type === 'totp' && f.status === 'verified') ?? null
}

/**
 * A code entered NOW, for an action that needs a fresh one (the break-glass of module 3 credentials: the platform reads the age of the last verification from the
 * token). It calls POST /session/mfa/verify and REPLACES the token set in memory with the answer, so the next API call carries a token whose latest TOTP verification is
 * this one. A wrong code rejects with kind `mfa_invalid_code` and changes nothing.
 */
export function verifyFreshMfa(factorId: string, code: string): Promise<void> {
  return session.verifyMfa(factorId, code)
}

const DATA_SVG = /^data:image\/svg\+xml(;[a-z0-9=.+-]+)*,/i

/**
 * What to put in `<img src>` for the QR picture the platform returns: an SVG document (`<svg ...>`) or an SVG data URI. Anything else (a script URL, another scheme, a
 * picture of another type, an empty string) is null: the screen then shows the secret as text only. The SVG is NEVER put into the page as markup: an image is shown in
 * an `<img>` (which runs no script), the page's CSP allows `data:` for images.
 */
export function qrImageSrc(qr: string): string | null {
  const s = qr.trim()
  if (s === '') return null
  if (DATA_SVG.test(s)) return s
  if (/^<svg[\s>]/i.test(s) || /^<\?xml[\s\S]*<svg[\s>]/i.test(s)) return `data:image/svg+xml;utf8,${encodeURIComponent(s)}`
  return null
}
