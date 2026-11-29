// The break-glass bar and the test alert (Phase 8, chunks A4 and B2; Docs/admin-api.md "Alerts and the break-glass watch"). The platform asks module 3 whether its credential reveal is mounted and says so in
// `break_glass` of `GET /v1/admin/me` (and of the health answer): `on`, `off` or `unknown`. While it is on EVERY admin page carries one bar; `unknown` is never shown as `off`; the health screen has the watch
// and the button that sends a test alert through the real path.
//
//   1  THE REAL STACK   module 3 runs with its credential reveal ON in this scope (docker-compose.e2e.yml: the break-glass specs need it), so the platform says `on` (the probe has run), and every admin page
//                       carries the bar, with the sentence and since when; the page with the bar passes axe. (The scope never has the reveal OFF: the off state is the next test's.)
//   2  THE OTHER STATES `GET /v1/admin/me` and the health answer are answered by the stack and rewritten on their way to the page (Playwright's route fulfilment: the real answer with only `break_glass` replaced):
//                       `off` and `unknown` show no bar, `unknown` is its own mark on the health screen and never the word for off, and `on` shows the bar again (the control of the two before it)
//   3  THE TEST ALERT   the button of the health screen sends one: the sentence says how it was handed on, a reason of two letters is refused inline and sends nothing, and the audit log has an `alert.test` row under
//                       the acting administrator with the reason (or the fixed text when there is none) and no address or secret
//
// NOT CHECKED: that the alert ARRIVES (this scope has no alert address: delivery is the log of the platform's own container, and a receiver is the owner's smoke test), and the bar for a state module 3 is really in
// while it is OFF (no stage here restarts module 3 without the reveal).
import { expect, test, type Page, type Route } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { adminToken } from './support/admin.ts'
import { openAdminArea, openPage, track } from './support/admin-users-ui.ts'
import { auditMark, expectAudit } from './support/audit.ts'
import { expectNoA11yViolations } from './support/axe.ts'
import { h1 } from './support/flows-ui.ts'
import { shot } from './support/shots.ts'

const RUN = Date.now().toString(36)
const bearer = (token: string): Record<string, string> => ({ Authorization: `Bearer ${token}` })

interface Watch {
  state: 'on' | 'off' | 'unknown'
  since: string | null
  last_probe?: string | null
}

/** The page's `GET /v1/admin/me` and health answers, the stack's own with `break_glass` replaced by what `watch()` says now. */
async function rewriteWatch(page: Page, watch: () => Watch): Promise<void> {
  const replace = async (route: Route, withProbe: boolean) => {
    const res = await route.fetch()
    const body = (await res.json()) as Record<string, unknown>
    const w = watch()
    await route.fulfill({ response: res, json: { ...body, break_glass: withProbe ? { ...w, last_probe: w.last_probe ?? (w.state === 'unknown' ? null : '2026-12-01T10:00:00Z') } : { state: w.state, since: w.since } } })
  }
  await page.route('**/v1/admin/me', (route) => replace(route, false))
  await page.route('**/v1/admin/modules/health', (route) => replace(route, true))
}

const banner = (page: Page) => page.getByTestId('breakglass-banner')

