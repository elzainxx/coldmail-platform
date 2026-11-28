// (These run in the same jsdom environment as the app's tests, not in a node-only one: the app's setup file src/test-setup.ts touches `window`. node:crypto and Buffer are the real ones there.)
// The unit tests of the TOTP helper the browser specs use (web/e2e/support/totp.ts). They run in the `web` workflow with the app's own tests (`npm test`: vite.config.ts includes this directory's
// `*.test.ts` and nothing of `*.spec.ts`, which is Playwright's), so a wrong HMAC, a wrong base32 table or a wrong step is red on every push and not only in the one run per phase that has a stack.
//
// THE VECTORS ARE RFC 6238 APPENDIX B (SHA-1): the secret is the ASCII string "12345678901234567890" (base32 GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ), the codes have 8 digits. The 6-digit code of an instant is the
// last six digits of its 8-digit code (the truncation is the same 31-bit number, taken modulo 10^6 and 10^8). Each property has its paired control: a case that fails when the property breaks.
import { describe, expect, it } from 'vitest'
import { base32Decode, candidateSteps, codeForStep, freshCode, hotp, normalizeSecret, secondsLeftInStep, stepOf, totpAt, type TotpClock, type UsedSteps } from './totp.ts'

const RFC_SECRET = ['GEZDGNBV', 'GY3TQOJQ', 'GEZDGNBV', 'GY3TQOJQ'].join('') // the base32 of the ASCII bytes 12345678901234567890, RFC 6238 appendix B
const RFC_VECTORS: ReadonlyArray<readonly [number, string]> = [
  [59, '94287082'],
  [1111111109, '07081804'],
  [1111111111, '14050471'],
  [1234567890, '89005924'],
  [2000000000, '69279037'],
  [20000000000, '65353130'],
]

describe('totp: RFC 6238 appendix B (SHA-1)', () => {
  it.each(RFC_VECTORS)('the 8-digit code at %i s is %s', (seconds, want) => {
    expect(totpAt(RFC_SECRET, seconds * 1000, 8)).toBe(want)
  })

  it.each(RFC_VECTORS)('the 6-digit code at %i s is the last six digits of %s', (seconds, want) => {
    expect(totpAt(RFC_SECRET, seconds * 1000)).toBe(want.slice(2))
  })

  it('CONTROL: another secret gives another code at the same instant (the vectors are not matched by accident)', () => {
    const other = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
    expect(totpAt(other, 59_000, 8)).not.toBe('94287082')
  })

  it('CONTROL: the next step gives another code (the step really enters the HMAC)', () => {
    expect(totpAt(RFC_SECRET, 89_000, 8)).not.toBe('94287082')
    expect(codeForStep(RFC_SECRET, 1, 8)).toBe('94287082')
    expect(codeForStep(RFC_SECRET, 2, 8)).not.toBe('94287082')
  })

  it('the code keeps its leading zeros', () => {
    expect(totpAt(RFC_SECRET, 1111111109_000, 8)).toBe('07081804')
    expect(totpAt(RFC_SECRET, 1111111109_000)).toHaveLength(6)
  })

  it('RFC 4226 appendix D: the HOTP codes of counters 0 to 3 of the same key', () => {
    const key = Buffer.from('12345678901234567890', 'ascii')
    expect(['755224', '287082', '359152', '969429'].map((_, c) => hotp(key, c))).toEqual(['755224', '287082', '359152', '969429'])
  })

  it('CONTROL: a wrong expected code is detected (the appendix D list compared with a shifted one is not equal)', () => {
    const key = Buffer.from('12345678901234567890', 'ascii')
    expect([0, 1, 2, 3].map((c) => hotp(key, c))).not.toEqual(['287082', '359152', '969429', '338314'])
  })
})

describe('totp: base32', () => {
  it('decodes the secret of the RFC to its ASCII key', () => {
    expect(base32Decode(RFC_SECRET).toString('ascii')).toBe('12345678901234567890')
  })

  it('ignores case, spaces and padding (the screen may show the secret in groups)', () => {
    expect(base32Decode('gezd gnbv gy3t qojq gezd gnbv gy3t qojq').toString('ascii')).toBe('12345678901234567890')
    expect(base32Decode('MZXW6===').toString('ascii')).toBe('foo')
    expect(normalizeSecret(' gezd gnbv ')).toBe('GEZDGNBV')
  })

  it('RFC 4648 section 10: the test vectors', () => {
    const vectors: ReadonlyArray<readonly [string, string]> = [['', ''], ['MY======', 'f'], ['MZXQ====', 'fo'], ['MZXW6===', 'foo'], ['MZXW6YQ=', 'foob'], ['MZXW6YTB', 'fooba'], ['MZXW6YTBOI======', 'foobar']]
    for (const [text, want] of vectors.slice(1)) expect(base32Decode(text).toString('ascii')).toBe(want)
  })

  it('refuses a character outside the alphabet and an empty secret, and its message holds neither', () => {
    const secretLike = ['GEZDGNB', '1GY3TQOJQ'].join('') // a 1 is not in the alphabet
    let message = ''
    try {
      base32Decode(secretLike)
    } catch (e) {
      message = e instanceof Error ? e.message : String(e)
    }
    expect(message).toContain('not base32')
    expect(message).not.toContain(secretLike)
    expect(() => base32Decode('  ')).toThrow('empty')
  })
})

