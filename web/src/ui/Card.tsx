import { useId, type ReactNode } from 'react'
import { cx } from './cx.ts'

export interface CardProps {
  /** A heading (h2) for the card; the card is then a labelled region. */
  title?: string
  /** Buttons or links at the right of the title. */
  actions?: ReactNode
  className?: string
  /** padding of the body (default true) */
  padded?: boolean
  /** the padding of the body and of the title row: 24 px (md, the default) or 28 px (lg) */
  size?: 'md' | 'lg'
  children: ReactNode
}

/** A card: the surface colour, a 1 px hairline ring (no shadow), a 16 px radius and 24 px of padding. */
export function Card({ title, actions, className, padded = true, size = 'md', children }: CardProps) {
  const id = useId()
  const pad = size === 'lg' ? 'p-card-lg' : 'p-card'
  return (
    <section aria-labelledby={title === undefined ? undefined : id} className={cx('rounded-card bg-surface hairline-ring', className)}>
      {(title !== undefined || actions !== undefined) && (
        <div className={cx('flex items-center justify-between gap-3 border-b border-hairline-soft', size === 'lg' ? 'px-card-lg py-5' : 'px-card py-4')}>
          {title !== undefined && (
            <h2 id={id} className="text-lg font-semibold text-ink">
              {title}
            </h2>
          )}
          {actions !== undefined && <div className="flex items-center gap-2">{actions}</div>}
        </div>
      )}
      <div className={cx(padded && pad)}>{children}</div>
    </section>
  )
}
