// /admin/jobs: the jobs of ALL users, newest first, as a live table. It asks again every 3 seconds while the tab is visible (api/poll.ts stops it with the tab and asks at once when the tab
// comes back), pages with the platform's keyset cursor, and filters by user (an address part, or the id the users screens link with `?user_id=`), module and status. The list is metadata
// (no address of a job's rows, no template): reading it writes no audit row. A job's page is one click away.
import { useState, type FormEvent } from 'react'
import { adminMonitorApi, hasNextPage } from '../../../api/adminMonitor.ts'
import type { AdminJob } from '../../../api/adminTypesMonitor.ts'
import { usePolling } from '../../../api/poll.ts'
import { t } from '../../../copy/index.ts'
import { jobStatusText } from '../../../copy/words.ts'
import { Link, pathFor, useSearchParams } from '../../../router.tsx'
import { Button, EmptyState, FormField, PageHeader, Pagination, Select, StatusBadge, Table, TextInput, jobStatusToken, useCursorPager, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { LIVE_POLL_MS, useRemote } from '../../jobs/useRemote.ts'
import { formatDateTime, kindLabel, moduleLabel, progressText, shortId } from './format.ts'

const MODULES = ['m1', 'm2', 'm3'] as const
/** `active` is the platform's own word for scheduled, running, paused and cancelling; the rest are the lifecycle's statuses. */
const STATUSES = ['active', 'draft', 'previewed', 'confirmed', 'scheduled', 'running', 'paused', 'cancelling', 'completing', 'succeeded', 'cancelled', 'expired', 'failed'] as const

const columns: readonly Column<AdminJob>[] = [
  {
    key: 'id',
    header: t('admin.monitor.jobs.id'),
    rowHeader: true,
    cell: (job) => (
      <Link to={pathFor('/admin/jobs/:id', { id: job.id })} aria-label={t('admin.monitor.jobs.open', { id: shortId(job.id) })} className="font-mono text-sm">
        {shortId(job.id)}
      </Link>
    ),
  },
  { key: 'user', header: t('admin.monitor.jobs.user'), cell: (job) => <span className="break-all">{job.user.email}</span> },
  { key: 'module', header: t('admin.monitor.jobs.module'), cell: (job) => moduleLabel(job.module) },
  { key: 'kind', header: t('admin.monitor.jobs.kind'), cell: (job) => kindLabel(job.kind) },
  {
    key: 'status',
    header: t('admin.monitor.jobs.status'),
    cell: (job) => (
      <span data-testid={`admin-job-status-${job.id}`}>
        <StatusBadge status={jobStatusToken(job.status)} label={jobStatusText(job.status)} />
      </span>
    ),
  },
  { key: 'progress', header: t('admin.monitor.jobs.progress'), align: 'right', cell: (job) => progressText(job.counts) },
  { key: 'created', header: t('admin.monitor.jobs.created'), cell: (job) => <time dateTime={job.created_at}>{formatDateTime(job.created_at)}</time> },
  { key: 'updated', header: t('admin.monitor.jobs.updated'), cell: (job) => <time dateTime={job.updated_at}>{formatDateTime(job.updated_at)}</time> },
]

interface Filters {
  userId: string
  q: string
  module: string
  status: string
}

/** The table and its pager. Keyed by the filters in the address bar: a change of filter (the form, a link, the back button) starts it again from the first page. */
function JobsTable({ filters, filtered }: { filters: Filters; filtered: boolean }) {
  const pager = useCursorPager()
  const list = useRemote(
    (signal) => adminMonitorApi.list({ user_id: filters.userId, q: filters.q, module: filters.module, status: filters.status, cursor: pager.cursor }, { signal }),
    [pager.cursor],
  )
  usePolling((signal) => list.refresh(signal), LIVE_POLL_MS)

  if (list.error !== null) return <ErrorNotice error={list.error} onRetry={list.retry} />
  const hasNext = hasNextPage(list.data)
  return (
    <div className="flex flex-col gap-4">
      <Table
        caption={t('admin.monitor.jobs.caption')}
        captionHidden
        columns={columns}
        rows={list.data?.jobs ?? []}
        rowKey={(job) => job.id}
        rowTestId={(job) => `admin-job-row-${job.id}`}
        loading={list.loading}
        empty={<EmptyState title={t(filtered ? 'admin.monitor.jobs.empty.filtered' : 'admin.monitor.jobs.empty.title')} description={t('admin.monitor.jobs.empty.body')} />}
      />
      {(pager.hasPrevious || hasNext) && (
        <Pagination
          page={pager.page}
          hasPrevious={pager.hasPrevious}
          hasNext={hasNext}
          busy={list.loading}
          onPrevious={pager.goPrevious}
          onNext={() => pager.goNext(list.data?.next_cursor ?? null)}
        />
      )}
    </div>
  )
}

/** The filter form. It holds the pending choice; the address bar is what the table shows (so a link, a reload and the back button all work). Keyed by the address bar's filters, it starts from them again whenever they change. */
function FilterForm({ filters, filtered }: { filters: Filters; filtered: boolean }) {
  const [, setSearch] = useSearchParams()
  const [draft, setDraft] = useState({ q: filters.q, module: filters.module, status: filters.status })

  const apply = (e: FormEvent) => {
    e.preventDefault()
    setSearch({ q: draft.q.trim(), module: draft.module, status: draft.status })
  }
  const clear = () => setSearch({ q: null, module: null, status: null, user_id: null })

  return (
    <form onSubmit={apply} role="search" aria-label={t('admin.monitor.jobs.filters')} className="flex flex-wrap items-end gap-4 rounded-card bg-surface p-card hairline-ring">
      <FormField label={t('admin.monitor.jobs.filter.user')} hint={t('admin.monitor.jobs.filter.userHint')} className="w-full sm:w-72">
        <TextInput value={draft.q} onChange={(e) => setDraft((d) => ({ ...d, q: e.target.value }))} autoComplete="off" />
      </FormField>
      <FormField label={t('admin.monitor.jobs.filter.module')} className="w-full sm:w-48">
        <Select value={draft.module} onChange={(e) => setDraft((d) => ({ ...d, module: e.target.value }))}>
          <option value="">{t('admin.monitor.jobs.filter.any')}</option>
          {MODULES.map((m) => (
            <option key={m} value={m}>
              {moduleLabel(m)}
            </option>
          ))}
        </Select>
      </FormField>
      <FormField label={t('admin.monitor.jobs.filter.status')} className="w-full sm:w-48">
        <Select value={draft.status} onChange={(e) => setDraft((d) => ({ ...d, status: e.target.value }))}>
          <option value="">{t('admin.monitor.jobs.filter.any')}</option>
          {STATUSES.map((s) => (
            <option key={s} value={s}>
              {s === 'active' ? t('admin.monitor.jobs.filter.active') : jobStatusText(s)}
            </option>
          ))}
        </Select>
      </FormField>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" variant="primary">
          {t('admin.monitor.jobs.filter.apply')}
        </Button>
        <Button onClick={clear} disabled={!filtered}>
          {t('admin.monitor.jobs.filter.clear')}
        </Button>
      </div>
    </form>
  )
}

export function AdminJobsPage() {
  const [query] = useSearchParams()
  const filters: Filters = { userId: query.get('user_id') ?? '', q: query.get('q') ?? '', module: query.get('module') ?? '', status: query.get('status') ?? '' }
  const filtered = Object.values(filters).some((v) => v !== '')
  const key = [filters.userId, filters.q, filters.module, filters.status].join('|')
  return (
    <div>
      <PageHeader title={t('admin.monitor.jobs.title')} description={t('admin.monitor.jobs.intro')} />
      <div className="flex flex-col gap-6">
        <FilterForm key={`form|${key}`} filters={filters} filtered={filtered} />
        <div className="flex flex-col gap-1">
          {filters.userId !== '' && <p className="text-sm text-stone">{t('admin.monitor.jobs.oneUser', { id: shortId(filters.userId) })}</p>}
          <p className="text-xs text-stone">{t('admin.monitor.jobs.live')}</p>
        </div>
        <JobsTable key={`table|${key}`} filters={filters} filtered={filtered} />
      </div>
    </div>
  )
}
