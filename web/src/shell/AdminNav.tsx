// The navigation inside the admin area: one link per area, at the fixed paths each area registers its routes at (src/pages/admin/<area>/routes.ts).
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
      className={cx('flex h-8 items-center rounded-md px-3 text-base no-underline', active ? 'bg-hover font-medium text-fg' : 'text-fg-muted hover:bg-hover hover:text-fg')}
    >
      {t(label)}
    </Link>
  )
}

export function AdminNav() {
  return (
    <nav aria-label={t('admin.nav.label')} className="border-b border-line pb-2">
      <ul className="flex flex-wrap gap-1">
        {ADMIN_NAV_ITEMS.map((item) => (
          <li key={item.id}>
            <AdminNavLink to={item.to} label={item.label} />
          </li>
        ))}
      </ul>
    </nav>
  )
}
