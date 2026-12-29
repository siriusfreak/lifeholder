import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// The style conventions (docs/development.md «Styles», owner decision fe-styling): the ui/ kit is
// global CSS, one stylesheet beside each component (ui/X.tsx imports './X.css'), its classes
// prefixed by the file (ui/kit/Field.css → .kit-field-*, ui/Drawer.css → .ui-drawer-*) so pages
// can lay kit parts out and no name collides with the v1 classes; modules write CSS Modules
// (Component.module.css beside the component). Both take every colour, length, weight, layer and
// duration from the tokens in styles/tokens.css.

// Vitest stubs CSS imports (even ?raw), so files are listed by the glob and read from disk.
const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8')
const moduleFiles = Object.keys(import.meta.glob('../**/*.module.css'))
// v1 stylesheets under ui/ that predate the kit conventions; the list only shrinks.
const LEGACY = new Set(['../ui/viewer/viewer.css'])
const kitFiles = Object.keys(import.meta.glob('../ui/**/*.css')).filter(
  (path) => !path.endsWith('.module.css') && !LEGACY.has(path),
)
const allCss = Object.keys(import.meta.glob('../**/*.css'))
const sourceFiles = Object.keys(import.meta.glob('../**/*.{ts,tsx}')).filter(
  (path) => !/\.(test|d)\.tsx?$/.test(path),
)
const uiSources = sourceFiles.filter((path) => path.startsWith('../ui/'))

// What counts as a raw value inside a declaration. 0 and ±1px (a hairline) are not raw; media and
// container queries are not scanned (a custom property cannot be used there, so their px are the
// breakpoints themselves). There is no allow-list: a size a component needs gets a token.
const COLOUR_NAMES =
  'white|black|red|green|blue|gr[ae]y|silver|orange|yellow|purple|pink|brown|navy|teal|maroon|' +
  'olive|lime|aqua|cyan|magenta|fuchsia|gold|indigo|violet|coral|salmon|crimson|tomato|beige|ivory'
const RAW: [string, RegExp][] = [
  ['px length', /(?<![\w.-])-?(?!0px\b|1px\b)\d*\.?\d+px\b/g],
  // The whole viewport (100vw, 100dvh) is not a size of the design.
  [
    'length',
    /(?<![\w.-])-?(?!100[dsl]?v[hw]\b)\d*\.?\d+(?:r?em|ch|ex|[dsl]?v(?:h|w|min|max)|cm|mm|in|pt|pc)\b/g,
  ],
  ['hex colour', /#[0-9a-fA-F]{3,8}\b/g],
  ['colour function', /\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(/g],
  [
    'named colour',
    new RegExp(
      `(?:^|;)\\s*(?:[\\w-]*colou?r|background|border[\\w-]*|outline|fill|stroke|[\\w-]*shadow)\\s*:[^;]*?(?<![\\w-])(?:${COLOUR_NAMES})(?![\\w-])`,
      'gi',
    ),
  ],
  ['duration', /(?<![\w.-])\d*\.?\d+m?s\b/g],
  ['z-index', /z-index:\s*-?\d+/g],
  ['font weight', /font-weight:\s*(?:\d+|bold|bolder|lighter|normal)\b/g],
]

// The declarations of every rule of a stylesheet, without comments, selectors or at-rule preludes.
// Nested rules (native CSS nesting, @media inside a rule) are separate blocks, and the declarations
// around them still count.
function blocks(css: string): string[] {
  const flat = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const out: string[] = []
  const stack: string[] = ['']
  for (const ch of flat) {
    if (ch === '{') {
      // The text since the last declaration end is this block's selector or prelude.
      const top = stack.pop() ?? ''
      const cut = Math.max(top.lastIndexOf(';'), -1)
      stack.push(top.slice(0, cut + 1), '')
    } else if (ch === '}') {
      out.push(stack.pop() ?? '')
      if (stack.length === 0) stack.push('')
    } else {
      stack[stack.length - 1] += ch
    }
  }
  return out
}

function rawValues(css: string): string[] {
  const out: string[] = []
  for (const body of blocks(css)) {
    for (const [kind, re] of RAW) {
      for (const m of body.matchAll(re)) out.push(`${kind}: ${m[0].trim()}`)
    }
  }
  return out
}

// Classes a stylesheet defines: every .name in a selector (the text before each {).
function definedClasses(css: string): Set<string> {
  const flat = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const out = new Set<string>()
  for (const m of flat.matchAll(/([^{};]*)\{/g)) {
    const selector = m[1] ?? ''
    if (selector.trim().startsWith('@')) continue
    for (const c of selector.matchAll(/\.(-?[_a-zA-Z][\w-]*)/g)) out.add(c[1] ?? '')
  }
  return out
}

// import s from './X.module.css' → { binding: 's', path: './X.module.css' }.
function moduleImports(src: string): { binding: string; path: string }[] {
  return [...src.matchAll(/^import\s+(\w+)\s+from\s+'([^']+\.module\.css)'/gm)].map((m) => ({
    binding: m[1] ?? '',
    path: m[2] ?? '',
  }))
}

const resolve = (from: string, rel: string) => new URL(rel, new URL(from, 'file:///x/')).pathname

const kebab = (name: string) => name.replace(/(?<=[a-z0-9])([A-Z])/g, '-$1').toLowerCase()

// ui/kit/DatePicker.css → kit-date-picker; ui/Drawer.css → ui-drawer.
function prefixOf(path: string): string {
  const name = kebab(
    path
      .split('/')
      .pop()
      ?.replace(/\.css$/, '') ?? '',
  )
  return path.startsWith('../ui/kit/') ? `kit-${name}` : `ui-${name}`
}

