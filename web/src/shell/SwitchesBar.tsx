// The one persistent bar on EVERY admin page while a switch is engaged (Phase 8, chunk B1): the panic switch, or the kill switch of one or more modules, or (a calmer line) a release whose modules
// have not all been put back yet. It is its own component with its own mount point in the admin shell (shell/AdminArea.tsx, next to the break-glass bar): the two never share state.
//
// The platform answers `GET /v1/admin/switches` for any instance, so the bar asks every 5 seconds while anything is engaged or a module has not caught up, and every 30 seconds otherwise; the
// switches page tells the bar what it has just read (pages/admin/switches/bus.ts) so a change shows at once. A failure to read says nothing: no bar is better than a wrong one, and the
// page itself shows the error. Not noisy on purpose: a polite live region that is always in the page, one bar, no animation, no dialog.
import { useEffect } from 'react'
import { adminSwitchesApi } from '../api/adminSwitches.ts'
import { usePolling } from '../api/poll.ts'
import { t } from '../copy/index.ts'
import { subscribeSwitches } from '../pages/admin/switches/bus.ts'
import { anyUnconverged, listOf, pollMs, switchRow } from '../pages/admin/switches/words.ts'
import { formatDateTime } from '../pages/admin/users/words.ts'
import { moduleShort } from '../pages/admin/modules/words.ts'
import { useRemote } from '../pages/jobs/useRemote.ts'
import { Link } from '../router.tsx'
import { cx, StatusDot } from '../ui/index.ts'

export function SwitchesBar() {
  const remote = useRemote((signal) => adminSwitchesApi.get({ signal }), [])
  const view = remote.data
  usePolling((signal) => remote.refresh(signal), pollMs(view))
  const { replace } = remote
  useEffect(() => subscribeSwitches((v) => replace(v)), [replace])

  const panic = switchRow(view, 'panic')
  const killed = (view?.switches ?? []).filter((s) => s.engaged && s.name.startsWith('kill_')).map((s) => s.name.slice('kill_'.length))
  const restoring = view !== undefined && !panic?.engaged && killed.length === 0 && anyUnconverged(view)
  const unsettled = (view?.modules ?? []).filter((m) => m.configured && !m.converged).map((m) => m.module)

  let tone: 'engaged' | 'restoring' | null = null
  let title = ''
  let body = ''
  let since: string | null = null
  let by: string | null = null
  if (panic?.engaged === true) {
    tone = 'engaged'
    title = t('admin.switches.bar.panic.title')
    body = t('admin.switches.bar.panic.body')
    since = panic.changed_at
    by = panic.changed_by_name
  } else if (killed.length > 0) {
    tone = 'engaged'
    title = t('admin.switches.bar.kill.title')
    body = t('admin.switches.bar.kill.body', { modules: listOf(killed.map(moduleShort)) })
    const first = switchRow(view, `kill_${killed[0]}`)
    since = first?.changed_at ?? null
    by = first?.changed_by_name ?? null
  } else if (restoring) {
    tone = 'restoring'
    title = t('admin.switches.bar.restoring.title')
    body = t('admin.switches.bar.restoring.body', { modules: listOf(unsettled.map(moduleShort)) })
  }

  return (
    <div aria-live="polite" aria-atomic="true" data-testid="switches-bar-region">
      {tone !== null && (
        <div
          role="group"
          aria-label={t('admin.switches.bar.region')}
          data-testid="switches-bar"
          data-tone={tone}
          className={cx(
            'flex flex-wrap items-center justify-between gap-x-4 gap-y-2 rounded-panel border px-5 py-3 text-sm',
            tone === 'engaged' ? 'border-status-invalid-dot bg-status-invalid-bg text-status-invalid' : 'border-status-risky-dot bg-status-risky-bg text-status-risky',
          )}
        >
          <p className="flex items-start gap-3">
            <StatusDot status={tone === 'engaged' ? 'invalid' : 'risky'} size={10} className="mt-1.5" />
            <span>
              <strong className="font-semibold">{title}</strong> {body}
              {by !== null && tone === 'engaged' && <> {t('admin.switches.bar.by', { name: by })}</>}
              {since !== null && tone === 'engaged' && <> {t('admin.switches.bar.since', { time: formatDateTime(since) })}</>}
            </span>
          </p>
          <Link to="/admin/switches" className="font-medium text-current underline">
            {t('admin.switches.bar.open')}
          </Link>
        </div>
      )}
    </div>
  )
}
