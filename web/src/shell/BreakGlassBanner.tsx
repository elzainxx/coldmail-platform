// The one persistent bar on EVERY admin page while module 3's credential reveal ("break-glass") is on (Phase 8, chunk A4). The platform watches module 3 and says so in `break_glass` of
// GET /v1/admin/me: `on`, `off` or `unknown`. Only `on` is a bar: `unknown` is never shown as "off" and never as "on" here (the health screen has the quieter indicator for it), so a platform that
// could not tell does not cry wolf on every page. The sentence is the catalogue's; it names the runbook's procedure as plain text, never as a link.
//
// Not noisy on purpose: a polite live region that is always in the page (a screen reader hears the sentence once, when it appears), one bar, no animation, no dialog. It asks the platform again every
// minute while the tab is visible (the platform itself probes module 3 about once a minute), so a break-glass that is switched off disappears from the page without a reload.
import { adminMeApi } from '../api/adminAdmins.ts'
import { usePolling } from '../api/poll.ts'
import { t } from '../copy/index.ts'
import { formatDateTime } from '../pages/admin/users/words.ts'
import { useRemote } from '../pages/jobs/useRemote.ts'
import { StatusDot } from '../ui/index.ts'

/** How often the bar asks the platform again while the tab is visible. */
export const BREAKGLASS_POLL_MS = 60_000

export function BreakGlassBanner() {
  const me = useRemote((signal) => adminMeApi.get({ signal }), [])
  usePolling((signal) => me.refresh(signal), BREAKGLASS_POLL_MS)
  const watch = me.data?.break_glass
  const on = watch?.state === 'on'
  return (
    <div role="status" aria-live="polite" data-testid="breakglass-banner-region">
      {on && (
        <div data-testid="breakglass-banner" className="flex items-start gap-3 rounded-panel border border-status-risky-dot bg-status-risky-bg px-5 py-3 text-sm text-status-risky">
          <StatusDot status="risky" size={10} className="mt-1.5" />
          <p>
            <strong className="font-semibold">{t('admin.banner.breakglass.title')}</strong> {t('admin.banner.breakglass.body')}
            {watch.since !== null && watch.since !== undefined && <> {t('admin.banner.breakglass.since', { time: formatDateTime(watch.since) })}</>}
          </p>
        </div>
      )}
    </div>
  )
}
