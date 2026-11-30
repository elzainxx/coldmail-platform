import { t } from '../copy/index.ts'

/** The first thing a keyboard user can reach: it jumps over the navigation to the page. Hidden until it has focus. */
export function SkipLink() {
  return (
    <a
      href="#main"
      onClick={(e) => {
        e.preventDefault() // no #main left in the address bar for the router to trip over
        document.getElementById('main')?.focus()
      }}
      className="sr-only focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus:z-[70] focus:rounded-pill focus:bg-primary focus:px-5 focus:py-3 focus:text-primary-ink focus:no-underline"
    >
      {t('common.skipToContent')}
    </a>
  )
}
