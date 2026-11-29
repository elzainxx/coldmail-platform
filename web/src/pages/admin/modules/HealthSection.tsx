// Section 1: the health of the three modules and of the platform's own loops. The platform asks the three modules at once; a module's alert webhook can fire when its summary is read,
// so this section asks again every 15 seconds while the tab is visible and never faster (a tab that comes back is asked at once only when the last answer is older than that).
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { adminModulesApi } from '../../../api/adminModules.ts'
import type { AdminSummary, LoopsView, ModuleHealthRow } from '../../../api/adminTypesModules.ts'
import { usePolling } from '../../../api/poll.ts'
import { t } from '../../../copy/index.ts'
import { Button, EmptyState, Spinner, StatusBadge } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { AlertsPanel } from './AlertsPanel.tsx'
import { useRemote } from '../../jobs/useRemote.ts'
import { checkName, formatCount, formatWhen, healthErrorText, humanize, moduleName, rungText, severityText, severityToken } from './words.ts'

/** How often the section asks again while it is visible. The platform keeps a module's summary for 10 seconds; 15 is the floor the API document names. */
export const HEALTH_POLL_MS = 15_000

export function HealthSection() {
  const health = useRemote((signal) => adminModulesApi.health({ signal }), [])
  const askedAt = useRef(Date.now())
  const [updated, setUpdated] = useState('')
  useEffect(() => {
    if (health.data !== undefined) setUpdated(formatWhen(new Date().toISOString(), true))
  }, [health.data])

  const ask = async (signal?: AbortSignal) => {
    askedAt.current = Date.now()
    await health.refresh(signal)
  }
  // The poller runs one pass at once when the tab comes back; this skips it when the last answer is younger than the interval, so toggling tabs cannot make the platform ask the modules faster.
  usePolling(async (signal) => {
    if (Date.now() - askedAt.current < HEALTH_POLL_MS) return
    await ask(signal)
  }, HEALTH_POLL_MS)

  const refreshNow = () => {
    askedAt.current = Date.now()
    health.retry()
  }

  return (
    <section aria-labelledby="modules-health-h" className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="modules-health-h" className="text-xl font-semibold text-fg">
            {t('admin.modules.health.title')}
          </h2>
          <p className="mt-1 max-w-prose text-base text-fg-muted">{t('admin.modules.health.intro')}</p>
        </div>
        <div className="flex items-center gap-3">
          {updated !== '' && <span className="text-sm text-fg-muted">{t('admin.modules.health.updated', { time: updated })}</span>}
          <Button onClick={refreshNow} busy={health.loading}>
            {t('admin.modules.refresh')}
          </Button>
        </div>
      </div>

      {health.error !== null && <ErrorNotice error={health.error} onRetry={health.retry} />}
      {health.data === undefined && health.error === null && <Spinner label={t('common.loading')} />}
      {health.data !== undefined && (
        <>
          <div className="grid gap-4 lg:grid-cols-3">
            {health.data.modules.map((row) => (
              <ModuleCard key={row.module} row={row} />
            ))}
          </div>
          <LoopsCard loops={health.data.loops} />
          <AlertsPanel watch={health.data.break_glass} />
        </>
      )}
    </section>
  )
}

function Panel({ id, title, children, className }: { id: string; title: string; children: ReactNode; className?: string }) {
  return (
    <section aria-labelledby={id} className={`rounded-lg border border-border bg-raised p-4 shadow-sm ${className ?? ''}`}>
      <h3 id={id} className="text-lg font-semibold text-fg">
        {title}
      </h3>
      <div className="mt-3 flex flex-col gap-3">{children}</div>
    </section>
  )
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5">
      <dt className="text-xs font-medium text-fg-muted">{label}</dt>
      <dd className="text-base text-fg">{children}</dd>
    </div>
  )
}

