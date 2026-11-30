// A10, "pause, resume and cancel": user a, the job page, and the sink slowed down so that a job lasts long enough to be paused (the sink holds each message to the spec's own recipients for a few seconds
// and the sender works one lane at a time).
//
//   1  module 2, by KEYBOARD: Pause (status "Paused", nothing new reaches the sink for as long as it is paused), Resume ("Running" again, messages flow), Cancel through its confirmation (the dialog traps
//      the keyboard and Escape gives the focus back); the job ends "Cancelled", the sink holds exactly the messages of the results that say "Sent", the unsent results are free, and the balance of the dashboard
//      says the unsent credits came back
//   2  module 3, by mouse: the same three moves; a module 3 job holds no credits, so its proof is the sink and the results
//   3  module 1: a verification job shows NO Pause (module 1 cannot pause a running job) and says so, and it can be cancelled. ONE DETERMINISTIC FLOW, NO LADDER AND NO RACE (Phase 8, chunk A1b; the test
//      used to climb a ladder of list sizes because module 1 might finish a short list before the click arrived, and it failed in three of six runs of Phase 7): the list is long, 100,000 lines (VERIFY_ROWS; support/big-list.ts
//      makes lists up to the 100,000 the job API takes), which module 1 cannot finish before the click (it settles on the order of a hundred rows a second in this stack; stage J8 of the platform's `jobs` scope cancels
//      a 100,000-row list and sees it `cancelled` in about 44 s). The click waits for a PRECONDITION that is read, not hoped for: the platform's own API shows module 1 has settled rows and the job is still `running`.
//      A job that has ended by then is a FAILURE that says the precondition broke. After the click the job must reach `cancelled` within 120 s (the dial PLATFORM_CANCEL_TARGET_SECONDS is 60 s), and then every row
//      has exactly one result, settled plus cancelled are the rows module 1 was given, the cancelled rows are free, the charged rows are rows module 1 settled, the reserve is back and the balance fell by exactly
//      what was charged. CREDITS: a 100,000-row list reserves up to two credits a row, so the test tops user a's module 1 balance up by 150,000 (more than a repeat needs) before every execution, through the real admin grant route
//      (the ledger and the audit log stay honest); a repeat of the test (dispatch input e2e_repeat) needs the reserve again each time.
//
// Everything the sink is told is for this spec's recipients (`recipients`, unique to the run) and is put back to the default at the end: the sink is shared by the whole run and is never reset.
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { adminToken } from './support/admin.ts'
import { bigVerifyList, creditsCharged, tallyResults } from './support/big-list.ts'
import {
  allResults,
  createSendDraft,
  createVerifyDraft,
  endJob,
  getBalances,
  grantCredits,
  startJob,
  waitForModuleResults,
  waitForStatus,
  type SendModule,
} from './support/cross-api.ts'
import { countFor, recipientsReached, settledCount } from './support/cross-sink.ts'
import { checkScreen, escapeRe, expectJobStatus, openJobFromTable, openScreen, readCredits, runId, signIn, tabTo } from './support/cross-ui.ts'
import { recipients } from './support/data.ts'
import { addReadyAccount, removeAccountsStartingWith } from './support/m3-accounts.ts'
import { shot } from './support/shots.ts'
import { sinkMode } from './support/sink.ts'
import { ready, user, type Session } from './support/users.ts'

const RUN = runId()

/** The price of one charged answer of module 1 (internal/charge, the seeded prices: m1_own and m1_cache are 1; the vendor's is the reserve rate, read from the preview). */
const OWN_PRICE = 1

/**
 * The credits added for user a at module 1 before every execution of the verification test. The stage grants a funded user 400,000 (tests/harness/e2e/stage.sh E2E_CREDITS), and the list of the test, the longest
 * the job API takes, RESERVES up to two credits for every row that reaches module 1 (about 200,000: the vendor's rate is the reserve rate of a user who has not opted out). The reserve comes back when the job ends
 * and only what module 1 settled is charged (at most a few thousand credits), but a repeat of the test starts from what the earlier executions and the earlier specs left, so each execution adds its own, through the
 * admin grant route (a `grant` row of the ledger naming the administrator and a `credits.grant` audit row), and asserts that the balance rose by exactly this much.
 */
const TOP_UP = 150_000

