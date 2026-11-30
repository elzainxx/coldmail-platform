// The calm banner a job screen shows while new work is paused for the job's kind (Phase 8). It says what the customer can still do and that nothing is lost; it never says why, who or which
// switch. A polite status region, no animation, no dialog. `kind` is the sentence: preparing a job (Start is off), a paused job (Resume is off), a job that waits to start, a job that runs.
import { t } from '../../copy/index.ts'

export type HaltedKind = 'prepare' | 'resume' | 'waiting' | 'running'

export function HaltedNotice({ kind, id }: { kind: HaltedKind; id?: string }) {
  return (
    <div role="status" id={id} data-testid="halted-banner" className="rounded-panel bg-status-risky-bg px-4 py-3 text-sm text-status-risky">
      <p className="font-medium">{t('jobs.halted.title')}</p>
      <p>{t(`jobs.halted.${kind}`)}</p>
    </div>
  )
}