function ModuleCard({ row }: { row: ModuleHealthRow }) {
  const headingId = `module-health-${row.module}`
  const name = moduleName(row.module)
  const checks = Object.entries(row.readyz.checks).sort(([a], [b]) => a.localeCompare(b))
  return (
    <Panel id={headingId} title={name} className="min-w-0">
      <div data-testid={`admin-module-health-${row.module}`} className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm text-fg-muted">{t('admin.modules.health.configured.label')}</span>
          <StatusBadge status={row.configured ? 'valid' : 'unknown'} label={t(row.configured ? 'common.yes' : 'common.no')} />
          <span className="text-sm text-fg-muted">{t('admin.modules.health.operatorKey.label')}</span>
          <StatusBadge
            status={row.admin_configured ? 'valid' : 'risky'}
            label={t(row.admin_configured ? 'admin.modules.health.operatorKey.set' : 'admin.modules.health.operatorKey.notSet')}
          />
        </div>
        {!row.configured ? (
          <p className="text-base text-fg-muted">{t('admin.modules.health.notConfigured')}</p>
        ) : (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-sm text-fg-muted">{t('admin.modules.health.live.label')}</span>
              <StatusBadge status={row.healthz.ok ? 'valid' : 'invalid'} label={t(row.healthz.ok ? 'admin.modules.health.live.ok' : 'admin.modules.health.live.down')} />
              <span className="text-sm text-fg-muted">{t('admin.modules.health.ready.label')}</span>
              <StatusBadge status={row.readyz.ready ? 'valid' : row.healthz.ok ? 'risky' : 'invalid'} label={t(row.readyz.ready ? 'admin.modules.health.ready.ok' : 'admin.modules.health.ready.no')} />
            </div>
            {row.error !== null && (
              <p role="status" className="rounded-md bg-status-invalid-bg px-3 py-2 text-sm text-status-invalid">
                {healthErrorText(row.error)}
              </p>
            )}
            <div>
              <h4 id={`${headingId}-checks`} className="text-sm font-medium text-fg">
                {t('admin.modules.health.checks.label', { name })}
              </h4>
              {checks.length === 0 ? (
                <p className="text-sm text-fg-muted">{t('admin.modules.health.checks.none')}</p>
              ) : (
                <ul aria-labelledby={`${headingId}-checks`} className="mt-1 flex flex-col gap-1">
                  {checks.map(([check, ok]) => (
                    <li key={check} className="flex items-center justify-between gap-2 text-sm">
                      <span>{checkName(check)}</span>
                      <StatusBadge status={ok ? 'valid' : 'invalid'} label={t(ok ? 'admin.modules.health.check.ok' : 'admin.modules.health.check.failing')} />
                    </li>
                  ))}
                </ul>
              )}
            </div>
            {row.admin !== null ? <Summary summary={row.admin} /> : <NoSummary row={row} />}
          </>
        )}
      </div>
    </Panel>
  )
}

function NoSummary({ row }: { row: ModuleHealthRow }) {
  const key = row.module === 'm1' ? 'admin.modules.health.noSummary.m1' : !row.admin_configured ? 'admin.modules.health.noSummary.key' : 'admin.modules.health.noSummary.failed'
  return <p className="text-sm text-fg-muted">{t(key)}</p>
}

const QUEUE_KEYS = ['queued', 'assigned', 'sending', 'sent', 'failed', 'bounced', 'cancelled', 'waiting_for_capacity'] as const
const ACCOUNT_KEYS = ['healthy', 'paused', 'quarantined', 'disabled', 'at_daily_limit'] as const

