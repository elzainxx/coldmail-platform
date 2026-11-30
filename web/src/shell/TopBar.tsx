import { t } from '../copy/index.ts'
import { Wordmark } from '../brand/Wordmark.tsx'
import { Link } from '../router.tsx'
import { CloseIcon, IconButton, MenuIcon } from '../ui/index.ts'

export interface TopBarProps {
  menuOpen: boolean
  onToggleMenu: () => void
  /** the id of the navigation the menu button opens */
  navId: string
}

/**
 * The top of the rail: the wordmark, linked to the dashboard. On a wide screen it is the head of the left navigation; on a phone the rail stacks, this row is the top bar and the
 * menu button (the only thing that is not there on a wide screen) opens the navigation and the account under it.
 */
export function TopBar({ menuOpen, onToggleMenu, navId }: TopBarProps) {
  return (
    <div className="flex items-center justify-between gap-3 px-6 py-4 md:pt-8 md:pb-6">
      <Link to="/" className="rounded-pill text-ink no-underline hover:text-ink hover:no-underline">
        <Wordmark />
      </Link>
      <IconButton
        label={menuOpen ? t('common.menu.close') : t('common.menu.open')}
        aria-expanded={menuOpen}
        aria-controls={navId}
        onClick={onToggleMenu}
        variant="secondary"
        className="md:hidden"
      >
        {menuOpen ? <CloseIcon /> : <MenuIcon />}
      </IconButton>
    </div>
  )
}
