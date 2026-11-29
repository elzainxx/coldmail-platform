import { readFileSync } from 'node:fs'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  ADMIN_ONLY_ERROR_CODES,
  ADMIN_VALIDATION_WHYS,
  API_ERROR_CODES,
  ApiError,
  CLIENT_ERROR_CODES,
  CLOSED_REASON_CODES,
  CONFLICT_REASONS,
  INVITE_UNAVAILABLE_REASONS,
  M3_BULK_ERROR_CODES,
  MODULE_FAILED_REASONS,
  MODULE_IDS,
  NOT_ALLOWED_REASONS,
  PREVIEW_STALE_REASONS,
  USER_API_ERROR_CODES,
  apiErrorFromResponse,
} from '../api/errors.ts'
import { accounts } from './accounts.ts'
import { adminAdmins } from './adminAdmins.ts'
import { adminM1 } from './adminM1.ts'
import { adminSwitches } from './adminSwitches.ts'
import { adminAudit } from './adminAudit.ts'
import { adminBreakglass } from './adminBreakglass.ts'
import { adminCosts } from './adminCosts.ts'
import { adminModules } from './adminModules.ts'
import { adminMonitor } from './adminMonitor.ts'
import { adminShell } from './adminShell.ts'
import { adminUsers } from './adminUsers.ts'
import { auth } from './auth.ts'
import { common } from './common.ts'
import { dashboard } from './dashboard.ts'
import { errors } from './errors.ts'
import { catalogue, errorReference, errorText, fill, maybeT, t, templateProblem, waitPhrase } from './index.ts'
import { authErrorKey, authErrorText } from '../auth/errors.ts'
import { AUDIT_ACTIONS } from '../pages/admin/audit/filters.ts'
import { AUTH_ERROR_KINDS, AuthError, classifyAuthFailure } from '../auth/sessionClient.ts'
import { jobs } from './jobs.ts'
import { newjob } from './newjob.ts'
import { settings } from './settings.ts'
import { suppressions } from './suppressions.ts'
import { addressReasonOf, fieldIssueText, fieldIssuesOf, jobStatusText, malformedReasonText, missingFieldNames, resultReasonText, resultStateText } from './words.ts'

afterEach(() => {
  vi.restoreAllMocks()
})

// ---------- the rules, as pure functions so a control can feed them a bad input ----------

const INTERNAL_WORDS = [
  'module',
  'engine',
  'slug',
  'preview_stale',
  'idempot',
  'fingerprint',
  'payload',
  'cursor',
  'jwt',
  'gotrue',
  'supabase',
  'http',
  'json',
  'request_id',
  'unauthenticated',
  'infeasible',
]

// The operator's wording (Phase 7, decision 18): the admin screens (every key `admin.*`) and the lines of the admin API's own error codes may say "module" and "engine", the words an operator uses all day,
// and "json" (a module's dial takes a JSON value, and the dial editor says so). Nothing else is relaxed: no code, no snake_case token, no backtick, no stray brace, no other internal word, and the
// deny-list of internal-words.json still holds for them (see below).
const OPERATOR_WORDS = ['module', 'engine', 'json']
const OPERATOR_ERROR_CODES = new Set<string>([...ADMIN_ONLY_ERROR_CODES, 'impersonation_invalid', 'impersonation_read_only', 'audit_unavailable'])

/** True for a catalogue key that is the operator's: an `admin.*` key, or the line of a code (or of a closed word of a code) only an administrator meets. */
function isOperatorKey(key: string): boolean {
  if (key.startsWith('admin.')) return true
  const [area, code, suffix] = key.split('.')
  if (area !== 'error') return false
  if (OPERATOR_ERROR_CODES.has(code ?? '')) return true
  return code === 'validation_failed' && (ADMIN_VALIDATION_WHYS as readonly string[]).includes(suffix ?? '')
}

/** What is wrong with one catalogue string, as readable lines ([] when it is fine). */
function copyViolations(key: string, value: string, codeWords: readonly string[]): string[] {
  const bad: string[] = []
  const text = value.replace(/\{[A-Za-z][A-Za-z0-9]*\}/g, '') // a {name} is a placeholder, not text
  if (value.trim() === '') bad.push(`${key}: empty`)
  if (/[{}]/.test(text)) bad.push(`${key}: a stray brace`)
  if (/\b[A-Za-z0-9]+_[A-Za-z0-9_]+\b/.test(text)) bad.push(`${key}: a snake_case token`)
  if (/`/.test(text)) bad.push(`${key}: a backtick`)
  const lower = text.toLowerCase()
  for (const w of codeWords) {
    if (lower.includes(w)) bad.push(`${key}: the code word "${w}"`)
  }
  const operator = isOperatorKey(key)
  for (const w of INTERNAL_WORDS) {
    if (operator && OPERATOR_WORDS.includes(w)) continue
    if (new RegExp(`\\b${w}`, 'i').test(text)) bad.push(`${key}: the internal word "${w}"`)
  }
  return bad
}

// Every API code and reason that has an underscore is banned as a substring (the snake_case rule above covers it too); the single-word ones that are
// plain English (busy, suspended) may appear in a sentence, so they are not in this list.
const codeWords = [
  ...API_ERROR_CODES,
  ...NOT_ALLOWED_REASONS,
  ...PREVIEW_STALE_REASONS,
  ...CLIENT_ERROR_CODES,
  ...ADMIN_VALIDATION_WHYS,
  ...CONFLICT_REASONS,
  ...MODULE_FAILED_REASONS,
  ...INVITE_UNAVAILABLE_REASONS,
].filter((w) => w.includes('_'))

/** The words of internal-words.json: an array of strings, or an object with a `words` array (the same reading as web/e2e/support/copy.ts). */
function denyList(json: string): string[] {
  const raw: unknown = JSON.parse(json)
  const list: unknown = Array.isArray(raw) ? raw : (raw as { words?: unknown } | null)?.words
  if (!Array.isArray(list) || list.length === 0 || !list.every((w): w is string => typeof w === 'string' && w.trim() !== '')) {
    throw new Error('internal-words.json must be a non-empty array of words, or an object with a non-empty "words" array of strings')
  }
  return [...new Set(list.map((w) => w.trim().toLowerCase()))]
}

function denyViolations(key: string, value: string, words: string[]): string[] {
  return words.filter((w) => new RegExp(`(?<![A-Za-z0-9_])${w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?![A-Za-z0-9_])`, 'i').test(value)).map((w) => `${key}: the internal word "${w}"`)
}

/** The catalogue keys a source text uses: any string literal that has the shape of a key. */
const KEY_SHAPE = /(['"`])((?:common|auth|error|dashboard|jobs|newjob|accounts|suppressions|settings|admin)\.[A-Za-z0-9_.]+)\1/g
function usedKeys(source: string): string[] {
  // A key in a comment (an example in a doc line) is not a use.
  const code = source.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/.*$/gm, '$1')
  return [...code.matchAll(KEY_SHAPE)].map((m) => m[2] as string)
}

