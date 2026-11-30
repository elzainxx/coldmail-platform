import { cx } from './cx.ts'
import type { StatusToken } from './status.ts'

// Literal class names (not built from the token) so Tailwind sees every one of them.
export const DOT_STYLES: Record<StatusToken, string> = {
  valid: 'bg-status-valid-dot',
  risky: 'bg-status-risky-dot',
  invalid: 'bg-status-invalid-dot',
  unknown: 'bg-status-unknown-dot',
  sent: 'bg-status-sent-dot',
  bounced: 'bg-status-bounced-dot',
  failed: 'bg-status-failed-dot',
  paused: 'bg-status-paused-dot',
  cancelled: 'bg-status-cancelled-dot',
}

export interface StatusDotProps {
  /** the colour family of the dot */
  status: StatusToken
  /** px (default 8) */
  size?: number
  className?: string
}

/**
 * The dot of a status: decorative (hidden from assistive technology), so it must always sit beside the WORD of the status. Colour is never the only signal.
 * The balance strip's "Active", a summary tile's label and a badge use it.
 */
export function StatusDot({ status, size = 8, className }: StatusDotProps) {
  return <span aria-hidden="true" data-dot={status} style={{ width: size, height: size }} className={cx('inline-block shrink-0 rounded-full', DOT_STYLES[status], className)} />
}
