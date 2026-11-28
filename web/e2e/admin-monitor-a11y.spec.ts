// ACCESSIBILITY, THE KEYBOARD, PICTURES AND THE CLEAN TEXT of the admin console's MONITORING, AUDIT LOG and IMPERSONATION screens (Phase 7, chunk C13, specs part 3; decision 18 of Docs/phase-7-spec.md).
//
//   1 and 2  axe (WCAG 2 A and AA, contrast included) has no violation on: the jobs table, a job's page, a job's page with its content sections open (the recipients and the template, then one message in its
//            dialog), the audit log, and the banner of a view as a user on a user's own page; in the LIGHT theme, then in the DARK one (switched by the theme button). Each screen is also read for what a person
//            reads on it: none of the operator's deny-list of internal words (the SHORTER one of web/src/copy/copy.test.ts: an operator may say "module" and "engine"; a user's page, which the banner
//            sits on during a view, is judged by the user app's whole list), no raw JSON, no error line, no stack, no secret-looking text, and every control has a name. A picture is taken of each.
//   3        the jobs table by KEYBOARD alone: the filter is typed and sent with Enter, Tab walks the filter, the table's scroll region and the row's link in that order, each with a visible ring, and Enter opens the job
//   4        the dialogs that ACT (Resume, Cancel job, View as this user) by keyboard: Enter opens, the focus goes to the reason field, Tab and Shift+Tab stay inside, Escape closes and the focus is back on the
//            button that opened it, and nothing was sent
//   5 and 6  the CONTROLS: the clean-text check can fail (each kind of raw text, and a word of the deny-list, is reported by name; an operator's word is not)
//
// A screen that fails does not stop the tour: every failure is reported at the end, by screen. The sandboxed frame of a user's own HTML is left out of axe (its content is the user's, not the app's); the page never
// is. ONE SERIAL SPEC, ONE WINDOW (one TOTP code). NOTHING HERE PRINTS A TOKEN, A SECRET OR AN ADDRESS: failures name screens, rules and counts.
import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { adminToken } from './support/admin.ts'
import {
  adminDenyWords,
  attachPageOnFailure,
  chooseTheme,
  enterAdmin,
  expectAdminTextClean,
  impersonationBanner,
  openAdminPath,
  openApi,
  openWindow,
  rawTextProblems,
  reasonField,
  startViewFromJob,
  themeOf,
  watchRequests,
  type OpenWindow,
} from './support/admin-monitor-ui.ts'
import { expectNoA11yViolations } from './support/axe.ts'
import { expectNoInternalWords, readablePage } from './support/copy.ts'
import { expectEveryControlNamed, focusStop, hasVisibleRing } from './support/cross-a11y.ts'
import { createSendDraft, endJob, startJob, waitForStatus } from './support/cross-api.ts'
import { runId, tabTo } from './support/cross-ui.ts'
import { recipients } from './support/data.ts'
import { h1 } from './support/flows-ui.ts'
import { shot } from './support/shots.ts'
import { sinkMode } from './support/sink.ts'
import { bearer, ready, user, type Session } from './support/users.ts'

const RUN = runId()
const FRAMES = ['[data-testid=preview-frame]']
type Theme = 'light' | 'dark'

interface Setup {
  api: APIRequestContext
  owner: Session
  ownerEmail: string
  jobId: string
  addresses: string[]
  win: OpenWindow
}

let setup: Setup | undefined
let cleanup: { api?: APIRequestContext; owner?: Session; job?: string } = {}

function S(): Setup {
  if (setup === undefined) throw new Error('the setup of the spec did not complete')
  return setup
}

const jobPath = (id: string): string => `/admin/jobs/${id}`

test.describe.configure({ mode: 'serial', timeout: 240_000 })

test.beforeAll(async ({ browser, playwright }) => {
  test.setTimeout(360_000)
  const api = await openApi(playwright)
  cleanup.api = api
  const owner = await ready(api, 'b')
  cleanup.owner = owner
  const addresses = recipients(`a11y-${RUN}`, 6)
  // a send job of user b at module 2 that is PAUSED: a job whose page offers Resume and Cancel job, with a list and a template to open
  await sinkMode(api, { data_delay_ms: 2500, delay_recipients: addresses })
  const started = await startJob(api, owner, await createSendDraft(api, owner, { module: 'm2', addresses, subject: `Accessibility ${RUN} {{first_name|there}}`, html: '<p>Hello {{first_name|there}}</p>', text: 'Hello {{first_name|there}}' }))
  cleanup.job = started.id
  await waitForStatus(api, owner, started.id, ['running'], 120_000)
  const paused = await api.post(`/v1/jobs/${started.id}/pause`, { headers: bearer(owner) })
  expect(paused.status(), 'the owner pauses the job').toBe(200)
  await waitForStatus(api, owner, started.id, ['paused'], 60_000)

  await adminToken(api, 'a')
  const win = await openWindow(browser)
  await enterAdmin(win.page, api, 'a', '/admin/jobs')
  await expect(h1(win.page, t('admin.monitor.jobs.title'))).toBeVisible()
  setup = { api, owner, ownerEmail: user('b').email, jobId: started.id, addresses, win }
})

