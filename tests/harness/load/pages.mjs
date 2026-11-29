// The page-timing script of the load test (Phase 8, chunk B5; tests/harness/load/stage.sh runs it in Playwright's Chromium, from the digest-pinned image, INSIDE the private network, while the jobs of the load run).
// It measures what a person waits for: the NAVIGATION TIMING of each main screen, as 20 different users (and a few administrators) each load each page several times, every load in a browser context of its own
// (a cold cache, a fresh sign-in): the sign-in page, the dashboard, the jobs list, one job's detail with its results table, and, for an administrator, the Users and the Monitoring (every user's jobs) screens.
//
// What is measured, per load (milliseconds from the start of the navigation, the browser's own clock):
//   load_ms        the load event (loadEventEnd): THE NUMBER THE STAGE ASSERTS (LOAD_P95_MS in stage.sh)
//   dcl_ms         domContentLoaded, ttfb_ms the first byte of the document
//   ready_ms       the page's heading is on the screen (the app has booted and asked the platform who is signed in)
//   data_ready_ms  the screen's own data is on the screen (a job row, a results row, a user row), or null after ten seconds
// The p50, p95 and max of each are printed per page (stats.mjs, nearest rank). Every console error and every uncaught page error of every load is counted and named; the one the app's own boot makes on the
// sign-in page, the 401 that POST /session/refresh answers when nobody is signed in, is counted apart (expected_401) and never as an error: it is the platform saying "nobody", which is the answer a signed-out
// page asks for. A load that could not sign in, or whose page never showed its heading, is a failed load and is counted.
//
// THE SIGN-IN IS THE PLATFORM'S OWN ROUTE, CALLED THROUGH THE CONTEXT'S REQUEST CLIENT (POST /session/login: the context keeps the httpOnly refresh cookie like a browser's), so the page boots signed in exactly
// as it does after the sign-in screen; an administrator's second step is POST /session/mfa/verify with a code of the factor the script enrolled once with the administrator's one-time code (POST /session/mfa/enroll).
// Nothing here prints a password, a token, a code or a secret: the output names pages, users by tag and numbers.
//
// Environment: E2E_BASE_URL (the app's https origin), LOAD_FIXTURES (the JSON the stage wrote: {users:[{tag,email,password,job_id}], admins:[{tag,email,password,enrol_code}]}), LOAD_OUT (the directory the numbers
// are written to), LOAD_ROUNDS (5), LOAD_SPACING_S (90: a round starts this long after the last one started, so that the loads are spread over the run), LOAD_CONCURRENCY (4: loads at once).
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { freshCode, summarizePages } from './stats.mjs'

const require = createRequire('/work/web/package.json')
let pw = require('@playwright/test')
if (pw.chromium === undefined) pw = require('playwright-core') // the library the test runner is built on (the same version, hoisted beside it by npm)
const { chromium, request } = pw

const BASE = process.env.E2E_BASE_URL
const OUT = process.env.LOAD_OUT ?? '/load-artifacts'
const ROUNDS = Number(process.env.LOAD_ROUNDS ?? 5)
const SPACING_S = Number(process.env.LOAD_SPACING_S ?? 90)
const CONCURRENCY = Number(process.env.LOAD_CONCURRENCY ?? 4)
const READY_MS_TIMEOUT = 30000
const DATA_MS_TIMEOUT = 10000

const die = (m) => {
  console.error('pages: ' + m)
  process.exit(2)
}
if (!BASE || !process.env.LOAD_FIXTURES) die('E2E_BASE_URL and LOAD_FIXTURES are required')
if (!(ROUNDS >= 1 && SPACING_S >= 0 && CONCURRENCY >= 1)) die('LOAD_ROUNDS and LOAD_CONCURRENCY are at least 1 and LOAD_SPACING_S at least 0')
const fixtures = JSON.parse(readFileSync(process.env.LOAD_FIXTURES, 'utf8'))
if (!Array.isArray(fixtures.users) || fixtures.users.length < 1) die('the fixtures file holds no user')
const admins = Array.isArray(fixtures.admins) ? fixtures.admins : []

// the pages, in the order a person meets them: how to reach each, what to wait for to call its data there
const PAGES = {
  signin: { path: () => '/', who: 'anon', data: null },
  dashboard: { path: () => '/', who: 'user', data: null },
  jobs: { path: () => '/jobs', who: 'user', data: '[data-testid^="job-row-"]' },
  job_detail: { path: (u) => `/jobs/${u.job_id}`, who: 'user', data: '[data-testid^="results-row-"]' },
  admin_users: { path: () => '/admin/users', who: 'admin', data: 'table tbody tr' },
  admin_monitoring: { path: () => '/admin/jobs', who: 'admin', data: 'table tbody tr' },
}

