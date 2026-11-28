// Section 5: the settings (config dials) of a module. Module 2 and 3 are read and edited through the module's own operator API; module 1 has none (its settings are environment variables
// read at boot), so it shows its note and nothing else. An edit is typed by the setting's `value_type`, needs a reason and is checked by reading the value back from the module, which is
// what this screen then shows. A setting whose name says it holds a credential is shown only as "[set]" or "[unset]". No value is ever logged.
import { useMemo, useState } from 'react'
import { adminModulesApi } from '../../../api/adminModules.ts'
import type { ConfigDial, ModuleId, OperatedModule } from '../../../api/adminTypesModules.ts'
import type { ApiError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { Button, Checkbox, EmptyState, FormField, Spinner, StatusBadge, Table, TextArea, TextInput, type Column } from '../../../ui/index.ts'
import { ErrorNotice } from '../../jobs/ErrorNotice.tsx'
import { useRemote } from '../../jobs/useRemote.ts'
import { changedFromDefault, displayValue, editorKind, initialDraft, parseDraft, type Draft } from './dialValue.ts'
import { ModuleSwitch } from './ModuleSwitch.tsx'
import { ReasonDialog } from './ReasonDialog.tsx'
import { ResultNote, type Result } from './ResultNote.tsx'
import { isRestartOnly, moduleShort } from './words.ts'

export function DialsSection() {
  const [module, setModule] = useState<ModuleId>('m2')
  return (
    <section aria-labelledby="modules-dials-h" className="flex flex-col gap-4">
      <div>
        <h2 id="modules-dials-h" className="text-xl font-semibold text-fg">
          {t('admin.modules.dials.title')}
        </h2>
        <p className="mt-1 max-w-prose text-base text-fg-muted">{t('admin.modules.dials.intro')}</p>
      </div>
      <ModuleSwitch label={t('admin.modules.dials.module.label')} value={module} onChange={setModule} modules={['m1', 'm2', 'm3'] as const} />
      {module === 'm1' ? <ModuleOneNote /> : <OperatedDials key={module} module={module} />}
    </section>
  )
}

/** Module 1 has no settings to list: the platform says so (the route reads nothing), and so does this screen. */
function ModuleOneNote() {
  const view = useRemote((signal) => adminModulesApi.m1.config({ signal }), [])
  return (
    <div className="flex flex-col gap-2">
      {view.error !== null && <ErrorNotice error={view.error} onRetry={view.retry} />}
      {view.data === undefined && view.error === null && <Spinner label={t('common.loading')} />}
      {view.data !== undefined && (
        <p data-testid="admin-config-m1-note" className="max-w-prose rounded-lg border border-border bg-raised p-4 text-base text-fg">
          {t('admin.modules.dials.m1.note')}
        </p>
      )}
    </div>
  )
}

function OperatedDials({ module }: { module: OperatedModule }) {
  const list = useRemote((signal) => adminModulesApi.config.list(module, { signal }), [module])
  const [search, setSearch] = useState('')
  const [changedOnly, setChangedOnly] = useState(false)
  const [editing, setEditing] = useState<ConfigDial | null>(null)
  const [draft, setDraft] = useState<Draft>({ text: '', checked: false })
  const [editorError, setEditorError] = useState<string | null>(null)
  const [result, setResult] = useState<Result | null>(null)

  const all = list.data?.items
  const shown = useMemo(() => {
    const q = search.trim().toLowerCase()
    return (all ?? []).filter((d) => (q === '' || d.key.toLowerCase().includes(q) || d.description.toLowerCase().includes(q)) && (!changedOnly || changedFromDefault(d)))
  }, [all, search, changedOnly])

  const open = (d: ConfigDial) => {
    setDraft(initialDraft(d))
    setEditorError(null)
    setEditing(d)
  }

  const check = (): boolean => {
    if (editing === null) return false
    const parsed = parseDraft(editing.value_type, draft)
    setEditorError(parsed.ok ? null : t(parsed.error))
    return parsed.ok
  }

  const save = async (reason: string) => {
    if (editing === null) return
    const parsed = parseDraft(editing.value_type, draft)
    if (!parsed.ok) return
    const res = await adminModulesApi.config.set(module, editing.key, parsed.value, reason)
    // what the screen shows is what the module reports back, never what was typed
    const saved = res.config
    if (all !== undefined && list.data !== undefined) list.replace({ ...list.data, items: all.map((d) => (d.key === saved.key ? saved : d)) })
    setResult({
      tone: 'success',
      text: t('admin.modules.dials.saved', { module: moduleShort(module), key: saved.key }),
      value: displayValue(saved.value, t('admin.modules.dials.value.empty')),
      hint: isRestartOnly(module, saved.key) ? t('admin.modules.dials.restartNote') : undefined,
    })
    setEditing(null)
  }

  const describe = (err: ApiError): string | null => {
    // an ordering rule between two settings names the setting, which the shared line cannot; every other refusal has its own line in the shared catalogue (by `why`)
    if (err.code !== 'validation_failed' || err.why !== 'ordering') return null
    const field = err.details?.['field']
    return t('admin.modules.dials.ordering', { key: typeof field === 'string' ? field : (editing?.key ?? '') })
  }

  const columns: Column<ConfigDial>[] = [
    { key: 'key', header: t('admin.modules.dials.col.key'), rowHeader: true, cell: (d) => <span className="font-mono text-sm break-all">{d.key}</span> },
    { key: 'value', header: t('admin.modules.dials.col.value'), cell: (d) => <ValueText dial={d} value={d.value} /> },
    { key: 'default', header: t('admin.modules.dials.col.default'), cell: (d) => <ValueText dial={d} value={d.default_value} /> },
    { key: 'type', header: t('admin.modules.dials.col.type'), cell: (d) => <span className="font-mono text-xs">{d.value_type}</span> },
    { key: 'description', header: t('admin.modules.dials.col.description'), cell: (d) => <span className="block max-w-sm text-sm">{d.description}</span> },
    {
      key: 'marks',
      header: t('admin.modules.dials.col.marks'),
      cell: (d) => (
        <div className="flex flex-col items-start gap-1">
          {changedFromDefault(d) && <StatusBadge status="sent" label={t('admin.modules.dials.changed')} />}
          {isRestartOnly(module, d.key) && <StatusBadge status="risky" label={t('admin.modules.dials.restart')} />}
          {d.hidden && <StatusBadge status="unknown" label={t('admin.modules.dials.hidden')} />}
        </div>
      ),
    },
    {
      key: 'actions',
      header: t('admin.modules.dials.col.actions'),
      cell: (d) => (
        <Button size="sm" aria-label={t('admin.modules.dials.edit.for', { key: d.key })} onClick={() => open(d)}>
          {t('admin.modules.dials.edit')}
        </Button>
      ),
    },
  ]

  return (
    <div className="flex flex-col gap-3">
      <div className="grid items-end gap-3 sm:grid-cols-2">
        <FormField label={t('admin.modules.dials.search.label')} hint={t('admin.modules.dials.search.hint')}>
          <TextInput type="search" name="q" autoComplete="off" spellCheck={false} value={search} onChange={(e) => setSearch(e.target.value)} />
        </FormField>
        <Checkbox label={t('admin.modules.dials.changedOnly')} checked={changedOnly} onChange={(e) => setChangedOnly(e.target.checked)} />
      </div>
      <ResultNote result={result} onDismiss={() => setResult(null)} />
      {list.error !== null ? (
        <ErrorNotice error={list.error} onRetry={list.retry} />
      ) : (
        <>
          {all !== undefined && <p className="text-sm text-fg-muted">{t('admin.modules.dials.count', { shown: shown.length, total: all.length })}</p>}
          <Table
            caption={t('admin.modules.dials.caption', { module: moduleShort(module) })}
            columns={columns}
            rows={shown}
            rowKey={(d) => d.key}
            rowTestId={(d) => `admin-config-row-${d.key}`}
            loading={list.loading && all === undefined}
            empty={<EmptyState title={t('admin.modules.dials.empty')} />}
          />
        </>
      )}
      <ReasonDialog
        open={editing !== null}
        title={editing === null ? '' : t('admin.modules.dials.dialog.title', { key: editing.key })}
        description={editing === null ? undefined : <DialAbout dial={editing} />}
        confirmLabel={t('admin.modules.dials.save')}
        onClose={() => setEditing(null)}
        beforeSubmit={check}
        onSubmit={save}
        describeError={describe}
        errorHint={(err) => (err.code === 'module_failed' ? t('admin.modules.dials.unverifiedHint') : null)}
      >
        {editing !== null && <DialEditor dial={editing} draft={draft} onDraft={setDraft} error={editorError} />}
      </ReasonDialog>
    </div>
  )
}

function ValueText({ dial, value }: { dial: ConfigDial; value: unknown }) {
  const text = displayValue(value, t('admin.modules.dials.value.empty'))
  return <span className={dial.hidden ? 'font-mono text-sm' : 'font-mono text-sm break-all whitespace-pre-wrap'}>{text}</span>
}

function DialAbout({ dial }: { dial: ConfigDial }) {
  const empty = t('admin.modules.dials.value.empty')
  return (
    <div className="flex flex-col gap-1 text-sm">
      {dial.description !== '' && <p>{dial.description}</p>}
      <p>{t('admin.modules.dials.dialog.type', { type: dial.value_type })}</p>
      {dial.hidden ? (
        <p>{t('admin.modules.dials.dialog.hiddenHint')}</p>
      ) : (
        <>
          <p className="break-all">{t('admin.modules.dials.dialog.current', { value: displayValue(dial.value, empty) })}</p>
          <p className="break-all">{t('admin.modules.dials.dialog.default', { value: displayValue(dial.default_value, empty) })}</p>
        </>
      )}
    </div>
  )
}

interface EditorProps {
  dial: ConfigDial
  draft: Draft
  onDraft: (d: Draft) => void
  error: string | null
}

/** The control for the setting's type: a switch, a number box, a text box, or a JSON box. */
function DialEditor({ dial, draft, onDraft, error }: EditorProps) {
  const kind = editorKind(dial.value_type)
  const label = t('admin.modules.dials.editor.label')
  if (kind === 'boolean') {
    return (
      <fieldset className="flex flex-col gap-1">
        <legend className="text-sm font-medium text-fg">{label}</legend>
        <Checkbox label={t('admin.modules.dials.editor.boolean')} checked={draft.checked} onChange={(e) => onDraft({ ...draft, checked: e.target.checked })} />
      </fieldset>
    )
  }
  const hint = t(`admin.modules.dials.editor.hint.${kind}`)
  return (
    <FormField label={label} hint={hint} error={error} required>
      {kind === 'json' ? (
        <TextArea name="value" mono rows={6} spellCheck={false} autoComplete="off" value={draft.text} onChange={(e) => onDraft({ ...draft, text: e.target.value })} />
      ) : (
        <TextInput
          name="value"
          type={kind === 'integer' || kind === 'number' ? 'number' : dial.hidden ? 'password' : 'text'}
          step={kind === 'integer' ? 1 : kind === 'number' ? 'any' : undefined}
          autoComplete="off"
          spellCheck={false}
          value={draft.text}
          onChange={(e) => onDraft({ ...draft, text: e.target.value })}
        />
      )}
    </FormField>
  )
}
