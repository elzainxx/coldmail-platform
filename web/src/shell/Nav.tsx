import { t } from '../copy/index.ts'
import { Link, useIsActive } from '../router.tsx'
import { cx } from '../ui/index.ts'
import { useIsAdmin } from '../auth/useAdmin.ts'
import { ADMIN_NAV_ITEM, NAV_ITEMS, type NavItem } from './navItems.ts'

function NavLink({ item, onNavigate }: { item: Pick<NavItem, 'to' | 'label' | 'end'>; onNavigate?: () => void }) {
  const active = useIsActive(item.to, item.end === true)
  return (
    <Link
      to={item.to}
      aria-current={active ? 'page' : undefined}
      onClick={onNavigate}
      className={cx(
        'flex min-h-11 items-center rounded-pill px-4 text-base no-underline hover:no-underline',
        active ? 'bg-surface font-medium text-ink hairline-ring' : 'text-nav-idle hover:bg-hairline-soft hover:text-ink',
      )}
    >
      {t(item.label)}
    </Link>
  )
}

export interface NavProps {
  id?: string
  className?: string
  /** called when a link is followed (closes the menu on a small screen) */
  onNavigate?: () => void
}

/**
 * The main navigation: the areas of the app as text items, the current one a white pill with a hairline. Settings is the last item of the list and sits at the bottom of
 * the navigation (the account follows it in the rail); the Admin entry, for an administrator, comes just above it.
 */
export function Nav({ id, className, onNavigate }: NavProps) {
  const isAdmin = useIsAdmin()
  const main = NAV_ITEMS.filter((item) => item.area !== 'settings')
  const settings = NAV_ITEMS.filter((item) => item.area === 'settings')
  return (
    <nav id={id} aria-label={t('common.nav.label')} className={className}>
      <ul className="flex flex-1 flex-col gap-1">
        {main.map((item) => (
          <li key={item.id}>
            <NavLink item={item} onNavigate={onNavigate} />
          </li>
        ))}
        {isAdmin ? (
          <li key={ADMIN_NAV_ITEM.id}>
            <NavLink item={ADMIN_NAV_ITEM} onNavigate={onNavigate} />
          </li>
        ) : null}
        {settings.map((item, i) => (
          <li key={item.id} className={cx('mt-4', i === 0 && 'md:mt-auto')}>
            <NavLink item={item} onNavigate={onNavigate} />
          </li>
        ))}
      </ul>
    </nav>
  )
}
