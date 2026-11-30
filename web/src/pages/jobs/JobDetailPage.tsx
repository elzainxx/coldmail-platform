// /jobs/:id: one job. At the top the way back, the meta line (kind, when it finished, how many addresses), the title and the CSV of the results; then what is happening now, the controls its state
// allows, the results (four tiles and the table) and its history in words. While a job is on its way its summary comes first (its status, its progress and its controls are what the user came for);
// once it is over the results come first and the summary follows them.
// The job is asked for again every 3 seconds while its items move, every 15 while it waits (api/poll.ts stops all of it with the tab), and a finished job is read once.
import type { ReactNode } from 'react'
import { jobsApi } from '../../api/endpoints.ts'
import { usePolling } from '../../api/poll.ts'
import type { Job } from '../../api/types.ts'
import { maybeT, t } from '../../copy/index.ts'
import { jobStatusText } from '../../copy/words.ts'
import { Link, pathFor, useRoute } from '../../router.tsx'
import { Button, buttonClass, Card, PageHeader, Spinner, StatusBadge, jobStatusToken } from '../../ui/index.ts'
import { ErrorNotice } from './ErrorNotice.tsx'
import { addressCountText, continuePath, creditsText, daysBetween, daysText, formatDateTime, isLive, isNotStarted, isWorking, jobName, kindText } from './format.ts'
import { JobControlsBar } from './JobControlsBar.tsx'
import { JobHistory } from './JobHistory.tsx'
import { JobProgress } from './JobProgress.tsx'
import { ResultsSection } from './ResultsSection.tsx'
import { useCsvDownload } from './useCsvDownload.ts'
import { IDLE_POLL_MS, LIVE_POLL_MS, useRemote, type Remote } from './useRemote.ts'

/** The sentence of "what is happening now": by the job's status, its kind and where a pause began. */
export function nowText(job: Job): string {
  switch (job.status) {
    case 'scheduled': {
      const date = formatDateTime(job.scheduled_start)
      return date === '' ? t('jobs.now.scheduled.noDate') : t('jobs.now.scheduled', { date })
    }
    case 'running':
      return job.module === 'm1' ? t('jobs.now.running.m1') : t('jobs.now.running.send')
    case 'paused':
      return job.paused_from === 'scheduled' ? t('jobs.now.paused.scheduled') : t('jobs.now.paused.running')
    default:
      return maybeT(`jobs.now.${job.status}`) ?? t('jobs.now.other')
  }
}

/** The one calm sentence that says why the template and the extra columns are gone; null while they are still kept. */
export function clearedText(job: Job): string | null {
  if (job.content_cleared_at === null || job.content_cleared_at === undefined) return null
  const after = daysText(daysBetween(job.finished_at, job.content_cleared_at))
  return job.module === 'm1' ? t('jobs.cleared.verify', { after }) : t('jobs.cleared.send', { after })
}

/** The line above the title: "Verification · Finished Dec 1, 2026, 9:10 AM · 1,204 addresses". The date is the one that says where the job is (finished, else started, else created). */
export function metaText(job: Job): string {
  const finished = formatDateTime(job.finished_at)
  const started = formatDateTime(job.started_at)
  const created = formatDateTime(job.created_at)
  const when =
    finished !== '' ? t('jobs.meta.finished', { date: finished }) : started !== '' ? t('jobs.meta.started', { date: started }) : created !== '' ? t('jobs.meta.created', { date: created }) : ''
  return [kindText(job.module), when, addressCountText(job)].filter((part) => part !== '').join(' · ')
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5 sm:flex-row sm:gap-4">
      <dt className="text-stone sm:w-48 sm:shrink-0">{label}</dt>
      <dd className="min-w-0 break-words text-ink">{children}</dd>
    </div>
  )
}

function Dated({ iso }: { iso: string | null }) {
  return iso === null ? null : <time dateTime={iso}>{formatDateTime(iso)}</time>
}

