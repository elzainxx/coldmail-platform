// The surface panel on the right of the send screens (the live preview of the message, and at the review the samples, the figures that matter and the confirm): ONE white panel with a hairline,
// cut into blocks by soft lines. Each block with a title is a labelled region with its own h2.
import { useId, type ReactNode } from 'react'
import { cx } from '../../ui/index.ts'

export function Panel({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cx('flex min-w-0 flex-col rounded-card bg-surface hairline-ring', className)}>{children}</div>
}

export interface PanelBlockProps {
  /** the heading (h2) of the block; the block is then a labelled region */
  title?: string
  className?: string
  children: ReactNode
}

export function PanelBlock({ title, className, children }: PanelBlockProps) {
  const id = useId()
  return (
    <section aria-labelledby={title === undefined ? undefined : id} className={cx('flex min-w-0 flex-col gap-4 border-b border-hairline-soft p-card last:border-b-0', className)}>
      {title !== undefined && (
        <h2 id={id} className="text-lg font-semibold text-ink">
          {title}
        </h2>
      )}
      {children}
    </section>
  )
}

/** The two columns of the send screens on a wide window: the writing (or the figures) at the left, the panel at the right; one column, the panel below, on a narrow one. */
export function TwoColumns({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cx('grid grid-cols-[minmax(0,1fr)] items-start gap-8 xl:grid-cols-[minmax(0,1fr)_24rem]', className)}>{children}</div>
}