/** The codes of the error table of Docs/jobs-api.md and the words of `not_allowed`'s reason cell. */
function docErrorTable(md: string): { codes: string[]; notAllowedReasons: string[] } {
  const codes: string[] = []
  let notAllowedReasons: string[] = []
  for (const line of md.split('\n')) {
    const m = /^\| (\d{3}) \| `([a-z_]+)` \|/.exec(line)
    if (!m) continue
    codes.push(m[2] as string)
    if (m[2] === 'not_allowed') {
      const cells = line.split('|')
      const details = cells[cells.length - 2] ?? ''
      notAllowedReasons = [...details.matchAll(/`([a-z_]+)`/g)].map((r) => r[1] as string).filter((r) => r !== 'reason')
    }
  }
  return { codes, notAllowedReasons }
}

// ---------- the catalogue ----------

describe('the catalogue', () => {
  const files = { common, auth, errors, dashboard, jobs, newjob, accounts, suppressions, settings, adminShell, adminUsers, adminCosts, adminMonitor, adminAudit, adminModules, adminBreakglass, adminAdmins, adminSwitches, adminM1 }

  it('merges every file without losing a key to a duplicate', () => {
    const total = Object.values(files).reduce<number>((n, f) => n + Object.keys(f).length, 0)
    expect(total).toBeGreaterThan(150)
    expect(Object.keys(catalogue).length).toBe(total)
  })

  it('keeps every key of a file under that file\'s own prefix', () => {
    // The admin area files all live under `admin.`; the two with a named area (users, costs) under `admin.<area>.`. The shell's one entry in the MAIN navigation is the only key outside its prefix.
    const prefix: Record<string, string> = {
      errors: 'error',
      adminShell: 'admin',
      adminUsers: 'admin.users',
      adminCosts: 'admin.costs',
      adminMonitor: 'admin',
      adminAudit: 'admin',
      adminModules: 'admin',
      adminBreakglass: 'admin',
      adminAdmins: 'admin',
      adminSwitches: 'admin',
      adminM1: 'admin',
    }
    const outsideItsPrefix: Record<string, readonly string[]> = { adminShell: ['common.nav.admin'] }
    for (const [name, file] of Object.entries(files)) {
      const want = `${prefix[name] ?? name}.`
      for (const key of Object.keys(file)) {
        expect(key.startsWith(want) || (outsideItsPrefix[name] ?? []).includes(key), `${key} in ${name}.ts`).toBe(true)
      }
    }
  })

  it('has no string with a code word, a snake_case token, an internal word, a backtick or a stray brace', () => {
    const found = Object.entries(catalogue).flatMap(([k, v]) => copyViolations(k, v, codeWords))
    expect(found).toEqual([])
  })

  it('holds no word of internal-words.json, the deny-list the e2e scope also checks the rendered pages against', () => {
    const words = denyList(readFileSync('src/copy/internal-words.json', 'utf8'))
    expect(words.length).toBeGreaterThanOrEqual(1) // a deny-list that denies nothing proves nothing
    const found = Object.entries(catalogue).flatMap(([k, v]) => denyViolations(k, v, words))
    expect(found).toEqual([])
  })

  it('paired control: the deny-list check does find a word, as a whole word only, and refuses an empty list', () => {
    expect(denyViolations('k', 'Your preview_stale job', ['preview_stale'])).toHaveLength(1)
    expect(denyViolations('k', 'Your PREVIEW_STALE job', ['preview_stale'])).toHaveLength(1)
    expect(denyViolations('k', 'No ledgers here', ['ledger'])).toEqual([])
    expect(denyList('{"words":["A","a"," b "]}')).toEqual(['a', 'b'])
    expect(denyList('["x"]')).toEqual(['x'])
    expect(() => denyList('{"words":[]}')).toThrow()
    expect(() => denyList('{"words":[1]}')).toThrow()
  })

  it('paired control: the rules do catch each kind of bad string', () => {
    expect(copyViolations('k', 'Your preview_stale job', codeWords)).not.toEqual([])
    expect(copyViolations('k', 'The module said no', codeWords)).not.toEqual([])
    expect(copyViolations('k', 'Run `npm test`', codeWords)).not.toEqual([])
    expect(copyViolations('k', 'Could not use {name', codeWords)).not.toEqual([])
    expect(copyViolations('k', 'Your reason was not_a_draft', [])).not.toEqual([]) // snake_case alone is enough
    expect(copyViolations('k', 'Needs {needed} credits', codeWords)).toEqual([])
  })

  it('paired control: the operator\'s wording may say module and engine, and nothing else of the internals', () => {
    // the same sentence is refused in a customer line and accepted in an operator line
    expect(copyViolations('jobs.x', 'The module is down', codeWords)).not.toEqual([])
    expect(copyViolations('admin.users.x', 'The module is down', codeWords)).toEqual([])
    expect(copyViolations('admin.modules.x', 'Enter the value as JSON', codeWords)).toEqual([])
    expect(copyViolations('jobs.x', 'Enter the value as JSON', codeWords)).not.toEqual([])
    expect(copyViolations('error.module_failed', 'A module could not do this', codeWords)).toEqual([])
    expect(copyViolations('error.unknown', 'A module could not do this', codeWords)).not.toEqual([])
    expect(copyViolations('error.validation_failed.too_long', 'The engine is slow', codeWords)).toEqual([])
    expect(copyViolations('error.validation_failed', 'The engine is slow', codeWords)).not.toEqual([])
    // every other rule still holds for an operator line
    for (const bad of ['Run `npm test`', 'Could not use {name', 'It is the job_rows table', 'The cursor moved', 'Ask gotrue', 'It said audit_unavailable', 'A payload', 'A preview_stale job']) {
      expect(copyViolations('admin.users.x', bad, codeWords), bad).not.toEqual([])
    }
    // what is the operator's: the admin keys and the admin codes' lines, never the shell's entry in the main navigation
    expect(isOperatorKey('admin.costs.title')).toBe(true)
    expect(isOperatorKey('error.conflict.busy')).toBe(true)
    expect(isOperatorKey('error.validation_failed.vendor_must_exceed_one')).toBe(true)
    expect(isOperatorKey('error.validation_failed')).toBe(false)
    expect(isOperatorKey('error.busy')).toBe(false)
    expect(isOperatorKey('common.nav.admin')).toBe(false)
  })
})

