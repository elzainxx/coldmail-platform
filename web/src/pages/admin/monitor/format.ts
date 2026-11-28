// The words and numbers of the monitoring screens. Every sentence is in copy/adminMonitor.ts; an unknown word of the API is never shown as it is.
import type { AdminJob, AdminJobCounts, AdminJobEvent } from '../../../api/adminTypesMonitor.ts'
import { maybeT, t } from '../../../copy/index.ts'
import { formatNumber } from '../../jobs/format.ts'

export { formatDateTime, formatNumber, isFinal, isLive, isWorking } from '../../jobs/format.ts'

/** The first eight characters of an id: enough to tell two jobs apart on a screen (the full id is in the address of the job's page). */
export function shortId(id: string): string {
  return id.slice(0, 8)
}

/** "Module 1 (verify)", "Module 2 (our servers)"; an unknown module is "Other". */
export function moduleLabel(module: string): string {
  return maybeT(`admin.monitor.module.${module}`) ?? t('admin.monitor.module.other')
}

/** "Verify" or "Send"; an unknown kind is "Other". */
export function kindLabel(kind: string): string {
  return maybeT(`admin.monitor.kind.${kind}`) ?? t('admin.monitor.kind.other')
}

/** What became of a line: the module's or the platform's word, or "Not processed yet" while it has no result. A word nobody has a line for is "Other", never the word. */
export function outcomeLabel(outcome: string): string {
  return maybeT(`admin.monitor.outcome.${outcome}`) ?? maybeT(`common.resultState.${outcome}`) ?? t('common.resultState.other')
}

/** The charge table's word for a line; nothing for a line with no decision yet. */
export function decisionLabel(decision: string | null): string {
  if (decision === null) return t('admin.monitor.decision.none')
  return maybeT(`admin.monitor.decision.${decision}`) ?? t('common.resultState.other')
}

/** "12 of 40", "10,000+ of 40,000" when the count stopped at its cap, "12" for a job whose size is not known (it has no preview). */
export function progressText(counts: Pick<AdminJobCounts, 'rows' | 'results' | 'results_capped'>): string {
  const done = formatNumber(counts.results)
  if (counts.rows > 0) return t(counts.results_capped ? 'admin.monitor.progress.ofCapped' : 'admin.monitor.progress.of', { done, total: formatNumber(counts.rows) })
  return t(counts.results_capped ? 'admin.monitor.progress.onlyCapped' : 'admin.monitor.progress.only', { done })
}

/** Who made a move of a job's history. */
export function actorLabel(event: Pick<AdminJobEvent, 'actor_kind' | 'acting_admin'>): string {
  if (event.actor_kind === 'admin') {
    return event.acting_admin === null ? t('admin.monitor.event.by.adminUnknown') : t('admin.monitor.event.by.admin', { name: event.acting_admin.display_name })
  }
  return maybeT(`admin.monitor.event.by.${event.actor_kind}`) ?? t('admin.monitor.event.by.other')
}

/** The kind of an event of a job's history. */
export function eventKindLabel(kind: string): string {
  return maybeT(`admin.monitor.event.kind.${kind}`) ?? t('admin.monitor.event.kind.other')
}

/** The moves an administrator may ask of a job in this state. The platform decides all the same (a refusal is a conflict with its own words); this only keeps the buttons to what can work. */
export function actionsFor(job: Pick<AdminJob, 'module' | 'status'>): { pause: boolean; resume: boolean; cancel: boolean } {
  switch (job.status) {
    case 'confirmed':
      return { pause: false, resume: false, cancel: true }
    case 'scheduled':
      return { pause: true, resume: false, cancel: true }
    case 'running':
      // a verification job has no pause (the module cannot hold one): the platform would answer that no
      return { pause: job.module !== 'm1', resume: false, cancel: true }
    case 'paused':
      return { pause: false, resume: true, cancel: true }
    default:
      return { pause: false, resume: false, cancel: false }
  }
}

/** The job as a move answered it, laid over what the detail page knew: the answer is the summary (no by_state, no charged), so those two are kept until the next read. */
export function mergeJob(old: AdminJob, answered: AdminJob): AdminJob {
  return { ...old, ...answered, counts: { ...old.counts, ...answered.counts } }
}