const ctxOptions = { baseURL: BASE, ignoreHTTPSErrors: true, locale: 'en-US', timezoneId: 'UTC' }
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

// ---- the administrators' second step, enrolled once ----------------------------------------------------------------------------------------------------------------------------------------------------
const adminState = new Map() // tag -> { factorId, secret, used: Set }

async function enrolAdmins() {
  const api = await request.newContext(ctxOptions)
  for (const a of admins) {
    const login = await api.post('/session/login', { data: { email: a.email, password: a.password } })
    if (login.status() !== 200) die(`the administrator ${a.tag} could not sign in (HTTP ${login.status()})`)
    const token = (await login.json()).access_token
    const enrol = await api.post('/session/mfa/enroll', { headers: { Authorization: `Bearer ${token}` }, data: { enrolment_code: a.enrol_code } })
    if (enrol.status() !== 200) die(`the administrator ${a.tag}'s enrolment was refused (HTTP ${enrol.status()}${await errCode(enrol)})`)
    const body = await enrol.json()
    const used = new Set()
    const code = await freshCode(body.secret, used)
    const verify = await api.post('/session/mfa/verify', { headers: { Authorization: `Bearer ${token}` }, data: { factor_id: body.factor_id, code } })
    if (verify.status() !== 200) die(`the administrator ${a.tag}'s first code was refused (HTTP ${verify.status()}${await errCode(verify)})`)
    adminState.set(a.tag, { factorId: body.factor_id, secret: body.secret, used })
  }
  await api.dispose()
  console.log(`pages: ${admins.length} administrator(s) enrolled their second step`)
}

async function errCode(res) {
  try {
    const c = (await res.json())?.error?.code
    return typeof c === 'string' ? `, ${c}` : ''
  } catch {
    return ''
  }
}

// ---- one administrator at a time: the login service ends every OTHER session of a user who is below the second step when that user verifies a factor, so two loads of one administrator that overlap would end each other (a load that was refused for it is not a slow load)
const locks = new Map()
async function withLock(key, fn) {
  const prev = locks.get(key) ?? Promise.resolve()
  let release
  locks.set(key, new Promise((r) => (release = r)))
  await prev
  try {
    return await fn()
  } finally {
    release()
  }
}

// ---- one load ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
async function signIn(context, who) {
  const login = await context.request.post('/session/login', { data: { email: who.email, password: who.password } })
  if (login.status() !== 200) throw new Error(`sign-in answered HTTP ${login.status()}`)
  const body = await login.json()
  if (who.kind !== 'admin') return
  const st = adminState.get(who.tag)
  if (!st) throw new Error('the administrator has no enrolled factor')
  const factor = (body.factors ?? []).find((f) => f.type === 'totp' && f.status === 'verified')
  const code = await freshCode(st.secret, st.used)
  const verify = await context.request.post('/session/mfa/verify', { headers: { Authorization: `Bearer ${body.access_token}` }, data: { factor_id: factor?.id ?? st.factorId, code } })
  if (verify.status() !== 200) throw new Error(`the second step answered HTTP ${verify.status()}`)
}

async function oneLoad(browser, pageKey, who, round) {
  const spec = PAGES[pageKey]
  const sample = { page: pageKey, who: who.tag, round, load_ms: null, dcl_ms: null, ttfb_ms: null, ready_ms: null, data_ready_ms: null, ok: false, errors: [], expected_401: 0, note: '' }
  const context = await browser.newContext(ctxOptions)
  try {
    if (spec.who !== 'anon') await signIn(context, who)
    const page = await context.newPage()
    page.on('console', (m) => {
      if (m.type() !== 'error') return
      const url = m.location()?.url ?? ''
      if (pageKey === 'signin' && url.endsWith('/session/refresh') && /\b401\b/.test(m.text())) sample.expected_401++
      else sample.errors.push(`console: ${m.text().slice(0, 160)}${url ? ` (${new URL(url, BASE).pathname})` : ''}`)
    })
    page.on('pageerror', (e) => sample.errors.push(`page error: ${String(e.message).slice(0, 160)}`))
    await page.goto(spec.path(who), { waitUntil: 'load', timeout: READY_MS_TIMEOUT })
    await page.waitForFunction(() => (performance.getEntriesByType('navigation')[0]?.loadEventEnd ?? 0) > 0, null, { timeout: 5000 }).catch(() => {})
    const nav = await page.evaluate(() => {
      const n = performance.getEntriesByType('navigation')[0]
      return n ? { load: n.loadEventEnd, dcl: n.domContentLoadedEventEnd, ttfb: n.responseStart } : null
    })
    if (!nav || !(nav.load > 0)) throw new Error('the browser recorded no load event')
    sample.load_ms = nav.load
    sample.dcl_ms = nav.dcl
    sample.ttfb_ms = nav.ttfb
    await page.locator('h1').first().waitFor({ state: 'visible', timeout: READY_MS_TIMEOUT })
    sample.ready_ms = await page.evaluate(() => performance.now())
    if (spec.data) {
      try {
        await page.locator(spec.data).first().waitFor({ state: 'visible', timeout: DATA_MS_TIMEOUT })
        sample.data_ready_ms = await page.evaluate(() => performance.now())
      } catch {
        sample.note = 'the screen showed no data row within ten seconds'
      }
    }
    sample.ok = true
  } catch (e) {
    sample.note = String(e.message ?? e).split('\n')[0].slice(0, 200)
  } finally {
    await context.close().catch(() => {})
  }
  return sample
}

