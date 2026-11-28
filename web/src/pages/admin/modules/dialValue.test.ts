// The typed editor of a module setting: what each value type parses to, what it refuses, and how a value is shown and compared. Pure functions, each with a paired control.
import { describe, expect, it } from 'vitest'
import { makeDial } from './fixtures.ts'
import { changedFromDefault, displayValue, editorKind, initialDraft, parseDraft, sameValue } from './dialValue.ts'

const text = (s: string) => ({ text: s, checked: false })
const parse = (type: string, s: string) => parseDraft(type, text(s))

describe('editorKind', () => {
  it('picks a switch, a number box, a text box or JSON by the value type, and JSON for a type it does not know', () => {
    expect(editorKind('boolean')).toBe('boolean')
    expect(editorKind('integer')).toBe('integer')
    expect(editorKind('number')).toBe('number')
    expect(editorKind('string')).toBe('string')
    expect(editorKind('uuid')).toBe('uuid')
    expect(editorKind('array<string>')).toBe('json')
    expect(editorKind('array<integer>')).toBe('json')
    expect(editorKind('json')).toBe('json')
    expect(editorKind('something_new')).toBe('json')
  })
})

describe('parseDraft', () => {
  it('a boolean is the switch', () => {
    expect(parseDraft('boolean', { text: '', checked: true })).toEqual({ ok: true, value: true })
    expect(parseDraft('boolean', { text: 'true', checked: false })).toEqual({ ok: true, value: false })
  })

  it('an integer is a JSON number, and a fraction, a word or nothing is refused', () => {
    expect(parse('integer', ' 700 ')).toEqual({ ok: true, value: 700 })
    expect(parse('integer', '-3')).toEqual({ ok: true, value: -3 })
    for (const bad of ['', '1.5', 'abc', '1e3', '9007199254740993']) {
      expect(parse('integer', bad), bad).toEqual({ ok: false, error: 'admin.modules.dials.editor.needInteger' })
    }
  })

  it('a number may have a fraction, and a word or nothing is refused', () => {
    expect(parse('number', '0.25')).toEqual({ ok: true, value: 0.25 })
    expect(parse('number', '3')).toEqual({ ok: true, value: 3 })
    for (const bad of ['', 'x', 'Infinity']) expect(parse('number', bad), bad).toEqual({ ok: false, error: 'admin.modules.dials.editor.needNumber' })
  })

  it('a string is sent as it is, empty included', () => {
    expect(parse('string', '')).toEqual({ ok: true, value: '' })
    expect(parse('string', ' a b ')).toEqual({ ok: true, value: ' a b ' })
  })

  it('a uuid is the trimmed text, and nothing clears it', () => {
    expect(parse('uuid', ' 0a000000-0000-4000-8000-000000000001 ')).toEqual({ ok: true, value: '0a000000-0000-4000-8000-000000000001' })
    expect(parse('uuid', '  ')).toEqual({ ok: true, value: null })
  })

  it('an array of text is parsed as JSON and checked before anything is sent', () => {
    expect(parse('array<string>', '["a","b"]')).toEqual({ ok: true, value: ['a', 'b'] })
    expect(parse('array<string>', '[]')).toEqual({ ok: true, value: [] })
    expect(parse('array<string>', '["a"')).toEqual({ ok: false, error: 'admin.modules.dials.editor.invalidJson' })
    expect(parse('array<string>', '{"a":1}')).toEqual({ ok: false, error: 'admin.modules.dials.editor.needArray' })
    expect(parse('array<string>', '["a",2]')).toEqual({ ok: false, error: 'admin.modules.dials.editor.needStrings' })
  })

  it('an array of whole numbers', () => {
    expect(parse('array<integer>', '[1, 2, 3]')).toEqual({ ok: true, value: [1, 2, 3] })
    expect(parse('array<integer>', '[1, 2.5]')).toEqual({ ok: false, error: 'admin.modules.dials.editor.needIntegers' })
    expect(parse('array<integer>', '"x"')).toEqual({ ok: false, error: 'admin.modules.dials.editor.needArray' })
  })

  it('an object type takes an object and nothing else; a type it does not know takes any JSON', () => {
    expect(parse('json', '{"a":{"b":1}}')).toEqual({ ok: true, value: { a: { b: 1 } } })
    expect(parse('json', '[1]')).toEqual({ ok: false, error: 'admin.modules.dials.editor.needObject' })
    expect(parse('json', 'null')).toEqual({ ok: false, error: 'admin.modules.dials.editor.needObject' })
    expect(parse('json', '')).toEqual({ ok: false, error: 'admin.modules.dials.editor.invalidJson' })
    expect(parse('something_new', '[1]')).toEqual({ ok: true, value: [1] })
  })
})

describe('initialDraft', () => {
  it('starts from the current value, written the way the editor reads it', () => {
    expect(initialDraft(makeDial({ value: 700 }))).toEqual({ text: '700', checked: false })
    expect(initialDraft(makeDial({ value_type: 'boolean', value: true }))).toEqual({ text: '', checked: true })
    expect(initialDraft(makeDial({ value_type: 'string', value: 'UTC' }))).toEqual({ text: 'UTC', checked: false })
    expect(initialDraft(makeDial({ value_type: 'array<string>', value: ['a'] })).text).toBe('[\n  "a"\n]')
  })

  it('paired control: a hidden setting starts empty, whatever the answer carried as its value', () => {
    expect(initialDraft(makeDial({ value_type: 'string', value: '[set]', hidden: true }))).toEqual({ text: '', checked: false })
  })
})

describe('display and comparison', () => {
  it('shows a text as it is, an empty text as the given word, anything else as JSON', () => {
    expect(displayValue('UTC', '(empty)')).toBe('UTC')
    expect(displayValue('', '(empty)')).toBe('(empty)')
    expect(displayValue(5, '(empty)')).toBe('5')
    expect(displayValue(false, '(empty)')).toBe('false')
    expect(displayValue(null, '(empty)')).toBe('null')
    expect(displayValue({ a: [1] }, '(empty)')).toBe('{"a":[1]}')
  })

  it('compares objects without regard to the order of their keys, and numbers by value', () => {
    expect(sameValue({ a: 1, b: [1, 2] }, { b: [1, 2], a: 1 })).toBe(true)
    expect(sameValue({ a: 1 }, { a: 2 })).toBe(false)
    expect(sameValue([1, 2], [2, 1])).toBe(false)
    expect(sameValue(1, 1.0)).toBe(true)
    expect(sameValue('1', 1)).toBe(false)
  })

  it('a setting changed from its default is marked, one that equals it is not', () => {
    expect(changedFromDefault(makeDial({ value: 700, default_value: 500 }))).toBe(true)
    expect(changedFromDefault(makeDial({ value: 500, default_value: 500 }))).toBe(false)
    expect(changedFromDefault(makeDial({ key: 'alert_webhook_url', value: '[set]', default_value: '[unset]', hidden: true }))).toBe(true)
  })
})
