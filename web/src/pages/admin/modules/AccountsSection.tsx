// Section 3: the sending accounts of module 2 and module 3 (and module 2's pools). A switch picks the module; filters narrow the list; "Quarantined accounts" is the quarantine list.
// Each row can be quarantined, paused or disabled (and back) through a reason form. The platform writes the audit row first, calls the module and reads the account back: a repeat is
// a success that says "already", and a pause the module set itself cannot be lifted by hand (409).
import { useMemo, useState, type FormEvent } from 'react'
import { adminModulesApi } from '../../../api/adminModules.ts'
import type { AccountVerb, AccountsQuery, ModuleAccount, OperatedModule } from '../../../api/adminTypesModules.ts'
import type { ApiError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, EmptyState, FormField, Pagination, Section, Select, StatusBadge, Table, TextInput, useCursorPager, type Column } from '../../../ui/index.ts'
import { fromGateLabel, fromGateToken } from '../../accounts/words.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { useRemote } from '../../jobs/useRemote.ts'
import { EventsDialog } from './EventsDialog.tsx'
import { PoolsPanel } from './PoolsPanel.tsx'
import { ReasonDialog } from './ReasonDialog.tsx'
import { ResultNote, type Result } from './ResultNote.tsx'
import { ModuleSwitch } from './ModuleSwitch.tsx'
import { formatCount, formatWhen, moduleShort, pauseReasonText, quarantineReasonText } from './words.ts'

type Tri = '' | 'true' | 'false'

interface Filters {
  user_id: string
  pool_id: string
  paused: Tri
  quarantined: Tri
  disabled: Tri
}

const NO_FILTERS: Filters = { user_id: '', pool_id: '', paused: '', quarantined: '', disabled: '' }

/** module 2's shared-pool owner: no person (Docs/admin-api.md, "Accounts") */
const SYSTEM_USER = '00000000-0000-0000-0000-000000000000'

const flag = (v: Tri): boolean | undefined => (v === '' ? undefined : v === 'true')

function queryOf(f: Filters, cursor: string | undefined): AccountsQuery {
  const q: AccountsQuery = { cursor }
  if (f.user_id !== '') q.user_id = f.user_id
  if (f.pool_id !== '') q.pool_id = f.pool_id
  const paused = flag(f.paused)
  const quarantined = flag(f.quarantined)
  const disabled = flag(f.disabled)
  if (paused !== undefined) q.paused = paused
  if (quarantined !== undefined) q.quarantined = quarantined
  if (disabled !== undefined) q.disabled = disabled
  return q
}

/** The verbs a row offers: the move that is not a repeat of the account's state. */
export function verbsFor(a: ModuleAccount): AccountVerb[] {
  return [a.quarantined ? 'unquarantine' : 'quarantine', a.paused ? 'unpause' : 'pause', a.disabled ? 'enable' : 'disable']
}

interface Target {
  account: ModuleAccount
  verb: AccountVerb
}