/** How many rows module 1 must have settled, and the platform recorded, before the cancel is clicked: a few, so that the books have something to hold (four in five of the list's addresses are charged). */
const SETTLED_BEFORE_CANCEL = 20

/**
 * The size of the list. 100,000 lines, the largest the job API takes: far longer than the click, so that module 1 cannot have settled the whole list between the precondition and the click (a 30,000-row
 * list was finished by module 1 before the click in a full run: the cancel then answered `already_complete` and no row was cancelled). A cancel of a list this size ends in time since Phase 8 fixed
 * its three causes: module 1 sweeps the unclaimed rows in chunks (ADR-0025), the platform's job store no longer depends on table statistics (its last phase took 40 s on 30,000 rows when the planner
 * had stale statistics: tests/harness/jobs_plan_stats_test.go) and the engine runs several steps at once, with a lane of its own for a cancel; stage J8 of the jobs scope and the load scope measure the
 * same cancel at 36 to 44 s. The first repeat at this size (run 46257139592, before those fixes) had four executions of ten still cancelling at 120 s.
 */
const VERIFY_ROWS = 100_000

/** The time a cancel of the list may take from the click: the dial PLATFORM_CANCEL_TARGET_SECONDS is 60 s; stage J8 measured about 44 s on a loaded stack, and a loaded browser stack is given twice the target. */
const CANCEL_WITHIN_MS = 120_000

const controls = (page: Page) => ({
  group: page.getByRole('group', { name: t('jobs.controls.label') }),
  pause: page.getByRole('button', { name: t('jobs.control.pause'), exact: true }),
  resume: page.getByRole('button', { name: t('jobs.control.resume'), exact: true }),
  // NOTE: while the cancel question is open the dialog's own confirm button has the same name: use this only when no dialog is open
  cancel: page.getByRole('button', { name: t('jobs.control.cancel'), exact: true }),
})

/** Press a control: with the keyboard (Tab until it has the focus, then the key) or with the mouse. */
async function press(page: Page, target: Locator, keyboard: boolean, key: 'Enter' | 'Space' = 'Enter'): Promise<void> {
  if (!keyboard) {
    await target.click()
    return
  }
  await tabTo(page, target)
  await page.keyboard.press(key)
}

const toast = (page: Page, text: string): Locator => page.getByRole('region', { name: t('common.toast.region') }).getByText(text, { exact: true })

interface Exercise {
  id: string
  addresses: string[]
  module: SendModule
  keyboard: boolean
}

