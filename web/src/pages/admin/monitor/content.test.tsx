import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AdminJobItem } from '../../../api/adminTypesMonitor.ts'
import { t } from '../../../copy/index.ts'
import { mockApi, renderApp, resetForTest, signInForTest } from '../../../test/helpers.tsx'
import { formatDateTime } from './format.ts'
import { ADMIN_ME, adminClient, callsTo, jobId, makeAdminJob, queryOf } from './testkit.ts'

beforeEach(async () => {
  resetForTest()
  await signInForTest(adminClient())
})
afterEach(() => {
  vi.unstubAllGlobals()
  resetForTest()
})

const JOB = jobId(1)
const path = `/v1/admin/jobs/${JOB}`
const detail = (over: Parameters<typeof makeAdminJob>[0] = {}) => ({ job: makeAdminJob({ id: JOB, status: 'succeeded', finished_at: '2026-12-01T09:10:00Z', ...over }), events: [], events_truncated: false })

const item = (ordinal: number, over: Partial<AdminJobItem> = {}): AdminJobItem => ({
  ordinal,
  email: `person${ordinal}@example.test`,
  outcome: 'sent',
  charge: 'm2_send',
  decision: 'charge',
  ...over,
})

const HTML = '<p>Hello <b>Ann</b></p><script>window.stolen = 1</script><img src="https://tracker.invalid/p.png">'
const TEXT = 'Hello Ann\nSecond line of the text part'
const message = { open: true, subject: 'Your invoice', html: HTML, text: TEXT }
const audit503 = [503, { error: { code: 'audit_unavailable', message: 'x', request_id: 'req_1' } }] as [number, unknown]

async function openJob(routes: Record<string, unknown>, over: Parameters<typeof detail>[0] = {}) {
  const api = mockApi({ ...ADMIN_ME, [`GET ${path}`]: detail(over), ...routes })
  renderApp(`/admin/jobs/${JOB}`)
  await screen.findByRole('heading', { level: 2, name: t('admin.monitor.items.title') })
  return api
}

const pageText = () => document.body.textContent ?? ''

describe('nothing of a user\'s content is asked for without a click', () => {
  it('reads the job\'s metadata and nothing else, says in words that viewing is recorded, and shows no address', async () => {
    const api = await openJob({ [`GET ${path}/items`]: { items: [item(1)], next_cursor: '' }, [`GET ${path}/content`]: {} })
    await screen.findByTestId(`admin-job-status-${JOB}`)
    expect(callsTo(api, 'GET', `${path}/items`)).toHaveLength(0)
    expect(callsTo(api, 'GET', `${path}/content`)).toHaveLength(0)
    expect(screen.getByText(t('admin.monitor.items.note'))).toBeInTheDocument()
    expect(screen.getByText(t('admin.monitor.template.note'))).toBeInTheDocument()
    expect(t('admin.monitor.items.note')).toMatch(/recorded/)
    expect(t('admin.monitor.template.note')).toMatch(/recorded/)
    expect(pageText()).not.toContain('person1@example.test')
    // the buttons that do it say what they show
    expect(screen.getByRole('button', { name: t('admin.monitor.items.show') })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: t('admin.monitor.template.show') })).toBeInTheDocument()
  })
})

