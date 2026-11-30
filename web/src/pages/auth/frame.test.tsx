// The sign-in screens as split screens (the reskin): the graphite brand panel (the wordmark, the tagline of the sign-in page only, "By invitation.") beside the form on the ground, stacked on a
// phone, with NOTHING on the panel that a keyboard can reach (its focus ring is 2.94:1 on the graphite in the light theme). The tab order the browser suite walks (the skip link, the theme
// button, the form) and the one h1 are asserted again here. An address the app has no page for, seen signed out, is a quiet column with no panel. Every property has a paired control.
import { render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { session } from '../../auth/session.ts'
import { BRAND_NAME, TAGLINE_ACCESS, TAGLINE_AFTER, TAGLINE_BEFORE, TAGLINE_EMPHASIS } from '../../brand/name.ts'
import { t } from '../../copy/index.ts'
import { fakeClient, fakeLinkTokens, renderApp, resetForTest, signInForTest } from '../../test/helpers.tsx'
import { MfaVerifyScreen } from './MfaVerifyScreen.tsx'

beforeEach(() => {
  resetForTest()
})
afterEach(() => {
  resetForTest()
})

/** Everything a keyboard can reach. */
const REACHABLE = 'a[href], button, input, select, textarea, summary, [tabindex]'
const panelOf = (kind: 'screen' | 'inline') => document.querySelector(`[data-auth-panel="${kind}"]`) as HTMLElement | null

describe('the sign-in page', () => {
  it('is a split screen: the graphite panel first, then the form on the ground, side by side on a wide screen and stacked on a phone', () => {
    renderApp('/sign-in')
    const panel = panelOf('screen') as HTMLElement
    expect(panel).not.toBeNull()
    expect(panel.className).toContain('bg-panel')
    const split = panel.parentElement as HTMLElement
    expect(split.className).toContain('flex-col') // a phone: the panel on top
    expect(split.className).toContain('md:flex-row') // a wide screen: side by side
    expect(panel.className).toContain('md:w-5/12')
    const main = screen.getByRole('main')
    expect(panel.compareDocumentPosition(main) & Node.DOCUMENT_POSITION_FOLLOWING, 'the panel comes before the form').toBeTruthy()
    expect(panel.contains(main), 'the form is not on the panel').toBe(false)
    expect(main.id).toBe('main')
    // paired control: the form is on the ground, not on a graphite or white card of its own
    expect(main.className).not.toContain('bg-panel')
  })

  it('has the wordmark once, the tagline with its one word in the italic serif and the light champagne, and "By invitation." under it', () => {
    renderApp('/sign-in')
    const panel = panelOf('screen') as HTMLElement
    expect(screen.getAllByText(BRAND_NAME)).toHaveLength(1)
    expect(within(panel).getByText(BRAND_NAME)).toBeInTheDocument()
    expect(panel.textContent).toBe(`${BRAND_NAME}${TAGLINE_BEFORE}${TAGLINE_EMPHASIS}${TAGLINE_AFTER}${TAGLINE_ACCESS}`)
    const emphasis = panel.querySelector('em') as HTMLElement
    expect(emphasis.textContent).toBe(TAGLINE_EMPHASIS)
    expect(emphasis.className).toContain('italic')
    expect(emphasis.className).toContain('text-accent-light')
    expect(emphasis.parentElement?.className).toContain('font-serif')
    const access = within(panel).getByText(TAGLINE_ACCESS)
    expect(access.className).toContain('text-panel-stone')
    // the mark is drawn on the panel's own colour and is hidden from assistive technology
    expect(panel.querySelector('svg')?.getAttribute('aria-hidden')).toBe('true')
    expect(panel.querySelector('svg')?.getAttribute('style')).toContain('--c-panel')
  })

  it('has nothing on the panel a keyboard can reach, and exactly one h1, in the form\'s part (paired control: the form side has controls)', () => {
    renderApp('/sign-in')
    const panel = panelOf('screen') as HTMLElement
    expect(panel.querySelectorAll(REACHABLE)).toHaveLength(0)
    expect(panel.querySelectorAll('h1, h2, h3')).toHaveLength(0)
    expect(document.querySelectorAll('h1')).toHaveLength(1)
    expect(within(screen.getByRole('main')).getByRole('heading', { level: 1, name: t('auth.signIn.title') })).toHaveClass('font-serif')
    expect(within(screen.getByRole('main')).getAllByRole('textbox').length + within(screen.getByRole('main')).getAllByLabelText(t('auth.field.password')).length).toBeGreaterThan(1)
  })

  it('keeps the order the browser suite walks: the skip link, the theme button, the address, the password, Sign in, Forgot your password', () => {
    renderApp('/sign-in')
    const stops = [...document.querySelectorAll<HTMLElement>(REACHABLE)].filter((e) => e.getAttribute('tabindex') !== '-1')
    expect(stops.map((e) => e.tagName.toLowerCase())).toEqual(['a', 'button', 'input', 'input', 'button', 'a'])
    expect(stops.map((e) => e.getAttribute('aria-label') ?? e.textContent)).toEqual([
      t('common.skipToContent'),
      t('common.theme.toDark'),
      '',
      '',
      t('auth.signIn.submit'),
      t('auth.signIn.forgot'),
    ])
    expect((stops[2] as HTMLInputElement).type).toBe('email')
    expect((stops[3] as HTMLInputElement).type).toBe('password')
  })

  it('has the fields, the pill button and the links the specs find by name, and the label of each field', () => {
    renderApp('/sign-in')
    expect(screen.getByLabelText(t('auth.field.email'), { exact: false })).toHaveAttribute('type', 'email')
    expect(screen.getByLabelText(t('auth.field.password'), { exact: false })).toHaveAttribute('type', 'password')
    const submit = screen.getByRole('button', { name: t('auth.signIn.submit') })
    expect(submit.className).toContain('rounded-pill')
    expect(submit).toHaveAttribute('type', 'submit')
    expect(screen.getByRole('link', { name: t('auth.signIn.forgot') })).toHaveAttribute('href', '/forgot-password')
    // there is no way to sign up: accounts are made by invitation
    expect(screen.getByText(t('auth.signIn.noAccount'))).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /sign up|create an account|register/i })).not.toBeInTheDocument()
  })
})

