// A11, "keyboard reachable, labelled inputs, contrast (automated)", for the admin screens of the users, the unit costs and the second step (Phase 7, chunk C13; the existing a11y.spec.ts is the model, and its helpers
// are the ones used here): administrator `a` at aal2 in ONE browser window for the whole file, and the administrator who never has a factor (`nomfa`) for the enrol screen, which is the one screen of the three that
// only a person without a registered authenticator can see (since Phase 8 at its first step: the one-time enrolment code).
//
//   1 and 2  axe (WCAG 2 A and AA, contrast included: ANY violation fails, which is stricter than "no serious or critical one") on the users list, a user's page, the invite dialog open, the unit costs (and its edit
//            panel open) and the enrol screen, in the LIGHT theme and then in the DARK one (switched by the theme button of the page); every visible input, select and text area has an accessible name; the
//            controls the screens promise are found BY ROLE AND NAME (the search box, the module selects, the amount and reason fields, the cost field); one picture of each screen in each theme
//            (`admin-<theme>-<screen>`, the way a11y.spec.ts names its own). A screen that fails does not stop the tour: every failure is reported at the end, by screen, rule and node count.
//   3        the keyboard alone on the users list: Tab reaches the invite button (Enter opens the dialog, focus is inside it, Escape gives it back), the search box (typing narrows the list), and the link of a row
//            (Enter opens the user), each with a visible focus ring; on the user's page Tab reaches the button of each of the five forms
//   4        the enrol screen by keyboard: the code field and its button are reached, in that order
// The screen of the admin console is not read for the user app's deny-list of internal words (decision 18: the operator's vocabulary is allowed there). The enrol screen shows a TOTP secret: its pictures have the key and
// the QR picture masked (support/admin-users-ui.ts, shotMasked).
import { expect, test, type Locator, type Page } from '@playwright/test'
import { t } from '../src/copy/index.ts'
import { signInAs } from './support/admin.ts'
import {
  adminNav,
  attachPageOnFailure,
  chooseTheme,
  openAdminArea,
  openPage,
  secondStepShown,
  shotMasked,
  themeOf,
  type OpenPage,
} from './support/admin-users-ui.ts'
import { expectNoA11yViolations } from './support/axe.ts'
import { expectEveryControlNamed, focusStop, hasVisibleRing } from './support/cross-a11y.ts'
import { tabTo } from './support/cross-ui.ts'
import { h1 } from './support/flows-ui.ts'
import { shot } from './support/shots.ts'
import { user } from './support/users.ts'

type Theme = 'light' | 'dark'

let win: OpenPage | undefined
let page: Page

const rows = () => page.getByTestId(/^admin-user-row-/)
const searchBox = () => page.getByRole('searchbox', { name: t('admin.users.search.label'), exact: true })

/** One screen: settled, in the theme, a picture, axe, and the names of its controls. A failure is recorded and the tour goes on. */
async function audit(target: Page, failures: string[], theme: Theme, screen: string, picture: (name: string) => Promise<unknown> = (name) => shot(target, name)): Promise<void> {
  const name = `admin-${theme}-${screen}`
  await test.step(name, async () => {
    try {
      await expect(target.getByRole('status').filter({ hasText: t('common.loading') })).toHaveCount(0)
      expect(await themeOf(target), `the page is in the ${theme} theme`).toBe(theme)
      await picture(name)
      await expectNoA11yViolations(target)
      await expectEveryControlNamed(target)
    } catch (e) {
      failures.push(`${name}: ${e instanceof Error ? e.message : 'failed'}`)
    }
  })
}

/** The checks of a screen without a picture (the same screen in another state, or the one a picture was taken of already). */
async function auditState(target: Page, failures: string[], label: string): Promise<void> {
  await test.step(label, async () => {
    try {
      await expect(target.getByRole('status').filter({ hasText: t('common.loading') })).toHaveCount(0)
      await expectNoA11yViolations(target)
      await expectEveryControlNamed(target)
    } catch (e) {
      failures.push(`${label}: ${e instanceof Error ? e.message : 'failed'}`)
    }
  })
}

/** A claim about the page that does not stop the tour when it fails. */
async function claim(failures: string[], label: string, check: () => Promise<void>): Promise<void> {
  try {
    await check()
  } catch (e) {
    failures.push(`${label}: ${e instanceof Error ? e.message : 'failed'}`)
  }
}