// ---- the run -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
async function pool(tasks, n) {
  const results = []
  let next = 0
  await Promise.all(
    Array.from({ length: Math.min(n, tasks.length) }, async () => {
      for (;;) {
        const i = next++
        if (i >= tasks.length) return
        results[i] = await tasks[i]()
      }
    }),
  )
  return results
}

const t0 = Date.now()
mkdirSync(OUT, { recursive: true })
if (admins.length > 0) await enrolAdmins()
const browser = await chromium.launch()
const samples = []
for (let round = 1; round <= ROUNDS; round++) {
  const started = Date.now()
  const tasks = []
  for (const u of fixtures.users) {
    for (const key of ['signin', 'dashboard', 'jobs', 'job_detail']) tasks.push(() => oneLoad(browser, key, { ...u, kind: 'user' }, round))
  }
  for (const a of admins) {
    for (const key of ['admin_users', 'admin_monitoring']) tasks.push(() => withLock(a.tag, () => oneLoad(browser, key, { ...a, kind: 'admin' }, round)))
  }
  const got = await pool(tasks, CONCURRENCY)
  samples.push(...got)
  const bad = got.filter((s) => !s.ok).length
  const errs = got.reduce((n, s) => n + s.errors.length, 0)
  console.log(`pages: round ${round} of ${ROUNDS}: ${got.length} loads in ${Math.round((Date.now() - started) / 1000)} s, ${bad} failed, ${errs} console or page error(s)`)
  if (round < ROUNDS) {
    const wait = SPACING_S * 1000 - (Date.now() - started)
    if (wait > 0) await sleep(wait)
  }
}
await browser.close()

const summary = summarizePages(samples)
const errors = samples.reduce((n, s) => n + s.errors.length, 0)
const expected401 = samples.reduce((n, s) => n + s.expected_401, 0)
const failed = samples.filter((s) => !s.ok)
writeFileSync(`${OUT}/pages.json`, JSON.stringify({ samples }, null, 1))
writeFileSync(
  `${OUT}/pages-summary.json`,
  JSON.stringify({ rounds: ROUNDS, spacing_s: SPACING_S, concurrency: CONCURRENCY, users: fixtures.users.length, admins: admins.length, loads: samples.length, failed_loads: failed.length, errors, expected_401: expected401, seconds: Math.round((Date.now() - t0) / 1000), pages: summary }, null, 1),
)
console.log('LOAD PAGES  (milliseconds from the start of the navigation; nearest-rank percentiles)')
console.log('  page               loads  failed |  load p50   p95   max | ready p50   p95   max | data p50   p95   max')
const pad = (v, n) => String(v ?? '-').padStart(n)
for (const [page, s] of Object.entries(summary)) {
  console.log(`  ${page.padEnd(18)} ${pad(s.loads, 5)} ${pad(s.failed, 7)} | ${pad(s.load.p50, 9)} ${pad(s.load.p95, 5)} ${pad(s.load.max, 5)} | ${pad(s.ready.p50, 9)} ${pad(s.ready.p95, 5)} ${pad(s.ready.max, 5)} | ${pad(s.dataReady.p50, 8)} ${pad(s.dataReady.p95, 5)} ${pad(s.dataReady.max, 5)}`)
}
console.log(`LOAD PAGES  ${samples.length} loads in ${Math.round((Date.now() - t0) / 1000)} s; ${failed.length} failed; ${errors} console or page error(s); ${expected401} expected 401 of POST /session/refresh on the sign-in page`)
for (const s of failed.slice(0, 12)) console.log(`  failed load: ${s.page} ${s.who} round ${s.round}: ${s.note}`)
for (const s of samples.filter((x) => x.errors.length > 0).slice(0, 12)) console.log(`  error in ${s.page} ${s.who} round ${s.round}: ${s.errors[0]}`)
