// WCAG 2 contrast, computed from the values in tokens.css and judged against the pair list scripts/check-contrast-pairs.psv. Used by tokens.test.ts only: nothing in the
// app imports this file, so it is not in the bundle. The same list and the same file are judged, independently, by the gate scripts/check-contrast.sh (awk): two
// implementations of the arithmetic, one list of pairs.

export type TokenMap = Record<string, string>

/** Red, green and blue (0 to 255) of a #rgb or #rrggbb colour. Anything else throws: a token that is not a hex colour cannot be checked. */
export function parseHex(hex: string): [number, number, number] {
  const m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(hex.trim())
  if (!m) throw new Error(`not a hex colour: "${hex}"`)
  let h = m[1] ?? ''
  if (h.length === 3) h = [...h].map((c) => c + c).join('')
  const n = parseInt(h, 16)
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255]
}

function channel(c: number): number {
  const s = c / 255
  return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
}

export function relativeLuminance(hex: string): number {
  const [r, g, b] = parseHex(hex)
  return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b)
}

/** The WCAG contrast ratio, 1 to 21. */
export function contrastRatio(a: string, b: string): number {
  const x = relativeLuminance(a)
  const y = relativeLuminance(b)
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)
}

// ---- reading tokens.css ----

/** The css with every block comment removed: a block header named in a comment is not a block. */
export function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

/** The text between the braces that follow `header` (balanced), or null when the header is not in the css. Comments are ignored. */
export function blockBody(css: string, header: string): string | null {
  const clean = stripComments(css)
  const at = clean.indexOf(header)
  if (at < 0) return null
  const open = clean.indexOf('{', at)
  if (open < 0) return null
  let depth = 0
  for (let i = open; i < clean.length; i++) {
    const ch = clean[i]
    if (ch === '{') depth++
    else if (ch === '}') {
      depth--
      if (depth === 0) return clean.slice(open + 1, i)
    }
  }
  return null
}

/** The custom properties declared directly in a block body (`--name: value;`), comments removed. */
export function declarations(body: string): TokenMap {
  const out: TokenMap = {}
  for (const m of stripComments(body).matchAll(/(--[a-z0-9-]+)\s*:\s*([^;{}]+);/gi)) {
    out[m[1] as string] = (m[2] as string).trim()
  }
  return out
}

export interface ThemeBlocks {
  light: TokenMap
  /** dark values under the system preference (not when the user chose light) */
  darkMedia: TokenMap
  /** dark values under [data-theme="dark"] */
  darkAttr: TokenMap
}

export function readThemeBlocks(css: string): ThemeBlocks {
  const light = blockBody(css, '\n:root {')
  const media = blockBody(css, '@media (prefers-color-scheme: dark)')
  const darkMedia = media === null ? null : blockBody(media, ':root:not([data-theme="light"])')
  const darkAttr = blockBody(css, ':root[data-theme="dark"]')
  if (light === null || darkMedia === null || darkAttr === null) {
    throw new Error('tokens.css: a theme block is missing (:root, the dark media block or :root[data-theme="dark"])')
  }
  return { light: declarations(light), darkMedia: declarations(darkMedia), darkAttr: declarations(darkAttr) }
}

// ---- the pair list ----

/** The minimum ratio of each class of pair (the header of scripts/check-contrast-pairs.psv says what each class is for). */
export const CLASS_MIN: Readonly<Record<string, number>> = { normal: 4.5, large: 3, ring: 3, mark: 2, edge: 1.05, 'field-edge': 1.3 }

export interface Pair {
  klass: string
  /** the foreground token (text, a ring, a dot, a line) */
  fg: string
  /** the background it sits on */
  bg: string
  what: string
}

/** The pairs of the list: `class|fg|bg|what` per line, `#` comments and blank lines ignored. A malformed line or an unknown class throws: a list that is half read is not a list. */
export function parsePairs(text: string): Pair[] {
  const pairs: Pair[] = []
  text
    .replace(/\r/g, '')
    .split('\n')
    .forEach((raw, i) => {
      const line = raw.trim()
      if (line === '' || line.startsWith('#')) return
      const f = line.split('|')
      if (f.length !== 4 || f.some((x) => x.trim() === '')) throw new Error(`pair list line ${i + 1}: want class|fg|bg|what, got "${line}"`)
      const [klass, fg, bg, what] = f.map((x) => x.trim()) as [string, string, string, string]
      if (CLASS_MIN[klass] === undefined) throw new Error(`pair list line ${i + 1}: unknown class "${klass}" (want one of ${Object.keys(CLASS_MIN).join(', ')})`)
      if (!fg.startsWith('--c-') || !bg.startsWith('--c-')) throw new Error(`pair list line ${i + 1}: a token starts with --c-, got "${fg}" and "${bg}"`)
      pairs.push({ klass, fg, bg, what })
    })
  return pairs
}

/** The pairs that fail for a theme, as readable lines. A token that is missing or not a hex colour is a failure too, never a skip. */
export function failingPairs(theme: TokenMap, pairs: Pair[]): string[] {
  const failures: string[] = []
  for (const p of pairs) {
    const min = CLASS_MIN[p.klass]
    const fg = theme[p.fg]
    const bg = theme[p.bg]
    if (min === undefined) {
      failures.push(`${p.what}: unknown class ${p.klass}`)
      continue
    }
    if (fg === undefined || bg === undefined) {
      failures.push(`${p.what}: ${fg === undefined ? p.fg : p.bg} is not defined`)
      continue
    }
    try {
      const ratio = contrastRatio(fg, bg)
      if (ratio < min) failures.push(`${p.what} (${p.klass}): ${p.fg} ${fg} on ${p.bg} ${bg} is ${ratio.toFixed(2)}:1, needs ${min}:1`)
    } catch (e) {
      failures.push(`${p.what}: ${(e as Error).message}`)
    }
  }
  return failures
}
