import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import {
  CLASS_MIN,
  blockBody,
  contrastRatio,
  declarations,
  failingPairs,
  parsePairs,
  readThemeBlocks,
  relativeLuminance,
  stripComments,
  type Pair,
  type TokenMap,
} from './contrast.ts'
import { STATUS_FAMILY, STATUS_TOKENS } from '../ui/status.ts'

// vitest's css pipeline turns a .css import into an empty string, even with ?raw: read the file itself.
// (vitest runs from web/, as the web workflow does; the pair list is the gate's own file, scripts/check-contrast-pairs.psv, one list for two implementations.)
const css = readFileSync('src/design/tokens.css', 'utf8')
const fontsCss = readFileSync('src/design/fonts.css', 'utf8')
const indexCss = readFileSync('src/index.css', 'utf8')
const indexHtml = readFileSync('index.html', 'utf8')
const pairText = readFileSync('../scripts/check-contrast-pairs.psv', 'utf8')
const blocks = readThemeBlocks(css)
const pairs = parsePairs(pairText)
const colourNames = Object.keys(blocks.light).filter((k) => k.startsWith('--c-'))
const theme = blockBody(css, '@theme inline') ?? ''
const themeDecl = declarations(theme)

/** The owner's table, exactly as given (light, dark). A value that drifts from it is a failing test, not a taste. */
const OWNER: Record<string, readonly [string, string]> = {
  '--c-ground': ['#f6f6f4', '#121213'],
  '--c-surface': ['#ffffff', '#1a1a1c'],
  '--c-surface-sunk': ['#f6f6f4', '#232326'],
  '--c-hairline': ['#e4e3df', '#2a2a2d'],
  '--c-hairline-soft': ['#efeeea', '#222225'],
  '--c-control-border': ['#d6d4cf', '#38383c'],
  '--c-ink': ['#1c1c1e', '#ecebe7'],
  '--c-ink-2': ['#2a2a2a', '#d6d5d0'],
  '--c-stone': ['#6b6b6b', '#a3a29d'],
  '--c-nav-idle': ['#5e5e5e', '#a3a29d'],
  '--c-accent': ['#a88b5c', '#c9b08a'],
  '--c-accent-text': ['#7a6235', '#c9b08a'],
  '--c-chip-bg': ['#f3eee4', '#2b261d'],
  '--c-chip-ink': ['#6a5430', '#d9c29c'],
  '--c-primary-bg': ['#1c1c1e', '#ecebe7'],
  '--c-primary-ink': ['#ffffff', '#121213'],
  '--c-status-valid-tint': ['#eaf2ed', '#16261d'],
  '--c-status-valid-ink': ['#24553e', '#8fcba9'],
  '--c-status-valid-dot': ['#2f6b4f', '#5fa882'],
  '--c-status-risky-tint': ['#f6efe0', '#2a2316'],
  '--c-status-risky-ink': ['#6e5320', '#e0c489'],
  '--c-status-risky-dot': ['#b08a3a', '#c9a257'],
  '--c-status-invalid-tint': ['#f5e7e6', '#2c1918'],
  '--c-status-invalid-ink': ['#7a2f2f', '#e3a3a0'],
  '--c-status-invalid-dot': ['#8e3b3b', '#c46a66'],
  '--c-status-unknown-tint': ['#efeff1', '#222327'],
  '--c-status-unknown-ink': ['#4a4d55', '#b9bbc3'],
  '--c-status-unknown-dot': ['#a7a9b0', '#8a8d96'],
  '--c-status-sent-tint': ['#ededec', '#26262a'],
  '--c-status-sent-ink': ['#1c1c1e', '#ecebe7'],
  '--c-status-sent-dot': ['#1c1c1e', '#ecebe7'],
  '--c-status-paused-tint': ['#f3eee4', '#2b261d'],
  '--c-status-paused-ink': ['#6a5430', '#d9c29c'],
  '--c-status-paused-dot': ['#a88b5c', '#c9b08a'],
}

