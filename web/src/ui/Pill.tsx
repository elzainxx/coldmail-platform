// A pill group: a filter or a segmented control. One option is chosen; the group is a radio group (WAI-ARIA): one tab stop, the arrow keys, Home and End move
// the choice (and the focus) between the options, and each option is a pill with a 44 px target. The chosen option is a white pill with a hairline on the sunk fill.
//
//   <Pill label="Show" value={filter} onChange={setFilter} options={[{ value: 'all', label: 'All', count: 120 }, { value: 'risky', label: 'Risky', count: 9 }]} />
import { useRef, type KeyboardEvent } from 'react'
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
  const refs = useRef<Map<string, HTMLButtonElement>>(new Map())
  const enabled = options.filter((o) => o.disabled !== true)
  const chosen = options.find((o) => o.value === value)
  // the one tab stop: the chosen option, or the first one that can be chosen when the value is none of them
  const stop = chosen !== undefined && chosen.disabled !== true ? chosen.value : enabled[0]?.value

  const move = (from: string, key: string): boolean => {
    const at = enabled.findIndex((o) => o.value === from)
    if (at < 0 || enabled.length === 0) return false
    let next = -1
    if (key === 'ArrowRight' || key === 'ArrowDown') next = (at + 1) % enabled.length
    else if (key === 'ArrowLeft' || key === 'ArrowUp') next = (at - 1 + enabled.length) % enabled.length
    else if (key === 'Home') next = 0
    else if (key === 'End') next = enabled.length - 1
    if (next < 0) return false
    const target = enabled[next]
    if (!target) return false
    onChange(target.value)
    refs.current.get(target.value)?.focus()
    return true
  }

  const onKeyDown = (e: KeyboardEvent<HTMLButtonElement>, from: string) => {
    if (move(from, e.key)) e.preventDefault()
  }

  return (
    <div role="radiogroup" aria-label={label} className={cx('inline-flex max-w-full flex-wrap gap-1 rounded-pill bg-surface-sunk p-1', className)}>
      {options.map((o) => {
        const on = o.value === value
        return (
          <button
            key={o.value}
            ref={(el) => {
              if (el) refs.current.set(o.value, el)
              else refs.current.delete(o.value)
            }}
            type="button"
            role="radio"
            aria-checked={on}
            disabled={o.disabled}
            tabIndex={o.value === stop ? 0 : -1}
            onClick={() => onChange(o.value)}
            onKeyDown={(e) => onKeyDown(e, o.value)}
            className={cx(
              'inline-flex min-h-11 cursor-pointer items-center gap-2 rounded-pill px-4 text-sm font-medium whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-50',
              on ? 'bg-surface text-ink hairline-ring' : 'text-stone hover:text-ink',
            )}
          >
            {o.label}
            {o.count !== undefined && <span className="text-xs tabular-nums text-stone">{o.count}</span>}
          </button>
        )
      })}
    </div>
  )
}
