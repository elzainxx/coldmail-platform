// The four tiles above the results of a job: what the results on the page add up to. A verification job has its four verdicts (valid, risky, invalid, unknown); a send job has what came of
// each message (sent, bounced, failed) and the rows that were left out before sending (skipped). The counts are of the results the page has loaded, never a number of the API's own (it has
// no total of a job's results), and each tile says what its count means in one line.
import type { JobResult } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { resultStateText } from '../../copy/words.ts'
import type { StatusToken } from '../../ui/index.ts'

export interface Tile {
  /** which tile: the state it counts, or `skipped` */
  key: 'valid' | 'risky' | 'invalid' | 'unknown' | 'sent' | 'bounced' | 'failed' | 'skipped'
  /** the colour of its dot (the word beside it is the label) */
  status: StatusToken
  /** the word */
  label: string
  /** the one line that says what the count means */
  meaning: string
  count: number
}

/** The states that mean a message that should have gone out did not, through a fault (not a row that was left out on purpose). */
const FAILED_STATES: ReadonlySet<string> = new Set(['failed', 'infrastructure_failure', 'pool_exhausted', 'smtp_login_rejected'])

/** The four tiles of a job of this kind, counted from these results. The module is the job's (`m1` is a verification; any other is a send). */
export function tilesFor(module: string, results: readonly Pick<JobResult, 'state'>[]): Tile[] {
  const count = (test: (state: string) => boolean): number => results.filter((r) => test(r.state)).length
  if (module === 'm1') {
    return [
      { key: 'valid', status: 'valid', label: resultStateText('valid'), meaning: t('jobs.tile.valid'), count: count((s) => s === 'valid') },
      { key: 'risky', status: 'risky', label: resultStateText('risky'), meaning: t('jobs.tile.risky'), count: count((s) => s === 'risky') },
      { key: 'invalid', status: 'invalid', label: resultStateText('invalid'), meaning: t('jobs.tile.invalid'), count: count((s) => s === 'invalid') },
      { key: 'unknown', status: 'unknown', label: resultStateText('unknown'), meaning: t('jobs.tile.unknown'), count: count((s) => s === 'unknown') },
    ]
  }
  return [
    { key: 'sent', status: 'sent', label: resultStateText('sent'), meaning: t('jobs.tile.sent'), count: count((s) => s === 'sent') },
    { key: 'bounced', status: 'bounced', label: resultStateText('bounced'), meaning: t('jobs.tile.bounced'), count: count((s) => s === 'bounced') },
    { key: 'failed', status: 'failed', label: resultStateText('failed'), meaning: t('jobs.tile.failed'), count: count((s) => FAILED_STATES.has(s)) },
    // everything else did not go out: left out by a rule (a repeat, a suppression, a missing value) or stopped (cancelled, expired)
    { key: 'skipped', status: 'unknown', label: t('jobs.tile.skippedWord'), meaning: t('jobs.tile.skipped'), count: count((s) => s !== 'sent' && s !== 'bounced' && !FAILED_STATES.has(s)) },
  ]
}