async function openList(): Promise<void> {
  await adminNav(page).getByRole('link', { name: t('admin.nav.users'), exact: true }).click()
  await expect(h1(page, t('admin.users.title'))).toBeVisible()
  await expect(rows().first()).toBeVisible()
  await expect(page.getByRole('region', { name: t('admin.users.list.caption') })).toBeVisible()
}

/** The tour of the admin window's screens in one theme. */
async function tourAdmin(theme: Theme): Promise<string[]> {
  const failures: string[] = []
  await chooseTheme(page, theme)
  const s = user('s')

  await openList()
  await audit(page, failures, theme, 'users-list')
  await claim(failures, 'users list: the search box is found by its name', async () => {
    await expect(searchBox()).toHaveCount(1)
    await expect(page.getByRole('button', { name: t('admin.users.invite.button'), exact: true })).toHaveCount(1)
    await expect(page.getByRole('checkbox', { name: t('admin.users.sync.only'), exact: true })).toHaveCount(1)
  })

  await test.step(`${theme}: a user's page`, async () => {
    await searchBox().fill(s.email)
    const row = page.getByTestId(`admin-user-row-${s.id}`)
    await expect(row).toBeVisible()
    await row.getByRole('link', { name: s.email, exact: true }).click()
    await expect(h1(page, t('admin.users.detail.heading', { email: s.email }))).toBeVisible()
    await expect(page.getByTestId('admin-balance-row-m1')).toBeVisible()
  })
  await audit(page, failures, theme, 'user-detail')
  await claim(failures, 'user page: every control of the forms is found by role and name', async () => {
    await expect(page.getByRole('combobox', { name: t('admin.users.credits.module'), exact: true })).toHaveCount(2)
    await expect(page.getByRole('combobox', { name: t('admin.users.ledger.filter'), exact: true })).toHaveCount(1)
    await expect(page.getByRole('textbox', { name: t('admin.users.credits.amount'), exact: true })).toHaveCount(2)
    await expect(page.getByRole('textbox', { name: t('admin.users.reason.label'), exact: true }), 'a reason field in each of the five forms').toHaveCount(5)
    await expect(page.getByLabel(t('admin.users.m3.untilLabel'))).toHaveCount(1)
    for (const title of [t('admin.users.grant.title'), t('admin.users.adjust.title'), t('admin.users.m3.enableTitle'), t('admin.users.m3.disableTitle'), t('admin.users.disable.title')]) {
      await expect(page.getByRole('form', { name: title, exact: true }), 'a form is named by its heading').toHaveCount(1)
    }
  })

  await test.step(`${theme}: the invite dialog`, async () => {
    await openList()
    await searchBox().fill('')
    await page.getByRole('button', { name: t('admin.users.invite.button'), exact: true }).click()
    await expect(page.getByRole('dialog', { name: t('admin.users.invite.title'), exact: true })).toBeVisible()
  })
  await audit(page, failures, theme, 'invite')
  await claim(failures, 'invite dialog: the fields are found by role and name', async () => {
    const dialog = page.getByRole('dialog', { name: t('admin.users.invite.title'), exact: true })
    await expect(dialog.getByRole('textbox', { name: t('admin.users.invite.email'), exact: true })).toHaveCount(1)
    await expect(dialog.getByRole('textbox', { name: t('admin.users.reason.label'), exact: true })).toHaveCount(1)
    await expect(dialog.getByRole('button', { name: t('admin.users.invite.submit'), exact: true })).toHaveCount(1)
  })
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog', { name: t('admin.users.invite.title'), exact: true })).toBeHidden()

  await test.step(`${theme}: the unit costs`, async () => {
    await adminNav(page).getByRole('link', { name: t('admin.nav.costs'), exact: true }).click()
    await expect(h1(page, t('admin.costs.title'))).toBeVisible()
    await expect(page.getByTestId(/^admin-unit-row-/)).toHaveCount(5)
  })
  await audit(page, failures, theme, 'costs')
  await test.step(`${theme}: the edit form of a unit open`, async () => {
    await page.getByRole('button', { name: t('admin.costs.editFor', { unit: 'm2_accepted' }), exact: true }).click()
    const panel = page.getByRole('group', { name: t('admin.costs.edit.title', { unit: 'm2_accepted' }), exact: true })
    await expect(panel).toBeVisible()
    await claim(failures, 'costs edit form: the fields are found by role and name', async () => {
      await expect(panel.getByRole('textbox', { name: t('admin.costs.edit.cost'), exact: true })).toHaveCount(1)
      await expect(panel.getByRole('textbox', { name: t('admin.users.reason.label'), exact: true })).toHaveCount(1)
    })
    await auditState(page, failures, `${theme}: the edit form of a unit`)
    await panel.getByRole('button', { name: t('admin.costs.edit.cancel'), exact: true }).click()
    await expect(panel).toHaveCount(0)
  })
  return failures
}

