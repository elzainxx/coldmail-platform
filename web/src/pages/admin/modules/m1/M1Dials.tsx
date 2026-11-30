// Module 1's settings (its dials), Phase 8 chunk A5. The ones module 1 can change while it runs (`reloadable`) have an Edit button; every other setting is read-only and shows why a restart is
// needed (module 1's own sentence, `restart_reason`). A setting an operator overrode shows who, when and why, and has a Clear override button; clearing returns it to module 1's own configuration.
// A setting that holds a key or an address arrives as "[set]" or "[unset]" and is never shown (it is restart-only anyway). Every change asks for a reason. What the table shows after a change
// is the setting as the platform READ IT BACK from module 1 (the platform refuses to say "done" unless the value in force is the one that was sent), never what was typed.
import { useMemo, useState } from 'react'
import { adminM1Api } from '../../../../api/adminM1.ts'
import type { M1Dial, M1DialList, M1Operation } from '../../../../api/adminTypesM1.ts'
import type { ApiError } from '../../../../api/errors.ts'
import { t } from '../../../../copy/index.ts'
import { Button, Checkbox, EmptyState, FormField, Select, Spinner, StatusBadge, Table, TextInput, type Column } from '../../../../ui/index.ts'
import { ErrorNotice } from '../../../jobs/ErrorNotice.tsx'
import { useRemote } from '../../../jobs/useRemote.ts'
import { ReasonDialog } from '../ReasonDialog.tsx'
import { ResultNote, type Result } from '../ResultNote.tsx'
import { formatWhen } from '../words.ts'
import { M1Unconfigured } from './M1Unconfigured.tsx'
import { describeM1Error, dialText } from './words.ts'

type Editor = 'boolean' | 'choice' | 'integer' | 'string'

/** How a dial is edited: a switch, a choice among the words module 1 accepts, a whole number, or text. */
export function editorOf(d: M1Dial): Editor {
  if (d.value_type === 'boolean') return 'boolean'
  if (d.allowed.length > 0) return 'choice'
  return d.value_type === 'integer' ? 'integer' : 'string'
}

interface Draft {
  text: string
  checked: boolean
}

function draftOf(d: M1Dial): Draft {
  const v = d.value
  return { text: typeof v === 'number' || typeof v === 'string' ? String(v) : '', checked: v === true }
}

const WHOLE = /^-?[0-9]+$/

/** The JSON value of a draft, or the line that says what is wrong with it. */
function valueOf(d: M1Dial, draft: Draft): { ok: true; value: unknown } | { ok: false; error: string } {
  switch (editorOf(d)) {
    case 'boolean':
      return { ok: true, value: draft.checked }
    case 'integer': {
      const s = draft.text.trim()
      if (!WHOLE.test(s) || !Number.isSafeInteger(Number(s))) return { ok: false, error: t('admin.m1.dials.editor.needInteger') }
      return { ok: true, value: Number(s) }
    }
    case 'choice':
      return d.allowed.includes(draft.text) ? { ok: true, value: draft.text } : { ok: false, error: t('admin.m1.dials.editor.needChoice') }
    default:
      return { ok: true, value: draft.text }
  }
}

type Asking = { kind: 'edit'; dial: M1Dial } | { kind: 'clear'; dial: M1Dial }