describe('kit stylesheets', () => {
  it('take colours, lengths, weights, layers and durations from the tokens', () => {
    expect(kitFiles.length, 'the glob finds the kit stylesheets').toBeGreaterThan(0)
    const over = kitFiles
      .filter((path) => rawValues(read(path)).length > 0)
      .map((path) => `${path}: ${rawValues(read(path)).join(', ')}`)
    expect(over, 'raw values in a kit stylesheet; use a token from styles/tokens.css').toEqual([])
  })

  it('sit next to the component that imports them', () => {
    const imported = new Set<string>()
    for (const path of uiSources) {
      for (const m of read(path).matchAll(/^import\s+'(\.\/[^']+\.css)'/gm)) {
        imported.add(resolve(path, m[1] ?? ''))
      }
    }
    const orphans = kitFiles.filter((path) => !imported.has(resolve('.', path)))
    expect(orphans, 'a kit stylesheet no component beside it imports').toEqual([])
  })

  it('prefix every class with the file and use every class they define', () => {
    const ui = uiSources.map(read).join('\n')
    const report: string[] = []
    for (const path of kitFiles) {
      const prefix = prefixOf(path)
      for (const c of definedClasses(read(path))) {
        if (c !== prefix && !c.startsWith(`${prefix}-`))
          report.push(`${path}: .${c} lacks ${prefix}-`)
        if (!new RegExp(`(?<![\\w-])${c}(?![\\w-])`).test(ui))
          report.push(`${path}: .${c} is never used`)
      }
    }
    expect(report).toEqual([])
  })

  it('leave pages only kit classes that exist', () => {
    // A page may lay a kit part out (.money-page .ui-tab-bar-tabs); a renamed or removed part
    // must not leave its rule behind silently.
    const kitClasses = new Set(kitFiles.flatMap((path) => [...definedClasses(read(path))]))
    const ui = uiSources.map(read).join('\n')
    const stale: string[] = []
    for (const path of allCss) {
      if (kitFiles.includes(path)) continue
      for (const c of definedClasses(read(path))) {
        if (!/^(kit|ui)-/.test(c)) continue
        const used = new RegExp(`(?<![\\w-])${c}(?![\\w-])`).test(ui)
        if (!kitClasses.has(c) && !used) stale.push(`${path}: .${c}`)
      }
    }
    expect(stale).toEqual([])
  })
})

describe('CSS Modules', () => {
  it('counts raw values, not tokens', () => {
    expect(
      rawValues(`
        /* 12px in a comment */
        @media (max-width: 619px) { .a { padding: var(--space-2); } }
        .b { margin: 0 1px -1px; border: 1px solid var(--line); gap: calc(var(--space-2) + 2px); }
        .c { color: #fff; background: rgb(0 0 0 / 0.2); transition: color 120ms; z-index: 3; }
        .d { font-weight: 600; width: 10em; max-height: 70vh; line-height: 1.5; }
        .e { margin: -12px; width: 64rem; font-weight: bold; color: white; }
        .f { padding: 12px; &:hover { color: var(--text); } border-color: red; }
        .g { width: var(--w-120px); background: var(--surface); outline-color: transparent; }
        .h { @media (max-width: 560px) { gap: var(--space-2); } width: 100vw; height: 100dvh; }
      `),
    ).toEqual([
      'px length: 2px',
      'hex colour: #fff',
      'colour function: rgb(',
      'duration: 120ms',
      'z-index: z-index: 3',
      'length: 10em',
      'length: 70vh',
      'font weight: font-weight: 600',
      'px length: -12px',
      'length: 64rem',
      'named colour: ; color: white',
      'font weight: font-weight: bold',
      // The declarations around a nested rule count too.
      'px length: 12px',
      'named colour: ; border-color: red',
    ])
  })

  it('take colours, lengths, weights, layers and durations from the tokens', () => {
    const over = moduleFiles
      .filter((path) => rawValues(read(path)).length > 0)
      .map((path) => `${path}: ${rawValues(read(path)).join(', ')}`)
    expect(over, 'raw values in a CSS Module; use a token from styles/tokens.css').toEqual([])
  })

  it('sit next to the component that imports them', () => {
    const imported = new Set<string>()
    for (const path of sourceFiles) {
      for (const imp of moduleImports(read(path))) {
        expect(imp.path, `${path} imports ${imp.path} from another folder`).toMatch(
          /^\.\/[^/]+\.module\.css$/,
        )
        imported.add(resolve(path, imp.path))
      }
    }
    const orphans = moduleFiles.filter((path) => !imported.has(resolve('.', path)))
    expect(orphans, 'a CSS Module nobody imports').toEqual([])
  })

  it('define every class their component uses and use every class they define', () => {
    const report: string[] = []
    const used = new Map<string, Set<string>>()
    for (const path of sourceFiles) {
      const src = read(path)
      for (const imp of moduleImports(src)) {
        const file = resolve(path, imp.path)
        const names = used.get(file) ?? new Set<string>()
        for (const m of src.matchAll(new RegExp(`\\b${imp.binding}\\.(\\w+)`, 'g'))) {
          names.add(m[1] ?? '')
        }
        used.set(file, names)
      }
    }
    for (const path of moduleFiles) {
      const file = resolve('.', path)
      const defined = definedClasses(read(path))
      const names = used.get(file) ?? new Set<string>()
      for (const c of defined) if (!names.has(c)) report.push(`${path}: .${c} is never used`)
      for (const c of names) if (!defined.has(c)) report.push(`${path}: .${c} is not defined`)
      for (const c of defined) {
        if (!/^[a-z][a-zA-Z0-9]*$/.test(c)) report.push(`${path}: .${c} is not camelCase`)
      }
    }
    expect(report).toEqual([])
  })
})
