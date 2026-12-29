import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// Every class a component names in a className string must be styled by some stylesheet: a typo,
// a name no kit has («btn primary», «notice warn», «input») or a hook nobody styles renders as
// nothing without any other sign. The scan is static and heuristic: it reads the string literals
// inside className / *ClassName attributes, skips the parts of template literals glued to an
// interpolation (`chip-${tone}`), and skips literals that are compared or passed to a call
// (`kind === 'paid'`, `s.endsWith('order')`): those are values, not classes. A class built
// entirely at runtime (a lookup table of tones) is not seen.

// Vitest stubs CSS imports (even ?raw), so files are listed by the glob and read from disk.
const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8')
// CSS Modules (*.module.css) are left out: their classes are local to the component that imports
// them and are checked by stylesheets.test.ts instead.
const cssFiles = Object.keys(import.meta.glob('../**/*.css')).filter(
  (path) => !path.endsWith('.module.css'),
)
const sourceFiles = Object.keys(import.meta.glob('../**/*.{ts,tsx}')).filter(
  (path) => !/\.test\.tsx?$/.test(path),
)

// Classes that are named on purpose without a rule of their own.
const ALLOWED = new Set<string>([])

// app/calm.css blurs amounts in privacy mode by attribute selectors on the class suffix.
const PRIVACY_SUFFIX = /-(amount|amt)$/

function definedClasses(): Set<string> {
  const out = new Set<string>()
  for (const path of cssFiles) {
    const css = read(path).replace(/\/\*[\s\S]*?\*\//g, '')
    // Selector text runs from the previous {, } or ; up to the next {.
    for (const m of css.matchAll(/([^{};]*)\{/g)) {
      for (const c of (m[1] ?? '').matchAll(/\.(-?[_a-zA-Z][\w-]*)/g)) out.add(c[1] ?? '')
    }
  }
  return out
}

type Literal = {
  text: string
  // The literal's first / last word touches an interpolation and is only part of a class name.
  glued: [boolean, boolean]
  // Code just before and after a quoted literal, to tell values from classes.
  before: string
  after: string
}

// Reads the JS expression that starts at src[i] (just after its opening brace) up to the matching
// closing brace, collecting the string literals in it, those in nested interpolations included.
// Returns the index after the closing brace.
function scanExpression(src: string, start: number, out: Literal[]): number {
  let i = start
  let depth = 0
  let code = ''
  while (i < src.length) {
    const ch = src[i]
    if (ch === "'" || ch === '"') {
      let j = i + 1
      while (j < src.length && src[j] !== ch) j += src[j] === '\\' ? 2 : 1
      out.push({
        text: src.slice(i + 1, j),
        glued: [false, false],
        before: code.slice(-12),
        after: src.slice(j + 1, j + 9),
      })
      code += '""'
      i = j + 1
      continue
    }
    if (ch === '`') {
      let j = i + 1
      let chunk = ''
      let gluedLeft = false
      while (j < src.length && src[j] !== '`') {
        if (src[j] === '\\') {
          chunk += src.slice(j, j + 2)
          j += 2
        } else if (src[j] === '$' && src[j + 1] === '{') {
          out.push({ text: chunk, glued: [gluedLeft, true], before: '', after: '' })
          chunk = ''
          j = scanExpression(src, j + 2, out)
          gluedLeft = true
        } else {
          chunk += src[j]
          j++
        }
      }
      out.push({ text: chunk, glued: [gluedLeft, false], before: '', after: '' })
      code += '``'
      i = j + 1
      continue
    }
    if (ch === '{') depth++
    if (ch === '}') {
      if (depth === 0) return i + 1
      depth--
    }
    code += ch
    i++
  }
  return i
}

const TOKEN = /^-?[_a-zA-Z][\w-]*$/
const COMPARED_BEFORE = /([=!]==?|\w\(|\[)\s*$/
const COMPARED_AFTER = /^\s*([=!]==?|\])/

function usedClasses(src: string): string[] {
  const used: string[] = []
  for (const m of src.matchAll(/\b(?:className|[a-z]\w*ClassName)=(?:"([^"]*)"|\{)/g)) {
    if (m[1] !== undefined) {
      used.push(...m[1].split(/\s+/).filter((t) => TOKEN.test(t)))
      continue
    }
    const literals: Literal[] = []
    scanExpression(src, (m.index ?? 0) + m[0].length, literals)
    for (const lit of literals) {
      if (COMPARED_BEFORE.test(lit.before) || COMPARED_AFTER.test(lit.after)) continue
      const words = lit.text.split(/(\s+)/)
      words.forEach((w, k) => {
        if (!TOKEN.test(w)) return
        if (k === 0 && lit.glued[0]) return
        if (k === words.length - 1 && lit.glued[1]) return
        used.push(w)
      })
    }
  }
  return used
}

describe('class names', () => {
  it('reads static, conditional and template className strings', () => {
    const src = [
      '<a className="btn pri" />',
      "<b className={on ? 'nav-pin on' : 'nav-pin'} />",
      `<c className={\`chip \${tone === 'warn' ? 'amber' : ''} x-\${kind} y\`} />`,
      `<d className={\`chip \${s.endsWith('order') ? 'red' : TONE['paid']}\`} />`,
      '<e headingClassName="card-title" />',
    ].join('\n')
    expect(usedClasses(src).sort()).toEqual(
      [
        'amber',
        'btn',
        'card-title',
        'chip',
        'chip',
        'nav-pin',
        'nav-pin',
        'on',
        'pri',
        'red',
        'y',
      ].sort(),
    )
  })

  it('names no class that no stylesheet defines', () => {
    const defined = definedClasses()
    const missing = new Map<string, Set<string>>()
    for (const path of sourceFiles) {
      for (const cls of usedClasses(read(path))) {
        if (defined.has(cls) || ALLOWED.has(cls) || PRIVACY_SUFFIX.test(cls)) continue
        const where = missing.get(cls) ?? new Set<string>()
        where.add(path)
        missing.set(cls, where)
      }
    }
    const report = [...missing].map(([cls, where]) => `${cls}: ${[...where].join(', ')}`).sort()
    expect(report).toEqual([])
  })

  it('allows only classes that are still named and still have no rule', () => {
    const defined = definedClasses()
    const named = new Set(sourceFiles.flatMap((path) => usedClasses(read(path))))
    for (const cls of ALLOWED) {
      expect(named.has(cls), `${cls} is named somewhere`).toBe(true)
      expect(defined.has(cls), `${cls} has a rule now; drop it from ALLOWED`).toBe(false)
    }
  })
})
