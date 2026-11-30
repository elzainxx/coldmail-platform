// /admin/jobs/:id: one job of any user. Its metadata (status, dates, counts, history) is not content and is read freely (and asked for again by itself while the job moves); what IS content
// (the recipients and outcomes, the template, a rendered message) is in three sections, each behind a button that says the viewing is recorded (ContentSections.tsx). The administrator
// may act for the user (pause, resume, cancel) or view the app as that user, read-only.
import type { ReactNode } from 'react'
import { adminMonitorApi } from '../../../api/adminMonitor.ts'
import type { AdminJob, AdminJobDetail, AdminJobEvent } from '../../../api/adminTypesMonitor.ts'
import { usePolling } from '../../../api/poll.ts'
import { t } from '../../../copy/index.ts'
import { jobStatusText } from '../../../copy/words.ts'
import { Link, pathFor, useRoute } from '../../../router.tsx'
import { Card, PageHeader, Spinner, StatusBadge, Table, jobStatusToken, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { IDLE_POLL_MS, LIVE_POLL_MS, useRemote, type Remote } from '../../jobs/useRemote.ts'
import { RecipientsSection, TemplateSection } from './ContentSections.tsx'
import {
  actorLabel,
  eventKindLabel,
  formatDateTime,
  formatNumber,
  isLive,
  isWorking,
  kindLabel,
  mergeJob,
  moduleLabel,
  outcomeLabel,
  shortId,
} from './format.ts'
import { JobActions } from './JobActions.tsx'
import { ViewAsUserButton } from './ViewAsUserButton.tsx'

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5 py-2.5 sm:flex-row sm:gap-4">
      <dt className="text-sm text-stone sm:w-52 sm:shrink-0">{label}</dt>
      <dd className="min-w-0 text-base break-words text-ink tabular-nums">{children}</dd>
    </div>
  )
}

function When({ iso }: { iso: string | null }) {
  return iso === null ? <span className="text-stone">{t('admin.monitor.job.never')}</span> : <time dateTime={iso}>{formatDateTime(iso)}</time>
}

function Counts({ job }: { job: AdminJob }) {
  const c = job.counts
  const states = Object.entries(c.by_state ?? {}).sort(([a], [b]) => a.localeCompare(b))
  return (
    <Card title={t('admin.monitor.job.counts')}>
      <dl className="flex flex-col divide-y divide-hairline-soft">
        <Field label={t('admin.monitor.job.rows')}>{formatNumber(c.rows)}</Field>
        <Field label={t('admin.monitor.job.units')}>{formatNumber(c.units)}</Field>
        <Field label={t('admin.monitor.job.results')}>
          {formatNumber(c.results)}
          {c.results_capped && <span className="ml-2 text-sm text-stone">{t('admin.monitor.job.capped')}</span>}
        </Field>
        {c.charged !== undefined && <Field label={t('admin.monitor.job.charged')}>{formatNumber(c.charged)}</Field>}
        {c.by_state !== undefined && (
          <Field label={t('admin.monitor.job.byState')}>
            {states.length === 0 ? (
              <span className="text-stone">{t('admin.monitor.job.noResults')}</span>
            ) : (
              <ul className="flex flex-col gap-0.5">
                {states.map(([state, n]) => (
                  <li key={state}>{t('admin.monitor.job.stateCount', { state: outcomeLabel(state), n: formatNumber(n) })}</li>
                ))}
              </ul>
            )}
          </Field>
        )}
      </dl>
    </Card>
  )
}

function Summary({ job }: { job: AdminJob }) {
  return (
    <Card title={t('admin.monitor.job.summary')}>
      <dl className="flex flex-col divide-y divide-hairline-soft">
        <Field label={t('admin.monitor.job.status')}>
          <span data-testid={`admin-job-status-${job.id}`}>
            <StatusBadge status={jobStatusToken(job.status)} label={jobStatusText(job.status)} />
          </span>
          {job.status === 'paused' && job.paused_from !== null && (
            <span className="ml-2 text-sm text-stone">{t('admin.monitor.job.pausedFrom', { status: jobStatusText(job.paused_from) })}</span>
          )}
        </Field>
        <Field label={t('admin.monitor.job.user')}>
          <Link to={pathFor('/admin/jobs', {}, { user_id: job.user.id })}>{job.user.email}</Link>
        </Field>
        <Field label={t('admin.monitor.job.id')}>
          <span className="font-mono text-sm break-all">{job.id}</span>
        </Field>
        <Field label={t('admin.monitor.job.module')}>{moduleLabel(job.module)}</Field>
        <Field label={t('admin.monitor.job.kind')}>{kindLabel(job.kind)}</Field>
        <Field label={t('admin.monitor.job.created')}>
          <When iso={job.created_at} />
        </Field>
        <Field label={t('admin.monitor.job.confirmed')}>
          <When iso={job.confirmed_at} />
        </Field>
        {job.scheduled_start !== null && (
          <Field label={t('admin.monitor.job.scheduled')}>
            <When iso={job.scheduled_start} />
          </Field>
        )}
        <Field label={t('admin.monitor.job.started')}>
          <When iso={job.started_at} />
        </Field>
        <Field label={t('admin.monitor.job.finished')}>
          <When iso={job.finished_at} />
        </Field>
        {job.cancel_requested_at !== null && (
          <Field label={t('admin.monitor.job.cancelRequested')}>
            <When iso={job.cancel_requested_at} />
          </Field>
        )}
        <Field label={t('admin.monitor.job.contentCleared')}>
          <When iso={job.content_cleared_at} />
        </Field>
        <Field label={t('admin.monitor.job.updated')}>
          <When iso={job.updated_at} />
        </Field>
      </dl>
    </Card>
  )
}

