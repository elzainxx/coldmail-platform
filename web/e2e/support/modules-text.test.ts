// The pure parts of the module-operations specs, each with the control that shows it can fail (Phase 7, chunk C13, specs part 4).
import { describe, expect, it } from 'vitest'
import { catalogue } from '../../src/copy/index.ts'
import { CANARY_SHAPE, MODULE_SENTENCES, RAW_FRAGMENTS, rawTextProblems, totpAgeSeconds } from './modules-text.ts'

const b64 = (o: unknown): string => Buffer.from(JSON.stringify(o)).toString('base64url')
const token = (claims: unknown): string => `${b64({ alg: 'HS256', typ: 'JWT' })}.${b64(claims)}.signature`

describe('rawTextProblems: what must not be on an admin screen', () => {
  it('finds nothing in the words of an admin screen', () => {
    expect(rawTextProblems('Module 2 (send through our servers)\nHealthy: 3\nLast pass at Nov 28, 2026, 5:12:33 PM\nThe quarantine of account 0b9f1c2e is removed.')).toEqual([])
  })

  it('CONTROL: each raw fragment is found, by name', () => {
    for (const f of RAW_FRAGMENTS) expect(rawTextProblems(`before ${f} after`), `the fragment ${f}`).toEqual([`the fragment ${JSON.stringify(f)}`])
  })

  it('CONTROL: each module sentence is found, by name', () => {
    for (const s of MODULE_SENTENCES) expect(rawTextProblems(`The page says: ${s} Try again.`), `the sentence ${s}`).toEqual([`the module sentence ${JSON.stringify(s)}`])
  })

  it('CONTROL: a line of a stack trace is found, and a sentence with the word "at" is not a stack line', () => {
    expect(rawTextProblems('    at handler (/app/server.js:10:5)')).toEqual(['a line of a stack trace'])
    expect(rawTextProblems('Last pass at 5:12 PM, and the leader since 5:10 PM')).toEqual([])
  })

  it('reports every problem and never quotes the text around it', () => {
    const found = rawTextProblems('{"a":1} secret-looking-text Too many requests.')
    expect(found).toHaveLength(2)
    expect(found.join(' ').includes('secret-looking-text')).toBe(false)
  })

  it('the list is ten distinct sentences, each a whole sentence with its full stop', () => {
    expect(MODULE_SENTENCES.length).toBeGreaterThanOrEqual(10)
    expect(new Set(MODULE_SENTENCES).size).toBe(MODULE_SENTENCES.length)
    expect(MODULE_SENTENCES.every((s) => s.endsWith('.'))).toBe(true)
  })
})

describe('the platform\'s words and the module\'s', () => {
  it('CONTROL: no line of the copy catalogue holds one of the module sentences (so a module sentence on a screen can only be a module\'s own, and the check is no false alarm)', () => {
    const lines = Object.values(catalogue) as string[]
    expect(lines.length).toBeGreaterThan(500)
    for (const s of MODULE_SENTENCES) expect(lines.some((l) => l.includes(s)), `a catalogue line holds: ${s}`).toBe(false)
  })
})

describe('totpAgeSeconds: how old the second step of a token is', () => {
  const now = Date.UTC(2026, 10, 28, 12, 0, 0)
  const at = (secondsAgo: number): number => now / 1000 - secondsAgo

  it('is the age of the newest totp entry', () => {
    const t = token({ amr: [{ method: 'password', timestamp: at(500) }, { method: 'totp', timestamp: at(100) }, { method: 'totp', timestamp: at(20) }] })
    expect(totpAgeSeconds(t, now)).toBeCloseTo(20, 5)
  })

  it('CONTROL: a token with no totp entry (a password alone, or an aal2 token without the entry) is infinitely old', () => {
    expect(totpAgeSeconds(token({ amr: [{ method: 'password', timestamp: at(3) }] }), now)).toBe(Number.POSITIVE_INFINITY)
    expect(totpAgeSeconds(token({}), now)).toBe(Number.POSITIVE_INFINITY)
  })

  it('CONTROL: a token that is not a token is refused, never read as young', () => {
    expect(() => totpAgeSeconds('not-a-token', now)).toThrow('no payload')
    expect(() => totpAgeSeconds('', now)).toThrow('no payload')
  })
})

describe('CANARY_SHAPE: the stage mints "bgcanary-" and 32 hexadecimal digits', () => {
  it('accepts a minted canary', () => {
    expect(CANARY_SHAPE.test(`bgcanary-${'0123456789abcdef'.repeat(2)}`)).toBe(true)
  })

  it('CONTROL: refuses a short one, an upper-case one, one with another prefix and one with something after it', () => {
    expect(CANARY_SHAPE.test('bgcanary-0123')).toBe(false)
    expect(CANARY_SHAPE.test(`bgcanary-${'0123456789ABCDEF'.repeat(2)}`)).toBe(false)
    expect(CANARY_SHAPE.test(`canary-${'0123456789abcdef'.repeat(2)}`)).toBe(false)
    expect(CANARY_SHAPE.test(`bgcanary-${'0123456789abcdef'.repeat(2)}0`)).toBe(false)
  })
})
