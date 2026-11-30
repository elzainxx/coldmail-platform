import type { InputHTMLAttributes } from 'react'
import { cx } from './cx.ts'
import { useControlA11y } from './FormField.tsx'

/** The look every field shares: a 12 px radius, the control border, the surface fill. Height is the control's own (h-12, 48 px, for a single line). The focus ring is the page's. */
export const FIELD_CLASS =
  'block w-full rounded-field border border-control bg-surface px-4 text-base text-ink placeholder:text-stone disabled:cursor-not-allowed disabled:opacity-60 aria-[invalid=true]:border-2 aria-[invalid=true]:border-danger'

export type TextInputProps = InputHTMLAttributes<HTMLInputElement>

/** A single-line input (text, email, password, search, number, url...), 48 px tall. Put it inside a FormField: the label, hint and error come from there. */
export function TextInput({ type = 'text', className, id, 'aria-describedby': describedBy, 'aria-invalid': invalid, ...rest }: TextInputProps) {
  const a11y = useControlA11y({ id, 'aria-describedby': describedBy, 'aria-invalid': invalid })
  return <input {...rest} {...a11y} type={type} className={cx(FIELD_CLASS, 'h-12', className)} />
}
