// Holds web/e2e/support/big-list.ts (the list and the arithmetic of the verification-cancel test) to its own rules. The browser spec that uses it runs only on the runner, so what it counts is proved here, and
// every rule has a paired control: a list or a result set that breaks the rule is seen by the same reader.
import { describe, expect, it } from 'vitest'
import { BIG_ROWS, bigVerifyList, creditsCharged, domainFor, tallyResults, type ResultLike } from './big-list.ts'

/** The platform's address rule as verify-job.spec.ts reads it (an address has one @, text before it, and a dot after it). */
const ADDRESS_RULE = /^[^@\s]+@[^@\s]+\.[^@\s]+$/

/** What a reader that knows nothing of the builder makes of a list: the lines that are no address, the lines that repeat an earlier one (any letter case), and the distinct good addresses. */
function shapeOf(lines: readonly string[]): { malformed: number; duplicates: number; good: number } {
  const seen = new Set<string>()
  let malformed = 0
  let duplicates = 0
  for (const line of lines) {
    if (!ADDRESS_RULE.test(line)) malformed++
    else if (seen.has(line.toLowerCase())) duplicates++
    else seen.add(line.toLowerCase())
  }
  return { malformed, duplicates, good: seen.size }
}

describe('bigVerifyList', () => {
  const list = bigVerifyList('ctl1-abc123-0')

  it('is the longest list the job API takes, of that many lines', () => {
    expect(BIG_ROWS).toBe(100_000)
    expect(list.rows).toBe(BIG_ROWS)
    expect(list.lines).toHaveLength(BIG_ROWS)
  })

  it('holds the malformed and the repeated lines it says it holds, read by a reader that does not use the builder', () => {
    const shape = shapeOf(list.lines)
    expect(shape.malformed).toBe(list.malformed)
    expect(shape.duplicates).toBe(list.duplicates)
    expect(shape.good).toBe(list.pending)
    expect(list.pending).toBe(BIG_ROWS - list.malformed - list.duplicates)
    expect(list.malformed).toBeGreaterThan(0)
    expect(list.duplicates).toBeGreaterThan(0)
  })

  it('CONTROL: the reader sees a list that was tampered with (a good line replaced by a repeat, a malformed line made good)', () => {
    const repeated = [...list.lines]
    repeated[10] = (repeated[11] ?? '').toUpperCase()
    expect(shapeOf(repeated).duplicates).toBe(list.duplicates + 1)
    expect(shapeOf(repeated).good).toBe(list.pending - 1)
    const healed = list.lines.map((l) => (ADDRESS_RULE.test(l) ? l : 'fixed@free.example.test'))
    expect(shapeOf(healed).malformed).toBe(0)
  })

  it('spreads the malformed and the repeated lines through the list, none at either end and no two of one kind together', () => {
    const at = (pred: (l: string) => boolean): number[] => list.lines.flatMap((l, i) => (pred(l) ? [i] : []))
    const bad = at((l) => !ADDRESS_RULE.test(l))
    const dups = at((l) => ADDRESS_RULE.test(l) && l !== l.toLowerCase())
    expect(bad).toHaveLength(list.malformed)
    expect(dups).toHaveLength(list.duplicates)
    for (const i of [...bad, ...dups]) {
      expect(i).toBeGreaterThan(1)
      expect(i).toBeLessThan(BIG_ROWS - 1000)
    }
    expect(new Set([...bad, ...dups]).size).toBe(bad.length + dups.length)
    expect(Math.min(...bad.slice(1).map((v, k) => v - (bad[k] ?? 0)))).toBeGreaterThan(1000)
  })

  it('puts four of five good addresses on the fixture domains that have no record (charged) and one on the domain that has an MX (free)', () => {
    const goods = list.lines.filter((l) => ADDRESS_RULE.test(l) && l === l.toLowerCase())
    expect(goods).toHaveLength(list.pending)
    const free = goods.filter((l) => l.endsWith('@free.example.test')).length
    const d = goods.filter((l) => /@d[1-4]\.example\.test$/.test(l)).length
    expect(free + d).toBe(goods.length)
    expect(free).toBe(goods.length / 5)
    expect(domainFor(0)).toBe('d1.example.test')
    expect(domainFor(3)).toBe('d4.example.test')
    expect(domainFor(4)).toBe('free.example.test')
    expect(domainFor(5)).toBe('d2.example.test')
  })

  it('is unique to its run: two tags share no address, and every good address carries its tag', () => {
    const other = bigVerifyList('ctl1-abc123-1')
    const mine = new Set(list.lines.map((l) => l.toLowerCase()).filter((l) => ADDRESS_RULE.test(l)))
    expect(other.lines.map((l) => l.toLowerCase()).filter((l) => ADDRESS_RULE.test(l) && mine.has(l))).toEqual([])
    expect(list.lines.filter((l) => ADDRESS_RULE.test(l) && l === l.toLowerCase()).every((l) => l.startsWith('ctl1-abc123-0-'))).toBe(true)
  })

  it('refuses what it cannot make: a tag that is not lower case, a list outside 100 to 100,000 lines, a list too short for its odd lines', () => {
    expect(() => bigVerifyList('Ctl1')).toThrow('lower case')
    expect(() => bigVerifyList('ctl', 99)).toThrow('outside 100 to 100000')
    expect(() => bigVerifyList('ctl', BIG_ROWS + 1)).toThrow('outside 100 to 100000')
    expect(() => bigVerifyList('ctl', 100, 40, 40)).toThrow('no room')
  })

  it('makes a short list too (the rules do not depend on the size)', () => {
    const short = bigVerifyList('ctl-short', 1000, 3, 2)
    expect(short.lines).toHaveLength(1000)
    expect(shapeOf(short.lines)).toEqual({ malformed: 3, duplicates: 2, good: 995 })
  })
})

