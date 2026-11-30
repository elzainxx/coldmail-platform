import type { ComponentProps, MouseEvent } from 'react'
import { cx } from './cx.ts'
import { Spinner } from './Spinner.tsx'

export type ButtonVariant = 'primary' | 'secondary' | 'ghost' | 'quiet' | 'danger'
export type ButtonSize = 'md' | 'sm'

// A pill (rounded-pill), 44 px tall at least (min-h-11): the touch target of the design. `sm` is smaller in type and padding, not in height.
const BASE =
  'inline-flex min-h-11 shrink-0 cursor-pointer items-center justify-center gap-2 rounded-pill border font-medium whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-50 aria-disabled:cursor-wait aria-disabled:opacity-70'

const VARIANTS: Record<ButtonVariant, string> = {
  // graphite with white text (inverted in the dark theme): the one main action of a screen
  primary: 'border-transparent bg-primary text-primary-ink hover:bg-ink-2',
  // a hairline pill on the surface
  secondary: 'border-control bg-surface text-ink hover:bg-surface-sunk',
  // no edge, ink text: a lighter action beside a primary one
  ghost: 'border-transparent bg-transparent text-ink hover:bg-hairline-soft',
  // no edge, stone text: the one quiet action of a row (Pause, Cancel, Edit)
  quiet: 'border-transparent bg-transparent text-stone hover:bg-hairline-soft hover:text-ink',
  // clearly a danger: the invalid tint, its ink and its dot colour as the edge
  danger: 'border-status-invalid-dot bg-status-invalid-bg text-status-invalid hover:bg-surface',
}

const SIZES: Record<ButtonSize, string> = {
  md: 'px-5 text-base',
  sm: 'px-4 text-sm',
}

/** The classes of a button, for a link that must look like one: <Link className={buttonClass('primary')}>. */
export function buttonClass(variant: ButtonVariant = 'secondary', size: ButtonSize = 'md'): string {
  return cx(BASE, VARIANTS[variant], SIZES[size], 'no-underline hover:no-underline')
}

export interface ButtonProps extends ComponentProps<'button'> {
  variant?: ButtonVariant
  size?: ButtonSize
  /** a request is running: the button shows a spinner, says it is busy and ignores clicks, but keeps keyboard focus (unlike `disabled`) */
  busy?: boolean
}

/** A button. `type` defaults to "button" (a button in a form never submits it by accident); pass type="submit" for the one that should. */
export function Button({ variant = 'secondary', size = 'md', busy = false, type = 'button', className, children, onClick, ...rest }: ButtonProps) {
  const handle = (e: MouseEvent<HTMLButtonElement>) => {
    if (busy) {
      e.preventDefault()
      return
    }
    onClick?.(e)
  }
  return (
    <button {...rest} type={type} className={cx(buttonClass(variant, size), className)} aria-disabled={busy || undefined} aria-busy={busy || undefined} onClick={handle}>
      {busy && <Spinner size={14} label="" />}
      {children}
    </button>
  )
}
