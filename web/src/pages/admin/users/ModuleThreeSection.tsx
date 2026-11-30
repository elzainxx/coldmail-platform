// Module 3 for one user: what the entitlement is, what the platform WANTS module 3 to be against what it was last SEEN as (in words, with a status), and the two changes: enable (with an
// optional end date) and disable. Each asks for a reason, says what it did, and cannot be sent twice.
import { useId, useState, type FormEvent } from 'react'
import { adminUsersApi } from '../../../api/adminUsers.ts'
import type { AdminM3Detail } from '../../../api/adminTypesUsers.ts'
import { t } from '../../../copy/index.ts'
import { Button, Card, FormField, StatusBadge, TextInput } from '../../../ui/index.ts'
import { ActionResult, ReasonField, reasonErrorOf, reasonProblem, useAction } from './adminForm.tsx'
import { ReasonActionForm } from './ReasonActionForm.tsx'
import { formatDateTime, m3Word, m3WordToken } from './words.ts'

/**
 * An RFC 3339 instant (UTC, no fraction) for what a `datetime-local` box holds (a local time with no zone: "2027-03-31T18:00"); '' for an empty box; null for text that is no date and time.
 * The box's own value is already "YYYY-MM-DDTHH:MM" or empty when the browser could read what was typed, and the same text is accepted if a browser shows a plain text box.
 */
export function untilToInstant(text: string): string | null | '' {
  const s = text.trim()
  if (s === '') return ''
  if (!/^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(:\d{2})?$/.test(s)) return null
  const when = new Date(s.replace(' ', 'T'))
  if (Number.isNaN(when.getTime())) return null
  return when.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

function EnableForm({ userId, email, onDone }: { userId: string; email: string; onDone: (m3: AdminM3Detail) => void }) {
  const runner = useAction()
  const [until, setUntil] = useState('')
  const [reason, setReason] = useState('')
  const [untilError, setUntilError] = useState<string | null>(null)
  const [reasonError, setReasonError] = useState<string | null>(null)
  const headingId = useId()

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const instant = untilToInstant(until)
    const problem = reasonProblem(reason)
    setUntilError(instant === null ? t('admin.users.m3.untilInvalid') : null)
    setReasonError(problem === null ? null : t(problem))
    if (instant === null || problem !== null) return
    const result = await runner.run(
      () => adminUsersApi.m3Enable(userId, { ...(instant === '' ? {} : { until: instant }), reason: reason.trim() }),
      () => (instant === '' ? t('admin.users.m3.enableDone', { email }) : t('admin.users.m3.enableDoneUntil', { email, date: formatDateTime(instant) })),
    )
    if (result.ok) {
      setUntil('')
      setReason('')
      onDone(result.value.m3)
    }
  }

  const refused = runner.failure
  const reasonRefused = reasonErrorOf(refused)
  const untilRefused = refused?.code === 'validation_failed' && refused.field === 'until' ? refused.text : null
  return (
    <form method="post" noValidate aria-labelledby={headingId} onSubmit={(e) => void submit(e)} className="flex flex-col gap-4">
      <div>
        <h3 id={headingId} className="text-base font-semibold text-ink">
          {t('admin.users.m3.enableTitle')}
        </h3>
        <p className="mt-1 text-sm text-stone">{t('admin.users.m3.enableIntro')}</p>
      </div>
      <FormField label={t('admin.users.m3.untilLabel')} hint={t('admin.users.m3.untilHint')} error={untilError ?? untilRefused} optional>
        <TextInput name="until" type="datetime-local" autoComplete="off" value={until} onChange={(e) => setUntil(e.target.value)} />
      </FormField>
      <ReasonField value={reason} onChange={setReason} error={reasonError ?? reasonRefused} />
      <div>
        <Button type="submit" variant="primary" busy={runner.busy}>
          {t('admin.users.m3.enableSubmit')}
        </Button>
      </div>
      <ActionResult runner={runner} hideFailure={reasonRefused !== null || untilRefused !== null} />
    </form>
  )
}

export interface ModuleThreeSectionProps {
  userId: string
  email: string
  m3: AdminM3Detail
  /** the entitlement changed: the screen asks for the user again (and takes the new state from the answer meanwhile) */
  onChanged: (m3: AdminM3Detail) => void
}

export function ModuleThreeSection({ userId, email, m3, onChanged }: ModuleThreeSectionProps) {
  return (
    <Card title={t('admin.users.m3.title')}>
      <div className="flex flex-col gap-6">
        <dl className="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-[max-content_1fr]">
          <dt className="text-sm font-medium text-stone">{t('admin.users.m3.status')}</dt>
          <dd>
            {!m3.enabled && t('admin.users.m3.notEnabled')}
            {m3.enabled && m3.until === null && t('admin.users.m3.enabledNoEnd')}
            {m3.enabled && m3.until !== null && (
              <>
                {t('admin.users.m3.enabled')} <time dateTime={m3.until}>{t('admin.users.m3.until', { date: formatDateTime(m3.until) })}</time>
              </>
            )}
          </dd>
          <dt className="text-sm font-medium text-stone">{t('admin.users.m3.wanted')}</dt>
          <dd>
            <StatusBadge status={m3WordToken(m3.wanted)} label={m3Word(m3.wanted)} />
          </dd>
          <dt className="text-sm font-medium text-stone">{t('admin.users.m3.observed')}</dt>
          <dd>
            <StatusBadge status={m3WordToken(m3.observed)} label={m3Word(m3.observed)} />
          </dd>
          <dt className="text-sm font-medium text-stone">{t('admin.users.m3.converged')}</dt>
          <dd>
            <StatusBadge status={m3.converged ? 'valid' : 'risky'} label={t(m3.converged ? 'admin.users.sync.inStep' : 'admin.users.sync.notInStep')} />{' '}
            <span className="text-sm text-stone">{t(m3.converged ? 'admin.users.m3.convergedNote' : 'admin.users.m3.notConvergedNote')}</span>
          </dd>
        </dl>
        <div className="grid gap-8 border-t border-hairline-soft pt-6 lg:grid-cols-2">
          <EnableForm userId={userId} email={email} onDone={onChanged} />
          <ReasonActionForm
            title={t('admin.users.m3.disableTitle')}
            intro={t('admin.users.m3.disableIntro')}
            submitLabel={t('admin.users.m3.disableSubmit')}
            variant="danger"
            send={(reason) => adminUsersApi.m3Disable(userId, reason)}
            success={() => t('admin.users.m3.disableDone', { email })}
            overrides={{ conflict: 'admin.users.m3.disableConflict' }}
            onDone={(res) => onChanged(res.m3)}
          />
        </div>
      </div>
    </Card>
  )
}