describe('t', () => {
  it('fills {name} from the values', () => {
    expect(t('common.signedInAs', { email: 'a@b.test' })).toBe('Signed in as a@b.test')
    expect(t('common.pagination.page', { n: 3 })).toBe('Page 3')
  })

  it('a key that is not in the catalogue is a compile error (this line is checked by tsc, not by vitest)', () => {
    // @ts-expect-error an unknown key must not type-check
    expect(t('no.such.key')).toBe('')
  })

  it('a value left out is logged and shown empty, never as {name}', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(t('common.signedInAs')).toBe('Signed in as ')
    expect(warn).toHaveBeenCalled()
  })

  it('fill reports a missing value as null and maybeT never invents a line', () => {
    expect(fill('a {x} b', { x: 1 })).toBe('a 1 b')
    expect(fill('a {x} b', {})).toBeNull()
    expect(maybeT('common.nope.nothing')).toBeNull()
  })
})

// ---------- errors ----------

function apiError(code: string, details?: Record<string, unknown>, status = 409): ApiError {
  return new ApiError({ status, code, details, requestId: 'req_00000000000000000000000000000001' })
}

describe('errorText', () => {
  it('has a line for every API code, and none of them is the generic one', () => {
    for (const code of API_ERROR_CODES) {
      expect(maybeT(`error.${code}`) ?? maybeT(`error.${code}.plain`), code).not.toBeNull()
      const text = errorText(apiError(code))
      expect(text, code).not.toBe(t('error.unknown'))
    }
  })

  it('has a line for every reason of not_allowed and of preview_stale, and uses it', () => {
    for (const reason of NOT_ALLOWED_REASONS) {
      expect(maybeT(`error.not_allowed.${reason}`), reason).not.toBeNull()
      expect(errorText(apiError('not_allowed', { reason }))).toBe(maybeT(`error.not_allowed.${reason}`))
    }
    for (const reason of PREVIEW_STALE_REASONS) {
      expect(errorText(apiError('preview_stale', { reason }))).toBe(maybeT(`error.preview_stale.${reason}`))
    }
    // two reasons give two different lines (the lookup really reads the reason)
    expect(errorText(apiError('not_allowed', { reason: 'not_paused' }))).not.toBe(errorText(apiError('not_allowed', { reason: 'not_a_draft' })))
  })

  it('has a line for the errors the app makes itself', () => {
    for (const code of CLIENT_ERROR_CODES) {
      expect(errorText(apiError(code, undefined, 0)), code).not.toBe(t('error.unknown'))
    }
  })

  it('shows one generic line for a code it does not know, never the code, and logs the code', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const text = errorText(apiError('quota_gremlin_exceeded'))
    expect(text).toBe(t('error.unknown'))
    expect(text).not.toContain('quota')
    expect(warn).toHaveBeenCalledWith(expect.stringContaining('quota_gremlin_exceeded'))
  })

  it('an unknown reason of a known code gets the code\'s line, and logs the reason', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(errorText(apiError('not_allowed', { reason: 'brand_new_reason' }))).toBe(t('error.not_allowed'))
    expect(warn).toHaveBeenCalledWith(expect.stringContaining('brand_new_reason'))
  })

  it('does not read a reason of a code whose reason is a developer sentence (validation_failed)', () => {
    const text = errorText(apiError('validation_failed', { reason: 'content.subject must not be blank' }, 400))
    expect(text).toBe(t('error.validation_failed'))
    expect(text).not.toContain('subject must')
  })

  it('never shows or keeps the server\'s message', () => {
    const body = JSON.stringify({ error: { code: 'busy', message: 'LEAK-the-server-sentence', request_id: 'req_1', details: { reason: 'LEAK-reason' } } })
    const err = apiErrorFromResponse(503, body, '1')
    expect(JSON.stringify({ ...err, message: err.message })).not.toContain('LEAK-the-server-sentence')
    expect(errorText(err)).not.toContain('LEAK')
    expect(err.message).toBe('busy')
    expect(err.retryAfterSeconds).toBe(1)
  })

  it('puts the numbers of an insufficient_credits error in the line, and uses the plain line when they are missing', () => {
    const withNumbers = errorText(apiError('insufficient_credits', { available: 1200, needed: 15000, shortfall: 13800 }, 402))
    expect(withNumbers).toContain('15,000')
    expect(withNumbers).toContain('1,200')
    const plain = errorText(apiError('insufficient_credits', undefined, 402))
    expect(plain).toBe(t('error.insufficient_credits.plain'))
    expect(plain).not.toMatch(/\{|\d/)
  })

  it('names the limit of a payload or a list in words', () => {
    expect(errorText(apiError('payload_too_large', { limit_bytes: 64 * 1024 * 1024 }, 413))).toContain('64 MB')
    expect(errorText(apiError('too_many_rows', { limit: 100000 }, 413))).toContain('100,000')
  })

  it('shows the position of a mistake in a template, and templateProblem carries the template package\'s own words', () => {
    const err = apiError('validation_failed', { reason: 'the html template has a syntax error', part: 'html', line: 2, column: 5, message: 'unexpected }: write \\} for a literal brace' }, 400)
    const text = errorText(err)
    expect(text).toContain('HTML body')
    expect(text).toContain('line 2')
    expect(text).toContain('column 5')
    expect(text).not.toContain('unexpected')
    expect(templateProblem(err)).toEqual({ part: 'html', line: 2, column: 5, message: 'unexpected }: write \\} for a literal brace' })
  })

  it('templateProblem is null for anything that is not a template mistake', () => {
    expect(templateProblem(apiError('validation_failed', { reason: 'x' }, 400))).toBeNull()
    expect(templateProblem(apiError('validation_failed', { part: 'cc', line: 1, column: 1 }, 400))).toBeNull()
    expect(templateProblem(apiError('busy', { part: 'html', line: 1, column: 1 }, 503))).toBeNull()
  })

  it('gives the reference of an error for a support request', () => {
    expect(errorReference(apiError('internal_error'))).toBe('Reference req_00000000000000000000000000000001')
    expect(errorReference(new ApiError({ status: 500, code: 'internal_error' }))).toBeNull()
  })
})