test.describe('the break-glass bar', () => {
  test('the real stack: module 3 is running with its credential reveal on, so the platform says on and every admin page carries the bar', async ({ browser, request }) => {
    test.setTimeout(300_000)
    // the platform's own watch (the probe runs at its start and every minute: it has answered long before the specs, but it is waited for rather than assumed)
    const token = await adminToken(request, 'b')
    const me = async () => ((await (await request.get('/v1/admin/me', { headers: bearer(token) })).json()) as { break_glass?: Watch }).break_glass
    await expect.poll(async () => (await me())?.state, { timeout: 150_000, intervals: [2_000] }).toBe('on')
    const watch = await me()
    expect(typeof watch?.since, 'it says since when').toBe('string')
    const health = (await (await request.get('/v1/admin/modules/health', { headers: bearer(token) })).json()) as { break_glass?: Watch }
    expect(health.break_glass?.state, 'the health answer says the same').toBe('on')
    expect(typeof health.break_glass?.last_probe, 'and when the platform last looked').toBe('string')

    const w = await openPage(browser)
    try {
      const p = w.page
      await openAdminArea(p, 'a', '/admin/users')
      const pages: Array<[string, string]> = [
        ['/admin/users', t('admin.users.title')],
        ['/admin/audit', t('admin.audit.title')],
        ['/admin/admins', t('admin.admins.title')],
        ['/admin/costs', t('admin.costs.title')],
        ['/admin/modules', t('admin.modules.title')],
      ]
      for (const [path, heading] of pages) {
        await p.goto(path)
        await expect(h1(p, heading), `the page ${path} is open`).toBeVisible()
        await expect(banner(p), `the bar is on ${path}`).toBeVisible()
        await expect(banner(p)).toContainText(t('admin.banner.breakglass.title'))
        await expect(banner(p)).toContainText(t('admin.banner.breakglass.body'))
        await expect(banner(p)).toContainText('It has been on since')
        await expect(p.getByTestId('breakglass-banner'), 'one bar, not one per section').toHaveCount(1)
      }
      // the bar is in a polite live region that is always in the page
      await expect(p.getByTestId('breakglass-banner-region')).toHaveAttribute('aria-live', 'polite')
      await p.goto('/admin/admins')
      await expect(h1(p, t('admin.admins.title'))).toBeVisible()
      await expect(banner(p)).toBeVisible()
      await expectNoA11yViolations(p)
      await shot(p, 'admin-breakglass-banner')
    } finally {
      await w.context.close().catch(() => undefined)
    }
  })

  test('off and unknown show no bar; unknown is its own mark on the health screen and never the word for off; on shows the bar again', async ({ browser }) => {
    test.setTimeout(300_000)
    let watch: Watch = { state: 'off', since: '2026-12-01T09:00:00Z' }
    const w = await openPage(browser)
    try {
      const p = w.page
      await openAdminArea(p, 'a', '/admin/admins')
      await rewriteWatch(p, () => watch)
      const reveal = p.getByTestId('admin-breakglass-watch')

      // off: no bar on a page, the calm word on the health screen
      await p.goto('/admin/admins')
      await expect(h1(p, t('admin.admins.title'))).toBeVisible()
      await expect(p.getByTestId('breakglass-banner-region')).toBeAttached()
      await expect(banner(p), 'off shows no bar').toHaveCount(0)
      await p.goto('/admin/modules')
      await expect(reveal).toBeVisible()
      await expect(reveal.getByText(t('admin.modules.alerts.breakglass.off'), { exact: true })).toBeVisible()
      await expect(reveal.getByText(t('admin.modules.alerts.breakglass.on'), { exact: true })).toHaveCount(0)

      // unknown: no bar either, and the health screen says it is not known: never the word for off
      watch = { state: 'unknown', since: null, last_probe: null }
      await p.goto('/admin/admins')
      await expect(h1(p, t('admin.admins.title'))).toBeVisible()
      await expect(banner(p), 'unknown shows no bar').toHaveCount(0)
      await p.goto('/admin/modules')
      await expect(reveal.getByText(t('admin.modules.alerts.breakglass.unknown'), { exact: true })).toBeVisible()
      await expect(reveal.getByText(t('admin.modules.alerts.breakglass.unknownNote'), { exact: true })).toBeVisible()
      await expect(reveal.getByText(t('admin.modules.alerts.breakglass.off'), { exact: true }), 'unknown is never written as off').toHaveCount(0)
      await expect(reveal.getByText(t('admin.modules.alerts.breakglass.offNote'), { exact: true })).toHaveCount(0)

      // on again: the bar (the control of the two states above: the same page, the same rewrite, one word different)
      watch = { state: 'on', since: '2026-12-01T09:30:00Z' }
      await p.goto('/admin/admins')
      await expect(h1(p, t('admin.admins.title'))).toBeVisible()
      await expect(banner(p), 'on shows the bar').toBeVisible()
      await p.goto('/admin/modules')
      await expect(reveal.getByText(t('admin.modules.alerts.breakglass.on'), { exact: true })).toBeVisible()
    } finally {
      await w.context.close().catch(() => undefined)
    }
  })
})