function Summary({ job, remote }: { job: Job; remote: Remote<Job> }) {
  const cleared = clearedText(job)
  const subject = job.content?.subject
  const showCredits = isLive(job.status) && job.preview !== null && job.preview.metered && job.preview.credits > 0
  return (
    <Card title={t('jobs.detail.summary')}>
      <div className="flex flex-col gap-6">
        <div className="flex flex-col gap-3">
          <span data-testid={`job-status-${job.id}`} className="self-start">
            <StatusBadge status={jobStatusToken(job.status)} label={jobStatusText(job.status)} />
          </span>
          <p aria-live="polite" className="text-base text-ink-2">
            {nowText(job)}
          </p>
          <JobProgress job={job} />
        </div>
        {isNotStarted(job.status) ? (
          <div className="flex flex-col items-start gap-2">
            <p className="font-medium text-ink">{t('jobs.continue.title')}</p>
            <p className="text-stone">{t('jobs.continue.body')}</p>
            <Link to={continuePath(job)} className={buttonClass('primary')}>
              {t('jobs.continue.link')}
            </Link>
          </div>
        ) : (
          <JobControlsBar job={job} remote={remote} />
        )}
        <dl className="flex flex-col gap-2 border-t border-hairline-soft pt-6 text-base">
          <Field label={t('jobs.field.kind')}>{kindText(job.module)}</Field>
          <Field label={t('jobs.field.addresses')}>{addressCountText(job)}</Field>
          {showCredits && <Field label={t('jobs.field.credits')}>{creditsText(job.preview?.credits ?? 0)}</Field>}
          {typeof subject === 'string' && subject !== '' && cleared === null && <Field label={t('jobs.field.subject')}>{subject}</Field>}
          {job.source_job_id !== null && (
            <Field label={t('jobs.field.source')}>
              <Link to={pathFor('/jobs/:id', { id: job.source_job_id })}>{t('jobs.field.sourceLink')}</Link>
            </Field>
          )}
          <Field label={t('jobs.field.created')}>
            <Dated iso={job.created_at} />
          </Field>
          {job.scheduled_start !== null && job.started_at === null && (
            <Field label={t('jobs.field.scheduled')}>
              <Dated iso={job.scheduled_start} />
            </Field>
          )}
          {job.started_at !== null && (
            <Field label={t('jobs.field.started')}>
              <Dated iso={job.started_at} />
            </Field>
          )}
          {job.finished_at !== null && (
            <Field label={t('jobs.field.finished')}>
              <Dated iso={job.finished_at} />
            </Field>
          )}
        </dl>
        {cleared !== null && <p className="text-sm text-stone">{cleared}</p>}
      </div>
    </Card>
  )
}

function JobBody({ job, remote }: { job: Job; remote: Remote<Job> }) {
  const started = !isNotStarted(job.status)
  const live = isLive(job.status)
  const summary = <Summary job={job} remote={remote} />
  // Three fixed places, so the results section keeps its state when the job ends and the summary moves below it: a job that is on its way (or not started) shows its summary first, a job that is over last.
  return (
    <div className="flex flex-col gap-section">
      {(live || !started) && summary}
      {started && <ResultsSection job={job} />}
      {started && !live && summary}
      <JobHistory job={job} />
    </div>
  )
}

function JobDetail({ id }: { id: string }) {
  const remote = useRemote(async (signal) => (await jobsApi.get(id, { signal })).job, [id])
  const job = remote.data
  const csv = useCsvDownload(job)
  // 3 seconds while its items move, 15 while it waits (for its start, or to be resumed), and not at all once it is over or was never started
  usePolling((signal) => remote.refresh(signal), job !== undefined && isWorking(job.status) ? LIVE_POLL_MS : IDLE_POLL_MS, { enabled: job !== undefined && isLive(job.status) })
  // The file is the results of a job that was started: a draft has none, so it has no button.
  const hasResults = job !== undefined && !isNotStarted(job.status)

  return (
    <div>
      <PageHeader
        back={
          <Link to="/jobs">
            <span aria-hidden="true" className="mr-1.5">
              &larr;
            </span>
            {t('jobs.detail.back')}
          </Link>
        }
        meta={job === undefined ? undefined : metaText(job)}
        title={t('jobs.detail.title')}
        description={job === undefined ? undefined : jobName(job)}
        actions={
          hasResults ? (
            <Button onClick={() => void csv.download()} busy={csv.downloading}>
              {t('jobs.csv.button')}
            </Button>
          ) : undefined
        }
      />
      <div className="flex flex-col gap-section">
        {csv.error !== null && <ErrorNotice error={csv.error} />}
        {remote.error !== null && <ErrorNotice error={remote.error} onRetry={remote.retry} />}
        {job === undefined && remote.error === null && <Spinner />}
        {job !== undefined && <JobBody job={job} remote={remote} />}
      </div>
    </div>
  )
}

export function JobDetailPage() {
  const { params } = useRoute()
  const id = params['id'] ?? ''
  // keyed by the id: another job's page starts from nothing, whatever the router reused
  return <JobDetail key={id} id={id} />
}