describe('the error catalogue matches the API', () => {
  it('has no orphan: every error.* key belongs to a code, a reason or a documented suffix', () => {
    const codes = new Set<string>([...API_ERROR_CODES, ...CLIENT_ERROR_CODES, ...M3_BULK_ERROR_CODES, 'unknown', 'field'])
    const issues = ['required', 'out_of_range', 'malformed', 'not_found', 'conflict', 'forbidden_value']
    const reasons = new Set<string>([
      ...NOT_ALLOWED_REASONS,
      ...PREVIEW_STALE_REASONS,
      ...CONFLICT_REASONS,
      ...MODULE_FAILED_REASONS,
      ...INVITE_UNAVAILABLE_REASONS,
      ...ADMIN_VALIDATION_WHYS,
      ...issues,
      'plain',
      'template',
      'account',
      'wait', // the line of a rate limit that says how long to wait (error.rate_limited.wait, Phase 8)
    ])
    const waitUnits = ['second', 'seconds', 'minute', 'minutes', 'hour', 'hours'] // error.wait.<unit>: the words of a wait (waitPhrase)
    for (const key of Object.keys(errors)) {
      const [, code, suffix] = key.split('.')
      if (code === 'wait') {
        expect(waitUnits, `${key}: not a unit of a wait`).toContain(suffix)
        continue
      }
      expect(codes.has(code ?? ''), `${key}: the code`).toBe(true)
      if (suffix !== undefined) expect(reasons.has(suffix), `${key}: the suffix`).toBe(true)
    }
  })

  it('reads the error table of Docs/jobs-api.md and finds a line for every code and every not_allowed reason in it', () => {
    const md = readFileSync('../Docs/jobs-api.md', 'utf8').replace(/\r/g, '')
    const { codes, notAllowedReasons } = docErrorTable(md)
    // a gate whose subject is empty is red: the instrument must have found the table
    expect(codes.length).toBeGreaterThanOrEqual(20)
    expect(notAllowedReasons.length).toBeGreaterThanOrEqual(8)
    const missingCodes = codes.filter((c) => maybeT(`error.${c}`) === null && maybeT(`error.${c}.plain`) === null)
    const missingReasons = notAllowedReasons.filter((r) => r !== 'not_allowed' && maybeT(`error.not_allowed.${r}`) === null)
    expect(missingCodes, 'a code of Docs/jobs-api.md with no wording in src/copy/errors.ts').toEqual([])
    expect(missingReasons, 'a not_allowed reason of Docs/jobs-api.md with no wording in src/copy/errors.ts').toEqual([])
    // and the list in api/errors.ts is the same list
    expect([...codes].sort()).toEqual([...USER_API_ERROR_CODES].sort())
  })

  it('paired control: a doc with a code the catalogue lacks is reported', () => {
    const md = '| 409 | `brand_new` | when | none |\n| 409 | `not_allowed` | x | `reason`: `not_a_draft` or `shiny_new` |'
    const { codes, notAllowedReasons } = docErrorTable(md)
    expect(codes).toEqual(['brand_new', 'not_allowed'])
    expect(notAllowedReasons).toEqual(['not_a_draft', 'shiny_new'])
    expect(codes.filter((c) => maybeT(`error.${c}`) === null)).toEqual(['brand_new'])
    expect(notAllowedReasons.filter((r) => maybeT(`error.not_allowed.${r}`) === null)).toEqual(['shiny_new'])
  })
})

// ---------- the keys the source uses ----------

