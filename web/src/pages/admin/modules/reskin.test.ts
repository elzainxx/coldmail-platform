// The module, monitoring, switches and break-glass screens are on the new design's vocabulary and carry nothing of the old one: a gate over their source (the pages, not the tests). It reads the files
// the reskin brief names for these screens, so a screen that drifts back to a square-cornered box, a drop shadow, a hex colour or an old utility name is found here, not by an eye on a screenshot.
//
// Paired control: the same scan, run on a made-up source that holds each leftover, finds each of them (a gate that cannot fail is not a gate). It prints how much it read.
import { describe, expect, it } from 'vitest'

const FOLDERS = ['modules', 'monitor', 'switches', 'breakglass']

/** The source of every page file of the four folders (the tests are not read), as the build sees it: keyed by path. */
const SOURCES = import.meta.glob(
  ['/src/pages/admin/modules/**/*.tsx', '/src/pages/admin/monitor/**/*.tsx', '/src/pages/admin/switches/**/*.tsx', '/src/pages/admin/breakglass/**/*.tsx', '!/src/pages/admin/**/*.test.{ts,tsx}'],
  { query: '?raw', import: 'default', eager: true },
) as Record<string, string>

/** What the old design had and the new one says another way. */
const LEFTOVERS: ReadonlyArray<[string, RegExp]> = [
  ['an old colour name (text-fg, text-fg-muted)', /\btext-fg(?:-muted)?\b/],
  ['an old surface name (bg-raised, bg-sunken)', /\bbg-(?:raised|sunken)\b/],
  ['an old edge name (border-border, border-border-strong, border-strong)', /\bborder-(?:border(?:-strong)?|strong)\b/],
  ['a square-ish radius (rounded-md, rounded-lg, rounded-sm)', /\brounded-(?:sm|md|lg)\b/],
  ['a shadow utility', /\bshadow(?:-[a-z0-9]+)?\b/],
  ['a gradient', /(?<=[\s"'`])(?:bg-gradient-\S+|from-\S+|via-\S+|to-\S+)/],
  ['a hex colour', /#[0-9a-fA-F]{3,8}\b/],
  ['an arbitrary colour value', /\b(?:bg|text|border|ring|fill|stroke)-\[(?:#|rgb|hsl)/],
]

/** The leftovers found in a source: one line per find, naming the kind (never the text). */
function leftoversIn(source: string): string[] {
  // a comment may name an old thing to say what replaced it: only the code is read
  const code = source.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
  return LEFTOVERS.filter(([, re]) => re.test(code)).map(([what]) => what)
}

describe('the module, monitoring, switches and break-glass screens', () => {
  const files = Object.keys(SOURCES).sort()

  it('read a real set of files (a gate whose subject is empty is red)', () => {
    // the four folders hold 29 screens and pieces of screens today; the floor is under that, so a file or two may go without the gate losing its subject
    expect(files.length).toBeGreaterThanOrEqual(25)
    console.info(`reskin gate: read ${files.length} source files of the folders ${FOLDERS.join(', ')}; it does not read the tests, the fixtures or the copy catalogue`)
  })

  it('carry no colour name, surface name, edge name, radius, shadow, gradient or hex colour of the old design', () => {
    const found = files.flatMap((f) => leftoversIn(SOURCES[f] ?? '').map((what) => `${f}: ${what}`))
    expect(found).toEqual([])
  })

  it('paired control: the scan finds each kind of leftover in a source that holds it, and passes a source in the new vocabulary', () => {
    const old = [
      '<p className="text-fg-muted">x</p>',
      '<div className="bg-raised">x</div>',
      '<div className="border border-border">x</div>',
      '<div className="rounded-md">x</div>',
      '<div className="shadow-sm">x</div>',
      '<div className="bg-gradient-to-r">x</div>',
      '<div style={{ color: "#a88b5c" }}>x</div>',
      '<div className="bg-[#a88b5c]">x</div>',
    ]
    for (const src of old) expect(leftoversIn(src), src).not.toEqual([])
    expect(leftoversIn('<div className="rounded-card bg-surface p-card hairline-ring text-ink">x</div>')).toEqual([])
    // a comment that names an old thing is not code
    expect(leftoversIn('// was text-fg-muted\n/* rounded-md */\nconst a = 1')).toEqual([])
  })
})
