// Section 2: jobs that are being executed and have made no progress for longer than the limit (the platform's own signal, measured by the database's clock). Metadata only: no
// recipient, template or message. Each job links to its monitoring page.
import { adminModulesApi } from '../../../api/adminModules.ts'
import type { StuckJob } from '../../../api/adminTypesModules.ts'
import { usePolling } from '../../../api/poll.ts'
import { t } from '../../../copy/index.ts'
import { jobStatusText } from '../../../copy/words.ts'
import { Link } from '../../../router.tsx'
import { Button, EmptyState, Pagination, StatusBadge, Table, jobStatusToken, useCursorPager, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { useRemote } from '../../jobs/useRemote.ts'
import { formatCount, formatWhen, moduleShort } from './words.ts'

/** The list is asked again this often while the tab is visible. */
export const STUCK_POLL_MS = 30_000

export function StuckJobsSection() {
  const pager = useCursorPager()
  const list = useRemote((signal) => adminModulesApi.stuckJobs({ cursor: pager.cursor }, { signal }), [pager.cursor])
  usePolling((signal) => list.refresh(signal), STUCK_POLL_MS)

  const page = list.data
  const next = page !== undefined && page.next_cursor !== '' ? page.next_cursor : null

  const columns: Column<StuckJob>[] = [
    {
      key: 'job',
      header: t('admin.modules.stuck.col.job'),
      rowHeader: true,
      cell: (j) => (
        <Link to={`/admin/jobs/${encodeURIComponent(j.id)}`} className="font-mono text-sm break-all">
          {j.id}
        </Link>
      ),
    },
    { key: 'user', header: t('admin.modules.stuck.col.user'), cell: (j) => <span className="break-all">{j.user.email}</span> },
    { key: 'module', header: t('admin.modules.stuck.col.module'), cell: (j) => moduleShort(j.module) },
    { key: 'status', header: t('admin.modules.stuck.col.status'), cell: (j) => <StatusBadge status={jobStatusToken(j.status)} label={jobStatusText(j.status)} /> },
    { key: 'idle', header: t('admin.modules.stuck.col.idle'), align: 'right', cell: (j) => t('admin.modules.stuck.idle', { minutes: formatCount(j.idle_minutes) }) },
    {
      key: 'flagged',
      header: t('admin.modules.stuck.col.flagged'),
      cell: (j) =>
        j.engine_flagged_at === null ? (
          <StatusBadge status="unknown" label={t('admin.modules.stuck.notFlagged')} />
        ) : (
          <span>
            <StatusBadge status="risky" label={t('common.yes')} />
            <span className="ml-2 text-sm text-fg-muted">{formatWhen(j.engine_flagged_at)}</span>
          </span>
        ),
    },
  ]

  return (
    <section aria-labelledby="modules-stuck-h" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="modules-stuck-h" className="text-xl font-semibold text-fg">
            {t('admin.modules.stuck.title')}
          </h2>
          {page !== undefined && <p className="mt-1 max-w-prose text-base text-fg-muted">{t('admin.modules.stuck.threshold', { minutes: formatCount(page.threshold_minutes) })}</p>}
        </div>
        <Button onClick={list.retry} busy={list.loading}>
          {t('admin.modules.refresh')}
        </Button>
      </div>
      {list.error !== null ? (
        <ErrorNotice error={list.error} onRetry={list.retry} />
      ) : (
        <>
          <Table
            caption={t('admin.modules.stuck.caption')}
            columns={columns}
            rows={page?.items ?? []}
            rowKey={(j) => j.id}
            rowTestId={(j) => `admin-stuck-row-${j.id}`}
            loading={list.loading && page === undefined}
            empty={<EmptyState title={t('admin.modules.stuck.empty.title')} description={t('admin.modules.stuck.empty.body')} />}
          />
          <Pagination page={pager.page} hasPrevious={pager.hasPrevious} hasNext={next !== null} onPrevious={pager.goPrevious} onNext={() => pager.goNext(next)} busy={list.loading} />
        </>
      )}
    </section>
  )
}
