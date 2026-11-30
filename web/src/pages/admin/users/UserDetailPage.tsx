// /admin/users/:id: one user. The account (state, disable or enable), the balances, the credits forms (grant, and remove), the ledger, module 3 (what is wanted against what was seen, enable
// with an optional end date, disable) and the recent jobs. Every change asks for a reason, says what it did and keeps that on screen; after one the page asks for the user again WITHOUT
// replacing what is on screen, so the forms (and the sentence that says what just happened) stay where they are.
import { useCallback, useEffect, useState } from 'react'
import { adminUsersApi } from '../../../api/adminUsers.ts'
import type { AdminM3Detail, AdminUserDetail } from '../../../api/adminTypesUsers.ts'
import { isAbortError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { jobStatusText } from '../../../copy/words.ts'
import { Link, pathFor, useRoute } from '../../../router.tsx'
import { Button, Card, EmptyState, PageHeader, Spinner, StatusBadge, Table, jobStatusToken, type Column } from '../../../ui/index.ts'
import { FailureNote } from '../../suppressions/Failure.tsx'
import { adminFailureOf, type AdminFailure } from './adminForm.tsx'
import { CreditForm } from './CreditForm.tsx'
import { LedgerSection } from './LedgerSection.tsx'
import { ModuleThreeSection } from './ModuleThreeSection.tsx'
import { ReasonActionForm } from './ReasonActionForm.tsx'
import { formatDateTime, formatNumber, moduleName } from './words.ts'

type Detail = AdminUserDetail

function AccountSection({ detail, onChanged }: { detail: Detail; onChanged: () => void }) {
  const { user } = detail
  return (
    <Card title={t('admin.users.account.title')}>
      <div className="flex flex-col gap-6">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <StatusBadge status={user.is_active ? 'valid' : 'invalid'} label={t(user.is_active ? 'admin.users.state.active' : 'admin.users.state.disabled')} />
          <span className="text-sm text-stone">
            <time dateTime={user.created_at}>{t('admin.users.account.created', { date: formatDateTime(user.created_at) })}</time>
          </span>
          {user.is_admin && <span className="text-sm text-stone">{t('admin.users.account.adminNote')}</span>}
        </div>
        {user.is_active ? (
          <ReasonActionForm
            title={t('admin.users.disable.title')}
            intro={t('admin.users.disable.intro')}
            submitLabel={t('admin.users.disable.submit')}
            variant="danger"
            send={(reason) => adminUsersApi.disable(user.id, reason)}
            success={() => t('admin.users.disable.done', { email: user.email })}
            overrides={{ conflict: 'admin.users.disable.conflict' }}
            onDone={onChanged}
          />
        ) : (
          <ReasonActionForm
            title={t('admin.users.enable.title')}
            intro={t('admin.users.enable.intro')}
            submitLabel={t('admin.users.enable.submit')}
            send={(reason) => adminUsersApi.enable(user.id, reason)}
            success={() => t('admin.users.enable.done', { email: user.email })}
            overrides={{ conflict: 'admin.users.enable.conflict' }}
            onDone={onChanged}
          />
        )}
      </div>
    </Card>
  )
}

function BalancesSection({ detail }: { detail: Detail }) {
  const { balances } = detail.user
  const rows = [
    { module: 'm1', ...balances.m1 },
    { module: 'm2', ...balances.m2 },
  ]
  const columns: Column<(typeof rows)[number]>[] = [
    { key: 'module', header: t('admin.users.balances.module'), rowHeader: true, cell: (r) => moduleName(r.module) },
    { key: 'available', header: t('admin.users.balances.available'), align: 'right', cell: (r) => formatNumber(r.available) },
    { key: 'reserved', header: t('admin.users.balances.reserved'), align: 'right', cell: (r) => formatNumber(r.reserved) },
  ]
  return (
    <Card title={t('admin.users.balances.title')}>
      <div className="flex flex-col gap-3">
        <Table caption={t('admin.users.balances.caption')} columns={columns} rows={rows} rowKey={(r) => r.module} rowTestId={(r) => `admin-balance-row-${r.module}`} maxHeightClass="max-h-64" />
        <p className="text-sm text-stone">{t('admin.users.balances.note')}</p>
      </div>
    </Card>
  )
}

function RecentJobsSection({ detail }: { detail: Detail }) {
  const columns: Column<Detail['recent_jobs'][number]>[] = [
    {
      key: 'job',
      header: t('admin.users.jobs.col.job'),
      rowHeader: true,
      cell: (j) => (
        <Link to={pathFor('/admin/jobs/:id', { id: j.id })} className="font-mono text-sm break-all">
          {j.id}
        </Link>
      ),
    },
    { key: 'module', header: t('admin.users.jobs.col.module'), cell: (j) => moduleName(j.module) },
    { key: 'status', header: t('admin.users.jobs.col.status'), cell: (j) => <StatusBadge status={jobStatusToken(j.status)} label={jobStatusText(j.status)} /> },
    {
      key: 'created',
      header: t('admin.users.jobs.col.created'),
      cell: (j) => (
        <time dateTime={j.created_at} className="whitespace-nowrap">
          {formatDateTime(j.created_at)}
        </time>
      ),
    },
  ]
  return (
    <Card title={t('admin.users.jobs.title')}>
      <Table
        caption={t('admin.users.jobs.caption')}
        columns={columns}
        rows={detail.recent_jobs}
        rowKey={(j) => j.id}
        rowTestId={(j) => `admin-recent-job-row-${j.id}`}
        maxHeightClass="max-h-80"
        empty={<EmptyState title={t('admin.users.jobs.empty')} />}
      />
    </Card>
  )
}

export function UserDetailPage() {
  const { params } = useRoute()
  const id = params['id'] ?? ''
  const [detail, setDetail] = useState<Detail | null>(null)
  const [failure, setFailure] = useState<AdminFailure | null>(null)
  const [loading, setLoading] = useState(true)
  const [reloadKey, setReloadKey] = useState(0)
  // changes whenever credits may have moved: the ledger asks again
  const [ledgerKey, setLedgerKey] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    adminUsersApi.get(id, { signal: controller.signal }).then(
      (d) => {
        setDetail(d)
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
  }, [id, reloadKey])

  /** Ask for the user again. What is on screen stays until the answer is in. */
  const refresh = useCallback(() => {
    setReloadKey((k) => k + 1)
    setLedgerKey((k) => k + 1)
  }, [])

  /** Module 3 was changed: the answer already holds the new state, so show it at once, then ask for the rest. */
  const m3Changed = useCallback(
    (m3: AdminM3Detail) => {
      setDetail((d) => (d === null ? d : { ...d, m3, user: { ...d.user, m3: { ...d.user.m3, enabled: m3.enabled, until: m3.until } } }))
      refresh()
    },
    [refresh],
  )

  const email = detail?.user.email
  return (
    <section>
      <PageHeader
        title={email === undefined ? t('admin.users.detail.title') : t('admin.users.detail.heading', { email })}
        back={<Link to="/admin/users">{t('admin.users.detail.back')}</Link>}
        className="[&_h1]:break-words"
      />

      <div className="flex flex-col gap-section">
        {loading && detail === null && <Spinner />}
        {detail === null && failure !== null && (
          <div className="flex flex-col items-start gap-3">
            <p className="text-base text-ink">{t('admin.users.detail.loadError')}</p>
            <FailureNote failure={failure} />
            <Button
              onClick={() => {
                setLoading(true)
                setFailure(null)
                setReloadKey((k) => k + 1)
              }}
            >
              {t('common.retry')}
            </Button>
          </div>
        )}
        {detail !== null && failure !== null && <FailureNote failure={failure} />}

        {detail !== null && (
          <>
            <AccountSection detail={detail} onChanged={refresh} />
            <BalancesSection detail={detail} />
            <Card title={t('admin.users.credits.title')}>
              <div className="grid gap-8 lg:grid-cols-2">
                <CreditForm userId={detail.user.id} kind="grant" onDone={refresh} />
                <CreditForm userId={detail.user.id} kind="adjust" onDone={refresh} />
              </div>
            </Card>
            <LedgerSection userId={detail.user.id} refreshKey={ledgerKey} />
            <ModuleThreeSection userId={detail.user.id} email={detail.user.email} m3={detail.m3} onChanged={m3Changed} />
            <RecentJobsSection detail={detail} />
          </>
        )}
      </div>
    </section>
  )
}
