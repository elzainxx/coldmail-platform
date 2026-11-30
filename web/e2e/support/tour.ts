// The list of what the reskin tour (reskin-tour.spec.ts) photographs, and the comparison of that list with the app's route table. This is the PURE half: it imports nothing from Playwright and nothing of the
// stack, so that vitest loads it (tour.test.ts, run by `npm test` on every push of the `web` workflow) and holds it to the routes the app really has, long before the browser scope runs.
//
// WHAT THE TOUR IS. Every screen a person can reach, in both themes: one picture each (`tour-<theme>-<id>.png`, through support/shots.ts, so it lands in the `e2e-artifacts` artifact beside the others) and one
// axe run each (support/axe.ts: WCAG 2 A and AA, contrast included, ANY violation fails). A screen is a route of the app (web/src/pages/**/routes.ts) or a screen the app shows INSIDE a route (the second step of
// the admin area, which is a gate in front of /admin/*; the page an unknown address shows).
//
// WHY A LIST THAT A TEST READS. A route that a later phase adds must not escape the tour. `tourGaps()` reads the route files of the app (as TEXT: the e2e type-check cannot import a .tsx page, and the files are
// plain data), the two navigations (web/src/shell/navItems.ts) and this list, and names every route that is neither toured nor in NOT_TOURED with its reason, every entry of the list or of NOT_TOURED that
// names a route the app no longer has, and every entry with no reason. A check whose subject is empty is red: it must find the routes it is about.
//
// NOTHING HERE PRINTS A SECRET OR AN ADDRESS: the list holds screen names, route patterns and sentences.
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import * as authPaths from '../../src/auth/paths.ts'
import { ADMIN_NAV_ITEM, ADMIN_NAV_ITEMS, NAV_ITEMS } from '../../src/shell/navItems.ts'

export type Theme = 'light' | 'dark'

/** The two themes, in the order the tour takes them (a test per theme, so that a light failure and a dark one are two results). */
export const THEMES: readonly Theme[] = ['light', 'dark']

/**
 * The windows the tour uses:
 *   entry   a window that has no session (sign in, forgot password, the two set-password screens that a mailed link opens) and the two screens of the second step of the admin area, each in a window of its own
 *   user    user `a`, signed in through the screen
 *   admin   administrator `a`, past the second step
 */
export type Group = 'entry' | 'user' | 'admin'

export interface TourScreen {
  /** lower case letters, digits and hyphens: it is the end of the picture's name (`tour-<theme>-<id>`) and the title of the step in the report */
  id: string
  group: Group
  /** the route patterns of web/src/pages/**\/routes.ts this screen is a picture of (empty for a screen that is no route of its own: the gate in front of the admin area, the page an unknown address shows) */
  covers: readonly string[]
  /** how the tour gets there, in one line (the spec does it; this is what a reader of the report needs) */
  reach: string
  /** the heading or landmark that says the screen is ready, and what is waited for after it, in one line */
  settle: string
}