/** Pause, resume and cancel of a send job that is running, with everything the screen and the sink must say at each point. Returns what the results say at the end. */
async function exercisePauseResumeCancel(page: Page, request: APIRequestContext, session: Session, x: Exercise) {
  const c = controls(page)
  const shots = `ctl-${x.module}`

  await test.step('the job runs: Pause and Cancel are offered, Resume is not', async () => {
    await expectJobStatus(page, x.id, 'running', 120_000)
    await expect(c.pause).toBeVisible()
    await expect(c.cancel).toBeVisible()
    await expect(c.resume).toHaveCount(0)
    await checkScreen(page, `${shots}-job-running`)
  })

  let pausedCount = 0
  await test.step('Pause: the job reads "Paused", offers Resume and Cancel, and nothing new reaches the sink', async () => {
    await press(page, c.pause, x.keyboard)
    await expect(toast(page, t('jobs.toast.paused'))).toBeVisible()
    await expectJobStatus(page, x.id, 'paused', 15_000)
    await expect(c.pause).toHaveCount(0)
    await expect(c.resume).toBeVisible()
    await expect(c.cancel).toBeVisible()
    await expect(page.getByText(t('jobs.controls.pausedLimit'), { exact: true })).toBeVisible()
    await checkScreen(page, `${shots}-job-paused`)
    // what was in flight finishes (the sink holds a message for seconds); then NOTHING moves while the job is paused
    pausedCount = await settledCount(request, x.addresses, 7000)
    expect(pausedCount, 'the sink is quiet for 7 seconds while the job is paused, and the list is not all sent yet').toBeLessThan(x.addresses.length)
  })

  await test.step('Resume: the job reads "Running" again and messages flow again', async () => {
    await press(page, c.resume, x.keyboard, 'Space')
    await expect(toast(page, t('jobs.toast.resumedRunning'))).toBeVisible()
    await expectJobStatus(page, x.id, 'running', 15_000)
    await expect(c.pause).toBeVisible()
    await expect(c.resume).toHaveCount(0)
    await expect.poll(() => countFor(request, x.addresses), { message: 'a message reaches the sink after the resume', timeout: 60_000 }).toBeGreaterThan(pausedCount)
  })

  await test.step('Cancel asks first, in words, and traps the keyboard in the question', async () => {
    const dialog = page.getByRole('alertdialog', { name: t('jobs.cancel.title') })
    await press(page, c.cancel, x.keyboard)
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText(t(`jobs.cancel.started.${x.module}`), { exact: true })).toBeVisible()
    await expect(dialog.getByText(t('jobs.cancel.stopping'), { exact: true })).toBeVisible()
    await shot(page, `${shots}-cancel-question`)
    const keep = dialog.getByRole('button', { name: t('jobs.cancel.keep'), exact: true })
    const confirm = dialog.getByRole('button', { name: t('jobs.cancel.confirm'), exact: true })

    if (x.keyboard) {
      // the safe button has the focus (Enter never cancels by accident), Tab stays inside the question, Escape closes it and the focus goes back to the control that opened it
      await expect(keep).toBeFocused()
      for (let i = 0; i < 6; i++) {
        await page.keyboard.press('Tab')
        await expect(dialog.locator(':focus')).toHaveCount(1)
      }
      await page.keyboard.press('Escape')
      await expect(dialog).toBeHidden()
      await expect(c.cancel).toBeFocused()
      await expectJobStatus(page, x.id, 'running', 5_000) // Escape cancelled nothing
      await page.keyboard.press('Enter')
      await expect(dialog).toBeVisible()
      await tabTo(page, confirm)
      await page.keyboard.press('Enter')
    } else {
      await confirm.click()
    }
    await expect(page.getByRole('region', { name: t('common.toast.region') }).getByText(new RegExp(`^(${escapeRe(t('jobs.toast.cancelling'))}|${escapeRe(t('jobs.toast.cancelled'))})$`))).toBeVisible()
  })

  await test.step('the job ends "Cancelled" and offers no control', async () => {
    await expectJobStatus(page, x.id, 'cancelled', 120_000)
    await expect(c.group).toHaveCount(0)
    await expect(page.getByText(t('jobs.now.cancelled'), { exact: true })).toBeVisible()
  })

  const results = await allResults(request, session, x.id)
  const sent = results.filter((r) => r.state === 'sent')
  const cancelled = results.filter((r) => r.state === 'cancelled')

  await test.step('the results: what was sent is "Sent", what was not is "Cancelled" and free', async () => {
    expect(sent.length + cancelled.length, `every row ends sent or cancelled (${results.length} results: ${sent.length} sent, ${cancelled.length} cancelled)`).toBe(x.addresses.length)
    expect(cancelled.length, 'the cancel came before the end of the list').toBeGreaterThan(0)
    expect(sent.length, 'something was sent before the cancel').toBeGreaterThan(0)
    expect(cancelled.every((r) => r.decision === 'free'), 'an unsent row is free').toBe(true)
    await expect(page.getByTestId(/^results-row-/)).toHaveCount(x.addresses.length)
    const table = page.getByRole('table', { name: t('jobs.results.caption') })
    await expect(table).toContainText(t('common.resultState.sent'))
    await expect(table).toContainText(t('common.resultState.cancelled'))
    await checkScreen(page, `${shots}-job-cancelled`)
  })

  await test.step('the sink holds exactly the messages of the rows that say "Sent", and nothing more comes', async () => {
    await settledCount(request, x.addresses, 6000)
    const reached = await recipientsReached(request, x.addresses)
    expect(reached.size, 'the recipients the sink holds a message for, against the rows that say Sent').toBe(sent.length)
    expect(sent.every((r) => reached.has(r.email.toLowerCase())), 'every row that says Sent has a message at the sink').toBe(true)
    expect(cancelled.some((r) => reached.has(r.email.toLowerCase())), 'a row that says Cancelled has a message at the sink').toBe(false)
    expect(await countFor(request, x.addresses), 'one message for each row that says Sent').toBe(sent.length)
  })

  return { sent, cancelled }
}