export function M1Dials() {
  const list = useRemote((signal) => adminM1Api.config.list({ signal }), [])
  const [search, setSearch] = useState('')
  const [onlyOverridden, setOnlyOverridden] = useState(false)
  const [onlyChangeable, setOnlyChangeable] = useState(false)
  const [asking, setAsking] = useState<Asking | null>(null)
  const [draft, setDraft] = useState<Draft>({ text: '', checked: false })
  const [editorError, setEditorError] = useState<string | null>(null)
  const [result, setResult] = useState<Result | null>(null)

  const all = list.data?.items
  const shown = useMemo(() => {
    const q = search.trim().toLowerCase()
    return (all ?? []).filter(
      (d) => (q === '' || d.key.toLowerCase().includes(q) || d.description.toLowerCase().includes(q)) && (!onlyOverridden || d.override !== null) && (!onlyChangeable || d.reloadable),
    )
  }, [all, search, onlyOverridden, onlyChangeable])

  if (list.error?.code === 'module_unconfigured') {
    return (
      <section aria-labelledby="m1-dials-h" className="flex flex-col gap-4">
        <h3 id="m1-dials-h" className="text-xl font-semibold text-ink">
          {t('admin.m1.dials.title')}
        </h3>
        <M1Unconfigured />
      </section>
    )
  }

  const replaceDial = (dial: M1Dial) => {
    const current: M1DialList | undefined = list.data
    if (current !== undefined) list.replace({ ...current, items: current.items.map((d) => (d.key === dial.key ? dial : d)) })
  }

  const openEdit = (dial: M1Dial) => {
    setDraft(draftOf(dial))
    setEditorError(null)
    setAsking({ kind: 'edit', dial })
  }

  const check = (): boolean => {
    if (asking?.kind !== 'edit') return false
    const parsed = valueOf(asking.dial, draft)
    setEditorError(parsed.ok ? null : parsed.error)
    return parsed.ok
  }

  const unchanged = (op: M1Operation) => op.outcome === 'unchanged'

  const save = async (reason: string) => {
    if (asking?.kind !== 'edit') return
    const { dial } = asking
    const parsed = valueOf(dial, draft)
    if (!parsed.ok) return
    try {
      const answer = await adminM1Api.config.set(dial.key, parsed.value, reason)
      replaceDial(answer.config)
      setResult(
        unchanged(answer.operation)
          ? { tone: 'info', text: t('admin.m1.dials.done.unchanged', { key: dial.key }) }
          : { tone: 'success', text: t('admin.m1.dials.done.set', { key: dial.key, value: dialText(answer.config.value) }) },
      )
      setAsking(null)
    } catch (err) {
      void list.refresh()
      throw err
    }
  }

  const clear = async (reason: string) => {
    if (asking?.kind !== 'clear') return
    const { dial } = asking
    try {
      const answer = await adminM1Api.config.clear(dial.key, reason)
      replaceDial(answer.config)
      setResult({ tone: 'success', text: t('admin.m1.dials.done.clear', { key: dial.key, value: dialText(answer.config.value) }) })
      setAsking(null)
    } catch (err) {
      void list.refresh()
      throw err
    }
  }

  const describe = (err: ApiError): string | null => {
    // an ordering rule between two settings names the setting; every other refusal has its own line in the shared catalogue (by `why`)
    if (err.code === 'invalid_value' && err.why === 'ordering') return t('admin.m1.dials.ordering', { key: err.field ?? (asking?.dial.key ?? '') })
    return describeM1Error(err, asking?.kind === 'clear' ? 'clear' : 'dial')
  }

  const columns: Column<M1Dial>[] = [
    {
      key: 'setting',
      header: t('admin.m1.dials.col.setting'),
      rowHeader: true,
      cell: (d) => (
        <div className="flex max-w-sm flex-col gap-0.5">
          <span className="font-mono text-sm break-all">{d.key}</span>
          {d.description !== '' && <span className="text-sm font-normal text-stone">{d.description}</span>}
          {d.constraint !== '' && <span className="text-xs font-normal text-stone">{t('admin.m1.dials.rule', { rule: d.constraint })}</span>}
        </div>
      ),
    },
    {
      key: 'value',
      header: t('admin.m1.dials.col.value'),
      cell: (d) => (
        <div className="flex flex-col gap-0.5">
          <span className="font-mono text-sm break-all whitespace-pre-wrap">{dialText(d.value)}</span>
          {!d.hidden && <span className="text-xs text-stone">{t('admin.m1.dials.default', { value: dialText(d.default_value) })}</span>}
        </div>
      ),
    },
    { key: 'source', header: t('admin.m1.dials.col.source'), cell: (d) => <SourceCell dial={d} /> },
    {
      key: 'change',
      header: t('admin.m1.dials.col.change'),
      cell: (d) =>
        d.reloadable ? (
          <div className="flex flex-wrap gap-2">
            <Button size="sm" aria-label={t('admin.m1.dials.edit.for', { key: d.key })} onClick={() => openEdit(d)}>
              {t('admin.m1.dials.edit')}
            </Button>
            {d.override !== null && (
              <Button size="sm" aria-label={t('admin.m1.dials.clear.for', { key: d.key })} onClick={() => setAsking({ kind: 'clear', dial: d })}>
                {t('admin.m1.dials.clear')}
              </Button>
            )}
          </div>
        ) : (
          <div className="flex max-w-xs flex-col items-start gap-1.5">
            <StatusBadge status="risky" label={t('admin.m1.dials.restartOnly')} />
            <span className="text-xs text-stone">{d.restart_reason !== null && d.restart_reason !== '' ? t('admin.m1.dials.restartWhy', { reason: d.restart_reason }) : t('admin.m1.dials.restartNoWhy')}</span>
            {d.hidden && <StatusBadge status="unknown" label={t('admin.m1.dials.hidden')} />}
          </div>
        ),
    },
  ]

  return (
    <section aria-labelledby="m1-dials-h" className="flex flex-col gap-4">
      <div>
        <h3 id="m1-dials-h" className="text-xl font-semibold text-ink">
          {t('admin.m1.dials.title')}
        </h3>
        <p className="mt-1 max-w-prose text-base text-stone">{t('admin.m1.dials.intro')}</p>
      </div>
      <div className="grid items-end gap-4 rounded-card bg-surface p-card hairline-ring sm:grid-cols-2">
        <FormField label={t('admin.m1.dials.search.label')} hint={t('admin.m1.dials.search.hint')}>
          <TextInput type="search" name="q" autoComplete="off" spellCheck={false} value={search} onChange={(e) => setSearch(e.target.value)} />
        </FormField>
        <div className="flex flex-col">
          <Checkbox label={t('admin.m1.dials.onlyOverridden')} checked={onlyOverridden} onChange={(e) => setOnlyOverridden(e.target.checked)} />
          <Checkbox label={t('admin.m1.dials.onlyChangeable')} checked={onlyChangeable} onChange={(e) => setOnlyChangeable(e.target.checked)} />
        </div>
      </div>
      <ResultNote result={result} onDismiss={() => setResult(null)} />
      {list.error !== null && <ErrorNotice error={list.error} onRetry={list.retry} />}
      {list.data === undefined && list.error === null && <Spinner label={t('common.loading')} />}
      {list.data !== undefined && (
        <>
          <p className="text-sm text-stone tabular-nums">{t('admin.m1.dials.count', { shown: shown.length, total: all?.length ?? 0 })}</p>
          <Table
            caption={t('admin.m1.dials.caption')}
            columns={columns}
            rows={shown}
            rowKey={(d) => d.key}
            rowTestId={(d) => `admin-m1-dial-${d.key}`}
            empty={<EmptyState title={t('admin.m1.dials.empty')} />}
          />
        </>
      )}

      <ReasonDialog
        open={asking?.kind === 'edit'}
        title={asking?.kind === 'edit' ? t('admin.m1.dials.dialog.title', { key: asking.dial.key }) : ''}
        description={asking?.kind === 'edit' ? <DialAbout dial={asking.dial} /> : undefined}
        confirmLabel={t('admin.m1.dials.save')}
        onClose={() => setAsking(null)}
        beforeSubmit={check}
        onSubmit={save}
        describeError={describe}
        errorHint={(err) => (err.code === 'module_error' ? t('admin.m1.dials.unverifiedHint') : null)}
      >
        {asking?.kind === 'edit' && <DialEditor dial={asking.dial} draft={draft} onDraft={setDraft} error={editorError} />}
      </ReasonDialog>
      <ReasonDialog
        open={asking?.kind === 'clear'}
        title={asking?.kind === 'clear' ? t('admin.m1.dials.clearDialog.title', { key: asking.dial.key }) : ''}
        description={
          asking?.kind === 'clear' ? (
            <>
              <p>{t('admin.m1.dials.clearDialog.about')}</p>
              <p className="mt-1 break-all">{t('admin.m1.dials.override.back', { value: dialText(asking.dial.env_value) })}</p>
            </>
          ) : undefined
        }
        confirmLabel={t('admin.m1.dials.clearDialog.confirm')}
        onClose={() => setAsking(null)}
        onSubmit={clear}
        describeError={describe}
        errorHint={(err) => (err.code === 'module_error' ? t('admin.m1.dials.unverifiedHint') : null)}
      />
    </section>
  )
}

