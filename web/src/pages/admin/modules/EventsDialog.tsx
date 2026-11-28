// The history of one account: the module's own record of what changed it, oldest first, a page at a time. The actor and the action are the module's fixed words (a word with no line here
// reads "Another change"); the note is what was written when the change was made.
import { useEffect, useState } from 'react'
import { adminModulesApi } from '../../../api/adminModules.ts'
import type { AccountEvent, AccountFlags, ModuleAccount, OperatedModule } from '../../../api/adminTypesModules.ts'
import { isAbortError, type ApiError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, Dialog, EmptyState, Spinner, Table, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { asApiError } from '../../jobs/useRemote.ts'
import { eventActionText, eventActorText, eventFlagKeys, eventNoteText, formatWhen } from './words.ts'

export interface EventsDialogProps {
  module: OperatedModule
  /** the account whose history is shown; null: closed */
  account: ModuleAccount | null
  onClose: () => void
}

/** The flags that differ between two moments, as "Paused: no to yes" lines. */
export function flagChanges(from: AccountFlags | undefined, to: AccountFlags | undefined): string[] {
  if (from === undefined || to === undefined) return []
  return eventFlagKeys.flatMap((k) => (from[k] === to[k] ? [] : [t('admin.modules.accounts.events.flagChange', { flag: t(`admin.modules.accounts.events.flag.${k}`), from: t(from[k] ? 'common.yes' : 'common.no'), to: t(to[k] ? 'common.yes' : 'common.no') })]))
}

export function EventsDialog(props: EventsDialogProps) {
  if (props.account === null) return null
  return <OpenEvents key={props.account.id} module={props.module} account={props.account} onClose={props.onClose} />
}

function OpenEvents({ module, account, onClose }: { module: OperatedModule; account: ModuleAccount; onClose: () => void }) {
  const [items, setItems] = useState<AccountEvent[]>([])
  const [next, setNext] = useState<string | null>(null)
  const [cursor, setCursor] = useState<string | undefined>(undefined)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<ApiError | null>(null)
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError(null)
    adminModulesApi.accounts.events(module, account.id, { cursor }, { signal: controller.signal }).then(
      (page) => {
        if (controller.signal.aborted) return
        setItems((prev) => (cursor === undefined ? page.items : [...prev, ...page.items]))
        setNext(page.next_cursor === '' ? null : page.next_cursor)
        setLoading(false)
      },
      (e: unknown) => {
        if (controller.signal.aborted || isAbortError(e)) return
        setError(asApiError(e))
        setLoading(false)
      },
    )
    return () => controller.abort()
  }, [module, account.id, cursor, attempt])

  const columns: Column<AccountEvent>[] = [
    {
      key: 'when',
      header: t('admin.modules.accounts.events.col.when'),
      rowHeader: true,
      cell: (e) => (
        <time dateTime={e.created_at} className="whitespace-nowrap">
          {formatWhen(e.created_at, true)}
        </time>
      ),
    },
    { key: 'by', header: t('admin.modules.accounts.events.col.by'), cell: (e) => eventActorText(e.actor) },
    { key: 'what', header: t('admin.modules.accounts.events.col.what'), cell: (e) => eventActionText(e.action) },
    {
      key: 'change',
      header: t('admin.modules.accounts.events.col.change'),
      cell: (e) => {
        const lines = flagChanges(e.from, e.to)
        return lines.length === 0 ? <span className="text-fg-muted">{t('admin.modules.accounts.events.noChange')}</span> : <ul>{lines.map((l) => <li key={l}>{l}</li>)}</ul>
      },
    },
    { key: 'note', header: t('admin.modules.accounts.events.col.note'), cell: (e) => <span className="break-words">{eventNoteText(e.actor, e.reason)}</span> },
  ]

  return (
    <Dialog open onClose={onClose} title={t('admin.modules.accounts.events.title', { id: account.id })} size="lg" footer={<Button onClick={onClose}>{t('common.close')}</Button>}>
      {error !== null ? (
        <ErrorNotice error={error} onRetry={() => setAttempt((n) => n + 1)} />
      ) : (
        <div className="flex flex-col gap-3">
          <Table
            caption={t('admin.modules.accounts.events.caption', { id: account.id })}
            captionHidden
            columns={columns}
            rows={items}
            rowKey={(e) => e.id}
            loading={loading && items.length === 0}
            maxHeightClass="max-h-[50vh]"
            empty={<EmptyState title={t('admin.modules.accounts.events.empty')} />}
          />
          {next !== null && (
            <div>
              <Button onClick={() => setCursor(next)} busy={loading}>
                {t('admin.modules.accounts.events.loadMore')}
              </Button>
            </div>
          )}
          {loading && items.length > 0 && <Spinner label={t('common.loading')} />}
        </div>
      )}
    </Dialog>
  )
}