export const TOUR = [
  // ---- entry: no session -------------------------------------------------------------------------------------------------------------------------------------------------------------------------
  { id: 'sign-in', group: 'entry', covers: ['/sign-in'], reach: 'a window with no session opens /sign-in', settle: 'h1 auth.signIn.title and the sign in button' },
  { id: 'forgot-password', group: 'entry', covers: ['/forgot-password'], reach: 'a window with no session opens /forgot-password', settle: 'h1 auth.forgot.title and its submit button' },
  {
    id: 'accept-invite',
    group: 'entry',
    covers: ['/accept-invite'],
    reach: 'the administrator invites a throw-away address through the admin API, the invite mail is read from the mail sink and its link opened in a window with no session',
    settle: 'h1 auth.invite.title and the new password field',
  },
  {
    id: 'reset-password',
    group: 'entry',
    covers: ['/reset-password'],
    reach: 'a throw-away user with a password asks "forgot password", the recovery mail is read from the mail sink and its link opened in a window with no session',
    settle: 'h1 auth.reset.title and the new password field',
  },
  {
    id: 'mfa-verify',
    group: 'entry',
    covers: [],
    reach: 'administrator a signs in (a session below the second step) and opens /admin/users: the code screen, never answered',
    settle: 'h1 auth.mfa.verify.title and the code field',
  },
  {
    id: 'mfa-enrol',
    group: 'entry',
    covers: [],
    reach: 'the administrator who never has an authenticator signs in and opens /admin/users: the enrol screen at its first step (the one-time code)',
    settle: 'h1 auth.mfa.enroll.title and the enrolment code field',
  },
  // ---- user a ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
  {
    id: 'dashboard',
    group: 'user',
    covers: ['/'],
    reach: 'the navigation link "Dashboard"',
    settle: 'h1 dashboard.title, both balance cards, and the row of the paused send job under "in progress"',
  },
  { id: 'jobs', group: 'user', covers: ['/jobs'], reach: 'the navigation link "Jobs"', settle: 'h1 jobs.title and the row of the paused send job' },
  {
    id: 'job-verify',
    group: 'user',
    covers: ['/jobs/:id'],
    reach: 'the address of a finished verification (made through the API: a risky, an invalid, a malformed and a repeated line)',
    settle: 'h1 jobs.detail.title, the status "Finished" and the first row of the results',
  },
  { id: 'job-send', group: 'user', covers: ['/jobs/:id'], reach: 'the address of a finished send job (made through the API)', settle: 'h1 jobs.detail.title and the status "Finished"' },
  { id: 'job-paused', group: 'user', covers: ['/jobs/:id'], reach: 'the address of a send job that is in progress and paused (made through the API)', settle: 'h1 jobs.detail.title and the status "Paused"' },
  { id: 'new-verify', group: 'user', covers: ['/new/verify'], reach: 'the navigation link "New verify job"', settle: 'h1 newjob.verify.title and the check button, off until a file is chosen' },
  { id: 'new-verify-file', group: 'user', covers: ['/new/verify'], reach: 'the fixture list is chosen in the file field', settle: 'the picker of the address column' },
  { id: 'new-verify-preview', group: 'user', covers: ['/new/verify'], reach: '"Check this list" is pressed (the draft is let go afterwards)', settle: 'h2 newjob.preview.title' },
  { id: 'new-send-sender', group: 'user', covers: ['/new/send'], reach: 'the navigation link "New send job", then who sends is chosen', settle: 'h2 of step 1 of 4' },
  { id: 'new-send-list', group: 'user', covers: ['/new/send'], reach: 'Continue, then a list is chosen in the file field', settle: 'h2 of step 2 of 4 and the picker of the address column' },
  { id: 'new-send-message', group: 'user', covers: ['/new/send'], reach: 'Continue, then a subject and an HTML body with merge fields and variations are written (the compose screen with its live preview)', settle: 'h2 of step 3 of 4 and the line that says the message is fine' },
  { id: 'new-send-preview', group: 'user', covers: ['/new/send'], reach: '"Check the list and preview" (the draft is let go afterwards)', settle: 'h2 newjob.preview.title and the first sample message' },
  { id: 'accounts', group: 'user', covers: ['/accounts'], reach: 'the navigation link "SMTP accounts"', settle: 'h1 accounts.title and the add button' },
  { id: 'accounts-add', group: 'user', covers: ['/accounts'], reach: '"Add an account" is pressed (cancelled afterwards)', settle: 'the heading of the add form' },
  { id: 'suppressions', group: 'user', covers: ['/suppressions'], reach: 'the navigation link "Do not email" (one address was added through the API)', settle: 'h1 suppressions.title and the added address' },
  { id: 'settings', group: 'user', covers: ['/settings'], reach: 'the navigation link "Settings"', settle: 'h1 settings.title and the vendor opt-out checkbox' },
  { id: 'not-found', group: 'user', covers: [], reach: 'an address the app has no page for, while signed in', settle: 'h1 common.notFound.title' },
  // ---- administrator a -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------
  { id: 'admin-users', group: 'admin', covers: ['/admin/users'], reach: 'the address /admin/users', settle: 'h1 admin.users.title and the first row of the list' },
  {
    id: 'admin-user-detail',
    group: 'admin',
    covers: ['/admin/users/:id'],
    reach: 'the address of user a (funded, with module 3 enabled): its balances, credits, ledger and module 3 entitlement are on this one page',
    settle: 'h1 admin.users.detail.heading, the balance row of module 1 and the first ledger row',
  },
  { id: 'admin-costs', group: 'admin', covers: ['/admin/costs'], reach: 'the address /admin/costs', settle: 'h1 admin.costs.title and the first unit row' },
  { id: 'admin-jobs', group: 'admin', covers: ['/admin/jobs'], reach: 'the address /admin/jobs', settle: 'h1 admin.monitor.jobs.title and the first job row' },
  {
    id: 'admin-job',
    group: 'admin',
    covers: ['/admin/jobs/:id'],
    reach: "the address of user a's paused send job (the metadata only: no content view is opened, so no audit row is written)",
    settle: 'h1 admin.monitor.job.title and the job status "Paused"',
  },
  { id: 'admin-audit', group: 'admin', covers: ['/admin/audit'], reach: 'the address /admin/audit', settle: 'h1 admin.audit.title and the first row of the log' },
  { id: 'admin-modules-health', group: 'admin', covers: ['/admin/modules'], reach: 'the address /admin/modules, tab "Health"', settle: 'the health card of module 2 and the platform loops' },
  { id: 'admin-modules-stuck', group: 'admin', covers: ['/admin/modules'], reach: 'the tab "Stuck jobs"', settle: 'h2 admin.modules.stuck.title' },
  { id: 'admin-modules-accounts-m2', group: 'admin', covers: ['/admin/modules'], reach: 'the tab "Accounts", module 2 chosen', settle: 'h2 admin.modules.pools.title' },
  { id: 'admin-modules-accounts-m3', group: 'admin', covers: ['/admin/modules'], reach: 'the tab "Accounts", module 3 chosen', settle: 'the first account row, or the empty state' },
  { id: 'admin-modules-nodes', group: 'admin', covers: ['/admin/modules'], reach: "the tab \"Nodes\" (module 1's console: its nodes)", settle: 'the first node row, or the empty state' },
  { id: 'admin-modules-dials-m1', group: 'admin', covers: ['/admin/modules'], reach: "the tab \"Settings\", module 1 chosen (module 1's console: its settings)", settle: 'h3 admin.m1.dials.title and the first setting row' },
  { id: 'admin-modules-dials-m2', group: 'admin', covers: ['/admin/modules'], reach: 'the tab "Settings", module 2 chosen', settle: 'the first setting row' },
  { id: 'admin-modules-dials-m3', group: 'admin', covers: ['/admin/modules'], reach: 'the tab "Settings", module 3 chosen', settle: 'the first setting row' },
  { id: 'admin-switches', group: 'admin', covers: ['/admin/switches'], reach: 'the address /admin/switches', settle: 'h1 admin.switches.title, the summary and the panic switch' },
  { id: 'admin-admins', group: 'admin', covers: ['/admin/admins'], reach: 'the address /admin/admins', settle: 'h1 admin.admins.title and the first row of the list' },
  { id: 'admin-break-glass', group: 'admin', covers: ['/admin/break-glass'], reach: 'the address /admin/break-glass (the empty form: nothing is revealed)', settle: 'h1 admin.breakglass.title and the heading of step 1' },
] as const satisfies readonly TourScreen[]