describe('totp: the steps', () => {
  it('stepOf is the floor of seconds over 30', () => {
    expect(stepOf(59_000)).toBe(1)
    expect(stepOf(60_000)).toBe(2)
    expect(stepOf(29_999)).toBe(0)
  })

  it('secondsLeftInStep counts down from 30', () => {
    expect(secondsLeftInStep(60_000)).toBe(30)
    expect(secondsLeftInStep(75_000)).toBe(15)
  })

  it('the previous step is offered only while at least ten seconds of the current one are left', () => {
    expect(candidateSteps(60_000 + 5_000)).toEqual([2, 3, 1])
    expect(candidateSteps(60_000 + 20_000)).toEqual([2, 3, 1])
    expect(candidateSteps(60_000 + 21_000)).toEqual([2, 3])
    expect(candidateSteps(60_000 + 29_000)).toEqual([2, 3])
  })
})

/** An instant that is exactly the start of a 30-second step, so that "4 seconds into a step" is BOUNDARY + 4_000 whatever the date. */
const BOUNDARY = 33_333_333 * 30_000

/** A clock that only moves when it sleeps: no real waiting in a test. */
function fakeClock(start: number): TotpClock & { sleeps: number[]; at: () => number } {
  let t = start
  const sleeps: number[] = []
  return {
    sleeps,
    at: () => t,
    now: () => t,
    sleep: (ms) => {
      sleeps.push(ms)
      t += ms
      return Promise.resolve()
    },
  }
}

describe('freshCode: never the same step twice for one secret', () => {
  it('hands out the current, the next and the previous step, then waits for the boundary, then goes on', async () => {
    const clock = fakeClock(BOUNDARY + 4_000) // 4 s into a step
    const used: UsedSteps = new Map()
    const base = stepOf(clock.at())
    const a = await freshCode(RFC_SECRET, clock, used)
    const b = await freshCode(RFC_SECRET, clock, used)
    const c = await freshCode(RFC_SECRET, clock, used)
    expect([a, b, c]).toEqual([codeForStep(RFC_SECRET, base), codeForStep(RFC_SECRET, base + 1), codeForStep(RFC_SECRET, base - 1)])
    expect(new Set([a, b, c]).size).toBe(3)
    expect(clock.sleeps).toEqual([])
    const d = await freshCode(RFC_SECRET, clock, used)
    expect(clock.sleeps).toHaveLength(1)
    expect(clock.sleeps[0]).toBeGreaterThan(25_000)
    expect(clock.sleeps[0]).toBeLessThanOrEqual(30_250)
    expect(stepOf(clock.at())).toBe(base + 1)
    expect(d).toBe(codeForStep(RFC_SECRET, base + 2)) // base + 1 was handed out as "the next step" before; after the boundary the next one after it is the first unused
    expect([a, b, c]).not.toContain(d)
  })

  it('CONTROL: the replay guard is what separates the second call from the first (a guard that records nothing would return the same code twice)', async () => {
    const clock = fakeClock(BOUNDARY + 4_000)
    const used: UsedSteps = new Map()
    const first = await freshCode(RFC_SECRET, clock, used)
    const second = await freshCode(RFC_SECRET, clock, used)
    expect(second).not.toBe(first)
    expect(used.get(RFC_SECRET)?.size).toBe(2)
  })

  it('two secrets do not share their used steps', async () => {
    const clock = fakeClock(BOUNDARY + 4_000)
    const used: UsedSteps = new Map()
    const one = await freshCode(RFC_SECRET, clock, used)
    const other = await freshCode('JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP', clock, used)
    expect(one).toBe(codeForStep(RFC_SECRET, stepOf(clock.at())))
    expect(other).toBe(codeForStep('JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP', stepOf(clock.at())))
    expect(clock.sleeps).toEqual([])
  })

  it('a secret shown with spaces and in lower case is the same secret', async () => {
    const clock = fakeClock(BOUNDARY + 4_000)
    const used: UsedSteps = new Map()
    const a = await freshCode(RFC_SECRET, clock, used)
    const b = await freshCode(RFC_SECRET.toLowerCase().replace(/(.{4})/g, '$1 '), clock, used)
    expect(b).not.toBe(a)
    expect(used.size).toBe(1)
  })

  it('a secret that is not base32 is refused before anything waits', async () => {
    const clock = fakeClock(BOUNDARY)
    await expect(freshCode('not base32!', clock, new Map())).rejects.toThrow('not base32')
    expect(clock.sleeps).toEqual([])
  })
})