/** The enrol screen of the administrator who never has a factor, in one theme (a window of its own: the admin window is at aal2). */
async function tourEnrol(browser: Parameters<typeof openPage>[0], theme: Theme): Promise<string[]> {
  const failures: string[] = []
  const own = await openPage(browser)
  try {
    const p = own.page
    await signInAs(p, 'nomfa')
    await chooseTheme(p, theme)
    await p.goto('/admin/users')
    expect(await secondStepShown(p), 'an administrator the platform has no registered authenticator for is shown the enrol screen').toBe('enrol')
    // Phase 8: the screen starts at the one-time enrolment code (the picture and the key come after a code is accepted: the administrator who never enrols has no code, so this is the step it always shows;
    // the second step is audited in admin-enrolment.spec.ts, on the administrator that enrols through the screen)
    await expect(p.getByRole('textbox', { name: t('auth.mfa.enroll.code.label'), exact: true })).toBeVisible()
    await audit(p, failures, theme, 'mfa-enrol', (name) => shotMasked(p, name, []))
    await claim(failures, 'enrol screen: the enrolment code field and its button are found by their names', async () => {
      await expect(p.getByRole('textbox', { name: t('auth.mfa.enroll.code.label'), exact: true })).toHaveCount(1)
      await expect(p.getByRole('button', { name: t('auth.mfa.enroll.code.submit'), exact: true })).toHaveCount(1)
    })
  } finally {
    await own.context.close().catch(() => undefined)
  }
  return failures
}