const r = (ordinal: number, origin: string, state: string, decision = 'free', unit: string | null = null): ResultLike => ({ ordinal, origin, state, decision, unit })

/** A tidy set of results for a list of 10 lines: 2 malformed or repeated (the platform's own), 3 settled by module 1 (one charged), 5 cancelled (free). */
function tidy(): ResultLike[] {
  return [
    r(1, 'module', 'invalid', 'charge', 'm1_own'),
    r(2, 'module', 'risky'),
    r(3, 'platform', 'malformed'),
    r(4, 'module', 'invalid', 'charge', 'm1_own'),
    r(5, 'platform', 'duplicate'),
    r(6, 'module', 'cancelled'),
    r(7, 'platform', 'cancelled'),
    r(8, 'module', 'cancelled'),
    r(9, 'module', 'cancelled'),
    r(10, 'module', 'cancelled'),
  ]
}

describe('tallyResults', () => {
  it('counts a tidy set: every row once, the module settled 3, 5 cancelled, 1 malformed, 1 repeat, nothing else, nothing cancelled is charged', () => {
    const t = tallyResults(tidy(), 10)
    expect(t).toMatchObject({ count: 10, distinctOrdinals: 10, everyRowOnce: true, moduleSettled: 3, cancelled: 5, malformed: 1, duplicate: 1, other: 0, cancelledButCharged: 0, chargedNotSettled: 0 })
    expect(t.chargedByUnit).toEqual({ m1_own: 2 })
    expect(t.moduleSettled + t.cancelled + t.malformed + t.duplicate + t.other).toBe(10)
  })

  it('CONTROL: a missing row, a row with two results and an ordinal outside the list each break "every row once"', () => {
    const missing = tidy().slice(1)
    expect(tallyResults(missing, 10).everyRowOnce).toBe(false)
    const twice = [...tidy().slice(0, 9), r(9, 'module', 'cancelled')]
    const tw = tallyResults(twice, 10)
    expect(tw.count).toBe(10)
    expect(tw.distinctOrdinals).toBe(9)
    expect(tw.everyRowOnce).toBe(false)
    const outside = [...tidy().slice(0, 9), r(11, 'module', 'cancelled')]
    expect(tallyResults(outside, 10).everyRowOnce).toBe(false)
    const shifted = tidy().map((x) => ({ ...x, ordinal: x.ordinal + 1 }))
    expect(tallyResults(shifted, 10).everyRowOnce).toBe(false)
    expect(tallyResults([], 10).everyRowOnce).toBe(false)
  })

  it('CONTROL: a cancelled row that is charged, or that names a unit, is counted; so is a charge that module 1 did not settle', () => {
    const paid = tidy()
    paid[5] = r(6, 'module', 'cancelled', 'charge', 'm1_own')
    expect(tallyResults(paid, 10).cancelledButCharged).toBe(1)
    expect(tallyResults(paid, 10).chargedNotSettled).toBe(1)
    const named = tidy()
    named[6] = r(7, 'platform', 'cancelled', 'free', 'm1_own')
    expect(tallyResults(named, 10).cancelledButCharged).toBe(1)
    const own = tidy()
    own[2] = r(3, 'platform', 'malformed', 'charge', 'm1_own')
    expect(tallyResults(own, 10).chargedNotSettled).toBe(1)
  })

  it('CONTROL: a state the list cannot produce is counted as other, and the parts then no longer add up to the rows', () => {
    const odd = tidy()
    odd[1] = r(2, 'platform', 'excluded')
    const t = tallyResults(odd, 10)
    expect(t.other).toBe(1)
    expect(t.moduleSettled).toBe(2)
  })

  it('prices the charged results by unit: 1 for module 1\'s own, the preview\'s reserve rate for the vendor', () => {
    const mixed = [...tidy().slice(0, 9), r(10, 'module', 'risky', 'charge', 'm1_vendor')]
    const t = tallyResults(mixed, 10)
    const price = (unit: string): number => (unit === 'm1_vendor' ? 2 : 1)
    expect(creditsCharged(t, price)).toBe(2 * 1 + 1 * 2)
    expect(creditsCharged(tallyResults([], 10), price)).toBe(0)
    expect(creditsCharged(t, () => 0)).toBe(0)
  })
})
