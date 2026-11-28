// Reading and writing the value of a module setting. The editor is typed by the setting's `value_type` (a boolean is a switch, a number a number box, a string a text box, and an
// array or an object is JSON that is parsed here, and refused here, before anything is sent). The platform and the module check the value again; this only spares the round trip and
// keeps a half-written value from being sent as text. Nothing here logs a value or keeps one.
import type { ConfigDial, DialValue } from '../../../api/adminTypesModules.ts'
import type { CopyKey } from '../../../copy/index.ts'

export type EditorKind = 'boolean' | 'integer' | 'number' | 'string' | 'uuid' | 'json'

/** How a setting of this type is edited. An unknown type is edited as JSON (the module judges it). */
export function editorKind(valueType: string): EditorKind {
  switch (valueType) {
    case 'boolean':
      return 'boolean'
    case 'integer':
      return 'integer'
    case 'number':
      return 'number'
    case 'string':
      return 'string'
    case 'uuid':
      return 'uuid'
    default:
      return 'json'
  }
}

export interface Draft {
  /** the text of the box (every kind but boolean) */
  text: string
  /** the switch (boolean) */
  checked: boolean
}

/** What the editor starts with: the current value, except for a hidden setting, whose value is not known and starts empty. */
export function initialDraft(dial: ConfigDial): Draft {
  const kind = editorKind(dial.value_type)
  if (dial.hidden) return { text: '', checked: false }
  const v = dial.value
  switch (kind) {
    case 'boolean':
      return { text: '', checked: v === true }
    case 'integer':
    case 'number':
      return { text: typeof v === 'number' ? String(v) : '', checked: false }
    case 'string':
    case 'uuid':
      return { text: typeof v === 'string' ? v : '', checked: false }
    case 'json':
      return { text: v === null || v === undefined ? '' : JSON.stringify(v, null, 2), checked: false }
  }
}

export type Parsed = { ok: true; value: DialValue } | { ok: false; error: CopyKey }

const INTEGER = /^-?\d+$/

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

/** The JSON value to send for a draft, or the line that says what is wrong with it. */
export function parseDraft(valueType: string, draft: Draft): Parsed {
  switch (editorKind(valueType)) {
    case 'boolean':
      return { ok: true, value: draft.checked }
    case 'integer': {
      const s = draft.text.trim()
      if (!INTEGER.test(s) || !Number.isSafeInteger(Number(s))) return { ok: false, error: 'admin.modules.dials.editor.needInteger' }
      return { ok: true, value: Number(s) }
    }
    case 'number': {
      const s = draft.text.trim()
      const n = Number(s)
      if (s === '' || !Number.isFinite(n)) return { ok: false, error: 'admin.modules.dials.editor.needNumber' }
      return { ok: true, value: n }
    }
    case 'string':
      return { ok: true, value: draft.text }
    case 'uuid': {
      const s = draft.text.trim()
      return { ok: true, value: s === '' ? null : s }
    }
    case 'json': {
      let v: unknown
      try {
        v = JSON.parse(draft.text)
      } catch {
        return { ok: false, error: 'admin.modules.dials.editor.invalidJson' }
      }
      if (valueType === 'array<string>') {
        if (!Array.isArray(v)) return { ok: false, error: 'admin.modules.dials.editor.needArray' }
        if (!v.every((x) => typeof x === 'string')) return { ok: false, error: 'admin.modules.dials.editor.needStrings' }
      } else if (valueType === 'array<integer>') {
        if (!Array.isArray(v)) return { ok: false, error: 'admin.modules.dials.editor.needArray' }
        if (!v.every((x) => typeof x === 'number' && Number.isSafeInteger(x))) return { ok: false, error: 'admin.modules.dials.editor.needIntegers' }
      } else if (valueType === 'json' || valueType === 'object') {
        if (!isPlainObject(v)) return { ok: false, error: 'admin.modules.dials.editor.needObject' }
      }
      return { ok: true, value: v }
    }
  }
}

/** The value as the table and the result line show it: a text as it is, an empty text as "(empty)" (the caller supplies the words), everything else as JSON. */
export function displayValue(v: DialValue, emptyWord: string): string {
  if (typeof v === 'string') return v === '' ? emptyWord : v
  if (v === undefined) return ''
  return JSON.stringify(v)
}

function canonical(v: unknown): string {
  if (Array.isArray(v)) return `[${v.map(canonical).join(',')}]`
  if (isPlainObject(v)) {
    return `{${Object.keys(v)
      .sort()
      .map((k) => `${JSON.stringify(k)}:${canonical(v[k])}`)
      .join(',')}}`
  }
  return JSON.stringify(v) ?? 'null'
}

/** Are two values the same JSON (objects without regard to the order of their keys)? */
export function sameValue(a: DialValue, b: DialValue): boolean {
  return canonical(a) === canonical(b)
}

/** A setting that differs from its default. */
export const changedFromDefault = (d: ConfigDial): boolean => !sameValue(d.value, d.default_value)
