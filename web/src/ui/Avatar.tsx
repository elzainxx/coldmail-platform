import { cx } from './cx.ts'

/**
 * The initials of a name or of an address's local part: the first letter of its first two words ("Ann Lee" is AL, "ann.lee" is AL, "ann" is A). Words are split at a space, a dot,
 * an underscore, a hyphen or a plus. A name with no letter or digit in it gives "".
 */
export function initialsOf(name: string): string {
  const words = name
    .split(/[\s._+-]+/)
    .map((w) => w.trim())
    .filter((w) => w !== '')
  return words
    .slice(0, 2)
    .map((w) => ([...w][0] ?? '').toLocaleUpperCase())
    .join('')
}

export interface AvatarProps {
  /** the name (or the local part of the address) the initials come from */
  name: string
  /** px (default 36) */
  size?: number
  className?: string
}

/** A round avatar with initials, in the champagne chip colours. Decorative: the name is always written beside it, so it is hidden from assistive technology. */
export function Avatar({ name, size = 36, className }: AvatarProps) {
  return (
    <span
      aria-hidden="true"
      style={{ width: size, height: size }}
      className={cx('inline-flex shrink-0 items-center justify-center rounded-full bg-chip text-sm font-medium text-chip-ink', className)}
    >
      {initialsOf(name)}
    </span>
  )
}
