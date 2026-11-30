// /admin/break-glass: reveal the SMTP credentials of ONE module 3 account (decisions 14 and 16 of Docs/phase-7-spec.md). Its own screen, apart from monitoring, in a bordered warning panel.
//
// Five things must be in place and none can be skipped: the account (1), the reason (2), the account id typed again (3), a code from the authenticator app entered a moment ago (4)
// and then the button (5), which stays off until the four are done. The code is checked by `verifyFreshMfa`, which replaces the session's token with one whose latest second-factor
// check is now; the platform then judges the reveal by THAT token (a stale one is `mfa_stale` and the screen asks for a new code). A reveal that works resets the whole flow: the next one
// needs its own reason, confirmation and code.
//
// THE SECRET. The answer is moved at once into the one holder (secretHolder.ts), the field of the answer is overwritten, and the password is shown inside one read-only input
// (`data-testid="secret-value"`, hidden by default) for 60 seconds at most: it is wiped by Done, the timer, leaving the page, the tab being hidden and pagehide. It is in no state, context,
// store, address, title, toast, log or error message.
import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { adminBreakglassApi } from '../../../api/adminBreakglass.ts'
import type { ModuleAccount } from '../../../api/adminTypesModules.ts'
import { isApiError } from '../../../api/errors.ts'
import { useAdminMfa } from '../../../auth/adminMfa.ts'
import { verifyFreshMfa } from '../../../auth/mfa.ts'
import { errorReference, errorText, t } from '../../../copy/index.ts'
import { Button, FormField, PageHeader, StatusDot, TextInput } from '../../../ui/index.ts'
import { MfaCodeForm } from '../../auth/MfaCodeForm.tsx'
import { ReasonField, isReasonRefusal, reasonProblem } from '../modules/ReasonDialog.tsx'
import { AccountPicker } from './AccountPicker.tsx'
import { useSecretHolder, type Revealed, type WipeReason } from './secretHolder.ts'

/** A canonical lower-case uuid, the only form the platform accepts as an account id. */
const ACCOUNT_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/

/** How long this page treats an accepted code as fresh. The platform decides (its default is two minutes); this is shorter, so a stale code is asked for again before the platform has to say so. */
export const FRESH_CODE_MS = 60_000

const GONE_TEXT = {
  done: 'admin.breakglass.gone.done',
  timeout: 'admin.breakglass.gone.timeout',
  hidden: 'admin.breakglass.gone.hidden',
  left: 'admin.breakglass.gone.left',
} as const satisfies Record<WipeReason, string>

interface Failure {
  text: string
  reference: string | null
}

