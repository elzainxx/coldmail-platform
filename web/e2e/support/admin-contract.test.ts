// Holds web/e2e/support/admin-contract.ts to the documents it was made from, in both directions (see the header of that file for why the specs carry constants). Runs with the app's own tests (`npm test`, the `web`
// workflow checks the whole repository out, so ../Docs and ../internal are there: the copy catalogue's tests read ../Docs the same way). Every check has a paired control that proves the reader can fail.
import { readdirSync, readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { AUDIT_ACTIONS as FILTER_ACTIONS } from '../../src/pages/admin/audit/filters.ts'
import {
  ADMIN_ROUTES,
  AUDIT_ACTIONS,
  AUDIT_ACTION_DRIVEN_BY,
  MODULE_ACCOUNT_VERBS,
  NOBODY,
  docActions,
  docRoutes,
  entryTypeOf,
  expandRoute,
  expandRoutes,
  goActionConstants,
  listDrift,
  sectionOf,
} from './admin-contract.ts'

const read = (path: string): string => readFileSync(path, 'utf8').replace(/\r/g, '')
const adminApi = (): string => read('../Docs/admin-api.md')
const phase7 = (): string => read('../Docs/phase-7-spec.md')

describe('the route table of the admin API', () => {
  it('is the route table of Docs/admin-api.md: no row missing, no row extra', () => {
    const doc = docRoutes(adminApi())
    expect(doc.length, 'the instrument found the document\'s route table (a gate whose subject is empty is red)').toBeGreaterThanOrEqual(55)
    expect(listDrift('the admin route table', ADMIN_ROUTES, doc)).toEqual([])
  })

  it('CONTROL: a document with one more row, one row fewer or one row renamed is reported, naming the row', () => {
    const doc = docRoutes(adminApi())
    expect(listDrift('t', ADMIN_ROUTES, [...doc, 'GET /v1/admin/brand-new'])).toEqual(["t: the document has 'GET /v1/admin/brand-new' and admin-contract.ts does not"])
    expect(listDrift('t', ADMIN_ROUTES, doc.slice(1))).toEqual([`t: admin-contract.ts has '${ADMIN_ROUTES[0]}' and the document does not`])
    const renamed = doc.map((r) => (r === 'GET /v1/admin/me' ? 'GET /v1/admin/meX' : r))
    expect(listDrift('t', ADMIN_ROUTES, renamed)).toHaveLength(2)
    expect(listDrift('t', [...ADMIN_ROUTES, 'GET /v1/admin/me'], doc)).toEqual(['t: admin-contract.ts lists a row twice'])
  })

  it('reads a row the way the Go test does: a backticked METHOD /v1/admin/ path at the start of a table row, nothing else', () => {
    const md = ['| `GET /v1/admin/a` | x |', '| Route | y |', 'a line that says `GET /v1/admin/not-a-row` in prose', '| `POST /v1/admin/b/{id}` | z |', '| `GET /v1/other` | w |'].join('\n')
    expect(docRoutes(md)).toEqual(['GET /v1/admin/a', 'POST /v1/admin/b/{id}'])
  })
})

describe('the expansion of a row into requests', () => {
  it('fills every placeholder, gives the {module} rows one request per module, and leaves no brace', () => {
    const all = expandRoutes()
    expect(all.length).toBeGreaterThan(ADMIN_ROUTES.length)
    expect(all.some((r) => /[{}]/.test(r.path)), 'a request still holds a placeholder').toBe(false)
    expect(all.filter((r) => r.template === 'GET /v1/admin/modules/{module}/accounts').map((r) => r.path)).toEqual(['/v1/admin/modules/m2/accounts', '/v1/admin/modules/m3/accounts'])
    expect(expandRoute('GET /v1/admin/jobs/{id}/items/{ordinal}/message').map((r) => r.path)).toEqual([`/v1/admin/jobs/${NOBODY}/items/1/message`])
    // a switch of the sweep is one that does not exist (the handler answers 404 before it reads the body): the sweep can never throw a real switch
    expect(expandRoute('POST /v1/admin/switches/{name}/engage').map((r) => r.path)).toEqual(['/v1/admin/switches/nosuchswitch/engage'])
    expect(all.filter((r) => /\/switches\/(panic|kill_m[123])\//.test(r.path)), 'no request of the sweep names a real switch').toEqual([])
    // module 1's rows are rows of the table with their own placeholders filled
    expect(expandRoute('POST /v1/admin/modules/m1/nodes/{id}/{verb}').map((r) => r.path)).toEqual([`/v1/admin/modules/m1/nodes/${NOBODY}/quarantine`])
    expect(all.filter((r) => r.hasBody).every((r) => r.method !== 'GET')).toBe(true)
    expect(all.filter((r) => !r.hasBody).every((r) => r.method === 'GET')).toBe(true)
  })

  it('CONTROL: a placeholder it has no value for, and a row that is not METHOD /path, are errors and never a request', () => {
    expect(() => expandRoute('GET /v1/admin/things/{thing}')).toThrow(/no value for/)
    expect(() => expandRoute('GET')).toThrow(/METHOD \/path/)
    expect(() => expandRoute('DELETE /v1/admin/me')).toThrow(/METHOD \/path/)
  })
})

describe('the closed list of audit actions', () => {
  it('is what the two documents say: the seventeen of the phase spec and the break-glass, and the module operations of the admin API', () => {
    const { fromSpec, fromModuleRows, fromUsersSentence, fromImpersonation, fromRouteRows, fromM1Sentence } = docActions(phase7(), adminApi())
    expect(fromSpec.length, 'the phase spec\'s "Audit actions" section names the eighteen it is known to name').toBeGreaterThanOrEqual(18)
    expect(fromModuleRows.length, 'the admin API\'s module rows name the six account verbs, the pool and the dial').toBeGreaterThanOrEqual(8)
    expect(fromUsersSentence.length, 'the admin API\'s sentence "The audit actions are ..." names its eight').toBeGreaterThanOrEqual(8)
    expect(fromImpersonation, 'the section of the admin API on the read-only view names the action of a look at the content of a user').toEqual(['content.impersonated_view'])
    // Phase 8: the rows of the route table that say "`action` audit row" and the sentence that names module 1's nine
    expect(fromRouteRows, 'the route table names the actions of the administrator management, the test alert and the switches').toEqual(
      expect.arrayContaining(['admin.create', 'admin.enrolment_code.issue', 'admin.deactivate', 'alert.test', 'switch.engage', 'switch.release']),
    )
    expect(fromM1Sentence, 'the sentence "The audit actions of module 1 are ..." names its nine').toHaveLength(9)
    expect(fromM1Sentence.every((a) => a.startsWith('module.m1.'))).toBe(true)
    expect(listDrift('the audit actions', AUDIT_ACTIONS, [...new Set([...fromSpec, ...fromModuleRows, ...fromImpersonation, ...fromRouteRows, ...fromM1Sentence])])).toEqual([])
    // the second statement of the same names (the admin API's) is part of the first
    for (const a of fromUsersSentence) expect(AUDIT_ACTIONS as readonly string[], a).toContain(a)
  })

  it('knows the six account verbs the same way as the list does, and says who drives every action', () => {
    expect(AUDIT_ACTIONS.filter((a) => a.startsWith('module.account.'))).toEqual(MODULE_ACCOUNT_VERBS.map((v) => `module.account.${v}`))
    expect(Object.keys(AUDIT_ACTION_DRIVEN_BY).sort()).toEqual([...AUDIT_ACTIONS].sort())
    expect(new Set(Object.values(AUDIT_ACTION_DRIVEN_BY))).toEqual(new Set(['admin-actions-audit', 'break-glass', 'admin-enrolment', 'admin-breakglass-banner', 'admin-m1-console', 'admin-switches']))
    expect(AUDIT_ACTIONS.filter((a) => AUDIT_ACTION_DRIVEN_BY[a] === 'break-glass')).toEqual(['m3.break_glass.reveal'])
    expect(AUDIT_ACTIONS.filter((a) => AUDIT_ACTION_DRIVEN_BY[a] === 'admin-enrolment')).toEqual(['admin.create', 'admin.enrolment_code.issue', 'admin.deactivate'])
    expect(AUDIT_ACTIONS.filter((a) => a.startsWith('module.m1.'))).toHaveLength(9)
    expect(AUDIT_ACTIONS.filter((a) => a.startsWith('module.m1.')).every((a) => AUDIT_ACTION_DRIVEN_BY[a] === 'admin-m1-console')).toBe(true)
  })

  it('is the list the audit screen can filter by: no action the log can hold is missing from the select, none is there that the platform does not write', () => {
    expect([...FILTER_ACTIONS].sort()).toEqual([...AUDIT_ACTIONS].sort())
    // CONTROL: the comparison can fail (an action dropped from the select is reported)
    expect(listDrift('t', AUDIT_ACTIONS, FILTER_ACTIONS.filter((a) => a !== 'switch.release'))).toEqual(["t: admin-contract.ts has 'switch.release' and the document does not"])
  })

  it('says `content_view` for the four views of content and `action` for every other', () => {
    expect(AUDIT_ACTIONS.filter((a) => entryTypeOf(a) === 'content_view')).toEqual(['content.items', 'content.template', 'content.message', 'content.impersonated_view'])
  })

  it('names every action constant the Go store declares (the store cannot grow an action the specs do not know)', () => {
    const files = readdirSync('../internal/admin').filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'))
    expect(files.length, 'the instrument found the admin store\'s files').toBeGreaterThan(5)
    const declared = new Set(files.flatMap((f) => goActionConstants(read(`../internal/admin/${f}`))))
    expect(declared.size, 'the instrument found the store\'s action constants (a gate whose subject is empty is red)').toBeGreaterThanOrEqual(14)
    const unknown = [...declared].filter((a) => !(AUDIT_ACTIONS as readonly string[]).includes(a))
    expect(unknown, 'an action the Go store declares that admin-contract.ts does not list').toEqual([])
  })

  it('CONTROL: a document with an action more, or one fewer, is reported; a document the reader cannot find its sections in reads as empty', () => {
    const { fromSpec, fromModuleRows, fromImpersonation, fromRouteRows, fromM1Sentence } = docActions(phase7(), adminApi())
    const doc = [...new Set([...fromSpec, ...fromModuleRows, ...fromImpersonation, ...fromRouteRows, ...fromM1Sentence])]
    expect(listDrift('t', AUDIT_ACTIONS, [...doc, 'user.delete'])).toEqual(["t: the document has 'user.delete' and admin-contract.ts does not"])
    expect(listDrift('t', AUDIT_ACTIONS, doc.filter((a) => a !== 'credits.grant'))).toEqual(["t: admin-contract.ts has 'credits.grant' and the document does not"])
    expect(listDrift('t', AUDIT_ACTIONS, doc.filter((a) => a !== 'switch.engage' && a !== 'module.m1.node.drain')).sort()).toEqual([
      "t: admin-contract.ts has 'module.m1.node.drain' and the document does not",
      "t: admin-contract.ts has 'switch.engage' and the document does not",
    ])
    expect(docActions('no such section', 'nothing here')).toEqual({ fromSpec: [], fromModuleRows: [], fromUsersSentence: [], fromImpersonation: [], fromRouteRows: [], fromM1Sentence: [] })
    // the two Phase 8 readers read what they are meant to and nothing else
    const rows = ['| `POST /v1/admin/x` | a | `thing.made` audit row; also `not.an.action` in prose |', 'a line about the `prose.row` audit row', '| `GET /v1/admin/y` | b | `a.b` audit rows, the first first |'].join('\n')
    expect(docActions('', rows).fromRouteRows).toEqual(['thing.made', 'a.b'])
    expect(docActions('', 'The audit actions of module 1 are `module.m1.a`, `module.m1.b` and `module.m1.c`; `target_type` is `module`').fromM1Sentence).toEqual(['module.m1.a', 'module.m1.b', 'module.m1.c'])
    expect(goActionConstants('const ActionX = "a.b"\nconst notAnAction = "c.d"\nBreakGlassAction = "e.f.g"')).toEqual(['a.b', 'e.f.g'])
  })

  it('reads a section up to the next heading of its own level, and not past it', () => {
    const md = '# T\n### Audit actions (a list)\n`a.b`, `c.d`\n#### a sub heading\n`e.f`\n### Next\n`g.h`\n'
    expect(sectionOf(md, '### Audit actions')).toContain('`e.f`')
    expect(sectionOf(md, '### Audit actions')).not.toContain('`g.h`')
    expect(sectionOf(md, '### Missing')).toBe('')
  })
})
