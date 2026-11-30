// The shell of the reskin: the left rail (the brand, the navigation, the account) as ONE banner landmark, the page in a centred column, the theme control and its three-way switch for the settings.
// What the browser suite relies on is asserted by role and name (the navigation, the sign out button, "Signed in as ...", the theme button, the skip link); what the design fixes is asserted in
// the markup (a 232 px rail, Settings at the bottom, the active item a white pill). Every property has a paired control.
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BRAND_NAME } from '../brand/name.ts'
import { mockApi, renderApp, resetForTest, signInForTest } from '../test/helpers.tsx'
import { resetAdminState } from '../auth/useAdmin.ts'
import { localPart } from './Account.tsx'
import { ThemeSwitch } from './ThemeSwitch.tsx'
import { ThemeToggle } from './ThemeToggle.tsx'
import { applyTheme, chooseTheme, clearTheme, currentTheme, storedTheme, themeChoice } from './theme.ts'

beforeEach(() => {
  resetForTest()
  resetAdminState()
  localStorage.clear()
  applyTheme(null)
})
afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
  applyTheme(null)
  resetAdminState()
  resetForTest()
})

describe('the rail', () => {
  it('is the one banner landmark and holds the brand, the navigation and the account (who is signed in, sign out)', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'ann.lee@example.test' } })
    renderApp('/no/such/page')
    // the rail is the first banner of the page (a heading row inside <main> is not a landmark to a browser, though a test library reads every <header> as one)
    const rail = screen.getAllByRole('banner')[0] as HTMLElement
    expect(rail.parentElement?.parentElement?.id, 'the rail is not inside the main region').not.toBe('main')
    expect(within(rail).getByRole('link', { name: BRAND_NAME })).toHaveAttribute('href', '/')
    expect(within(rail).getByRole('navigation', { name: 'Main navigation' })).toBeInTheDocument()
    expect(await within(rail).findByText('Signed in as ann.lee@example.test')).toBeInTheDocument()
    expect(within(rail).getByRole('button', { name: 'Sign out' })).toBeInTheDocument()
    expect(within(rail).getByRole('button', { name: 'Switch to the dark theme' })).toBeInTheDocument()
    expect(rail.className).toContain('md:w-rail') // 232 px
    expect(rail.className).toContain('md:border-r') // hairline-separated from the page
  })

  it('shows the avatar with initials and the name from the address\'s local part (GET /v1/me names nobody else), and the avatar is hidden from assistive technology', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'ann.lee@example.test' } })
    renderApp('/no/such/page')
    const rail = screen.getAllByRole('banner')[0] as HTMLElement
    await within(rail).findByText('Signed in as ann.lee@example.test')
    const avatar = [...rail.querySelectorAll('[aria-hidden="true"]')].find((e) => e.textContent === 'AL')
    expect(avatar, 'the initials').toBeDefined()
    expect(within(rail).getByText('ann.lee')).toBeInTheDocument()
    expect(localPart('ann.lee@example.test')).toBe('ann.lee')
    expect(localPart('no-at-sign')).toBe('no-at-sign')
  })

  it('paired control: without the address (a service with no /v1/me) there is no avatar, no name and no sentence, but the controls are there', async () => {
    await signInForTest()
    mockApi({})
    renderApp('/no/such/page')
    await act(async () => {
      await Promise.resolve()
    })
    const rail = screen.getAllByRole('banner')[0] as HTMLElement
    expect(within(rail).queryByText(/Signed in as/)).not.toBeInTheDocument()
    expect(within(rail).getByRole('button', { name: 'Sign out' })).toBeInTheDocument()
    expect(within(rail).getByRole('button', { name: 'Switch to the dark theme' })).toBeInTheDocument()
  })

  it('puts Settings last in the navigation, at the bottom, and marks the current page as the white pill with a hairline', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'ann@example.test' } })
    renderApp('/settings')
    const nav = screen.getByRole('navigation', { name: 'Main navigation' })
    const links = within(nav).getAllByRole('link')
    expect(links[links.length - 1]).toHaveTextContent('Settings')
    expect(links[links.length - 1]?.parentElement?.className).toContain('md:mt-auto') // pushed to the bottom of the rail
    const current = within(nav).getAllByRole('link').filter((l) => l.getAttribute('aria-current') === 'page')
    expect(current.map((l) => l.textContent)).toEqual(['Settings'])
    expect(current[0]?.className).toContain('bg-surface')
    expect(current[0]?.className).toContain('hairline-ring')
    const idle = within(nav).getByRole('link', { name: 'Jobs' })
    expect(idle.className).toContain('text-nav-idle')
    expect(idle.className).not.toContain('hairline-ring')
    for (const l of links) expect(l.className, l.textContent ?? '').toContain('min-h-11') // 44 px targets
  })

  it('shows the Admin entry just above Settings for an administrator, and not for anybody else', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'ada@example.test', is_admin: true } })
    renderApp('/no/such/page')
    const nav = screen.getByRole('navigation', { name: 'Main navigation' })
    await within(nav).findByRole('link', { name: 'Admin' })
    const names = within(nav).getAllByRole('link').map((l) => l.textContent)
    expect(names.slice(-2)).toEqual(['Admin', 'Settings'])
  })

  it('puts the page in a centred column inside the main region (the skip link target), with the padding of the design', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'ann@example.test' } })
    renderApp('/no/such/page')
    const main = screen.getByRole('main')
    expect(main).toHaveAttribute('id', 'main')
    expect(main).toHaveAttribute('tabindex', '-1')
    expect(main.className).toContain('px-gutter') // 24 px on a phone
    expect(main.className).toContain('md:px-page') // 56 px
    expect(main.className).toContain('lg:px-page-lg') // 64 px
    expect(main.firstElementChild?.className).toContain('max-w-content')
    expect(main.firstElementChild?.className).toContain('mx-auto')
  })

  it('stacks on a phone: the menu button opens the navigation and the account together, and closes them again', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'ann@example.test' } })
    renderApp('/no/such/page')
    const menu = screen.getByRole('button', { name: 'Open the menu' })
    expect(menu.className).toContain('md:hidden') // only where the rail is stacked
    const nav = document.getElementById('site-nav') as HTMLElement
    const account = screen.getByRole('button', { name: 'Sign out' }).closest('div[class*="border-t"]') as HTMLElement
    expect(nav.className).toContain('hidden')
    expect(account.className).toContain('hidden')
    fireEvent.click(menu)
    expect(nav.className).toContain('block')
    expect(nav.className).not.toMatch(/(^| )hidden( |$)/)
    expect(account.className).not.toMatch(/(^| )hidden( |$)/)
    fireEvent.click(screen.getByRole('button', { name: 'Close the menu' }))
    expect(nav.className).toMatch(/(^| )hidden( |$)/)
  })

  it('following a link closes the menu (paired control: the link still goes where it goes)', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'ann@example.test' } })
    renderApp('/no/such/page')
    fireEvent.click(screen.getByRole('button', { name: 'Open the menu' }))
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Main navigation' })).getByRole('link', { name: 'Jobs' }))
    expect(window.location.pathname).toBe('/jobs')
    expect(screen.getByRole('button', { name: 'Open the menu' })).toHaveAttribute('aria-expanded', 'false')
  })

  it('the skip link comes first in the page, before the rail', async () => {
    await signInForTest()
    mockApi({ 'GET /v1/me': { email: 'ann@example.test' } })
    const { container } = renderApp('/no/such/page')
    const first = container.querySelector('a[href], button')
    expect(first?.textContent).toBe('Skip to the main content')
  })
})

