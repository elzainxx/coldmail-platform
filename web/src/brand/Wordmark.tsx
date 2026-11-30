// THE BRAND FILE, part 3: the wordmark. The seal beside the name, the name in Instrument Serif at 26 px. Not a link by itself: the places that link it to the
// dashboard wrap it (src/shell/TopBar.tsx); on the sign-in screens it is plain text.
import { cx } from '../ui/cx.ts'
import { BRAND_NAME } from './name.ts'
import { Seal } from './Seal.tsx'

export interface WordmarkProps {
  /** where it sits: on the page ground (default) or on the graphite brand panel */
  tone?: 'page' | 'panel'
  className?: string
}

export function Wordmark({ tone = 'page', className }: WordmarkProps) {
  return (
    <span className={cx('inline-flex items-center gap-2.5', className)}>
      <Seal tone={tone} />
      <span className={cx('font-serif text-wordmark leading-none', tone === 'panel' ? 'text-panel-ink' : 'text-ink')}>{BRAND_NAME}</span>
    </span>
  )
}
