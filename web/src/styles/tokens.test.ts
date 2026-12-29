import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// Vitest stubs CSS imports (even ?raw), so the stylesheet is read from disk (vitest runs in web/; a
// `new URL(…, import.meta.url)` of a stylesheet the app imports is rewritten to a served path).
const css = readFileSync('src/styles/tokens.css', 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')

// The body of the first rule whose selector list is exactly `selector` (whitespace-insensitive).
function block(selector: string): string {
  const want = selector.replace(/\s+/g, '')
  for (const m of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    if ((m[1] ?? '').replace(/\s+/g, '') === want) return m[2] ?? ''
  }
  return ''
}
const decls = (body: string) =>
  new Map(
    [...body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)].map((m) => [m[1] ?? '', (m[2] ?? '').trim()]),
  )

const light = decls(block(':root, [data-theme="light"]'))
const systemDark = decls(block(':root:not([data-theme="light"])'))
const dark = decls(block('[data-theme="dark"]'))
const derived = decls(block(':root, [data-theme]'))
const scales = decls(block(':root'))

// A theme as the browser sees it on a themed element: its palette plus the derived tokens, with
// every var() followed to a literal value.
function resolver(palette: Map<string, string>) {
  const all = new Map([...palette, ...derived])
  const resolve = (name: string, seen: string[] = []): string => {
    const raw = all.get(name)
    if (raw === undefined) throw new Error(`${name} is not defined (via ${seen.join(' > ')})`)
    if (seen.includes(name)) throw new Error(`${name} refers to itself`)
    const ref = raw.match(/^var\((--[\w-]+)\)$/)?.[1]
    return ref ? resolve(ref, [...seen, name]) : raw
  }
  return resolve
}
const themes = { light: resolver(light), dark: resolver(dark) }

// WCAG 2.x relative luminance and contrast ratio of two #rrggbb colours.
function luminance(hex: string): number {
  const channel = (i: number) => {
    const c = Number.parseInt(hex.slice(1 + 2 * i, 3 + 2 * i), 16) / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * channel(0) + 0.7152 * channel(1) + 0.0722 * channel(2)
}
function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return ((hi ?? 0) + 0.05) / ((lo ?? 0) + 0.05)
}

const surfaces = ['canvas', 'sidebar', 'surface', 'surface-2', 'surface-3', 'hover', 'selected']
// The v1 names are aliases, listed too so a later edit that points one elsewhere is checked.
const legacySurfaces = [
  'bg',
  'surface-sunken',
  'surface-muted',
  'surface-hover',
  'seg-bg',
  'row-selected',
]
const textTiers = ['text', 'text-2', 'text-3', 'text-4', 'accent', 'text-muted', 'text-faint']
const statuses = ['ok', 'warn', 'danger', 'info', 'private', 'agent']

// [foreground, background]; text needs 4.5:1 (WCAG 1.4.3), the pairs of the v2 design system's contrast check
// plus the v1 names, the risk class and the actor chip.
const textPairs: [string, string][] = [
  ...textTiers.flatMap((fg) =>
    [...surfaces, ...legacySurfaces].map((bg): [string, string] => [fg, bg]),
  ),
  ...statuses.flatMap((s): [string, string][] => [
    [s, `${s}-bg`],
    [s, 'surface'],
  ]),
  ...['surface', 'surface-2', 'canvas', 'selected'].map((bg): [string, string] => ['positive', bg]),
  ['danger', 'surface-2'],
  ['accent', 'accent-soft'],
  ['text', 'accent-soft'],
  ['text-2', 'accent-soft'],
  ['text-3', 'accent-soft'],
  ['text-2', 'neutral-bg'],
  ['on-accent', 'accent-solid'],
  ['on-accent', 'accent'],
  ['on-danger', 'danger-solid'],
  ['inverse-text', 'inverse-bg'],
  ['inverse-2', 'inverse-bg'],
  ['inverse-accent', 'inverse-bg'],
  ['inverse-text', 'inverse-btn'],
  ['inverse-2', 'inverse-btn'],
  ['text-2', 'diff-old-bg'],
  ['text', 'diff-new-bg'],
  ['text-3', 'diff-old-bg'],
  ['text', 'agent-bg'],
  ['text-3', 'agent-bg'],
  ['text-2', 'private-bg'],
  ['text-3', 'surface-2'],
  ['amber-text', 'amber-bg'],
  ['red-text', 'red-bg'],
  ['blue-text', 'blue-bg'],
  ['text-on-accent', 'accent-solid'],
  ['risk-neutral-fg', 'risk-neutral-bg'],
  ['risk-c1-fg', 'risk-c1-bg'],
  ['risk-c2-fg', 'risk-c2-bg'],
  ['risk-c3-fg', 'risk-c3-bg'],
  ['risk-x-fg', 'risk-x-bg'],
  ['actor-human-fg', 'actor-human-bg'],
  ['actor-human-b-fg', 'actor-human-b-bg'],
  ['actor-agent-fg', 'actor-agent-bg'],
  ['actor-rule-fg', 'actor-rule-bg'],
]
// Non-text UI (field borders, faint icons, switches, dots) needs 3:1 (WCAG 1.4.11).
const uiPairs: [string, string][] = [
  ...['surface', 'surface-2', 'canvas'].flatMap((bg): [string, string][] => [
    ['field-border', bg],
    ['icon-faint', bg],
  ]),
  ['accent-solid', 'surface'],
  ['accent-solid', 'canvas'],
  ['danger-dot', 'surface'],
  ['agent-dot', 'agent-bg'],
  ['risk-c3-border', 'risk-c3-bg'],
]