export type ScreenId = (typeof TOUR)[number]['id']

/** The screens of a window, in the order the list gives them. */
export const screensOf = (group: Group): ScreenId[] => TOUR.filter((s) => s.group === group).map((s) => s.id)

/** The name of a screen's picture: `tour-light-dashboard` (a `shot` name: lower case letters, digits and hyphens). */
export const pictureName = (theme: Theme, id: string): string => `tour-${theme}-${id}`

/**
 * The routes the tour does NOT photograph, each with the reason. An entry is a route pattern of web/src/pages/**\/routes.ts; one that names no route is red, and so is an entry with no reason. The ONLY way
 * a route leaves the tour is a sentence here that a reviewer can disagree with.
 */
export const NOT_TOURED: Readonly<Record<string, string>> = {
  '/admin': 'a redirect and nothing else: its page (AdminIndexRedirect) sends the administrator on to /admin/users, which is toured as admin-users, and it draws nothing of its own',
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the route table, read as text
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The app's source directory (web/src/). Built from the file's own path, not from a URL object: vitest's jsdom replaces the URL class, and `fileURLToPath` refuses its objects. */
const SRC = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'src')

/** The names a route file may use for a path (`path: SIGN_IN_PATH`): the string constants of src/auth/paths.ts. */
const PATH_CONSTANTS: Readonly<Record<string, string>> = Object.fromEntries((Object.entries(authPaths) as Array<[string, unknown]>).filter(([, value]) => typeof value === 'string') as Array<[string, string]>)

/** The source without its `//` comments (a comment in a routes file shows an example route: `{ path: '/jobs/:id', ... }`, which is no route). */
function withoutComments(source: string): string {
  return source
    .split('\n')
    .map((line) => line.replace(/(^|\s)\/\/.*$/, '$1'))
    .join('\n')
}

/**
 * The route patterns of one `routes.ts` file: every `path:` of its code, a string literal or a name from src/auth/paths.ts. A `path:` it cannot read is a thrown error (the tour would otherwise miss a route
 * without saying so), and so is a file whose number of `path:` is not its number of `title:` (every route has both: a route written another way is one this reader did not understand).
 */
