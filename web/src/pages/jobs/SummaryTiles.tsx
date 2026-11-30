// The four tiles above the results table: a dot and the word, a serif count, one line of what it means. The dot is decorative: the word is always beside it.
import type { JobResult } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { Stat } from '../../ui/index.ts'
import { formatNumber } from './format.ts'
import { tilesFor } from './tiles.ts'

export interface SummaryTilesProps {
  module: string
  /** the results the page has loaded (the whole page, whatever the filter says) */
  results: readonly Pick<JobResult, 'state'>[]
  /** the job has more results than this page holds: the counts say so */
  partial: boolean
}

export function SummaryTiles({ module, results, partial }: SummaryTilesProps) {
  return (
    <div className="flex flex-col gap-3">
      <div role="group" aria-label={t('jobs.tiles.label')} className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {tilesFor(module, results).map((tile) => (
          <div key={tile.key} className="min-w-0 rounded-card bg-surface p-card hairline-ring">
            <Stat label={tile.label} value={formatNumber(tile.count)} hint={tile.meaning} status={tile.status} size="sm" />
          </div>
        ))}
      </div>
      {partial && <p className="text-sm text-stone">{t('jobs.tiles.pageNote')}</p>}
    </div>
  )
}
