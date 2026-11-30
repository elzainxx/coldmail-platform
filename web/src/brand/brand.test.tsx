// The brand file: the name, the tagline and the mark. The mark is drawn to the brief (a 28 x 28 grid, a ring, a disc and the C arc), decorative, and takes its colours from the tokens. The name is
// read from the constant everywhere it is shown (the copy catalogue, the wordmark, the page title through vite.config.ts); the gate scripts/check-brand.sh keeps it from being written anywhere else,
// so this file never spells it.
import { render, screen } from '@testing-library/react'
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { catalogue, t } from '../copy/index.ts'
import { BRAND_NAME, TAGLINE_ACCESS, TAGLINE_AFTER, TAGLINE_BEFORE, TAGLINE_EMPHASIS } from './name.ts'
import { Seal } from './Seal.tsx'
import { Wordmark } from './Wordmark.tsx'

describe('the name and the tagline', () => {
  it('is one plain word, taken into the copy catalogue from the constant', () => {
    expect(BRAND_NAME).toMatch(/^[A-Za-z][A-Za-z0-9]{1,39}$/)
    expect(t('common.brand')).toBe(BRAND_NAME)
    expect(catalogue['common.brand']).toBe(BRAND_NAME)
  })

  it('reads as the tagline of the brief when its three pieces are put together, with the line under it', () => {
    expect(TAGLINE_BEFORE + TAGLINE_EMPHASIS + TAGLINE_AFTER).toBe('Every message, sealed with care.')
    expect(TAGLINE_EMPHASIS).toBe('sealed') // the word that is set in the italic and the light accent
    expect(TAGLINE_ACCESS).toBe('By invitation.')
  })

  it('is what the page title says before the app starts: index.html holds a placeholder that vite.config.ts fills from the brand file, and no name', () => {
    const html = readFileSync('index.html', 'utf8')
    expect(html).toContain('<title>%BRAND_NAME%</title>')
    expect(html).not.toContain(BRAND_NAME)
    const config = readFileSync('vite.config.ts', 'utf8')
    expect(config).toContain("from './src/brand/name.ts'")
    expect(config).toContain("replaceAll('%BRAND_NAME%', BRAND_NAME)")
  })
})

describe('the seal', () => {
  function seal(props: Parameters<typeof Seal>[0] = {}) {
    const { container } = render(<Seal {...props} />)
    return container.querySelector('svg') as SVGSVGElement
  }

  it('is drawn on a 28 x 28 grid: an outer ring (r 12.5, 1.2), an inner disc (r 9) and the C arc cut out in the ground colour (1.4, round caps)', () => {
    const svg = seal()
    expect(svg).toHaveAttribute('viewBox', '0 0 28 28')
    const [ring, disc] = [...svg.querySelectorAll('circle')]
    expect(ring).toHaveAttribute('r', '12.5')
    expect(ring).toHaveAttribute('stroke', 'currentColor')
    expect(ring).toHaveAttribute('stroke-width', '1.2')
    expect(ring).not.toHaveAttribute('fill') // an outline: the svg's own fill="none" applies
    expect(disc).toHaveAttribute('r', '9')
    expect(disc).toHaveAttribute('fill', 'currentColor')
    const c = svg.querySelector('path')
    expect(c).toHaveAttribute('d', 'M17.2 11.2a4 4 0 1 0 0 5.6')
    expect(c).toHaveAttribute('stroke-width', '1.4')
    expect(c).toHaveAttribute('stroke-linecap', 'round')
    expect(c).toHaveAttribute('stroke', 'var(--seal-ground)')
  })

  it('is decorative, takes the accent as its colour, and its C takes the page ground (or the panel when it sits on the graphite panel)', () => {
    const svg = seal()
    expect(svg).toHaveAttribute('aria-hidden', 'true')
    expect(svg).toHaveAttribute('focusable', 'false')
    expect(svg.getAttribute('class')).toContain('text-accent')
    expect(svg.style.getPropertyValue('--seal-ground')).toBe('var(--c-ground)')
    expect(seal({ tone: 'panel' }).style.getPropertyValue('--seal-ground')).toBe('var(--c-panel)')
  })

  it('has a size, and writes no colour of its own (paired control)', () => {
    const svg = seal({ size: 40 })
    expect(svg).toHaveAttribute('width', '40')
    expect(svg.outerHTML).not.toMatch(/#[0-9a-f]{3,6}|rgb\(/i)
  })
})

describe('the wordmark', () => {
  it('is the seal beside the name, the name in the serif at 26 px', () => {
    const { container } = render(<Wordmark />)
    const word = screen.getByText(BRAND_NAME)
    expect(word.className).toContain('font-serif')
    expect(word.className).toContain('text-wordmark')
    expect(container.querySelector('svg')).toHaveAttribute('aria-hidden', 'true')
  })

  it('has the panel tone for the graphite brand panel (paired control: ink text on the page, panel text on the panel)', () => {
    const { container } = render(
      <>
        <Wordmark />
        <Wordmark tone="panel" />
      </>,
    )
    const words = screen.getAllByText(BRAND_NAME)
    expect(words[0]?.className).toContain('text-ink')
    expect(words[1]?.className).toContain('text-panel-ink')
    expect(container.querySelectorAll('svg')[1]?.style.getPropertyValue('--seal-ground')).toBe('var(--c-panel)')
  })
})
