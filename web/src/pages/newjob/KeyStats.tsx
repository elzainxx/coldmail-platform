// The four figures that matter at the review, in a 2 x 2 grid at the top of the panel: how many will go out, what it holds in credits, what is left out for a gap or a missing value, and what is
// left out by the user's own list. Every number is the platform's (Preview), said in the words the full list below it uses. A definition list: each tile is a term, its figure and (a second
// definition) what to know about it, so a screen reader reads the label with its figure.
import type { ReactNode } from 'react'
import type { Balances, Job, Preview } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { Link } from '../../router.tsx'
import { malformedReasonList } from './PreviewPanel.tsx'
import { fmt, formatWhen } from './schedule.ts'

/** One tile: its label, its figure in the serif, and (the second definition) the line that goes with it. */
export function Tile({ label, value, children }: { label: string; value: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5 rounded-panel bg-surface-sunk p-4">
      <dt className="text-xs text-stone">{label}</dt>
      <dd className="m-0 font-serif text-3xl leading-none text-ink tabular-nums">{value}</dd>
      {children !== undefined && children !== null && children !== false && <dd className="m-0 text-xs break-words text-stone">{children}</dd>}
    </div>
  )
}

/** What a job that holds no credits (module 3) says in their place: the state of the entitlement. */
function entitlementNote(balances: Balances | null | undefined): ReactNode {
  const m3 = balances?.m3
  if (m3 === undefined) return null
  if (m3.state === 'suspended') {
    return (
      <>
        {t('newjob.entitlement.suspended')} <Link to="/accounts">{t('newjob.entitlement.link')}</Link>
      </>
    )
  }
  if (!m3.enabled) {
    return (
      <>
        {t('newjob.entitlement.off')} <Link to="/accounts">{t('newjob.entitlement.link')}</Link>
      </>
    )
  }
  return <>{m3.until !== null ? t('newjob.entitlement.until', { date: formatWhen(m3.until) }) : t('newjob.entitlement.on')}</>
}

export interface KeyStatsProps {
  job: Job
  preview: Preview
  /** the entitlement, for a send through the user's own SMTP (null when it could not be read) */
  balances?: Balances | null
}

export function KeyStats({ job, preview, balances }: KeyStatsProps) {
  const isVerify = job.module === 'm1'
  return (
    <section aria-label={t('newjob.compose.glance')}>
      <dl className="m-0 grid grid-cols-2 gap-3">
        <Tile label={isVerify ? t('newjob.preview.unitsVerify') : t('newjob.preview.unitsSend')} value={fmt(preview.units)} />
        {preview.metered ? (
          <Tile label={t('newjob.preview.credits')} value={fmt(preview.credits)}>
            {t(isVerify ? 'newjob.preview.unitCostCheck' : 'newjob.preview.unitCostSend', { cost: fmt(preview.unit_cost) })}
          </Tile>
        ) : (
          <Tile label={t('newjob.preview.noCredits')} value={t('common.none')}>
            {entitlementNote(balances)}
          </Tile>
        )}
        {isVerify ? (
          <Tile label={t('newjob.preview.malformed')} value={fmt(preview.malformed)}>
            {malformedReasonList(preview.malformed_reasons)}
          </Tile>
        ) : (
          <Tile label={t('newjob.preview.missing')} value={fmt(preview.missing_fields)}>
            {preview.missing_fields > 0 ? (
              <>
                {t('newjob.preview.missingNames')} <span className="font-mono text-ink">{preview.missing_field_names.join(', ')}</span>
                {preview.missing_field_names_truncated && <> {t('newjob.preview.missingMore')}</>}
              </>
            ) : null}
          </Tile>
        )}
        <Tile label={isVerify ? t('newjob.preview.suppressedVerify') : t('newjob.preview.suppressedSend')} value={fmt(preview.suppressed)}>
          {isVerify && preview.suppressed > 0 && preview.suppressed_still_verified ? t('newjob.preview.suppressedVerifyNote') : null}
        </Tile>
      </dl>
    </section>
  )
}
