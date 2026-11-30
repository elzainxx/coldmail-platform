import type { ReactNode } from 'react'
import { cx } from './cx.ts'
import type { StatusToken } from './status.ts'
import { StatusDot } from './StatusDot.tsx'

export interface StatProps {
  /** The words above the figure ("Verification credits"). Required: a figure without its label means nothing. */
  label: string
  /** The figure: a number the caller has formatted (a balance, a count). Set in the serif, in tabular figures. */
  value: ReactNode
  /** A line under the figure: what it means, in one sentence. */
  hint?: ReactNode
  /** A status dot before the label: the colour of a summary tile. The label is still the word. */
  status?: StatusToken
  /** the figure's size: 48 px (default) or 44 px */
  size?: 'md' | 'sm'
  className?: string
}

/** A big figure with its label: a balance, a summary count. It is a description list of one entry, so a screen reader reads the label with the figure. */
export function Stat({ label, value, hint, status, size = 'md', className }: StatProps) {
  return (
    <dl className={cx('flex min-w-0 flex-col gap-1.5', className)}>
      <dt className="flex items-center gap-2 text-sm text-stone">
        {status !== undefined && <StatusDot status={status} />}
        {label}
      </dt>
      <dd className={cx('font-serif leading-none font-normal text-ink tabular-nums', size === 'sm' ? 'text-figure-sm' : 'text-figure')}>{value}</dd>
      {hint !== undefined && <dd className="text-sm text-stone">{hint}</dd>}
    </dl>
  )
}