function Summary({ summary }: { summary: AdminSummary }) {
  const rung = rungText(summary.dispatch.rung)
  const conditions = summary.active_conditions ?? []
  const errors = Object.entries(summary.errors_last_window ?? {}).sort(([a], [b]) => a.localeCompare(b))
  const oldest = summary.boxes.oldest_active_heartbeat_age_sec
  return (
    <div className="flex flex-col gap-3 border-t border-border pt-3">
      <p className="text-sm font-medium text-fg">
        {t('admin.modules.health.summary.title')}
        <span className="ml-2 font-normal text-fg-muted">{t('admin.modules.health.summary.at', { time: formatWhen(summary.generated_at, true) })}</span>
      </p>
      <dl className="grid grid-cols-2 gap-3">
        <Fact label={t('admin.modules.health.dispatch.label')}>
          <StatusBadge status={summary.dispatch.paused ? 'risky' : 'valid'} label={t(summary.dispatch.paused ? 'admin.modules.health.dispatch.paused' : 'admin.modules.health.dispatch.running')} />
          {rung !== null && <span className="mt-1 block text-sm text-fg-muted">{t('admin.modules.health.dispatch.rung', { rung })}</span>}
          <span className="mt-1 block text-sm text-fg-muted">
            {t('admin.modules.health.dispatch.rate', { sends: formatCount(summary.dispatch.sends_last_window), rate: String(Math.round(summary.dispatch.send_rate_per_min * 10) / 10) })}
          </span>
        </Fact>
        <Fact label={t('admin.modules.health.boxes.label')}>
          <span className="block text-sm">
            {t('admin.modules.health.boxes.active')}: {formatCount(summary.boxes.active)}
          </span>
          <span className="block text-sm">
            {t('admin.modules.health.boxes.stale')}: {formatCount(summary.boxes.stale)}
          </span>
          <span className="block text-sm">
            {t('admin.modules.health.boxes.disabled')}: {formatCount(summary.boxes.disabled)}
          </span>
          {oldest !== undefined && oldest !== null && (
            <span className="block text-sm text-fg-muted">
              {t('admin.modules.health.boxes.oldest')}: {t('admin.modules.health.boxes.oldestValue', { seconds: formatCount(oldest) })}
            </span>
          )}
        </Fact>
        <Fact label={t('admin.modules.health.queue.label')}>
          {QUEUE_KEYS.map((k) => (
            <span key={k} className="block text-sm">
              {t(`admin.modules.health.queue.${k}`)}: {formatCount(summary.queue[k])}
            </span>
          ))}
        </Fact>
        <Fact label={t('admin.modules.health.accounts.label')}>
          {ACCOUNT_KEYS.map((k) => (
            <span key={k} className="block text-sm">
              {t(`admin.modules.health.accounts.${k}`)}: {formatCount(summary.accounts[k])}
            </span>
          ))}
        </Fact>
      </dl>
      <div>
        <h4 className="text-sm font-medium text-fg">{t('admin.modules.health.conditions.label')}</h4>
        {conditions.length === 0 ? (
          <p className="text-sm text-fg-muted">{t('admin.modules.health.conditions.none')}</p>
        ) : (
          <ul className="mt-1 flex flex-col gap-1">
            {conditions.map((c, i) => (
              <li key={`${c.condition}-${i}`} className="flex flex-wrap items-center gap-2 text-sm">
                <StatusBadge status={severityToken(c.severity)} label={severityText(c.severity)} />
                <span>{humanize(c.condition)}</span>
                {c.since !== undefined && c.since !== '' && <span className="text-fg-muted">{t('admin.modules.health.conditions.since', { time: formatWhen(c.since) })}</span>}
              </li>
            ))}
          </ul>
        )}
      </div>
      {errors.length > 0 && (
        <div>
          <h4 className="text-sm font-medium text-fg">{t('admin.modules.health.errors.label')}</h4>
          <ul className="mt-1 flex flex-col gap-0.5 text-sm">
            {errors.map(([cls, n]) => (
              <li key={cls}>
                {humanize(cls)}: {formatCount(n)}
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  )
}

function LoopsCard({ loops }: { loops: LoopsView | null }) {
  if (loops === null) {
    return (
      <Panel id="platform-loops" title={t('admin.modules.loops.title')}>
        <EmptyState title={t('admin.modules.loops.none')} />
      </Panel>
    )
  }
  const { leader, engine, entitlement_sync: sync } = loops
  const leaderLine = !leader.decided
    ? t('admin.modules.loops.leader.undecided')
    : leader.held
      ? leader.since !== undefined && leader.since !== ''
        ? t('admin.modules.loops.leader.heldSince', { time: formatWhen(leader.since) })
        : t('admin.modules.loops.leader.held')
      : t('admin.modules.loops.leader.standby')
  const syncLine =
    sync.unconverged === null
      ? t('admin.modules.loops.sync.unknown')
      : sync.unconverged === 0
        ? t('admin.modules.loops.sync.converged')
        : sync.unconverged === 1
          ? t('admin.modules.loops.sync.unconvergedOne')
          : t('admin.modules.loops.sync.unconverged', { count: formatCount(sync.unconverged) })
  const counters = [
    ['ticks', engine.ticks],
    ['standbyTicks', engine.standby_ticks],
    ['steps', engine.steps],
    ['waits', engine.waits],
    ['conflicts', engine.conflicts],
    ['unexpected', engine.unexpected],
    ['panics', engine.panics],
    ['refused', engine.refused],
  ] as const
  return (
    <Panel id="platform-loops" title={t('admin.modules.loops.title')}>
      <div data-testid="admin-platform-loops" className="grid gap-4 md:grid-cols-3">
        <dl className="contents">
          <Fact label={t('admin.modules.loops.leader.label')}>
            <StatusBadge
              status={!leader.decided ? 'unknown' : leader.held ? 'valid' : 'sent'}
              label={t(!leader.decided ? 'admin.modules.loops.leader.badge.undecided' : leader.held ? 'admin.modules.loops.leader.badge.held' : 'admin.modules.loops.leader.badge.standby')}
            />
            <span className="mt-1 block text-sm text-fg-muted">{leaderLine}</span>
          </Fact>
          <Fact label={t('admin.modules.loops.engine.label')}>
            <StatusBadge
              status={!engine.enabled ? 'unknown' : engine.running ? 'valid' : 'risky'}
              label={t(!engine.enabled ? 'admin.modules.loops.engine.disabled' : engine.running ? 'admin.modules.loops.engine.running' : 'admin.modules.loops.engine.stopped')}
            />
            <span className="mt-1 block text-sm text-fg-muted">
              {engine.last_tick_at !== undefined && engine.last_tick_at !== '' ? t('admin.modules.loops.engine.lastTick', { time: formatWhen(engine.last_tick_at, true) }) : t('admin.modules.loops.engine.noTick')}
            </span>
            {engine.enabled && (
              <span className="mt-1 block text-sm text-fg-muted">
                {counters.map(([k, n]) => `${t(`admin.modules.loops.engine.${k}`)} ${formatCount(n)}`).join(', ')}
              </span>
            )}
          </Fact>
          <Fact label={t('admin.modules.loops.sync.label')}>
            <StatusBadge
              status={sync.config_fault ? 'invalid' : sync.unconverged === null ? 'unknown' : sync.unconverged === 0 ? 'valid' : 'risky'}
              label={t(sync.config_fault ? 'admin.modules.loops.sync.badge.fault' : sync.unconverged === null ? 'admin.modules.loops.sync.badge.unknown' : sync.unconverged === 0 ? 'admin.modules.loops.sync.badge.converged' : 'admin.modules.loops.sync.badge.behind')}
            />
            <span className="mt-1 block text-sm text-fg-muted">{syncLine}</span>
            <span className="mt-1 block text-sm text-fg-muted">
              {sync.last_run_at !== undefined && sync.last_run_at !== '' ? t('admin.modules.loops.sync.lastRun', { time: formatWhen(sync.last_run_at, true) }) : t('admin.modules.loops.sync.noRun')}
            </span>
            {sync.last_error !== undefined && sync.last_error !== '' && (
              <span className="mt-1 block text-sm text-status-invalid">{t('admin.modules.loops.sync.lastError', { word: sync.last_error })}</span>
            )}
            {sync.config_fault && <span className="mt-1 block text-sm text-status-invalid">{t('admin.modules.loops.sync.configFault')}</span>}
          </Fact>
        </dl>
      </div>
    </Panel>
  )
}
