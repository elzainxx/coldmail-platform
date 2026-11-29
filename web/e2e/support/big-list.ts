// The list of the verification-cancel test (job-controls.spec.ts, Phase 8 chunk A1b) and the arithmetic of what its results must add up to. Pure functions, no browser: web/e2e/support/big-list.test.ts holds them
// to their own rules, with controls that fail when a rule is broken, because the spec itself runs only on the runner.
//
// THE LIST IS THE LONGEST THE JOB API TAKES (internal/jobs DefaultMaxRows, 100,000 lines) and is made the way the platform's own proof of a big cancel makes it (tests/harness/jobscenario/api.go genRows, stage J8 of
// the `jobs` scope): distinct addresses on the five fixture domains of module 1's DNS (four with no record at all, answered `invalid / no_mx` and CHARGED, one with an MX, answered `risky / plausible` and FREE),
// a few malformed lines (the platform's own result, free) and a few repeats of an earlier address in capital letters (the platform's own result, free), spread through the list and not grouped at an end.
// Every address carries the tag of the run, so that no other spec's list, no earlier execution of the same test and no suppression of another spec can touch it.

/** The platform's limit for one job (internal/jobs DefaultMaxRows, which is module 1's own limit for one job). */
export const BIG_ROWS = 100_000

export interface BigList {
  /** the data lines, in order, WITHOUT the header (createVerifyDraft adds `email`) */
  lines: string[]
  rows: number
  /** lines that are no address (the platform's own result, `malformed`) */
  malformed: number
  /** lines that repeat an earlier address in another spelling (the platform's own result, `duplicate`) */
  duplicates: number
  /** the rows that reach module 1 (what the preview calls `units`) */
  pending: number
}

const pad = (n: number): string => String(n).padStart(6, '0')

/** The domain of the g-th good address: four with no record in the fixture DNS (charged) and every fifth one with an MX (free), as the platform's jobscenario does. */
export function domainFor(g: number): string {
  return g % 5 === 4 ? 'free.example.test' : `d${(g % 4) + 1}.example.test`
}

/** Four shapes of a line the platform's address rule refuses (the platform's `malformed`: no_at, two @, no local part, no dot in the domain), used in turn. */
function malformedLine(n: number): string {
  switch (n % 4) {
    case 0:
      return `no-at-sign-${pad(n)}.example.test`
    case 1:
      return `two@@signs-${pad(n)}.example.test`
    case 2:
      return `@no-local-part-${pad(n)}.example.test`
    default:
      return `nodot-${pad(n)}@localhost`
  }
}

/**
 * `rows` lines for the run `tag` (lower case letters, digits and hyphens): `bad` malformed lines and `dup` repeats of an earlier good address in capital letters, the rest distinct good addresses.
 * The malformed lines sit at the positions 3 + k * stride and the repeats at 5 + k * stride (so a repeat always has an earlier address to repeat, and no two kinds meet). Deterministic.
 */
export function bigVerifyList(tag: string, rows: number = BIG_ROWS, bad = 5, dup = 5): BigList {
  if (!/^[a-z0-9][a-z0-9-]*$/.test(tag)) throw new Error(`the tag '${tag}' of a list must be lower case letters, digits and hyphens`)
  if (!Number.isInteger(rows) || rows < 100 || rows > BIG_ROWS) throw new Error(`a list of ${rows} lines is outside 100 to ${BIG_ROWS}`)
  if (!Number.isInteger(bad) || !Number.isInteger(dup) || bad < 0 || dup < 0) throw new Error('the numbers of malformed and repeated lines must be whole numbers, zero or more')
  const stride = Math.floor(rows / (bad + dup + 2))
  if (stride < 3) throw new Error(`a list of ${rows} lines has no room for ${bad} malformed and ${dup} repeated lines`)
  const kinds = new Map<number, 'bad' | 'dup'>()
  for (let k = 0; k < bad; k++) kinds.set(3 + k * stride, 'bad')
  for (let k = 0; k < dup; k++) {
    const at = 5 + k * stride
    if (kinds.has(at)) throw new Error('a repeated line and a malformed line would meet')
    kinds.set(at, 'dup')
  }
  const lines: string[] = []
  const goods: string[] = []
  let badN = 0
  let dupN = 0
  for (let i = 0; i < rows; i++) {
    const kind = kinds.get(i)
    if (kind === 'bad') {
      lines.push(malformedLine(badN++))
    } else if (kind === 'dup') {
      const earlier = goods[(dupN++ * 7) % goods.length]
      if (earlier === undefined) throw new Error('a repeated line has no earlier address to repeat')
      lines.push(earlier.toUpperCase())
    } else {
      const address = `${tag}-${pad(goods.length + 1)}@${domainFor(goods.length)}`
      goods.push(address)
      lines.push(address)
    }
  }
  return { lines, rows, malformed: bad, duplicates: dup, pending: rows - bad - dup }
}

