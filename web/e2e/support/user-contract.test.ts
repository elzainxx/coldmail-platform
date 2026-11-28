// Holds web/e2e/support/user-contract.ts to Docs/jobs-api.md, in both directions (see the header of that file for why the impersonation spec carries a constant). Runs with the app's own tests (`npm test`; the
// `web` workflow checks the whole repository out, so ../Docs is there, as admin-contract.test.ts reads ../Docs/admin-api.md). Every check has a paired control that proves the reader can fail.
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { NOBODY_JOB, USER_ROUTES, docUserRoutes, expandUserRoute, routeDrift, userReadRoutes, userWriteRoutes } from './user-contract.ts'

const jobsApi = (): string => readFileSync('../Docs/jobs-api.md', 'utf8').replace(/\r/g, '')

describe('the route table of the user API', () => {
  it('is the route table of Docs/jobs-api.md: no row missing, no row extra', () => {
    const doc = docUserRoutes(jobsApi())
    expect(doc.length, 'the instrument found the document\'s route table (a gate whose subject is empty is red)').toBeGreaterThanOrEqual(27)
    expect(routeDrift('the user route table', USER_ROUTES, doc)).toEqual([])
  })

  it('CONTROL: a document with one more row, one row fewer or one row renamed is reported, naming the row', () => {
    const doc = docUserRoutes(jobsApi())
    expect(routeDrift('t', USER_ROUTES, [...doc, 'POST /v1/brand-new'])).toEqual(["t: the document has 'POST /v1/brand-new' and user-contract.ts does not"])
    expect(routeDrift('t', USER_ROUTES, doc.slice(1))).toEqual([`t: user-contract.ts has '${USER_ROUTES[0]}' and the document does not`])
    const renamed = doc.map((r) => (r === 'GET /v1/me' ? 'GET /v1/meX' : r))
    expect(routeDrift('t', USER_ROUTES, renamed)).toHaveLength(2)
    expect(routeDrift('t', [...USER_ROUTES, 'GET /v1/me'], doc)).toEqual(['t: user-contract.ts lists a row twice'])
  })

  it('reads a row the way the Go test does: a backticked METHOD /v1/ path at the start of a table row, nothing else, and not the admin API\'s', () => {
    const md = ['| `GET /v1/a` | x |', '| Route | y |', 'a line that says `GET /v1/not-a-row` in prose', '| `POST /v1/b/{id}` | z |', '| `GET /v1/admin/me` | w |', '| `GET /other` | v |'].join('\n')
    expect(docUserRoutes(md)).toEqual(['GET /v1/a', 'POST /v1/b/{id}'])
  })
})

describe('the expansion of the table into requests', () => {
  it('splits the table into reads and writes, fills the placeholder and leaves no brace', () => {
    const writes = userWriteRoutes()
    const reads = userReadRoutes()
    expect(writes.length + reads.length).toBe(USER_ROUTES.length)
    expect(writes.length, 'the user API has seventeen routes that are not reads').toBe(17)
    expect(writes.every((r) => r.method !== 'GET')).toBe(true)
    expect(reads.every((r) => r.method === 'GET')).toBe(true)
    expect([...writes, ...reads].some((r) => /[{}]/.test(r.path)), 'a request still holds a placeholder').toBe(false)
    expect(expandUserRoute('POST /v1/jobs/{id}/pause').path).toBe(`/v1/jobs/${NOBODY_JOB}/pause`)
    expect(writes.some((r) => r.template === 'POST /v1/templates/check'), 'the check route writes nothing but is refused all the same: the rule is the verb\'s').toBe(true)
  })

  it('CONTROL: a placeholder it has no value for, and a row that is not METHOD /v1/path, are errors and never a request', () => {
    expect(() => expandUserRoute('GET /v1/things/{thing}')).toThrow(/no value for/)
    expect(() => expandUserRoute('GET')).toThrow(/METHOD/)
    expect(() => expandUserRoute('DELETE /v1/jobs/{id}')).toThrow(/METHOD/)
    expect(() => expandUserRoute('GET /v2/jobs')).toThrow(/METHOD/)
  })
})
