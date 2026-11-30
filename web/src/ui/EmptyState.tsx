import type { ReactNode } from 'react'
import { cx } from './cx.ts'

export interface EmptyStateProps {
  title: string
  description?: ReactNode
  /** The thing to do about it: a Button or a link. */
  action?: ReactNode
  className?: string
}

/** What a list or a table says when there is nothing in it: what is missing, and what to do. */
export function EmptyState({ title, description, action, className }: EmptyStateProps) {
  return (
    <div className={cx('flex flex-col items-center gap-2 px-6 py-10 text-center', className)}>
      <p className="text-lg font-medium text-ink">{title}</p>
      {description !== undefined && <p className="max-w-prose text-base text-stone">{description}</p>}
      {action !== undefined && <div className="mt-2">{action}</div>}
    </div>
  )
}
