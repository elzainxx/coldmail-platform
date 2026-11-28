// Wrap the page tree in this, and every screen of the user app starts again, with fresh requests, whenever the person being viewed changes (a view starts, ends, or is taken up
// again after a reload): React throws away a subtree whose key changed, so no screen can keep showing what it fetched as somebody else.
//
// shell/Layout.tsx wraps the children of its error boundary in it (the one place that does). Without it the banner would say "viewing as Ann" over pages that were fetched before the
// header was set, which is exactly the mistake the banner exists to prevent. It adds no element of its own.
import { Fragment, type ReactNode } from 'react'
import { useImpersonation } from './impersonation.ts'

export function ImpersonationKey({ children }: { children: ReactNode }) {
  const { id } = useImpersonation()
  return <Fragment key={id ?? 'self'}>{children}</Fragment>
}
