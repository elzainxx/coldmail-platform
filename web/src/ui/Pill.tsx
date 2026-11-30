// A pill group: a filter or a segmented control. One option is chosen; the group is a radio group made of NATIVE radio inputs (type=radio, one shared name): the browser gives it
// one tab stop and the arrow keys, a screen reader says "radio button, 2 of 3", and the audits that count radios by their element find the same number as the ones that count them by their
// role. Each option is a pill with a 44 px target; the chosen option is a white pill with a hairline on the sunk fill. The input itself is visually hidden (sr-only) and the pill that
// is drawn is its sibling, styled from the input's state (peer-checked, peer-focus-visible, peer-disabled).
//
//   <Pill label="Show" value={filter} onChange={setFilter} options={[{ value: 'all', label: 'All', count: 120 }, { value: 'risky', label: 'Risky', count: 9 }]} />
import { useId } from 'react'
import { cx } from './cx.ts'

export interface PillOption {
  /** unique within the group */
  value: string
  /** the word of the option (the caller takes it from the catalogue) */
  label: string
  /** a count shown after the label, in tabular figures */
  count?: number
  disabled?: boolean
}

export interface PillProps {
  /** What the group chooses ("Show results"): the accessible name of the radio group. Required. */
  label: string
  options: readonly PillOption[]
  /** the value that is chosen now (controlled) */
  value: string
  onChange: (value: string) => void
  className?: string
}

export function Pill({ label, options, value, onChange, className }: PillProps) {
  const name = useId()
  return (
    <div role="radiogroup" aria-label={label} className={cx('inline-flex max-w-full flex-wrap gap-1 rounded-pill bg-surface-sunk p-1', className)}>
      {options.map((o) => (
        <label key={o.value} className={cx('relative inline-flex', o.disabled === true ? 'cursor-not-allowed opacity-50' : 'cursor-pointer')}>
          <input type="radio" name={name} value={o.value} checked={o.value === value} disabled={o.disabled} onChange={() => onChange(o.value)} className="peer sr-only" />
          <span
            className={cx(
              'inline-flex min-h-11 items-center gap-2 rounded-pill px-4 text-sm font-medium whitespace-nowrap transition-colors',
              'text-stone hover:text-ink peer-checked:bg-surface peer-checked:text-ink peer-checked:hairline-ring',
              'peer-focus-visible:outline-2 peer-focus-visible:outline-offset-2 peer-focus-visible:outline-solid peer-focus-visible:outline-focus',
            )}
          >
            {o.label}
            {o.count !== undefined && <span className="text-xs tabular-nums text-stone">{o.count}</span>}
          </span>
        </label>
      ))}
    </div>
  )
}