export function BreakGlassPage() {
  const holder = useSecretHolder()
  // the platform's own factor of the administrator (GET /session/me), never one of the sign-in service's list; the page is only ever shown by the gate, which is open in this state alone
  const mfa = useAdminMfa()
  const factorId = mfa.status === 'ok' ? mfa.factorId : ''

  const [accountText, setAccountText] = useState('')
  const [chosenFrom, setChosenFrom] = useState<string | null>(null)
  const [reason, setReason] = useState('')
  const [confirm, setConfirm] = useState('')
  const [fresh, setFresh] = useState(false)
  /** why a new code is asked for: the platform said the one it had is too old, or the page's own minute ran out (the sentence itself) */
  const [mfaNote, setMfaNote] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const inflight = useRef(false)
  const [failure, setFailure] = useState<Failure | null>(null)
  const [accountError, setAccountError] = useState<string | null>(null)
  const [reasonError, setReasonError] = useState<string | null>(null)
  const [confirmError, setConfirmError] = useState<string | null>(null)

  const accountId = accountText.trim()
  const accountValid = ACCOUNT_ID.test(accountId)
  const reasonOk = reasonProblem(reason) === null
  const confirmOk = accountValid && confirm.trim() === accountId
  const stepsReady = accountValid && reasonOk && confirmOk
  const canReveal = stepsReady && fresh && !busy

  // An accepted code is fresh for a short while only.
  useEffect(() => {
    if (!fresh) return undefined
    const timer = setTimeout(() => {
      setFresh(false)
      setMfaNote(t('admin.breakglass.mfa.expired'))
    }, FRESH_CODE_MS)
    return () => clearTimeout(timer)
  }, [fresh])

  const choose = (a: ModuleAccount) => {
    setAccountText(a.id)
    setChosenFrom(a.from_address)
    setAccountError(null)
    setConfirmError(null)
  }

  const reveal = async () => {
    if (!canReveal || inflight.current) return
    inflight.current = true
    setBusy(true)
    setFailure(null)
    setAccountError(null)
    setReasonError(null)
    setConfirmError(null)
    try {
      const answer = await adminBreakglassApi.reveal({ account_id: accountId, reason: reason.trim(), confirm: confirm.trim() })
      // the secret goes into the one holder and is overwritten in the answer; nothing else keeps it
      const held: Revealed = { accountId: answer.account_id, host: answer.smtp_host, port: answer.smtp_port, username: answer.smtp_username, secret: answer.smtp_secret }
      answer.smtp_secret = ''
      holder.hold(held)
      // a reveal that worked ends the flow: the next one starts from nothing
      setAccountText('')
      setChosenFrom(null)
      setReason('')
      setConfirm('')
      setFresh(false)
      setMfaNote(null)
    } catch (err) {
      if (!isApiError(err)) {
        setFailure({ text: t('error.unknown'), reference: null })
      } else if (err.code === 'mfa_stale') {
        setFresh(false)
        setMfaNote(errorText(err)) // the shared line for a code that is too old
      } else if (err.code === 'module_failed' && err.reason === 'unsupported') {
        setFailure({ text: t('admin.breakglass.error.unsupported'), reference: errorReference(err) })
      } else if (err.code === 'validation_failed' && err.details?.['field'] === 'confirm') {
        setConfirmError(t('admin.breakglass.confirm.mismatch'))
      } else if (err.code === 'validation_failed' && err.details?.['field'] === 'account_id') {
        setAccountError(t('admin.breakglass.account.invalidServer'))
      } else if (isReasonRefusal(err)) {
        setReasonError(errorText(err))
      } else {
        setFailure({ text: errorText(err), reference: errorReference(err) })
      }
    } finally {
      inflight.current = false
      setBusy(false)
    }
  }

  // After the credentials leave and the page is left with nothing focused, put the keyboard back at the top of the page.
  const wasHeld = useRef(false)
  useEffect(() => {
    if (holder.held !== null) {
      wasHeld.current = true
    } else if (wasHeld.current) {
      wasHeld.current = false
      if (document.activeElement === document.body || document.activeElement === null) document.getElementById('main')?.focus()
    }
  }, [holder.held])

  return (
    <div>
      <PageHeader title={t('admin.breakglass.title')} description={t('admin.breakglass.intro')} />

      {/* the warning panel: a hairline card whose edge is the invalid family's colour (the owner's brief keeps break-glass in the risky and invalid tints) */}
      <div data-testid="breakglass-panel" className="flex flex-col gap-6 rounded-card border border-danger bg-surface p-card sm:p-card-lg">
        <section aria-labelledby="breakglass-warning-h" className="flex items-start gap-3 rounded-panel border border-status-risky-dot bg-status-risky-bg px-5 py-4 text-status-risky">
          <StatusDot status="risky" size={10} className="mt-2" />
          <div>
            <h2 id="breakglass-warning-h" className="text-lg font-semibold">
              {t('admin.breakglass.warning.title')}
            </h2>
            <p className="mt-1 text-base">{t('admin.breakglass.warning.body')}</p>
          </div>
        </section>

        <div role="status" aria-label={t('admin.breakglass.title')}>
          {holder.held === null && holder.gone !== null && (
            <p className="rounded-field bg-status-sent-bg px-4 py-3 text-sm text-status-sent">
              {t(GONE_TEXT[holder.gone])} {t('admin.breakglass.gone.again')}
            </p>
          )}
        </div>

        {holder.held !== null ? (
          <RevealedPanel held={holder.held} onDone={() => holder.wipe('done')} />
        ) : (
          <ol aria-label={t('admin.breakglass.flow.label')} className="flex flex-col gap-8">
            <li>
              <Step n={1} id="bg-step-account" title={t('admin.breakglass.account.title')}>
                <FormField
                  label={t('admin.breakglass.account.label')}
                  hint={chosenFrom === null ? t('admin.breakglass.account.hint') : `${t('admin.breakglass.account.hint')} ${t('admin.breakglass.account.chosen', { address: chosenFrom })}`}
                  error={accountError ?? (accountText.trim() !== '' && !accountValid ? t('admin.breakglass.account.invalid') : null)}
                  required
                >
                  <TextInput
                    name="account_id"
                    autoComplete="off"
                    autoCapitalize="none"
                    spellCheck={false}
                    value={accountText}
                    onChange={(e) => {
                      setAccountText(e.target.value)
                      setChosenFrom(null)
                    }}
                  />
                </FormField>
                <AccountPicker chosen={accountId} onChoose={choose} />
              </Step>
            </li>
            <li>
              <Step n={2} id="bg-step-reason" title={t('admin.breakglass.reason.title')}>
                <ReasonField value={reason} onChange={setReason} error={reasonError} />
              </Step>
            </li>
            <li>
              <Step n={3} id="bg-step-confirm" title={t('admin.breakglass.confirm.title')}>
                <FormField
                  label={t('admin.breakglass.confirm.label')}
                  hint={t('admin.breakglass.confirm.hint')}
                  error={confirmError ?? (confirm.trim() !== '' && confirm.trim() !== accountId ? t('admin.breakglass.confirm.mismatch') : null)}
                  required
                >
                  <TextInput name="confirm" autoComplete="off" autoCapitalize="none" spellCheck={false} value={confirm} onChange={(e) => setConfirm(e.target.value)} />
                </FormField>
              </Step>
            </li>
            <li>
              <Step n={4} id="bg-step-mfa" title={t('admin.breakglass.mfa.title')}>
                <p className="text-sm text-stone">{t('admin.breakglass.mfa.hint')}</p>
                {mfaNote !== null && (
                  <p role="alert" className="rounded-field bg-status-invalid-bg px-4 py-3 text-sm text-status-invalid">
                    {mfaNote}
                  </p>
                )}
                {fresh ? (
                  <p role="status" className="rounded-field bg-status-valid-bg px-4 py-3 text-sm text-status-valid">
                    {t('admin.breakglass.mfa.verified')}
                  </p>
                ) : (
                  <fieldset disabled={!stepsReady} className="min-w-0 border-0 p-0">
                    {!stepsReady && <p className="mb-2 text-sm text-stone">{t('admin.breakglass.mfa.locked')}</p>}
                    <MfaCodeForm
                      submitLabel={t('admin.breakglass.mfa.submit')}
                      workingLabel={t('admin.breakglass.mfa.working')}
                      onCode={async (code) => {
                        await verifyFreshMfa(factorId, code)
                        setMfaNote(null)
                        setFresh(true)
                      }}
                    />
                  </fieldset>
                )}
              </Step>
            </li>
            <li>
              <Step n={5} id="bg-step-reveal" title={t('admin.breakglass.reveal.title')}>
                {failure !== null && (
                  <div role="alert" className="rounded-field bg-status-invalid-bg px-4 py-3 text-sm text-status-invalid">
                    <p>{failure.text}</p>
                    {failure.reference !== null && <p className="mt-1 text-xs">{failure.reference}</p>}
                  </div>
                )}
                <p id="bg-reveal-hint" className="text-sm text-stone">
                  {t(canReveal ? 'admin.breakglass.reveal.ready' : 'admin.breakglass.reveal.waiting')}
                </p>
                <div>
                  <Button variant="danger" disabled={!canReveal} aria-describedby="bg-reveal-hint" onClick={() => void reveal()}>
                    {busy ? t('admin.breakglass.reveal.working') : t('admin.breakglass.reveal.button')}
                  </Button>
                </div>
              </Step>
            </li>
          </ol>
        )}
      </div>
    </div>
  )
}