/** What the tally reads of a result (a subset of JobResult). */
export interface ResultLike {
  ordinal: number
  origin: string
  state: string
  decision: string
  unit: string | null
}

export interface Tally {
  /** every result the job holds */
  count: number
  /** how many different ordinals they carry */
  distinctOrdinals: number
  /** the ordinals are exactly 1 .. rows, each once: every row of the list has exactly one result and nothing else has */
  everyRowOnce: boolean
  /** answered by module 1 and not cancelled: the rows module 1 settled (valid, risky, invalid, unknown) */
  moduleSettled: number
  /** `cancelled`, whoever recorded it */
  cancelled: number
  /** the platform's own results of the malformed lines and of the repeats */
  malformed: number
  duplicate: number
  /** results that are none of the four (a state this list cannot produce) */
  other: number
  /** a cancelled result that is charged or names a unit */
  cancelledButCharged: number
  /** a charged result that module 1 did not settle (origin not `module`, or cancelled) */
  chargedNotSettled: number
  /** how many results are charged, by the unit they name */
  chargedByUnit: Record<string, number>
}

/** Counts a job's results against the list of `rows` lines. Reads only; every figure is a plain count. */
export function tallyResults(results: readonly ResultLike[], rows: number): Tally {
  const ordinals = new Set<number>()
  let min = Number.POSITIVE_INFINITY
  let max = Number.NEGATIVE_INFINITY
  const t: Tally = {
    count: results.length,
    distinctOrdinals: 0,
    everyRowOnce: false,
    moduleSettled: 0,
    cancelled: 0,
    malformed: 0,
    duplicate: 0,
    other: 0,
    cancelledButCharged: 0,
    chargedNotSettled: 0,
    chargedByUnit: {},
  }
  for (const r of results) {
    ordinals.add(r.ordinal)
    min = Math.min(min, r.ordinal)
    max = Math.max(max, r.ordinal)
    const settledByModule = r.origin === 'module' && r.state !== 'cancelled'
    if (r.state === 'cancelled') t.cancelled++
    else if (settledByModule) t.moduleSettled++
    else if (r.state === 'malformed') t.malformed++
    else if (r.state === 'duplicate') t.duplicate++
    else t.other++
    if (r.state === 'cancelled' && (r.decision !== 'free' || r.unit !== null)) t.cancelledButCharged++
    if (r.decision === 'charge') {
      if (!settledByModule) t.chargedNotSettled++
      const unit = r.unit ?? '(no unit)'
      t.chargedByUnit[unit] = (t.chargedByUnit[unit] ?? 0) + 1
    }
  }
  t.distinctOrdinals = ordinals.size
  t.everyRowOnce = results.length === rows && ordinals.size === rows && min === 1 && max === rows
  return t
}

/** The credits the charged results cost: `price` says what one result of a unit costs (module 1's own and cached answers are 1, the vendor's is the preview's reserve rate). */
export function creditsCharged(t: Tally, price: (unit: string) => number): number {
  return Object.entries(t.chargedByUnit).reduce((sum, [unit, n]) => sum + n * price(unit), 0)
}
