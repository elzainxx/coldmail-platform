// The `details` of an audit row, as a compact list. Its shape differs by action and the screen assumes none: an object's SCALAR members (text, numbers, true or false, none) are listed as
// "name: value", and a member that is itself an object or an array is shown only as "[n items]" (never expanded, never dumped as raw JSON). Details hold ids, counts and fixed words by
// rule (Docs/admin-api.md), so nothing here is hidden; a long text is cut so one row never swallows the table.
import { t } from '../../../copy/index.ts'
import { formatNumber } from '../../jobs/format.ts'

const MAX_TEXT = 120

export interface DetailItem {
  key: string
  /** the text shown for the value */
  text: string
  /** true for an object or an array: only its size is shown */
  nested: boolean
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

function sizeText(n: number): string {
  return n === 1 ? t('admin.audit.details.oneItem') : t('admin.audit.details.items', { n: formatNumber(n) })
}

function scalarText(v: string | number | boolean | null): string {
  if (v === null) return t('admin.audit.details.none')
  if (typeof v === 'boolean') return v ? t('admin.audit.details.yes') : t('admin.audit.details.no')
  const text = String(v)
  return text.length > MAX_TEXT ? `${text.slice(0, MAX_TEXT)}…` : text
}

/** The members of `details` in the order the server wrote them. Anything that is not an object (an action that wrote nothing, a bare value, a list) gives one line with an empty name. */
export function detailItems(details: unknown): DetailItem[] {
  if (details === null || details === undefined) return []
  if (Array.isArray(details)) return [{ key: '', text: sizeText(details.length), nested: true }]
  if (!isRecord(details)) return [{ key: '', text: scalarText(details as string | number | boolean), nested: false }]
  return Object.entries(details).map(([key, value]) => {
    if (Array.isArray(value)) return { key, text: sizeText(value.length), nested: true }
    if (isRecord(value)) return { key, text: sizeText(Object.keys(value).length), nested: true }
    return { key, text: scalarText(value as string | number | boolean | null), nested: false }
  })
}

export function DetailsList({ details }: { details: unknown }) {
  const items = detailItems(details)
  if (items.length === 0) return <span className="text-fg-muted">{t('admin.audit.details.empty')}</span>
  // details that are not an object (a bare value or a list) have no names to list: one line
  const [only] = items
  if (items.length === 1 && only !== undefined && only.key === '') return <span className="text-sm break-all text-fg-muted">{only.text}</span>
  return (
    <dl className="flex flex-col gap-0.5 text-sm">
      {items.map((item, i) => (
        <div key={`${item.key}:${i}`} className="flex flex-wrap gap-x-1.5">
          <dt className="font-mono text-fg-muted">{item.key}</dt>
          <dd className={item.nested ? 'text-fg-muted' : 'break-all'}>{item.text}</dd>
        </div>
      ))}
    </dl>
  )
}
