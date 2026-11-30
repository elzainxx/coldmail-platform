import { t } from '../copy/index.ts'
import { cx } from './cx.ts'
import type { StatusToken } from './status.ts'
import { StatusDot } from './StatusDot.tsx'

// Literal class names (not built from the token) so Tailwind sees every one of them. A tint behind, the family's ink as the text, a dot of the family beside the word.
const STYLES: Record<StatusToken, string> = {
  valid: 'bg-status-valid-bg text-status-valid',
  risky: 'bg-status-risky-bg text-status-risky',
  invalid: 'bg-status-invalid-bg text-status-invalid',
  unknown: 'bg-status-unknown-bg text-status-unknown',
  sent: 'bg-status-sent-bg text-status-sent',
  bounced: 'bg-status-bounced-bg text-status-bounced',
  failed: 'bg-status-failed-bg text-status-failed',
  paused: 'bg-status-paused-bg text-status-paused',
  cancelled: 'bg-status-cancelled-bg text-status-cancelled',
}

export interface StatusBadgeProps {
  /** The colour: one of the status tokens (src/ui/status.ts). */
  status: StatusToken
  /** The word. Defaults to the token's own word ("Valid"); pass the word of a job state or a result state (copy/words.ts) for those. A badge always has a word. */
  label?: string
  className?: string
}

/** A status as a word AND a colour: the colour never carries the meaning alone. */
export function StatusBadge({ status, label, className }: StatusBadgeProps) {
  return (
    <span className={cx('inline-flex min-h-6 items-center gap-1.5 rounded-pill px-2.5 py-0.5 text-xs font-medium whitespace-nowrap', STYLES[status], className)} data-status={status}>
      <StatusDot status={status} size={6} />
      {label ?? t(`common.status.${status}`)}
    </span>
  )
}
