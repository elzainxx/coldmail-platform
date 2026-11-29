// /admin/switches: the panic switch and the three kill switches (Phase 8, chunk B1). The panic switch is the one big control, styled to be unmistakable; below it each module has its own kill
// switch and says, in a sentence, how it is doing: halted and confirmed, halting (the platform has stopped feeding it and waits for the module to say so), restoring, running, or not configured.
//
// Engaging asks for a reason and the word PANIC typed out (SwitchDialog); releasing asks for a reason. The page asks the platform again every 5 seconds while a switch is engaged or a module has
// not caught up (30 seconds otherwise), keeps what it shows while a poll fails, and tells the bar that shows on every admin page what it read. What it shows is what the platform answers, never
// what was clicked: after a change it reads again.
import { useEffect, useState } from 'react'
import { adminSwitchesApi } from '../../../api/adminSwitches.ts'
import type { ModuleHalt, SwitchRow, SwitchesView } from '../../../api/adminTypesSwitches.ts'
import { usePolling } from '../../../api/poll.ts'
import { t } from '../../../copy/index.ts'
import { Button, PageHeader, Spinner, StatusBadge } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { useRemote } from '../../jobs/useRemote.ts'
import { ResultNote, type Result } from '../modules/ResultNote.tsx'
import { moduleName, moduleShort } from '../modules/words.ts'
import { formatDateTime } from '../users/words.ts'
import { publishSwitches } from './bus.ts'
import { SwitchDialog, type SwitchAction } from './SwitchDialog.tsx'
import { FAST_POLL_MS, IDLE_POLL_MS, haltedModules, listOf, moduleRow, observedText, phaseOf, phaseToken, pollMs, switchRow, anyEngaged, type ModulePhase } from './words.ts'

const KILL_SWITCHES = ['kill_m1', 'kill_m2', 'kill_m3'] as const

interface Asking {
  name: string
  action: SwitchAction
}

export function SwitchesPage() {
  const remote = useRemote((signal) => adminSwitchesApi.get({ signal }), [])
  const view = remote.data
  usePolling((signal) => remote.refresh(signal), pollMs(view))
  const [asking, setAsking] = useState<Asking | null>(null)
  const [result, setResult] = useState<Result | null>(null)

  // whatever this page has just read, the bar of the admin pages learns at once
  useEffect(() => {
    if (view !== undefined) publishSwitches(view)
  }, [view])

  const done = (name: string, action: SwitchAction, row: SwitchRow) => {
    // put the changed switch in at once (the answer is the platform's), then read everything again: the modules follow within seconds
    if (view !== undefined) remote.replace({ ...view, switches: view.switches.map((s) => (s.name === row.name ? row : s)) })
    const kind = name === 'panic' ? 'panic' : 'kill'
    setResult({ tone: 'success', text: t(`admin.switches.done.${action}.${kind}`, { module: name === 'panic' ? '' : moduleShort(name.replace(/^kill_/, '')) }) })
    setAsking(null)
    void remote.refresh()
  }

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title={t('admin.switches.title')}
        description={t('admin.switches.intro')}
        actions={
          <Button onClick={remote.retry} busy={remote.loading}>
            {t('admin.switches.refresh')}
          </Button>
        }
      />
      <ResultNote result={result} onDismiss={() => setResult(null)} />
      {remote.error !== null && <ErrorNotice error={remote.error} onRetry={remote.retry} />}
      {view === undefined && remote.error === null && <Spinner label={t('admin.switches.loading')} />}

      {view !== undefined && (
        <>
          <Summary view={view} />
          <PanicCard row={switchRow(view, 'panic')} onAsk={(action) => setAsking({ name: 'panic', action })} />
          <section aria-labelledby="switches-modules-h" className="flex flex-col gap-3">
            <div>
              <h2 id="switches-modules-h" className="text-xl font-semibold text-fg">
                {t('admin.switches.modules.title')}
              </h2>
              <p className="mt-1 max-w-prose text-base text-fg-muted">{t('admin.switches.modules.intro')}</p>
            </div>
            <ul className="flex flex-col gap-3">
              {KILL_SWITCHES.map((name) => {
                const module = name.slice('kill_'.length)
                return (
                  <li key={name}>
                    <ModuleCard module={module} killSwitch={switchRow(view, name)} halt={moduleRow(view, module)} onAsk={(action) => setAsking({ name, action })} />
                  </li>
                )
              })}
            </ul>
          </section>
          <p className="text-sm text-fg-muted">{t('admin.switches.refreshing', { seconds: FAST_POLL_MS / 1000, idle: IDLE_POLL_MS / 1000 })}</p>
        </>
      )}

      {asking !== null && (
        <SwitchDialog
          key={`${asking.name}/${asking.action}`}
          name={asking.name}
          action={asking.action}
          onClose={() => setAsking(null)}
          onDone={(row) => done(asking.name, asking.action, row)}
          onStale={() => void remote.refresh()}
        />
      )}
    </div>
  )
}

/** One sentence on top: the state of the whole platform, in a polite live region that is always in the page. */
function Summary({ view }: { view: SwitchesView }) {
  const panic = switchRow(view, 'panic')?.engaged === true
  const halted = haltedModules(view)
  const unsettled = view.modules.filter((m) => m.configured && !m.converged).map((m) => moduleShort(m.module))
  let text = t('admin.switches.summary.clear')
  if (panic) text = t('admin.switches.summary.panic')
  else if (halted.length > 0) text = t('admin.switches.summary.kill', { modules: listOf(halted.map(moduleShort)) })
  else if (unsettled.length > 0) text = t('admin.switches.summary.restoring', { modules: listOf(unsettled) })
  const engaged = anyEngaged(view)
  return (
    <p
      role="status"
      aria-label={t('admin.switches.summary.region')}
      data-testid="switches-summary"
      className={engaged ? 'rounded-md border-2 border-danger bg-status-invalid-bg px-4 py-2 text-base font-medium text-status-invalid' : 'rounded-md bg-status-valid-bg px-4 py-2 text-base text-status-valid'}
    >
      {text}
    </p>
  )
}

