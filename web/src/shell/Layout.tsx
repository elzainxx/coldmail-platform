// The two frames a page sits in. Both give the page one <main id="main"> (the target of the skip link and the fallback of the router's focus), the
// offline banner and an error boundary that lets the next route try again.
//   AppFrame   a signed-in user's pages: the rail (the brand, the navigation, the account), the page. The rail is a 232 px column at the left, separated from the page by a
//              hairline; below the md breakpoint it stacks on top of the page as a top bar with a menu button, and the navigation and the account open under it.
//   AuthFrame  everything else, and nothing about the user: the four sign-in pages are a SPLIT screen (SplitFrame: the graphite brand panel and the form on the ground; stacked on a phone), an address
//              the app has no page for (not found while signed out) is a quiet centred column (QuietFrame). Both keep the skip link first and the theme button second in the tab order (the browser suite relies on it).
import { useState } from 'react'
import { SIGN_IN_PATH } from '../auth/paths.ts'
import { useSession } from '../auth/useSession.ts'
import { Wordmark } from '../brand/Wordmark.tsx'
import type { LayoutProps } from '../router.tsx'
import { ImpersonationKey } from '../pages/admin/monitor/ImpersonationKey.tsx'
import { AuthPanel } from '../pages/auth/AuthPanel.tsx'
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

/**
 * The four sign-in pages (sign in, forgot password, the two set-password pages): a SPLIT screen. The graphite brand panel is the left part of the window (on top, and short, on a phone) and holds
 * no control; the form is on the ground beside it, with the theme button at its top. The tab order is the skip link, the theme button, then the form: the panel comes first in the page and holds nothing to reach.
 * The tagline is the sign-in page's alone.
 */
function SplitFrame({ pathname, children }: Pick<LayoutProps, 'pathname' | 'children'>) {
  return (
    <>
      <SkipLink />
      <OfflineBanner />
      <div className="flex flex-1 flex-col md:flex-row">
        <AuthPanel tagline={pathname === SIGN_IN_PATH} />
        <div className="flex min-w-0 flex-1 flex-col">
          <div className="flex justify-end px-gutter pt-4 md:px-page md:pt-8">
            <ThemeToggle />
          </div>
          <main id="main" tabIndex={-1} className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center px-gutter py-10 md:py-12">
            <ErrorBoundary resetKey={pathname}>{children}</ErrorBoundary>
          </main>
        </div>
      </div>
    </>
  )
}

/** A path the app has no page for, seen by somebody who is not signed in: the page on a quiet, centred column with the wordmark and the theme button above it. */
function QuietFrame({ pathname, children }: Pick<LayoutProps, 'pathname' | 'children'>) {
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

/** Everything that is not the app: the sign-in pages are split screens, an unknown address is the quiet column. */
function AuthFrame({ route, pathname, children }: Pick<LayoutProps, 'route' | 'pathname' | 'children'>) {
  return route === null ? <QuietFrame pathname={pathname}>{children}</QuietFrame> : <SplitFrame pathname={pathname}>{children}</SplitFrame>
}

/** The layout the Router uses: the app's frame for a signed-in user on a page of the app, the plain column for everything else. */
export function ShellLayout({ route, pathname, children }: LayoutProps) {
  const snapshot = useSession()
  const inApp = snapshot.status === 'signed-in' && (route === null || route.protected)
  return inApp ? <AppFrame route={route} pathname={pathname}>{children}</AppFrame> : <AuthFrame route={route} pathname={pathname}>{children}</AuthFrame>
}
