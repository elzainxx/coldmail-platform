// Module 1's own record of the changes made through its operator API, newest first, read only (Phase 8, chunk A5). It is module 1's OWN audit, not the platform's: the platform's log
// (Audit log in the admin navigation) holds the same moves under the administrator's name, and the two join on the id each move carries. A page of rows at a time, narrowed by the kind of
// change and by the node or setting it was about. The sentences are the catalogue's; what an operator wrote (their name and reason) is shown as text.
import { useState, type FormEvent } from 'react'
import { adminM1Api } from '../../../../api/adminM1.ts'
import { M1_AUDIT_ACTIONS, type M1AuditEntry, type M1AuditQuery } from '../../../../api/adminTypesM1.ts'
import { t } from '../../../../copy/index.ts'
import { Button, EmptyState, FormField, Pagination, Select, Table, TextInput, useCursorPager, type Column } from '../../../../ui/index.ts'
import { ErrorNotice } from '../../../jobs/ErrorNotice.tsx'
import { useRemote } from '../../../jobs/useRemote.ts'
import { formatWhen } from '../words.ts'
import { recordActionText, recordResultText } from './words.ts'

interface Filters {
  action: string
  target: string
}

const NONE: Filters = { action: '', target: '' }

export interface M1RecordProps {
  /** changes when something was changed through this console: the list is read again */
  version: number
}

export function M1Record({ version }: M1RecordProps) {
  const [draft, setDraft] = useState<Filters>(NONE)
  const [applied, setApplied] = useState<Filters>(NONE)
  const pager = useCursorPager()

  const query: M1AuditQuery = { cursor: pager.cursor }
  if (applied.action !== '') query.action = applied.action
  if (applied.target !== '') query.target = applied.target
  const list = useRemote((signal) => adminM1Api.audit(query, { signal }), [version, applied.action, applied.target, pager.cursor])
  const page = list.data
  const next = page !== undefined && page.next_cursor !== '' ? page.next_cursor : null

  const { reset } = pager
  const apply = (e: FormEvent) => {
    e.preventDefault()
    setApplied({ action: draft.action, target: draft.target.trim() })
    reset()
  }

  const columns: Column<M1AuditEntry>[] = [
    { key: 'when', header: t('admin.m1.record.col.when'), rowHeader: true, cell: (r) => <span className="whitespace-nowrap">{formatWhen(r.at, true)}</span> },
    { key: 'who', header: t('admin.m1.record.col.who'), cell: (r) => <span className="break-words">{r.requested_by}</span> },
    { key: 'action', header: t('admin.m1.record.col.action'), cell: (r) => recordActionText(r.action) },
    { key: 'target', header: t('admin.m1.record.col.target'), cell: (r) => <span className="font-mono text-sm break-all">{r.target}</span> },
    { key: 'result', header: t('admin.m1.record.col.result'), cell: (r) => recordResultText(r.outcome) },
    { key: 'reason', header: t('admin.m1.record.col.reason'), cell: (r) => <span className="block max-w-sm text-sm break-words">{r.reason}</span> },
  ]

  return (
    <section aria-labelledby="modules-m1-record-h" className="flex flex-col gap-3">
      <div>
        <h3 id="modules-m1-record-h" className="text-lg font-semibold text-fg">
          {t('admin.m1.record.title')}
        </h3>
        <p className="mt-1 max-w-prose text-base text-fg-muted">{t('admin.m1.record.intro')}</p>
      </div>
      <form onSubmit={apply} noValidate aria-label={t('admin.m1.record.title')} className="grid items-end gap-3 rounded-lg border border-border bg-raised p-3 sm:grid-cols-3">
        <FormField label={t('admin.m1.record.filter.action')}>
          <Select value={draft.action} onChange={(e) => setDraft({ ...draft, action: e.target.value })}>
            <option value="">{t('admin.m1.record.filter.any')}</option>
            {M1_AUDIT_ACTIONS.map((a) => (
              <option key={a} value={a}>
                {recordActionText(a)}
              </option>
            ))}
          </Select>
        </FormField>
        <FormField label={t('admin.m1.record.filter.target')}>
          <TextInput name="target" autoComplete="off" spellCheck={false} value={draft.target} onChange={(e) => setDraft({ ...draft, target: e.target.value })} />
        </FormField>
        <div>
          <Button type="submit" variant="primary">
            {t('admin.m1.record.filter.apply')}
          </Button>
        </div>
      </form>
      {list.error !== null ? (
        <ErrorNotice error={list.error} onRetry={list.retry} />
      ) : (
        <>
          <Table
            caption={t('admin.m1.record.caption')}
            columns={columns}
            rows={page?.items ?? []}
            rowKey={(r) => r.id}
            rowTestId={(r) => `admin-m1-record-${r.id}`}
            loading={list.loading && page === undefined}
            empty={<EmptyState title={t('admin.m1.record.empty')} />}
          />
          <Pagination page={pager.page} hasPrevious={pager.hasPrevious} hasNext={next !== null} onPrevious={pager.goPrevious} onNext={() => pager.goNext(next)} busy={list.loading} />
        </>
      )}
    </section>
  )
}
