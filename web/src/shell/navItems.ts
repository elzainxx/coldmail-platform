// The navigation: seven entries, in this order. Each links to a fixed path; the screen agent of the entry's area registers a route at that path
// (src/pages/<area>/routes.ts). A test (shell.test.ts) holds the two together as soon as an area has any route.
import type { CopyKey } from '../copy/index.ts'

export type Area = 'dashboard' | 'jobs' | 'newjob' | 'accounts' | 'suppressions' | 'settings'

export interface NavItem {
  id: string
  to: string
  label: CopyKey
  area: Area
  /** active only on exactly this path (the dashboard), not on the paths below it */
  end?: boolean
}

export const NAV_ITEMS: readonly NavItem[] = [
  { id: 'dashboard', to: '/', label: 'common.nav.dashboard', area: 'dashboard', end: true },
  { id: 'jobs', to: '/jobs', label: 'common.nav.jobs', area: 'jobs' },
  { id: 'new-verify', to: '/new/verify', label: 'common.nav.newVerify', area: 'newjob' },
  { id: 'new-send', to: '/new/send', label: 'common.nav.newSend', area: 'newjob' },
  { id: 'accounts', to: '/accounts', label: 'common.nav.accounts', area: 'accounts' },
  { id: 'suppressions', to: '/suppressions', label: 'common.nav.suppressions', area: 'suppressions' },
  { id: 'settings', to: '/settings', label: 'common.nav.settings', area: 'settings' },
]

/** An entry of the admin navigation (it belongs to no `Area` of the user app: those six are the user's own pages). */
export interface AdminNavItem {
  id: string
  to: string
  label: CopyKey
}

/** The one entry an administrator also sees in the main navigation; it leads into the admin area (its own navigation is ADMIN_NAV_ITEMS). */
export const ADMIN_NAV_ITEM: AdminNavItem = { id: 'admin', to: '/admin', label: 'common.nav.admin' }

/** The navigation inside the admin area, at the fixed paths each admin area registers its routes at (src/pages/admin/<area>/routes.ts). /admin itself redirects to /admin/users (the users area registers it). */
export const ADMIN_NAV_ITEMS: readonly AdminNavItem[] = [
  { id: 'admin-users', to: '/admin/users', label: 'admin.nav.users' },
  { id: 'admin-costs', to: '/admin/costs', label: 'admin.nav.costs' },
  { id: 'admin-jobs', to: '/admin/jobs', label: 'admin.nav.jobs' },
  { id: 'admin-audit', to: '/admin/audit', label: 'admin.nav.audit' },
  { id: 'admin-modules', to: '/admin/modules', label: 'admin.nav.modules' },
  { id: 'admin-switches', to: '/admin/switches', label: 'admin.nav.switches' },
  { id: 'admin-admins', to: '/admin/admins', label: 'admin.nav.admins' },
  { id: 'admin-breakglass', to: '/admin/break-glass', label: 'admin.nav.breakglass' },
]
