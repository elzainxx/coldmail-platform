// The health screen's last panel (Phase 8, chunks A4 and B2): what the platform knows of module 3's credential reveal ("break-glass": on, off or NOT KNOWN YET: unknown is never shown as off), and the button
// that sends a TEST ALERT through the same path every real alert takes. The test is an administrator's act: the platform writes its audit row first and only then hands the alert on, and the answer says how it
// will be delivered (the alert address, or only the log of the server when none is set up). Delivery is asynchronous: "handed on" is not "arrived", and the sentence says to look at the receiver.
import { useState, type FormEvent } from 'react'
import { adminAlertsApi } from '../../../api/adminAdmins.ts'
import type { BreakGlassWatch, TestAlertResult } from '../../../api/adminTypesAdmins.ts'
import { t, type CopyKey } from '../../../copy/index.ts'
import { Button, FormField, StatusBadge, TextInput } from '../../../ui/index.ts'
import { ActionResult, REASON_MAX, REASON_MIN, reasonLength, reasonErrorOf, useAction } from '../users/adminForm.tsx'
import { formatWhen } from './words.ts'

const STATE_BADGE: Record<BreakGlassWatch['state'], { status: 'invalid' | 'valid' | 'unknown'; label: CopyKey; note: CopyKey }> = {
  on: { status: 'invalid', label: 'admin.modules.alerts.breakglass.on', note: 'admin.modules.alerts.breakglass.onNote' },
  off: { status: 'valid', label: 'admin.modules.alerts.breakglass.off', note: 'admin.modules.alerts.breakglass.offNote' },
  unknown: { status: 'unknown', label: 'admin.modules.alerts.breakglass.unknown', note: 'admin.modules.alerts.breakglass.unknownNote' },
}

/** An answer this app does not know (a platform that predates the watch, a word it has no line for) is "not known", never "off". */
function stateOf(watch: BreakGlassWatch | undefined): BreakGlassWatch['state'] {
  return watch?.state === 'on' || watch?.state === 'off' ? watch.state : 'unknown'
}

function testAlertSentence(res: TestAlertResult): string {
  if (!res.queued) return t('admin.modules.alerts.test.notQueued')
  return t(res.delivery === 'webhook' ? 'admin.modules.alerts.test.webhook' : 'admin.modules.alerts.test.logOnly')
}

export function AlertsPanel({ watch }: { watch: BreakGlassWatch | undefined }) {
  const runner = useAction()
  const [reason, setReason] = useState('')
  const [reasonError, setReasonError] = useState<string | null>(null)
  const state = stateOf(watch)
  const badge = STATE_BADGE[state]

  const send = async (e: FormEvent) => {
    e.preventDefault()
    const trimmed = reason.trim()
    const n = reasonLength(trimmed)
    // an empty reason is no reason; one that is given must be 3 to 500 characters
    if (trimmed !== '' && (n < REASON_MIN || n > REASON_MAX)) {
      setReasonError(t('admin.modules.alerts.test.reason.invalid'))
      return
    }
    setReasonError(null)
    await runner.run(() => adminAlertsApi.test(trimmed === '' ? undefined : trimmed), testAlertSentence)
  }

  const refused = reasonErrorOf(runner.failure)
  return (
    <section aria-labelledby="modules-alerts-h" className="rounded-card bg-surface hairline-ring">
      <h3 id="modules-alerts-h" className="border-b border-hairline-soft px-card py-4 text-lg font-semibold text-ink">
        {t('admin.modules.alerts.title')}
      </h3>
      <div className="grid gap-8 p-card md:grid-cols-2">
        <div data-testid="admin-breakglass-watch" className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-sm text-stone">{t('admin.modules.alerts.breakglass.label')}</span>
            <StatusBadge status={badge.status} label={t(badge.label)} />
          </div>
          <p className="text-sm text-stone">{t(badge.note)}</p>
          {watch?.since != null && state !== 'unknown' && <p className="text-sm text-stone tabular-nums">{t('admin.modules.alerts.breakglass.since', { time: formatWhen(watch.since) })}</p>}
          {watch?.last_probe != null && <p className="text-sm text-stone tabular-nums">{t('admin.modules.alerts.breakglass.lastProbe', { time: formatWhen(watch.last_probe, true) })}</p>}
        </div>
        <form onSubmit={(e) => void send(e)} noValidate className="flex flex-col gap-4">
          <p className="text-sm text-stone">{t('admin.modules.alerts.test.intro')}</p>
          <FormField label={t('admin.modules.alerts.test.reason.label')} hint={t('admin.modules.alerts.test.reason.hint')} error={reasonError ?? refused}>
            <TextInput name="alert-reason" autoComplete="off" value={reason} onChange={(e) => setReason(e.target.value)} />
          </FormField>
          <ActionResult runner={runner} hideFailure={refused !== null} />
          <div>
            <Button type="submit" busy={runner.busy}>
              {runner.busy ? t('admin.modules.alerts.test.working') : t('admin.modules.alerts.test.button')}
            </Button>
          </div>
        </form>
      </div>
    </section>
  )
}
