import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'

// The web dictionaries codemod (scripts/codemods/web-i18n, sweep S3) runs here so CI runs its
// tests. It is imported by a computed path: tsc checks it with its own tsconfig (it has no
// node_modules, and reads TypeScript from web/node_modules).

type EagerKeys = 'all' | ReadonlySet<string>
interface SplitResult {
  text: string | undefined
  files: { path: string; text: string }[]
  converted: string[]
  notes: string[]
}
interface IntlResult {
  text: string | undefined
  rewritten: string[]
  notes: string[]
}
interface Codemod {
  splitDictionaries(input: {
    path: string
    text: string
    messagesFile: string
    eager: (name: string) => EagerKeys
  }): SplitResult
  rewriteIntl(input: { path: string; text: string; formatFile: string }): IntlResult
  planEager(
    src: string,
    manifests: readonly string[],
  ): { keys(path: string, name: string): EagerKeys; notes: string[] }
}

// Vitest runs in web/.
const dir = join(process.cwd(), '..', 'scripts', 'codemods', 'web-i18n')
let codemod: Codemod

beforeAll(() => {
  // Node's own loader (it strips the types), not Vite's: the codemod is outside web/, which Vite
  // does not serve.
  const require = createRequire(join(process.cwd(), 'package.json'))
  const [split, intl, eager] = ['split.ts', 'intl.ts', 'eager.ts'].map((f) => require(join(dir, f)))
  codemod = { ...split, ...intl, ...eager } as Codemod
})

const SRC = '/w/src'
const MESSAGES = `${SRC}/i18n/messages.ts`
const FORMAT = `${SRC}/i18n/format.ts`
const none: EagerKeys = new Set<string>()

function split(path: string, text: string, eager: (name: string) => EagerKeys = () => none) {
  return codemod.splitDictionaries({ path, text, messagesFile: MESSAGES, eager })
}

const MODULE = `import { defineMessages } from '../../i18n/messages.ts'

// The module's texts.
export const messages = defineMessages({
  ru: {
    // Navigation.
    'nav.title': 'Деньги',
    'page.title': 'Транзакции «{n}»', // with a count
    'page.empty': \`Пусто\`,
  },
  en: {
    'nav.title': 'Money',
    'page.title': 'Transactions “{n}”',
    'page.empty': \`Empty\`,
  },
})

export const other = 1
`

