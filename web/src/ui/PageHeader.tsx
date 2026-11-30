import type { ReactNode } from 'react'
import { cx } from './cx.ts'

export interface PageHeaderProps {
  /** The page title: the page's one <h1>, set in the serif. The router focuses it when the user arrives at the page. */
  title: string
  description?: ReactNode
  /** A line above the title: the date of the dashboard, "Verification, finished 3 May, 1,204 addresses" on a result. Stone, 13 px. */
  meta?: ReactNode
  /** A link back to where the user came from, above the meta line. */
  back?: ReactNode
  /** Buttons or links at the right of the title (the actions of the page: a secondary and a primary). */
  actions?: ReactNode
  className?: string
}

/** The top of every page. Render it at once, before any data has loaded, so the router has a heading to focus. It leaves 48 px (mb-section) before the first section. */
export function PageHeader({ title, description, meta, back, actions, className }: PageHeaderProps) {
  return (
    <header className={cx('mb-section flex flex-wrap items-end justify-between gap-x-6 gap-y-4', className)}>
      <div className="min-w-0">
        {back !== undefined && <div className="mb-3 text-sm">{back}</div>}
        {meta !== undefined && <p className="mb-2 text-sm text-stone">{meta}</p>}
        <h1 tabIndex={-1} className="font-serif text-title font-normal tracking-tight text-ink md:text-title-lg">
          {title}
        </h1>
        {description !== undefined && <p className="mt-3 max-w-prose text-base text-stone">{description}</p>}
      </div>
      {actions !== undefined && <div className="flex flex-wrap items-center gap-3">{actions}</div>}
    </header>
  )
}
