// The page an unknown address shows: a quiet centred card with the serif title, one sentence and a pill link home. It reads the same wherever it is shown (an unknown address, and the
// admin area to somebody who is no administrator), so it holds nothing but its two catalogue sentences and the link.
import { render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { t } from '../copy/index.ts'
import { renderApp, resetForTest, signInForTest } from '../test/helpers.tsx'
import { NotFoundPage } from './NotFound.tsx'

beforeEach(() => {
  resetForTest()
})
afterEach(() => {
  resetForTest()
})

describe('the not-found page', () => {
  it('is one card: the title as the page\'s one h1 in the serif, the sentence, and a pill link to the dashboard', () => {
    render(<NotFoundPage />)
    const h1 = screen.getByRole('heading', { level: 1, name: t('common.notFound.title') })
    expect(h1).toHaveClass('font-serif')
    expect(h1).toHaveAttribute('tabindex', '-1') // the router puts the user here
    const card = h1.closest('section') as HTMLElement
    expect(card.className).toContain('hairline-ring')
    expect(card.className).toContain('rounded-card')
    expect(card.className).toContain('text-center')
    expect(within(card).getByText(t('common.notFound.body'))).toBeInTheDocument()
    const home = within(card).getByRole('link', { name: t('common.notFound.home') })
    expect(home).toHaveAttribute('href', '/')
    expect(home.className).toContain('rounded-pill')
    expect(home.className).toContain('bg-primary')
  })

  it('says exactly those words and nothing about where the address might have led (paired control: another sentence would show)', () => {
    render(<NotFoundPage />)
    expect((document.body.textContent ?? '').trim()).toBe(`${t('common.notFound.title')}${t('common.notFound.body')}${t('common.notFound.home')}`)
  })

  it('is what a signed-out visitor gets for an address the app does not have, with the link home', () => {
    renderApp('/no/such/page')
    expect(screen.getByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: t('common.notFound.home') })).toHaveAttribute('href', '/')
  })

  it('and what a signed-in user gets, inside the frame of the app (paired control: the navigation is there)', async () => {
    await signInForTest()
    renderApp('/no/such/page')
    expect(screen.getByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(screen.getByRole('navigation', { name: t('common.nav.label') })).toBeInTheDocument()
  })
})
