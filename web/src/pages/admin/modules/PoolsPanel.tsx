// Module 2's pools: the list, and the one write the console makes, the on and off switch of a pool (the module is sent {enabled} and nothing else, then the pool is read again).
// Module 3 has no pools, so this panel is shown for module 2 only. More pools are loaded with a button (the accounts above have the page controls: two page controls of the same name on one page
// would be two landmarks the same name).
import { useEffect, useState } from 'react'
import { adminModulesApi } from '../../../api/adminModules.ts'
import type { ModulePool } from '../../../api/adminTypesModules.ts'
import { isAbortError, type ApiError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, EmptyState, Spinner, StatusBadge, Table, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { asApiError } from '../../jobs/useRemote.ts'
import { ReasonDialog } from './ReasonDialog.tsx'
import { ResultNote, type Result } from './ResultNote.tsx'
import { formatCount, humanize } from './words.ts'

export function PoolsPanel() {
  const [pools, setPools] = useState<ModulePool[]>([])
  const [next, setNext] = useState<string | null>(null)
  const [cursor, setCursor] = useState<string | undefined>(undefined)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<ApiError | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [result, setResult] = useState<Result | null>(null)
  const [target, setTarget] = useState<{ pool: ModulePool; enable: boolean } | null>(null)

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError(null)
    adminModulesApi.pools.list({ cursor }, { signal: controller.signal }).then(
      (page) => {
        if (controller.signal.aborted) return
        setPools((prev) => (cursor === undefined ? page.items : [...prev, ...page.items]))
        setNext(page.next_cursor === '' ? null : page.next_cursor)
        setLoading(false)
      },
      (e: unknown) => {
        if (controller.signal.aborted || isAbortError(e)) return
        setError(asApiError(e))
        setLoading(false)
      },
    )
    return () => controller.abort()
  }, [cursor, attempt])

  const submit = async (reason: string) => {
    if (target === null) return
    const { pool, enable } = target
    const res = await adminModulesApi.pools.setEnabled(pool.id, enable, reason)
    setPools((list) => list.map((p) => (p.id === res.pool.id ? res.pool : p)))
    setResult({ tone: 'success', text: t(enable ? 'admin.modules.pools.done.enable' : 'admin.modules.pools.done.disable', { name: pool.name === '' ? pool.id : pool.name }) })
    setTarget(null)
  }

  const none = <span className="text-stone">{t('admin.modules.pools.none')}</span>
  const columns: Column<ModulePool>[] = [
    {
      key: 'name',
      header: t('admin.modules.pools.col.name'),
      rowHeader: true,
      cell: (p) => (
        <span className="flex flex-col">
          <span className="break-words">{p.name}</span>
          <span className="mt-0.5 font-mono text-xs break-all text-stone">{p.id}</span>
        </span>
      ),
    },
    { key: 'kind', header: t('admin.modules.pools.col.kind'), cell: (p) => humanize(p.kind) },
    { key: 'strategy', header: t('admin.modules.pools.col.strategy'), cell: (p) => humanize(p.routing_strategy) },
    { key: 'fallback', header: t('admin.modules.pools.col.fallback'), cell: (p) => (p.fallback_pool_id === undefined ? none : <span className="font-mono text-sm break-all">{p.fallback_pool_id}</span>) },
    { key: 'owner', header: t('admin.modules.pools.col.owner'), cell: (p) => (p.owner_user_id === undefined ? none : <span className="font-mono text-sm break-all">{p.owner_user_id}</span>) },
    { key: 'accounts', header: t('admin.modules.pools.col.accounts'), align: 'right', cell: (p) => formatCount(p.account_count) },
    { key: 'state', header: t('admin.modules.pools.col.state'), cell: (p) => <StatusBadge status={p.enabled ? 'valid' : 'unknown'} label={t(p.enabled ? 'admin.modules.pools.enabled' : 'admin.modules.pools.disabled')} /> },
    {
      key: 'actions',
      header: t('admin.modules.pools.col.actions'),
      cell: (p) => {
        const action = t(p.enabled ? 'admin.modules.pools.action.disable' : 'admin.modules.pools.action.enable')
        return (
          <Button size="sm" aria-label={t('admin.modules.pools.action.for', { action, name: p.name === '' ? p.id : p.name })} onClick={() => setTarget({ pool: p, enable: !p.enabled })}>
            {action}
          </Button>
        )
      },
    },
  ]

  return (
    <section aria-labelledby="modules-pools-h" className="flex flex-col gap-4">
      <h3 id="modules-pools-h" className="text-xl font-semibold text-ink">
        {t('admin.modules.pools.title')}
      </h3>
      <ResultNote result={result} onDismiss={() => setResult(null)} />
      {error !== null ? (
        <ErrorNotice
          error={error}
          onRetry={() => {
            setCursor(undefined)
            setAttempt((n) => n + 1)
          }}
        />
      ) : (
        <>
          <Table
            caption={t('admin.modules.pools.caption')}
            columns={columns}
            rows={pools}
            rowKey={(p) => p.id}
            rowTestId={(p) => `admin-pool-row-${p.id}`}
            loading={loading && pools.length === 0}
            empty={<EmptyState title={t('admin.modules.pools.empty.title')} description={t('admin.modules.pools.empty.body')} />}
          />
          {next !== null && (
            <div>
              <Button onClick={() => setCursor(next)} busy={loading}>
                {t('admin.modules.pools.loadMore')}
              </Button>
            </div>
          )}
          {loading && pools.length > 0 && <Spinner label={t('common.loading')} />}
        </>
      )}
      <ReasonDialog
        open={target !== null}
        title={target === null ? '' : t(target.enable ? 'admin.modules.pools.dialog.enable' : 'admin.modules.pools.dialog.disable')}
        description={
          target === null ? undefined : (
            <>
              <p>{t(target.enable ? 'admin.modules.pools.about.enable' : 'admin.modules.pools.about.disable')}</p>
              <p className="mt-1 font-mono text-sm break-all">{target.pool.id}</p>
            </>
          )
        }
        confirmLabel={target === null ? '' : t(target.enable ? 'admin.modules.pools.confirm.enable' : 'admin.modules.pools.confirm.disable')}
        onClose={() => setTarget(null)}
        onSubmit={submit}
      />
    </section>
  )
}
