// Holds the list of the reskin tour (support/tour.ts) to the app: every route of web/src/pages/**/routes.ts and every entry of the two navigations is in the tour or in NOT_TOURED with a reason, so that a route a
// later phase adds cannot be forgotten. The first test is the REAL comparison (it reads the app's own route files and navigations, on every push of the `web` workflow); every other test is its paired
// control: the same function, fed a table with one fault in it, must say so by name.
import { describe, expect, it } from 'vitest'
import { ADMIN_NAV_ITEMS, NAV_ITEMS } from '../../src/shell/navItems.ts'
import {
  NOT_TOURED,
  THEMES,
  TOUR,
  appNavigation,
  appRoutes,
  gaps,
  pathsOfRouteSource,
  pictureName,
  routeFilesOf,
  screensOf,
  tourGaps,
  type GapInput,
  type TourScreen,
} from './tour.ts'

describe('the tour against the app', () => {
  it('has a screen or a reasoned entry for every route and every navigation entry of the app, and nothing that names a route that is gone', () => {
    expect(tourGaps()).toEqual([])
  })

  it('found the routes it is about (a comparison with nothing to compare proves nothing)', () => {
    const routes = appRoutes()
    // the fifteen areas of web/src/routes.ts hold 23 routes today; a smaller number means the reader lost some, a larger one that the app grew and the floor below is to be raised with the tour
    expect(routes.length, 'routes found in the route files').toBeGreaterThanOrEqual(23)
    expect(new Set(routes).size, 'no route is found twice').toBe(routes.length)
    for (const path of ['/', '/sign-in', '/reset-password', '/jobs/:id', '/new/send', '/admin', '/admin/users/:id', '/admin/break-glass']) expect(routes, `the route ${path} is read`).toContain(path)
    // the main navigation (seven), the one entry that leads into the admin area, and the admin navigation (eight)
    expect(appNavigation().length, 'navigation entries found').toBe(NAV_ITEMS.length + 1 + ADMIN_NAV_ITEMS.length)
    expect(appNavigation().length, 'navigation entries found, at least the sixteen of today').toBeGreaterThanOrEqual(16)
  })

  it('names every screen with a picture name that `shot` accepts, in both themes, and every window has screens', () => {
    for (const theme of THEMES) for (const s of TOUR) expect(pictureName(theme, s.id), `the picture of ${s.id}`).toMatch(/^[a-z0-9][a-z0-9-]*$/)
    expect(THEMES).toEqual(['light', 'dark'])
    expect(screensOf('entry').length, 'screens of the entry window').toBeGreaterThanOrEqual(6)
    expect(screensOf('user').length, 'screens of the user window').toBeGreaterThanOrEqual(17)
    expect(screensOf('admin').length, 'screens of the admin window').toBeGreaterThanOrEqual(17)
  })
})

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the paired controls: a table with one fault in it is reported, by name
// ---------------------------------------------------------------------------------------------------------------------------------------------------

const screen = (id: string, covers: string[], over: Partial<TourScreen> = {}): TourScreen => ({ id, group: 'user', covers, reach: 'a link', settle: 'a heading', ...over })

/** A small app that the tour covers whole: three routes, one of them a redirect with a reason, two navigation entries. */
function whole(): GapInput {
  return {
    routes: ['/', '/jobs', '/admin'],
    nav: ['/', '/jobs'],
    tour: [screen('dashboard', ['/']), screen('jobs', ['/jobs'])],
    notToured: { '/admin': 'a redirect to the users list, which is toured, and it draws nothing of its own' },
  }
}