describe('the other sign-in pages', () => {
  it('forgot password has the panel with the seal and "By invitation." and no tagline (paired control: the sign-in page has it)', () => {
    renderApp('/forgot-password')
    const panel = panelOf('screen') as HTMLElement
    expect(panel).not.toBeNull()
    expect(panel.textContent).toBe(`${BRAND_NAME}${TAGLINE_ACCESS}`)
    expect(panel.querySelector('em')).toBeNull()
    expect(panel.querySelector('svg')).not.toBeNull()
    expect(panel.querySelectorAll(REACHABLE)).toHaveLength(0)
    expect(screen.getByRole('heading', { level: 1, name: t('auth.forgot.title') })).toBeInTheDocument()
    expect(document.body.textContent).not.toContain(`${TAGLINE_BEFORE}${TAGLINE_EMPHASIS}`)
  })

  it('the invitation page and the reset page are split screens too, with no tagline', () => {
    for (const [path, kind, title] of [
      ['/accept-invite', 'invite', 'auth.invite.title'],
      ['/reset-password', 'recovery', 'auth.reset.title'],
    ] as const) {
      resetForTest()
      session.configure(fakeClient())
      session.adopt(fakeLinkTokens(), kind)
      const { unmount } = renderApp(path)
      expect(screen.getByRole('heading', { level: 1, name: t(title) })).toBeInTheDocument()
      const panel = panelOf('screen') as HTMLElement
      expect(panel, path).not.toBeNull()
      expect(panel.textContent).toBe(`${BRAND_NAME}${TAGLINE_ACCESS}`)
      expect(panel.querySelectorAll(REACHABLE)).toHaveLength(0)
      expect(screen.getByLabelText(new RegExp(`^${t('auth.password.new')}`))).toBeInTheDocument()
      expect(screen.getByLabelText(new RegExp(`^${t('auth.password.confirm')}`))).toBeInTheDocument()
      unmount()
    }
  })
})

describe('an address the app has no page for', () => {
  it('signed out, it is a quiet column: the wordmark and the theme button above one centred card, and no brand panel', () => {
    renderApp('/no/such/page')
    expect(panelOf('screen')).toBeNull()
    expect(screen.getAllByText(BRAND_NAME)).toHaveLength(1)
    expect(screen.getByRole('button', { name: t('common.theme.toDark') })).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
  })

  it('signed in, it is the app\'s own frame, and no panel either', async () => {
    await signInForTest()
    renderApp('/no/such/page')
    expect(screen.getByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(panelOf('screen')).toBeNull()
    expect(panelOf('inline')).toBeNull()
  })
})

describe('the second step inside the app\'s page', () => {
  it('has the small panel (the seal and "By invitation.") beside the form, with nothing on it to reach, and the form\'s h1 outside it', async () => {
    await signInForTest()
    render(<MfaVerifyScreen reason="admin" factorId="platform-factor" />)
    const panel = panelOf('inline') as HTMLElement
    expect(panel).not.toBeNull()
    expect(panel.className).toContain('bg-panel')
    expect(panel.textContent).toBe(TAGLINE_ACCESS)
    expect(panel.querySelector('svg')?.getAttribute('aria-hidden')).toBe('true')
    expect(panel.querySelectorAll(REACHABLE)).toHaveLength(0)
    const h1 = screen.getByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })
    expect(panel.contains(h1)).toBe(false)
    expect(panel.parentElement?.className).toContain('flex-col') // stacked on a phone
    expect(panel.parentElement?.className).toContain('md:flex-row')
    // the one field, its label, and the button, as the specs find them
    expect(screen.getByLabelText(t('auth.mfa.code.label'), { exact: false })).toHaveAttribute('autocomplete', 'one-time-code')
    expect(screen.getAllByRole('textbox')).toHaveLength(1)
    expect(screen.getByRole('button', { name: t('auth.mfa.verify.submit') })).toBeInTheDocument()
  })
})
