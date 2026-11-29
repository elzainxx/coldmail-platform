// check-report.mjs — reads the Playwright JSON report of the e2e scope and says whether the run proves anything.
//
//   node check-report.mjs <results.json> <minimum tests> [<listed tests>]
//
// A green exit status of `playwright test` is not enough (false-green class 8: a run of zero tests exits 0): this reads the report the run itself wrote and is RED when
//   - the file is missing, empty or not a Playwright JSON report (no `stats`);
//   - fewer than <minimum> tests ran (the floor; a floor below 1 is refused);
//   - any test failed (`unexpected`), passed only on a retry (`flaky`), or was skipped (`skipped`: a test that cannot run FAILS, it never skips; `test.skip` and `test.fixme` are refused);
//   - <listed tests> is given and the number that ran is not that number (a spec that was listed and did not run is not a pass).
// Prints one line per fact and, last, `check-report: OK` or `check-report: RED`. It prints no test output and no attachment: only counts and the titles of the tests.
//
//   node check-report.mjs <results.json> <minimum tests> <listed tests> --repeat=<n>        (Phase 8, chunk A1b: the REPEAT MODE of the stage, H_E2E_REPEAT)
//
// The report of ONE test run n times (`--repeat-each=n --retries=0`). On top of every check above it is RED unless EXACTLY n tests are in the report and every one of them passed on its FIRST and only attempt:
// a test that has a second attempt (a `retry` index above 0, or more than one result: Playwright's own retry) is a failure here even when the attempt passed, and a report whose tests carry no per-attempt
// `results` cannot prove there was no retry and is RED. It prints `E2E-REPEAT: k of n executions passed (retries r)` (k: executions that passed at the first attempt; r: second and later attempts found) and
// is red unless k == n. The stage passes n as the minimum and as the listed count, so a repeat that ran fewer than n times is red for that reason too.
// Exit status: 0 green, 1 red, 2 usage.
import { readFileSync } from 'node:fs'

const flags = process.argv.slice(2).filter((a) => a.startsWith('--'))
const [file, minText, listedText] = process.argv.slice(2).filter((a) => !a.startsWith('--'))
const min = Number(minText)
let repeat
for (const f of flags) {
  const m = /^--repeat=([0-9]+)$/.exec(f)
  if (!m || repeat !== undefined || Number(m[1]) < 1) {
    console.error('usage: check-report.mjs <results.json> <minimum tests, at least 1> [<listed tests>] [--repeat=<executions, at least 1>]')
    process.exit(2)
  }
  repeat = Number(m[1])
}
if (!file || !Number.isInteger(min) || min < 1) {
  console.error('usage: check-report.mjs <results.json> <minimum tests, at least 1> [<listed tests>] [--repeat=<executions, at least 1>]')
  process.exit(2)
}
if (repeat !== undefined && (listedText === undefined || min !== repeat)) {
  console.error('usage: check-report.mjs: the repeat mode needs the listed count and a minimum equal to the number of executions')
  process.exit(2)
}
const listed = listedText === undefined ? undefined : Number(listedText)
if (listed !== undefined && (!Number.isInteger(listed) || listed < 1)) {
  console.error('check-report: the number of listed tests must be a whole number of at least 1')
  process.exit(2)
}

const problems = []
const red = (m) => problems.push(m)
let repeatSummary
let report
try {
  const text = readFileSync(file, 'utf8')
  if (text.trim() === '') red(`${file} is empty: the run wrote no report (the instrument matched nothing)`)
  else report = JSON.parse(text)
} catch (e) {
  red(`${file} cannot be read as a report: ${e instanceof Error ? e.message : String(e)}`)
}

if (report) {
  const s = report.stats
  if (!s || ![s.expected, s.unexpected, s.flaky, s.skipped].every((n) => Number.isInteger(n))) {
    red('the report has no `stats` with expected, unexpected, flaky and skipped: it is not a Playwright JSON report')
  } else {
    const titles = []
    const allTests = []
    const walk = (suite, trail) => {
      const here = suite.title ? [...trail, suite.title] : trail
      for (const spec of suite.specs ?? []) {
        titles.push(`${[...here, spec.title].join(' > ')} [${(spec.tests ?? []).map((t) => t.status).join(',')}]`)
        allTests.push(...(spec.tests ?? []))
      }
      for (const child of suite.suites ?? []) walk(child, here)
    }
    for (const suite of report.suites ?? []) walk(suite, [])
    console.log(`check-report: ${s.expected} passed, ${s.unexpected} failed, ${s.flaky} flaky, ${s.skipped} skipped, ${titles.length} test(s) named in the report`)
    for (const t of titles) console.log(`  - ${t}`)
    if (s.unexpected > 0) red(`${s.unexpected} test(s) failed`)
    if (s.flaky > 0) red(`${s.flaky} test(s) passed only on a retry (flaky): there are no retries in this scope`)
    if (s.skipped > 0) red(`${s.skipped} test(s) were skipped: a test that cannot run FAILS, it never skips`)
    const ran = s.expected + s.unexpected + s.flaky
    if (ran < min) red(`only ${ran} test(s) ran, the floor is ${min}: the specs did not run (or the floor was raised and a spec was lost)`)
    if (listed !== undefined && ran !== listed) red(`${listed} test(s) were listed and ${ran} ran: a listed spec did not run`)
    if (repeat !== undefined) {
      // the repeat mode: every execution must have passed at its FIRST and only attempt (Playwright keeps one `results` entry per attempt, `retry` counting from 0)
      let passedFirst = 0
      let retries = 0
      let noResults = 0
      for (const t of allTests) {
        const results = Array.isArray(t.results) ? t.results : []
        if (results.length === 0) {
          noResults++
          continue
        }
        const later = Math.max(results.filter((r) => Number(r.retry ?? 0) > 0).length, results.length - 1)
        retries += later
        if (t.status === 'expected' && later === 0 && results[0].status === 'passed') passedFirst++
      }
      repeatSummary = { passedFirst, retries }
      if (noResults > 0) red(`${noResults} test(s) in the report carry no per-attempt results: the report cannot show that there was no retry`)
      if (allTests.length !== repeat) red(`${allTests.length} test(s) are in the report, the repeat was ${repeat}`)
      if (retries > 0) red(`${retries} retry attempt(s) are in the report: a retry is a failure in the repeat mode (every execution must pass at its first attempt)`)
      if (passedFirst !== repeat) red(`${passedFirst} of ${repeat} executions passed at the first attempt`)
    }
  }
}

if (repeat !== undefined) console.log(`E2E-REPEAT: ${repeatSummary ? repeatSummary.passedFirst : 0} of ${repeat} executions passed (retries ${repeatSummary ? repeatSummary.retries : 'unknown'})`)
for (const p of problems) console.log(`check-report: RED - ${p}`)
if (problems.length > 0) {
  console.log('check-report: RED')
  process.exit(1)
}
console.log('check-report: OK')