function SourceCell({ dial: d }: { dial: M1Dial }) {
  if (d.override === null) {
    return <StatusBadge status="unknown" label={t('admin.m1.dials.source.env')} />
  }
  const o = d.override
  return (
    <div className="flex max-w-xs flex-col items-start gap-1.5">
      <StatusBadge status="sent" label={t('admin.m1.dials.source.override')} />
      <span className="text-xs text-stone">{t('admin.m1.dials.override.by', { name: o.set_by, time: formatWhen(o.set_at) })}</span>
      <span className="text-xs break-words text-stone">{t('admin.m1.dials.override.reason', { reason: o.reason })}</span>
      <span className="text-xs break-all text-stone">{t('admin.m1.dials.override.back', { value: dialText(d.env_value) })}</span>
    </div>
  )
}

function DialAbout({ dial }: { dial: M1Dial }) {
  return (
    <div className="flex flex-col gap-1 text-sm">
      {dial.description !== '' && <p>{dial.description}</p>}
      <p>{t('admin.m1.dials.dialog.type', { type: dial.value_type })}</p>
      {dial.constraint !== '' && <p>{t('admin.m1.dials.rule', { rule: dial.constraint })}</p>}
      <p className="break-all">{t('admin.m1.dials.dialog.current', { value: dialText(dial.value) })}</p>
    </div>
  )
}

