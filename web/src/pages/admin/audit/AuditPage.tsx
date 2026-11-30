// /admin/audit: the audit log, newest first, with filters and a CSV export. The log is read-only (nothing on this page can change a row). The applied filters live in the address bar
// (so a link such as `?user_id=...` from another screen works, and so do reload and the back button); the form holds the pending choice until Apply.
//
//   - The user filter takes an id or an address. The API filters by id, so an address is looked up first (GET /v1/admin/users?q=): one exact match is used, anything else is said in words.
//   - The export downloads exactly what the APPLIED filters match, through the API client (so the Bearer token goes with it, as for a job's results.csv). The export is itself recorded in this log
//     by the server before it streams the first line, and the page says so under the button.
//   - `details` is shown as a short list of names and values, never as a dump (details.tsx).
import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { adminAuditApi } from '../../../api/adminAudit.ts'
import { hasNextPage } from '../../../api/adminMonitor.ts'
import type { AuditEntry, AuditFilters } from '../../../api/adminTypesAudit.ts'
import { saveBlob } from '../../../api/download.ts'
import { isAbortError, type ApiError } from '../../../api/errors.ts'
import { t, maybeT } from '../../../copy/index.ts'
import { useSearchParams } from '../../../router.tsx'
import { Button, Card, EmptyState, FormField, PageHeader, Pagination, Select, Table, TextInput, useCursorPager, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { asApiError, useRemote } from '../../jobs/useRemote.ts'
import { DetailsList } from './details.tsx'
import { AUDIT_ACTIONS, ENTRY_TYPES, filtersFromQuery, filtersKey, isUuid, toLocalInput, toRfc3339 } from './filters.ts'

/** "Dec 1, 2026, 9:30:05 AM": an audit row is read to the second. */
function formatAuditTime(iso: string): string {
  const when = new Date(iso)
  if (Number.isNaN(when.getTime())) return ''
  return new Intl.DateTimeFormat('en-US', { dateStyle: 'medium', timeStyle: 'medium' }).format(when)
}

function actionLabel(action: string): string | null {
  return maybeT(`admin.audit.action.${action}`)
}

function entryTypeLabel(entryType: string): string {
  return maybeT(`admin.audit.entryType.${entryType}`) ?? t('admin.audit.entryType.other')
}

const columns: readonly Column<AuditEntry>[] = [
  { key: 'time', header: t('admin.audit.col.time'), rowHeader: true, cell: (e) => <time dateTime={e.created_at}>{formatAuditTime(e.created_at)}</time> },
  { key: 'admin', header: t('admin.audit.col.admin'), cell: (e) => e.admin.display_name },
  {
    key: 'action',
    header: t('admin.audit.col.action'),
    cell: (e) => {
      const label = actionLabel(e.action)
      return (
        <span className="flex flex-col gap-0.5">
          {label !== null && <span>{label}</span>}
          <span className="font-mono text-xs text-stone">{e.action}</span>
          {e.entry_type !== 'action' && <span className="text-xs text-stone">{entryTypeLabel(e.entry_type)}</span>}
        </span>
      )
    },
  },
  {
    key: 'target',
    header: t('admin.audit.col.target'),
    cell: (e) => (
      <span className="flex flex-col gap-0.5">
        <span className="font-mono text-xs text-stone">{e.target_type}</span>
        <span className="font-mono text-xs break-all">{e.target_id}</span>
      </span>
    ),
  },
  { key: 'user', header: t('admin.audit.col.user'), cell: (e) => (e.target_user === null ? <span className="text-stone">{t('admin.audit.noUser')}</span> : <span className="break-all">{e.target_user.email}</span>) },
  { key: 'reason', header: t('admin.audit.col.reason'), cell: (e) => <span className="break-words">{e.reason}</span> },
  { key: 'details', header: t('admin.audit.col.details'), cell: (e) => <DetailsList details={e.details} /> },
]

// ---- the table ----

function AuditTable({ filters, filtered, onSeen }: { filters: AuditFilters; filtered: boolean; onSeen: (entries: AuditEntry[]) => void }) {
  const pager = useCursorPager()
  const list = useRemote((signal) => adminAuditApi.list({ ...filters, cursor: pager.cursor }, { signal }), [pager.cursor])
  const entries = list.data?.entries
  useEffect(() => {
    if (entries !== undefined) onSeen(entries)
  }, [entries, onSeen])

  if (list.error !== null) return <ErrorNotice error={list.error} onRetry={list.retry} />
  const hasNext = hasNextPage(list.data)
  return (
    <>
      <Table
        caption={t('admin.audit.caption')}
        captionHidden
        columns={columns}
        rows={entries ?? []}
        rowKey={(e) => String(e.id)}
        rowTestId={(e) => `admin-audit-row-${e.id}`}
        loading={list.loading}
        empty={<EmptyState title={t(filtered ? 'admin.audit.empty.filtered' : 'admin.audit.empty.title')} description={t('admin.audit.empty.body')} />}
      />
      {(pager.hasPrevious || hasNext) && (
        <Pagination
          page={pager.page}
          hasPrevious={pager.hasPrevious}
          hasNext={hasNext}
          busy={list.loading}
          onPrevious={pager.goPrevious}
          onNext={() => pager.goNext(list.data?.next_cursor ?? null)}
        />
      )}
    </>
  )
}

// ---- the filter form ----

interface Draft {
  admin: string
  user: string
  action: string
  entryType: string
  from: string
  to: string
}

interface FieldErrors {
  admin?: string
  user?: string
  from?: string
  to?: string
}

function FilterForm({ applied, admins, filtered }: { applied: AuditFilters; admins: ReadonlyMap<string, string>; filtered: boolean }) {
  const [, setSearch] = useSearchParams()
  const [draft, setDraft] = useState<Draft>({
    admin: applied.admin_id ?? '',
    user: applied.user_id ?? '',
    action: applied.action ?? '',
    entryType: applied.entry_type ?? '',
    from: toLocalInput(applied.from ?? ''),
    to: toLocalInput(applied.to ?? ''),
  })
  const [errors, setErrors] = useState<FieldErrors>({})
  const [lookupError, setLookupError] = useState<ApiError | null>(null)
  const [looking, setLooking] = useState(false)
  const set = (patch: Partial<Draft>) => setDraft((d) => ({ ...d, ...patch }))

  const apply = async (e: FormEvent) => {
    e.preventDefault()
    if (looking) return
    const found: FieldErrors = {}
    const adminId = draft.admin.trim().toLowerCase()
    if (adminId !== '' && !isUuid(adminId)) found.admin = t('admin.audit.filter.adminInvalid')
    const from = toRfc3339(draft.from)
    const to = toRfc3339(draft.to)
    if (draft.from !== '' && from === null) found.from = t('admin.audit.filter.timeInvalid')
    if (draft.to !== '' && to === null) found.to = t('admin.audit.filter.timeInvalid')
    if (from !== null && to !== null && Date.parse(to) <= Date.parse(from)) found.to = t('admin.audit.filter.toBeforeFrom')

    // the user: an id is used as it is; an address is looked up, and only one exact match is accepted
    const user = draft.user.trim()
    let userId = ''
    setLookupError(null)
    if (user !== '') {
      if (isUuid(user)) {
        userId = user.toLowerCase()
      } else if (user.includes('@')) {
        setLooking(true)
        try {
          const answer = await adminAuditApi.findUsers(user)
          const match = answer.users.find((u) => u.email.toLowerCase() === user.toLowerCase())
          if (match === undefined) found.user = t('admin.audit.filter.userNotFound')
          else userId = match.id
        } catch (err) {
          if (!isAbortError(err)) setLookupError(asApiError(err))
          setLooking(false)
          return
        }
        setLooking(false)
      } else {
        found.user = t('admin.audit.filter.userInvalid')
      }
    }
    setErrors(found)
    if (Object.keys(found).length > 0) return
    setSearch({ admin_id: adminId, user_id: userId, action: draft.action, entry_type: draft.entryType, from: from ?? '', to: to ?? '' })
  }

  const clear = () => setSearch({ admin_id: null, user_id: null, action: null, entry_type: null, from: null, to: null })
  const listId = 'audit-admins-seen'

  return (
    <form onSubmit={(e) => void apply(e)} role="search" aria-label={t('admin.audit.filters')} className="flex flex-col gap-5" noValidate>
      <div className="flex flex-wrap items-start gap-x-4 gap-y-5">
        <FormField label={t('admin.audit.filter.admin')} hint={t('admin.audit.filter.adminHint')} error={errors.admin ?? null} className="w-full sm:w-80">
          <TextInput value={draft.admin} onChange={(e) => set({ admin: e.target.value })} list={listId} autoComplete="off" spellCheck={false} />
        </FormField>
        <datalist id={listId}>
          {[...admins].map(([id, name]) => (
            <option key={id} value={id}>
              {name}
            </option>
          ))}
        </datalist>
        <FormField label={t('admin.audit.filter.user')} hint={t('admin.audit.filter.userHint')} error={errors.user ?? null} className="w-full sm:w-80">
          <TextInput value={draft.user} onChange={(e) => set({ user: e.target.value })} autoComplete="off" spellCheck={false} />
        </FormField>
        <FormField label={t('admin.audit.filter.action')} className="w-full sm:w-64">
          <Select value={draft.action} onChange={(e) => set({ action: e.target.value })}>
            <option value="">{t('admin.audit.filter.any')}</option>
            {AUDIT_ACTIONS.map((a) => (
              <option key={a} value={a}>
                {actionLabel(a) ?? a}
              </option>
            ))}
          </Select>
        </FormField>
        <FormField label={t('admin.audit.filter.entryType')} className="w-full sm:w-48">
          <Select value={draft.entryType} onChange={(e) => set({ entryType: e.target.value })}>
            <option value="">{t('admin.audit.filter.any')}</option>
            {ENTRY_TYPES.map((type) => (
              <option key={type} value={type}>
                {entryTypeLabel(type)}
              </option>
            ))}
          </Select>
        </FormField>
        <FormField label={t('admin.audit.filter.from')} hint={t('admin.audit.filter.fromHint')} error={errors.from ?? null} className="w-full sm:w-56">
          <TextInput type="datetime-local" value={draft.from} onChange={(e) => set({ from: e.target.value })} />
        </FormField>
        <FormField label={t('admin.audit.filter.to')} hint={t('admin.audit.filter.toHint')} error={errors.to ?? null} className="w-full sm:w-56">
          <TextInput type="datetime-local" value={draft.to} onChange={(e) => set({ to: e.target.value })} />
        </FormField>
      </div>
      {lookupError !== null && <ErrorNotice error={lookupError} />}
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" variant="primary" busy={looking}>
          {t('admin.audit.filter.apply')}
        </Button>
        <Button onClick={clear} disabled={!filtered}>
          {t('admin.audit.filter.clear')}
        </Button>
      </div>
    </form>
  )
}

// ---- the export ----

function ExportCsv({ filters }: { filters: AuditFilters }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<ApiError | null>(null)
  const [done, setDone] = useState(false)

  const run = async () => {
    if (busy) return
    setBusy(true)
    setError(null)
    setDone(false)
    try {
      // through the API client, so the request carries the Authorization header; the file is then handed to the browser as a download
      saveBlob(await adminAuditApi.exportCsv(filters), t('admin.audit.export.fileName', { date: new Date().toISOString().slice(0, 10) }))
      setDone(true)
    } catch (e) {
      if (!isAbortError(e)) setError(asApiError(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex flex-col items-start gap-1.5 sm:items-end">
      <Button onClick={() => void run()} busy={busy}>
        {t('admin.audit.export.button')}
      </Button>
      <p className="text-xs text-stone sm:text-right">{t('admin.audit.export.note')}</p>
      {error !== null && <ErrorNotice error={error} />}
      {/* in the page from the start: what is put in it is announced, and it stays */}
      <p role="status" className="text-sm text-ink-2">
        {done ? t('admin.audit.export.done') : ''}
      </p>
    </div>
  )
}

// ---- the page ----

export function AuditPage() {
  const [query] = useSearchParams()
  const applied = filtersFromQuery(query)
  const filtered = Object.keys(applied).length > 0
  const key = filtersKey(applied)

  // the administrators seen on any page so far: the filter offers them by name, and an id can still be typed
  const [admins, setAdmins] = useState<ReadonlyMap<string, string>>(new Map())
  const onSeen = useMemo(
    () => (entries: AuditEntry[]) =>
      setAdmins((known) => {
        let changed = false
        const next = new Map(known)
        for (const e of entries) {
          if (next.get(e.admin.id) !== e.admin.display_name) {
            next.set(e.admin.id, e.admin.display_name)
            changed = true
          }
        }
        return changed ? next : known
      }),
    [],
  )

  return (
    <div>
      <PageHeader title={t('admin.audit.title')} description={t('admin.audit.intro')} actions={<ExportCsv filters={applied} />} />
      <div className="flex flex-col gap-6">
        <Card>
          <FilterForm key={`form|${key}`} applied={applied} admins={admins} filtered={filtered} />
        </Card>
        <div className="flex flex-col gap-4">
          <AuditTable key={`table|${key}`} filters={applied} filtered={filtered} onSeen={onSeen} />
        </div>
      </div>
    </div>
  )
}