describe('split', () => {
  it('moves Russian into a lazy locale file and keeps English byte for byte', () => {
    const r = split(`${SRC}/modules/money/i18n.ts`, MODULE)
    expect(r.notes).toEqual([])
    expect(r.converted).toEqual(['i18n.ts:4: messages, 3 keys, 3 lazy'])
    expect(r.text).toBe(`import { defineMessages } from '../../i18n/messages.ts'

// The module's texts.
export const messages = defineMessages({
en: {
    'nav.title': 'Money',
    'page.title': 'Transactions “{n}”',
    'page.empty': \`Empty\`,
  },
lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
})

export const other = 1
`)
    expect(r.files).toEqual([
      {
        path: `${SRC}/modules/money/i18n.ru.ts`,
        text: `import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts), loaded when Russian is first used.
export default {
    // Navigation.
    'nav.title': 'Деньги',
    'page.title': 'Транзакции «{n}»', // with a count
    'page.empty': \`Пусто\`,
} satisfies LocaleMessages<typeof messages>
`,
      },
    ])
  })

  it('changes nothing the second time', () => {
    const once = split(`${SRC}/modules/money/i18n.ts`, MODULE)
    const twice = split(`${SRC}/modules/money/i18n.ts`, once.text ?? '')
    expect(twice).toEqual({ text: undefined, files: [], converted: [], notes: [] })
  })

  it('bundles the navigation labels in a file of their own', () => {
    const r = split(`${SRC}/modules/money/i18n.ts`, MODULE, () => new Set(['nav.title', 'x']))
    expect(r.text).toContain(
      "eager: import.meta.glob('./i18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),",
    )
    expect(r.text).toContain(
      "lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' })",
    )
    expect(r.files.map((f) => f.path)).toEqual([
      `${SRC}/modules/money/i18n.nav.ru.ts`,
      `${SRC}/modules/money/i18n.ru.ts`,
    ])
    expect(r.files[0]?.text).toContain("'nav.title': 'Деньги'")
    expect(r.files[0]?.text).not.toContain('page.title')
    expect(r.files[1]?.text).not.toContain('nav.title')
    expect(r.converted).toEqual(['i18n.ts:4: messages, 3 keys, 1 eager, 2 lazy'])
  })

  it('bundles every locale of a shell dictionary', () => {
    const r = split(`${SRC}/app/nav/hubs.ts`, MODULE, () => 'all')
    expect(r.text).toContain(
      "eager: import.meta.glob('./hubs.[a-z][a-z].ts', { eager: true, import: 'default' }),",
    )
    expect(r.text).not.toContain('lazy:')
    expect(r.files.map((f) => f.path)).toEqual([`${SRC}/app/nav/hubs.ru.ts`])
    expect(r.files[0]?.text).toContain('// Russian of messages (hubs.ts), in the main bundle.')
  })

  it('exports a dictionary the locale file names, and names files per dictionary', () => {
    const text = `import { defineMessages as dm } from '../i18n/messages.ts'
const a = dm({ ru: { x: 'х' }, en: { x: 'x' } })
export const b = dm({ ru: { y: 'у' }, en: { y: 'y' } })
`
    const r = split(`${SRC}/ui/Thing.tsx`, text)
    expect(r.text).toContain('export const a = dm({')
    expect(r.text).toContain("lazy: import.meta.glob('./Thing.a.[a-z][a-z].ts'")
    expect(r.text).toContain("lazy: import.meta.glob('./Thing.b.[a-z][a-z].ts'")
    expect(r.files.map((f) => f.path)).toEqual([
      `${SRC}/ui/Thing.a.ru.ts`,
      `${SRC}/ui/Thing.b.ru.ts`,
    ])
    expect(r.files[0]?.text).toContain("import type { a } from './Thing.tsx'")
  })

  it('leaves alone what it does not fully understand', () => {
    const text = `import { defineMessages } from '../i18n/messages.ts'
const base = { a: 'а' }
export const spread = defineMessages({ ru: { ...base }, en: { a: 'a' } })
export const computed = defineMessages({ ru: { a: 'а' + 'б' }, en: { a: 'a' } })
export const inline = [defineMessages({ ru: { a: 'а' }, en: { a: 'a' } })]
export let mutable = defineMessages({ ru: { a: 'а' }, en: { a: 'a' } })
export const differs = defineMessages({ ru: { a: 'а' }, en: { b: 'b' } as never })
export const shape = defineMessages({ ru: { a: 'а' }, en: { a: 'a' }, de: { a: 'a' } } as never)
`
    const r = split(`${SRC}/x/i18n.ts`, text)
    expect(r.text).toBeUndefined()
    expect(r.files).toEqual([])
    expect(r.notes.map((n) => n.replace(/^i18n\.ts:\d+: left alone, /, ''))).toEqual([
      "ru has an entry that is not `key: 'text'` (...base)",
      'ru has the entry "a" is not a string literal',
      'it does not initialise a variable',
      'it is not a top-level const of its own',
      'ru or en is not an object literal',
      'its argument is not one object literal',
    ])
  })

  it('keeps a block comment over several lines with the entry whose line it starts on', () => {
    const text = `import { defineMessages } from '../i18n/messages.ts'
export const m = defineMessages({
  ru: {
    a: 'а', /* about a,
      over two lines */
    b: 'б', /* about b,
      also two */
    // after b
  },
  en: { a: 'a', b: 'b' },
})
`
    const r = split(`${SRC}/x/i18n.ts`, text, () => new Set(['a']))
    expect(r.notes).toEqual([])
    const body = (t: string) => t.slice(t.indexOf('export default {'), t.lastIndexOf('}') + 1)
    expect(r.files.map((f) => body(f.text))).toEqual([
      "export default {\n    a: 'а', /* about a,\n      over two lines */\n}",
      "export default {\n    b: 'б', /* about b,\n      also two */\n    // after b\n}",
    ])
  })

  it('lists a comment of the argument that no new text carries', () => {
    const text = `import { defineMessages } from '../i18n/messages.ts'
export const m = defineMessages({
  // English first
  en: { a: 'a' },
  // then Russian
  ru: { // the brace's line
    a: 'а',
  },
  // the end
})
`
    const r = split(`${SRC}/x/i18n.ts`, text)
    expect(r.text).toContain('// English first\nen: {')
    expect(r.notes).toEqual([
      'i18n.ts:2: a comment moved nowhere, check it: // then Russian',
      "i18n.ts:2: a comment moved nowhere, check it: // the brace's line",
      'i18n.ts:2: a comment moved nowhere, check it: // the end',
    ])
  })

  it('reads only defineMessages of web/src/i18n/messages.ts', () => {
    const text = `import { defineMessages } from './elsewhere.ts'
export const m = defineMessages({ ru: { a: 'а' }, en: { a: 'a' } })
`
    expect(split(`${SRC}/x/i18n.ts`, text).text).toBeUndefined()
  })
})

