// The navigation inside the admin area: one link per area, at the fixed paths each area registers its routes at (src/pages/admin/<area>/routes.ts). It is drawn as a pill group
// (the current area a white pill with a hairline on the sunk fill) that wraps onto a second line on a narrow screen.
import { t, type CopyKey } from '../copy/index.ts'
import { Link, useIsActive } from '../router.tsx'
import { cx } from '../ui/index.ts'
import { ADMIN_NAV_ITEMS } from './navItems.ts'

function AdminNavLink({ to, label }: { to: string; label: CopyKey }) {
  const active = useIsActive(to)
  return (
    <Link
      to={to}
      aria-current={active ? 'page' : undefined}
      className={cx(
        'flex min-h-11 items-center rounded-pill px-4 text-sm no-underline transition-colors hover:no-underline',
        active ? 'bg-surface font-medium text-ink hairline-ring' : 'text-nav-idle hover:text-ink',
      )}
    >
      {t(label)}
    </Link>
  )
}

export function AdminNav() {
  return (
    <nav aria-label={t('admin.nav.label')}>
      <ul className="flex flex-wrap gap-1 rounded-card bg-surface-sunk p-1.5">
        {ADMIN_NAV_ITEMS.map((item) => (
          <li key={item.id}>
            <AdminNavLink to={item.to} label={item.label} />
          </li>
        ))}
      </ul>
    </nav>
  )
}
