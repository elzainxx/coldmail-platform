// Section 4: module 1's nodes, read only. Module 1 has no operator API (its nodes are promoted, quarantined and warmed up by its own control plane), so there is no control here, and the
// screen says so. The view comes from an install function (install step 3b): a database where it was not run answers module_unconfigured, which this section explains.
import { adminModulesApi } from '../../../api/adminModules.ts'
import type { M1Node } from '../../../api/adminTypesModules.ts'
import { t } from '../../../copy/index.ts'
import { Button, EmptyState, Spinner, StatusBadge, Table, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { useRemote } from '../../jobs/useRemote.ts'
import { formatCount, formatWhen, nodeCheckText, nodeStatusText, nodeStatusToken } from './words.ts'

export function NodesSection() {
  const nodes = useRemote((signal) => adminModulesApi.m1.nodes({ signal }), [])
  const view = nodes.data
  const byId = new Map((view?.nodes ?? []).map((n) => [n.id, n]))
  const held = (view?.quarantined ?? []).map((id) => byId.get(id)).filter((n): n is M1Node => n !== undefined)

  const columns: Column<M1Node>[] = [
    {
      key: 'node',
      header: t('admin.modules.nodes.col.node'),
      rowHeader: true,
      cell: (n) => (
        <span className="flex flex-col">
          {n.label !== null && n.label !== '' && <span className="break-words">{n.label}</span>}
          <span className="font-mono text-xs break-all text-fg-muted">{n.id}</span>
        </span>
      ),
    },
    { key: 'status', header: t('admin.modules.nodes.col.status'), cell: (n) => <StatusBadge status={nodeStatusToken(n.status)} label={nodeStatusText(n.status)} /> },
    { key: 'enabled', header: t('admin.modules.nodes.col.enabled'), cell: (n) => t(n.enabled ? 'common.yes' : 'common.no') },
    { key: 'port', header: t('admin.modules.nodes.col.port'), cell: (n) => <PortCell node={n} /> },
    { key: 'audit', header: t('admin.modules.nodes.col.audit'), cell: (n) => <AuditCell node={n} /> },
    { key: 'warmup', header: t('admin.modules.nodes.col.warmup'), cell: (n) => <WarmupCell node={n} /> },
    { key: 'promotion', header: t('admin.modules.nodes.col.promotion'), cell: (n) => t(n.promoted ? 'admin.modules.nodes.promotion.promoted' : n.status === 'active' ? 'admin.modules.nodes.promotion.hand' : 'admin.modules.nodes.promotion.not') },
    { key: 'registered', header: t('admin.modules.nodes.col.registered'), cell: (n) => formatWhen(n.registered_at ?? n.created_at) },
  ]

  return (
    <section aria-labelledby="modules-nodes-h" className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="modules-nodes-h" className="text-xl font-semibold text-fg">
            {t('admin.modules.nodes.title')}
          </h2>
          <p className="mt-1 max-w-prose text-base text-fg-muted">{t('admin.modules.nodes.note')}</p>
        </div>
        <Button onClick={nodes.retry} busy={nodes.loading}>
          {t('admin.modules.refresh')}
        </Button>
      </div>

      {nodes.error !== null && (
        <div className="flex flex-col gap-2">
          <ErrorNotice error={nodes.error} onRetry={nodes.retry} />
          {nodes.error.code === 'module_unconfigured' && <p className="text-sm text-fg-muted">{t('admin.modules.nodes.unconfigured')}</p>}
        </div>
      )}
      {view === undefined && nodes.error === null && <Spinner label={t('common.loading')} />}

      {view !== undefined && (
        <>
          <section aria-labelledby="modules-quarantined-h" className="rounded-lg border border-border bg-raised p-4">
            <h3 id="modules-quarantined-h" className="text-lg font-semibold text-fg">
              {t('admin.modules.nodes.quarantined.title')}
            </h3>
            <p className="mt-1 max-w-prose text-sm text-fg-muted">{t('admin.modules.nodes.quarantined.hint')}</p>
            {held.length === 0 ? (
              <p className="mt-2 text-base text-fg">{t('admin.modules.nodes.quarantined.none')}</p>
            ) : (
              <ul aria-labelledby="modules-quarantined-h" className="mt-2 flex flex-col gap-2">
                {held.map((n) => (
                  <li key={n.id} data-testid={`admin-node-quarantined-${n.id}`} className="flex flex-wrap items-center gap-2 text-sm">
                    <span className="font-mono break-all">{t('admin.modules.nodes.quarantined.item', { id: n.id })}</span>
                    <StatusBadge status={nodeStatusToken(n.status)} label={nodeStatusText(n.status)} />
                    <AuditCell node={n} />
                  </li>
                ))}
              </ul>
            )}
          </section>
          <Table
            caption={t('admin.modules.nodes.caption')}
            columns={columns}
            rows={view.nodes}
            rowKey={(n) => n.id}
            rowTestId={(n) => `admin-node-row-${n.id}`}
            empty={<EmptyState title={t('admin.modules.nodes.empty.title')} description={t('admin.modules.nodes.empty.body')} />}
          />
        </>
      )}
    </section>
  )
}

function PortCell({ node }: { node: M1Node }) {
  if (node.port25_open === null) return <StatusBadge status="unknown" label={t('admin.modules.nodes.port.unknown')} />
  return <StatusBadge status={node.port25_open ? 'valid' : 'invalid'} label={t(node.port25_open ? 'admin.modules.nodes.port.open' : 'admin.modules.nodes.port.closed')} />
}

function AuditCell({ node }: { node: M1Node }) {
  const a = node.last_audit
  if (a === null) return <span className="text-sm text-fg-muted">{t('admin.modules.nodes.audit.none')}</span>
  return (
    <span className="flex flex-col items-start gap-1">
      <StatusBadge status={a.ok ? 'valid' : 'invalid'} label={t(a.ok ? 'admin.modules.nodes.audit.ok' : 'admin.modules.nodes.audit.failing')} />
      {!a.ok && a.failed_checks.length > 0 && (
        <span className="text-sm">{t('admin.modules.nodes.audit.failed', { checks: a.failed_checks.map(nodeCheckText).join(', ') })}</span>
      )}
      <span className="text-xs text-fg-muted">{t('admin.modules.nodes.audit.at', { time: formatWhen(a.at) })}</span>
    </span>
  )
}

function WarmupCell({ node }: { node: M1Node }) {
  const w = node.warmup
  if (w === null) return <span className="text-sm text-fg-muted">{t('admin.modules.nodes.warmup.none')}</span>
  return (
    <span className="flex flex-col gap-0.5 text-sm">
      <span>{t('admin.modules.nodes.warmup.line', { used: formatCount(w.used), cap: formatCount(w.cap) })}</span>
      <span className="text-xs text-fg-muted">{w.current ? t('admin.modules.nodes.warmup.today') : t('admin.modules.nodes.warmup.earlier', { time: formatWhen(w.window_start) })}</span>
    </span>
  )
}
