// The two frames a page sits in. Both give the page one <main id="main"> (the target of the skip link and the fallback of the router's focus), the
// offline banner and an error boundary that lets the next route try again.
//   AppFrame   a signed-in user's pages: the rail (the brand, the navigation, the account), the page. The rail is a 232 px column at the left, separated from the page by a
//              hairline; below the md breakpoint it stacks on top of the page as a top bar with a menu button, and the navigation and the account open under it.
//   AuthFrame  everything else (sign in, forgot password, set a password, not found while signed out): a centred column and nothing about the user. The sign-in screens
//              are drawn as split screens by their own page; this frame keeps the skip link first and the theme button second in the tab order (the browser suite relies on it).
import { useState } from 'react'
import { useSession } from '../auth/useSession.ts'
import { Wordmark } from '../brand/Wordmark.tsx'
import type { LayoutProps } from '../router.tsx'
import { ImpersonationKey } from '../pages/admin/monitor/ImpersonationKey.tsx'
import { Account } from './Account.tsx'
import { AdminArea } from './AdminArea.tsx'
import { ErrorBoundary } from './ErrorBoundary.tsx'
import { ImpersonationBanner } from './ImpersonationBanner.tsx'
import { Nav } from './Nav.tsx'
import { OfflineBanner } from './OfflineBanner.tsx'
import { SkipLink } from './SkipLink.tsx'
import { ThemeToggle } from './ThemeToggle.tsx'
import { TopBar } from './TopBar.tsx'

const NAV_ID = 'site-nav'

function AppFrame({ route, pathname, children }: Pick<LayoutProps, 'route' | 'pathname' | 'children'>) {
  const [menuOpen, setMenuOpen] = useState(false)
  return (
    <>
      <SkipLink />
      <ImpersonationBanner />
      <OfflineBanner />
      <div className="flex flex-1 flex-col md:flex-row">
        {/* the one banner landmark: the rail holds the brand, the navigation and the account (who is signed in, the theme, sign out) */}
        <header className="flex shrink-0 flex-col border-b border-hairline bg-ground md:sticky md:top-0 md:h-screen md:w-rail md:overflow-y-auto md:border-r md:border-b-0">
          <TopBar menuOpen={menuOpen} onToggleMenu={() => setMenuOpen((o) => !o)} navId={NAV_ID} />
          <Nav
            id={NAV_ID}
            className={`${menuOpen ? 'block' : 'hidden'} px-4 pb-4 md:flex md:min-h-0 md:flex-1 md:flex-col`}
            onNavigate={() => setMenuOpen(false)}
          />
          <Account className={`${menuOpen ? 'block' : 'hidden'} md:block`} />
        </header>
        <main id="main" tabIndex={-1} className="min-w-0 flex-1 px-gutter py-8 md:px-page md:py-12 lg:px-page-lg">
          <div className="mx-auto w-full max-w-content">
            <ErrorBoundary resetKey={pathname}>
              <ImpersonationKey>{route?.admin === true ? <AdminArea>{children}</AdminArea> : children}</ImpersonationKey>
            </ErrorBoundary>
          </div>
        </main>
      </div>
    </>
  )
}

function AuthFrame({ pathname, children }: Pick<LayoutProps, 'pathname' | 'children'>) {
  return (
    <>
      <SkipLink />
      <OfflineBanner />
      <div className="flex items-center justify-between gap-3 px-6 py-4">
        <Wordmark />
        <ThemeToggle />
      </div>
      <main id="main" tabIndex={-1} className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center px-gutter pb-16">
        <ErrorBoundary resetKey={pathname}>{children}</ErrorBoundary>
      </main>
    </>
  )
}

/** The layout the Router uses: the app's frame for a signed-in user on a page of the app, the plain column for everything else. */
export function ShellLayout({ route, pathname, children }: LayoutProps) {
  const snapshot = useSession()
  const inApp = snapshot.status === 'signed-in' && (route === null || route.protected)
  return inApp ? <AppFrame route={route} pathname={pathname}>{children}</AppFrame> : <AuthFrame pathname={pathname}>{children}</AuthFrame>
}