const eventColumns: readonly Column<AdminJobEvent>[] = [
  { key: 'when', header: t('admin.monitor.events.when'), rowHeader: true, cell: (e) => <time dateTime={e.created_at}>{formatDateTime(e.created_at)}</time> },
  { key: 'kind', header: t('admin.monitor.events.kind'), cell: (e) => eventKindLabel(e.kind) },
  {
    key: 'move',
    header: t('admin.monitor.events.move'),
    cell: (e) =>
      e.from_status === null || e.to_status === null ? null : t('admin.monitor.events.moveText', { from: jobStatusText(e.from_status), to: jobStatusText(e.to_status) }),
  },
  { key: 'by', header: t('admin.monitor.events.by'), cell: (e) => actorLabel(e) },
]

function History({ detail }: { detail: AdminJobDetail }) {
  return (
    <Card title={t('admin.monitor.events.title')}>
      <div className="flex flex-col gap-3">
        <Table
          caption={t('admin.monitor.events.caption')}
          captionHidden
          columns={eventColumns}
          rows={detail.events}
          rowKey={(e) => String(e.id)}
          empty={<p className="text-stone">{t('admin.monitor.events.empty')}</p>}
          maxHeightClass="max-h-[40vh]"
        />
        {detail.events_truncated && <p className="text-sm text-stone">{t('admin.monitor.events.truncated')}</p>}
      </div>
    </Card>
  )
}

function JobBody({ detail, remote }: { detail: AdminJobDetail; remote: Remote<AdminJobDetail> }) {
  const job = detail.job
  const onMoved = (moved: AdminJob) => {
    remote.replace({ ...detail, job: mergeJob(job, moved) })
    void remote.refresh() // the move wrote an event: read the whole job again
  }
  return (
    <div className="flex flex-col gap-section">
      <div className="grid items-start gap-6 lg:grid-cols-2">
        <Summary job={job} />
        <Counts job={job} />
      </div>
      <Card title={t('admin.monitor.act.title')}>
        <JobActions job={job} onMoved={onMoved} />
      </Card>
      <RecipientsSection job={job} />
      <TemplateSection job={job} />
      <History detail={detail} />
    </div>
  )
}

function JobDetail({ id }: { id: string }) {
  const remote = useRemote((signal) => adminMonitorApi.get(id, { signal }), [id])
  const detail = remote.data
  const job = detail?.job
  // 3 seconds while its items move, 15 while it waits, and not at all once it is over (the same rhythm as the user's own page)
  usePolling((signal) => remote.refresh(signal), job !== undefined && isWorking(job.status) ? LIVE_POLL_MS : IDLE_POLL_MS, { enabled: job !== undefined && isLive(job.status) })

  return (
    <div>
      <PageHeader
        title={t('admin.monitor.job.title')}
        description={job === undefined ? undefined : t('admin.monitor.job.description', { id: shortId(job.id), email: job.user.email })}
        back={<Link to="/admin/jobs">{t('admin.monitor.job.back')}</Link>}
        actions={job !== undefined ? <ViewAsUserButton userId={job.user.id} email={job.user.email} /> : undefined}
      />
      <div className="flex flex-col gap-6">
        {remote.error !== null && <ErrorNotice error={remote.error} onRetry={remote.retry} />}
        {detail === undefined && remote.error === null && <Spinner />}
        {detail !== undefined && <JobBody detail={detail} remote={remote} />}
      </div>
    </div>
  )
}

export function AdminJobPage() {
  const { params } = useRoute()
  const id = params['id'] ?? ''
  // keyed by the id: another job's page starts from nothing, whatever the router reused (and so no content section carries over from one job to the next)
  return <JobDetail key={id} id={id} />
}