/** Who, when and why of the last change of a switch, in words. */
function LastChange({ row }: { row: SwitchRow }) {
  if (row.changed_by_name === null && row.reason === null) return <p className="text-sm text-fg-muted">{t('admin.switches.state.never')}</p>
  const time = formatDateTime(row.changed_at)
  const who = row.changed_by_name
  const line = row.engaged
    ? who === null
      ? t('admin.switches.state.engagedUnknown', { time })
      : t('admin.switches.state.engagedBy', { name: who, time })
    : who === null
      ? t('admin.switches.state.releasedUnknown', { time })
      : t('admin.switches.state.releasedBy', { name: who, time })
  return (
    <div className="flex flex-col gap-0.5 text-sm text-fg">
      <p>{line}</p>
      {row.reason !== null && <p className="break-words text-fg-muted">{t('admin.switches.state.reason', { reason: row.reason })}</p>}
    </div>
  )
}

function SwitchBadge({ engaged }: { engaged: boolean }) {
  return <StatusBadge status={engaged ? 'invalid' : 'valid'} label={t(engaged ? 'admin.switches.state.engaged' : 'admin.switches.state.off')} />
}

function PanicCard({ row, onAsk }: { row: SwitchRow | undefined; onAsk: (action: SwitchAction) => void }) {
  const engaged = row?.engaged === true
  return (
    <section
      aria-labelledby="switches-panic-h"
      data-testid="switch-panic"
      className="flex flex-col gap-3 rounded-lg border-2 border-danger bg-raised p-4"
    >
      <div className="flex flex-wrap items-center gap-3">
        <h2 id="switches-panic-h" className="text-xl font-semibold text-fg">
          {t('admin.switches.panic.title')}
        </h2>
        <SwitchBadge engaged={engaged} />
      </div>
      <p className="max-w-prose text-base text-fg-muted">{t('admin.switches.panic.about')}</p>
      {row !== undefined && <LastChange row={row} />}
      <div>
        {engaged ? (
          <Button variant="primary" onClick={() => onAsk('release')}>
            {t('admin.switches.release.panic')}
          </Button>
        ) : (
          <Button variant="danger" disabled={row === undefined} onClick={() => onAsk('engage')}>
            {t('admin.switches.engage.panic')}
          </Button>
        )}
      </div>
    </section>
  )
}

function moduleLine(phase: ModulePhase, halt: ModuleHalt): string {
  const module = moduleName(halt.module)
  const observed = observedText(halt.observed)
  const unread = halt.observed === null
  switch (phase) {
    case 'notConfigured':
      return t('admin.switches.module.line.notConfigured', { module })
    case 'halted':
      return t('admin.switches.module.line.halted', { module, observed })
    case 'halting':
      return unread ? t('admin.switches.module.line.haltingUnread', { module }) : t('admin.switches.module.line.halting', { module, observed })
    case 'restoring':
      return unread ? t('admin.switches.module.line.restoringUnread', { module }) : t('admin.switches.module.line.restoring', { module, observed })
    default:
      return t('admin.switches.module.line.running', { module })
  }
}

function ModuleCard({ module, killSwitch, halt, onAsk }: { module: string; killSwitch: SwitchRow | undefined; halt: ModuleHalt | undefined; onAsk: (action: SwitchAction) => void }) {
  const engaged = killSwitch?.engaged === true
  const phase = halt === undefined ? null : phaseOf(halt)
  const short = moduleShort(module)
  return (
    <section aria-labelledby={`switches-${module}-h`} data-testid={`switch-module-${module}`} className="flex flex-col gap-3 rounded-lg border border-border bg-raised p-4">
      <div className="flex flex-wrap items-center gap-3">
        <h3 id={`switches-${module}-h`} className="text-lg font-semibold text-fg">
          {moduleName(module)}
        </h3>
        {phase !== null && <StatusBadge status={phaseToken(phase)} label={t(`admin.switches.module.badge.${phase}`)} />}
      </div>
      {halt !== undefined && phase !== null && (
        <div className="flex flex-col gap-0.5">
          <p data-testid={`switch-module-line-${module}`} className="text-base text-fg">
            {moduleLine(phase, halt)}
          </p>
          {halt.since !== null && <p className="text-sm text-fg-muted">{t('admin.switches.module.since', { time: formatDateTime(halt.since) })}</p>}
        </div>
      )}
      <div className="flex flex-col gap-2 border-t border-border pt-3">
        <div className="flex flex-wrap items-center gap-3">
          <p className="text-sm font-medium text-fg">{t('admin.switches.module.kill')}</p>
          <SwitchBadge engaged={engaged} />
        </div>
        {killSwitch !== undefined && <LastChange row={killSwitch} />}
        <div>
          {engaged ? (
            <Button size="sm" variant="primary" aria-label={t('admin.switches.release.kill', { module: short })} onClick={() => onAsk('release')}>
              {t('admin.switches.release')}
            </Button>
          ) : (
            <Button size="sm" variant="danger" disabled={killSwitch === undefined} aria-label={t('admin.switches.engage.kill', { module: short })} onClick={() => onAsk('engage')}>
              {t('admin.switches.engage')}
            </Button>
          )}
        </div>
      </div>
    </section>
  )
}