test.afterAll(async () => {
  try {
    if (cleanup.api !== undefined) {
      await sinkMode(cleanup.api, {}).catch(() => undefined)
      if (cleanup.owner !== undefined && cleanup.job !== undefined) await endJob(cleanup.api, cleanup.owner, cleanup.job)
    }
  } finally {
    await setup?.win.context.close().catch(() => undefined)
    await cleanup.api?.dispose().catch(() => undefined)
  }
})

test.afterEach(async ({}, testInfo) => {
  await attachPageOnFailure(setup?.win.page, testInfo)
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the tour
// ---------------------------------------------------------------------------------------------------------------------------------------------------

interface Judge {
  /** a sandboxed frame is on the page: axe leaves it out */
  frames?: boolean
  /** every visible input, select and text area is named (counted by role: not for a page with a combobox that is an input) */
  names?: boolean
  /** a screen of the USER app (the banner sits on it): judged by the user app's whole deny-list */
  user?: boolean
  /** the places the screen shows a user's own content (a message): left out of the clean-text check, which stays strict everywhere else */
  except?: Locator[]
}

/** One screen: a picture, axe, the clean text, the names of its controls. A failure is recorded and the tour goes on. */
async function audit(page: Page, failures: string[], theme: Theme, label: string, picture: string, judge: Judge = {}): Promise<void> {
  const name = theme === 'dark' ? `${picture}-dark` : picture
  await test.step(`${label} (${theme})`, async () => {
    try {
      await expect(page.getByRole('status').filter({ hasText: t('common.loading') })).toHaveCount(0)
      expect(await themeOf(page), `the page is in the ${theme} theme`).toBe(theme)
      await shot(page, name)
      await expectNoA11yViolations(page, judge.frames === true ? { exclude: FRAMES } : {})
      if (judge.user === true) {
        await expectNoInternalWords(page)
        expect(rawTextProblems(await readablePage(page)), 'raw text (JSON, a stack, a secret) reaches the page').toEqual([])
      } else {
        await expectAdminTextClean(page, label, judge.except === undefined ? {} : { except: judge.except })
      }
      if (judge.names === true) await expectEveryControlNamed(page)
    } catch (e) {
      failures.push(`${name}: ${e instanceof Error ? e.message : 'failed'}`)
    }
  })
}

async function tour(page: Page, s: Setup, theme: Theme): Promise<void> {
  const failures: string[] = []
  await chooseTheme(page, theme)

  // 1. the jobs table, filtered to the owner's jobs so that the job's row is on the page
  await openAdminPath(page, 'a', `/admin/jobs?q=${encodeURIComponent(s.ownerEmail)}`, h1(page, t('admin.monitor.jobs.title')))
  await expect(page.getByTestId(`admin-job-row-${s.jobId}`)).toBeVisible()
  await audit(page, failures, theme, 'the jobs table', 'admin-jobs', { names: true })

  // 2. a job's page
  await openAdminPath(page, 'a', jobPath(s.jobId), h1(page, t('admin.monitor.job.title')))
  await expect(page.getByTestId(`admin-job-status-${s.jobId}`)).toBeVisible()
  await audit(page, failures, theme, 'a job page', 'admin-job-detail', { names: true })

  // 3. the same page with the recipients and the template open, then one message in its dialog
  await page.getByRole('button', { name: t('admin.monitor.items.show'), exact: true }).click()
  const table = page.getByRole('table', { name: t('admin.monitor.items.caption') })
  await expect(table).toBeVisible()
  await expect(table.getByRole('row')).toHaveCount(s.addresses.length + 1)
  await page.getByRole('button', { name: t('admin.monitor.template.show'), exact: true }).click()
  await expect(page.getByTestId('preview-frame')).toBeVisible()
  // the subject and the text part of a message are the USER'S words (and a rendered message holds the recipient's own unsubscribe link, a long token): they are not the screen's text
  const messageBody = (scope: Page | Locator): Locator => scope.getByRole('heading', { name: t('admin.monitor.message.subject'), exact: true }).locator('xpath=../..')
  await audit(page, failures, theme, 'a job page with its content open', 'admin-job-content', { frames: true, names: true, except: [messageBody(page)] })

  await table.getByRole('row').nth(1).getByRole('button', { name: /^Show message for line \d+$/ }).click()
  const dialog = page.getByRole('dialog', { name: /^Message for line \d+$/ })
  await expect(dialog.getByTestId('preview-frame')).toBeVisible()
  await audit(page, failures, theme, 'one message in its dialog', 'admin-job-message', { frames: true, except: [messageBody(dialog)] })
  await dialog.getByRole('button', { name: t('common.dialog.close'), exact: true }).click()
  await expect(dialog).toBeHidden()

  // 4. the audit log
  await openAdminPath(page, 'a', '/admin/audit', h1(page, t('admin.audit.title')))
  await expect(page.getByTestId(/^admin-audit-row-/).first()).toBeVisible()
  await audit(page, failures, theme, 'the audit log', 'admin-audit')

  // 5. the banner of a view as a user, on the user's own page (the window is the stack's 2 minutes: the view is ended at once)
  await startViewFromJob(page, 'a', s.jobId, s.ownerEmail, `e2e accessibility ${RUN}`)
  await expect(impersonationBanner(page)).toContainText(t('admin.impersonation.banner.viewing', { email: s.ownerEmail }))
  await expect(impersonationBanner(page)).toContainText(t('admin.impersonation.banner.readOnly'))
  await audit(page, failures, theme, 'the banner of a view as a user, on a user page', 'admin-impersonation-banner', { user: true, names: true })
  await impersonationBanner(page).getByRole('button', { name: t('admin.impersonation.banner.end'), exact: true }).click()
  await expect(impersonationBanner(page)).toHaveCount(0)

  expect(failures.length, `${failures.length} screen(s) of the ${theme} theme fail:\n${failures.join('\n')}`).toBe(0)
}

test('1  light theme: no axe violation, clean text and named controls on the jobs table, a job page, its content, the audit log and the banner of a view; a picture of each', async () => {
  const s = S()
  await tour(s.win.page, s, 'light')
})

test('2  dark theme (switched by the theme button): the same screens, the same checks', async () => {
  const s = S()
  await tour(s.win.page, s, 'dark')
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the keyboard
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test('3  the jobs table by keyboard: the filter is typed and sent with Enter; Tab walks the filter, the table\'s scroll region and the row\'s link in order, each with a visible ring; Enter opens the job', async () => {
  const { win, ownerEmail, jobId } = S()
  const page = win.page
  await chooseTheme(page, 'light')
  await openAdminPath(page, 'a', '/admin/jobs', h1(page, t('admin.monitor.jobs.title')))
  const form = page.getByRole('search', { name: t('admin.monitor.jobs.filters') })
  const heading = h1(page, t('admin.monitor.jobs.title'))
  const userField = form.getByLabel(t('admin.monitor.jobs.filter.user'), { exact: true })
  const ring = async (what: string): Promise<void> => expect(hasVisibleRing(await focusStop(page)), `${what} has a visible focus ring`).toBe(true)

  await test.step('from the heading, the first Tab is the address field; typing it and pressing Enter sends the filter', async () => {
    await heading.click()
    await page.keyboard.press('Tab')
    await expect(userField).toBeFocused()
    await ring('the address field')
    await page.keyboard.type(ownerEmail)
    await page.keyboard.press('Enter')
    await expect(page).toHaveURL((url) => url.searchParams.get('q') === ownerEmail)
    await expect(page.getByTestId(`admin-job-row-${jobId}`), 'the owner\'s job is in the filtered table').toBeVisible()
    await expect(page.getByRole('table', { name: t('admin.monitor.jobs.caption') })).not.toHaveAttribute('aria-busy', 'true')
  })

  await test.step('Tab walks the filter in its order, then the table, then the first row\'s link', async () => {
    await heading.click() // the form was made again by the filter: start from the heading once more
    const stops: Array<[string, () => ReturnType<typeof page.getByRole>]> = [
      ['the address field', () => userField],
      ['the module filter', () => form.getByLabel(t('admin.monitor.jobs.filter.module'), { exact: true })],
      ['the status filter', () => form.getByLabel(t('admin.monitor.jobs.filter.status'), { exact: true })],
      ['Apply filters', () => form.getByRole('button', { name: t('admin.monitor.jobs.filter.apply'), exact: true })],
      ['Clear filters', () => form.getByRole('button', { name: t('admin.monitor.jobs.filter.clear'), exact: true })],
      ['the table\'s scroll region', () => page.getByRole('region', { name: t('admin.monitor.jobs.caption') })],
      ['the first row\'s link', () => page.getByTestId(`admin-job-row-${jobId}`).getByRole('link', { name: t('admin.monitor.jobs.open', { id: jobId.slice(0, 8) }), exact: true })],
    ]
    for (const [what, find] of stops) {
      await page.keyboard.press('Tab')
      await expect(find(), `${what} is the next stop of the Tab key`).toBeFocused()
      await ring(what)
    }
  })

  await test.step('Enter on the link opens the job', async () => {
    await page.keyboard.press('Enter')
    await expect(h1(page, t('admin.monitor.job.title'))).toBeVisible()
    await expect(page.getByTestId(`admin-job-status-${jobId}`)).toBeVisible()
  })
})

test('4  the dialogs that act, by keyboard: Enter opens, the focus is in the reason field, Tab and Shift+Tab stay inside, Escape closes and the button has the focus back; nothing is sent', async () => {
  const { win, ownerEmail, jobId } = S()
  const page = win.page
  await chooseTheme(page, 'light')
  await openAdminPath(page, 'a', jobPath(jobId), h1(page, t('admin.monitor.job.title')))
  await expect(page.getByTestId(`admin-job-status-${jobId}`)).toBeVisible()
  const net = watchRequests(page)

  const cases = [
    { name: 'Resume', opener: page.getByRole('button', { name: t('admin.monitor.act.resume.open'), exact: true }), title: t('admin.monitor.act.resume.title') },
    { name: 'Cancel job', opener: page.getByRole('button', { name: t('admin.monitor.act.cancel.open'), exact: true }), title: t('admin.monitor.act.cancel.title') },
    {
      name: 'View as this user',
      opener: page.getByRole('button', { name: t('admin.impersonation.open.aria', { email: ownerEmail }), exact: true }),
      title: t('admin.impersonation.dialog.title', { email: ownerEmail }),
    },
  ]
  for (const c of cases) {
    await test.step(c.name, async () => {
      await h1(page, t('admin.monitor.job.title')).click() // the Tab walk starts from the heading, whichever button the last case ended on
      await tabTo(page, c.opener, 80)
      await expect(c.opener, `${c.name} is reached by the Tab key`).toBeFocused()
      expect(hasVisibleRing(await focusStop(page)), `${c.name} has a visible focus ring`).toBe(true)
      await page.keyboard.press('Enter')
      const dialog = page.getByRole('dialog', { name: c.title })
      await expect(dialog).toBeVisible()
      await expect(dialog).toHaveAttribute('aria-modal', 'true')
      await expect(reasonField(dialog), 'the reason field has the focus').toBeFocused()
      for (let i = 0; i < 6; i++) {
        await page.keyboard.press('Tab')
        await expect(dialog.locator(':focus'), `Tab ${i + 1}: the focus stays in the dialog`).toHaveCount(1)
      }
      for (let i = 0; i < 6; i++) {
        await page.keyboard.press('Shift+Tab')
        await expect(dialog.locator(':focus'), `Shift+Tab ${i + 1}: the focus stays in the dialog`).toHaveCount(1)
      }
      if (c.name === 'Resume') await shot(page, 'admin-job-act-dialog')
      await page.keyboard.press('Escape')
      await expect(dialog).toBeHidden()
      await expect(c.opener, 'the focus is back on the button that opened the dialog').toBeFocused()
    })
  }
  expect(net.count('POST', /^\/v1\/admin\/(jobs\/[^/]+\/(pause|resume|cancel)|impersonations)$/), 'no dialog sent anything').toBe(0)
  await expect(page.getByTestId(`admin-job-status-${jobId}`), 'the job is as it was').toHaveText(t('common.jobStatus.paused'))
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the controls: the clean-text check can fail
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('the checks of this file can fail', () => {
  const PAGE = (body: string): string => `<!doctype html><html lang="en"><head><title>Control</title></head><body><main><h1>Control</h1>${body}</main></body></html>`

  test('5  CONTROL: each kind of raw text is reported by name, and plain words are not', async () => {
    const cases: Array<[string, string, RegExp]> = [
      ['raw JSON', 'The answer was {"error":"x"} and nothing else', /raw JSON/],
      ['an Error: line', 'TypeError: x is not a function', /Error: line/],
      ['a stack frame', 'at render (http://app.test/assets/index.js:10:20)', /stack frame/],
      ['an object printed as a string', 'The user is [object Object]', /object printed/],
      ['an unfilled value', 'Credits: undefined', /unfilled value/],
      ['a token shaped like a JWT', ['eyJ' + 'hbGciOiJIUzI1NiJ9', 'eyJ' + 'zdWIiOiIxMjM0NTY3ODkwIn0', 'abcdefghijklmnop'].join('.'), /JWT/], // built here, never written whole: the stage refuses a source that holds a JWT-shaped string
      ['a long unbroken secret-looking string', 'key ' + 'A1b2C3d4'.repeat(6), /secret-looking/],
    ]
    for (const [kind, text, named] of cases) expect(rawTextProblems(text).join(' | '), `the check reports ${kind}, by its name`).toMatch(named)
    expect(rawTextProblems('Jobs of all users. Module 2 (sending from our servers): 12 of 40 lines, updated at 10:30:15. Viewing the app as a user, read-only, 2 minutes left.'), 'plain words, a time and a count are not').toEqual([])
    expect(rawTextProblems('A job id 3f2b9c1e-8a4d-4c6e-9b1f-2d7e5a0c4b88 and a target m2/3f2b9c1e-8a4d-4c6e-9b1f-2d7e5a0c4b88 are not secrets'), 'ids are not secrets').toEqual([])
  })

  test('6  CONTROL: a page with a word of the operator\'s deny-list, or with raw text, fails the page check; a page with the operator\'s own words (module, engine, json) passes', async ({ page }) => {
    const words = adminDenyWords()
    expect(words, 'the admin deny-list holds words').not.toHaveLength(0)
    expect(words, 'an operator may say module, engine and json').not.toContain('module')
    expect(words).not.toContain('engine')
    expect(words).not.toContain('json')
    expect(words, 'and the list still denies the words that are internal for everybody').toContain('payload')

    await page.setContent(PAGE('<p>Module 3 and the engine are fine; the dial takes a JSON value.</p>'))
    await expectAdminTextClean(page, 'a page of operator words')

    await page.setContent(PAGE('<p>The payload of the request was refused.</p>'))
    await expect(expectAdminTextClean(page, 'a page with an internal word')).rejects.toThrow(/deny-list/)

    await page.setContent(PAGE('<p>Details: {"reason":"x"}</p>'))
    await expect(expectAdminTextClean(page, 'a page with raw JSON')).rejects.toThrow(/raw text/)

    await page.setContent(PAGE('<p>Something failed: TypeError: boom</p>'))
    await expect(expectAdminTextClean(page, 'a page with an error line')).rejects.toThrow(/raw text/)

    await page.setContent(PAGE('<p>The word <i>cursor</i> is in a frame</p><iframe srcdoc="<p>payload {&quot;x&quot;:1}</p>"></iframe>'))
    await expect(expectAdminTextClean(page, 'a page whose frame holds the words')).rejects.toThrow(/deny-list/) // the page's own `cursor` is read; the frame's content is not

    // the content region of a message is the user's: a long token (an unsubscribe link) and the words of an ordinary sentence in it are not the screen's text; raw text OUTSIDE it still is
    const token = 'https://app.test/u/' + 'A1b2C3d4'.repeat(6)
    const content = (): Locator => page.locator('#content')
    await page.setContent(PAGE(`<div id="content"><p>Hello, unsubscribe here: ${token}. The payload is at 10:30.</p></div><p>Plain words of the app.</p>`))
    await expectAdminTextClean(page, 'a page whose content region holds a long link', { except: [content()] })
    await expect(expectAdminTextClean(page, 'the same page with no region left out'), 'CONTROL: without the exemption the long link is reported').rejects.toThrow(/raw text|deny-list/)
    await page.setContent(PAGE(`<div id="content"><p>Hello ${token}</p></div><p>Details: {"reason":"x"}</p>`))
    await expect(expectAdminTextClean(page, 'a page with raw JSON outside the content region', { except: [content()] })).rejects.toThrow(/raw text/)
    await page.setContent(PAGE(`<div id="content"><p>Hello</p></div><p>The payload of the request was refused.</p>`))
    await expect(expectAdminTextClean(page, 'a page with an internal word outside the content region', { except: [content()] })).rejects.toThrow(/deny-list/)
  })
})
