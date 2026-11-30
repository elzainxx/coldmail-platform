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
import { Button, PageHeader, Section, Spinner, StatusBadge, StatusDot, cx } from '../../../ui/index.ts'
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
    <div>
      <PageHeader
        title={t('admin.switches.title')}
        description={t('admin.switches.intro')}
        actions={
          <Button onClick={remote.retry} busy={remote.loading}>
            {t('admin.switches.refresh')}
          </Button>
        }
      />
      <div className="flex flex-col gap-section">
        <div className="flex flex-col gap-6">
          <ResultNote result={result} onDismiss={() => setResult(null)} />
          {remote.error !== null && <ErrorNotice error={remote.error} onRetry={remote.retry} />}
          {view === undefined && remote.error === null && <Spinner label={t('admin.switches.loading')} />}
          {view !== undefined && (
            <>
              <Summary view={view} />
              <PanicCard row={switchRow(view, 'panic')} onAsk={(action) => setAsking({ name: 'panic', action })} />
            </>
          )}
        </div>

        {view !== undefined && (
          <>
            <Section title={t('admin.switches.modules.title')} description={t('admin.switches.modules.intro')}>
              <ul className="grid gap-6 xl:grid-cols-3">
                {KILL_SWITCHES.map((name) => {
                  const module = name.slice('kill_'.length)
                  return (
                    <li key={name} className="flex">
                      <ModuleCard module={module} killSwitch={switchRow(view, name)} halt={moduleRow(view, module)} onAsk={(action) => setAsking({ name, action })} />
                    </li>
                  )
                })}
              </ul>
            </Section>
            <p className="text-sm text-stone">{t('admin.switches.refreshing', { seconds: FAST_POLL_MS / 1000, idle: IDLE_POLL_MS / 1000 })}</p>
          </>
        )}
      </div>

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
  // a switch that is engaged is the invalid family (the word is in the sentence), a module still being put back the risky one, nothing asked of any module the valid one
  const tone = engaged ? 'invalid' : unsettled.length > 0 ? 'risky' : 'valid'
  return (
    <p
      role="status"
      aria-label={t('admin.switches.summary.region')}
      data-testid="switches-summary"
      data-tone={tone}
      className={cx(
        'flex items-center gap-3 rounded-panel px-5 py-3 text-base',
        tone === 'invalid' && 'border border-status-invalid-dot bg-status-invalid-bg font-medium text-status-invalid',
        tone === 'risky' && 'border border-status-risky-dot bg-status-risky-bg font-medium text-status-risky',
        tone === 'valid' && 'bg-status-valid-bg text-status-valid',
      )}
    >
      <StatusDot status={tone} size={10} />
      <span>{text}</span>
    </p>
  )
}

/** Who, when and why of the last change of a switch, in words. */
function LastChange({ row }: { row: SwitchRow }) {
  if (row.changed_by_name === null && row.reason === null) return <p className="text-sm text-stone">{t('admin.switches.state.never')}</p>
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
    <div className="flex flex-col gap-1 text-sm text-ink-2">
      <p className="tabular-nums">{line}</p>
      {row.reason !== null && <p className="break-words text-stone">{t('admin.switches.state.reason', { reason: row.reason })}</p>}
    </div>
  )
}

function SwitchBadge({ engaged }: { engaged: boolean }) {
  return <StatusBadge status={engaged ? 'invalid' : 'valid'} label={t(engaged ? 'admin.switches.state.engaged' : 'admin.switches.state.off')} />
}

/**
 * The panic switch: the one big control. At rest it is a hairline card whose button is a danger pill; ENGAGED, the card's edge turns to the invalid family's dot colour and its badge says "Engaged"
 * (a word and a colour), and the one action left is to release it.
 */
function PanicCard({ row, onAsk }: { row: SwitchRow | undefined; onAsk: (action: SwitchAction) => void }) {
  const engaged = row?.engaged === true
  return (
    <section
      aria-labelledby="switches-panic-h"
      data-testid="switch-panic"
      data-engaged={engaged}
      className={cx('flex flex-col gap-6 rounded-card bg-surface p-card-lg md:flex-row md:items-center md:justify-between', engaged ? 'border border-status-invalid-dot' : 'hairline-ring')}
    >
      <div className="flex min-w-0 flex-col gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <h2 id="switches-panic-h" className="text-xl font-semibold text-ink">
            {t('admin.switches.panic.title')}
          </h2>
          <SwitchBadge engaged={engaged} />
        </div>
        <p className="max-w-prose text-base text-stone">{t('admin.switches.panic.about')}</p>
        {row !== undefined && <LastChange row={row} />}
      </div>
      <div className="shrink-0">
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
    <section aria-labelledby={`switches-${module}-h`} data-testid={`switch-module-${module}`} data-engaged={engaged} className={cx('flex w-full flex-col gap-4 rounded-card bg-surface p-card', engaged ? 'border border-status-invalid-dot' : 'hairline-ring')}>
      <div className="flex flex-wrap items-center gap-3">
        <h3 id={`switches-${module}-h`} className="text-lg font-semibold text-ink">
          {moduleName(module)}
        </h3>
        {phase !== null && <StatusBadge status={phaseToken(phase)} label={t(`admin.switches.module.badge.${phase}`)} />}
      </div>
      {halt !== undefined && phase !== null && (
        <div className="flex flex-col gap-1">
          <p data-testid={`switch-module-line-${module}`} className="text-base text-ink-2">
            {moduleLine(phase, halt)}
          </p>
          {halt.since !== null && <p className="text-sm text-stone tabular-nums">{t('admin.switches.module.since', { time: formatDateTime(halt.since) })}</p>}
        </div>
      )}
      <div className="mt-auto flex flex-col gap-3 border-t border-hairline-soft pt-4">
        <div className="flex flex-wrap items-center gap-3">
          <p className="text-sm font-medium text-ink">{t('admin.switches.module.kill')}</p>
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
