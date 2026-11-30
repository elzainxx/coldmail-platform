// The two small pieces the cards of the module screens share: a titled card (a hairline card with its heading on a divider, the heading an h3 because the screen's own section heading is the h2) and one
// label and value of a description list. The health screen's module cards, the platform loops and the alerts panel use them.
import type { ReactNode } from 'react'
import { cx } from '../../../ui/index.ts'

export interface PanelProps {
  /** the id of the heading (the card is a region labelled by it) */
  id: string
  title: string
  children: ReactNode
  className?: string
}

/** A card: the surface, a hairline ring, a 16 px radius; the h3 sits on its own divider and the body has the card's padding. The h3 is the card's direct child, so `heading.closest('section')` is the card. */
export function Panel({ id, title, children, className }: PanelProps) {
  return (
    <section aria-labelledby={id} className={cx('rounded-card bg-surface hairline-ring', className)}>
      <h3 id={id} className="border-b border-hairline-soft px-card py-4 text-lg font-semibold text-ink">
        {title}
      </h3>
      <div className="flex flex-col gap-4 p-card">{children}</div>
    </section>
  )
}

/** One label and its value, for a `<dl>`: a small stone label over the value in tabular figures. */
export function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <dt className="text-xs font-medium text-stone">{label}</dt>
      <dd className="text-base text-ink tabular-nums">{children}</dd>
    </div>
  )
}