describe('the sign-in frame', () => {
  it('has the wordmark, then (in the tab order) the skip link and the theme button, and no navigation', () => {
    renderApp('/sign-in')
    expect(screen.getByText(BRAND_NAME)).toBeInTheDocument()
    expect(screen.queryByRole('navigation')).not.toBeInTheDocument()
    const stops = [...document.querySelectorAll('a[href], button')].map((e) => e.getAttribute('aria-label') ?? e.textContent)
    expect(stops[0]).toBe('Skip to the main content')
    expect(stops[1]).toBe('Switch to the dark theme')
  })
})

describe('the theme toggle', () => {
  it('is a pill with an icon and a word, named by what it will do', () => {
    render(<ThemeToggle />)
    const b = screen.getByRole('button', { name: 'Switch to the dark theme' })
    expect(b.className).toContain('rounded-pill')
    expect(b.className).toContain('min-h-11')
    expect(b.textContent).toBe('Dark')
    expect(b.querySelector('svg')).toHaveAttribute('aria-hidden', 'true')
    fireEvent.click(b)
    expect(screen.getByRole('button', { name: 'Switch to the light theme' }).textContent).toBe('Light')
  })

  it('follows the page: a change made elsewhere (the settings switch) changes its name', () => {
    render(<ThemeToggle />)
    expect(screen.getByRole('button', { name: 'Switch to the dark theme' })).toBeInTheDocument()
    act(() => chooseTheme('dark'))
    expect(screen.getByRole('button', { name: 'Switch to the light theme' })).toBeInTheDocument()
    act(() => clearTheme())
    expect(screen.getByRole('button', { name: 'Switch to the dark theme' })).toBeInTheDocument()
  })
})

