// /admin/users: every user, newest first, with a search by part of the address, their state, their balances, module 3 and their active jobs; a row opens the user. "Invite user" opens the
// invitation form. Under the list, the module 3 sync list (what the platform wants module 3 to be against what it was last seen as, only the users that are not in step by default).
import { useCallback, useEffect, useState } from 'react'
import { adminUsersApi } from '../../../api/adminUsers.ts'
import { hasMore, type AdminCreditBalance, type AdminUser } from '../../../api/adminTypesUsers.ts'
import { isAbortError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Link, pathFor } from '../../../router.tsx'
import { Button, EmptyState, FormField, PageHeader, Pagination, StatusBadge, Table, TextInput, useCursorPager, type Column } from '../../../ui/index.ts'
import { FailureNote } from '../../suppressions/Failure.tsx'
import { adminFailureOf, type AdminFailure } from './adminForm.tsx'
import { InviteDialog } from './InviteDialog.tsx'
import { M3SyncSection } from './M3SyncSection.tsx'
import { formatDateTime, formatNumber, m3Word } from './words.ts'

/** How long the search waits for the person to stop typing before it asks the platform. */
export const SEARCH_DEBOUNCE_MS = 300
/** The platform refuses a search longer than this many bytes. */
const MAX_SEARCH = 254

function Balance({ balance }: { balance: AdminCreditBalance }) {
  return (
    <div className="whitespace-nowrap">
      <div className="font-medium text-ink">{t('admin.users.balance.available', { n: formatNumber(balance.available) })}</div>
      <div className="text-xs text-stone">{t('admin.users.balance.reserved', { n: formatNumber(balance.reserved) })}</div>
    </div>
  )
}

function ModuleThree({ user }: { user: AdminUser }) {
  const { enabled, until, state } = user.m3
  return (
    <div>
      <div>
        {enabled ? t('admin.users.m3.enabled') : t('admin.users.m3.notEnabled')}
        {enabled && until !== null && (
          <>
            {' '}
            <time dateTime={until}>{t('admin.users.m3.until', { date: formatDateTime(until) })}</time>
          </>
        )}
      </div>
      <div className="text-xs text-stone">{t('admin.users.m3.lastSeen', { state: m3Word(state) })}</div>
    </div>
  )
}

export function UsersPage() {
  const pager = useCursorPager()
  const [rows, setRows] = useState<AdminUser[]>([])
  const [next, setNext] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState<AdminFailure | null>(null)
  const [reloadKey, setReloadKey] = useState(0)
  const [inviting, setInviting] = useState(false)

  // what is in the search box, and what the list was last asked for (it follows the box after the person has stopped typing)
  const [search, setSearch] = useState('')
  const [query, setQuery] = useState('')
  const { reset } = pager
  useEffect(() => {
    const timer = setTimeout(() => {
      setQuery(search.trim())
      reset() // the new search and its first page together, never page 3 of a search that has just changed
    }, SEARCH_DEBOUNCE_MS)
    return () => clearTimeout(timer)
  }, [search, reset])

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    adminUsersApi.list({ q: query, cursor: pager.cursor }, { signal: controller.signal }).then(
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
  }, [query, pager.cursor, reloadKey])

  const reload = useCallback(() => {
    reset()
    setReloadKey((k) => k + 1)
  }, [reset])

  const columns: Column<AdminUser>[] = [
    {
      key: 'address',
      header: t('admin.users.col.address'),
      rowHeader: true,
      cell: (u) => (
        <>
          <Link to={pathFor('/admin/users/:id', { id: u.id })} className="break-all">
            {u.email}
          </Link>
          {u.is_admin && <span className="ml-2 text-xs font-normal text-stone">{t('admin.users.adminMark')}</span>}
        </>
      ),
    },
    {
      key: 'state',
      header: t('admin.users.col.state'),
      cell: (u) => <StatusBadge status={u.is_active ? 'valid' : 'invalid'} label={t(u.is_active ? 'admin.users.state.active' : 'admin.users.state.disabled')} />,
    },
    { key: 'm1', header: t('admin.users.col.m1'), cell: (u) => <Balance balance={u.balances.m1} /> },
    { key: 'm2', header: t('admin.users.col.m2'), cell: (u) => <Balance balance={u.balances.m2} /> },
    { key: 'm3', header: t('admin.users.col.m3'), cell: (u) => <ModuleThree user={u} /> },
    { key: 'jobs', header: t('admin.users.col.jobs'), align: 'right', cell: (u) => formatNumber(u.active_jobs) },
  ]

  return (
    <section>
      <PageHeader
        title={t('admin.users.title')}
        description={t('admin.users.intro')}
        actions={
          <Button variant="primary" onClick={() => setInviting(true)}>
            {t('admin.users.invite.button')}
          </Button>
        }
      />

      <div className="flex flex-col gap-section">
        <div className="flex flex-col gap-4">
          <FormField label={t('admin.users.search.label')} hint={t('admin.users.search.hint')} className="max-w-md">
            <TextInput type="search" name="q" autoComplete="off" spellCheck={false} maxLength={MAX_SEARCH} value={search} onChange={(e) => setSearch(e.target.value)} />
          </FormField>

          {failure !== null ? (
            <div className="flex flex-col items-start gap-3">
              <p className="text-base text-ink">{t('admin.users.loadError')}</p>
              <FailureNote failure={failure} />
              <Button onClick={reload}>{t('common.retry')}</Button>
            </div>
          ) : (
            <>
              <Table
                caption={t('admin.users.list.caption')}
                columns={columns}
                rows={rows}
                rowKey={(u) => u.id}
                rowTestId={(u) => `admin-user-row-${u.id}`}
                loading={loading}
                empty={<EmptyState title={query === '' ? t('admin.users.empty.title') : t('admin.users.empty.search', { query })} />}
              />
              {(pager.hasPrevious || next !== null) && (
                <Pagination page={pager.page} hasPrevious={pager.hasPrevious} hasNext={next !== null} busy={loading} onPrevious={pager.goPrevious} onNext={() => pager.goNext(next)} />
              )}
            </>
          )}
        </div>

        <M3SyncSection />
      </div>

      <InviteDialog open={inviting} onClose={() => setInviting(false)} onInvited={reload} />
    </section>
  )
}