/** Every text token of the design: each must be the foreground of at least one `normal` pair (a text token nobody judges is a hole). */
const TEXT_TOKENS = [
  '--c-ink',
  '--c-ink-2',
  '--c-stone',
  '--c-nav-idle',
  '--c-accent-text',
  '--c-accent-light',
  '--c-on-accent',
  '--c-chip-ink',
  '--c-primary-ink',
  '--c-panel-ink',
  '--c-panel-stone',
  ...['valid', 'risky', 'invalid', 'unknown', 'sent', 'paused'].map((f) => `--c-status-${f}-ink`),
]

describe('contrast arithmetic', () => {
  it('matches the published WCAG values', () => {
    expect(relativeLuminance('#ffffff')).toBeCloseTo(1, 5)
    expect(relativeLuminance('#000000')).toBeCloseTo(0, 5)
    expect(contrastRatio('#000000', '#ffffff')).toBeCloseTo(21, 1)
    expect(contrastRatio('#777777', '#ffffff')).toBeCloseTo(4.48, 1) // the classic grey that just misses AA
    expect(contrastRatio('#767676', '#ffffff')).toBeGreaterThanOrEqual(4.5)
  })

  it('reads #rgb and refuses a value that is not a hex colour', () => {
    expect(contrastRatio('#fff', '#000')).toBeCloseTo(21, 1)
    expect(() => contrastRatio('rgb(0 0 0)', '#fff')).toThrow(/not a hex colour/)
  })

  it('a block header named only in a comment is not a block (the header comment of tokens.css names them all)', () => {
    const tricky = '/* :root { --c-ink: #ffffff; } */\n:root {\n  --c-ink: #000000;\n}\n'
    expect(declarations(blockBody(tricky, '\n:root {') ?? '')).toEqual({ '--c-ink': '#000000' })
    expect(stripComments('a /* b */ c')).toBe('a  c')
  })
})

