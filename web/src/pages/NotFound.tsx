import { t } from '../copy/index.ts'
import { Link } from '../router.tsx'
import { buttonClass } from '../ui/index.ts'

/**
 * What an address the app has no page for shows, and what an unknown admin address shows to somebody who is no administrator (the two read the same, on purpose): a quiet centred card with
 * the serif title, one sentence and a pill link home. It names nothing about the area behind the address.
 */
export function NotFoundPage() {
  return (
    <section className="mx-auto my-8 flex w-full max-w-md flex-col items-center gap-6 rounded-card bg-surface p-card-lg text-center hairline-ring md:my-12 md:p-10">
      <div className="flex flex-col gap-3">
        <h1 tabIndex={-1} className="font-serif text-title font-normal tracking-tight text-ink">
          {t('common.notFound.title')}
        </h1>
        <p className="text-base text-stone">{t('common.notFound.body')}</p>
      </div>
      <Link to="/" className={buttonClass('primary')}>
        {t('common.notFound.home')}
      </Link>
    </section>
  )
}