describe('intl', () => {
  function intl(text: string, path = `${SRC}/modules/x/Page.tsx`) {
    return codemod.rewriteIntl({ path, text, formatFile: FORMAT })
  }

  it('replaces the binary branches with format.ts helpers', () => {
    const r = intl(`import type { Locale } from '../../i18n/messages.ts'

const INTL: Record<Locale, string> = { ru: 'ru-RU', en: 'en-GB' }
const MAP = { en: 'en-GB', ru: 'ru-RU' } as const
export function f(locale: Locale, opts: { locale: string }, n: number, v: string) {
  const a = new Intl.DateTimeFormat(locale === 'ru' ? 'ru-RU' : 'en-GB', { month: 'short' })
  const b = new Intl.NumberFormat(opts.locale !== 'ru' ? 'en-GB' : 'ru-RU')
  const rule = new Intl.PluralRules(locale === 'ru' ? 'ru-RU' : 'en-GB').select(n)
  const c = locale === 'ru' ? v.replace('.', ',') : v
  return [INTL, MAP, a, b, rule, c]
}
`)
    expect(r.text).toBe(`import type { Locale } from '../../i18n/messages.ts'
import { INTL_LOCALE, intlLocale, localizeDecimal, pluralCategory } from '../../i18n/format.ts'

const INTL: Record<Locale, string> = INTL_LOCALE
const MAP = INTL_LOCALE
export function f(locale: Locale, opts: { locale: string }, n: number, v: string) {
  const a = new Intl.DateTimeFormat(intlLocale(locale), { month: 'short' })
  const b = new Intl.NumberFormat(intlLocale(opts.locale))
  const rule = pluralCategory(locale, n)
  const c = localizeDecimal(v, locale)
  return [INTL, MAP, a, b, rule, c]
}
`)
    expect(r.rewritten).toHaveLength(6)
  })

  it('keeps a branch that answers differently for other locales', () => {
    const text = `export const f = (locale: string, v: string) => [
  locale === 'en' ? 'en-GB' : 'ru-RU',
  locale === 'ru' ? v.replace('.', ',') : v.trim(),
  locale === 'ru' ? 'x' : 'y',
]
`
    const r = intl(text)
    expect(r.text).toBeUndefined()
    expect(r.notes).toHaveLength(2)
  })

  it('keeps an optional decimal: localizeDecimal(undefined) would throw', () => {
    const text = `export const f = (locale: string, v?: string, o?: { v: string }) => [
  locale === 'ru' ? v?.replace('.', ',') : v,
  locale === 'ru' ? o?.v.replace('.', ',') : o?.v,
]
`
    const r = intl(text)
    expect(r.text).toBeUndefined()
    expect(r.notes).toEqual([
      "x/Page.tsx:2: locale === 'ru' stays",
      "x/Page.tsx:3: locale === 'ru' stays",
    ])
  })

  it('adds the helpers to an existing import and leaves a name the file has', () => {
    const r = intl(`import { createFormatters, type Formatters } from '../../i18n/format.ts'

function intlLocale() {
  return 'mine'
}
export const f = (locale: string, n: number, fmt: Formatters) => [
  fmt,
  createFormatters,
  intlLocale,
  locale === 'ru' ? 'ru-RU' : 'en-GB',
  new Intl.PluralRules(locale === 'ru' ? 'ru-RU' : 'en-GB').select(n),
]
`)
    expect(r.text).toContain(
      "import { createFormatters, type Formatters, pluralCategory } from '../../i18n/format.ts'",
    )
    expect(r.text).toContain("locale === 'ru' ? 'ru-RU' : 'en-GB',")
    expect(r.text).toContain('pluralCategory(locale, n),')
    expect(r.notes).toEqual(['x/Page.tsx:10: left alone, the file has its own intlLocale'])
  })

  it('changes nothing the second time', () => {
    const once = intl(`export const f = (locale: string) => locale === 'ru' ? 'ru-RU' : 'en-GB'\n`)
    expect(once.text).toBeDefined()
    expect(intl(once.text ?? '').text).toBeUndefined()
  })
})

