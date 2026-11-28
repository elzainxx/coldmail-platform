// TOTP (RFC 6238) for the specs, on node:crypto and nothing else: the second step of the admin area is a TOTP factor, the specs ENROL it through the screen (the secret is shown there as text) and then
// answer the code screen with codes made here. HMAC-SHA1, 30-second steps, 6 digits: what GoTrue's TOTP factor is (v2.198.0, internal/api/mfa.go verifyTOTPFactor: Period 30, Digits 6, SHA1, Skew 1).
//
// WHAT GOTRUE ACCEPTS, READ FROM ITS SOURCE (not remembered). verifyTOTPFactor validates the code with a SKEW OF ONE STEP: the code of the server's current step, of the one before and of the one after are all
// accepted (about 90 seconds in all). That version has NO replay check in the verification itself (nothing records that a code was used: a code can be accepted twice in its window), and its only
// one-time rule is the CHALLENGE (each challenge verifies once; the platform opens a new one per call). The helper below does not lean on that: it never hands out the same step twice for one secret in one
// process (`freshCode`), because a later GoTrue, or the platform, may well refuse a replay, and a spec that works only while a replay is tolerated would break on a version bump instead of on its own fault.
//
// THE STEPS A CODE MAY BE MADE FOR. The current step (always valid), the NEXT step (valid whether the server's clock is in this step or already in the next: its skew covers it), and the PREVIOUS step
// only while there are at least ten seconds left in the current one (a verification that crosses the boundary would otherwise find the previous step outside the server's window). When all of them were
// used, `freshCode` waits for the next step to begin: the one slow case, up to 30 seconds, and only for a fourth code of one secret inside about a minute.
//
// NOTHING HERE PRINTS A SECRET OR A CODE: an error names what was wrong with the shape, never the text it was given.
import { createHmac } from 'node:crypto'

export const TOTP_STEP_SECONDS = 30
export const TOTP_DIGITS = 6

const B32 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'

/** RFC 4648 base32 (what an authenticator is given): case and spaces are ignored, `=` padding is optional. Throws, naming no character, on anything else. */
export function base32Decode(text: string): Buffer {
  const clean = text.replace(/[\s=]+/g, '').toUpperCase()
  if (clean === '') throw new Error('totp: the secret is empty')
  let bits = 0
  let value = 0
  const out: number[] = []
  for (const ch of clean) {
    const v = B32.indexOf(ch)
    if (v < 0) throw new Error('totp: the secret is not base32 (it holds a character outside A-Z and 2-7)')
    value = (value << 5) | v
    bits += 5
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff)
      bits -= 8
    }
  }
  return Buffer.from(out)
}

/** The secret as the enrol screen shows it, made ready for `base32Decode` and for use as a key of a map (no spaces, upper case). */
export function normalizeSecret(shown: string): string {
  return shown.replace(/[\s=]+/g, '').toUpperCase()
}

/** RFC 4226 HOTP over a raw key: HMAC-SHA1 of the 8-byte big-endian counter, dynamic truncation, `digits` decimal digits (zero padded). */
export function hotp(key: Buffer, counter: number | bigint, digits: number = TOTP_DIGITS): string {
  if (!Number.isInteger(digits) || digits < 1 || digits > 10) throw new Error('totp: digits must be a whole number from 1 to 10')
  const msg = Buffer.alloc(8)
  msg.writeBigUInt64BE(BigInt(counter))
  const mac = createHmac('sha1', key).update(msg).digest()
  const offset = mac.readUInt8(mac.length - 1) & 0x0f
  const bin = mac.readUInt32BE(offset) & 0x7fffffff
  return String(bin % 10 ** digits).padStart(digits, '0')
}

/** The step number (RFC 6238's T) of an instant, in milliseconds since the epoch. */
export function stepOf(atMs: number, stepSeconds: number = TOTP_STEP_SECONDS): number {
  return Math.floor(atMs / 1000 / stepSeconds)
}

/** The code of one STEP of the secret. */
export function codeForStep(secret: string, step: number, digits: number = TOTP_DIGITS): string {
  return hotp(base32Decode(secret), step, digits)
}

/** The code of the instant `atMs` (default: now). */
export function totpAt(secret: string, atMs: number = Date.now(), digits: number = TOTP_DIGITS, stepSeconds: number = TOTP_STEP_SECONDS): string {
  return hotp(base32Decode(secret), stepOf(atMs, stepSeconds), digits)
}

/** Seconds left in the step that `atMs` is in (a fraction), from 30 down to 0. */
export function secondsLeftInStep(atMs: number, stepSeconds: number = TOTP_STEP_SECONDS): number {
  return stepSeconds - ((atMs / 1000) % stepSeconds)
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// never the same step twice for one secret
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The clock and the pause `freshCode` uses; the tests give it a fake one. */
export interface TotpClock {
  now(): number
  sleep(ms: number): Promise<void>
}

const realClock: TotpClock = { now: () => Date.now(), sleep: (ms) => new Promise((r) => setTimeout(r, ms)) }

/** The steps already handed out, per secret (the key is the normalised secret; it is only ever a key of this in-memory map). */
export type UsedSteps = Map<string, Set<number>>

const usedByProcess: UsedSteps = new Map()

/** The steps `freshCode` would try at an instant, in order: the current, the next, and the previous while at least ten seconds of the current step are left. */
export function candidateSteps(atMs: number): number[] {
  const step = stepOf(atMs)
  const out = [step, step + 1]
  if (secondsLeftInStep(atMs) >= 10) out.push(step - 1)
  return out
}

/**
 * A code the platform has not been given yet for this secret in this process: the first unused step among `candidateSteps`; when every one was used, it waits for the next step to begin (a quarter second
 * past the boundary) and tries again. The step it returns is marked used before it returns, so two calls never share one.
 */
export async function freshCode(secret: string, clock: TotpClock = realClock, used: UsedSteps = usedByProcess): Promise<string> {
  const key = normalizeSecret(secret)
  base32Decode(key) // a secret that is not base32 is refused here, before anything waits
  let set = used.get(key)
  if (set === undefined) {
    set = new Set()
    used.set(key, set)
  }
  for (;;) {
    const at = clock.now()
    for (const step of candidateSteps(at)) {
      if (!set.has(step)) {
        set.add(step)
        return codeForStep(key, step)
      }
    }
    await clock.sleep(Math.ceil(secondsLeftInStep(at) * 1000) + 250)
  }
}
