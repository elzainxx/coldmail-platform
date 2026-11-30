// The ledger of one user: every row of it, newest first, with a filter by module and the platform's cursor paging. It asks again when `refreshKey` changes (credits were moved above it)
// and keeps the rows it has on screen while it does, so the table never flashes empty under a form the administrator is still reading the result of.
import { useEffect, useState } from 'react'
import { adminUsersApi } from '../../../api/adminUsers.ts'
import { hasMore, type LedgerEntry } from '../../../api/adminTypesUsers.ts'
import { isAbortError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, Card, EmptyState, FormField, Pagination, Select, Table, useCursorPager, type Column } from '../../../ui/index.ts'
import { FailureNote } from '../../suppressions/Failure.tsx'
import { adminFailureOf, type AdminFailure } from './adminForm.tsx'
import { formatDateTime, kindWord, moduleName, signedNumber } from './words.ts'

export interface LedgerSectionProps {
  userId: string
  /** changes when the ledger may have changed */
  refreshKey: number
}

export function LedgerSection({ userId, refreshKey }: LedgerSectionProps) {
  const pager = useCursorPager()
  const [module, setModule] = useState('')
  const [rows, setRows] = useState<LedgerEntry[]>([])
  const [next, setNext] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState<AdminFailure | null>(null)
  const [retryKey, setRetryKey] = useState(0)
  const { reset } = pager

  // a change in what the ledger holds sends the view back to its first page: the newest row is the one the administrator just made
  useEffect(() => {
    reset()
  }, [refreshKey, reset])

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    adminUsersApi.ledger(userId, { module, cursor: pager.cursor }, { signal: controller.signal }).then(
      (page) => {
        setRows(page.entries)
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
  }, [userId, module, pager.cursor, refreshKey, retryKey])

  const columns: Column<LedgerEntry>[] = [
    {
      key: 'when',
      header: t('admin.users.ledger.col.when'),
      rowHeader: true,
      cell: (e) => (
        <time dateTime={e.created_at} className="whitespace-nowrap">
          {formatDateTime(e.created_at)}
        </time>
      ),
    },
    { key: 'module', header: t('admin.users.ledger.col.module'), cell: (e) => moduleName(e.module) },
    { key: 'kind', header: t('admin.users.ledger.col.kind'), cell: (e) => kindWord(e.kind) },
    { key: 'available', header: t('admin.users.ledger.col.available'), align: 'right', cell: (e) => <span className="whitespace-nowrap">{signedNumber(e.available_delta)}</span> },
    { key: 'reserved', header: t('admin.users.ledger.col.reserved'), align: 'right', cell: (e) => <span className="whitespace-nowrap">{signedNumber(e.reserved_delta)}</span> },
    { key: 'admin', header: t('admin.users.ledger.col.admin'), cell: (e) => (e.acting_admin === null ? t('admin.users.ledger.noAdmin') : e.acting_admin.display_name) },
    { key: 'reason', header: t('admin.users.ledger.col.reason'), cell: (e) => <span className="break-words">{e.reason}</span> },
  ]

  return (
    <Card title={t('admin.users.ledger.title')}>
      <div className="flex flex-col gap-4">
        <FormField label={t('admin.users.ledger.filter')} className="max-w-xs">
          <Select
            name="module"
            value={module}
            onChange={(e) => {
              reset()
              setModule(e.target.value)
            }}
          >
            <option value="">{t('admin.users.ledger.all')}</option>
            <option value="m1">{moduleName('m1')}</option>
            <option value="m2">{moduleName('m2')}</option>
            <option value="m3">{moduleName('m3')}</option>
          </Select>
        </FormField>
        {failure !== null ? (
          <div className="flex flex-col items-start gap-3">
            <p className="text-base text-ink">{t('admin.users.ledger.loadError')}</p>
            <FailureNote failure={failure} />
            <Button onClick={() => setRetryKey((k) => k + 1)}>{t('common.retry')}</Button>
          </div>
        ) : (
          <>
            <Table
              caption={t('admin.users.ledger.caption')}
              columns={columns}
              rows={rows}
              rowKey={(e) => String(e.id)}
              rowTestId={(e) => `admin-ledger-row-${e.id}`}
              loading={loading}
              maxHeightClass="max-h-96"
              empty={<EmptyState title={t('admin.users.ledger.empty')} />}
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