describe('design tokens v2', () => {
  it('has the light, system dark, explicit dark and derived blocks', () => {
    for (const map of [light, systemDark, dark])
      expect(map.get('--canvas')).toMatch(/^#[0-9a-f]{6}$/)
    expect(derived.get('--bg')).toBe('var(--canvas)')
  })

  it('gives the system dark preference the same palette as the explicit dark choice', () => {
    expect(Object.fromEntries(systemDark)).toEqual(Object.fromEntries(dark))
  })

  it('defines every palette token in both themes', () => {
    expect([...dark.keys()].sort()).toEqual([...light.keys()].sort())
  })

  it('keeps the derived block to var() aliases, so a themed wrapper recolours them', () => {
    const literal = [...derived].filter(([, v]) => !/^var\(--[\w-]+\)$/.test(v))
    expect(literal).toEqual([])
    for (const theme of Object.values(themes)) for (const name of derived.keys()) theme(name)
  })

  describe.each(Object.entries(themes))('%s theme', (_, resolve) => {
    it.each(textPairs)('%s on %s reads at 4.5:1', (fg, bg) => {
      expect(contrast(resolve(`--${fg}`), resolve(`--${bg}`))).toBeGreaterThanOrEqual(4.5)
    })
    it.each(uiPairs)('%s on %s stands out at 3:1', (fg, bg) => {
      expect(contrast(resolve(`--${fg}`), resolve(`--${bg}`))).toBeGreaterThanOrEqual(3)
    })
  })

  it('has the type, spacing, radius and stacking scales', () => {
    const px = (name: string) => Number(scales.get(name)?.match(/^(\d+)px$/)?.[1])
    const ascending = (xs: number[]) => xs.every((x, i) => i === 0 || x > (xs[i - 1] ?? 0))
    const sizes = ['xs', 'sm', 'base', 'md', 'lg', 'xl', '2xl', '3xl']
    expect(ascending(sizes.map((s) => px(`--fs-${s}`)))).toBe(true)
    for (const s of sizes) expect(px(`--lh-${s}`)).toBeGreaterThanOrEqual(px(`--fs-${s}`))
    expect(ascending([0, 1, 2, 3, 4, 5, 6, 7, 8, 9].map((i) => px(`--space-${i}`)))).toBe(true)
    expect(
      ascending(['xs', 'sm', '', 'card', 'sheet'].map((r) => px(r ? `--radius-${r}` : '--radius'))),
    ).toBe(true)
    const z = [
      'base',
      'sticky',
      'header',
      'bulk',
      'scrim',
      'drawer',
      'popover',
      'dialog-scrim',
      'dialog',
      'toast',
      'tooltip',
    ]
    expect(ascending(z.map((n) => Number(scales.get(`--z-${n}`))))).toBe(true)
    expect(scales.get('--content-max')).toMatch(/^\d+px$/)
  })

  it('switches density and keeps 44px controls on touch', () => {
    expect(px(decls(block('[data-density="compact"]')), '--row-h')).toBeLessThan(
      px(scales, '--row-h'),
    )
    expect(px(decls(block('[data-touch]')), '--ctl-h')).toBe(44)
    expect(css).toMatch(
      /@media \(pointer: coarse\) \{\s*:root,\s*\[data-density="compact"\] \{[^}]*--ctl-h: 44px;/,
    )
  })
})

function px(map: Map<string, string>, name: string): number {
  return Number(map.get(name)?.match(/^(\d+)px$/)?.[1])
}