/** One step: its number (decorative: the list is the order, and the heading is the name) beside a heading and what the step holds. */
function Step({ n, id, title, children }: { n: number; id: string; title: string; children: ReactNode }) {
  return (
    <div className="flex items-start gap-3 sm:gap-4">
      <span aria-hidden="true" className="flex size-8 shrink-0 items-center justify-center rounded-full bg-surface-sunk text-sm font-medium text-ink tabular-nums hairline-ring">
        {n}
      </span>
      <section aria-labelledby={id} className="flex min-w-0 flex-1 flex-col gap-4">
        <h2 id={id} className="pt-1 text-lg font-semibold text-ink">
          {title}
        </h2>
        {children}
      </section>
    </div>
  )
}

/** The credentials, once. The password is in the one input; Show and Hide only change how it is drawn. */
function RevealedPanel({ held, onDone }: { held: Revealed; onDone: () => void }) {
  const [shown, setShown] = useState(false)
  const [copy, setCopy] = useState<'copied' | 'failed' | null>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  const secretId = useId()
  const onceId = useId()

  useEffect(() => {
    heading.current?.focus()
  }, [])

  const copySecret = async () => {
    try {
      await navigator.clipboard.writeText(held.secret)
      setCopy('copied')
    } catch {
      setCopy('failed')
    }
  }

  return (
    <section aria-labelledby="bg-revealed-h" className="flex flex-col gap-4 rounded-card bg-surface p-card hairline-ring">
      <h2 id="bg-revealed-h" ref={heading} tabIndex={-1} className="text-lg font-semibold text-ink">
        {t('admin.breakglass.revealed.title')}
      </h2>
      <p id={onceId} className="rounded-field bg-status-risky-bg px-4 py-3 text-base font-medium text-status-risky">
        {t('admin.breakglass.revealed.once')}
      </p>
      <dl className="grid gap-4 sm:grid-cols-2">
        <div className="sm:col-span-2">
          <dt className="text-xs font-medium text-stone">{t('admin.breakglass.revealed.account')}</dt>
          <dd data-testid="secret-account" className="font-mono text-base break-all text-ink">
            {held.accountId}
          </dd>
        </div>
        <div>
          <dt className="text-xs font-medium text-stone">{t('admin.breakglass.revealed.host')}</dt>
          <dd data-testid="secret-host" className="font-mono text-base break-all text-ink">
            {held.host}
          </dd>
        </div>
        <div>
          <dt className="text-xs font-medium text-stone">{t('admin.breakglass.revealed.port')}</dt>
          <dd data-testid="secret-port" className="font-mono text-base text-ink tabular-nums">
            {held.port}
          </dd>
        </div>
        <div>
          <dt className="text-xs font-medium text-stone">{t('admin.breakglass.revealed.username')}</dt>
          <dd data-testid="secret-username" className="font-mono text-base break-all text-ink">
            {held.username}
          </dd>
        </div>
      </dl>
      <div className="flex flex-col gap-2">
        <label htmlFor={secretId} className="text-sm font-medium text-ink">
          {t('admin.breakglass.revealed.secret')}
        </label>
        <div className="flex flex-wrap items-center gap-2">
          <TextInput
            id={secretId}
            data-testid="secret-value"
            readOnly
            type={shown ? 'text' : 'password'}
            value={held.secret}
            autoComplete="off"
            spellCheck={false}
            aria-describedby={onceId}
            className="w-full font-mono sm:w-auto sm:min-w-64 sm:flex-1"
          />
          <Button onClick={() => setShown((s) => !s)} aria-pressed={shown}>
            {t(shown ? 'admin.breakglass.revealed.hide' : 'admin.breakglass.revealed.show')}
          </Button>
          <Button onClick={() => void copySecret()}>{t('admin.breakglass.revealed.copy')}</Button>
        </div>
        <p role="status" className="text-sm text-stone">
          {copy === 'copied' ? t('admin.breakglass.revealed.copied') : copy === 'failed' ? t('admin.breakglass.revealed.copyFailed') : ''}
        </p>
      </div>
      <p className="text-sm text-stone">{t('admin.breakglass.revealed.timer')}</p>
      <div>
        <Button variant="primary" onClick={onDone}>
          {t('admin.breakglass.revealed.done')}
        </Button>
      </div>
    </section>
  )
}
