// The two pieces the cards of the module screens share: a card whose h3 is its own heading (the browser suite finds the alerts card by `heading.closest('section')`), and a label with its value.
import { render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Fact, Panel } from './panels.tsx'

describe('Panel', () => {
  it('is a region named by its h3, and the h3 is the region\'s own child (the nearest section of the heading is the card)', () => {
    render(
      <Panel id="p-1" title="Platform loops">
        <p>the body</p>
      </Panel>,
    )
    const region = screen.getByRole('region', { name: 'Platform loops' })
    const heading = screen.getByRole('heading', { level: 3, name: 'Platform loops' })
    expect(heading.closest('section')).toBe(region)
    expect(heading.parentElement).toBe(region)
    expect(within(region).getByText('the body')).toBeInTheDocument()
  })

  it('is a hairline card, never a shadow or a drop of colour of its own: the surface, the hairline ring and the card radius', () => {
    render(
      <Panel id="p-2" title="A card">
        <p>x</p>
      </Panel>,
    )
    const cls = screen.getByRole('region', { name: 'A card' }).className
    expect(cls).toContain('bg-surface')
    expect(cls).toContain('hairline-ring')
    expect(cls).toContain('rounded-card')
    expect(cls).not.toMatch(/shadow|border-border|bg-raised/)
  })
})

describe('Fact', () => {
  it('is a term with its value, in tabular figures, for a description list', () => {
    render(
      <dl>
        <Fact label="Queued">12</Fact>
      </dl>,
    )
    const term = screen.getByRole('term')
    expect(term).toHaveTextContent('Queued')
    expect(term.nextElementSibling).toHaveTextContent('12')
    expect(term.nextElementSibling?.className).toContain('tabular-nums')
  })
})
