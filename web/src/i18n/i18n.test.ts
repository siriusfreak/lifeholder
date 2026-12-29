import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { beforeAll, describe, expect, it } from 'vitest'
import { moduleTabs } from '../app/module.ts'
import { modules } from '../modules/registry.ts'
import { isDictionary, preload, registeredDictionaries } from './dictionaries.ts'
import { errorMessages } from './errors.ts'
import { createFormatters } from './format.ts'
import { detectLocale } from './I18nProvider.tsx'
import { LOCALES, localeOfFile, REFERENCE_LOCALE } from './locales.ts'
import {
  defineMessages,
  interpolate,
  isLocale,
  type LocaleMessages,
  type Messages,
  translate,
} from './messages.ts'
import { shellMessages } from './shell.ts'

// Compile-time parity of the {ru, en} shape: these calls must keep failing to type-check (tsc
// runs over test files too).
// @ts-expect-error missing key "b" in en
defineMessages({ ru: { a: 'а', b: 'б' }, en: { a: 'a' } })
// @ts-expect-error extra key "z" in en
defineMessages({ ru: { a: 'а' }, en: { a: 'a', z: 'z' } })
// A locale file of the per-locale shape names only English's keys.
const typed = defineMessages({ en: { a: 'a', b: 'b' } })
// @ts-expect-error a key English does not have
;({ a: 'а', z: 'з' }) satisfies LocaleMessages<typeof typed>
;({ a: 'а' }) satisfies LocaleMessages<typeof typed>

