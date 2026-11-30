// The merge-field palette: one chip for each column of the list the message can name (and the two fields the platform always supplies), each inserting
// {{name}} or {{name|fallback}} where the user is typing. A chip of a column shows the field and the fallback that goes with it ("first_name · there"), so the user sees what will be written.
// A column whose name a message cannot use (a space, a dash) is listed but cannot be inserted, and says why.
import { useState } from 'react'
import { t } from '../../../copy/index.ts'
import { FormField, TextInput } from '../../../ui/index.ts'
import { RESERVED_FIELDS, type MergeColumn } from '../csv/columns.ts'
import { fieldSnippet } from './text.ts'

export interface MergePaletteProps {
  /** the columns of the list other than the address (none for a send to a finished verification) */
  columns: readonly MergeColumn[]
  /** where a field goes right now, in words ("HTML body") */
  target: string
  /** insert this text where the user is typing */
  onInsert: (snippet: string) => void
  /** one line about where the fields come from (a send to a finished verification) */
  note?: string
}

/** A field as a champagne chip that is a button: a 44 px target, the field in the mono face and (after a dot) the fallback it would be written with. */
function FieldChip({ name, fallback, onInsert }: { name: string; fallback: string; onInsert: () => void }) {
  return (
    <button
      type="button"
      aria-label={t('newjob.authoring.insertField', { name })}
      onClick={onInsert}
      className="inline-flex min-h-11 cursor-pointer items-center gap-1.5 rounded-pill bg-chip px-4 text-xs text-chip-ink hover:hairline-ring"
    >
      <span className="font-mono">{name}</span>
      {fallback !== '' && <span className="font-mono">{`· ${fallback}`}</span>}
    </button>
  )
}

export function MergePalette({ columns, target, onInsert, note }: MergePaletteProps) {
  const [fallback, setFallback] = useState('')
  const usable = columns.filter((c) => c.usable)
  const unusable = columns.filter((c) => !c.usable && c.name !== '')

  return (
    <div className="flex flex-col gap-4 rounded-card bg-surface p-card hairline-ring">
      <div>
        <h3 className="text-base font-semibold text-ink">{t('newjob.authoring.paletteTitle')}</h3>
        <p className="text-sm text-stone">{t('newjob.authoring.paletteHint', { target })}</p>
        {note !== undefined && <p className="text-sm text-stone">{note}</p>}
      </div>

      <FormField label={t('newjob.authoring.fallback')} hint={t('newjob.authoring.fallbackHint')} optional className="max-w-sm">
        <TextInput value={fallback} onChange={(e) => setFallback(e.target.value)} autoComplete="off" />
      </FormField>

      {usable.length > 0 && (
        <ul className="m-0 flex list-none flex-wrap gap-2 p-0" aria-label={t('newjob.authoring.columnsFields')}>
          {usable.map((c) => (
            <li key={c.index}>
              <FieldChip name={c.name} fallback={fallback.trim()} onInsert={() => onInsert(fieldSnippet(c.name, fallback))} />
            </li>
          ))}
        </ul>
      )}

      <ul className="m-0 flex list-none flex-wrap gap-2 p-0" aria-label={t('newjob.authoring.reservedFields')}>
        {RESERVED_FIELDS.map((name) => (
          <li key={name}>
            <FieldChip name={name} fallback="" onInsert={() => onInsert(fieldSnippet(name, ''))} />
          </li>
        ))}
      </ul>
      <p className="text-xs text-stone">{t('newjob.authoring.reservedHint')}</p>

      {unusable.length > 0 && (
        <p className="text-xs text-stone">
          {t('newjob.authoring.unusable')} <span className="font-mono text-ink">{unusable.map((c) => c.name).join(', ')}</span>
        </p>
      )}
    </div>
  )
}
