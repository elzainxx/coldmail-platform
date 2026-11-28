// "Module 3 sync": for each user module 3 has been told about, what the platform WANTS module 3 to be against what it was last SEEN as, and whether the two are in step (the platform's own
// definition: module 3 was seen in the wanted state at the wanted version). By default only the users that are NOT in step (GET /v1/admin/m3/sync?only=diverged).
import { useEffect, useState } from 'react'
import { adminUsersApi } from '../../../api/adminUsers.ts'
import { hasMore, type M3SyncRow } from '../../../api/adminTypesUsers.ts'
import { isAbortError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { pathFor, Link } from '../../../router.tsx'
import { Button, Card, Checkbox, EmptyState, Pagination, StatusBadge, Table, useCursorPager, type Column } from '../../../ui/index.ts'
import { FailureNote } from '../../suppressions/Failure.tsx'
import { adminFailureOf, type AdminFailure } from './adminForm.tsx'
import { formatDateTime, m3Word, m3WordToken } from './words.ts'

export function M3SyncSection() {
  const pager = useCursorPager()
  const [onlyDiverged, setOnlyDiverged] = useState(true)
  const [rows, setRows] = useState<M3SyncRow[]>([])
  const [next, setNext] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState<AdminFailure | null>(null)
  const [reloadKey, setReloadKey] = useState(0)
  const { reset } = pager

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    adminUsersApi.m3Sync({ ...(onlyDiverged ? { only: 'diverged' as const } : {}), cursor: pager.cursor }, { signal: controller.signal }).then(
      (page) => {
        setRows(page.users)
        setNext(hasMore(page.next_cursor) ? page.next_cursor : null)
        setFailure(null)
        setLoading(false)
      },
      (err: unknown) => {
        if (isAbortError(err) || controller.signal.aborted) return
        setFailure(adminFailureOf(err))
        setLoading(false)
      },
    )
    return () => controller.abort()
  }, [onlyDiverged, pager.cursor, reloadKey])

  const columns: Column<M3SyncRow>[] = [
    {
      key: 'address',
      header: t('admin.users.sync.col.address'),
      rowHeader: true,
      cell: (r) => (
        <Link to={pathFor('/admin/users/:id', { id: r.id })} className="break-all">
          {r.email}
        </Link>
      ),
    },
    { key: 'enabled', header: t('admin.users.sync.col.enabled'), cell: (r) => (r.enabled ? t('admin.users.yes') : t('admin.users.no')) },
    {
      key: 'until',
      header: t('admin.users.sync.col.until'),
      cell: (r) => (r.until === null ? t('admin.users.noEnd') : <time dateTime={r.until} className="whitespace-nowrap">{formatDateTime(r.until)}</time>),
    },
    { key: 'wanted', header: t('admin.users.sync.col.wanted'), cell: (r) => <StatusBadge status={m3WordToken(r.wanted)} label={m3Word(r.wanted)} /> },
    { key: 'observed', header: t('admin.users.sync.col.observed'), cell: (r) => <StatusBadge status={m3WordToken(r.observed)} label={m3Word(r.observed)} /> },
    {
      key: 'step',
      header: t('admin.users.sync.col.step'),
      cell: (r) => <StatusBadge status={r.converged ? 'valid' : 'risky'} label={t(r.converged ? 'admin.users.sync.inStep' : 'admin.users.sync.notInStep')} />,
    },
  ]

  return (
    <Card title={t('admin.users.sync.title')}>
      <div className="flex flex-col gap-3">
        <p className="text-base text-fg-muted">{t('admin.users.sync.intro')}</p>
        <Checkbox
          label={t('admin.users.sync.only')}
          checked={onlyDiverged}
          onChange={(e) => {
            reset()
            setOnlyDiverged(e.target.checked)
          }}
        />
        {failure !== null ? (
          <div className="flex flex-col items-start gap-2">
            <p className="text-base text-fg">{t('admin.users.sync.loadError')}</p>
            <FailureNote failure={failure} />
            <Button onClick={() => setReloadKey((k) => k + 1)}>{t('common.retry')}</Button>
          </div>
        ) : (
          <>
            <Table
              caption={t('admin.users.sync.caption')}
              columns={columns}
              rows={rows}
              rowKey={(r) => r.id}
              rowTestId={(r) => `admin-m3sync-row-${r.id}`}
              loading={loading}
              maxHeightClass="max-h-96"
              empty={<EmptyState title={t(onlyDiverged ? 'admin.users.sync.emptyDiverged' : 'admin.users.sync.empty')} />}
            />
            {(pager.hasPrevious || next !== null) && (
              <Pagination page={pager.page} hasPrevious={pager.hasPrevious} hasNext={next !== null} busy={loading} onPrevious={pager.goPrevious} onNext={() => pager.goNext(next)} />
            )}
          </>
        )}
      </div>
    </Card>
  )
}
