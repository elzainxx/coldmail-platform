// The box that shows an enrolment code ONCE: the code in one read-only field, its end time, a Copy button and Done. The code comes from the holder (codeHolder.ts) and is read while rendering; the
// text of this box is the only place it is on the page. Copy writes it to the clipboard through the browser's own API and says whether that worked, in words that never repeat the code.
import { useEffect, useId, useRef, useState } from 'react'
import { t } from '../../../copy/index.ts'
import { Button, CopyIcon, TextInput } from '../../../ui/index.ts'
import { formatDateTime } from '../users/words.ts'
import type { HeldCode } from './codeHolder.ts'

export interface EnrolmentCodePanelProps {
  held: HeldCode
  onDone: () => void
}

export function EnrolmentCodePanel({ held, onDone }: EnrolmentCodePanelProps) {
  const labelId = useId()
  const [copy, setCopy] = useState<'idle' | 'copied' | 'failed'>('idle')
  const doneRef = useRef<HTMLButtonElement>(null)

  // the box has appeared in place of a form that had focus: keep the keyboard inside it
  useEffect(() => {
    doneRef.current?.focus()
  }, [])

  const copyCode = async () => {
    try {
      await navigator.clipboard.writeText(held.code)
      setCopy('copied')
    } catch {
      setCopy('failed')
    }
  }

  return (
    <section aria-label={t('admin.admins.code.title', { name: held.name })} data-testid="enrolment-code-panel" className="flex flex-col gap-4 rounded-panel bg-surface-sunk p-card hairline-ring">
      <h3 className="text-base font-semibold text-ink">{t('admin.admins.code.title', { name: held.name })}</h3>
      <p className="text-sm text-ink-2">{t('admin.admins.code.once', { name: held.name })}</p>
      <div className="flex flex-col gap-2">
        <label id={labelId} htmlFor={`${labelId}-field`} className="text-sm font-medium text-ink">
          {t('admin.admins.code.label')}
        </label>
        <div className="flex flex-wrap items-center gap-3">
          <TextInput
            id={`${labelId}-field`}
            type="text"
            readOnly
            data-testid="enrolment-code-value"
            autoComplete="off"
            spellCheck={false}
            value={held.code}
            className="min-w-0 flex-1 font-mono tracking-wider select-all"
            onFocus={(e) => e.currentTarget.select()}
          />
          <Button onClick={() => void copyCode()}>
            <CopyIcon /> {t('admin.admins.code.copy')}
          </Button>
        </div>
        <div role="status" aria-live="polite" className="text-sm text-stone">
          {copy === 'copied' ? t('admin.admins.code.copied') : copy === 'failed' ? t('admin.admins.code.copyFailed') : ''}
        </div>
      </div>
      <p className="text-sm text-stone">
        <time dateTime={held.expiresAt}>{t('admin.admins.code.expires', { time: formatDateTime(held.expiresAt) })}</time>
      </p>
      <p className="text-sm text-stone">{t('admin.admins.code.next')}</p>
      <div>
        <Button ref={doneRef} variant="primary" onClick={onDone}>
          {t('admin.admins.code.done')}
        </Button>
      </div>
    </section>
  )
}

/** The sentence that says a code left the page (shown in place of the box, in a live region). */
export function CodeGoneNote() {
  return <p className="rounded-panel bg-status-sent-bg px-4 py-3 text-sm text-status-sent">{t('admin.admins.code.gone')}</p>
}
