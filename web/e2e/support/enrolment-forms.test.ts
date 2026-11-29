// Holds the pure helpers of the enrolment proofs (support/enrolment-forms.ts) to what the platform does with a code (internal/enrolcode: Format writes upper case in groups of four, Normalize reads any case with or
// without the groups and wants exactly 32 hexadecimal characters). Every check has a paired control that proves it can fail.
import { describe, expect, it } from 'vitest'
import { randomCode, refusalOf, shownForm, type Answer } from './enrolment-forms.ts'

/** The platform's reading of what a person typed (internal/enrolcode Normalize), as the specs rely on it. */
function normalize(typed: string): string | null {
  const hex = typed.replace(/[\s-]/g, '').toLowerCase()
  return /^[0-9a-f]{32}$/.test(hex) ? hex : null
}

describe('a code that is nobody\'s', () => {
  it('is 32 lower-case hexadecimal characters, so the platform reads it as a well-formed code and refuses it for being nobody\'s, and no two are alike', () => {
    const codes = Array.from({ length: 50 }, () => randomCode())
    for (const c of codes) expect(c).toMatch(/^[0-9a-f]{32}$/)
    expect(new Set(codes).size, 'fifty draws of 128 bits are fifty different values').toBe(50)
    // CONTROL: the shape check is not vacuous
    expect('0123'.repeat(7)).not.toMatch(/^[0-9a-f]{32}$/)
    expect('G'.repeat(32)).not.toMatch(/^[0-9a-f]{32}$/)
  })
})

describe('the form the platform shows a code in', () => {
  it('is upper case in eight groups of four set off by hyphens, and reads back as the same code', () => {
    const code = randomCode()
    const shown = shownForm(code)
    expect(shown).toMatch(/^[0-9A-F]{4}(-[0-9A-F]{4}){7}$/)
    expect(normalize(shown), 'the platform and the screen read the shown form as the code it was made from').toBe(code)
    expect(shown.replace(/-/g, '').toLowerCase()).toBe(code)
    // CONTROL: a form that is not the code is not read as it
    expect(normalize(shown.slice(0, -1))).toBeNull()
    expect(normalize(`${shown}0`)).toBeNull()
    expect(shownForm('0123456789abcdef0123456789abcdef')).toBe('0123-4567-89AB-CDEF-0123-4567-89AB-CDEF')
  })
})

const answer = (status: number, body: unknown): Answer => ({ status: () => status, json: async () => body })

describe('a refusal as a structure', () => {
  it('keeps the status, the word, the sentence and the details, and never the request id', async () => {
    const a = await refusalOf(answer(403, { error: { code: 'enrol_code_invalid', message: 'the sentence', request_id: 'req_1', details: { x: 1 } } }))
    const b = await refusalOf(answer(403, { error: { code: 'enrol_code_invalid', message: 'the sentence', request_id: 'req_2', details: { x: 1 } } }))
    expect(a).toEqual({ status: 403, code: 'enrol_code_invalid', message: 'the sentence', details: { x: 1 } })
    expect(a, 'two refusals that differ only by their request id are the same refusal').toEqual(b)
  })

  it('CONTROL: a different status, word, sentence or details makes a different refusal, and an answer that is no envelope is an empty one', async () => {
    const base = await refusalOf(answer(403, { error: { code: 'enrol_code_invalid', message: 'm' } }))
    expect(await refusalOf(answer(400, { error: { code: 'enrol_code_invalid', message: 'm' } }))).not.toEqual(base)
    expect(await refusalOf(answer(403, { error: { code: 'enrol_forbidden', message: 'm' } }))).not.toEqual(base)
    expect(await refusalOf(answer(403, { error: { code: 'enrol_code_invalid', message: 'other' } }))).not.toEqual(base)
    expect(await refusalOf(answer(403, { error: { code: 'enrol_code_invalid', message: 'm', details: { why: 'x' } } }))).not.toEqual(base)
    const none = await refusalOf({ status: () => 502, json: async () => Promise.reject(new Error('not json')) })
    expect(none).toEqual({ status: 502, code: '', message: '', details: null })
  })
})