test.describe.serial('accessibility of the admin screens of the users, the unit costs and the second step', () => {
  test.beforeAll(async ({ browser }) => {
    test.setTimeout(180_000)
    win = await openPage(browser)
    page = win.page
    await openAdminArea(page, 'a')
    await expect(h1(page, t('admin.users.title'))).toBeVisible()
  })

  test.afterEach(async ({}, testInfo) => {
    await attachPageOnFailure(win?.page, testInfo, 'the page of the administrator at the failure')
  })

  test.afterAll(async () => {
    await win?.context.close().catch(() => undefined)
  })

  test('light theme: no axe violation on the users list, a user\'s page, the invite dialog, the unit costs and the enrol screen, and every control has a name', async ({ browser }) => {
    test.setTimeout(300_000)
    const failures = [...(await tourAdmin('light')), ...(await tourEnrol(browser, 'light'))]
    expect(failures.length, `${failures.length} screen(s) of the light theme fail:\n${failures.join('\n')}`).toBe(0)
  })

  test('dark theme (switched by the theme button): the same screens, no axe violation, and every control has a name', async ({ browser }) => {
    test.setTimeout(300_000)
    const failures = [...(await tourAdmin('dark')), ...(await tourEnrol(browser, 'dark'))]
    expect(failures.length, `${failures.length} screen(s) of the dark theme fail:\n${failures.join('\n')}`).toBe(0)
  })

  test('the keyboard alone on the users list: the invite button opens its dialog and gets the focus back, the search box narrows the list, the link of a row opens the user, each with a visible ring', async () => {
    test.setTimeout(180_000)
    const s = user('s')
    await page.goto('/admin/users')
    await expect(h1(page, t('admin.users.title'))).toBeVisible()
    await expect(rows().first()).toBeVisible()
    await expect(page.getByRole('status').filter({ hasText: t('common.loading') })).toHaveCount(0)

    const invite = page.getByRole('button', { name: t('admin.users.invite.button'), exact: true })
    const noRing: string[] = []
    const ringOf = async (what: string): Promise<void> => {
      if (!hasVisibleRing(await focusStop(page))) noRing.push(what)
    }

    await test.step('Tab reaches the invite button; Enter opens the dialog with the focus inside; Escape closes it and the focus is back on the button', async () => {
      const presses = await tabTo(page, invite, 60)
      expect(presses, 'the invite button is reached by the Tab key').toBeGreaterThan(0)
      await ringOf('the invite button')
      await page.keyboard.press('Enter')
      const dialog = page.getByRole('dialog', { name: t('admin.users.invite.title'), exact: true })
      await expect(dialog).toBeVisible()
      await expect(dialog.locator(':focus'), 'the focus is inside the dialog').toHaveCount(1)
      await page.keyboard.press('Escape')
      await expect(dialog).toBeHidden()
      await expect(invite, 'the focus is back where it was').toBeFocused()
    })

    await test.step('Tab reaches the search box; typing narrows the list', async () => {
      await tabTo(page, searchBox(), 10)
      await ringOf('the search box')
      await page.keyboard.type(s.email.slice(0, s.email.indexOf('@') + 1))
      await expect(page.getByTestId(`admin-user-row-${s.id}`)).toBeVisible()
      await expect(rows().filter({ hasNotText: new RegExp(s.email.slice(0, s.email.indexOf('@') + 1), 'i') })).toHaveCount(0)
    })

    await test.step('Tab reaches the link of the row; Enter opens the user', async () => {
      const link = page.getByTestId(`admin-user-row-${s.id}`).getByRole('link', { name: s.email, exact: true })
      await tabTo(page, link, 10)
      await ringOf('the link of a row')
      await page.keyboard.press('Enter')
      await expect(h1(page, t('admin.users.detail.heading', { email: s.email }))).toBeVisible()
    })

    await test.step('on the user\'s page, Tab reaches the button of every form', async () => {
      await expect(page.getByTestId('admin-balance-row-m1')).toBeVisible()
      const buttons: Array<[string, Locator]> = [
        ['disable user', page.getByRole('form', { name: t('admin.users.disable.title'), exact: true }).getByRole('button', { name: t('admin.users.disable.submit'), exact: true })],
        ['grant credits', page.getByRole('form', { name: t('admin.users.grant.title'), exact: true }).getByRole('button', { name: t('admin.users.grant.submit'), exact: true })],
        ['remove credits', page.getByRole('form', { name: t('admin.users.adjust.title'), exact: true }).getByRole('button', { name: t('admin.users.adjust.submit'), exact: true })],
        ['enable module 3', page.getByRole('form', { name: t('admin.users.m3.enableTitle'), exact: true }).getByRole('button', { name: t('admin.users.m3.enableSubmit'), exact: true })],
        ['disable module 3', page.getByRole('form', { name: t('admin.users.m3.disableTitle'), exact: true }).getByRole('button', { name: t('admin.users.m3.disableSubmit'), exact: true })],
      ]
      for (const [what, button] of buttons) {
        await tabTo(page, button, 120)
        await ringOf(`the ${what} button`)
      }
    })

    expect(noRing.length, `these controls have no visible focus ring: ${noRing.join('; ')}`).toBe(0)
  })

  test('the enrol screen by keyboard: the code field is reached, then its button, each with a visible ring', async ({ browser }) => {
    test.setTimeout(120_000)
    const own = await openPage(browser)
    try {
      const p = own.page
      await signInAs(p, 'nomfa')
      await p.goto('/admin/users')
      expect(await secondStepShown(p)).toBe('enrol')
      const code = p.getByRole('textbox', { name: t('auth.mfa.enroll.code.label'), exact: true })
      const submit = p.getByRole('button', { name: t('auth.mfa.enroll.code.submit'), exact: true })
      await expect(code).toBeVisible()
      const first = await tabTo(p, code, 60)
      expect(first, 'the code field is reached by the Tab key').toBeGreaterThan(0)
      expect(hasVisibleRing(await focusStop(p)), 'the code field has a visible focus ring').toBe(true)
      await tabTo(p, submit, 5)
      expect(hasVisibleRing(await focusStop(p)), 'the button has a visible focus ring').toBe(true)
    } finally {
      await own.context.close().catch(() => undefined)
    }
  })
})