describe('clearTheme', () => {
  it('goes back to the system\'s theme: the attribute and the stored word are gone, and the choice reads "system"', () => {
    chooseTheme('dark')
    expect(storedTheme()).toBe('dark')
    expect(themeChoice()).toBe('dark')
    clearTheme()
    expect(storedTheme()).toBeNull()
    expect(localStorage.getItem('coldmail-theme')).toBeNull() // the name of the stored data is not the product name, and is not changed
    expect(document.documentElement.getAttribute('data-theme')).toBeNull()
    expect(themeChoice()).toBe('system')
    expect(['light', 'dark']).toContain(currentTheme()) // the system's
  })

  it('paired control: chooseTheme keeps its word, and a second clear changes nothing', () => {
    chooseTheme('light')
    expect(localStorage.getItem('coldmail-theme')).toBe('light')
    clearTheme()
    clearTheme()
    expect(localStorage.length).toBe(0)
  })
})

describe('the theme switch of the settings', () => {
  it('is a radio group named Theme with Light, Dark and System, and shows System while nothing is stored', () => {
    render(<ThemeSwitch />)
    const group = screen.getByRole('radiogroup', { name: 'Theme' })
    const radios = within(group).getAllByRole('radio')
    expect(radios.map((r) => r.textContent)).toEqual(['Light', 'Dark', 'System'])
    expect(radios.map((r) => r.getAttribute('aria-checked'))).toEqual(['false', 'false', 'true'])
  })

  it('reflects the choice kept in this browser', () => {
    chooseTheme('dark')
    render(<ThemeSwitch />)
    expect(screen.getByRole('radio', { name: 'Dark' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('radio', { name: 'System' })).toHaveAttribute('aria-checked', 'false')
  })

  it('Light and Dark apply at once and are kept; System forgets the choice and follows the system again', () => {
    render(<ThemeSwitch />)
    fireEvent.click(screen.getByRole('radio', { name: 'Dark' }))
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
    expect(localStorage.getItem('coldmail-theme')).toBe('dark')
    expect(screen.getByRole('radio', { name: 'Dark' })).toHaveAttribute('aria-checked', 'true')
    fireEvent.click(screen.getByRole('radio', { name: 'Light' }))
    expect(document.documentElement.getAttribute('data-theme')).toBe('light')
    expect(localStorage.getItem('coldmail-theme')).toBe('light')
    fireEvent.click(screen.getByRole('radio', { name: 'System' }))
    expect(document.documentElement.getAttribute('data-theme')).toBeNull()
    expect(localStorage.getItem('coldmail-theme')).toBeNull()
    expect(screen.getByRole('radio', { name: 'System' })).toHaveAttribute('aria-checked', 'true')
  })

  it('stores one word and nothing about the user (paired control: nothing is sent to the platform)', () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    render(<ThemeSwitch />)
    fireEvent.click(screen.getByRole('radio', { name: 'Dark' }))
    expect(localStorage.length).toBe(1)
    expect(sessionStorage.length).toBe(0)
    expect(fetchSpy).not.toHaveBeenCalled()
  })

  it('stays in step with the toggle of the rail when both are on the page', () => {
    render(
      <>
        <ThemeToggle />
        <ThemeSwitch />
      </>,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Switch to the dark theme' }))
    expect(screen.getByRole('radio', { name: 'Dark' })).toHaveAttribute('aria-checked', 'true')
    fireEvent.click(screen.getByRole('radio', { name: 'System' }))
    expect(screen.getByRole('button', { name: 'Switch to the dark theme' })).toBeInTheDocument()
  })

  it('is operated with the arrow keys like any radio group', () => {
    render(<ThemeSwitch />)
    const system = screen.getByRole('radio', { name: 'System' })
    system.focus()
    fireEvent.keyDown(system, { key: 'ArrowLeft' })
    expect(screen.getByRole('radio', { name: 'Dark' })).toHaveFocus()
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
  })
})
