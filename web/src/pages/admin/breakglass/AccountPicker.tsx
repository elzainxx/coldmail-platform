// Finding the module 3 account to reveal: a search by the owner's user id (or none, to list from the start) through GET /v1/admin/modules/m3/accounts, a narrowing of the page by From
// address, and a Select per row. The list never carries a credential: `has_credential` says only whether one is stored.
import { useMemo, useRef, useState, type FormEvent } from 'react'
import { adminBreakglassApi } from '../../../api/adminBreakglass.ts'
import type { ModuleAccount } from '../../../api/adminTypesModules.ts'
import { isAbortError, type ApiError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, EmptyState, FormField, StatusBadge, Table, TextInput, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { asApiError } from '../../jobs/useRemote.ts'

export interface AccountPickerProps {
  /** the id now chosen (to mark its row) */
  chosen: string
  onChoose: (account: ModuleAccount) => void
}

export function AccountPicker({ chosen, onChoose }: AccountPickerProps) {
  const [userId, setUserId] = useState('')
  const [filter, setFilter] = useState('')
  const [items, setItems] = useState<ModuleAccount[] | null>(null)
  const [next, setNext] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<ApiError | null>(null)
  const run = useRef(0)

  const load = async (cursor: string | undefined, append: boolean) => {
    const mine = ++run.current
    setBusy(true)
    setError(null)
    try {
      const page = await adminBreakglassApi.accounts({ user_id: userId.trim() === '' ? undefined : userId.trim(), cursor })
      if (mine !== run.current) return
      setItems((prev) => (append && prev !== null ? [...prev, ...page.items] : page.items))
      setNext(page.next_cursor === '' ? null : page.next_cursor)
    } catch (e) {
      if (isAbortError(e) || mine !== run.current) return
      setError(asApiError(e))
    } finally {
      if (mine === run.current) setBusy(false)
    }
  }

  const search = (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    void load(undefined, false)
  }

  const shown = useMemo(() => {
    const q = filter.trim().toLowerCase()
    return (items ?? []).filter((a) => q === '' || a.from_address.toLowerCase().includes(q))
  }, [items, filter])

  const columns: Column<ModuleAccount>[] = [
    { key: 'id', header: t('admin.breakglass.picker.col.id'), rowHeader: true, cell: (a) => <span className="font-mono text-sm break-all">{a.id}</span> },
    { key: 'owner', header: t('admin.breakglass.picker.col.owner'), cell: (a) => <span className="font-mono text-sm break-all">{a.user_id}</span> },
    {
      key: 'from',
      header: t('admin.breakglass.picker.col.from'),
      cell: (a) => (
        <span className="flex flex-col items-start gap-1">
          <span className="break-all">{a.from_address}</span>
          {!a.has_credential && <StatusBadge status="risky" label={t('admin.breakglass.picker.noCredential')} />}
        </span>
      ),
    },
    { key: 'server', header: t('admin.breakglass.picker.col.server'), cell: (a) => <span className="break-all">{`${a.host}:${a.port}`}</span> },
    {
      key: 'action',
      header: t('admin.breakglass.picker.col.action'),
      cell: (a) =>
        a.id === chosen ? (
          <StatusBadge status="valid" label={t('admin.breakglass.picker.selected')} />
        ) : (
          <Button size="sm" aria-label={t('admin.breakglass.picker.selectFor', { id: a.id })} onClick={() => onChoose(a)}>
            {t('admin.breakglass.picker.select')}
          </Button>
        ),
    },
  ]

  return (
    <div className="flex flex-col gap-4 rounded-panel bg-surface-sunk p-card">
      <h3 className="text-base font-semibold text-ink">{t('admin.breakglass.picker.title')}</h3>
      <form onSubmit={search} noValidate className="flex flex-wrap items-end gap-4">
        <FormField label={t('admin.breakglass.picker.user')} hint={t('admin.breakglass.picker.userHint')} className="w-full sm:w-auto sm:min-w-72 sm:flex-1">
          <TextInput name="user_id" autoComplete="off" spellCheck={false} value={userId} onChange={(e) => setUserId(e.target.value)} />
        </FormField>
        <Button type="submit" busy={busy}>
          {t('admin.breakglass.picker.search')}
        </Button>
      </form>
      {error !== null && <ErrorNotice error={error} />}
      {items !== null && (
        <>
          <FormField label={t('admin.breakglass.picker.filter')}>
            <TextInput type="search" name="from" autoComplete="off" spellCheck={false} value={filter} onChange={(e) => setFilter(e.target.value)} />
          </FormField>
          <Table
            caption={t('admin.breakglass.picker.caption')}
            columns={columns}
            rows={shown}
            rowKey={(a) => a.id}
            rowTestId={(a) => `admin-account-row-m3-${a.id}`}
            maxHeightClass="max-h-72"
            empty={<EmptyState title={t(filter.trim() === '' ? 'admin.breakglass.picker.empty' : 'admin.breakglass.picker.emptyFiltered')} />}
          />
          {next !== null && (
            <div>
              <Button onClick={() => void load(next, true)} busy={busy}>
                {t('admin.breakglass.picker.more')}
              </Button>
            </div>
          )}
        </>
      )}
    </div>
  )
}
