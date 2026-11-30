import { cx } from './cx.ts'
import { DOT_STYLES } from './StatusDot.tsx'
import type { StatusToken } from './status.ts'

export interface Segment {
  status: StatusToken
  /** how many of the whole (not a percentage) */
  count: number
}

export interface SegmentedBarProps {
  /** What the bar says, as one sentence the caller builds from the catalogue ("1,200 addresses: 960 valid, 150 risky, 90 invalid"). It is the accessible name; the segments are decoration. Required. */
  label: string
  segments: readonly Segment[]
  className?: string
}

/**
 * A 6 px verdict bar: one segment per status, as wide as its share of the total, in the dot colours of the statuses. A segment of none takes no room; with nothing at all the
 * track stays empty. Colour is never the only signal: put the words and the percentages beside the bar, and say them in `label`.
 */
export function SegmentedBar({ label, segments, className }: SegmentedBarProps) {
  const shown = segments.filter((s) => s.count > 0)
  const total = shown.reduce((n, s) => n + s.count, 0)
  return (
    <div role="img" aria-label={label} className={cx('flex h-1.5 w-full gap-0.5 overflow-hidden rounded-full bg-hairline', className)}>
      {shown.map((s, i) => (
        <span key={`${s.status}-${i}`} data-segment={s.status} style={{ width: `${(s.count / total) * 100}%` }} className={cx('h-full', DOT_STYLES[s.status])} />
      ))}
    </div>
  )
}