test.describe('pause, resume and cancel', () => {
  test('module 2, by keyboard: pause, resume, cancel; the sink holds what was sent and the unsent credits come back', async ({ page, request }) => {
    test.setTimeout(360_000)
    const session = await ready(request, 'a')
    const addresses = recipients(`ctl2-${RUN}`, 16) // 16 x 2.5 s of sending: a slow runner (axe, the keyboard) is still in the middle of the list when the cancel lands
    let jobId: string | undefined
    try {
      await sinkMode(request, { data_delay_ms: 2500, delay_recipients: addresses })
      await signIn(page, request, 'a')
      const before = await readCredits(page, 'm2')

      const started = await startJob(request, session, await createSendDraft(request, session, { module: 'm2', addresses }))
      jobId = started.id
      const unitCost = started.preview.unit_cost
      expect(started.confirm.reserved, 'the confirm holds one unit for each message').toBe(addresses.length * unitCost)
      const held = await getBalances(request, session)
      expect(held.modules.m2.reserved - before.reserved, 'the reserve is held while the job runs').toBe(started.confirm.reserved)

      await openJobFromTable(page, jobId)
      const { sent } = await exercisePauseResumeCancel(page, request, session, { id: jobId, addresses, module: 'm2', keyboard: true })

      await test.step('the dashboard says the unsent credits came back: only what was sent is charged', async () => {
        await expect.poll(async () => (await getBalances(request, session)).modules.m2.reserved, { message: 'the reserve is released when the job ends', timeout: 60_000 }).toBe(before.reserved)
        await openScreen(page, 'dashboard')
        const after = await readCredits(page, 'm2')
        expect(after.reserved, 'nothing is set aside any more').toBe(before.reserved)
        expect(before.available - after.available, 'the balance fell by the credits of the messages that were sent, and by nothing else').toBe(sent.length * unitCost)
        await checkScreen(page, 'ctl-m2-dashboard-after')
      })
    } finally {
      await sinkMode(request, {})
      if (jobId !== undefined) await endJob(request, session, jobId)
    }
  })

  test('module 3, by mouse: pause, resume, cancel; the sink holds only what was sent', async ({ page, request }) => {
    test.setTimeout(360_000)
    const session = await ready(request, 'a')
    const addresses = recipients(`ctl3-${RUN}`, 12) // 12 x (2 s and up to 1 s between two sends): the same reason
    const tag = `ctl3-${RUN}`
    let jobId: string | undefined
    try {
      await addReadyAccount(request, session, tag)
      await sinkMode(request, { data_delay_ms: 2000, delay_recipients: addresses })
      await signIn(page, request, 'a')

      const started = await startJob(request, session, await createSendDraft(request, session, { module: 'm3', addresses }))
      jobId = started.id
      expect(started.confirm.reserved, 'a module 3 job holds no credits').toBe(0)

      await openJobFromTable(page, jobId)
      await exercisePauseResumeCancel(page, request, session, { id: jobId, addresses, module: 'm3', keyboard: false })
    } finally {
      await sinkMode(request, {})
      if (jobId !== undefined) await endJob(request, session, jobId)
      await removeAccountsStartingWith(request, session, `${tag}@`)
    }
  })

  test('a verification job has no Pause (module 1 cannot pause a running job), says so, and can be cancelled', async ({ page, request }) => {
    test.setTimeout(900_000)
    const session = await ready(request, 'a')
    const c = controls(page)
    const execution = test.info().repeatEachIndex // 0 on a normal run; 0 to n-1 when the stage repeats this test (e2e_repeat): every execution makes its own list and its own top-up
    let jobId = undefined as string | undefined // set inside a step's callback: the cast keeps the compiler from narrowing it to `undefined` in the finally block

    try {
      // ---- credits: the whole reserve of the list, through the real admin route ----
      const prior = await getBalances(request, session)
      const before = await test.step(`credits: ${TOP_UP} more at module 1 for user a, through the admin grant route`, async () => {
        const token = await adminToken(request, 'b')
        const reason = 'the browser test of the cancel of a 100,000-row verification job holds the whole reserve of its list'
        await grantCredits(request, token, user('a').id, 'm1', TOP_UP, reason, `e2e-ctl-m1-topup-${RUN}-${execution}`)
        const now = await getBalances(request, session)
        expect(now.modules.m1.available - prior.modules.m1.available, 'the balance rose by exactly the top-up (a grant row of the ledger, nothing else moved)').toBe(TOP_UP)
        expect(now.modules.m1.reserved, 'nothing is set aside before the job').toBe(prior.modules.m1.reserved)
        return now
      })

      await signIn(page, request, 'a')

      // ---- the list: the longest the job API takes; created, previewed and confirmed (the engine starts it within a tick) ----
      const list = bigVerifyList(`ctl1-${RUN}-${execution}`, VERIFY_ROWS)
      const started = await test.step(`a list of ${list.rows} lines (${list.malformed} malformed, ${list.duplicates} repeated): create, preview, confirm`, async () => {
        expect(before.modules.m1.available, 'the balance covers the whole reserve (the dearer rate is two credits a row)').toBeGreaterThanOrEqual(list.pending * 2)
        const run = await startJob(request, session, await createVerifyDraft(request, session, list.lines))
        jobId = run.id
        const p = run.preview
        expect(p.rows, 'the preview counts every line').toBe(list.rows)
        expect(p.malformed, 'the preview counts the malformed lines').toBe(list.malformed)
        expect(p.duplicates, 'the preview counts the repeats').toBe(list.duplicates)
        expect(p.units, 'the rows that reach module 1 are the others').toBe(list.pending)
        expect(run.confirm.reserved, 'the confirm holds the price of every row that reaches module 1').toBe(list.pending * p.unit_cost)
        const held = await getBalances(request, session)
        expect(held.modules.m1.reserved - before.modules.m1.reserved, 'the reserve is held while the job runs').toBe(run.confirm.reserved)
        return run
      })
      const id = started.id

      // ---- what the page says while the job runs: no Pause in any state, and the sentence that says why ----
      await test.step('the job page: Running, no Pause, the sentence that says why, Cancel offered', async () => {
        await openJobFromTable(page, id)
        await expectJobStatus(page, id, 'running', 300_000) // the page asks again every 3 seconds; module 1 takes the whole list of 100,000 rows in one request (stage J8 allows the start fifteen minutes and sees it in seconds)
        await expect(c.pause).toHaveCount(0)
        await expect(page.getByText(t('jobs.controls.noPause.m1'), { exact: true })).toBeVisible()
        await expect(c.cancel).toBeVisible()
        await shot(page, 'ctl-m1-job-running')
      })

      // ---- THE PRECONDITION OF A CANCEL IN THE MIDDLE OF A JOB, read from the platform's API and not hoped for: module 1 has settled rows, the platform has recorded them, and the job is still running ----
      const seen = await test.step(`precondition: module 1 has settled at least ${SETTLED_BEFORE_CANCEL} rows and the job is still running`, async () => {
        const at = await waitForModuleResults(request, session, id, SETTLED_BEFORE_CANCEL, 120_000)
        expect(
          at.job.status,
          `THE PRECONDITION BROKE: a list of ${list.rows} rows cannot be finished by module 1 before the cancel is clicked, and the job is ${at.job.status} with ${at.seen} module answer(s) on the first page of its results`,
        ).toBe('running')
        return at.seen
      })

      // ---- Cancel asks first, in words; the click goes right after the precondition (nothing slow in between) ----
      const dialog = page.getByRole('alertdialog', { name: t('jobs.cancel.title') })
      const confirm = dialog.getByRole('button', { name: t('jobs.cancel.confirm'), exact: true })
      await c.cancel.click()
      await expect(dialog).toBeVisible()
      await expect(dialog.getByText(t('jobs.cancel.started.m1'), { exact: true })).toBeVisible()
      await shot(page, 'ctl-m1-cancel-question')
      const clicked = Date.now()
      await confirm.click()
      await expect(page.getByRole('region', { name: t('common.toast.region') }).getByText(new RegExp(`^(${escapeRe(t('jobs.toast.cancelling'))}|${escapeRe(t('jobs.toast.cancelled'))})$`))).toBeVisible()

      // ---- the end: `cancelled` within the target of the dial and its grace, never another end ----
      await test.step(`the job reaches "cancelled" within ${CANCEL_WITHIN_MS / 1000} s of the click`, async () => {
        try {
          await waitForStatus(request, session, id, ['cancelled'], CANCEL_WITHIN_MS)
        } catch (e) {
          throw new Error(
            `the cancel of a ${list.rows}-row verification job did not end "cancelled" within ${CANCEL_WITHIN_MS / 1000} s of the click (the dial PLATFORM_CANCEL_TARGET_SECONDS, default 60, is the target of the platform; stage J8 of the jobs scope measures the same cancel): ${e instanceof Error ? e.message : String(e)}`,
          )
        }
        await expectJobStatus(page, id, 'cancelled', 120_000)
        await expect(c.group).toHaveCount(0)
        await expect(c.pause).toHaveCount(0)
        await expect(page.getByText(t('jobs.now.cancelled'), { exact: true })).toBeVisible()
      })
      const tookSeconds = Math.round((Date.now() - clicked) / 100) / 10

      // ---- the results: one for every row, settled plus cancelled are the rows module 1 was given, cancelled rows are free, charged rows are rows module 1 settled ----
      const results = await allResults(request, session, id)
      const tally = tallyResults(results, list.rows)
      await test.step('the results: one for every row; settled and cancelled add up; the cancelled rows are free', async () => {
        expect(results.length, 'one result for every row of the list').toBe(list.rows)
        expect(tally.distinctOrdinals, 'no row has two results').toBe(list.rows)
        expect(tally.everyRowOnce, 'the results are the rows 1 to N, each exactly once').toBe(true)
        expect(tally.cancelledButCharged, 'a row that is cancelled is also charged').toBe(0)
        expect(tally.cancelled, 'the cancel came in the middle of the job: some rows were cancelled').toBeGreaterThan(0)
        expect(tally.cancelled, 'some rows were cancelled and some were checked').toBeLessThan(list.rows)
        expect(tally.moduleSettled, 'module 1 settled the rows the precondition saw (and more)').toBeGreaterThanOrEqual(seen)
        expect(tally.malformed, 'the malformed lines are the platform\'s own free results').toBe(list.malformed)
        expect(tally.duplicate, 'the repeats are the platform\'s own free results').toBe(list.duplicates)
        expect(tally.other, 'no result is in a state this list cannot produce').toBe(0)
        expect(tally.moduleSettled + tally.cancelled, 'settled plus cancelled are the rows that reached module 1').toBe(list.pending)
        expect(tally.moduleSettled + tally.cancelled + tally.malformed + tally.duplicate, 'and with the platform\'s own results they are every row of the list').toBe(list.rows)
        expect(tally.chargedNotSettled, 'a charged row is a row module 1 settled').toBe(0)
      })

      // ---- the books: the reserve is back, and the balance fell by exactly what the charged rows cost ----
      const charged = creditsCharged(tally, (unit) => (unit === 'm1_vendor' ? started.preview.unit_cost : OWN_PRICE))
      await test.step('the books: the reserve is released, the balance is the grant minus exactly what was charged', async () => {
        await expect.poll(async () => (await getBalances(request, session)).modules.m1.reserved, { message: 'the reserve is released when the job ends', timeout: 120_000 }).toBe(before.modules.m1.reserved)
        const after = await getBalances(request, session)
        expect(before.modules.m1.available - after.modules.m1.available, 'the balance fell by what the charged rows cost, and by nothing else').toBe(charged)
        expect(after.modules.m1.available, 'the balance is what it was before the top-up, plus the top-up, minus what was charged').toBe(prior.modules.m1.available + TOP_UP - charged)
        expect(started.confirm.reserved - charged >= tally.cancelled * started.preview.unit_cost, 'the credits that came back cover every cancelled row').toBe(true)
        await openScreen(page, 'dashboard')
        const shown = await readCredits(page, 'm1')
        expect(shown.reserved, 'the dashboard says nothing is set aside any more').toBe(after.modules.m1.reserved)
        expect(shown.available, 'and says the balance the API says').toBe(after.modules.m1.available)
      })

      await openJobFromTable(page, id)
      await expectJobStatus(page, id, 'cancelled', 30_000)
      await expect(page.getByText(t('jobs.now.cancelled'), { exact: true })).toBeVisible()
      await checkScreen(page, 'ctl-m1-job-cancelled')

      console.log(`[ctl-m1] execution ${execution + 1}: ${list.rows} rows, ${seen} module answer(s) on the first page at the click, cancelled ${tookSeconds} s after the click, ${tally.moduleSettled} settled by module 1, ${tally.cancelled} cancelled, ${charged} credits charged`) // the run's report carries it
    } finally {
      if (jobId !== undefined) await endJob(request, session, jobId)
    }
  })
})