describe('the comparison can fail', () => {
  it('CONTROL: a whole table has no gap', () => {
    expect(gaps(whole())).toEqual([])
  })

  it('CONTROL: a route the tour forgot is named, and so is a navigation entry that leads to it', () => {
    const input = whole()
    input.routes = [...input.routes, '/reports']
    input.nav = [...input.nav, '/reports']
    const found = gaps(input).join('\n')
    expect(found).toContain('the route /reports is neither toured nor in NOT_TOURED')
    expect(found).toContain('a navigation entry leads to /reports, which is neither toured nor in NOT_TOURED')
  })

  it('CONTROL: a route that is reasoned out of the tour is not a gap, and an unreasoned or empty reason is', () => {
    const input = whole()
    input.routes = [...input.routes, '/status']
    expect(gaps(input).join('\n'), 'a route nobody listed').toContain('the route /status is neither toured nor in NOT_TOURED')
    input.notToured = { ...input.notToured, '/status': 'a page of the load balancer, not of the app: nobody signs in to see it' }
    expect(gaps(input), 'the same route with a reason').toEqual([])
    input.notToured = { ...input.notToured, '/status': 'none' }
    expect(gaps(input).join('\n'), 'the same route with a word for a reason').toContain('NOT_TOURED gives no real reason for /status')
  })

  it('CONTROL: an entry that names a route the app no longer has is named, in the tour and in NOT_TOURED alike', () => {
    const input = whole()
    input.tour = [...input.tour, screen('old', ['/gone'])]
    input.notToured = { ...input.notToured, '/removed': 'a page the app dropped, and the entry did not follow it out' }
    const found = gaps(input).join('\n')
    expect(found).toContain('the tour covers /gone, which is no route of the app any more')
    expect(found).toContain('NOT_TOURED names /removed, which is no route of the app any more')
  })

  it('CONTROL: a route that is both toured and excused is named, and a navigation entry that is no route is named', () => {
    const input = whole()
    input.tour = [...input.tour, screen('admin-index', ['/admin'])]
    input.nav = [...input.nav, '/nowhere']
    const found = gaps(input).join('\n')
    expect(found).toContain('the route /admin is both toured and in NOT_TOURED')
    expect(found).toContain('a navigation entry leads to /nowhere, which is no route of the app')
  })

  it('CONTROL: a table with no route or no navigation entry is named (an empty subject is red), and so are a bad name, a repeated name and a screen that says nothing', () => {
    expect(gaps({ ...whole(), routes: [] }).join('\n')).toContain('the route table is empty')
    expect(gaps({ ...whole(), nav: [] }).join('\n')).toContain('the navigations are empty')
    const input = whole()
    input.tour = [...input.tour, screen('Dashboard', []), screen('jobs', []), screen('quiet', [], { reach: ' ', settle: '' })]
    const found = gaps(input).join('\n')
    expect(found).toContain("the screen 'Dashboard' has a name that is no picture name")
    expect(found).toContain("the screen 'jobs' is listed twice")
    expect(found).toContain("the screen 'quiet' says nothing of how it is reached")
  })

  it('CONTROL: the real tour with one screen taken out is reported, and with one route added is reported', () => {
    const without = TOUR.filter((s) => s.id !== 'admin-costs')
    expect(gaps({ routes: appRoutes(), nav: appNavigation(), tour: without, notToured: NOT_TOURED }).join('\n')).toContain('the route /admin/costs is neither toured nor in NOT_TOURED')
    expect(gaps({ routes: [...appRoutes(), '/admin/new-screen'], nav: appNavigation(), tour: TOUR, notToured: NOT_TOURED }).join('\n')).toContain('the route /admin/new-screen is neither toured nor in NOT_TOURED')
  })
})

describe('the route files are read as text', () => {
  const NAMES = { SIGN_IN_PATH: '/sign-in' }

  it('reads string paths and the names of src/auth/paths.ts, and ignores the example routes of a comment', () => {
    const source = [
      "// { path: '/example/:id', title: 'x.title', element: X, protected: true }   the shape of a route, in a comment",
      "import { SIGN_IN_PATH } from '../../auth/paths.ts'",
      'export const routes = [',
      "  { path: SIGN_IN_PATH, title: 'auth.signIn.title', element: A, protected: false }, // a trailing remark",
      "  { path: '/jobs/:id', title: 'jobs.detail.title', element: B, protected: true },",
      ']',
    ].join('\n')
    expect(pathsOfRouteSource(source, NAMES)).toEqual(['/sign-in', '/jobs/:id'])
  })

  it('CONTROL: a path it cannot read, and a file whose paths and titles do not pair up, are errors and not silence', () => {
    expect(() => pathsOfRouteSource("export const routes = [{ path: UNKNOWN_PATH, title: 'a.title', element: A, protected: true }]", NAMES)).toThrow(/UNKNOWN_PATH/)
    expect(() => pathsOfRouteSource("export const routes = [{ path: '/a', element: A, protected: true }]", NAMES)).toThrow(/1 path\(s\) and 0 title\(s\)/)
    expect(() => pathsOfRouteSource("export const routes = [{ path: '/a', title: 'a.title', element: A }, { path: '/b', title: 'b.title', element: B }]", NAMES)).not.toThrow()
  })

  it('finds the files src/routes.ts joins, and not the ones its comments name', () => {
    const source = ["// src/pages/dashboard/routes.ts   the file of one area", "import { routes as jobs } from './pages/jobs/routes.ts'", "import { routes as adminUsers } from './pages/admin/users/routes.ts'", "import type { RouteDef } from './router.tsx'"].join('\n')
    expect(routeFilesOf(source)).toEqual(['pages/jobs/routes.ts', 'pages/admin/users/routes.ts'])
  })
})