export function pathsOfRouteSource(source: string, constants: Readonly<Record<string, string>> = PATH_CONSTANTS): string[] {
  const code = withoutComments(source)
  const found: string[] = []
  for (const m of code.matchAll(/\bpath:\s*(?:'([^']*)'|"([^"]*)"|([A-Za-z_][A-Za-z0-9_]*))/g)) {
    const literal = m[1] ?? m[2]
    if (literal !== undefined) {
      found.push(literal)
      continue
    }
    const name = m[3] ?? ''
    const value = constants[name]
    if (value === undefined) throw new Error(`a route file gives a path as the name ${name}, which the tour cannot read (it knows the string constants of src/auth/paths.ts)`)
    found.push(value)
  }
  const titles = [...code.matchAll(/\btitle:\s*'/g)].length
  if (titles !== found.length) throw new Error(`a route file has ${found.length} path(s) and ${titles} title(s): a route written in a way this reader does not understand`)
  return found
}

/** The routes files `src/routes.ts` joins (`import { routes as x } from './pages/x/routes.ts'`), relative to web/src/. */
export function routeFilesOf(routesTs: string): string[] {
  return [...withoutComments(routesTs).matchAll(/from '\.\/(pages\/[^']+\/routes\.ts)'/g)].map((m) => m[1] ?? '')
}

/** Every route pattern of the app, from the files on disk (web/src/routes.ts and the files it joins). */
export function appRoutes(): string[] {
  const files = routeFilesOf(readFileSync(join(SRC, 'routes.ts'), 'utf8'))
  return files.flatMap((f) => pathsOfRouteSource(readFileSync(join(SRC, f), 'utf8')))
}

/** Where every navigation entry of the app goes: the main navigation, the admin navigation and the one entry of the main navigation that leads into the admin area. */
export function appNavigation(): string[] {
  return [...NAV_ITEMS.map((n) => n.to), ADMIN_NAV_ITEM.to, ...ADMIN_NAV_ITEMS.map((n) => n.to)]
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the comparison
// ---------------------------------------------------------------------------------------------------------------------------------------------------

export interface GapInput {
  /** the route patterns of the app */
  routes: readonly string[]
  /** the paths the two navigations lead to */
  nav: readonly string[]
  tour: readonly TourScreen[]
  notToured: Readonly<Record<string, string>>
}

/** What is wrong with the tour as a coverage of the app: one sentence each, empty when the tour is whole. */
export function gaps(input: GapInput): string[] {
  const problems: string[] = []
  const routes = new Set(input.routes)
  const covered = new Set(input.tour.flatMap((s) => s.covers))
  const reasoned = (path: string): boolean => Object.hasOwn(input.notToured, path)

  if (input.routes.length === 0) problems.push('the route table is empty: the tour found no route of the app, so it compared nothing')
  if (input.nav.length === 0) problems.push('the navigations are empty: the tour found no entry, so it compared nothing')

  for (const route of input.routes) {
    if (!covered.has(route) && !reasoned(route)) problems.push(`the route ${route} is neither toured nor in NOT_TOURED: give it a screen in TOUR (and a stop in reskin-tour.spec.ts) or a reasoned entry in NOT_TOURED`)
    if (covered.has(route) && reasoned(route)) problems.push(`the route ${route} is both toured and in NOT_TOURED: it is one or the other`)
  }
  for (const to of input.nav) {
    if (!routes.has(to)) problems.push(`a navigation entry leads to ${to}, which is no route of the app`)
    else if (!covered.has(to) && !reasoned(to)) problems.push(`a navigation entry leads to ${to}, which is neither toured nor in NOT_TOURED`)
  }
  for (const path of covered) {
    if (!routes.has(path)) problems.push(`the tour covers ${path}, which is no route of the app any more`)
  }
  for (const [path, reason] of Object.entries(input.notToured)) {
    if (!routes.has(path)) problems.push(`NOT_TOURED names ${path}, which is no route of the app any more`)
    if (reason.trim().length < 20) problems.push(`NOT_TOURED gives no real reason for ${path}`)
  }

  const seen = new Set<string>()
  for (const s of input.tour) {
    if (!/^[a-z0-9][a-z0-9-]*$/.test(s.id)) problems.push(`the screen '${s.id}' has a name that is no picture name (lower case letters, digits and hyphens)`)
    if (seen.has(s.id)) problems.push(`the screen '${s.id}' is listed twice: two screens would write one picture`)
    seen.add(s.id)
    if (s.reach.trim() === '' || s.settle.trim() === '') problems.push(`the screen '${s.id}' says nothing of how it is reached or what says it is ready`)
  }
  return problems
}

/** The real comparison: the tour against the app's route files and navigations. Empty when nothing can be forgotten. */
export function tourGaps(): string[] {
  return gaps({ routes: appRoutes(), nav: appNavigation(), tour: TOUR, notToured: NOT_TOURED })
}