interface EditorProps {
  dial: M1Dial
  draft: Draft
  onDraft: (d: Draft) => void
  error: string | null
}

/** The control for the setting's kind: a switch, a choice among the accepted words, a whole-number box, or a text box. */
function DialEditor({ dial, draft, onDraft, error }: EditorProps) {
  const kind = editorOf(dial)
  const label = t('admin.m1.dials.editor.label')
  if (kind === 'boolean') {
    return (
      <fieldset className="flex flex-col gap-1">
        <legend className="text-sm font-medium text-ink">{label}</legend>
        <Checkbox label={t('admin.m1.dials.editor.boolean')} checked={draft.checked} onChange={(e) => onDraft({ ...draft, checked: e.target.checked })} />
      </fieldset>
    )
  }
  if (kind === 'choice') {
    return (
      <FormField label={label} hint={t('admin.m1.dials.editor.hint.choice')} error={error} required>
        <Select name="value" value={draft.text} onChange={(e) => onDraft({ ...draft, text: e.target.value })}>
          <option value="" disabled>
            {t('admin.m1.dials.editor.needChoice')}
          </option>
          {dial.allowed.map((w) => (
            <option key={w} value={w}>
              {w}
            </option>
          ))}
        </Select>
      </FormField>
    )
  }
  return (
    <FormField label={label} hint={t(kind === 'integer' ? 'admin.m1.dials.editor.hint.integer' : 'admin.m1.dials.editor.hint.string')} error={error} required>
      <TextInput name="value" type={kind === 'integer' ? 'number' : 'text'} step={kind === 'integer' ? 1 : undefined} autoComplete="off" spellCheck={false} value={draft.text} onChange={(e) => onDraft({ ...draft, text: e.target.value })} />
    </FormField>
  )
}