test.describe('the test alert', () => {
  test('the button sends one: a reason that is too short is refused and sends nothing, the sentence says how it was handed on, and the audit log has the row under the acting administrator', async ({ browser, request }) => {
    test.setTimeout(300_000)
    const w = await openPage(browser)
    try {
      const p = w.page
      const net = track(p)
      await openAdminArea(p, 'a', '/admin/modules')
      await expect(h1(p, t('admin.modules.title'))).toBeVisible()
      const panel = p.getByRole('heading', { level: 3, name: t('admin.modules.alerts.title'), exact: true }).locator('xpath=ancestor::section[1]')
      await expect(panel).toBeVisible()
      const button = panel.getByRole('button', { name: t('admin.modules.alerts.test.button'), exact: true })
      const reasonBox = panel.getByLabel(t('admin.modules.alerts.test.reason.label'), { exact: false })

      // a reason of two letters: refused inline, nothing is sent
      await reasonBox.fill('ab')
      await button.click()
      await expect(panel.getByText(t('admin.modules.alerts.test.reason.invalid'), { exact: true })).toBeVisible()
      expect(net.requests('POST', /\/v1\/admin\/alerts\/test$/), 'a refused reason sent nothing').toBe(0)

      // one with a reason: the platform is asked once, says how it was handed on, and writes its row first
      const mark = await auditMark(request)
      const text = `e2e alert ${RUN}`
      await reasonBox.fill(text)
      await button.click()
      const handed = panel.getByText(t('admin.modules.alerts.test.webhook'), { exact: true }).or(panel.getByText(t('admin.modules.alerts.test.logOnly'), { exact: true }))
      await expect(handed, 'the sentence says how the alert was handed on').toBeVisible()
      expect(net.requests('POST', /\/v1\/admin\/alerts\/test$/), 'one request').toBe(1)
      await expect(panel.getByText(t('admin.modules.alerts.test.notQueued'), { exact: true })).toHaveCount(0)

      const rows = await expectAudit(request, { action: 'alert.test', admin: 'a', reasonContains: text, after: mark })
      expect(rows, 'one row for one alert').toHaveLength(1)
      const details = rows[0]!.details
      expect(Object.keys(details).sort(), 'the details are the key and the delivery, nothing else').toEqual(['delivery', 'key'])
      expect(['webhook', 'log_only'].includes(String(details['delivery'])), 'the delivery is one of the two words').toBe(true)
      expect(String(details['key']).startsWith('test:'), 'the alert has a fresh key of its own kind').toBe(true)
      expect(rows[0]!.target_type).toBe('alert')
      expect(/@|secret|password/i.test(JSON.stringify(rows[0])), 'the row holds no address and no secret').toBe(false)

      // with no reason at all it is the fixed text
      const mark2 = await auditMark(request)
      await reasonBox.fill('')
      await button.click()
      await expect(handed).toBeVisible()
      const plain = await expectAudit(request, { action: 'alert.test', admin: 'a', after: mark2 })
      expect(plain, 'a second row for the second alert').toHaveLength(1)
      expect(plain[0]!.reason, 'the platform\'s own fixed text when no reason was given').toBe('alert test')
      expect(String(plain[0]!.details['key']) !== String(details['key']), 'a fresh key every time (the dedupe never swallows a test)').toBe(true)
    } finally {
      await w.context.close().catch(() => undefined)
    }
  })
})
