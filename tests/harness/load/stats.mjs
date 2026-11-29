// The pure half of the page-timing script of the load test (tests/harness/load/pages.mjs; Phase 8, chunk B5): the percentile the stage asserts on, the summary it prints, and the one-time-password
// arithmetic the administrators' second step needs. Nothing here touches the network or the clock unless it is given a clock, so tests/harness/load/stage-selftest.sh runs it with `node` and holds it to
// fixed answers (a percentile that cannot be wrong in a way the selftest does not see is the point: the bound of the load test is a p95).

/** The nearest-rank percentile of a list of numbers (0 < p <= 100): the value at rank ceil(p/100 * n) of the sorted list. An empty list has none (null), never 0. */
export function percentile(values, p) {
  if (!Array.isArray(values) || values.length === 0) return null
  if (!(p > 0 && p <= 100)) throw new Error('percentile: p must be above 0 and at most 100')
  const sorted = values.filter((v) => typeof v === 'number' && Number.isFinite(v)).sort((a, b) => a - b)
  if (sorted.length === 0) return null
  const rank = Math.max(1, Math.ceil((p / 100) * sorted.length))
  return sorted[rank - 1]
}

const round1 = (n) => (n === null ? null : Math.round(n * 10) / 10)

/** n, p50, p95 and max of a list (milliseconds, one decimal); every member null when there is no number. */
export function summarize(values) {
  const nums = (values ?? []).filter((v) => typeof v === 'number' && Number.isFinite(v))
  return { n: nums.length, p50: round1(percentile(nums, 50)), p95: round1(percentile(nums, 95)), max: round1(nums.length === 0 ? null : Math.max(...nums)) }
}

/** The samples grouped by page: { page: { loads, load: summary, ready: summary, dataReady: summary, failed } }. A sample is { page, load_ms, ready_ms, data_ready_ms, ok }. */
export function summarizePages(samples) {
  const by = new Map()
  for (const s of samples) {
    if (!by.has(s.page)) by.set(s.page, [])
    by.get(s.page).push(s)
  }
  const out = {}
  for (const [page, list] of [...by.entries()].sort(([a], [b]) => (a < b ? -1 : 1))) {
    out[page] = {
      loads: list.length,
      failed: list.filter((s) => s.ok === false).length,
      load: summarize(list.map((s) => s.load_ms)),
      ready: summarize(list.map((s) => s.ready_ms)),
      dataReady: summarize(list.map((s) => s.data_ready_ms)),
    }
  }
  return out
}

/** The pages whose p95 of the load event is over the bound (or has no number at all): [{ page, p95 }]. */
export function overBound(summary, boundMs) {
  const out = []
  for (const [page, s] of Object.entries(summary)) {
    if (s.load.p95 === null || s.load.p95 > boundMs) out.push({ page, p95: s.load.p95 })
  }
  return out
}

// ---- TOTP (RFC 6238: HMAC-SHA1, 30-second steps, 6 digits), on node:crypto only: the administrators' second step is a TOTP factor ------------------------------------------------------------------

import { createHmac } from 'node:crypto'

const B32 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'

export function base32Decode(text) {
  const clean = String(text).replace(/[\s=]+/g, '').toUpperCase()
  if (clean === '') throw new Error('totp: the secret is empty')
  let bits = 0
  let value = 0
  const out = []
  for (const ch of clean) {
    const v = B32.indexOf(ch)
    if (v < 0) throw new Error('totp: the secret is not base32')
    value = (value << 5) | v
    bits += 5
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff)
      bits -= 8
    }
  }
  return Buffer.from(out)
}

export function hotp(key, counter, digits = 6) {
  const msg = Buffer.alloc(8)
  msg.writeBigUInt64BE(BigInt(counter))
  const mac = createHmac('sha1', key).update(msg).digest()
  const offset = mac[mac.length - 1] & 0x0f
  const bin = mac.readUInt32BE(offset) & 0x7fffffff
  return String(bin % 10 ** digits).padStart(digits, '0')
}

export const stepOf = (atMs) => Math.floor(atMs / 1000 / 30)
export const secondsLeftInStep = (atMs) => 30 - ((atMs / 1000) % 30)

/** The steps a code may be made for: the current, the next and, while at least ten seconds are left, the previous (the login service accepts one step either side). */
export function candidateSteps(atMs) {
  const step = stepOf(atMs)
  const out = [step, step + 1]
  if (secondsLeftInStep(atMs) >= 10) out.push(step - 1)
  return out
}

/**
 * A code of the secret for a step that was not handed out before, the first unused of candidateSteps; when all were used it waits for the next step (the clock and the pause are parameters so that a test
 * can give fake ones). `used` is a Set of steps for ONE secret.
 */
export async function freshCode(secret, used, clock = { now: () => Date.now(), sleep: (ms) => new Promise((r) => setTimeout(r, ms)) }) {
  const key = base32Decode(secret)
  for (;;) {
    const at = clock.now()
    for (const step of candidateSteps(at)) {
      if (!used.has(step)) {
        used.add(step)
        return hotp(key, step)
      }
    }
    await clock.sleep(Math.ceil(secondsLeftInStep(at) * 1000) + 250)
  }
}
