// The preview of a job in words and figures: what is in the list, what will be done with it, what is left out and why, and what it costs. The platform computes
// every number (Docs/jobs-api.md, "The job"); this only says them. Nothing the platform says in its own words is shown: a malformed row's reason, a verdict, a
// missing field are each turned into a sentence of the catalogue (copy/words.ts), and an unknown word into a generic one.
//
// The four figures that matter (how many go out, the credits, what is left out for a gap, what is on the user's own list) are the tiles of the panel at the right (KeyStats.tsx);
// this card is the rest of the list, row by row.
import type { ReactNode } from 'react'
import type { Balances, Job, Preview } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { malformedReasonText, resultStateText } from '../../copy/words.ts'
import { Card } from '../../ui/index.ts'
import { fmt } from './schedule.ts'

/** One figure: its label, its value, and (a second description) what to know about it. A definition list, so a screen reader reads each label with its figure. */
function Figure({ label, value, strong = false, children }: { label: string; value: ReactNode; strong?: boolean; children?: ReactNode }) {
  return (
    <div className="grid grid-cols-[1fr_auto] items-baseline gap-x-4 border-b border-hairline-soft py-3 last:border-b-0">
      <dt className="text-base text-ink-2">{label}</dt>
      <dd className={strong ? 'm-0 text-base font-semibold text-ink tabular-nums' : 'm-0 text-base text-ink tabular-nums'}>{value}</dd>
      {children !== undefined && children !== null && children !== false && <dd className="m-0 col-span-2 mt-1 text-sm text-stone">{children}</dd>}
    </div>
  )
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="flex flex-col">
      <h3 className="mb-1 text-base font-semibold text-ink">{title}</h3>
      <dl className="m-0 flex flex-col">{children}</dl>
    </section>
  )
}

/** The reasons rows were found malformed, most common first, each as the sentence of the catalogue. */
export function malformedLines(reasons: Record<string, number>): Array<{ reason: string; count: number; text: string }> {
  return Object.entries(reasons)
    .filter(([, count]) => count > 0)
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .map(([reason, count]) => ({ reason, count, text: malformedReasonText(reason) }))
}

/** The list of reasons as it is shown under the figure of malformed addresses (null when there are none, so no empty line is made for it). */
export function malformedReasonList(reasons: Record<string, number>): ReactNode {
  const lines = malformedLines(reasons)
  if (lines.length === 0) return null
  return (
    <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
      {lines.map((m) => (
        <li key={m.reason}>
          <span className="tabular-nums">{fmt(m.count)}</span> {m.text}
        </li>
      ))}
    </ul>
  )
}

const VERDICTS = ['valid', 'risky', 'invalid', 'unknown'] as const

function Verdicts({ verdicts }: { verdicts: Record<string, number> }) {
  return (
    <Figure label={t('newjob.preview.fromVerification')} value={fmt(VERDICTS.reduce((n, v) => n + (verdicts[v] ?? 0), 0))}>
      <ul className="m-0 flex list-none flex-wrap gap-x-4 p-0">
        {VERDICTS.map((v) => (
          <li key={v}>
            {resultStateText(v)}: <span className="tabular-nums">{fmt(verdicts[v] ?? 0)}</span>
          </li>
        ))}
      </ul>
    </Figure>
  )
}

export interface PreviewPanelProps {
  job: Job
  preview: Preview
  /** the credits and the entitlement, for the cost of a send (null when they could not be read); the figures that need them are in KeyStats */
  balances?: Balances | null
  /** shown at the end of a verification's figures: the sentence about the outside service */
  disclosure?: ReactNode
}

export function PreviewPanel({ job, preview, disclosure }: PreviewPanelProps) {
  const isVerify = job.module === 'm1'
  const chained = job.source_job_id !== null

  return (
    <Card title={t('newjob.preview.title')}>
      <div className="flex flex-col gap-6">
        <Group title={t('newjob.preview.listTitle')}>
          <Figure label={t('newjob.preview.rows')} value={fmt(preview.rows)} />
          {preview.verdicts !== undefined && <Verdicts verdicts={preview.verdicts} />}
          {/* a verification's malformed rows and its suppressed rows are tiles of the panel; a send has them here, and its missing values are the tile */}
          {!isVerify && (
            <Figure label={t('newjob.preview.malformed')} value={fmt(preview.malformed)}>
              {malformedReasonList(preview.malformed_reasons)}
            </Figure>
          )}
          <Figure label={t('newjob.preview.duplicates')} value={fmt(preview.duplicates)} />
          {(chained || preview.excluded > 0) && <Figure label={t('newjob.preview.excluded')} value={fmt(preview.excluded)} />}
          {!isVerify && (
            <Figure label={t('newjob.preview.unrenderable')} value={fmt(preview.unrenderable)}>
              {preview.unrenderable > 0 ? t('newjob.preview.unrenderableNote') : null}
            </Figure>
          )}
        </Group>

        {chained && (
          <Group title={t('newjob.preview.willTitle')}>
            <Figure label={t('newjob.preview.selected')} value={fmt(preview.selected)} />
          </Group>
        )}
        {preview.units === 0 && <p className="text-sm font-medium text-danger">{t('newjob.preview.nothing')}</p>}

        {preview.metered && (
          <Group title={t('newjob.preview.costTitle')}>
            <Figure label={t('newjob.preview.available')} value={fmt(preview.available)} />
            {preview.shortfall > 0 && (
              <Figure label={t('newjob.preview.shortfall')} value={fmt(preview.shortfall)} strong>
                <span className="font-medium text-danger">{t('newjob.preview.shortfallNext')}</span>
              </Figure>
            )}
          </Group>
        )}

        {disclosure}
      </div>
    </Card>
  )
}
