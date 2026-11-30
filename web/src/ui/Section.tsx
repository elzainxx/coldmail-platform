import { useId, type ReactNode } from 'react'
import { cx } from './cx.ts'

export interface SectionProps {
  /** The heading (h2) of the section; the section is then a labelled region. */
  title?: string
  /** Buttons or links at the right of the heading. */
  actions?: ReactNode
  /** One line under the heading. */
  description?: ReactNode
  className?: string
  children: ReactNode
}

/**
 * One section of a page. Sections are 48 px apart: put them in a column with `gap-section` (<div className="flex flex-col gap-section">), or give the page's own wrapper that class.
 * Inside a section the heading, the description and the content are 16 px apart.
 */
export function Section({ title, actions, description, className, children }: SectionProps) {
  const id = useId()
  return (
    <section aria-labelledby={title === undefined ? undefined : id} className={cx('flex flex-col gap-4', className)}>
      {(title !== undefined || actions !== undefined) && (
        <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
          <div className="min-w-0">
            {title !== undefined && (
              <h2 id={id} className="text-xl font-semibold text-ink">
                {title}
              </h2>
            )}
            {description !== undefined && <p className="mt-1 text-base text-stone">{description}</p>}
          </div>
          {actions !== undefined && <div className="flex flex-wrap items-center gap-3">{actions}</div>}
        </div>
      )}
      {children}
    </section>
  )
}
