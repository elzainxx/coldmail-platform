import type { ReactNode } from 'react'
import { cx } from './cx.ts'

export interface ChipProps {
  /** what the chip says ("first_name · there": the field and what stands in for it) */
  children: ReactNode
  /** the mono face, for the grammar of a template (a merge field written the way the template writes it) */
  mono?: boolean
  className?: string
}

/** The champagne field chip: a merge field shown as a small pill (chip fill, chip ink). Plain inline text with a name, never colour alone. */
export function Chip({ children, mono = false, className }: ChipProps) {
  return <span className={cx('inline-flex min-h-6 items-center rounded-pill bg-chip px-2.5 py-0.5 text-xs font-medium whitespace-nowrap text-chip-ink', mono && 'font-mono font-normal', className)}>{children}</span>
}