describe('eager plan', () => {
  let root: string
  beforeAll(() => {
    root = mkdtempSync(join(tmpdir(), 'web-i18n-'))
    const m = join(root, 'modules', 'money')
    mkdirSync(m, { recursive: true })
    mkdirSync(join(root, 'app'), { recursive: true })
    writeFileSync(
      join(m, 'index.ts'),
      `import { defineModule } from '../../app/module.ts'
import { messages } from './i18n.ts'
import { KINDS } from './kinds.ts'
export default defineModule({
  id: 'money',
  messages,
  navLabelKey: 'nav.title',
  tabs: [{ id: 'a', labelKey: 'tab.a', path: '/a' }, { id: 'b', labelKey: \`tab.\${'b'}\`, path: '/b' }],
  decisionKinds: KINDS,
})
`,
    )
    writeFileSync(join(m, 'kinds.ts'), `export const KINDS = { k: { titleKey: 'decision.k' } }\n`)
    writeFileSync(join(m, 'i18n.ts'), `export const messages = { never: 'page.only' }\n`)
  })
  afterAll(() => rmSync(root, { recursive: true, force: true }))

  it('takes the literals of a manifest and of the module files it imports', () => {
    const plan = codemod.planEager(root, [join(root, 'modules', 'money', 'index.ts')])
    const keys = plan.keys(join(root, 'modules', 'money', 'i18n.ts'), 'messages')
    expect(keys).not.toBe('all')
    expect([...(keys as ReadonlySet<string>)]).toEqual(
      expect.arrayContaining(['nav.title', 'tab.a', 'decision.k']),
    )
    expect([...(keys as ReadonlySet<string>)]).not.toContain('page.only')
    expect(plan.notes).toEqual([expect.stringContaining('is not a literal, that label stays lazy')])
  })

  it('bundles the shell, not the document viewer or a page', () => {
    const plan = codemod.planEager(root, [])
    expect(plan.keys(join(root, 'app', 'hubs.ts'), 'hubMessages')).toBe('all')
    expect(plan.keys(join(root, 'ui', 'kit', 'messages.ts'), 'kitMessages')).toBe('all')
    expect(plan.keys(join(root, 'ui', 'viewer', 'i18n.ts'), 'viewerMessages')).toEqual(new Set())
    expect(plan.keys(join(root, 'modules', 'tax', 'i18n.ts'), 'messages')).toEqual(new Set())
  })
})