export function AccountsSection() {
  const [module, setModule] = useState<OperatedModule>('m2')
  const [draft, setDraft] = useState<Filters>(NO_FILTERS)
  const [applied, setApplied] = useState<Filters>(NO_FILTERS)
  const pager = useCursorPager()
  const [result, setResult] = useState<Result | null>(null)
  const [target, setTarget] = useState<Target | null>(null)
  const [history, setHistory] = useState<ModuleAccount | null>(null)

  const appliedKey = JSON.stringify(applied)
  const list = useRemote((signal) => adminModulesApi.accounts.list(module, queryOf(applied, pager.cursor), { signal }), [module, appliedKey, pager.cursor])
  const page = list.data
  const next = page !== undefined && page.next_cursor !== '' ? page.next_cursor : null

  const { reset } = pager
  const apply = (f: Filters) => {
    setDraft(f)
    setApplied(f)
    reset()
  }
  const switchModule = (m: OperatedModule) => {
    setModule(m)
    setResult(null)
    // module 3 has no pools: its list refuses a pool filter
    apply({ ...NO_FILTERS })
  }
  const onApply = (e: FormEvent) => {
    e.preventDefault()
    apply({ ...draft, user_id: draft.user_id.trim(), pool_id: draft.pool_id.trim() })
  }
  const onlyQuarantined = applied.quarantined === 'true'
  const toggleQuarantined = () => apply({ ...applied, quarantined: onlyQuarantined ? '' : 'true' })

  const submitAction = async (reason: string) => {
    if (target === null) return
    const { account, verb } = target
    const res = await adminModulesApi.accounts.act(module, account.id, verb, reason)
    if (page !== undefined) list.replace({ ...page, items: page.items.map((a) => (a.id === res.account.id ? res.account : a)) })
    setResult(res.already ? { tone: 'info', text: t('admin.modules.accounts.already', { id: account.id }) } : { tone: 'success', text: t(`admin.modules.accounts.done.${verb}`, { id: account.id }) })
    setTarget(null)
  }

  const describe = (err: ApiError): string | null => (target?.verb === 'unpause' && err.code === 'conflict' ? t('admin.modules.accounts.unpauseConflict') : null)

  const columns = useMemo<Column<ModuleAccount>[]>(
    () => [
      { key: 'id', header: t('admin.modules.accounts.col.id'), rowHeader: true, cell: (a) => <span className="font-mono text-sm break-all">{a.id}</span> },
      {
        key: 'owner',
        header: t('admin.modules.accounts.col.owner'),
        cell: (a) => (a.user_id === SYSTEM_USER ? t('admin.modules.accounts.owner.system') : <span className="font-mono text-sm break-all">{a.user_id}</span>),
      },
      ...(module === 'm2'
        ? [{ key: 'pool', header: t('admin.modules.accounts.col.pool'), cell: (a: ModuleAccount) => (a.pool_id === undefined ? '' : <span className="font-mono text-sm break-all">{a.pool_id}</span>) }]
        : []),
      { key: 'from', header: t('admin.modules.accounts.col.from'), cell: (a) => <span className="break-all">{a.from_address}</span> },
      { key: 'server', header: t('admin.modules.accounts.col.server'), cell: (a) => <span className="break-all">{`${a.host}:${a.port}`}</span> },
      {
        key: 'credential',
        header: t('admin.modules.accounts.col.credential'),
        cell: (a) => <StatusBadge status={a.has_credential ? 'valid' : 'risky'} label={t(a.has_credential ? 'admin.modules.accounts.credential.stored' : 'admin.modules.accounts.credential.missing')} />,
      },
      { key: 'state', header: t('admin.modules.accounts.col.state'), cell: (a) => <StateCell account={a} /> },
      { key: 'sending', header: t('admin.modules.accounts.col.sending'), cell: (a) => <SendingCell account={a} /> },
      { key: 'recent', header: t('admin.modules.accounts.col.recent'), cell: (a) => <RecentCell account={a} /> },
      {
        key: 'actions',
        header: t('admin.modules.accounts.col.actions'),
        cell: (a) => (
          <div className="flex flex-wrap gap-2">
            {verbsFor(a).map((verb) => (
              <Button key={verb} size="sm" aria-label={t('admin.modules.accounts.action.for', { action: t(`admin.modules.accounts.action.${verb}`), id: a.id })} onClick={() => setTarget({ account: a, verb })}>
                {t(`admin.modules.accounts.action.${verb}`)}
              </Button>
            ))}
            <Button size="sm" variant="ghost" aria-label={t('admin.modules.accounts.action.for', { action: t('admin.modules.accounts.action.history'), id: a.id })} onClick={() => setHistory(a)}>
              {t('admin.modules.accounts.action.history')}
            </Button>
          </div>
        ),
      },
    ],
    [module],
  )

  return (
    <Section title={t('admin.modules.accounts.title')} description={t('admin.modules.accounts.intro')}>
      <div className="flex flex-col gap-section">
        <div className="flex flex-col gap-6">
          <div className="flex flex-col gap-5 rounded-card bg-surface p-card hairline-ring">
            <div className="flex flex-wrap items-end gap-4">
              <ModuleSwitch label={t('admin.modules.accounts.module.label')} value={module} onChange={switchModule} modules={['m2', 'm3']} />
              <Button aria-pressed={onlyQuarantined} variant={onlyQuarantined ? 'primary' : 'secondary'} onClick={toggleQuarantined}>
                {t('admin.modules.accounts.filter.quick')}
              </Button>
            </div>
            <form onSubmit={onApply} noValidate aria-label={t('admin.modules.accounts.filter.legend')} className="grid gap-4 border-t border-hairline-soft pt-5 sm:grid-cols-2 lg:grid-cols-3">
              <FormField label={t('admin.modules.accounts.filter.user')}>
                <TextInput name="user_id" autoComplete="off" spellCheck={false} value={draft.user_id} onChange={(e) => setDraft({ ...draft, user_id: e.target.value })} />
              </FormField>
              {module === 'm2' && (
                <FormField label={t('admin.modules.accounts.filter.pool')}>
                  <TextInput name="pool_id" autoComplete="off" spellCheck={false} value={draft.pool_id} onChange={(e) => setDraft({ ...draft, pool_id: e.target.value })} />
                </FormField>
              )}
              <TriFilter label={t('admin.modules.accounts.filter.paused')} value={draft.paused} onChange={(v) => setDraft({ ...draft, paused: v })} />
              <TriFilter label={t('admin.modules.accounts.filter.quarantined')} value={draft.quarantined} onChange={(v) => setDraft({ ...draft, quarantined: v })} />
              <TriFilter label={t('admin.modules.accounts.filter.disabled')} value={draft.disabled} onChange={(v) => setDraft({ ...draft, disabled: v })} />
              <div className="flex flex-wrap items-end gap-3">
                <Button type="submit" variant="primary">
                  {t('admin.modules.accounts.filter.apply')}
                </Button>
                <Button onClick={() => apply({ ...NO_FILTERS })}>{t('admin.modules.accounts.filter.clear')}</Button>
              </div>
            </form>
          </div>

          <ResultNote result={result} onDismiss={() => setResult(null)} />

          {list.error !== null ? (
            <ErrorNotice error={list.error} onRetry={list.retry} />
          ) : (
            <>
              <Table
                caption={t('admin.modules.accounts.caption', { module: moduleShort(module) })}
                columns={columns}
                rows={page?.items ?? []}
                rowKey={(a) => a.id}
                rowTestId={(a) => `admin-account-row-${module}-${a.id}`}
                loading={list.loading && page === undefined}
                empty={<EmptyState title={t('admin.modules.accounts.empty.title')} description={t(onlyQuarantined ? 'admin.modules.accounts.empty.quarantine' : 'admin.modules.accounts.empty.body')} />}
              />
              <Pagination page={pager.page} hasPrevious={pager.hasPrevious} hasNext={next !== null} onPrevious={pager.goPrevious} onNext={() => pager.goNext(next)} busy={list.loading} />
            </>
          )}
        </div>

        {module === 'm2' && <PoolsPanel />}
      </div>

      <ReasonDialog
        open={target !== null}
        title={target === null ? '' : t(`admin.modules.accounts.dialog.${target.verb}`)}
        description={target === null ? undefined : <AccountAbout target={target} />}
        confirmLabel={target === null ? '' : t(`admin.modules.accounts.confirm.${target.verb}`)}
        onClose={() => setTarget(null)}
        onSubmit={submitAction}
        describeError={describe}
      />
      <EventsDialog module={module} account={history} onClose={() => setHistory(null)} />
    </Section>
  )
}