// Every source file of web/src that defines a dictionary (tests and stories make their own).
const SRC = 'src'
const files = readdirSync(SRC, { recursive: true, encoding: 'utf8' })
  .map((f) => join(SRC, f).split('\\').join('/'))
  .filter((f) => /\.tsx?$/.test(f) && !/\.(test|stories)\.tsx?$|\.d\.ts$/.test(f))
  .filter((f) => !/^src\/(gen|api\/gen|test)\//.test(f))
const sources = files.filter(
  (f) => localeOfFile(f) === undefined && readFileSync(f, 'utf8').includes('defineMessages('),
)
const localeFiles = files.filter((f) => localeOfFile(f) !== undefined)
const loaders = import.meta.glob<Record<string, unknown>>([
  '/src/**/*.{ts,tsx}',
  '!/src/**/*.{test,stories}.{ts,tsx}',
  '!/src/{gen,api/gen,test}/**',
  '!/src/**/*.[a-z][a-z].ts',
])

const placeholders = (s: string) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort()

function isOldShape(v: unknown): v is Messages {
  if (v === null || typeof v !== 'object' || isDictionary(v)) return false
  const keys = Object.keys(v).sort().join()
  return keys === 'en,ru' && Object.values(v).every((d) => d !== null && typeof d === 'object')
}

const found: [string, Messages][] = []

beforeAll(async () => {
  for (const f of sources) {
    const load = loaders[`/${f}`]
    if (!load) throw new Error(`no loader for ${f}`)
    const mod = await load()
    for (const [name, value] of Object.entries(mod)) {
      if (isDictionary(value as object) || isOldShape(value))
        found.push([`${f}#${name}`, value as Messages])
    }
  }
  await preload()
}, 60_000)

describe('dictionaries', () => {
  it('finds the dictionaries of web/src', () => {
    // A dictionary a component keeps to itself is checked by its type (the {ru, en} shape) or
    // exported by the codemod (the per-locale shape, whose locale files name it).
    expect(sources.length).toBeGreaterThan(80)
    expect(found.length).toBeGreaterThan(80)
    expect(found.map(([n]) => n)).toContain('src/i18n/shell.ts#shellMessages')
  })

  it('{ru, en}: the same non-empty keys and placeholders', () => {
    for (const [name, dict] of found) {
      if (isDictionary(dict)) continue
      const ru = Object.keys(dict.ru).sort()
      expect(Object.keys(dict.en).sort(), name).toEqual(ru)
      for (const k of ru) {
        expect(dict.ru[k]?.trim(), `${name} ru.${k}`).not.toBe('')
        expect(dict.en[k]?.trim(), `${name} en.${k}`).not.toBe('')
        expect(placeholders(dict.ru[k] ?? ''), `${name} ${k}`).toEqual(
          placeholders(dict.en[k] ?? ''),
        )
      }
    }
  })

  it('per locale: English complete, Russian complete, every text with its placeholders', () => {
    const coverage: string[] = []
    for (const r of registeredDictionaries()) {
      const name = found.find(([, d]) => d === r.dictionary)?.[0] ?? Object.keys(r.en)[0]
      const keys = Object.keys(r.en)
      for (const k of keys) expect(r.en[k]?.trim(), `${name} en.${k}`).not.toBe('')
      expect(r.failed, `${name}: locale files that did not load`).toEqual([])
      expect(Object.fromEntries(r.stale), `${name}: keys English does not have`).toEqual({})
      const locales = new Set([...r.eager.keys(), ...r.lazyLocales])
      for (const locale of locales) {
        const eager = r.eager.get(locale) ?? {}
        const lazy = r.lazy.get(locale) ?? {}
        const twice = Object.keys(eager).filter((k) => Object.hasOwn(lazy, k))
        expect(twice, `${name} ${locale}: keys in both locale files`).toEqual([])
        const all = { ...eager, ...lazy }
        for (const [k, v] of Object.entries(all)) {
          expect(v.trim(), `${name} ${locale}.${k}`).not.toBe('')
          expect(placeholders(v), `${name} ${locale}.${k}`).toEqual(placeholders(r.en[k] ?? ''))
        }
        const missing = keys.filter((k) => !Object.hasOwn(all, k))
        // Russian is maintained (ADR 0009 §6): complete; other locales are reported.
        if (locale === 'ru') expect(missing, `${name}: keys Russian lacks`).toEqual([])
        else coverage.push(`${locale} ${name}: ${keys.length - missing.length}/${keys.length}`)
      }
    }
    if (coverage.length > 0) console.info(`locale coverage:\n  ${coverage.join('\n  ')}`)
  })

  it('every locale file belongs to a dictionary that globs it', () => {
    for (const f of localeFiles) {
      const stem = f.replace(/\.[a-z]{2,3}(-[A-Z]{2})?\.ts$/, '')
      const glob = `'./${stem.split('/').pop()}.[a-z][a-z].ts'`
      // i18n.nav.ru.ts is read by i18n.ts; systemI18n.kindNames.ru.ts by systemI18n.ts.
      const parts = stem.split('.')
      const owners = parts
        .map((_, i) => parts.slice(0, parts.length - i).join('.'))
        .flatMap((b) => [`${b}.ts`, `${b}.tsx`])
        .filter((s) => files.includes(s))
      const reads = owners.some((s) => readFileSync(s, 'utf8').includes(glob))
      expect(reads, `${f}: no dictionary next to it globs ${glob}`).toBe(true)
    }
  })
})

describe('module manifests', () => {
  it('every navigation and tab label exists in English', () => {
    for (const m of modules) {
      expect(m.messages.en[m.navLabelKey], m.id).toBeTruthy()
      for (const tab of moduleTabs(m)) expect(m.messages.en[tab.labelKey], tab.path).toBeTruthy()
    }
  })

  it('every label the shell shows before a page loads is bundled in every locale', () => {
    // A label in a lazy locale file would read English in the sidebar until the module's page
    // has been opened.
    for (const m of modules) {
      const r = registeredDictionaries().find((d) => d.dictionary === m.messages)
      if (!r) continue
      const labels = [
        m.navLabelKey,
        ...moduleTabs(m).map((t) => t.labelKey),
        ...Object.values(m.decisionKinds ?? {}).map((k) => k.titleKey),
      ]
      for (const locale of r.lazyLocales) {
        const eager = r.eager.get(locale) ?? {}
        expect(
          labels.filter((k) => !Object.hasOwn(eager, k)),
          `${m.id} ${locale}`,
        ).toEqual([])
      }
    }
  })
})

describe('the per-locale shape', () => {
  it('reads the bundled locale at once and English for the rest', async () => {
    let load!: () => void
    const ru = new Promise<Record<string, string>>((resolve) => {
      load = () => resolve({ 'page.title': 'Страница' })
    })
    const m = defineMessages({
      en: { 'nav.title': 'Money', 'page.title': 'Page', 'page.sub': 'Sub' },
      eager: { './x.nav.ru.ts': { 'nav.title': 'Деньги' } },
      lazy: { './x.ru.ts': () => ru },
    })
    expect(m.en['page.title']).toBe('Page')
    expect(translate(m, 'ru', 'nav.title')).toBe('Деньги')
    expect(translate(m, 'ru', 'page.title')).toBe('Page')
    expect(m.ru['page.title']).toBe('Page')
    load()
    await preload('ru')
    expect(translate(m, 'ru', 'page.title')).toBe('Страница')
    expect(m.ru['page.title']).toBe('Страница')
    // A key the locale lacks reads English, never the key.
    expect(translate(m, 'ru', 'page.sub')).toBe('Sub')
    expect(Object.keys(m.ru).sort()).toEqual(Object.keys(m.en).sort())
  })

  it('reads English when a locale file fails to load', async () => {
    const warn = console.warn
    console.warn = () => {}
    try {
      const m = defineMessages({
        en: { a: 'A' },
        lazy: { './y.ru.ts': () => Promise.reject(new Error('gone')) },
      })
      await preload('ru')
      expect(translate(m, 'ru', 'a')).toBe('A')
    } finally {
      console.warn = warn
    }
  })

  it('the shell and the error texts are bundled in every locale', () => {
    for (const dict of [shellMessages, errorMessages]) {
      const r = registeredDictionaries().find((d) => d.dictionary === dict)
      expect(r?.lazyLocales).toEqual([])
      for (const locale of LOCALES) {
        if (locale === REFERENCE_LOCALE) continue
        expect(Object.keys(r?.eager.get(locale) ?? {}).sort()).toEqual(Object.keys(dict.en).sort())
      }
    }
  })
})

describe('interpolate / translate', () => {
  it('replaces known placeholders and keeps unknown ones', () => {
    expect(interpolate('{a} и {b}', { a: 1 })).toBe('1 и {b}')
    expect(interpolate('plain')).toBe('plain')
  })

  it('translates per locale', () => {
    const m = defineMessages({ ru: { hi: 'Привет, {n}' }, en: { hi: 'Hi, {n}' } })
    expect(translate(m, 'ru', 'hi', { n: 'Вера' })).toBe('Привет, Вера')
    expect(translate(m, 'en', 'hi', { n: 'Vera' })).toBe('Hi, Vera')
  })

  it('validates locales', () => {
    expect(isLocale('ru')).toBe(true)
    expect(isLocale('de')).toBe(true)
    expect(isLocale('nl')).toBe(false)
  })

  it('reads the locale of a locale file', () => {
    expect(localeOfFile('./i18n.ru.ts')).toBe('ru')
    expect(localeOfFile('./i18n.nav.de.ts')).toBe('de')
    expect(localeOfFile('./i18n.ts')).toBeUndefined()
    expect(localeOfFile('./i18n.test.ts')).toBeUndefined()
  })
})

describe('detectLocale', () => {
  const cases: [string[], string][] = [
    [['ru-RU', 'en'], 'ru'],
    [['de-DE', 'en-US'], 'de'],
    [['de-DE'], 'de'],
    [['nl-NL', 'en-US'], 'en'],
    [['en-GB', 'ru'], 'en'],
    // English is the fallback: a browser in neither language, or one that reports none.
    [['uk-UA', 'pl'], 'en'],
    [[], 'en'],
  ]
  for (const [languages, want] of cases) {
    it(`${languages.join(',')} -> ${want}`, () => {
      expect(detectLocale({ languages, language: languages[0] ?? '' })).toBe(want)
    })
  }

  it('prefers the stored choice', () => {
    localStorage.setItem('lh.locale', 'ru')
    expect(detectLocale({ languages: ['en'], language: 'en' })).toBe('ru')
  })
})

describe('formatters', () => {
  const ru = createFormatters('ru')
  const en = createFormatters('en')
  const norm = (s: string) => s.replace(/[\u00a0\u202f]/g, ' ')

  it('formats exact decimal strings as EUR', () => {
    expect(norm(ru.money('1234.50'))).toBe('1 234,50 €')
    expect(norm(en.money('-12.34'))).toBe('-€12.34')
    // No float rounding on large exact amounts.
    expect(norm(en.money('12345678901234.57'))).toBe('€12,345,678,901,234.57')
    expect(ru.money('n/a')).toBe('n/a')
  })

  it('formats dates day-first', () => {
    expect(ru.date('2026-11-19T10:00:00Z')).toBe('19.11.2026')
    expect(en.date('2026-11-19T10:00:00Z')).toBe('19/11/2026')
  })

  it('formats numbers and sizes', () => {
    expect(norm(ru.number(1234.5, 2))).toBe('1 234,50')
    expect(norm(en.bytes(512))).toBe('512 byte')
    expect(norm(en.bytes(1536))).toBe('1.5 kB')
    // The unit is localised too, not an English abbreviation in a Russian sentence.
    expect(norm(ru.bytes(1.2 * 1024 * 1024))).toBe('1,2 МБ')
  })
})