const sources = import.meta.glob(['/src/**/*.{ts,tsx}', '!/src/**/*.test.{ts,tsx}', '!/src/copy/**', '!/src/**/*.d.ts'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>

const isAuditActionWord = (word: string): boolean => (AUDIT_ACTIONS as readonly string[]).includes(word)

describe('the keys src/** uses', () => {
  it('are all in the catalogue', () => {
    const files = Object.keys(sources)
    const used = new Set(Object.values(sources).flatMap(usedKeys))
    // a gate whose subject is empty is red
    expect(files.length).toBeGreaterThanOrEqual(25)
    expect(used.size).toBeGreaterThanOrEqual(25)
    const missing = [...used].filter((k) => !(k in catalogue) && !isAuditActionWord(k))
    expect(missing, 'a key used in src/** that no src/copy file defines').toEqual([])
  })

  it('excuses only the names of audit actions (`admin.create` is an action of the log, not a key), and an invented name under the same prefix is still found', () => {
    // the audit screen's closed list writes each action as a string, and some actions begin with a word that is also the prefix of a catalogue area (`admin.`)
    expect(isAuditActionWord('admin.create')).toBe(true)
    expect(isAuditActionWord('admin.nothing')).toBe(false)
    expect(isAuditActionWord('admin.audit.title')).toBe(false)
    // the label of every action is a key (audit.test.tsx holds that), so excusing the NAME never hides a missing sentence
    for (const action of AUDIT_ACTIONS) expect(maybeT(`admin.audit.action.${action}`), action).not.toBeNull()
  })

  it('does not count a key that is only written in a comment', () => {
    expect(usedKeys("// t('jobs.example')\nconst a = 1 /* t('jobs.other') */\nconst b = t('common.brand')")).toEqual(['common.brand'])
  })

  it('paired control: the scan does find a key that is not in the catalogue', () => {
    const fixture = `const a = t('common.brand'); const b = t("jobs.noSuchKey"); const c = { title: 'settings.alsoMissing' }`
    const found = usedKeys(fixture)
    expect(found).toEqual(['common.brand', 'jobs.noSuchKey', 'settings.alsoMissing'])
    expect(found.filter((k) => !(k in catalogue))).toEqual(['jobs.noSuchKey', 'settings.alsoMissing'])
  })
})

// ---------- the words of the API's vocabularies ----------

describe('words', () => {
  it('turns a closed-vocabulary word into a sentence, and an unknown word into a generic one, never the word', () => {
    expect(jobStatusText('succeeded')).toBe('Finished')
    expect(jobStatusText('teleporting')).not.toContain('teleporting')
    expect(resultStateText('missing_field')).toBe('Missing a value')
    expect(resultStateText('something_new')).toBe(t('common.resultState.other'))
    expect(malformedReasonText('no_at')).toBe(t('common.malformed.no_at'))
    expect(malformedReasonText('a_new_reason')).toBe(t('common.malformed.other'))
    expect(resultReasonText('no_mx')).toBe(t('common.reason.no_mx'))
    expect(resultReasonText('a_new_reason')).toBe(t('common.reason.other'))
  })

  it('reads the address reason and the field issues of the new routes, and never shows a word it does not know', () => {
    const address = apiError('validation_failed', { reason: 'the address is not valid', address_reason: 'no_at' }, 400)
    expect(addressReasonOf(address)).toBe('no_at')
    expect(malformedReasonText(addressReasonOf(address) ?? '')).toBe('There is no @ sign.')
    expect(addressReasonOf(apiError('validation_failed', {}, 400))).toBeNull()
    const account = apiError('validation_failed', { reason: 'the account is not valid', fields: ['smtp_host:required', 'daily_limit:out_of_range', 'weird', 7] }, 400)
    expect(fieldIssuesOf(account)).toEqual([
      { field: 'smtp_host', issue: 'required' },
      { field: 'daily_limit', issue: 'out_of_range' },
      { field: 'weird', issue: 'malformed' },
    ])
    expect(errorText(account)).toBe(t('error.validation_failed.account'))
    expect(fieldIssueText('required')).toBe('This is required.')
    expect(fieldIssueText('a_new_issue')).toBe(t('error.field.malformed'))
    expect(fieldIssuesOf(apiError('busy', undefined, 503))).toEqual([])
  })

  it('has a line for every refusal one line of a bulk add can carry, and the module 3 codes read as they should', () => {
    for (const code of M3_BULK_ERROR_CODES) expect(maybeT(`error.${code}`), code).not.toBeNull()
    expect(errorText(apiError('rate_limited', undefined, 429))).toBe(t('error.rate_limited'))
    expect(errorText(apiError('from_gate_ack_required', { from_gate: 'unaligned_warned' }, 422))).toBe(t('error.from_gate_ack_required'))
    expect(errorText(apiError('account_outcome_unknown', undefined, 503))).toContain('list of accounts')
  })

  it('has no sentence for a missing_field reason (it lists the user\'s own field names) and none for an empty reason', () => {
    expect(resultReasonText('first_name,plan', 'missing_field')).toBeNull()
    expect(resultReasonText(null)).toBeNull()
    expect(resultReasonText('')).toBeNull()
    expect(missingFieldNames('first_name, plan')).toEqual(['first_name', 'plan'])
    expect(missingFieldNames(null)).toEqual([])
  })
})

// ---------- the codes of the session routes (Phase 7) ----------

// The error table of Docs/session-api.md (written with the routes) has the same shape as the one of Docs/jobs-api.md, so the same reader (docErrorTable) reads it. The gate: every code of
// that table has a line a user can read (the sign-in area's own `auth.error.<code>`, or the API's `error.<code>` for the codes both share), and the codes this app turns into a kind of its own
// (the list below: what a sign-in page can say something specific about) are all in the document, so neither side can drift from the other.
const SESSION_KIND_CODES = ['invalid_credentials', 'no_session', 'csrf_refused', 'weak_password', 'link_invalid', 'mfa_invalid_code', 'enrol_forbidden', 'enrol_code_invalid', 'rate_limited', 'auth_unavailable'] as const

const sessionDoc = () => readFileSync('../Docs/session-api.md', 'utf8').replace(/\r/g, '')
const sessionLine = (code: string): string | null => maybeT(`auth.error.${code}`) ?? maybeT(`error.${code}`) ?? maybeT(`error.${code}.plain`)

describe('the session codes have wording', () => {
  it('reads the error table of Docs/session-api.md and finds a line a user can read for every code in it', () => {
    const { codes } = docErrorTable(sessionDoc())
    expect(codes.length).toBeGreaterThanOrEqual(10) // a gate whose subject is empty is red: the instrument must have found the table
    const missing = codes.filter((c) => sessionLine(c) === null)
    expect(missing, 'a code of Docs/session-api.md with no wording in src/copy/auth.ts or src/copy/errors.ts').toEqual([])
  })

  it('the codes this app turns into a kind of its own are all in the document (the document and the app say the same thing)', () => {
    const { codes } = docErrorTable(sessionDoc())
    for (const code of SESSION_KIND_CODES) expect(codes, code).toContain(code)
    for (const kind of AUTH_ERROR_KINDS) {
      if (kind === 'network' || kind === 'unknown') continue // the two the page makes itself
      expect(SESSION_KIND_CODES as readonly string[], kind).toContain(kind)
    }
  })

  it('paired control: a document with a code that has no wording is reported, and so is one the app has no kind for', () => {
    const md = '| 400 | `link_invalid` | x |\n| 409 | `brand_new_session_code` | y |'
    const { codes } = docErrorTable(md)
    expect(codes).toEqual(['link_invalid', 'brand_new_session_code'])
    expect(codes.filter((c) => sessionLine(c) === null)).toEqual(['brand_new_session_code'])
    expect(codes.filter((c) => !(SESSION_KIND_CODES as readonly string[]).includes(c))).toEqual(['brand_new_session_code'])
  })

  it('has a line in the sign-in area for every code that has a kind, and the client turns the code into that kind', () => {
    for (const code of SESSION_KIND_CODES) {
      const line = maybeT(`auth.error.${code}`)
      expect(line, code).not.toBeNull()
      expect(line, code).not.toBe('')
      const status = code === 'csrf_refused' || code === 'enrol_forbidden' || code === 'enrol_code_invalid' ? 403 : code === 'rate_limited' ? 429 : code === 'auth_unavailable' ? 503 : code === 'no_session' || code === 'invalid_credentials' ? 401 : 400
      const kind = classifyAuthFailure(status, { error: { code, message: 'x', request_id: 'r' } })
      expect(kind, code).toBe(code)
      expect(t(authErrorKey(kind)), code).toBe(line)
    }
  })

  it('the refusal of an enrolment code is ONE neutral sentence: it names no part of the code and no reason, and it is not the line of a non-administrator or of too many attempts (Phase 8)', () => {
    const line = t(authErrorKey('enrol_code_invalid'))
    for (const word of ['expired', 'used', 'replaced', 'wrong', 'incorrect', 'foreign', 'already', "another administrator's", 'attempt']) expect(line.toLowerCase(), word).not.toContain(word)
    expect(line).not.toBe(t(authErrorKey('enrol_forbidden')))
    expect(line).not.toBe(t(authErrorKey('rate_limited')))
    // paired control: the check can fail: a sentence that says which part was wrong is caught by it
    expect('That code has expired.'.toLowerCase()).toContain('expired')
    // the help text of the code field says where the code comes from, that it is used once and that it expires
    const hint = t('auth.mfa.enroll.code.hint')
    expect(hint).toMatch(/printed once/)
    expect(hint).toMatch(/another administrator/)
    expect(hint).toMatch(/expires/)
  })

  it('every kind the client can raise has its own line, and no two kinds share one (each says its own thing)', () => {
    const lines = AUTH_ERROR_KINDS.map((kind) => t(authErrorKey(kind)))
    expect(lines.every((l) => l.trim() !== '')).toBe(true)
    expect(new Set(lines).size).toBe(AUTH_ERROR_KINDS.length)
  })

  it('paired control: a code that is not in the list is "unknown" to the client, and the line of an unknown kind says nothing of the code', () => {
    expect(classifyAuthFailure(400, { error: { code: 'brand_new_session_code', message: 'x', request_id: 'r' } })).toBe('unknown')
    expect(t(authErrorKey('unknown'))).not.toMatch(/brand|code/i)
  })

  it('no sign-in line shows a code, a word of the sign-in service or a word of the internals of the platform', () => {
    const found = Object.entries(catalogue)
      .filter(([key]) => key.startsWith('auth.'))
      .flatMap(([key, value]) => copyViolations(key, value, codeWords))
    expect(found).toEqual([])
  })
})

// ---------- the codes of the admin API (Phase 7) ----------

// The error table of Docs/admin-api.md has the same shape as the others, so the same reader (docErrorTable) reads it. The gate: every code of that table has an operator line (error.<code>), the list of
// codes the admin API alone sends (api/errors.ts ADMIN_ONLY_ERROR_CODES) is exactly what that table has beyond the user API's, and every closed word the app has a line for is a word the documents or the
// code know (so a misspelt word cannot sit unused while the screen shows the general line).
const adminDoc = () => readFileSync('../Docs/admin-api.md', 'utf8').replace(/\r/g, '')
const userDoc = () => readFileSync('../Docs/jobs-api.md', 'utf8').replace(/\r/g, '')

/** Every word between backticks in a document (a closed word is always written so). */
function backtickedWords(md: string): Set<string> {
  return new Set([...md.matchAll(/`([a-z][a-z0-9_]*)`/g)].map((m) => m[1] as string))
}

// The closed words that no document names (the admin store's own `Invalid(field, why)` words, found in internal/admin and internal/adminapi): each is listed here, and the test below fails when a document
// learns one of them (the entry must then go), so this list can only shrink.
const ONLY_IN_THE_CODE = ['must_be_m1_or_m2', 'not_a_time', 'too_long', 'not_after_from']

/** A line of the catalogue for a key, with every variable a line may take, as a screen would have it. */
const fullVars = { module: 'Module 2', available: 5, needed: 9, shortfall: 4, limit: 3 }
const lineFor = (key: string): string | null => maybeT(key, fullVars) ?? maybeT(`${key}.plain`, fullVars)

describe('the admin codes have wording', () => {
  it('reads the error table of Docs/admin-api.md and finds an operator line for every code in it', () => {
    const { codes } = docErrorTable(adminDoc())
    expect(codes.length).toBeGreaterThanOrEqual(15) // a gate whose subject is empty is red: the instrument must have found the table
    const missing = codes.filter((c) => maybeT(`error.${c}`) === null && maybeT(`error.${c}.plain`) === null)
    expect(missing, 'a code of Docs/admin-api.md with no wording in src/copy/errors.ts').toEqual([])
    const unknown = codes.filter((c) => !(API_ERROR_CODES as readonly string[]).includes(c))
    expect(unknown, 'a code of Docs/admin-api.md that api/errors.ts does not list').toEqual([])
  })

  it('lists as admin-only exactly the codes the admin table has beyond the user API table', () => {
    const admin = docErrorTable(adminDoc()).codes
    const user = docErrorTable(userDoc()).codes
    const beyond = admin.filter((c) => !user.includes(c))
    expect(beyond.length).toBeGreaterThanOrEqual(8)
    expect([...beyond].sort()).toEqual([...ADMIN_ONLY_ERROR_CODES].sort())
    // the whole list is the two tables together, and nothing else
    expect([...new Set([...admin, ...user])].sort()).toEqual([...API_ERROR_CODES].sort())
  })

  it('paired control: a table with a code the catalogue lacks, or one the list lacks, is reported', () => {
    const md = '| 403 | `forbidden` | x |\n| 409 | `brand_new_admin_code` | y |'
    const { codes } = docErrorTable(md)
    expect(codes).toEqual(['forbidden', 'brand_new_admin_code'])
    expect(codes.filter((c) => maybeT(`error.${c}`) === null)).toEqual(['brand_new_admin_code'])
    expect(codes.filter((c) => !(API_ERROR_CODES as readonly string[]).includes(c))).toEqual(['brand_new_admin_code'])
    // an admin table that has a code beyond the user table's that the list does not hold is not equal to the list
    expect([...codes].sort()).not.toEqual([...ADMIN_ONLY_ERROR_CODES].sort())
  })

  it('has one line for each admin code and no two codes say the same thing', () => {
    const codes = [...ADMIN_ONLY_ERROR_CODES, 'impersonation_invalid', 'impersonation_read_only', 'audit_unavailable']
    const lines = codes.map((c) => {
      const line = maybeT(`error.${c}`)
      expect(line, c).not.toBeNull()
      return line
    })
    expect(new Set(lines).size).toBe(codes.length)
    // every one is a sentence an operator can act on: it ends with a full stop and says more than a few words
    for (const [i, line] of lines.entries()) {
      expect(line, codes[i]).toMatch(/\.$/)
      expect((line ?? '').split(' ').length, codes[i]).toBeGreaterThanOrEqual(6)
    }
  })

  it('has a line for every closed word of the admin API, and each word says its own thing', () => {
    const own: Record<string, readonly string[]> = {
      conflict: CONFLICT_REASONS,
      module_failed: MODULE_FAILED_REASONS,
      invite_unavailable: INVITE_UNAVAILABLE_REASONS,
    }
    for (const [code, words] of Object.entries(own)) {
      const lines = words.map((w) => {
        const line = lineFor(`error.${code}.${w}`)
        expect(line, `${code}.${w}`).not.toBeNull()
        return line
      })
      expect(new Set(lines).size, code).toBe(words.length)
    }
    const whys = ADMIN_VALIDATION_WHYS.map((w) => {
      const line = maybeT(`error.validation_failed.${w}`)
      expect(line, w).not.toBeNull()
      return line
    })
    expect(new Set(whys).size).toBe(ADMIN_VALIDATION_WHYS.length)
  })

  it('puts a line under a code only for one of that code\'s own closed words', () => {
    const own: Record<string, readonly string[]> = {
      not_allowed: NOT_ALLOWED_REASONS,
      preview_stale: PREVIEW_STALE_REASONS,
      conflict: CONFLICT_REASONS,
      module_failed: MODULE_FAILED_REASONS,
      invite_unavailable: INVITE_UNAVAILABLE_REASONS,
      validation_failed: [...ADMIN_VALIDATION_WHYS, 'template', 'account'],
    }
    // the codes errorText reads a closed `reason` for are exactly the ones listed here (validation_failed reads `why`)
    expect(Object.keys(own).filter((c) => c !== 'validation_failed').sort()).toEqual([...CLOSED_REASON_CODES].sort())
    let checked = 0
    for (const key of Object.keys(errors)) {
      const [, code, suffix] = key.split('.')
      const words = own[code ?? '']
      if (words === undefined || suffix === undefined || suffix === 'plain') continue
      checked++
      expect(words, `${key}: not one of the words of ${code}`).toContain(suffix)
    }
    expect(checked).toBeGreaterThanOrEqual(40)
    // paired control: the check does find a line under the wrong code
    expect((MODULE_FAILED_REASONS as readonly string[]).includes('busy')).toBe(false)
    expect((CONFLICT_REASONS as readonly string[]).includes('busy')).toBe(true)
  })

  it('every closed word is a word the documents or the code know, and the code-only list names the words no document has', () => {
    const doc = new Set([...backtickedWords(adminDoc()), ...backtickedWords(userDoc())])
    const words: string[] = [...CONFLICT_REASONS, ...MODULE_FAILED_REASONS, ...INVITE_UNAVAILABLE_REASONS, ...ADMIN_VALIDATION_WHYS]
    expect(words.length).toBeGreaterThanOrEqual(30)
    expect(doc.size).toBeGreaterThan(100) // the instrument must have read the documents
    const unknown = words.filter((w) => !doc.has(w) && !ONLY_IN_THE_CODE.includes(w))
    expect(unknown, 'a closed word that no document names and the code-only list does not excuse: a typo, or a doc row missing').toEqual([])
    const stale = ONLY_IN_THE_CODE.filter((w) => doc.has(w) || !words.includes(w))
    expect(stale, 'an entry of the code-only list that a document names now, or that is no closed word any more: remove it').toEqual([])
  })

  it('paired control: a misspelt closed word is not a word of the documents', () => {
    const doc = new Set([...backtickedWords(adminDoc()), ...backtickedWords(userDoc())])
    expect(doc.has('vendor_must_exceed_one')).toBe(true)
    expect(doc.has('vendor_must_exceed_on')).toBe(false)
    expect(doc.has('login_created_account_not_saved')).toBe(true)
  })

  it('the modules a line may name are the three of the platform', () => {
    expect([...MODULE_IDS]).toEqual(['m1', 'm2', 'm3'])
  })

  it('no operator line shows a code, a snake_case token, a backtick or a stray brace, and the deny-list holds for all of them', () => {
    const operator = Object.entries(catalogue).filter(([key]) => isOperatorKey(key))
    expect(operator.length).toBeGreaterThanOrEqual(40)
    expect(operator.flatMap(([k, v]) => copyViolations(k, v, codeWords))).toEqual([])
    const words = denyList(readFileSync('src/copy/internal-words.json', 'utf8'))
    expect(operator.flatMap(([k, v]) => denyViolations(k, v, words))).toEqual([])
  })
})

describe('errorText for the admin API', () => {
  it('reads details.field and details.why onto the error, and only when they are strings', () => {
    const err = apiError('validation_failed', { field: 'cost', why: 'vendor_must_exceed_one' }, 400)
    expect(err.field).toBe('cost')
    expect(err.why).toBe('vendor_must_exceed_one')
    const odd = apiError('validation_failed', { field: 3, why: { a: 1 } }, 400)
    expect(odd.field).toBeUndefined()
    expect(odd.why).toBeUndefined()
  })

  it('says why a field was refused when the word is one of the closed list, and says the general thing for any other word', () => {
    const vendor = errorText(apiError('validation_failed', { field: 'cost', why: 'vendor_must_exceed_one' }, 400))
    expect(vendor).toBe(t('error.validation_failed.vendor_must_exceed_one'))
    expect(vendor).toContain('more than 1 credit')
    const future = errorText(apiError('validation_failed', { field: 'until', why: 'not_in_the_future' }, 400))
    expect(future).not.toBe(vendor)
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const other = errorText(apiError('validation_failed', { field: 'cost', why: 'a_brand_new_word' }, 400))
    expect(other).toBe(t('error.validation_failed'))
    expect(other).not.toContain('brand')
    expect(warn).not.toHaveBeenCalled() // a why that is not listed is the general line, not a mistake
    // the template refusal keeps winning over a why
    expect(errorText(apiError('validation_failed', { part: 'html', line: 1, column: 2, why: 'invalid' }, 400))).toContain('line 1')
  })

  it('names the module of a module failure, in the words of its closed reason, and never the module\'s text', () => {
    const timeout = errorText(apiError('module_failed', { module: 'm2', reason: 'timeout' }, 502))
    expect(timeout).toContain('Module 2')
    expect(timeout).toBe(t('error.module_failed.timeout', { module: 'Module 2' }))
    const refused = errorText(apiError('module_failed', { module: 'm3', reason: 'refused' }, 502))
    expect(refused).toContain('Module 3')
    expect(refused).not.toBe(errorText(apiError('module_failed', { module: 'm3', reason: 'timeout' }, 502)))
    // a module this app does not know, or none, or a reason it has no line for: the code's own line, no brace, no invented name
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    for (const details of [{ module: 'm9', reason: 'timeout' }, { reason: 'timeout' }, { module: 'm1', reason: 'a_new_reason' }, undefined]) {
      const text = errorText(apiError('module_failed', details, 502))
      expect(text, JSON.stringify(details)).not.toMatch(/[{}]/)
      expect(text).not.toContain('m9')
      expect(text, JSON.stringify(details)).toBe(t('error.module_failed'))
    }
    warn.mockRestore()
    const body = JSON.stringify({ error: { code: 'module_failed', message: 'LEAK-the-modules-sentence', request_id: 'req_1', details: { module: 'm1', reason: 'LEAK-reason' } } })
    expect(errorText(apiErrorFromResponse(502, body, null))).not.toContain('LEAK')
  })

  it('puts the credits of a refused adjustment in the line, and says the plain thing without them', () => {
    const withNumbers = errorText(apiError('conflict', { reason: 'insufficient_credits', available: 1200, needed: 15000, shortfall: 13800 }))
    expect(withNumbers).toContain('1,200')
    expect(withNumbers).toContain('15,000')
    const plain = errorText(apiError('conflict', { reason: 'insufficient_credits' }))
    expect(plain).toBe(t('error.conflict.insufficient_credits.plain'))
    expect(plain).not.toMatch(/\{|\d/)
    expect(errorText(apiError('conflict', { reason: 'busy' }))).toBe(t('error.conflict.busy'))
  })

  it('says the general thing for a conflict with no reason or an unknown one, and that it covers disabling yourself', () => {
    expect(errorText(apiError('conflict'))).toBe(t('error.conflict'))
    expect(t('error.conflict')).toContain('your own account')
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(errorText(apiError('conflict', { reason: 'a_brand_new_reason' }))).toBe(t('error.conflict'))
    expect(warn).toHaveBeenCalledWith(expect.stringContaining('a_brand_new_reason'))
  })

  it('tells an invitation that was sent but not saved from invitations that are not set up', () => {
    const notSaved = errorText(apiError('invite_unavailable', { reason: 'login_created_account_not_saved' }, 503))
    const off = errorText(apiError('invite_unavailable', undefined, 503))
    expect(notSaved).not.toBe(off)
    expect(notSaved).toContain('Do not invite the address again')
    expect(off).toContain('nothing was sent')
  })

  it('every admin code gets its own operator line, never the generic one, and never the server\'s text', () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {}) // a reason the app has no line for is logged, and the code's own line is shown
    for (const code of [...ADMIN_ONLY_ERROR_CODES, 'impersonation_invalid', 'impersonation_read_only', 'audit_unavailable']) {
      const text = errorText(apiError(code, { reason: 'LEAK' }))
      expect(text, code).not.toBe(t('error.unknown'))
      expect(text, code).not.toContain('LEAK')
    }
  })
})

// ---------- the wait of a rate limit (Phase 8) ----------

describe('the wait of a rate limit', () => {
  it('is said in words, rounded up, never a number of milliseconds or a code', () => {
    expect(waitPhrase(1)).toBe('1 second')
    expect(waitPhrase(0)).toBe('1 second')
    expect(waitPhrase(Number.NaN)).toBe('1 second')
    expect(waitPhrase(2)).toBe('2 seconds')
    expect(waitPhrase(59)).toBe('59 seconds')
    expect(waitPhrase(60)).toBe('1 minute')
    expect(waitPhrase(61)).toBe('2 minutes') // up, so nobody tries a moment too early
    expect(waitPhrase(900)).toBe('15 minutes')
    expect(waitPhrase(5400)).toBe('90 minutes')
    expect(waitPhrase(5401)).toBe('2 hours')
    expect(waitPhrase(3600 * 3)).toBe('3 hours')
  })

  it('errorText says the wait of an ApiError that carries one, for the user API and the admin API alike, and has a general line for one that does not', () => {
    const limited = (retryAfterSeconds?: number) => new ApiError({ status: 429, code: 'rate_limited', retryAfterSeconds })
    expect(errorText(limited(30))).toBe(t('error.rate_limited.wait', { wait: '30 seconds' }))
    expect(errorText(limited(30))).toContain('30 seconds')
    expect(errorText(limited(600))).toContain('10 minutes')
    // control: no wait (or none above zero) is the general line, and a wait is never put on another code
    expect(errorText(limited())).toBe(t('error.rate_limited'))
    expect(errorText(limited(0))).toBe(t('error.rate_limited'))
    expect(errorText(new ApiError({ status: 503, code: 'auth_unavailable', retryAfterSeconds: 30 }))).not.toContain('30 seconds')
  })

  it('authErrorText says the wait of a sign-in refusal that carries one, and the line of its kind for every other', () => {
    expect(authErrorText(new AuthError('rate_limited', 429, 120))).toBe(t('auth.error.rate_limited.wait', { wait: '2 minutes' }))
    expect(authErrorText(new AuthError('rate_limited', 429, 120))).toContain('2 minutes')
    expect(authErrorText(new AuthError('rate_limited', 429))).toBe(t('auth.error.rate_limited'))
    expect(authErrorText(new AuthError('rate_limited', 429, 0))).toBe(t('auth.error.rate_limited'))
    expect(authErrorText(new AuthError('invalid_credentials', 401, 120))).toBe(t('auth.error.invalid_credentials'))
    expect(authErrorText(new Error('x'))).toBe(t('auth.error.unknown'))
  })

  it('the lines of a wait stay calm: no code, no exclamation, and the same rules as every other line', () => {
    for (const key of ['error.rate_limited.wait', 'auth.error.rate_limited.wait', 'common.boot.waiting'] as const) {
      const line = t(key, { wait: '2 minutes' })
      expect(line, key).toContain('2 minutes')
      expect(line, key).not.toContain('!')
      expect(copyViolations(key, catalogue[key], codeWords), key).toEqual([])
    }
  })
})