describe('tokens.css', () => {
  it('found its three theme blocks and a real number of colours (a parser that finds nothing must be red)', () => {
    expect(colourNames.length).toBeGreaterThanOrEqual(41)
    expect(pairs.length).toBeGreaterThanOrEqual(80)
    expect(Object.keys(themeDecl).length).toBeGreaterThanOrEqual(100)
  })

  it('has a dark value for every light colour, and the two dark blocks are identical', () => {
    const missing = Object.keys(blocks.light).filter((k) => blocks.darkAttr[k] === undefined)
    expect(missing).toEqual([])
    expect(Object.keys(blocks.darkAttr).sort()).toEqual(Object.keys(blocks.light).sort())
    expect(blocks.darkMedia).toEqual(blocks.darkAttr)
  })

  it('paired control: the dark-blocks comparison does see a value that drifts', () => {
    const drifted: TokenMap = { ...blocks.darkMedia, '--c-surface': '#000001' }
    expect(drifted).not.toEqual(blocks.darkAttr)
  })

  it('uses hex colours only (so contrast can be computed from this file)', () => {
    for (const t of [blocks.light, blocks.darkAttr]) {
      for (const name of colourNames) {
        expect(t[name], name).toMatch(/^#[0-9a-f]{6}$/i)
      }
    }
  })

  it('holds the owner\'s colours exactly as given, light and dark', () => {
    for (const [name, [light, dark]] of Object.entries(OWNER)) {
      expect(blocks.light[name], `${name} (light)`).toBe(light)
      expect(blocks.darkAttr[name], `${name} (dark)`).toBe(dark)
    }
    expect(Object.keys(OWNER).length).toBe(34)
  })

  it('paired control: the owner check does see a changed value', () => {
    const changed = { ...blocks.light, '--c-ink': '#1c1c1f' }
    expect(changed['--c-ink']).not.toBe(OWNER['--c-ink']?.[0])
  })

  it('every status token has an ink, a tint and a dot in the Tailwind theme, in the colours of its family', () => {
    for (const s of STATUS_TOKENS) {
      const family = STATUS_FAMILY[s]
      expect(themeDecl[`--color-status-${s}`], `${s} ink`).toBe(`var(--c-status-${family}-ink)`)
      expect(themeDecl[`--color-status-${s}-bg`], `${s} tint`).toBe(`var(--c-status-${family}-tint)`)
      expect(themeDecl[`--color-status-${s}-dot`], `${s} dot`).toBe(`var(--c-status-${family}-dot)`)
    }
    expect(new Set(Object.values(STATUS_FAMILY)).size).toBe(6) // the six colour families (the seventh of the brief, Cancelled, wears the colours of Unknown)
  })

  it('every utility colour reads a variable that exists (no dangling var())', () => {
    const dangling: string[] = []
    for (const [name, value] of Object.entries(themeDecl)) {
      for (const m of value.matchAll(/var\((--c-[a-z0-9-]+)\)/g)) {
        if (blocks.light[m[1] as string] === undefined) dangling.push(`${name} -> ${m[1]}`)
      }
    }
    expect(dangling).toEqual([])
  })

  it('keeps the names the app already uses, mapped to the new values (a page does not break)', () => {
    expect(themeDecl['--color-surface']).toBe('var(--c-surface)')
    expect(themeDecl['--color-raised']).toBe('var(--c-surface)')
    expect(themeDecl['--color-sunken']).toBe('var(--c-surface-sunk)')
    expect(themeDecl['--color-hover']).toBe('var(--c-hairline-soft)')
    expect(themeDecl['--color-border']).toBe('var(--c-hairline)')
    expect(themeDecl['--color-border-strong']).toBe('var(--c-control-border)')
    expect(themeDecl['--color-fg']).toBe('var(--c-ink)')
    expect(themeDecl['--color-fg-muted']).toBe('var(--c-stone)')
    expect(themeDecl['--color-danger']).toBe('var(--c-status-invalid-ink)')
    expect(themeDecl['--color-accent']).toBe('var(--c-accent)')
    expect(themeDecl['--color-on-accent']).toBe('var(--c-on-accent)')
    expect(themeDecl['--color-focus']).toBe('var(--c-focus)')
    expect(themeDecl['--color-scrim']).toBe('var(--c-scrim)')
  })

  it('has the new vocabulary: ground, surface, sunk, hairlines, control, ink, ink-2, stone, nav-idle, accent, accent-text, chip, primary, panel', () => {
    for (const name of ['ground', 'surface', 'surface-sunk', 'hairline', 'hairline-soft', 'control', 'ink', 'ink-2', 'stone', 'nav-idle', 'accent', 'accent-text', 'accent-light', 'on-accent', 'chip', 'chip-ink', 'primary', 'primary-ink', 'panel', 'panel-ink', 'panel-stone']) {
      expect(themeDecl[`--color-${name}`], name).toMatch(/^var\(--c-[a-z0-9-]+\)$/)
    }
  })

  it('has no shadow tokens, and the default shadows are switched off: a card is a hairline ring', () => {
    expect(css).not.toMatch(/--c-shadow|--shadow-(sm|md|lg|xl)\s*:/)
    expect(theme).toContain('--shadow-*: initial;')
    expect(theme).toContain('--drop-shadow-*: initial;')
    expect(css).toMatch(/@utility hairline-ring\s*\{\s*box-shadow:\s*0 0 0 1px var\(--c-hairline\);\s*\}/)
  })

  it('sets the type scale of the design: 15 px body, 13 px labels, 12 px captions, the serif sizes of titles and figures', () => {
    expect(themeDecl['--text-base']).toBe('0.9375rem')
    expect(themeDecl['--text-sm']).toBe('0.8125rem')
    expect(themeDecl['--text-xs']).toBe('0.75rem')
    expect(themeDecl['--text-title']).toBe('2.5rem')
    expect(themeDecl['--text-title-lg']).toBe('3rem')
    expect(themeDecl['--text-figure']).toBe('3rem')
    expect(themeDecl['--text-figure-sm']).toBe('2.75rem')
    expect(themeDecl['--text-wordmark']).toBe('1.625rem')
    expect(themeDecl['--font-serif']).toMatch(/^"Instrument Serif"/)
    expect(themeDecl['--font-sans']).toMatch(/^"Inter"/)
    expect(themeDecl['--font-mono']).toMatch(/^"JetBrains Mono"/)
  })

  it('sets the shape and the space of the design: 12 px fields, 16 px cards, pills, 48 px between sections, 24 and 28 px in a card, a 232 px rail', () => {
    expect(themeDecl['--radius-field']).toBe('0.75rem')
    expect(themeDecl['--radius-card']).toBe('1rem')
    expect(themeDecl['--radius-panel']).toBe('0.875rem')
    expect(themeDecl['--radius-pill']).toBe('999px')
    expect(themeDecl['--spacing-section']).toBe('3rem')
    expect(themeDecl['--spacing-card']).toBe('1.5rem')
    expect(themeDecl['--spacing-card-lg']).toBe('1.75rem')
    expect(themeDecl['--spacing-page']).toBe('3.5rem')
    expect(themeDecl['--spacing-page-lg']).toBe('4rem')
    expect(themeDecl['--spacing-gutter']).toBe('1.5rem')
    expect(themeDecl['--container-rail']).toBe('14.5rem')
    expect(themeDecl['--container-content']).toBe('70rem')
    expect(themeDecl['--container-column']).toBe('45rem')
  })
})

describe('the fonts are self-hosted', () => {
  it('declares only woff2 files of this repository, with font-display: swap, and names no other origin anywhere in the styles or the page', () => {
    const faces = [...fontsCss.matchAll(/@font-face\s*\{([^}]*)\}/g)].map((m) => m[1] ?? '')
    expect(faces.length).toBe(4) // Instrument Serif (regular, italic), Inter (one variable file), JetBrains Mono (regular)
    for (const face of faces) {
      expect(face).toContain('font-display: swap')
      const sources = [...face.matchAll(/url\(["']?([^"')]+)["']?\)/g)].map((m) => m[1] ?? '')
      expect(sources.length).toBe(1)
      expect(sources[0], 'a font file of node_modules, bundled by the build').toMatch(/^\.\.\/\.\.\/node_modules\/@fontsource(-variable)?\/[a-z-]+\/files\/[a-z0-9-]+\.woff2$/)
    }
    for (const [name, text] of Object.entries({ 'tokens.css': css, 'fonts.css': fontsCss, 'index.css': indexCss, 'index.html': indexHtml })) {
      expect(text, `${name} names no web address`).not.toMatch(/https?:\/\/|\/\/fonts\.|@import\s+url\(/i)
    }
    expect(css, 'tokens.css holds no font face').not.toMatch(/@font-face|url\(/)
  })

  it('the three families the type scale names are the three declared', () => {
    const families = new Set([...fontsCss.matchAll(/font-family:\s*"([^"]+)"/g)].map((m) => m[1]))
    expect([...families].sort()).toEqual(['Inter', 'Instrument Serif', 'JetBrains Mono'].sort())
  })
})

describe('the pair list', () => {
  it('is read whole: every line has its class, two tokens and a reason, and every token is a declared colour', () => {
    expect(pairs.length).toBeGreaterThanOrEqual(80)
    const undefinedTokens = pairs.flatMap((p) => [p.fg, p.bg]).filter((t) => blocks.light[t] === undefined)
    expect(undefinedTokens).toEqual([])
    for (const klass of Object.keys(CLASS_MIN)) expect(pairs.some((p) => p.klass === klass), klass).toBe(true)
  })

  it('judges every text token of the design, on at least the grounds', () => {
    const judged = new Set(pairs.filter((p) => p.klass === 'normal').map((p) => p.fg))
    expect(TEXT_TOKENS.filter((t) => !judged.has(t))).toEqual([])
    for (const t of ['--c-ink', '--c-ink-2', '--c-stone', '--c-nav-idle', '--c-accent-text']) {
      for (const bg of ['--c-ground', '--c-surface', '--c-surface-sunk']) {
        expect(pairs.some((p) => p.klass === 'normal' && p.fg === t && p.bg === bg), `${t} on ${bg}`).toBe(true)
      }
    }
  })

  it('refuses a malformed line, an unknown class and a token that is not a --c- variable (a half-read list is not a list)', () => {
    expect(() => parsePairs('normal|--c-ink|--c-ground')).toThrow(/want class\|fg\|bg\|what/)
    expect(() => parsePairs('huge|--c-ink|--c-ground|x')).toThrow(/unknown class "huge"/)
    expect(() => parsePairs('normal|ink|--c-ground|x')).toThrow(/starts with --c-/)
    expect(parsePairs('# a comment\n\nnormal|--c-ink|--c-ground|x\r\n')).toEqual([{ klass: 'normal', fg: '--c-ink', bg: '--c-ground', what: 'x' }])
  })
})

describe('contrast, light theme', () => {
  it('meets the minimum of every pair of the list (4.5:1 text, 3:1 large text and the ring; the marks and edges at their floors)', () => {
    expect(failingPairs(blocks.light, pairs)).toEqual([])
  })
})

describe('contrast, dark theme', () => {
  it('meets the minimum of every pair of the list', () => {
    expect(failingPairs(blocks.darkAttr, pairs)).toEqual([])
  })

  it('the dark block of the system preference says the same (it is the one the browser reads when no theme is chosen)', () => {
    expect(failingPairs(blocks.darkMedia, pairs)).toEqual([])
  })
})

describe('the contrast check can fail', () => {
  const ink: Pair = { klass: 'normal', fg: '--c-stone', bg: '--c-surface', what: 'secondary text on a card' }

  it('names the pair when a text colour drops under 4.5:1', () => {
    const tampered: TokenMap = { ...blocks.light, '--c-stone': '#9a9a9a' }
    const failures = failingPairs(tampered, pairs)
    expect(failures.length).toBeGreaterThan(0)
    expect(failures.some((f) => f.includes('secondary text on the page ground (normal)') && f.includes('needs 4.5:1'))).toBe(true)
  })

  it('paired control: the same colour as large text (3:1) is allowed, and as normal text it is not', () => {
    const grey: TokenMap = { '--c-g': '#888888', '--c-w': '#ffffff' } // 3.54:1
    expect(failingPairs(grey, [{ klass: 'large', fg: '--c-g', bg: '--c-w', what: 'a serif figure' }])).toEqual([])
    expect(failingPairs(grey, [{ klass: 'normal', fg: '--c-g', bg: '--c-w', what: 'body text' }])).toHaveLength(1)
  })

  it('names a status badge whose text is too faint, in the dark theme too', () => {
    const tampered: TokenMap = { ...blocks.darkAttr, '--c-status-risky-ink': '#5a4a22' }
    expect(failingPairs(tampered, pairs).some((f) => f.includes('the risky badge text'))).toBe(true)
  })

  it('names the focus ring when it falls under 3:1', () => {
    const tampered: TokenMap = { ...blocks.light, '--c-focus': '#b9a98a' }
    expect(failingPairs(tampered, pairs).some((f) => f.includes('(ring)') && f.includes('needs 3:1'))).toBe(true)
  })

  it('is red for a token that is missing or not a hex colour, never a skip', () => {
    const missing: TokenMap = { ...blocks.light }
    delete missing['--c-focus']
    expect(failingPairs(missing, pairs).some((f) => f.includes('--c-focus is not defined'))).toBe(true)
    const named: TokenMap = { ...blocks.light, '--c-accent-text': 'rebeccapurple' }
    expect(failingPairs(named, pairs).some((f) => f.includes('not a hex colour'))).toBe(true)
    expect(failingPairs({ '--c-stone': '#000000', '--c-surface': '#ffffff' }, [ink])).toEqual([])
  })
})