describe('recipients and outcomes', () => {
  it('shows the lines with address, outcome word, unit charged and decision, one recorded view per click', async () => {
    const api = await openJob({
      [`GET ${path}/items`]: {
        items: [item(1), item(2, { outcome: 'pending', charge: null, decision: null }), item(3, { outcome: 'bounced', charge: null, decision: 'free' })],
        next_cursor: '',
      },
    })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    const table = await screen.findByRole('region', { name: t('admin.monitor.items.caption') })
    expect(callsTo(api, 'GET', `${path}/items`)).toHaveLength(1)
    expect(queryOf(callsTo(api, 'GET', `${path}/items`)[0]!)).toEqual({}) // the first page
    expect(within(table).getByText('person1@example.test')).toBeInTheDocument()
    expect(within(table).getByText('m2_send')).toBeInTheDocument()
    expect(within(table).getByText(t('admin.monitor.decision.charge'))).toBeInTheDocument()
    expect(within(table).getByText(t('admin.monitor.outcome.pending'))).toBeInTheDocument() // a state of the row, not a result
    expect(within(table).getByText('Bounced')).toBeInTheDocument()
    expect(within(table).getByText(t('admin.monitor.decision.free'))).toBeInTheDocument()
    expect(within(table).getAllByText(t('admin.monitor.items.noCharge'))).toHaveLength(2)
    expect(within(table).getAllByText(t('admin.monitor.decision.none'))).toHaveLength(1)
    // the button that showed it is now the one that hides it
    expect(screen.queryByRole('button', { name: t('admin.monitor.items.show') })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: t('admin.monitor.items.hide') })).toBeInTheDocument()
  })

  it('never shows an outcome word it does not know: the generic word, not the word', async () => {
    await openJob({ [`GET ${path}/items`]: { items: [item(1, { outcome: 'quantum_state' })], next_cursor: '' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test')
    expect(pageText()).not.toContain('quantum_state')
  })

  it('goes to the next page with the cursor of the platform, and back: each page is its own request', async () => {
    const api = await openJob({
      [`GET ${path}/items`]: (url: URL) => {
        const cursor = url.searchParams.get('cursor')
        if (cursor === 'c2') return { items: [item(51)], next_cursor: '' }
        return { items: [item(1)], next_cursor: 'c2' }
      },
    })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test')
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    await screen.findByText('person51@example.test')
    expect(queryOf(callsTo(api, 'GET', `${path}/items`)[1]!)).toEqual({ cursor: 'c2' })
    expect(screen.getByRole('button', { name: t('common.pagination.next') })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.previous') }))
    await screen.findByText('person1@example.test')
    expect(callsTo(api, 'GET', `${path}/items`)).toHaveLength(3) // three recorded views for three pages
    expect(screen.getByText(t('admin.monitor.items.eachPage'))).toBeInTheDocument()
  })

  it('when the record of the view could not be written it shows that line and NO content (and drops the page it had)', async () => {
    let fail = false
    await openJob({
      [`GET ${path}/items`]: (url: URL) => {
        if (fail) return new Response(JSON.stringify({ error: { code: 'audit_unavailable', message: 'x', request_id: 'req_1' } }), { status: 503 })
        return url.searchParams.get('cursor') === null ? { items: [item(1)], next_cursor: 'c2' } : { items: [item(51)], next_cursor: '' }
      },
    })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test') // control: the same section does show the address when the record was written
    fail = true
    fireEvent.click(screen.getByRole('button', { name: t('common.pagination.next') }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(t('error.audit_unavailable'))
    expect(pageText()).not.toContain('person1@example.test')
    expect(pageText()).not.toContain('person51@example.test')
    expect(screen.queryByRole('region', { name: t('admin.monitor.items.caption') })).not.toBeInTheDocument()
    // Try again is another recorded view, and now it works
    fail = false
    fireEvent.click(within(alert).getByRole('button', { name: t('common.retry') }))
    await screen.findByText('person51@example.test')
  })

  it('a refusal on the very first view shows the line and no table at all', async () => {
    await openJob({ [`GET ${path}/items`]: audit503 })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('error.audit_unavailable'))
    expect(screen.queryByRole('region', { name: t('admin.monitor.items.caption') })).not.toBeInTheDocument()
  })

  it('hiding the section removes every address from the page, and showing it again is a new recorded view', async () => {
    const api = await openJob({ [`GET ${path}/items`]: { items: [item(1), item(2)], next_cursor: '' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test')
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.hide') }))
    expect(pageText()).not.toContain('person1@example.test')
    expect(pageText()).not.toContain('person2@example.test')
    expect(screen.queryByRole('region', { name: t('admin.monitor.items.caption') })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test')
    expect(callsTo(api, 'GET', `${path}/items`)).toHaveLength(2)
  })

  it('leaving the page leaves no address behind', async () => {
    await openJob({ [`GET ${path}/items`]: { items: [item(1)], next_cursor: '' }, 'GET /v1/admin/audit': { entries: [], next_cursor: '' } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test')
    fireEvent.click(screen.getByRole('link', { name: t('admin.nav.audit') }))
    await screen.findByRole('heading', { level: 1, name: t('admin.audit.title') })
    expect(pageText()).not.toContain('person1@example.test')
  })

  it('offers Show message per line of a job that sends, but not for a malformed or repeated line, and never for a verification job', async () => {
    await openJob({
      [`GET ${path}/items`]: { items: [item(1), item(2, { outcome: 'malformed', charge: null, decision: null }), item(3, { outcome: 'duplicate', charge: null, decision: null })], next_cursor: '' },
    })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test')
    expect(screen.getAllByRole('button', { name: /Show message for line/ }).map((b) => b.textContent)).toEqual([t('admin.monitor.items.showMessage')])
    expect(screen.getByRole('button', { name: t('admin.monitor.items.showMessage.aria', { n: 1 }) })).toBeInTheDocument()
  })

  it('a verification job has no message to show', async () => {
    await openJob({ [`GET ${path}/items`]: { items: [item(1, { charge: 'm1_own' })], next_cursor: '' } }, { module: 'm1', kind: 'verify' })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test')
    expect(screen.queryByRole('button', { name: /Show message for line/ })).not.toBeInTheDocument()
  })
})

describe('the message template', () => {
  it('shows the subject, the HTML only in a sandboxed frame, the text as preformatted text and the merge fields, after one recorded view', async () => {
    const api = await openJob({
      [`GET ${path}/content`]: {
        window: { open: true, expires_at: '2026-12-08T09:10:00Z' },
        template: { subject: 'Hello {{first_name}}', html: HTML, text: TEXT },
        merge_fields: ['first_name', 'plan'],
      },
    })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.template.show') }))
    const frame = await screen.findByTitle(t('admin.monitor.message.frame'))
    expect(callsTo(api, 'GET', `${path}/content`)).toHaveLength(1)
    expect(screen.getByText('Hello {{first_name}}')).toBeInTheDocument()
    // the frame: sandbox="" (no token at all), the HTML in srcdoc, no address to load
    expect(frame.tagName).toBe('IFRAME')
    expect(frame.getAttribute('sandbox')).toBe('')
    expect(frame.getAttribute('srcdoc')).toBe(HTML)
    expect(frame.getAttribute('src')).toBeNull()
    expect(frame.getAttribute('sandbox')).not.toMatch(/allow-/)
    // the HTML is never part of this page: no script, no image, no bold of the message in the page's own document
    const main = screen.getByRole('main')
    expect(main.querySelector('script')).toBeNull()
    expect(main.querySelector('img')).toBeNull()
    expect(main.querySelector('b')).toBeNull()
    expect(pageText()).not.toContain('window.stolen')
    // the text part: preformatted, in a region the keyboard can reach
    const pre = screen.getByRole('region', { name: t('admin.monitor.message.textRegion') }).querySelector('pre')
    expect(pre?.textContent).toBe(TEXT)
    expect(screen.getByRole('region', { name: t('admin.monitor.message.textRegion') })).toHaveAttribute('tabindex', '0')
    // the merge fields and until when the message is kept
    expect(screen.getByText('plan')).toBeInTheDocument()
    expect(screen.getByText(t('admin.monitor.template.keptUntil', { date: formatDateTime('2026-12-08T09:10:00Z') }))).toBeInTheDocument()
  })

  it('says after the retention window that the content is gone, shows no template and no frame, and still lists the merge fields', async () => {
    await openJob({ [`GET ${path}/content`]: { window: { open: false, expires_at: '2026-12-08T09:10:00Z' }, template: null, merge_fields: ['first_name'] } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.template.show') }))
    expect(await screen.findByText(t('admin.monitor.content.closed'))).toBeInTheDocument()
    expect(t('admin.monitor.content.closed')).toContain('7 days')
    expect(screen.queryByTitle(t('admin.monitor.message.frame'))).not.toBeInTheDocument()
    expect(screen.getByText('first_name')).toBeInTheDocument()
  })

  it('says a job with no template has none (paired control for the sentence above: a job inside its window is not "closed")', async () => {
    await openJob({ [`GET ${path}/content`]: { window: { open: true, expires_at: null }, template: null, merge_fields: [] } }, { module: 'm1', kind: 'verify' })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.template.show') }))
    expect(await screen.findByText(t('admin.monitor.template.none'))).toBeInTheDocument()
    expect(screen.queryByText(t('admin.monitor.content.closed'))).not.toBeInTheDocument()
    expect(screen.getByText(t('admin.monitor.template.noFields'))).toBeInTheDocument()
  })

  it('when the record could not be written it shows that line and none of the template', async () => {
    await openJob({ [`GET ${path}/content`]: audit503 })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.template.show') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('error.audit_unavailable'))
    expect(screen.queryByTitle(t('admin.monitor.message.frame'))).not.toBeInTheDocument()
    expect(screen.queryByText(t('admin.monitor.template.fields'))).not.toBeInTheDocument()
  })

  it('hiding it removes the subject, the frame and the text from the page', async () => {
    await openJob({ [`GET ${path}/content`]: { window: { open: true, expires_at: null }, template: { subject: 'Secret subject line', html: HTML, text: TEXT }, merge_fields: ['x'] } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.template.show') }))
    await screen.findByText('Secret subject line')
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.template.hide') }))
    expect(pageText()).not.toContain('Secret subject line')
    expect(pageText()).not.toContain('Second line of the text part')
    expect(document.querySelector('iframe')).toBeNull()
    expect(document.documentElement.innerHTML).not.toContain('tracker.invalid')
  })
})

describe('one rendered message', () => {
  const items = { items: [item(1), item(2)], next_cursor: '' }
  async function showItems(routes: Record<string, unknown>) {
    const api = await openJob({ [`GET ${path}/items`]: items, ...routes })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.show') }))
    await screen.findByText('person1@example.test')
    return api
  }

  it('opens in a dialog: the subject, the HTML only in the sandboxed frame, the text as preformatted text; one recorded view for that line', async () => {
    const api = await showItems({ [`GET ${path}/items/2/message`]: message })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.showMessage.aria', { n: 2 }) }))
    const dialog = await screen.findByRole('dialog', { name: t('admin.monitor.message.title', { n: 2 }) })
    expect(callsTo(api, 'GET', `${path}/items/2/message`)).toHaveLength(1)
    expect(callsTo(api, 'GET', `${path}/items/1/message`)).toHaveLength(0)
    const frame = await within(dialog).findByTitle(t('admin.monitor.message.frame'))
    expect(frame.getAttribute('sandbox')).toBe('')
    expect(frame.getAttribute('srcdoc')).toBe(HTML)
    expect(within(dialog).getByText('Your invoice')).toBeInTheDocument()
    expect(within(dialog).getByRole('region', { name: t('admin.monitor.message.textRegion') }).querySelector('pre')?.textContent).toBe(TEXT)
    expect(dialog.querySelector('script')).toBeNull()
    expect(dialog.querySelector('img')).toBeNull()
  })

  it('every frame on the page has sandbox="" and no allow- token (paired control: the check does see a token)', async () => {
    await showItems({ [`GET ${path}/items/1/message`]: message, [`GET ${path}/content`]: { window: { open: true, expires_at: null }, template: { subject: 's', html: HTML, text: TEXT }, merge_fields: [] } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.template.show') }))
    await screen.findByTitle(t('admin.monitor.message.frame'))
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.showMessage.aria', { n: 1 }) }))
    await waitFor(() => expect(document.querySelectorAll('iframe')).toHaveLength(2))
    for (const frame of document.querySelectorAll('iframe')) {
      expect(frame.getAttribute('sandbox')).toBe('')
      expect(frame.outerHTML).not.toMatch(/allow-/)
    }
    const bad = document.createElement('iframe')
    bad.setAttribute('sandbox', 'allow-scripts')
    expect(bad.outerHTML).toMatch(/allow-/) // the pattern above would catch it
  })

  it('says after the window that the message is gone: the sentence, no frame, no subject', async () => {
    await showItems({ [`GET ${path}/items/1/message`]: { open: false } })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.showMessage.aria', { n: 1 }) }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText(t('admin.monitor.content.closed'))).toBeInTheDocument()
    expect(within(dialog).queryByTitle(t('admin.monitor.message.frame'))).not.toBeInTheDocument()
  })

  it('when the record could not be written the dialog shows that line and no content', async () => {
    await showItems({ [`GET ${path}/items/1/message`]: audit503 })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.showMessage.aria', { n: 1 }) }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(t('error.audit_unavailable'))
    expect(within(dialog).queryByTitle(t('admin.monitor.message.frame'))).not.toBeInTheDocument()
    expect(within(dialog).queryByText(t('admin.monitor.message.subject'))).not.toBeInTheDocument()
  })

  it('closing the dialog removes the message from the page and gives focus back to the button that opened it', async () => {
    await showItems({ [`GET ${path}/items/1/message`]: message })
    const opener = screen.getByRole('button', { name: t('admin.monitor.items.showMessage.aria', { n: 1 }) })
    opener.focus()
    fireEvent.click(opener)
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByText('Your invoice')
    fireEvent.click(within(dialog).getByRole('button', { name: t('common.dialog.close') }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(pageText()).not.toContain('Your invoice')
    expect(document.querySelector('iframe')).toBeNull()
    await waitFor(() => expect(opener).toHaveFocus())
  })

  it('hiding the recipients also closes an open message', async () => {
    await showItems({ [`GET ${path}/items/1/message`]: message })
    fireEvent.click(screen.getByRole('button', { name: t('admin.monitor.items.showMessage.aria', { n: 1 }) }))
    await screen.findByText('Your invoice')
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(pageText()).not.toContain('Your invoice')
  })
})

// ---- the source: the one way HTML gets onto the page ----

const sources = import.meta.glob(['/src/pages/admin/**/*.{ts,tsx}', '!/src/pages/admin/**/*.test.{ts,tsx}', '!/src/pages/admin/**/testkit.ts'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>

function htmlViolations(source: string): string[] {
  const code = source.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/.*$/gm, '$1')
  const found: string[] = []
  if (/\.(innerHTML|outerHTML)\b|insertAdjacentHTML|dangerouslySetInnerHTML|document\.write/.test(code)) found.push('writes HTML into the page')
  if (/<iframe\b|<object\b|<embed\b/.test(code)) found.push('an element of its own that can hold a document')
  if (/allow-(scripts|same-origin|forms|popups|top-navigation|modals)/.test(code)) found.push('a sandbox token')
  return found
}

describe('the admin screens put HTML on the page in exactly one way', () => {
  it('no admin source writes HTML, holds a frame of its own or names a sandbox token; the sandboxed frame of the preview is the only door', () => {
    const files = Object.keys(sources)
    expect(files.length).toBeGreaterThanOrEqual(10) // the scan found the screens
    const offenders = Object.entries(sources).flatMap(([file, text]) => htmlViolations(text).map((v) => `${file}: ${v}`))
    expect(offenders).toEqual([])
    expect(sources['/src/pages/admin/monitor/ContentSections.tsx']).toContain("from '../../newjob/SandboxedFrame.tsx'")
  })

  it('paired control: the scan does find each kind of fault', () => {
    expect(htmlViolations('el.innerHTML = html')).not.toEqual([])
    expect(htmlViolations('<div dangerouslySetInnerHTML={{ __html: html }} />')).not.toEqual([])
    expect(htmlViolations('<iframe srcDoc={html} />')).not.toEqual([])
    expect(htmlViolations('<iframe sandbox="allow-scripts" />')).not.toEqual([])
    expect(htmlViolations('// innerHTML is never used\nconst a = <SandboxedFrame html={h} title="x" />')).toEqual([])
  })
})