function AccountAbout({ target }: { target: Target }) {
  return (
    <>
      <p>{t(`admin.modules.accounts.about.${target.verb}`)}</p>
      <p className="mt-1 font-mono text-sm break-all">{target.account.id}</p>
    </>
  )
}

function TriFilter({ label, value, onChange }: { label: string; value: Tri; onChange: (v: Tri) => void }) {
  return (
    <FormField label={label}>
      <Select value={value} onChange={(e) => onChange(e.target.value as Tri)}>
        <option value="">{t('admin.modules.accounts.filter.any')}</option>
        <option value="true">{t('common.yes')}</option>
        <option value="false">{t('common.no')}</option>
      </Select>
    </FormField>
  )
}

function StateCell({ account: a }: { account: ModuleAccount }) {
  const pause = pauseReasonText(a.pause_reason)
  const hold = quarantineReasonText(a.quarantine_reason)
  const none = !a.paused && !a.quarantined && !a.disabled
  return (
    <div className="flex flex-col items-start gap-1.5">
      {none && <StatusBadge status="valid" label={t('admin.modules.accounts.state.active')} />}
      {a.quarantined && (
        <>
          <StatusBadge status="invalid" label={t('admin.modules.accounts.state.quarantined')} />
          {hold !== null && <span className="text-xs text-stone">{hold}</span>}
          {a.quarantined_at !== undefined && formatWhen(a.quarantined_at) !== '' && <span className="text-xs text-stone">{t('admin.modules.accounts.state.since', { time: formatWhen(a.quarantined_at) })}</span>}
        </>
      )}
      {a.paused && (
        <>
          <StatusBadge status="risky" label={t('admin.modules.accounts.state.paused')} />
          {pause !== null && <span className="text-xs text-stone">{pause}</span>}
        </>
      )}
      {a.disabled && <StatusBadge status="unknown" label={t('admin.modules.accounts.state.disabled')} />}
    </div>
  )
}

function SendingCell({ account: a }: { account: ModuleAccount }) {
  return (
    <div className="flex flex-col gap-1 text-sm">
      <span>{t('admin.modules.accounts.sending.line', { sent: formatCount(a.sent_today), limit: formatCount(a.daily_limit) })}</span>
      {a.status_score !== undefined && <span className="text-stone">{t('admin.modules.accounts.sending.score', { score: a.status_score })}</span>}
      {a.from_alignment !== undefined && a.from_alignment !== '' && (
        <span className="inline-flex">
          <StatusBadge status={fromGateToken(a.from_alignment)} label={t('admin.modules.accounts.sending.fromCheck', { state: fromGateLabel(a.from_alignment) })} />
        </span>
      )}
    </div>
  )
}

function RecentCell({ account: a }: { account: ModuleAccount }) {
  const ok = formatWhen(a.last_success_at)
  const bad = formatWhen(a.last_failure_at)
  const made = formatWhen(a.created_at)
  return (
    <div className="flex flex-col gap-1 text-sm">
      {ok === '' && bad === '' && <span className="text-stone">{t('admin.modules.accounts.recent.none')}</span>}
      {ok !== '' && <span>{t('admin.modules.accounts.recent.success', { time: ok })}</span>}
      {bad !== '' && <span>{t('admin.modules.accounts.recent.failure', { time: bad })}</span>}
      {made !== '' && <span className="text-xs text-stone">{t('admin.modules.accounts.recent.created', { time: made })}</span>}
    </div>
  )
}
