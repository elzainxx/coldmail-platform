import { cx } from './cx.ts'

export interface ProgressBarProps {
  value: number
  max: number
  /** What is progressing ("Rows checked"): the accessible name. Required. */
  label: string
  /** show the percentage beside the bar (tabular figures) */
  showValue?: boolean
  /** the colour of the fill: graphite for a send (the default), the champagne accent for a verification */
  tone?: 'graphite' | 'accent'
  className?: string
}

/** A 4 px progress line. The width is the one dynamic value; the numbers beside it (counts) are the page's, in tabular figures. */
export function ProgressBar({ value, max, label, showValue = false, tone = 'graphite', className }: ProgressBarProps) {
  const safeMax = max > 0 ? max : 1
  const clamped = Math.min(Math.max(value, 0), safeMax)
  const percent = Math.round((clamped / safeMax) * 100)
  return (
    <div className={cx('flex items-center gap-3', className)}>
      <div role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={safeMax} aria-valuenow={clamped} className="h-1 flex-1 overflow-hidden rounded-full bg-hairline">
        {/* the width is the one value that has to be dynamic */}
        <div className={cx('h-full rounded-full', tone === 'accent' ? 'bg-accent' : 'bg-primary')} style={{ width: `${percent}%` }} data-tone={tone} />
      </div>
      {showValue && (
        <span className="text-xs whitespace-nowrap text-stone tabular-nums" aria-hidden="true">
          {percent}%
        </span>
      )}
    </div>
  )
}
