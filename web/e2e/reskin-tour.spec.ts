// THE RESKIN TOUR (chunk R6 of Docs/reskin-spec.md): every screen a person can reach, user and admin, in BOTH themes. For each screen and each theme the tour
//   1  goes there (the way a person would, with the helpers the other specs use),
//   2  waits for the heading that says the screen has arrived, applies the theme with the theme button (`chooseTheme`, support/modules-ui.ts), waits for the data the screen is for and for the colour transitions
//      to end (`transitionsDone`: an axe run in the middle of the 150 ms fade of a change of theme measures half-faded colours),
//   3  saves a full-page picture, `tour-<theme>-<screen>.png` (support/shots.ts: it lands in the `e2e-artifacts` artifact beside the others), and
//   4  runs axe on it (support/axe.ts: WCAG 2 A and AA, contrast included, ANY violation fails, the same rule set as every a11y spec).
// The list of screens is support/tour.ts (TOUR: a name, how it is reached, what says it is ready, which route it is a picture of), and `COVERAGE` below holds it to the app's route table, so that a route a later
// phase adds cannot be forgotten (the same comparison runs in vitest on every push: support/tour.test.ts, with its paired controls).
//
//   ENTRY    a window with no session: sign in, forgot password, the two set-password screens (a mailed invite link and a mailed recovery link, opened in the browser), and the two screens of the second step of the
//            admin area (the code screen of an administrator who has an authenticator, the enrol screen of one who never does; neither is answered)
//   USER     user a, signed in through the screen: dashboard, jobs, a finished verification's page (the results), a finished send job's page, a paused send job's page, the new verify job screens (empty, a file,
//            the preview), the four steps of the new send job (who sends, the list, the message with its live preview, the preview), SMTP accounts (and the add form), the do-not-email list, settings, and the
//            page an unknown address shows
//   ADMIN    administrator a at the second step's far side: users, one user (balances, credits, ledger, module 3), unit costs, jobs of all users, one job, the audit log, the module operations (health, stuck jobs,
//            accounts of module 2 and of module 3, module 1's nodes, the settings of each of the three modules), the switches, administrators, break-glass
//
// THE LAYOUT, AND WHY. One test per window and theme (six tours and the coverage test), not one per screen: a window is signed in ONCE (an administrator's sign in costs a TOTP code), the paused job that the
// dashboard and the jobs screens need is made once, and a screen that fails does not stop the tour. As in the neighbouring a11y specs, a failing screen is RECORDED and the tour goes on, and the test fails at the
// end with every screen that failed, by picture name, and the rule or the wait that failed it: one run tells the whole story. A screen whose wait failed before its picture is photographed anyway, as
// `tour-<theme>-<screen>-failed.png`. The light and the dark tour are two tests so that a light failure and a dark one are two results; each test starts from a known place, so they are independent (not `serial`:
// the stage refuses a skipped test, and a serial group skips the rest after a failure).
//
// THE DATA is made with the helpers of the other specs and put away at the end: a finished verification and a finished send job of user a (made through the API), a send job of user a that is paused (the sink
// holds each message of its own recipients for 2.5 s, as admin-monitor-a11y.spec.ts does; the mode is put back and the job cancelled in `afterAll`), one suppressed address, and, for the two set-password screens,
// throw-away users invited from the console (`e2e-tour-...@example.test`: "invite a new address from the console and act on that user", README). Nothing is waited for with a fixed time.
//
// WHAT NO TEST OF THIS FILE CAN SAY: whether a screen LOOKS right (the pictures are for a person), and anything at a phone's width. NOTHING HERE PRINTS A TOKEN, A LINK, A CODE OR A PASSWORD: a link is opened
// through `openLink`, whose failure names what it was and never where it pointed.
import { randomBytes } from 'node:crypto'
import { expect, test, type APIRequestContext, type Browser, type Locator, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { adminApi, adminToken, signInAs } from './support/admin.ts'
import { enterAdmin, openAdminPath } from './support/admin-monitor-ui.ts'
import { expectNoA11yViolations, type AxeOptions } from './support/axe.ts'
import { addSuppression, createSendDraft, endJob, finishedVerifyJob, removeSuppression, startJob, waitForStatus } from './support/cross-api.ts'
import { expectJobStatus, openScreen, runId, signIn, walkSendJob } from './support/cross-ui.ts'
import { csvFile, fixturePath, recipients, sendCsv } from './support/data.ts'
import { h1, h2 } from './support/flows-ui.ts'
import { stepHeading } from './support/flows-send.ts'
import { actionLink, mailCount } from './support/mail.ts'
import { acceptInvite, bearer, ready, setPassword, user, type Session } from './support/users.ts'
import {
  bg,
  chooseTheme,
  openApi,
  openPage,
  openSection,
  secondStepShown,
  sectionHeading,
  settledModules,
  themeOf,
  transitionsDone,
  type OpenPage,
  type Section,
} from './support/modules-ui.ts'
import { shot } from './support/shots.ts'
import { sinkMode } from './support/sink.ts'
import { pictureName, screensOf, tourGaps, type Group, type ScreenId, type Theme } from './support/tour.ts'

const RUN = runId()

/** The sandboxed frame of a user's own HTML is the user's content, not the app's: axe leaves it out, the page never. */
const FRAMES: AxeOptions = { exclude: ['[data-testid=preview-frame]'] }

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the stop: one screen in one theme
// ---------------------------------------------------------------------------------------------------------------------------------------------------

interface StopSpec {
  /** puts the browser on the screen (a navigation, a click, a typed value); what it throws is this screen's failure */
  reach: () => Promise<unknown>
  /** the heading or landmark that says the screen has ARRIVED: waited for BEFORE the theme is changed (the app applies a stored theme while it starts, and a click on the theme button would race it) */
  landed: Locator
  /** the data the screen is for is on it (a row, a figure): waited for AFTER the theme is changed */
  settle?: () => Promise<void>
  /** regions axe leaves out */
  axe?: AxeOptions
}

type Stop = (id: ScreenId, spec: StopSpec) => Promise<void>

/** Why a screen failed, for the report: the first part of the message (a failed wait or the list of axe violations), never the page. */
function reasonOf(e: unknown): string {
  const text = (e instanceof Error ? e.message : 'failed').replace(/\u001b\[[0-9;]*m/g, '')
  return text.length > 800 ? `${text.slice(0, 800)} ...` : text
}

/**
 * The stop of a window in one theme. A failure is recorded in `failures` and the tour goes on; `visited` records the screens the tour got to, so that the end of the test can name the ones it never did.
 * The order is the brief's: reach, the screen has arrived, the theme, the data, the transitions, the picture, axe. The picture is taken BEFORE axe, so that a screen that fails axe has its picture.
 */
function stopper(page: Page, theme: Theme, failures: string[], visited: Set<ScreenId>): Stop {
  return async (id, spec) => {
    const name = pictureName(theme, id)
    visited.add(id)
    await test.step(name, async () => {
      let taken = false
      try {
        await spec.reach()
        await expect(spec.landed, `${id}: the screen has arrived`).toBeVisible({ timeout: 20_000 })
        await chooseTheme(page, theme)
        await spec.settle?.()
        await settledModules(page)
        await transitionsDone(page)
        expect(await themeOf(page), `${id}: the page is in the ${theme} theme`).toBe(theme)
        await shot(page, name)
        taken = true
        await expectNoA11yViolations(page, spec.axe)
      } catch (e) {
        failures.push(`${name}: ${reasonOf(e)}`)
        if (!taken) await shot(page, `${name}-failed`).catch(() => undefined)
      }
    })
  }
}

/** A flow of a window: what it throws (a click that found nothing, a wizard that did not move on) is recorded against the flow and the tour goes on to the next one. */
function flowOf(failures: string[]): (what: string, run: () => Promise<void>) => Promise<void> {
  return async (what, run) => {
    try {
      await run()
    } catch (e) {
      failures.push(`${what}: ${reasonOf(e)}`)
    }
  }
}

/** The end of every tour: the screens of the window that were never reached are failures, and so is every failure of the tour. */
function conclude(theme: Theme, group: Group, failures: string[], visited: Set<ScreenId>): void {
  for (const id of screensOf(group)) {
    if (!visited.has(id)) failures.push(`${pictureName(theme, id)}: the tour never got to this screen (a step before it in its window failed)`)
  }
  expect(failures.length, `${failures.length} problem(s) in the ${theme} tour of the ${group} screens:\n${failures.join('\n')}`).toBe(0)
}

/** A click on a control that is there, when it is there (a let-go that must not be a failure of its own when the screen it belongs to was never reached). */
async function clickIfThere(control: Locator): Promise<void> {
  if (await control.isVisible()) await control.click()
}

const here = async (): Promise<void> => undefined

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// ENTRY: no session, the mailed links, the second step
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** A window of its own, closed when the screen is done: a context has one session, and an invite or recovery link works once. */
async function inWindow(browser: Browser, run: (page: Page) => Promise<void>): Promise<void> {
  const own = await openPage(browser)
  try {
    await run(own.page)
  } finally {
    await own.context.close().catch(() => undefined)
  }
}

/** Opens a mailed link in the browser. A failure names what the link was and NEVER the link (it signs a person in; Playwright's own message would hold it). */
async function openLink(page: Page, link: string, what: string): Promise<void> {
  try {
    await page.goto(link)
  } catch {
    throw new Error(`${what} did not open in the browser (the navigation failed)`)
  }
}

/** The administrator invites an address through the console's own route (`user.invite`), and the link of the mail GoTrue sent is returned. A user invited from the console is the sanctioned throw-away (README). */
async function inviteLinkFor(api: APIRequestContext, email: string, why: string): Promise<string> {
  const admin = await adminApi(api, 'a')
  const before = await mailCount(api, email)
  await admin.postJson('/v1/admin/users', { email, reason: `e2e reskin tour: ${why}` }, 201)
  return actionLink(api, email, 'invite', { after: before })
}

let resetUser: Promise<string> | undefined

/** A throw-away user WITH a password (its invite is accepted without a browser): the only kind of person "forgot password" mails a recovery link to. Made once per worker. */
function resetAddress(api: APIRequestContext): Promise<string> {
  resetUser ??= (async () => {
    const email = `e2e-tour-reset-${RUN}@example.test`
    const tokens = await acceptInvite(api, { tag: 'tour-reset', invite_link: await inviteLinkFor(api, email, 'a user whose recovery link opens the reset screen') })
    await setPassword(api, tokens, `Pw-${randomBytes(12).toString('hex')}`)
    return email
  })()
  return resetUser
}

/** "Forgot password" for the address (the platform answers 202 whoever it is), and the link of the recovery mail that came after. */
async function recoveryLinkFor(api: APIRequestContext, email: string): Promise<string> {
  const before = await mailCount(api, email)
  const res = await api.post('/session/forgot', { data: { email } })
  if (res.status() !== 202) throw new Error(`POST /session/forgot answered ${res.status()} (wanted 202)`)
  return actionLink(api, email, 'recovery', { after: before })
}

async function entryTour(browser: Browser, api: APIRequestContext, theme: Theme): Promise<void> {
  const failures: string[] = []
  const visited = new Set<ScreenId>()
  const flow = flowOf(failures)
  const inOwnWindow = (what: string, run: (page: Page, stop: Stop) => Promise<void>): Promise<void> => flow(what, () => inWindow(browser, (page) => run(page, stopper(page, theme, failures, visited))))

  await inOwnWindow('the sign-in window', async (page, stop) => {
    await stop('sign-in', {
      reach: () => page.goto('/sign-in'),
      landed: h1(page, t('auth.signIn.title')),
      settle: () => expect(page.getByRole('button', { name: t('auth.signIn.submit'), exact: true })).toBeVisible(),
    })
    await stop('forgot-password', {
      reach: () => page.goto('/forgot-password'),
      landed: h1(page, t('auth.forgot.title')),
      settle: () => expect(page.getByRole('button', { name: t('auth.forgot.submit'), exact: true })).toBeVisible(),
    })
  })

  await inOwnWindow('the accept-invite window', async (page, stop) => {
    await stop('accept-invite', {
      reach: async () => openLink(page, await inviteLinkFor(api, `e2e-tour-invite-${RUN}-${theme}@example.test`, `an invitation that opens the set-password screen (${theme})`), 'the invite link'),
      landed: h1(page, t('auth.invite.title')),
      settle: () => expect(page.getByLabel(t('auth.password.new'), { exact: true })).toBeVisible(),
    })
  })

  await inOwnWindow('the reset-password window', async (page, stop) => {
    await stop('reset-password', {
      reach: async () => openLink(page, await recoveryLinkFor(api, await resetAddress(api)), 'the recovery link'),
      landed: h1(page, t('auth.reset.title')),
      settle: () => expect(page.getByLabel(t('auth.password.new'), { exact: true })).toBeVisible(),
    })
  })

  await inOwnWindow('the code-screen window', async (page, stop) => {
    await stop('mfa-verify', {
      reach: async () => {
        await signInAs(page, 'a')
        await page.goto('/admin/users')
        expect(await secondStepShown(page), 'administrator a has an authenticator, so the admin area asks for its code').toBe('verify')
      },
      landed: h1(page, t('auth.mfa.verify.title')),
      settle: () => expect(page.getByLabel(t('auth.mfa.code.label'), { exact: true })).toBeVisible(),
    })
  })

  await inOwnWindow('the enrol-screen window', async (page, stop) => {
    await stop('mfa-enrol', {
      reach: async () => {
        await signInAs(page, 'nomfa')
        await page.goto('/admin/users')
        expect(await secondStepShown(page), 'the administrator who never has an authenticator is asked to enrol one').toBe('enrol')
      },
      landed: h1(page, t('auth.mfa.enroll.title')),
      settle: () => expect(page.getByRole('textbox', { name: t('auth.mfa.enroll.code.label'), exact: true })).toBeVisible(),
    })
  })

  conclude(theme, 'entry', failures, visited)
}

let entryApi: APIRequestContext | undefined

test.describe('the reskin tour: no session, and the second step of the admin area', () => {
  test.beforeAll(async ({ playwright }) => {
    test.setTimeout(240_000)
    entryApi = await openApi(playwright)
    // administrator a has a registered authenticator from here on (the platform's own route enrols it when no helper or screen has), so the browser meets the CODE screen, never the enrol screen
    await adminToken(entryApi, 'a')
  })

  test.afterAll(async () => {
    await entryApi?.dispose().catch(() => undefined)
    entryApi = undefined
    resetUser = undefined
  })

  const api = (): APIRequestContext => {
    if (entryApi === undefined) throw new Error('the setup of the entry tour did not complete')
    return entryApi
  }

  test('ENTRY, LIGHT: sign in, forgot password, the two set-password screens, the code screen and the enrol screen are photographed and have no axe violation', async ({ browser }) => {
    test.setTimeout(420_000)
    await entryTour(browser, api(), 'light')
  })

  test('ENTRY, DARK (switched by the theme button): the same six screens are photographed and have no axe violation', async ({ browser }) => {
    test.setTimeout(420_000)
    await entryTour(browser, api(), 'dark')
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// USER and ADMIN: two windows signed in once, and the data both need
// ---------------------------------------------------------------------------------------------------------------------------------------------------

interface Rig {
  userApi: APIRequestContext
  adminCtx: APIRequestContext
  owner: Session
  userWin: OpenPage
  adminWin: OpenPage
  /** a finished verification of user a: a risky, an invalid, a malformed and a repeated line */
  verifyJob: string
  /** a finished send job of user a (module 2) */
  sendJob: string
  /** a send job of user a that is in progress and PAUSED (module 2): the dashboard's "in progress", and the admin's job page with its controls */
  pausedJob: string
  /** an address on user a's do-not-email list */
  suppressed: string
}

/** What the setup has made so far, so that `afterAll` puts away whatever exists even when the setup failed half way. */
let held: Partial<Rig> & { complete?: boolean } = {}

function rig(): Rig {
  if (held.complete !== true) throw new Error('the setup of the tour (the data and the two windows) did not complete: see the failure of beforeAll')
  return held as Rig
}

async function userTour(theme: Theme): Promise<void> {
  const r = rig()
  const page = r.userWin.page
  const failures: string[] = []
  const visited = new Set<ScreenId>()
  const stop = stopper(page, theme, failures, visited)
  const flow = flowOf(failures)
  const nav = (): Locator => page.getByRole('navigation', { name: t('common.nav.label') })

  await flow('the start: the dashboard of user a', async () => {
    await page.goto('/')
  })

  await stop('dashboard', {
    reach: () => openScreen(page, 'dashboard'),
    landed: h1(page, t('dashboard.title')),
    settle: async () => {
      await expect(page.getByTestId('balance-m1')).toBeVisible()
      await expect(page.getByTestId('balance-m2')).toBeVisible()
      await expect(page.getByTestId(`job-row-${r.pausedJob}`), 'the job in progress is on the dashboard').toBeVisible()
    },
  })

  await stop('jobs', {
    reach: () => openScreen(page, 'jobs'),
    landed: h1(page, t('jobs.title')),
    settle: () => expect(page.getByTestId(`job-row-${r.pausedJob}`), 'the paused job is in the table').toBeVisible(),
  })

  await stop('job-verify', {
    reach: () => page.goto(`/jobs/${r.verifyJob}`),
    landed: h1(page, t('jobs.detail.title')),
    settle: async () => {
      await expectJobStatus(page, r.verifyJob, 'succeeded')
      await expect(page.getByTestId(/^results-row-\d+$/).first(), 'the results table has rows').toBeVisible()
    },
    axe: FRAMES,
  })

  await stop('job-send', {
    reach: () => page.goto(`/jobs/${r.sendJob}`),
    landed: h1(page, t('jobs.detail.title')),
    settle: () => expectJobStatus(page, r.sendJob, 'succeeded'),
    axe: FRAMES,
  })

  await stop('job-paused', {
    reach: () => page.goto(`/jobs/${r.pausedJob}`),
    landed: h1(page, t('jobs.detail.title')),
    settle: () => expectJobStatus(page, r.pausedJob, 'paused'),
    axe: FRAMES,
  })

  // the new verify job screens: empty, a file chosen, the preview (the draft is let go afterwards)
  await flow('the new verify job screens', async () => {
    const check = page.getByRole('button', { name: t('newjob.verify.check'), exact: true })
    await stop('new-verify', {
      reach: () => openScreen(page, 'newVerify'),
      landed: h1(page, t('newjob.verify.title')),
      settle: () => expect(check).toBeDisabled(),
    })
    await stop('new-verify-file', {
      reach: () => page.getByLabel(t('newjob.csv.file'), { exact: true }).setInputFiles(fixturePath('verify-list.csv')),
      landed: page.getByLabel(t('newjob.columns.address')),
      settle: () => expect(check).toBeEnabled(),
    })
    await stop('new-verify-preview', {
      reach: () => check.click(),
      landed: h2(page, t('newjob.preview.title')),
    })
  })
  await flow('letting the verification draft go', () => clickIfThere(page.getByRole('button', { name: t('newjob.csv.change'), exact: true })))

  // the four steps of the new send job: who sends, the list, the message with its live preview (the compose screen), the preview (the draft is let go afterwards)
  await flow('the new send job screens', async () => {
    await walkSendJob(page, {
      sender: 'm2',
      file: csvFile(`tour-${RUN}.csv`, sendCsv(recipients(`tour-${RUN}-n`, 3), [['Ann', 'a launch'], ['Bo', 'a reminder'], ['', '']])),
      subject: 'Tour {{first_name|there}}',
      html: '<p>{Hi|Hello} {{first_name|there}},</p><p>A short note about {{topic|our latest news}}.</p>',
      at: {
        sender: () => stop('new-send-sender', { reach: here, landed: h2(page, stepHeading(1)) }),
        list: () => stop('new-send-list', { reach: here, landed: h2(page, stepHeading(2)), settle: () => expect(page.getByLabel(t('newjob.columns.address'))).toBeVisible() }),
        message: () => stop('new-send-message', { reach: here, landed: h2(page, stepHeading(3)), settle: () => expect(page.getByText(t('newjob.authoring.ok'), { exact: true })).toBeVisible(), axe: FRAMES }),
        preview: () => stop('new-send-preview', { reach: here, landed: h2(page, t('newjob.preview.title')), settle: () => expect(page.getByTestId('sample-1')).toBeVisible(), axe: FRAMES }),
      },
    })
  })
  await flow('letting the send draft go', () => clickIfThere(page.getByRole('button', { name: t('newjob.send.editMessage'), exact: true })))

  await stop('accounts', {
    reach: () => openScreen(page, 'accounts'),
    landed: h1(page, t('accounts.title')),
    settle: () => expect(page.getByRole('button', { name: t('accounts.add.open'), exact: true })).toBeVisible(),
  })
  await stop('accounts-add', {
    reach: () => page.getByRole('button', { name: t('accounts.add.open'), exact: true }).click(),
    landed: page.getByRole('heading', { name: t('accounts.add.title'), exact: true }),
  })
  await flow('cancelling the add form', () => clickIfThere(page.getByRole('button', { name: t('common.cancel'), exact: true })))

  await stop('suppressions', {
    reach: () => openScreen(page, 'suppressions'),
    landed: h1(page, t('suppressions.title')),
    settle: () => expect(page.getByText(r.suppressed, { exact: true }), 'the address added for the tour is on the list').toBeVisible(),
  })

  await stop('settings', {
    reach: () => openScreen(page, 'settings'),
    landed: h1(page, t('settings.title')),
    settle: () => expect(page.getByRole('checkbox', { name: t('settings.vendor.label'), exact: true })).toBeVisible(),
  })

  await stop('not-found', {
    reach: () => page.goto(`/there-is-no-screen-${RUN}`),
    landed: h1(page, t('common.notFound.title')),
    settle: () => expect(nav(), 'the app frame is up (the session came back)').toBeVisible(),
  })

  conclude(theme, 'user', failures, visited)
}

async function adminTour(theme: Theme): Promise<void> {
  const r = rig()
  const page = r.adminWin.page
  const failures: string[] = []
  const visited = new Set<ScreenId>()
  const stop = stopper(page, theme, failures, visited)
  const a = user('a')

  /** The admin address, through the page that answers the code screen if the platform asks for it again. */
  const at = (path: string, heading: string): Promise<void> => openAdminPath(page, 'a', path, h1(page, heading))
  const first = (testId: RegExp): Locator => page.getByTestId(testId).first()
  const onModules = async (section: Section): Promise<void> => {
    if (new URL(page.url()).pathname !== '/admin/modules') await at('/admin/modules', t('admin.modules.title'))
    await openSection(page, section)
  }
  const chooseModule = async (label: string, module: 'm1' | 'm2' | 'm3'): Promise<void> => {
    await page.getByLabel(label, { exact: true }).selectOption(module)
    await settledModules(page)
  }

  await stop('admin-users', {
    reach: () => at('/admin/users', t('admin.users.title')),
    landed: h1(page, t('admin.users.title')),
    settle: () => expect(first(/^admin-user-row-/)).toBeVisible(),
  })

  await stop('admin-user-detail', {
    reach: () => at(`/admin/users/${a.id}`, t('admin.users.detail.heading', { email: a.email })),
    landed: h1(page, t('admin.users.detail.heading', { email: a.email })),
    settle: async () => {
      await expect(page.getByTestId('admin-balance-row-m1')).toBeVisible()
      await expect(first(/^admin-ledger-row-/), 'the ledger has the entries of the stage\'s grants').toBeVisible()
    },
  })

  await stop('admin-costs', {
    reach: () => at('/admin/costs', t('admin.costs.title')),
    landed: h1(page, t('admin.costs.title')),
    settle: () => expect(first(/^admin-unit-row-/)).toBeVisible(),
  })

  await stop('admin-jobs', {
    reach: () => at('/admin/jobs', t('admin.monitor.jobs.title')),
    landed: h1(page, t('admin.monitor.jobs.title')),
    settle: () => expect(first(/^admin-job-row-/)).toBeVisible(),
  })

  await stop('admin-job', {
    reach: () => at(`/admin/jobs/${r.pausedJob}`, t('admin.monitor.job.title')),
    landed: h1(page, t('admin.monitor.job.title')),
    settle: () => expect(page.getByTestId(`admin-job-status-${r.pausedJob}`)).toHaveText(t('common.jobStatus.paused')),
    axe: FRAMES,
  })

  await stop('admin-audit', {
    reach: () => at('/admin/audit', t('admin.audit.title')),
    landed: h1(page, t('admin.audit.title')),
    settle: () => expect(first(/^admin-audit-row-/)).toBeVisible(),
  })

  // the module operations: one page, five tabs; the accounts and the settings tabs have a select of the module
  await stop('admin-modules-health', {
    reach: () => onModules('health'),
    landed: sectionHeading(page, 'health'),
    settle: async () => {
      await expect(page.getByTestId('admin-module-health-m2')).toBeVisible()
      await expect(page.getByTestId('admin-platform-loops')).toBeVisible()
    },
  })
  await stop('admin-modules-stuck', {
    reach: () => onModules('stuck'),
    landed: sectionHeading(page, 'stuck'),
  })
  await stop('admin-modules-accounts-m2', {
    reach: async () => {
      await onModules('accounts')
      await chooseModule(t('admin.modules.accounts.module.label'), 'm2')
    },
    landed: page.getByRole('heading', { name: t('admin.modules.pools.title'), exact: true }),
  })
  await stop('admin-modules-accounts-m3', {
    reach: async () => {
      await onModules('accounts')
      await chooseModule(t('admin.modules.accounts.module.label'), 'm3')
    },
    landed: sectionHeading(page, 'accounts'),
    settle: () => expect(first(/^admin-account-row-m3-/).or(page.getByText(t('admin.modules.accounts.empty.title'), { exact: true })), 'module 3 lists its accounts, or says there are none').toBeVisible(),
  })
  await stop('admin-modules-nodes', {
    reach: () => onModules('nodes'),
    landed: sectionHeading(page, 'nodes'),
    settle: () =>
      expect(first(/^admin-m1-node-/).or(page.getByText(t('admin.m1.nodes.empty.title'), { exact: true })).or(page.getByTestId('admin-m1-unconfigured')), "module 1's nodes, or the words that say there are none").toBeVisible(),
  })
  await stop('admin-modules-dials-m1', {
    reach: async () => {
      await onModules('dials')
      await chooseModule(t('admin.modules.dials.module.label'), 'm1')
    },
    landed: page.getByRole('heading', { level: 3, name: t('admin.m1.dials.title'), exact: true }),
    settle: () => expect(first(/^admin-m1-dial-/)).toBeVisible(),
  })
  await stop('admin-modules-dials-m2', {
    reach: async () => {
      await onModules('dials')
      await chooseModule(t('admin.modules.dials.module.label'), 'm2')
    },
    landed: sectionHeading(page, 'dials'),
    settle: () => expect(first(/^admin-config-row-/)).toBeVisible(),
  })
  await stop('admin-modules-dials-m3', {
    reach: async () => {
      await onModules('dials')
      await chooseModule(t('admin.modules.dials.module.label'), 'm3')
    },
    landed: sectionHeading(page, 'dials'),
    settle: () => expect(first(/^admin-config-row-/)).toBeVisible(),
  })

  await stop('admin-switches', {
    reach: () => at('/admin/switches', t('admin.switches.title')),
    landed: h1(page, t('admin.switches.title')),
    settle: async () => {
      await expect(page.getByTestId('switches-summary')).toBeVisible()
      await expect(page.getByTestId('switch-panic')).toBeVisible()
    },
  })

  await stop('admin-admins', {
    reach: () => at('/admin/admins', t('admin.admins.title')),
    landed: h1(page, t('admin.admins.title')),
    settle: () => expect(page.getByRole('row').nth(1), 'the list of administrators has a row').toBeVisible(),
  })

  await stop('admin-break-glass', {
    reach: () => at('/admin/break-glass', t('admin.breakglass.title')),
    landed: h1(page, t('admin.breakglass.title')),
    settle: () => expect(bg.accountId(page), 'the first step of the form is there').toBeVisible(),
  })

  conclude(theme, 'admin', failures, visited)
}

test.describe('the reskin tour: the screens of a user and of an administrator', () => {
  test.beforeAll(async ({ browser, playwright }) => {
    test.setTimeout(480_000)
    held = {}
    const userApi = await openApi(playwright)
    held.userApi = userApi
    const adminCtx = await openApi(playwright)
    held.adminCtx = adminCtx
    const owner = await ready(userApi, 'a')
    held.owner = owner

    // a finished verification: two lines that are risky, two with no mail server (invalid), one that is no address, one that repeats the first in another letter case
    const verified = await finishedVerifyJob(userApi, owner, [
      `tour-${RUN}-1@free.example.test`,
      `tour-${RUN}-2@free.example.test`,
      `tour-${RUN}-3@d1.example.test`,
      `tour-${RUN}-4@d2.example.test`,
      'not-an-address',
      `TOUR-${RUN}-1@free.example.test`,
    ])
    held.verifyJob = verified.id

    // a finished send job (the sink takes every message at once)
    const sent = await startJob(
      userApi,
      owner,
      await createSendDraft(userApi, owner, { module: 'm2', addresses: recipients(`tour-${RUN}-s`, 3), subject: `Reskin tour ${RUN} {{first_name|there}}`, html: '<p>Hello {{first_name|there}}</p>', text: 'Hello {{first_name|there}}' }),
    )
    await waitForStatus(userApi, owner, sent.id, ['succeeded'], 120_000)
    held.sendJob = sent.id

    // a send job in progress and paused: the sink holds each message of THESE recipients for 2.5 s, so the job is still sending when it is paused (the mode is put back in afterAll)
    const slow = recipients(`tour-${RUN}-p`, 6)
    await sinkMode(userApi, { data_delay_ms: 2500, delay_recipients: slow })
    const started = await startJob(
      userApi,
      owner,
      await createSendDraft(userApi, owner, { module: 'm2', addresses: slow, subject: `Reskin tour in progress ${RUN} {{first_name|there}}`, html: '<p>Hello {{first_name|there}}</p>', text: 'Hello {{first_name|there}}' }),
    )
    held.pausedJob = started.id
    await waitForStatus(userApi, owner, started.id, ['running'], 120_000)
    const paused = await userApi.post(`/v1/jobs/${started.id}/pause`, { headers: bearer(owner) })
    expect(paused.status(), 'the owner pauses the job').toBe(200)
    await waitForStatus(userApi, owner, started.id, ['paused'], 60_000)

    // one address on the do-not-email list, so that the list is not the empty state
    const suppressed = `tour-${RUN}-no@example.test`
    held.suppressed = suppressed
    await addSuppression(userApi, owner, suppressed)

    // user a, signed in through the screen, in a window of its own; then administrator a past the second step (the platform's own route enrols the factor first when nobody has, so the browser meets the code screen)
    const userWin = await openPage(browser)
    held.userWin = userWin
    await signIn(userWin.page, userApi, 'a')
    const adminWin = await openPage(browser)
    held.adminWin = adminWin
    await enterAdmin(adminWin.page, adminCtx, 'a', '/admin/users')
    await expect(h1(adminWin.page, t('admin.users.title'))).toBeVisible()
    held.complete = true
  })

  test.afterAll(async () => {
    test.setTimeout(240_000)
    const h = held
    held = {}
    try {
      if (h.userApi !== undefined) {
        await sinkMode(h.userApi, {}).catch(() => undefined)
        if (h.owner !== undefined && h.pausedJob !== undefined) await endJob(h.userApi, h.owner, h.pausedJob)
        if (h.owner !== undefined && h.suppressed !== undefined) await removeSuppression(h.userApi, h.owner, h.suppressed).catch(() => undefined)
      }
    } finally {
      await h.userWin?.context.close().catch(() => undefined)
      await h.adminWin?.context.close().catch(() => undefined)
      await h.userApi?.dispose().catch(() => undefined)
      await h.adminCtx?.dispose().catch(() => undefined)
    }
  })

  test('USER, LIGHT: every screen of a signed-in user is photographed and has no axe violation', async () => {
    test.setTimeout(480_000)
    await userTour('light')
  })

  test('USER, DARK (switched by the theme button): the same screens are photographed and have no axe violation', async () => {
    test.setTimeout(480_000)
    await userTour('dark')
  })

  test('ADMIN, LIGHT: every screen of the admin area is photographed and has no axe violation', async () => {
    test.setTimeout(480_000)
    await adminTour('light')
  })

  test('ADMIN, DARK (switched by the theme button): the same screens are photographed and have no axe violation', async () => {
    test.setTimeout(480_000)
    await adminTour('dark')
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the list against the app
// ---------------------------------------------------------------------------------------------------------------------------------------------------

test.describe('the reskin tour: the list covers the app', () => {
  test('COVERAGE: every route of the app and every navigation entry is in the tour or in NOT_TOURED with a reason, and every window of the tour has screens', async () => {
    // the route files and the navigations are read as the app has them at this commit (support/tour.ts; its paired controls are in support/tour.test.ts, run by `npm test`)
    expect(tourGaps(), 'the tour has gaps against the route table of the app').toEqual([])
    for (const group of ['entry', 'user', 'admin'] as const) expect(screensOf(group).length, `the ${group} window has screens to tour`).toBeGreaterThan(0)
  })
})
