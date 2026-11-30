// The graphite brand panel of the sign-in screens, and the heading the form side of every one of them shares. The words are the brand file's (src/brand/name.ts): the tagline of the sign-in screen
// (the italic word in the serif and the light champagne) and the line under it. Nothing on the panel can be focused: in the light theme the focus ring is 2.94:1 on the graphite, so the panel holds
// text and the mark only, and every control of a screen is on the ground beside it (or below it, on a phone).
//
//   variant "screen"   the left half of the whole window (the frame of src/shell/Layout.tsx draws it for the four sign-in pages): the wordmark at the top, the tagline (the sign-in page only) and "By invitation." below
//   variant "inline"   a smaller panel beside the form inside the app's own page (the second step of the admin area is shown inside the shell, so it cannot take the whole window): the seal and the line
import type { ReactNode } from 'react'
import { Seal } from '../../brand/Seal.tsx'
import { Wordmark } from '../../brand/Wordmark.tsx'
import { TAGLINE_ACCESS, TAGLINE_AFTER, TAGLINE_BEFORE, TAGLINE_EMPHASIS } from '../../brand/name.ts'
import { cx } from '../../ui/index.ts'

export interface AuthPanelProps {
  /** show the tagline ("Every message, sealed with care."): the sign-in screen only */
  tagline?: boolean
  variant?: 'screen' | 'inline'
  className?: string
}

export function AuthPanel({ tagline = false, variant = 'screen', className }: AuthPanelProps) {
  if (variant === 'inline') {
    return (
      <div data-auth-panel="inline" className={cx('flex flex-row items-center gap-4 rounded-card bg-panel p-card-lg md:w-64 md:shrink-0 md:flex-col md:items-start md:justify-between md:gap-12 md:p-8', className)}>
        <Seal size={40} tone="panel" />
        <p className="text-base text-panel-stone">{TAGLINE_ACCESS}</p>
      </div>
    )
  }
  return (
    <div data-auth-panel="screen" className={cx('flex flex-col justify-between gap-6 bg-panel px-gutter py-8 md:w-5/12 md:shrink-0 md:gap-16 md:px-12 md:py-12 lg:px-16', className)}>
      <Wordmark tone="panel" />
      <div className="flex flex-col gap-4">
        {tagline && (
          <p className="font-serif text-2xl leading-tight text-panel-ink md:text-title-lg">
            {TAGLINE_BEFORE}
            <em className="italic text-accent-light">{TAGLINE_EMPHASIS}</em>
            {TAGLINE_AFTER}
          </p>
        )}
        <p className="text-base text-panel-stone">{TAGLINE_ACCESS}</p>
      </div>
    </div>
  )
}

/** The page title of a sign-in screen: the one h1, in the serif (the router focuses it on arrival), with the sentence under it. */
export function AuthHeading({ title, description }: { title: string; description?: ReactNode }) {
  return (
    <header className="mb-8">
      <h1 tabIndex={-1} className="font-serif text-title font-normal tracking-tight text-ink md:text-title-lg">
        {title}
      </h1>
      {description !== undefined && <p className="mt-3 text-base text-stone">{description}</p>}
    </header>
  )
}

/** The second step's screens sit inside the app's own page: the brand panel beside the form, stacked on a phone. */
export function AuthInlineSplit({ children }: { children: ReactNode }) {
  return (
    <section className="flex flex-col gap-8 md:flex-row md:items-stretch md:gap-12">
      <AuthPanel variant="inline" />
      <div className="min-w-0 flex-1 md:max-w-md md:py-2">{children}</div>
    </section>
  )
}
