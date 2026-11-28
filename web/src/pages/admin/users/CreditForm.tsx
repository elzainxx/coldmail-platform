// Granting credits and removing them (decision 10: always a reason). The two forms are one component: they differ in the route, the words and the button, and the removing one says in its
// heading, its sentence and its button that it REMOVES credits. A request that is sent again after a lost answer carries the same key, so the platform answers it with the first entry
// and never moves the credits twice; a new request (another module, amount or reason, or the next one after a success) gets a new key.
import { useId, useRef, useState, type FormEvent } from 'react'
import { adminUsersApi, newCreditKey } from '../../../api/adminUsers.ts'
import type { CreditModule, CreditResult } from '../../../api/adminTypesUsers.ts'
import { t } from '../../../copy/index.ts'
import { Button, FormField, Select, TextInput } from '../../../ui/index.ts'
import { ActionResult, ReasonField, reasonErrorOf, reasonProblem, useAction } from './adminForm.tsx'
import { formatNumber, moduleName } from './words.ts'

export const MAX_CREDIT_AMOUNT = 1_000_000_000

/** The amount as a number, or null when it is not a whole number from 1 to 1,000,000,000 (digits only: no sign, no fraction, no exponent, no separators). */
export function parseAmount(text: string): number | null {
  const s = text.trim()
  if (!/^\d{1,10}$/.test(s)) return null
  const n = Number(s)
  return n >= 1 && n <= MAX_CREDIT_AMOUNT ? n : null
}

export interface CreditFormProps {
  userId: string
  kind: 'grant' | 'adjust'
  /** the credits moved: the screen asks for the new balance and the ledger */
  onDone: () => void
}

export function CreditForm({ userId, kind, onDone }: CreditFormProps) {
  const runner = useAction()
  const [module, setModule] = useState<CreditModule>('m1')
  const [amount, setAmount] = useState('')
  const [reason, setReason] = useState('')
  const [amountError, setAmountError] = useState<string | null>(null)
  const [reasonError, setReasonError] = useState<string | null>(null)
  const pending = useRef<{ fingerprint: string; key: string } | null>(null)
  const headingId = useId()
  const removing = kind === 'adjust'

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const n = parseAmount(amount)
    const problem = reasonProblem(reason)
    setAmountError(n === null ? t('admin.users.credits.amountInvalid') : null)
    setReasonError(problem === null ? null : t(problem))
    if (n === null || problem !== null) return
    const body = { module, amount: n, reason: reason.trim() }
    // the same request again (a retry after a failure) keeps its key; any change of it is a new request
    const fingerprint = `${kind}|${body.module}|${body.amount}|${body.reason}`
    if (pending.current?.fingerprint !== fingerprint) pending.current = { fingerprint, key: newCreditKey() }
    const idempotency_key = pending.current.key
    const call = removing ? adminUsersApi.adjust : adminUsersApi.grant
    const result = await runner.run(
      (): Promise<CreditResult> => call(userId, { ...body, idempotency_key }),
      (res) =>
        t(removing ? 'admin.users.adjust.done' : 'admin.users.grant.done', {
          amount: formatNumber(n),
          module: moduleName(module),
          available: formatNumber(res.balance.available),
          reserved: formatNumber(res.balance.reserved),
        }),
    )
    if (result.ok) {
      pending.current = null
      setAmount('')
      setReason('')
      onDone()
    }
  }

  const refused = runner.failure
  const reasonRefused = reasonErrorOf(refused)
  const field = refused?.code === 'validation_failed' ? refused.field : undefined
  const amountRefused = field === 'amount' ? (refused?.text ?? null) : null
  const moduleRefused = field === 'module' ? (refused?.text ?? null) : null
  const placed = reasonRefused !== null || amountRefused !== null || moduleRefused !== null

  return (
    <form method="post" noValidate aria-labelledby={headingId} onSubmit={(e) => void submit(e)} className="flex flex-col gap-3">
      <div>
        <h3 id={headingId} className="text-base font-semibold text-fg">
          {t(removing ? 'admin.users.adjust.title' : 'admin.users.grant.title')}
        </h3>
        <p className="mt-1 text-sm text-fg-muted">{t(removing ? 'admin.users.adjust.intro' : 'admin.users.grant.intro')}</p>
      </div>
      <FormField label={t('admin.users.credits.module')} error={moduleRefused}>
        <Select name="module" value={module} onChange={(e) => setModule(e.target.value === 'm2' ? 'm2' : 'm1')}>
          <option value="m1">{moduleName('m1')}</option>
          <option value="m2">{moduleName('m2')}</option>
        </Select>
      </FormField>
      <FormField label={t('admin.users.credits.amount')} hint={t('admin.users.credits.amountHint')} error={amountError ?? amountRefused} required>
        <TextInput name="amount" inputMode="numeric" autoComplete="off" value={amount} onChange={(e) => setAmount(e.target.value)} />
      </FormField>
      <ReasonField value={reason} onChange={setReason} error={reasonError ?? reasonRefused} />
      <div>
        <Button type="submit" variant={removing ? 'danger' : 'primary'} busy={runner.busy}>
          {t(removing ? 'admin.users.adjust.submit' : 'admin.users.grant.submit')}
        </Button>
      </div>
      <ActionResult runner={runner} hideFailure={placed} />
    </form>
  )
}
