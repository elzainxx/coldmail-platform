// THE BRAND FILE, part 2: the mark. A wax seal drawn inline on a 28 x 28 grid: an outer ring (r 12.5, stroke 1.2), an inner disc (r 9) and a "C" arc cut out of it in the
// colour of the ground (stroke 1.4, round caps). It is decorative: the name beside it carries the meaning, so it is hidden from assistive technology.
//
// Colours come from the tokens: the ring and the disc take the current text colour (the Seal is `text-accent` unless a parent says otherwise), the arc takes `--seal-ground`,
// which defaults to the page ground. On the graphite panel of the sign-in screens say `tone="panel"` and the arc takes the panel's own colour.
import type { CSSProperties } from 'react'
import { cx } from '../ui/cx.ts'

export interface SealProps {
  /** the width and the height in px (the grid is 28 x 28; the default is that size) */
  size?: number
  /** where the mark sits: on the page ground (default) or on the graphite brand panel */
  tone?: 'page' | 'panel'
  className?: string
}

export function Seal({ size = 28, tone = 'page', className }: SealProps) {
  const style = { '--seal-ground': tone === 'panel' ? 'var(--c-panel)' : 'var(--c-ground)' } as CSSProperties
  return (
    <svg viewBox="0 0 28 28" width={size} height={size} fill="none" aria-hidden="true" focusable="false" style={style} className={cx('shrink-0 text-accent', className)}>
      <circle cx="14" cy="14" r="12.5" stroke="currentColor" strokeWidth="1.2" />
      <circle cx="14" cy="14" r="9" fill="currentColor" />
      <path d="M17.2 11.2a4 4 0 1 0 0 5.6" stroke="var(--seal-ground)" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  )
}
